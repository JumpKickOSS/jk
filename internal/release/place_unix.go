//go:build !windows

package release

// placeFile moves tmp onto dst in one rename: a program running from dst keeps its file.
func (h *homeFS) placeFile(tmp, dst string) error {
	return h.refused(dst, h.root.Rename(fromSlash(tmp), fromSlash(dst)))
}

// syncDir makes the entries of the home's directory dir durable (a rename or a removal in it).
func (h *homeFS) syncDir(dir string) error {
	d, err := h.root.Open(fromSlash(dir))
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}
