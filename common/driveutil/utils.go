package driveutil

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"go-drive/common"
	err "go-drive/common/errors"
	"go-drive/common/i18n"
	httpreq "go-drive/common/req"
	"go-drive/common/task"
	"go-drive/common/types"
	"go-drive/common/utils"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httputil"
	url2 "net/url"
	"os"
	pathpkg "path"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

//go:embed inline_file_exts.json
var inlineFileEztsBytes []byte

var (
	inlineContentDispositionExtMimeTypesMap map[string]string
	// inlineFileExts follows inline_file_exts.json order and is used as
	// preferred aliases for ExtensionByMimeType. mime.ExtensionsByType sorts
	// lexicographically, so image/jpeg would otherwise become .jfif.
	inlineFileExts []string
)

func init() {
	var pairs [][2]string
	if err := json.Unmarshal(inlineFileEztsBytes, &pairs); err != nil {
		panic(err)
	}
	inlineFileExts = make([]string, 0, len(pairs))
	inlineContentDispositionExtMimeTypesMap = make(map[string]string, len(pairs))
	for _, pair := range pairs {
		inlineFileExts = append(inlineFileExts, "."+pair[0])
		inlineContentDispositionExtMimeTypesMap[pair[0]] = pair[1]
	}
}

// ExtensionByMimeType returns a common filename extension for mimeType,
// including the leading dot. It returns "" when mimeType is empty or unknown.
func ExtensionByMimeType(mimeType string) string {
	if mimeType == "" {
		return ""
	}
	exts, err := mime.ExtensionsByType(mimeType)
	if err != nil || len(exts) == 0 {
		return ""
	}
	for _, preferred := range inlineFileExts {
		for _, ext := range exts {
			if ext == preferred {
				return ext
			}
		}
	}
	return exts[0]
}

var _ types.IEntryWrapper = (*metaEntryWrapper)(nil)

type metaEntryWrapper struct {
	types.IEntry
	props types.M
}

func (me *metaEntryWrapper) Meta() types.EntryMeta {
	meta := me.IEntry.Meta()
	meta.Props = utils.MapCopy(me.props, utils.MapCopy(meta.Props, nil))
	return meta
}

func (me *metaEntryWrapper) GetIEntry() types.IEntry {
	return me.IEntry
}

func WrapEntryWithMeta(entry types.IEntry, props types.M) types.IEntry {
	return &metaEntryWrapper{IEntry: entry, props: props}
}

func IEntryAs[T any](entry types.IEntry) (T, bool) {
	var found T
	_, ok := walkIEntry(entry, func(e types.IEntry) bool {
		v, ok := e.(T)
		if ok {
			found = v
		}
		return ok
	})
	return found, ok
}

func UnwrapIEntry(entry types.IEntry) types.IEntry {
	inner, _ := walkIEntry(entry, func(types.IEntry) bool { return false })
	return inner
}

func GetSelfEntry(d types.IDrive, entry types.IEntry) types.IEntry {
	if found, ok := walkIEntry(entry, func(e types.IEntry) bool { return e.Drive() == d }); ok {
		return found
	}
	return nil
}

func walkIEntry(entry types.IEntry, visit func(types.IEntry) bool) (types.IEntry, bool) {
	for entry != nil {
		if visit(entry) {
			return entry, true
		}
		wrapper, ok := entry.(types.IEntryWrapper)
		if !ok {
			return entry, false
		}
		entry = wrapper.GetIEntry()
	}
	return nil, false
}

// FindNonExistsEntryName returns path when it is available. If it already
// exists, a numeric suffix is inserted before the extension until an available
// sibling name is found.
func FindNonExistsEntryName(ctx context.Context, drive types.IDrive, path string) (string, error) {
	return FindNonExistsEntryNameWithReserved(ctx, drive, path, nil)
}

