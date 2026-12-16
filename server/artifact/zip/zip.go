// Package zip stores zip downloads of drive entries through the shared
// artifact store. The request path is the directory being packed. The args
// document lists selected paths already relative to that directory.
package zip

import (
	"archive/zip"
	"encoding/json"
	"go-drive/common"
	"go-drive/common/driveutil"
	apierr "go-drive/common/errors"
	"go-drive/common/i18n"
	"go-drive/common/task"
	"go-drive/common/types"
	"go-drive/common/utils"
	"go-drive/server/artifact"
	"go-drive/server/artifact/internal/pack"
	"path"
	"strings"
	"time"
)

// handlerName is the /artifact handler that packs selected drive entries.
const handlerName = "zip"

// maxSizeOption is the operator setting for the largest zip this handler packs.
const maxSizeOption = "zip.maxSize"

func selectionFrom(request artifact.Request) (pack.Selection, string, error) {
	if !request.Source.Type().IsDir() {
		return pack.Selection{}, "", apierr.NewBadRequestError("")
	}
	var paths []string
	if err := json.Unmarshal([]byte(request.Args), &paths); err != nil {
		return pack.Selection{}, "", apierr.NewBadRequestError("")
	}
	cleaned := paths[:0]
	for _, member := range paths {
		if member := utils.CleanPath(member); member != "" {
			cleaned = append(cleaned, member)
		}
	}
	if len(cleaned) == 0 {
		return pack.Selection{}, "", apierr.NewBadRequestError("")
	}
	prefix := utils.CleanPath(request.Source.Path())
	return pack.New(prefix, cleaned), prefix, nil
}

func (h *zipHandler) sizeLimit() (int64, string) {
	if h.options == nil {
		return -1, ""
	}
	value := h.options.GetValue(maxSizeOption)
	return value.DataSize(-1), string(value)
}

type zipHandler struct {
	ttl         time.Duration
	concurrency int
	options     artifact.OptionReader
}

func init() {
	artifact.RegisterHandler(handlerName, newHandler)
}

func newHandler(deps artifact.HandlerDeps) (artifact.Handler, error) {
	ttl := utils.PositiveOr(deps.Config.Archive.PackTTL, common.DefaultArchivePackTTL)
	concurrency := utils.PositiveOr(deps.Config.Archive.Concurrent, common.DefaultArchiveConcurrent)
	return &zipHandler{ttl: ttl, concurrency: concurrency, options: deps.Options}, nil
}

func (h *zipHandler) Spec() artifact.Spec {
	return artifact.Spec{
		Caches:      []artifact.CacheSpec{{Policy: artifact.Policy{TTL: h.ttl}}},
		Concurrency: h.concurrency,
	}
}

func (h *zipHandler) Resolve(request artifact.Request) (artifact.ResolvedRequest, error) {
	selection, _, err := selectionFrom(request)
	if err != nil {
		return artifact.ResolvedRequest{}, err
	}
	return artifact.ResolvedRequest{
		Key:         selection.Key(),
		Fingerprint: "zip-v1",
	}, nil
}

func (h *zipHandler) Produce(ctx types.TaskCtx, request artifact.Request, out artifact.Writer) error {
	selection, prefix, parseErr := selectionFrom(request)
	if parseErr != nil {
		return parseErr
	}
	drive := request.Source.Drive()
	if drive == nil {
		return apierr.NewNotFoundMessageError("zip source has no drive")
	}
	entries := make([]driveutil.EntryTreeNode, 0, len(selection.Paths))
	maxBytes, maxLabel := h.sizeLimit()
	for _, member := range selection.Paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry, e := drive.Get(ctx, path.Join(prefix, member))
		if e != nil {
			return e
		}
		node, e := driveutil.BuildEntriesTree(ctx, entry, true)
		if e != nil {
			return e
		}
		if maxBytes > 0 && ctx.GetTotal() > maxBytes {
			return apierr.NewNotAllowedMessageError(i18n.T("api.zip.size_exceed", maxLabel))
		}
		entries = append(entries, node)
	}
	if err := out.WriteMeta(artifact.Meta{
		Name:     selection.Name,
		MimeType: "application/zip",
		ModTime:  time.Now(),
	}); err != nil {
		return err
	}
	copyCtx := task.NewTaskCtxWrapper(ctx, true, false)
	zw := zip.NewWriter(out)
	for _, node := range entries {
		if e := driveutil.VisitEntriesTree(node, func(entry types.IEntry) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := entry.Path()
			if entry.Type().IsDir() {
				name += "/"
			}
			if prefix != "" && strings.HasPrefix(name, prefix+"/") {
				name = strings.TrimPrefix(name, prefix+"/")
			}
			file, e := zw.Create(name)
			if e != nil {
				return e
			}
			if entry.Type().IsFile() {
				return driveutil.CopyIContent(copyCtx, entry, file)
			}
			return nil
		}); e != nil {
			_ = zw.Close()
			return e
		}
	}
	return zw.Close()
}
