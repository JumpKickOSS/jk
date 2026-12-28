package release

// placeFile moves tmp onto dst. A rename replaces dst in one step (MoveFileEx with
// MOVEFILE_REPLACE_EXISTING) unless a process runs from dst: Windows renames an executable in use
// but neither replaces nor deletes it. Then dst goes aside first, under a name of its own
// (<dst>.old-<n>), and tmp is renamed in: the one window with no dst is between those two renames.
// The activation's record is written before, so the next jk to start (jkx, a hardlink of its own,
// or the daemon still running from the aside) finishes it; and an installer run again repairs
// the home whatever it finds. Every aside no process holds any more is removed here, and by the
// recovery's and the cleanup's sweep.
func (h *homeFS) placeFile(tmp, dst string) error {
	if err := h.root.Rename(fromSlash(tmp), fromSlash(dst)); err == nil {
		h.sweepAsides(dst)
		return nil
	}
	if _, err := h.root.Lstat(fromSlash(dst)); err == nil {
		if err := h.renameHeld(dst, dst+".old-"+tempSuffix(), dst); err != nil {
			return err
		}
	}
	if err := h.renameHeld(tmp, dst, dst); err != nil {
		return err
	}
	h.sweepAsides(dst)
	return nil
}

func (h *homeFS) sweepAsides(dst string) {
	for _, o := range h.glob(dst + ".old-*") {
		_ = h.root.Remove(fromSlash(o)) // held by a process still running from it: removed by a later sweep
	}
}

// syncDir is nothing on Windows: a directory cannot be opened to flush, and NTFS journals its
// entries.
func (h *homeFS) syncDir(string) error { return nil }
