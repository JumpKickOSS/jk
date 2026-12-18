//go:build !windows

package release

import "path"

// linkAlias places alias next to target inside the home's binDir: a relative symlink on Unix so it
// moves with the home and follows target updates, falling back to a hardlink and then a copy.
func (h *homeFS) linkAlias(binDir, target, alias string) error {
	dst := path.Join(binDir, alias)
	tmp := path.Join(binDir, "."+alias+".new-"+tempSuffix())
	if err := h.root.Symlink(target, fromSlash(tmp)); err == nil {
		return h.placeFile(tmp, dst)
	}
	src := path.Join(binDir, target)
	if err := h.root.Link(fromSlash(src), fromSlash(tmp)); err == nil {
		return h.placeFile(tmp, dst)
	}
	return h.copyIn(src, dst, "")
}
