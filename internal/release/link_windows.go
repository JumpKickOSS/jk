//go:build windows

package release

import (
	"os"
	"path/filepath"
)

// linkAlias places alias next to target inside binDir: a hardlink on Windows (so it carries
// target's Authenticode signature and needs no symlink privilege), falling back to a copy when the
// filesystem does not support hardlinks. Any existing alias is moved aside first so a running
// executable keeps its file and a hardlink to an earlier version is replaced.
func linkAlias(binDir, target, alias string) error {
	src := filepath.Join(binDir, target)
	dst := filepath.Join(binDir, alias)
	tmp := dst + ".new"
	_ = os.Remove(tmp)
	if err := os.Link(src, tmp); err != nil {
		return replace(src, dst)
	}
	if _, err := os.Stat(dst); err == nil {
		old := dst + ".old"
		_ = os.Remove(old)
		if err := renameHeld(dst, old); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return renameHeld(tmp, dst)
}
