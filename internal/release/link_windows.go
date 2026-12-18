package release

import "path"

// linkAlias places alias next to target inside the home's binDir: a hardlink on Windows (so it
// carries target's Authenticode signature and needs no symlink privilege), falling back to a copy
// when the filesystem does not support hardlinks. placeFile moves any alias there aside, so a
// running executable keeps its file and a hardlink to an earlier version is replaced.
func (h *homeFS) linkAlias(binDir, target, alias string) error {
	src := path.Join(binDir, target)
	dst := path.Join(binDir, alias)
	tmp := path.Join(binDir, "."+alias+".new-"+tempSuffix())
	if err := h.root.Link(fromSlash(src), fromSlash(tmp)); err != nil {
		return h.copyIn(src, dst, "")
	}
	return h.placeFile(tmp, dst)
}
