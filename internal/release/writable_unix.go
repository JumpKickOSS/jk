//go:build !windows

package release

import (
	"errors"

	"golang.org/x/sys/unix"
)

// canWrite asks whether this process may create files in dir (access(2), W_OK), creating nothing.
func canWrite(dir string) error {
	if err := unix.Access(dir, unix.W_OK); err != nil {
		if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EROFS) || errors.Is(err, unix.EPERM) {
			return errors.New("permission denied")
		}
		return err
	}
	return nil
}
