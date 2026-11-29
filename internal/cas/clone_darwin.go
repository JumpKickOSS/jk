//go:build darwin

package cas

import (
	"os"

	"golang.org/x/sys/unix"
)

// cloneFile creates dst, which must not exist, as an APFS clone of src. The clone takes src's
// mode, so it is reset to 0600 for the caller to set its own.
func cloneFile(src, dst string) error {
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err != nil {
		return err
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		os.Remove(dst)
		return err
	}
	return nil
}
