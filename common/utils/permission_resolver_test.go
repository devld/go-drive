package utils

import (
	"go-drive/common/types"
	"strings"
	"testing"
)

func ptr(s string) *string { return &s }

func TestNewPermMap(t *testing.T) {
	root := ""
	perms := []types.PathPermission{
		{ID: 1, Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		{ID: 2, Path: ptr("a"), Subject: types.UserSubject("alice"), Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
	}
	pm := NewPermMap(perms)
	if pm == nil {
		t.Fatal("NewPermMap returned nil")
	}
	if len(pm) != 2 {
		t.Errorf("PermMap len: want 2, got %d", len(pm))
	}
	// ResolvePath behavior is covered in TestPermMap_ResolvePath below.
	p := pm.ResolvePath("")
	if !p.Readable() {
		t.Errorf("root: want readable, got %v", p)
	}
	p2 := pm.ResolvePath("a")
	if !p2.Writable() {
		t.Errorf("a: want writable, got %v", p2)
	}
}

func TestPermMap_Filter(t *testing.T) {
	root := ""
	perms := []types.PathPermission{
		{ID: 1, Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		{ID: 2, Path: ptr("private"), Subject: types.UserSubject("alice"), Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
	}
	pm := NewPermMap(perms)

	// Anonymous session: only ANY subject (root read); private inherits read but not write.
	sessionAnon := types.Principal{AuthType: types.AuthTypeNone}
	filtered := pm.Filter(sessionAnon)
	if len(filtered) != 1 {
		t.Errorf("anonymous Filter: want 1 subject, got %d", len(filtered))
	}
	p := filtered.ResolvePath("private")
	if !p.Readable() {
		t.Errorf("anonymous on private: inherit read from root, got readable=%v", p.Readable())
	}
	if p.Writable() {
		t.Errorf("anonymous on private: want no write (no u:alice), got writable=%v", p.Writable())
	}

	// Logged-in user alice: should have ANY + u:alice.
	sessionAlice := types.Principal{
		User: types.User{Username: "alice", Groups: nil},
	}
	filtered = pm.Filter(sessionAlice)
	if len(filtered) != 2 {
		t.Errorf("alice Filter: want 2 subjects, got %d", len(filtered))
	}
	p = filtered.ResolvePath("private")
	if !p.Readable() || !p.Writable() {
		t.Errorf("alice on private: want rw, got %v", p)
	}

	// Admin user: should get privilegedPermMap (root read+write).
	sessionAdmin := types.Principal{
		User: types.User{Username: "admin", Groups: []types.Group{{Name: types.AdminUserGroup}}},
	}
	filtered = pm.Filter(sessionAdmin)
	// privilegedPermMap grants root read+write.
	rootPerm := filtered.ResolvePath("")
	if !rootPerm.Readable() || !rootPerm.Writable() {
		t.Errorf("admin root: want read+write, got %v", rootPerm)
	}
	anyPath := filtered.ResolvePath("any/path")
	if !anyPath.Readable() || !anyPath.Writable() {
		t.Errorf("admin any path: want read+write, got %v", anyPath)
	}
}

func TestPermMap_ResolvePath(t *testing.T) {
	root := ""
	tests := []struct {
		name        string
		permissions []types.PathPermission
		path        string
		wantRead    bool
		wantWrite   bool
	}{
		{
			name: "root accept read",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
			},
			path:      "",
			wantRead:  true,
			wantWrite: false,
		},
		{
			name: "root accept read_write",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			},
			path:      "",
			wantRead:  true,
			wantWrite: true,
		},
		{
			name: "subpath inherits from root",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			},
			path:      "a/b/c",
			wantRead:  true,
			wantWrite: true,
		},
		{
			name: "subpath override reject write",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
				{Path: ptr("a"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
			},
			path:      "a",
			wantRead:  true,
			wantWrite: false,
		},
		{
			name: "deeper path still rejected write",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
				{Path: ptr("a"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
			},
			path:      "a/b",
			wantRead:  true,
			wantWrite: false,
		},
		{
			name: "user overrides anonymous",
			permissions: []types.PathPermission{
				{Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
				{Path: ptr("private"), Subject: types.UserSubject("alice"), Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			},
			path:      "private",
			wantRead:  true,
			wantWrite: true,
		},
		{
			name: "no permission for path",
			permissions: []types.PathPermission{
				{Path: ptr("a"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
			},
			path:      "b",
			wantRead:  false,
			wantWrite: false,
		},
		{
			name:        "empty PermMap",
			permissions: nil,
			path:        "",
			wantRead:    false,
			wantWrite:   false,
		},
		{
			name: "backslash traversal does not inherit writable ancestor",
			permissions: []types.PathPermission{
				{Path: ptr("files/users/bob"), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			},
			path:      `files/users/bob/..\..\secret`,
			wantRead:  false,
			wantWrite: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var pm PermMap
			if tt.permissions != nil {
				pm = NewPermMap(tt.permissions)
			} else {
				pm = make(PermMap)
			}
			got := pm.ResolvePath(tt.path)
			if read := got.Readable(); read != tt.wantRead {
				t.Errorf("ResolvePath(%q).Readable() = %v, want %v", tt.path, read, tt.wantRead)
			}
			if write := got.Writable(); write != tt.wantWrite {
				t.Errorf("ResolvePath(%q).Writable() = %v, want %v", tt.path, write, tt.wantWrite)
			}
		})
	}
}

func TestPermMap_LastRuleWinsForSameSubjectAndExactPath(t *testing.T) {
	allow := types.PathPermission{Path: ptr("Data"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept}
	deny := types.PathPermission{Path: ptr("Data"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject}
	pm := NewPermMap([]types.PathPermission{allow, deny})
	if got := pm.ResolvePath("Data"); got != types.PermissionEmpty {
		t.Errorf("superseded grant still applies: %v", got)
	}
	root := types.PathPermission{Path: ptr(""), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept}
	pm = NewPermMap([]types.PathPermission{root, deny, allow})
	if got := pm.ResolvePath("DATA"); got != types.PermissionReadWrite {
		t.Errorf("superseded denial still applies: %v", got)
	}
}

func TestPermMap_DeepRulePriority(t *testing.T) {
	path := strings.Repeat("a/", 127) + "child"
	pm := NewPermMap([]types.PathPermission{
		{Path: ptr(""), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		{Path: &path, Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
	})
	if got := pm.ResolvePath(path); got != types.PermissionRead {
		t.Errorf("deep rule lost priority: %v", got)
	}
}

func TestPermMap_RejectIgnoresCase(t *testing.T) {
	pm := NewPermMap([]types.PathPermission{
		{Path: ptr(""), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		{Path: ptr("disk/Private"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyReject},
		{Path: ptr("disk/PRIVATE"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
		{Path: ptr("disk/Private/Public"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		{Path: ptr("disk/Σ"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
	}).Filter(types.Principal{})
	for path, want := range map[string]types.Permission{
		"disk/Private":             types.PermissionEmpty,
		"disk/PRIVATE":             types.PermissionEmpty,
		"DISK/private/file":        types.PermissionEmpty,
		"disk/Private/Public/file": types.PermissionRead,
		"disk/private/Public/file": types.PermissionEmpty,
		"disk/Private/PUBLIC/file": types.PermissionEmpty,
		"disk/Private2":            types.PermissionReadWrite,
		"disk/ς/file":              types.PermissionRead,
	} {
		if got := pm.ResolvePath(path); got != want {
			t.Errorf("ResolvePath(%q) = %v, want %v", path, got, want)
		}
	}
	if got, ok := pm.ResolveDescendant("DISK"); !ok || got != types.PermissionEmpty {
		t.Errorf("ResolveDescendant(DISK) = %v, %v", got, ok)
	}
	for _, root := range []string{"", "/", "disk/.."} {
		if !pm.HasDescendantDenial(root, types.PermissionRead) {
			t.Errorf("missing descendant denial under root %q", root)
		}
	}
}

func TestPermMap_DescendantGrantsRequireExactPrefix(t *testing.T) {
	locked := "disk/Straße/locked"
	pm := NewPermMap([]types.PathPermission{
		{Path: ptr(""), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		{Path: &locked, Subject: types.GroupSubject("users"), Permission: types.PermissionWrite, Policy: types.PolicyReject},
		{Path: &locked, Subject: types.UserSubject("alice"), Permission: types.PermissionWrite, Policy: types.PolicyAccept},
		{Path: ptr("disk/Open/file"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
	}).Filter(types.Principal{User: types.User{Username: "alice", Groups: []types.Group{{Name: "users"}}}})
	for path, want := range map[string]types.Permission{
		"disk/Straße":  types.PermissionReadWrite,
		"disk/STRASSE": types.PermissionRead,
		"disk/STRAẞE":  types.PermissionRead,
	} {
		if got, ok := pm.ResolveDescendant(path); !ok || got != want {
			t.Errorf("ResolveDescendant(%q) = %v, %v, want %v, true", path, got, ok, want)
		}
	}
	if _, ok := pm.ResolveDescendant("disk/open"); ok {
		t.Error("exact grant leaked into a differently spelled subtree")
	}
}

func TestPermMap_ResolveDescendant(t *testing.T) {
	root := ""
	t.Run("no descendants", func(t *testing.T) {
		perms := []types.PathPermission{
			{Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		}
		pm := NewPermMap(perms)
		_, defined := pm.ResolveDescendant("a/b")
		if defined {
			t.Error("ResolveDescendant(a/b): want defined=false when no descendants")
		}
	})

	t.Run("descendants inherit and can restrict", func(t *testing.T) {
		perms := []types.PathPermission{
			{Path: &root, Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			{Path: ptr("folder"), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			{Path: ptr("folder/secret"), Subject: types.AnySubject, Permission: types.PermissionWrite, Policy: types.PolicyReject},
		}
		pm := NewPermMap(perms)
		perm, defined := pm.ResolveDescendant("folder")
		if !defined {
			t.Fatal("ResolveDescendant(folder): want defined=true")
		}
		if !perm.Readable() {
			t.Errorf("folder descendant: want readable, got %v", perm)
		}
		if perm.Writable() {
			t.Errorf("folder descendant: want not writable (secret rejects write), got writable")
		}
	})

	t.Run("root descendant is all paths", func(t *testing.T) {
		perms := []types.PathPermission{
			{Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
			{Path: ptr("a"), Subject: types.AnySubject, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
		}
		pm := NewPermMap(perms)
		perm, defined := pm.ResolveDescendant("")
		if !defined {
			t.Fatal("ResolveDescendant(): want defined=true")
		}
		// The root is read-only even though a descendant grants write.
		if !perm.Readable() {
			t.Errorf("root descendant: want readable, got %v", perm)
		}
		if perm.Writable() {
			t.Errorf("root descendant: want read-only intersection, got %v", perm)
		}
	})

	t.Run("empty map", func(t *testing.T) {
		pm := make(PermMap)
		_, defined := pm.ResolveDescendant("x")
		if defined {
			t.Error("empty PermMap ResolveDescendant: want defined=false")
		}
	})
}

func TestPermMap_ResolveDescendantEffectivePermissions(t *testing.T) {
	root, folder, locked, public := "", "folder", "folder/locked", "folder/public/deeper"
	user, group := types.UserSubject("alice"), types.GroupSubject("users")
	tests := []struct {
		name  string
		rules []types.PathPermission
		want  types.Permission
	}{
		{
			name: "deeper sibling grant cannot hide rejection",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
				{Path: &public, Subject: group, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			},
			want: types.PermissionRead,
		},
		{
			name: "child rejection preserves inherited read",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
			},
			want: types.PermissionRead,
		},
		{
			name: "user grant overrides group rejection at same path",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
				{Path: &locked, Subject: user, Permission: types.PermissionWrite, Policy: types.PolicyAccept},
			},
			want: types.PermissionReadWrite,
		},
		{
			name: "user grant on sibling cannot override group rejection",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
				{Path: &public, Subject: user, Permission: types.PermissionWrite, Policy: types.PolicyAccept},
			},
			want: types.PermissionRead,
		},
		{
			name: "descendant grant cannot hide restricted ancestor",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
				{Path: ptr("folder/locked/open"), Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyAccept},
			},
			want: types.PermissionRead,
		},
		{
			name: "unrelated restriction is outside subtree",
			rules: []types.PathPermission{
				{Path: ptr("elsewhere"), Subject: group, Permission: types.PermissionReadWrite, Policy: types.PolicyReject},
				{Path: &locked, Subject: group, Permission: types.PermissionRead, Policy: types.PolicyAccept},
			},
			want: types.PermissionReadWrite,
		},
		{
			name: "read and write restricted on separate branches",
			rules: []types.PathPermission{
				{Path: &locked, Subject: group, Permission: types.PermissionWrite, Policy: types.PolicyReject},
				{Path: &public, Subject: group, Permission: types.PermissionRead, Policy: types.PolicyReject},
			},
			want: types.PermissionEmpty,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules := append([]types.PathPermission{
				{Path: &root, Subject: group, Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
			}, tt.rules...)
			pm := NewPermMap(rules).Filter(types.Principal{User: types.User{
				Username: "alice", Groups: []types.Group{{Name: "users"}},
			}})
			got, defined := pm.ResolveDescendant(folder)
			if !defined || got != tt.want {
				t.Fatalf("ResolveDescendant(%q) = %v, %v; want %v, true", folder, got, defined, tt.want)
			}
		})
	}
}

func newPermItem(path, subject string, perm types.Permission, policy uint8) *pathPermItem {
	p := path
	return &pathPermItem{
		PathPermission: types.PathPermission{
			Path:       &p,
			Subject:    subject,
			Permission: perm,
			Policy:     policy,
		},
		depth: PathDepth(path),
	}
}

// TestResolveAcceptedPermissions covers the merge semantics directly:
// items are processed from highest to lowest priority (depth desc, then
// user > group > anonymous, then reject before accept), and for every
// permission bit the highest-priority matching rule wins. A reject only
// blocks lower-priority accepts; it never revokes a bit already granted by
// a higher-priority accept.
func TestResolveAcceptedPermissions(t *testing.T) {
	grp := types.GroupSubject("g1")
	usr := types.UserSubject("alice")
	tests := []struct {
		name      string
		items     []*pathPermItem
		wantRead  bool
		wantWrite bool
	}{
		{
			name:      "empty",
			items:     nil,
			wantRead:  false,
			wantWrite: false,
		},
		{
			name:      "single accept rw",
			items:     []*pathPermItem{newPermItem("", types.AnySubject, types.PermissionReadWrite, types.PolicyAccept)},
			wantRead:  true,
			wantWrite: true,
		},
		{
			name:      "single reject only grants nothing",
			items:     []*pathPermItem{newPermItem("", types.AnySubject, types.PermissionReadWrite, types.PolicyReject)},
			wantRead:  false,
			wantWrite: false,
		},
		{
			name: "same path same subject reject wins over accept (policy order)",
			items: []*pathPermItem{
				newPermItem("a", types.AnySubject, types.PermissionReadWrite, types.PolicyAccept),
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			},
			wantRead:  true,
			wantWrite: false,
		},
		{
			name: "deeper reject blocks shallower accept",
			items: []*pathPermItem{
				newPermItem("", types.AnySubject, types.PermissionReadWrite, types.PolicyAccept),
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			},
			wantRead:  true,
			wantWrite: false,
		},
		{
			name: "deeper accept is not revoked by shallower reject",
			items: []*pathPermItem{
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyAccept),
				newPermItem("", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			},
			wantRead:  false,
			wantWrite: true,
		},
		{
			name: "user accept beats anonymous reject at same depth",
			items: []*pathPermItem{
				newPermItem("a", usr, types.PermissionWrite, types.PolicyAccept),
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			},
			wantRead:  false,
			wantWrite: true,
		},
		{
			name: "user reject beats anonymous accept at same depth",
			items: []*pathPermItem{
				newPermItem("a", usr, types.PermissionWrite, types.PolicyReject),
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyAccept),
			},
			wantRead:  false,
			wantWrite: false,
		},
		{
			name: "group accept beats anonymous reject at same depth",
			items: []*pathPermItem{
				newPermItem("a", grp, types.PermissionWrite, types.PolicyAccept),
				newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			},
			wantRead:  false,
			wantWrite: true,
		},
		{
			name: "user reject beats group accept at same depth",
			items: []*pathPermItem{
				newPermItem("a", usr, types.PermissionWrite, types.PolicyReject),
				newPermItem("a", grp, types.PermissionWrite, types.PolicyAccept),
			},
			wantRead:  false,
			wantWrite: false,
		},
		{
			name: "bits accumulate from different rules",
			items: []*pathPermItem{
				newPermItem("a", types.AnySubject, types.PermissionRead, types.PolicyAccept),
				newPermItem("", types.AnySubject, types.PermissionWrite, types.PolicyAccept),
			},
			wantRead:  true,
			wantWrite: true,
		},
		{
			name: "reject one bit keeps the other",
			items: []*pathPermItem{
				newPermItem("a", types.AnySubject, types.PermissionReadWrite, types.PolicyAccept),
				newPermItem("a", types.AnySubject, types.PermissionRead, types.PolicyReject),
			},
			wantRead:  false,
			wantWrite: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveAcceptedPermissions(tt.items)
			if got.Readable() != tt.wantRead {
				t.Errorf("Readable() = %v, want %v", got.Readable(), tt.wantRead)
			}
			if got.Writable() != tt.wantWrite {
				t.Errorf("Writable() = %v, want %v", got.Writable(), tt.wantWrite)
			}
		})
	}
}

// TestResolveAcceptedPermissions_OrderIndependent ensures the result does not
// depend on the input order, because the function sorts items by priority.
func TestResolveAcceptedPermissions_OrderIndependent(t *testing.T) {
	build := func() []*pathPermItem {
		return []*pathPermItem{
			newPermItem("", types.AnySubject, types.PermissionReadWrite, types.PolicyAccept),
			newPermItem("a", types.AnySubject, types.PermissionWrite, types.PolicyReject),
			newPermItem("a", types.UserSubject("alice"), types.PermissionWrite, types.PolicyAccept),
		}
	}
	forward := resolveAcceptedPermissions(build())

	reversed := build()
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	backward := resolveAcceptedPermissions(reversed)

	if forward != backward {
		t.Errorf("result depends on input order: forward=%v backward=%v", forward, backward)
	}
	// user accept at depth 1 wins over anonymous reject at depth 1 -> writable.
	if !forward.Writable() || !forward.Readable() {
		t.Errorf("want read+write, got %v", forward)
	}
}

// Same usage as permission_wrapper: Filter(session) first to get current user's PermMap, then ResolvePath/ResolveDescendant.
func TestPermMap_FilterThenResolve(t *testing.T) {
	root := ""
	perms := []types.PathPermission{
		{Path: &root, Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		{Path: ptr("driveA"), Subject: types.AnySubject, Permission: types.PermissionRead, Policy: types.PolicyAccept},
		{Path: ptr("driveA/docs"), Subject: types.UserSubject("alice"), Permission: types.PermissionReadWrite, Policy: types.PolicyAccept},
	}
	pm := NewPermMap(perms)

	// Anonymous: can only read root and driveA, cannot write driveA/docs (no alice subject).
	sessionAnon := types.Principal{AuthType: types.AuthTypeNone}
	f := pm.Filter(sessionAnon)
	if f.ResolvePath("").Readable() != true || f.ResolvePath("driveA").Readable() != true {
		t.Errorf("anonymous: root and driveA should be readable")
	}
	if f.ResolvePath("driveA/docs").Writable() {
		t.Errorf("anonymous: driveA/docs should not be writable")
	}

	// alice: driveA/docs is read-write.
	sessionAlice := types.Principal{User: types.User{Username: "alice", Groups: nil}}
	f = pm.Filter(sessionAlice)
	if !f.ResolvePath("driveA/docs").Writable() {
		t.Errorf("alice: driveA/docs should be writable")
	}

	// requireDescendant semantics: path itself and all descendants must satisfy the permission.
	dp, defined := f.ResolveDescendant("driveA")
	if !defined {
		t.Fatal("driveA should have descendants")
	}
	// docs grants write, but driveA itself remains read-only.
	if dp.Writable() {
		t.Errorf("alice ResolveDescendant(driveA): want read-only intersection, got %v", dp)
	}
}
