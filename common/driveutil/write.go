package driveutil

import (
	"context"
	err "go-drive/common/errors"
	"go-drive/common/i18n"
	"go-drive/common/types"
	"go-drive/common/utils"
	"slices"
)

// PrepareWrite preserves wrapper-specific authorization and path translation.
// Plain storage drives use the same read-only inspection without user policy.
func PrepareWrite(ctx context.Context, drive types.IDrive, path string, mode types.WriteMode) (*types.WritePlan, error) {
	if p, ok := drive.(types.WritePreparer); ok {
		return p.PrepareWrite(ctx, path, mode)
	}
	return InspectWrite(ctx, drive, path, mode)
}

// InspectWrite selects a destination and lists missing parents without writing.
// Callers must execute the returned path exactly; a later conflict is an error.
func InspectWrite(ctx context.Context, drive types.IDrive, path string, mode types.WriteMode) (*types.WritePlan, error) {
	path = utils.CleanPath(path)
	if utils.IsRootPath(path) {
		return nil, err.NewNotAllowedError()
	}
	switch mode {
	case types.WriteRename:
		selected, e := FindNonExistsEntryName(ctx, drive, path)
		if e != nil {
			return nil, e
		}
		// The original name was checked by Get. A suffix came from a listing.
		if selected == path {
			break
		}
		path = selected
		fallthrough
	case types.WriteReject:
		if _, e := RequireFileNotExists(ctx, drive, path); e != nil {
			return nil, e
		}
	case types.WriteOverwrite:
	default:
		return nil, err.NewNotAllowedError()
	}
	plan := &types.WritePlan{Path: path, Override: mode == types.WriteOverwrite}
	for parent := utils.PathParent(path); !utils.IsRootPath(parent); parent = utils.PathParent(parent) {
		entry, e := drive.Get(ctx, parent)
		if e == nil {
			if !entry.Type().IsDir() {
				return nil, err.NewNotAllowedMessageError(i18n.T("drive.file_exists"))
			}
			break
		}
		if !err.IsNotFoundError(e) {
			return nil, e
		}
		plan.Parents = append(plan.Parents, parent)
	}
	slices.Reverse(plan.Parents)
	return plan, nil
}

func WriteModeForOverride(override bool) types.WriteMode {
	if override {
		return types.WriteOverwrite
	}
	return types.WriteReject
}

// PrepareTransfer selects the file manager and job destination. WebDAV uses
// WriteReject for non-overwrite transfers instead of allocating a new name.
func PrepareTransfer(ctx context.Context, drive types.IDrive, path string, override bool) (*types.WritePlan, error) {
	mode := types.WriteRename
	if override {
		mode = types.WriteOverwrite
	}
	return PrepareWrite(ctx, drive, path, mode)
}
