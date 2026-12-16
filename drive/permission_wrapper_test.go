package drive_test

import (
	"context"
	err "go-drive/common/errors"
	"go-drive/common/task"
	"go-drive/common/types"
	"go-drive/common/utils"
	"go-drive/drive"
	"strings"
	"testing"
)

func TestPermissionWrapperRejectsCaseAliasesBeforeStorage(t *testing.T) {
	ctx := task.DummyContext()
	backend := &permissionOperationDrive{}
	root, restricted := "", "shared/Private"
	d := drive.NewPermissionWrapperDrive(backend, utils.NewPermMap([]types.PathPermission{
		{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		{Path: &restricted, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyReject},
	}))
	const dir, file = "Shared/PRIVATE", "Shared/PRIVATE/file"
	if _, e := d.Get(ctx, file); !err.IsPermissionDeniedNotFoundError(e) {
		t.Errorf("Get: %v", e)
	}
	if _, e := d.List(ctx, dir); !err.IsNotFoundError(e) {
		t.Errorf("List: %v", e)
	}
	if _, e := d.Save(ctx, file, 1, true, strings.NewReader("x")); !err.IsPermissionDeniedNotFoundError(e) {
		t.Errorf("Save: %v", e)
	}
	if _, e := d.Upload(ctx, file, 1, true, nil); !err.IsPermissionDeniedNotFoundError(e) {
		t.Errorf("Upload: %v", e)
	}
	if _, e := d.MakeDir(ctx, dir+"/new"); !err.IsPermissionDeniedNotFoundError(e) {
		t.Errorf("MakeDir: %v", e)
	}
	if e := d.Delete(ctx, file); !err.IsPermissionDeniedNotFoundError(e) {
		t.Errorf("Delete: %v", e)
	}
	if backend.called || backend.queries != 0 {
		t.Error("denied request reached storage")
	}
}

func TestPermissionWrapperRecursiveOperations(t *testing.T) {
	operations := []struct {
		name           string
		restrictedRoot string
		require        types.Permission
		run            func(*drive.PermissionWrapperDrive) error
	}{
		{"delete", "source", types.PermissionReadWrite, func(d *drive.PermissionWrapperDrive) error {
			return d.Delete(task.DummyContext(), "source")
		}},
		{"move source", "source", types.PermissionReadWrite, func(d *drive.PermissionWrapperDrive) error {
			_, e := d.Move(task.DummyContext(), permissionOperationEntry{path: "source"}, "target", true)
			return e
		}},
		{"move target", "target", types.PermissionReadWrite, func(d *drive.PermissionWrapperDrive) error {
			_, e := d.Move(task.DummyContext(), permissionOperationEntry{path: "source"}, "target", true)
			return e
		}},
		{"copy source", "source", types.PermissionRead, func(d *drive.PermissionWrapperDrive) error {
			_, e := d.Copy(task.DummyContext(), permissionOperationEntry{path: "source"}, "target", true)
			return e
		}},
		{"copy target", "target", types.PermissionReadWrite, func(d *drive.PermissionWrapperDrive) error {
			_, e := d.Copy(task.DummyContext(), permissionOperationEntry{path: "source"}, "target", true)
			return e
		}},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			for _, scenario := range []struct {
				name         string
				deny         types.Permission
				siblingGrant bool
				userOverride bool
				caseAlias    bool
				aliasIn      string
			}{
				{name: "unrestricted"},
				{name: "restricted child", deny: op.require},
				{name: "restricted child under case alias", deny: op.require, caseAlias: true},
				{name: "deeper sibling grant", deny: op.require, siblingGrant: true},
				{name: "same path user override", deny: op.require, userOverride: true},
				{name: "override excludes differently spelled sibling", deny: op.require, userOverride: true, aliasIn: op.restrictedRoot},
				{name: "read only child", deny: types.PermissionWrite},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					root, locked, sibling := "", op.restrictedRoot+"/locked", op.restrictedRoot+"/public/deeper"
					if scenario.caseAlias {
						locked = strings.ToUpper(locked)
					}
					group := types.GroupSubject("users")
					rules := []types.PathPermission{
						{Path: &root, Subject: group, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
					}
					if scenario.deny != 0 {
						rules = append(rules, types.PathPermission{Path: &locked, Subject: group, Permission: scenario.deny, Policy: types.PolicyReject})
					}
					if scenario.siblingGrant {
						rules = append(rules, types.PathPermission{Path: &sibling, Subject: group, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept})
					}
					if scenario.userOverride {
						rules = append(rules, types.PathPermission{Path: &locked, Subject: types.UserSubject("alice"), Permission: scenario.deny, Policy: types.PolicyAccept})
					}
					pm := utils.NewPermMap(rules).Filter(types.Principal{User: types.User{
						Username: "alice", Groups: []types.Group{{Name: "users"}},
					}})
					backend := &permissionOperationDrive{aliasIn: scenario.aliasIn}
					e := op.run(drive.NewPermissionWrapperDrive(backend, pm))
					if !scenario.userOverride && backend.queries != 0 {
						t.Errorf("queried storage without an override: %d", backend.queries)
					}
					wantAllowed := scenario.deny&op.require == 0 || (scenario.userOverride && scenario.aliasIn == "")
					if wantAllowed {
						if e != nil || !backend.called {
							t.Fatalf("allowed operation: error=%v backend called=%v", e, backend.called)
						}
					} else if !err.IsNotAllowedError(e) || backend.called {
						t.Fatalf("denied operation: error=%v backend called=%v", e, backend.called)
					}
				})
			}
		})
	}
}

