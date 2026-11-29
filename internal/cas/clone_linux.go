//go:build linux

package cas

import (
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile creates dst, which must not exist, as a reflink of src (FICLONE: btrfs, XFS,
// bcachefs and others). On a filesystem that cannot, it removes dst and returns the error, and
// the caller copies.
func cloneFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	err = unix.IoctlFileClone(int(out.Fd()), int(in.Fd()))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}