// FindNonExistsEntryNameWithReserved works like FindNonExistsEntryName and
// also treats paths in reserved as unavailable. This is useful when allocating
// several sibling names before any of them have been persisted.
func FindNonExistsEntryNameWithReserved(ctx context.Context, drive types.IDrive, path string, reserved map[string]bool) (string, error) {
	if path == "" {
		return "", nil
	}
	_, e := drive.Get(ctx, path)
	if e != nil && !err.IsNotFoundError(e) {
		return "", e
	}
	if e != nil && !reserved[path] {
		return path, nil
	}
	parentPath := utils.PathParent(path)
	pathBaseName := utils.PathName(path)
	pathExt := pathpkg.Ext(path)
	siblings, e := drive.List(ctx, parentPath)
	if e != nil {
		return "", e
	}
	seq := 1
	for {
		newPath := utils.CleanPath(pathpkg.Join(parentPath, fmt.Sprintf("%s_%d%s", pathBaseName, seq, pathExt)))
		available := !reserved[newPath]
		for _, sibling := range siblings {
			if newPath == sibling.Path() {
				available = false
				break
			}
		}
		if available {
			return newPath, nil
		}
		seq++
	}
}

// errInvalidWrite means that a write returned an impossible count.
var errInvalidWrite = errors.New("invalid write result")

func Copy(ctx types.TaskCtx, dst io.Writer, src io.Reader) (written int64, err error) {
	buf := make([]byte, 32*1024)
	for {
		if e := ctx.Err(); e != nil {
			return written, e
		}

		nr, er := src.Read(buf)
		if nr > 0 {
			nw, ew := dst.Write(buf[0:nr])
			if nw < 0 || nr < nw {
				nw = 0
				if ew == nil {
					ew = errInvalidWrite
				}
			}
			written += int64(nw)
			ctx.Progress(int64(nw), false)
			if ew != nil {
				err = ew
				break
			}
			if nr != nw {
				err = io.ErrShortWrite
				break
			}
		}
		if er != nil {
			if er != io.EOF {
				err = er
			}
			break
		}
	}
	return
}

func CopyReaderToTempFile(ctx types.TaskCtx, reader io.Reader, tempDir string) (*os.File, error) {
	file, e := os.CreateTemp(tempDir, "drive-copy")
	if e != nil {
		return nil, e
	}
	_, e = Copy(ctx, file, reader)
	if e != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, e
	}
	_, e = file.Seek(0, 0)
	if e != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return nil, e
	}
	return file, nil
}

func GetIContentReader(ctx context.Context, content types.IContentReader, rg types.ReaderRange) (io.ReadCloser, error) {
	u, e := content.GetURL(ctx)
	if e == nil {
		return GetURL(ctx, u.URL, u.Header, rg)
	}
	return content.GetReader(ctx, rg)
}

func CopyIContent(ctx types.TaskCtx, content types.IContentReader, dst io.Writer) error {
	reader, e := GetIContentReader(ctx, content, types.FullReaderRange())
	if e != nil {
		return e
	}
	defer func() {
		_ = reader.Close()
	}()
	_, e = Copy(ctx, dst, reader)
	return e
}

func CopyIContentToTempFile(ctx types.TaskCtx, content types.IContentReader, tempDir string) (*os.File, error) {
	reader, e := GetIContentReader(ctx, content, types.FullReaderRange())
	if e != nil {
		return nil, e
	}
	defer func() {
		_ = reader.Close()
	}()
	return CopyReaderToTempFile(ctx, reader, tempDir)
}

// SetDownloadSecurityHeaders makes an untrusted file served on the application
// origin inert: sandbox puts the document in a unique opaque origin so embedded
// scripts cannot read the application's storage or cookies, and nosniff stops
// the browser from re-interpreting the declared Content-Type. Applied to every
// file-serving response so a file uploaded by a low-privileged user can never
// run script in the application origin.
func SetDownloadSecurityHeaders(respHeader http.Header) {
	respHeader.Set("Content-Security-Policy", "sandbox")
	respHeader.Set("X-Content-Type-Options", "nosniff")
}

func SetContentDisposition(respHeader http.Header, filename string) {
	if filename == "" {
		return
	}
	// In filename*, a plus is literal and a space must be percent-encoded.
	encoded := strings.ReplaceAll(url2.QueryEscape(filename), "+", "%20")
	disposition := "attachment"
	if _, inline := inlineContentDispositionExtMimeTypesMap[utils.PathExt(filename)]; inline {
		disposition = "inline"
	}
	respHeader.Set("Content-Disposition", fmt.Sprintf("%s; filename*=utf-8''%s", disposition, encoded))
}

