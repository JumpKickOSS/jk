package release

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// checkHomeLink fails when the home, as it was named, is a reparse point (a junction, a symbolic
// link): an entry point runs and installs only into a home that is its own directory. A home not
// there yet passes.
func checkHomeLink(p string) error {
	err := checkEntryPath(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// checkEntryPath fails when p is a reparse point (a junction, a symbolic link, a mount point): what
// an entry point runs must be reached through no redirection. Windows has no owner or mode check
// here.
func checkEntryPath(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s is a reparse point (a junction or a link): jk runs only a home whose directories and jk.exe are its own; make it a plain directory (or set JK_HOME to one)", p)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a link: jk runs only a home whose directories and jk.exe are its own; make it a plain directory (or set JK_HOME to one)", p)
	}
	return nil
}
