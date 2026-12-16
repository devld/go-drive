package archive

import (
	"archive/zip"
	"encoding/json"
	"go-drive/common/driveutil"
	apierr "go-drive/common/errors"
	"go-drive/common/task"
	"go-drive/common/types"
	"go-drive/server/artifact"
	"go-drive/server/artifact/internal/pack"
	"path"
	"time"
)

func parsePackMembers(args string) (pack.Selection, error) {
	var members []string
	if err := json.Unmarshal([]byte(args), &members); err != nil {
		return pack.Selection{}, notFound("invalid archive artifact args")
	}
	if len(members) == 0 {
		return pack.Selection{}, apierr.NewBadRequestError("")
	}
	// Archive selections can span directories. Only use a shared parent.
	var dir string
	for i, member := range members {
		normalized, err := normalizeMember(member)
		if err != nil {
			return pack.Selection{}, err
		}
		members[i] = normalized
		if i == 0 {
			dir = path.Dir(normalized)
		} else if path.Dir(normalized) != dir {
			dir = ""
		}
	}
	return pack.New(dir, members), nil
}

func (s *previewer) producePack(ctx types.TaskCtx, entry types.IEntry, selection pack.Selection, out artifact.Writer) error {
	selected := make(map[string]struct{}, len(selection.Paths))
	for _, member := range selection.Paths {
		selected[member] = struct{}{}
	}
	srcCtx := task.NewTaskCtxWrapper(ctx, false, false)
	opened, format, err := s.openSourceAndFormat(srcCtx, entry)
	if err != nil {
		return err
	}
	defer func() { _ = opened.Close() }()

	archiveFS := s.newArchiveFS(ctx, opened, format)
	items, err := s.collectExtractItems(archiveFS, selected)
	if err != nil {
		return err
	}
	if err := out.WriteMeta(artifact.Meta{
		Name:     selection.Name,
		MimeType: "application/zip",
		ModTime:  time.UnixMilli(entry.ModTime()),
	}); err != nil {
		return err
	}
	var total int64
	for _, item := range items {
		if !item.isDir && item.size > 0 {
			total += item.size
		}
	}
	if total > 0 {
		ctx.Total(total, true)
	}
	copyCtx := task.NewTaskCtxWrapper(ctx, true, false)
	zw := zip.NewWriter(out)
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			return err
		}
		name := item.path
		if item.isDir {
			name += "/"
		}
		writer, err := zw.Create(name)
		if err != nil {
			_ = zw.Close()
			return err
		}
		if item.isDir {
			continue
		}
		file, err := archiveFS.Open(item.path)
		if err != nil {
			_ = zw.Close()
			return invalidArchiveError(err)
		}
		_, err = driveutil.Copy(copyCtx, writer, file)
		_ = file.Close()
		if err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}