func setContentDispositionHeaderIfNeeded(respHeader http.Header, filename string) {
	fileMimeType := inlineContentDispositionExtMimeTypesMap[utils.PathExt(filename)]
	if fileMimeType == "" {
		SetContentDisposition(respHeader, filename)
		return
	}
	respHeader.Set("Content-Type", fileMimeType)
	respHeader.Del("Content-Disposition")
}

func DownloadEntry(ctx context.Context, entry types.IEntry,
	w http.ResponseWriter, req *http.Request, forceProxy bool) error {
	u, e := entry.GetURL(ctx)

	// Compute download filename once
	downloadFilename := utils.PathBase(entry.Path())
	if e == nil && u.DownloadFileName != "" {
		downloadFilename = u.DownloadFileName
	}

	if e == nil {
		if u.Proxy || forceProxy || u.Header != nil {
			dest, e := url2.Parse(u.URL)
			if e != nil {
				return e
			}
			proxy := httputil.ReverseProxy{
				Rewrite: func(pr *httputil.ProxyRequest) {
					pr.Out.URL = dest
					pr.Out.Host = dest.Host
					pr.Out.Header.Del("Origin")
					pr.Out.Header.Del("Referer")
					pr.Out.Header.Del("Authorization")
					pr.Out.Header.Del(common.HeaderAuth)
					pr.Out.Header.Del("Cookie")
					if u.Header != nil {
						for k, v := range u.Header {
							pr.Out.Header.Set(k, v)
						}
					}
				},
				ModifyResponse: func(r *http.Response) error {
					setContentDispositionHeaderIfNeeded(r.Header, downloadFilename)
					SetDownloadSecurityHeaders(r.Header)
					return nil
				}}

			defer func() {
				if i := recover(); i != nil && i != http.ErrAbortHandler {
					panic(i)
				}
			}()

			proxy.ServeHTTP(w, req)
			return nil
		} else {
			w.WriteHeader(http.StatusFound)
			w.Header().Set("Location", u.URL)
		}
		return nil
	}
	if !err.IsUnsupportedError(e) {
		return e
	}
	reader, e := entry.GetReader(ctx, types.FullReaderRange())
	if e != nil {
		return e
	}
	defer func() { _ = reader.Close() }()
	readSeeker, ok := reader.(io.ReadSeeker)

	setContentDispositionHeaderIfNeeded(w.Header(), downloadFilename)
	SetDownloadSecurityHeaders(w.Header())
	if ok {
		http.ServeContent(
			w, req, downloadFilename,
			utils.Time(entry.ModTime()),
			readSeeker)
		return nil
	}
	size := entry.Size()
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if req.Method != http.MethodHead {
		_, e = io.Copy(w, reader)
	}
	return e
}

type EntryTreeNode struct {
	Entry    types.IEntry
	Children []EntryTreeNode
	Excluded bool
}

type DoCopy = func(from types.IEntry, driveTo types.IDrive, to string, ctx types.TaskCtx) error
type CopyCallback = func(entry types.IEntry, allProcessed bool, ctx types.TaskCtx) error

var ErrSkipDir = errors.New("skip")

func buildEntriesTree(ctx types.TaskCtx, entry types.IEntry, filter func(types.IEntry) (bool, error), bytesProgress bool) (*EntryTreeNode, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	dirSkipped := false
	filterMatched := true
	if filter != nil {
		ok, e := filter(entry)
		filterMatched = ok
		if e == ErrSkipDir {
			dirSkipped = true
			e = nil
		}
		if e != nil {
			return nil, e
		}
		if !ok && entry.Type().IsFile() {
			return nil, nil
		}
	}
	if bytesProgress {
		if entry.Type().IsFile() {
			ctx.Total(entry.Size(), false)
		}
	} else {
		ctx.Total(1, false)
	}
	r := &EntryTreeNode{entry, nil, !filterMatched}
	if entry.Type().IsFile() {
		return r, nil
	}
	if dirSkipped && !filterMatched {
		return nil, nil
	}
	if dirSkipped {
		return r, nil
	}
	entries, e := entry.Drive().List(ctx, entry.Path())
	if e != nil {
		return r, e
	}
	children := make([]EntryTreeNode, 0, len(entries))
	for _, e := range entries {
		node, ee := buildEntriesTree(ctx, e, filter, bytesProgress)
		if ee != nil {
			return r, ee
		}
		if node != nil {
			children = append(children, *node)
		}
	}
	r.Children = children
	return r, nil
}

