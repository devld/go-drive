// Package pack shares ZIP selection handling between drive and archive downloads.
package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"go-drive/common/utils"
	"slices"
	"strings"
)

type Selection struct {
	Name  string
	Paths []string
}

// New takes ownership of a non-empty list of normalized paths. Pick the name
// before sorting so root downloads follow the order in the request.
func New(dir string, paths []string) Selection {
	name := utils.PathBase(dir)
	if name == "" {
		name = utils.PathBase(paths[0])
		for _, member := range paths[1:] {
			if member != paths[0] {
				name += "_" + utils.PathBase(member)
				break
			}
		}
	}
	slices.Sort(paths)
	return Selection{Name: name + ".zip", Paths: slices.Compact(paths)}
}

// Key includes the download name because it is stored alongside the ZIP.
// Neither drive nor archive paths can contain NUL.
func (s Selection) Key() string {
	sum := sha256.Sum256([]byte(s.Name + "\x00" + strings.Join(s.Paths, "\x00")))
	return hex.EncodeToString(sum[:])
}
