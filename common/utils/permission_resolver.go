package utils

import (
	"fmt"
	"go-drive/common/types"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/cases"
)

var rootPath = ""

var privilegedPermMap PermMap

func init() {
	privilegedPermMap = NewPermMap([]types.PathPermission{{
		ID:         0,
		Path:       &rootPath,
		Subject:    types.AnySubject,
		Permission: types.PermissionReadWrite,
		Policy:     types.PolicyAccept,
	}})
}

// PermMap keeps one folded index per subject. Each node retains the original
// spellings so only denials apply to all case variants.
type PermMap map[string]*permissionTree
type permissionTree = PathTreeNode[permissionNode]
type permissionNode struct {
	rules       map[string]*pathPermItem
	deniedBelow types.Permission
}

var foldPermissionPath = cases.Fold()

func NewPermMap(permissions []types.PathPermission) PermMap {
	result := make(PermMap)
	// As before, the last rule for the same subject and exact path wins.
	for _, p := range slices.Backward(permissions) {
		tree := result[p.Subject]
		if tree == nil {
			tree = NewPathTreeNodeNonLock[permissionNode]("")
			result[p.Subject] = tree
		}
		path := CleanPath(*p.Path)
		key := foldPermissionPath.String(path)
		node := tree.Create(key)
		if node.Data.rules[path] != nil {
			continue
		}
		if node.Data.rules == nil {
			node.Data.rules = make(map[string]*pathPermItem)
		}
		node.Data.rules[path] = &pathPermItem{PathPermission: p, depth: PathDepth(path)}
		if p.IsReject() {
			tree.GetCb(key, func(parent *permissionTree) {
				if parent != node {
					parent.Data.deniedBelow |= p.Permission
				}
			})
		}
	}
	return result
}

func (pm PermMap) filter(subjects []string) PermMap {
	result := make(PermMap, len(subjects))
	for _, s := range subjects {
		if sp, ok := pm[s]; ok {
			result[s] = sp
		}
	}
	return result
}

func (pm PermMap) Filter(session types.Principal) PermMap {
	if session.HasUserGroup(types.AdminUserGroup) {
		return privilegedPermMap
	}
	return pm.filter(makeSubjects(session))
}

// ResolvePath applies exact grants and case-insensitive denials.
func (pm PermMap) ResolvePath(path string) types.Permission {
	path = CleanPath(path)
	key := foldPermissionPath.String(path)
	var items []*pathPermItem
	for _, tree := range pm {
		tree.GetCb(key, func(n *permissionTree) {
			for rule, item := range n.Data.rules {
				if item.IsReject() || path == rule || isCleanPathParent(path, rule) {
					items = append(items, item)
				}
			}
		})
	}
	return resolveAcceptedPermissions(items)
}

// ResolveDescendant returns permissions shared by the configured paths. When
// a grant overrides a denial, unconfigured case variants still need checking.
func (pm PermMap) ResolveDescendant(path string) (types.Permission, bool) {
	paths := make(map[string]struct{})
	path = CleanPath(path)
	key := foldPermissionPath.String(path)
	for _, tree := range pm {
		node, _ := tree.Get(key)
		if node == nil {
			continue
		}
		node.Visit(func(n *permissionTree) {
			for rule, item := range n.Data.rules {
				if rule == path || isCleanPathParent(rule, path) {
					paths[rule] = struct{}{}
				} else if item.IsReject() {
					paths[descendantPermissionPath(path, rule)] = struct{}{}
				}
			}
		})
	}
	if len(paths) == 0 {
		return types.PermissionEmpty, false
	}
	result := types.PermissionReadWrite
	for rulePath := range paths {
		result &= pm.ResolvePath(rulePath)
		if result == types.PermissionEmpty {
			break
		}
	}
	return result, true
}

// HasDescendantDenial checks strict descendants, including denials overridden
// by an exact grant. The caller already checked the directory itself.
func (pm PermMap) HasDescendantDenial(path string, require types.Permission) bool {
	key := foldPermissionPath.String(CleanPath(path))
	for _, tree := range pm {
		node, _ := tree.Get(key)
		if node != nil && node.Data.deniedBelow&require != 0 {
			return true
		}
	}
	return false
}

// Keep the requested prefix so a folded denial cannot pick up an exact grant
// from a different spelling. Case folding can change the byte length of a name.
func descendantPermissionPath(prefix, rule string) string {
	suffix := rule
	for range strings.SplitSeq(prefix, "/") {
		_, suffix, _ = strings.Cut(suffix, "/")
	}
	if suffix == "" {
		return prefix
	}
	return prefix + "/" + suffix
}

type pathPermItem struct {
	types.PathPermission
	depth int
}

func (p pathPermItem) String() string {
	return fmt.Sprintf("%s,%s,%d,%d", *p.Path, p.Subject, p.Permission, p.Policy)
}

func makeSubjects(session types.Principal) []string {
	subjects := make([]string, 0, 3)
	subjects = append(subjects, types.AnySubject) // Anonymous
	if !session.IsAnonymous() {
		subjects = append(subjects, types.UserSubject(session.User.Username))
		if session.User.Groups != nil {
			for _, g := range session.User.Groups {
				subjects = append(subjects, types.GroupSubject(g.Name))
			}
		}
	}
	return subjects
}

func resolveAcceptedPermissions(items []*pathPermItem) types.Permission {
	sort.Slice(items, func(i, j int) bool { return pathPermissionLess(items[i], items[j]) })
	acceptedPermission := types.PermissionEmpty
	rejectedPermission := types.PermissionEmpty
	// items are sorted by priority (higher priority first), so the first
	// matched policy of a permission bit wins: a reject only blocks accepts
	// that are processed after it (lower priority), it never revokes a
	// permission already granted by a higher-priority accept.
	for _, item := range items {
		if item.IsAccept() {
			acceptedPermission |= item.Permission & ^rejectedPermission
		}
		if item.IsReject() {
			rejectedPermission |= item.Permission
		}
	}
	return acceptedPermission
}

func pathPermissionLess(a, b *pathPermItem) bool {
	if a.depth != b.depth {
		return a.depth > b.depth
	}
	if a.IsForAnonymous() != b.IsForAnonymous() {
		return b.IsForAnonymous()
	}
	if a.IsForUser() != b.IsForUser() {
		return a.IsForUser()
	}
	return a.Policy < b.Policy
}
