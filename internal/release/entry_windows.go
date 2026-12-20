package release

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"jumpkick.build/jk/internal/osfile"
)

// checkHomeLink fails when the home, as it was named, is a reparse point (a junction, a symbolic
// link): an entry point runs and installs only into a home that is its own directory. A home not
// there yet passes.
func checkHomeLink(p string) error {
	err := checkReparse(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// checkReparse fails when p is a reparse point (a junction, a symbolic link, a mount point).
func checkReparse(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a reparse point (a junction or a link): jk runs only a home whose directories and jk.exe are its own; make it a plain directory (or set JK_HOME to one)", p)
	}
	return nil
}

// checkOwned fails when a path is a reparse point, or its owner is neither the process token's
// user nor the token's default owner (BUILTIN\Administrators for an elevated administrator, which
// owns what such a process creates: osfile.OwnedByMe). Windows has no mode check here.
func checkOwned(paths ...string) error {
	for _, p := range paths {
		if err := checkReparse(p); err != nil {
			return err
		}
		if err := osfile.OwnedByMe(p); err != nil {
			return fmt.Errorf("%v: jk runs only a home its user owns; set JK_HOME to a home of your own", err)
		}
	}
	return nil
}

// checkAncestors checks nothing on Windows: a directory's ACL, not its owner, says who may change
// it, and the home's own directories are checked (checkOwned).
func checkAncestors(dir, home string) error { return nil }
