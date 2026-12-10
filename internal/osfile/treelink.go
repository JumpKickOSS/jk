package osfile

import (
	"io/fs"
	"os"
)

// ReadTreeLink reports the link a tree holds at p, whose Lstat mode is mode: a symbolic link's
// target as written, or, on Windows, a directory junction's target (absolute, as the system
// reads it back) with junction set. ok is false for anything else (a file, a directory, another
// kind of reparse point).
func ReadTreeLink(p string, mode fs.FileMode) (target string, junction, ok bool, err error) {
	if mode&fs.ModeSymlink != 0 {
		t, err := os.Readlink(p)
		return t, false, err == nil, err
	}
	if mode&fs.ModeIrregular == 0 {
		return "", false, false, nil
	}
	t, ok := readJunction(p)
	return t, ok, ok, nil
}

// MakeJunction makes a directory junction at link (which must not exist) leading to target, an
// absolute path, as a package manager makes one on Windows for a workspace package: no privilege
// needed, unlike a symbolic link. Elsewhere it is errors.ErrUnsupported (a symbolic link stands
// for it there).
func MakeJunction(target, link string) error { return makeJunction(target, link) }