func BuildEntriesTree(ctx types.TaskCtx, root types.IEntry, bytesProgress bool) (EntryTreeNode, error) {
	if ctx == nil {
		ctx = task.DummyContext()
	}
	r, e := buildEntriesTree(ctx, root, nil, bytesProgress)
	if e != nil {
		return EntryTreeNode{}, e
	}
	if r == nil {
		return EntryTreeNode{}, err.NewNotFoundMessageError("no matched entries")
	}
	return *r, nil
}

func FindEntries(ctx types.TaskCtx, root types.IDrive, pattern string, bytesProgress bool) ([]types.IEntry, error) {
	if pattern == "" {
		return nil, err.NewNotFoundMessageError("empty pattern")
	}
	if ctx == nil {
		ctx = task.DummyContext()
	}
	result := make([]types.IEntry, 0)
	e := doublestar.GlobWalk(newWalkDriveFS(ctx, root), pattern, func(path string, d fs.DirEntry) error {
		entry, e := root.Get(ctx, path)
		if e != nil {
			return e
		}
		if bytesProgress {
			if entry.Type().IsFile() {
				ctx.Total(entry.Size(), false)
			}
		} else {
			ctx.Total(1, false)
		}
		result = append(result, entry)
		return nil
	}, doublestar.WithFailOnIOErrors())
	return result, e
}

func flattenEntriesTree(root EntryTreeNode, deepFirst bool, result []EntryTreeNode) []EntryTreeNode {
	if !deepFirst && !root.Excluded {
		result = append(result, root)
	}
	for _, e := range root.Children {
		result = flattenEntriesTree(e, deepFirst, result)
	}
	if deepFirst && !root.Excluded {
		result = append(result, root)
	}
	return result
}

func FlattenEntriesTree(root EntryTreeNode, deepFirst bool) []EntryTreeNode {
	result := make([]EntryTreeNode, 0)
	return flattenEntriesTree(root, deepFirst, result)
}

func VisitEntriesTree(root EntryTreeNode, visit func(e types.IEntry) error) error {
	e := visit(root.Entry)
	if e != nil {
		return e
	}
	for _, node := range root.Children {
		if e := VisitEntriesTree(node, visit); e != nil {
			return e
		}
	}
	return nil
}

func copyAll(ctx types.TaskCtx, entry EntryTreeNode, driveTo types.IDrive, to string,
	newParent bool, doCopy DoCopy, after CopyCallback) (bool, error) {
	if e := ctx.Err(); e != nil {
		return false, e
	}
	var dstType types.EntryType
	dstExists := false
	if newParent {
		dstExists = false
	} else {
		dst, e := driveTo.Get(ctx, to)
		if e != nil && !err.IsNotFoundError(e) {
			return false, e
		}
		dstExists = e == nil
		if dstExists {
			dstType = dst.Type()
		}
	}

	allProcessed := true
	if entry.Entry.Type().IsDir() {
		dirCreate := false
		if dstExists {
			if dstType.IsFile() {
				return false, err.NewNotAllowedMessageError(
					i18n.T("drive.copy_type_mismatch1", entry.Entry.Path(), to))
			}
		} else {
			_, e := driveTo.MakeDir(ctx, to)
			if e != nil {
				return false, e
			}
			dirCreate = true
		}
		if entry.Children != nil {
			for _, e := range entry.Children {
				r, ee := copyAll(ctx, e, driveTo, utils.CleanPath(pathpkg.Join(to, utils.PathBase(e.Entry.Path()))),
					dirCreate, doCopy, after)
				if ee != nil {
					return false, ee
				}
				if !r {
					allProcessed = false
				}
			}
		}
	}

	if entry.Entry.Type().IsFile() {
		if dstExists {
			if dstType.IsDir() {
				return false, err.NewNotAllowedMessageError(
					i18n.T("drive.copy_type_mismatch2", entry.Entry.Path(), to))
			}
		}

		if e := doCopy(entry.Entry, driveTo, to, ctx); e != nil {
			return false, e
		}
	}
	if e := after(entry.Entry, allProcessed, ctx); e != nil {
		return false, e
	}
	return allProcessed, nil
}

