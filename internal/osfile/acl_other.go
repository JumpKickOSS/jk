//go:build !windows

package osfile

import (
	"fmt"
	"os"
	"syscall"
)

// Access masks for [OpenToOthers]: on POSIX, the mode bits they stand for.
const (
	WriteAccess uint32 = 0o022 // group or other write
	ReadAccess  uint32 = 0o044 // group or other read
)

// OpenToOthers is nil when this user owns path and its mode grants its group and others none of
// mask (WriteAccess, ReadAccess); otherwise an error naming the file and who else may use it.
// Links are not followed.
func OpenToOthers(path string, mask uint32) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return modeOpenToOthers(fi, path, mask)
}

// OpenedToOthers is [OpenToOthers] of the file f is open on, read through its descriptor: what
// was checked is what f reads, whatever is renamed over its path meanwhile.
func OpenedToOthers(f *os.File, mask uint32) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return modeOpenToOthers(fi, f.Name(), mask)
}

func modeOpenToOthers(fi os.FileInfo, path string, mask uint32) error {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return &OpenError{Path: path, Principal: fmt.Sprintf("uid %d", st.Uid), Owner: true}
	}
	if uint32(fi.Mode().Perm())&mask != 0 {
		return &OpenError{Path: path, Principal: fmt.Sprintf("its group or others (mode %v)", fi.Mode().Perm())}
	}
	return nil
}

// IsElevated is false outside Windows: POSIX has no split-token UAC elevation.
func IsElevated() bool { return false }

// MkdirPrivate makes dir (and parents) 0700 (the umask may only take more away). On Windows it
// also gives a directory this user owns a protected owner-only DACL.
func MkdirPrivate(dir string) error { return os.MkdirAll(dir, 0o700) }

// OwnerOnlyAdvice is the command that makes path owner-only, for a refusal's message.
func OwnerOnlyAdvice(path string) string {
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		return "chmod 700 " + path
	}
	return "chmod 600 " + path
}