func TestPermissionWrapperChecksIncomingNames(t *testing.T) {
	root, locked := "", "target/locked/locked"
	pm := utils.NewPermMap([]types.PathPermission{
		{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		{Path: &locked, Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
		{Path: &locked, Subject: types.UserSubject("alice"), Permission: types.PermissionWrite, Policy: types.PolicyAccept},
	}).Filter(types.Principal{User: types.User{Username: "alice"}})
	for _, op := range []string{"copy", "move"} {
		t.Run(op, func(t *testing.T) {
			for _, tc := range []struct {
				name, aliasIn, failList string
			}{
				{"exact names", "", ""},
				{"different spelling in source", "source/locked", ""},
				{"lookup failure", "", "source/locked"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					backend := &permissionOperationDrive{missing: "target", aliasIn: tc.aliasIn, failList: tc.failList}
					d := drive.NewPermissionWrapperDrive(backend, pm)
					run := d.Copy
					if op == "move" {
						run = d.Move
					}
					_, e := run(task.DummyContext(), permissionOperationEntry{path: "source"}, "target", false)
					allowed := tc.aliasIn == "" && tc.failList == ""
					if (e == nil) != allowed || backend.called != allowed {
						t.Fatalf("error=%v backend called=%v, want allowed=%v", e, backend.called, allowed)
					}
				})
			}
		})
	}
}

// Unimplemented operations panic if a rejected request reaches storage.
type permissionOperationDrive struct {
	types.IDrive
	called   bool
	queries  int
	aliasIn  string
	missing  string
	failList string
}

func (d *permissionOperationDrive) Get(_ context.Context, path string) (types.IEntry, error) {
	d.queries++
	if path == d.missing {
		return nil, err.NewNotFoundError()
	}
	return permissionOperationEntry{path: path}, nil
}

func (d *permissionOperationDrive) List(_ context.Context, path string) ([]types.IEntry, error) {
	d.queries++
	if path == d.failList {
		return nil, context.Canceled
	}
	entries := []types.IEntry{permissionOperationEntry{path: path + "/locked"}}
	if path == d.aliasIn {
		entries = append(entries, permissionOperationEntry{path: path + "/LOCKED"})
	}
	return entries, nil
}

func (d *permissionOperationDrive) Delete(types.TaskCtx, string) error {
	d.called = true
	return nil
}

func (d *permissionOperationDrive) Move(_ types.TaskCtx, _ types.IEntry, to string, _ bool) (types.IEntry, error) {
	d.called = true
	return permissionOperationEntry{path: to}, nil
}

func (d *permissionOperationDrive) Copy(_ types.TaskCtx, _ types.IEntry, to string, _ bool) (types.IEntry, error) {
	d.called = true
	return permissionOperationEntry{path: to}, nil
}

type permissionOperationEntry struct {
	types.IEntry
	path string
}

func (e permissionOperationEntry) Path() string { return e.path }

func (e permissionOperationEntry) Type() types.EntryType { return types.TypeDir }