func CopyAll(ctx types.TaskCtx, entry types.IEntry, driveTo types.IDrive, to string,
	doCopy DoCopy, after CopyCallback) error {
	tree, e := BuildEntriesTree(ctx, entry, true)
	if e != nil {
		return e
	}
	return CopyTree(ctx, tree, driveTo, to, doCopy, after)
}

// CopyTree copies a previously enumerated tree without listing the source again.
func CopyTree(ctx types.TaskCtx, tree EntryTreeNode, driveTo types.IDrive, to string,
	doCopy DoCopy, after CopyCallback) error {
	if after == nil {
		after = func(entry types.IEntry, fullProcessed bool, ctx types.TaskCtx) error { return nil }
	}
	_, e := copyAll(ctx, tree, driveTo, to, false, doCopy, after)
	return e
}

func CopyEntry(ctx types.TaskCtx, from types.IEntry, driveTo types.IDrive, to string,
	override bool, tempDir string) error {
	file, e := CopyIContentToTempFile(ctx, from, tempDir)
	if e != nil {
		return e
	}
	ctx.Progress(0, true)
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	_, e = driveTo.Save(ctx, to, from.Size(), override, file)
	return e
}

type progressReader struct {
	r   io.Reader
	ctx types.TaskCtx
}

func (p *progressReader) Read(b []byte) (n int, err error) {
	read, e := p.r.Read(b)
	if e == nil || e == io.EOF {
		p.ctx.Progress(int64(read), false)
	}
	return read, e
}

func ProgressReader(reader io.Reader, ctx types.TaskCtx) io.Reader {
	return &progressReader{r: reader, ctx: ctx}
}

func getURL(ctx context.Context, u string, header types.SM) (int, io.ReadCloser, error) {
	resp, e := httpreq.DefaultClient.Get(ctx, u, header)
	if e != nil {
		return 0, nil, e
	}
	status := resp.Status()
	if status < 200 || status >= 300 {
		_ = resp.Dispose()
		return status, nil, err.NewRemoteAPIError(status,
			i18n.T("util.request_failed", strconv.Itoa(status)))
	}
	return status, resp.Response().Body, nil
}

func GetURL(ctx context.Context, u string, header types.SM, rg types.ReaderRange) (io.ReadCloser, error) {
	rangeStr := rg.BuildHTTPRangeHeader()
	if rangeStr != "" {
		header = utils.MapCopy(header, nil)
		header["Range"] = rangeStr
	}
	s, b, e := getURL(ctx, u, header)
	if e != nil {
		return nil, e
	}
	if rangeStr != "" && s != http.StatusPartialContent {
		return nil, err.NewUnsupportedMessageError("Range request not supported")
	}
	return b, nil
}

func NewURLContentReader(url string, headers types.SM, proxy bool) types.IContentReader {
	return &contentReaderImpl{url, headers, proxy}
}

var _ types.IContentReader = (*contentReaderImpl)(nil)

type contentReaderImpl struct {
	url     string
	headers types.SM
	proxy   bool
}

func (t *contentReaderImpl) GetReader(ctx context.Context, rg types.ReaderRange) (io.ReadCloser, error) {
	return GetURL(ctx, t.url, t.headers, rg)
}

func (t *contentReaderImpl) GetURL(context.Context) (*types.ContentURL, error) {
	return &types.ContentURL{
		URL:    t.url,
		Header: t.headers,
		Proxy:  t.proxy,
	}, nil
}

func RequireFileNotExists(ctx context.Context, d types.IDrive, p string) (types.IEntry, error) {
	get, e := d.Get(ctx, p)
	if e == nil {
		return get, err.NewNotAllowedMessageError(i18n.T("drive.file_exists"))
	}
	if !err.IsNotFoundError(e) {
		return nil, e
	}
	return nil, nil
}

type limitedReadCloser struct {
	io.Reader
	io.Closer
}

func LimitReadCloser(rc io.ReadCloser, n int64) io.ReadCloser {
	return limitedReadCloser{io.LimitReader(rc, n), rc}
}
