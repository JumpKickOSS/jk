//go:build unix

package cas

import (
	"os"

	"jumpkick.build/jk/internal/osfile"
)

// blobMode is owner read-only: owner-only like everything jk keeps, and read-only so a write
// through a hard link (see CloneLinkOrCopy) fails rather than corrupting the store.
const blobMode os.FileMode = 0o400

// linksAllowed: blobs are read-only here, so a link is guarded against in-place writes.
const linksAllowed = true

// chmodCreated gives a file this package just created (0600, or perm, before the umask) the mode
// perm.
func chmodCreated(path string, perm os.FileMode) error { return os.Chmod(path, perm) }

// tightenDir drops group and other bits from an existing directory.
func tightenDir(dir string) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, fi.Mode().Perm()&0o700|0o700)
	}
	return nil
}

func removeFile(path string) error { return os.Remove(path) }

// replaceFile renames src over dst. POSIX rename replaces atomically even while dst is open.
func replaceFile(src, dst string) error { return osfile.Refused(dst, os.Rename(src, dst)) }

// syncDir makes the entries of dir durable (a rename into it).
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

// syncFile syncs the file at path through a read-only handle.
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }
