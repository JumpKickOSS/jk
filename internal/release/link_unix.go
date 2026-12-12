//go:build !windows

package release

import (
	"os"
	"path/filepath"
)

// linkAlias places alias next to target inside binDir: a relative symlink on Unix so it moves with
// the home and follows target updates, falling back to a hardlink and then a copy.
func linkAlias(binDir, target, alias string) error {
	dst := filepath.Join(binDir, alias)
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err == nil {
		return renameHeld(tmp, dst)
	}
	src := filepath.Join(binDir, target)
	if err := os.Link(src, tmp); err == nil {
		return renameHeld(tmp, dst)
	}
	return replace(src, dst)
}
