package release

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
		return refuse("%s is a reparse point (a junction or a link): jk runs only a home whose directories and jk.exe are its own; make it a plain directory (or set JK_HOME to one)", p)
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
		owner, mine, err := osfile.OwnerOf(p)
		if err != nil {
			return err
		}
		if !mine {
			return refuse("%s belongs to %s, not to this user: jk runs only a home its user owns; make this user its owner (takeown /f \"%s\" /r /d y, in a prompt run as this user) or set JK_HOME to a home of your own", p, owner, p)
		}
	}
	return nil
}

// mkdirHome makes home and the directories above it that are missing, this user their owner
// (osfile.MkdirAllMine: an elevated process would leave them BUILTIN\Administrators').
func mkdirHome(home string) error { return osfile.MkdirAllMine(home) }

// GiveHomeToUser makes this user the owner of everything in home an elevated administrator's jk
// made (osfile.GiveToMe): the install of an elevated prompt is then the user's, which the same
// user's jk without elevation runs. Without elevation it does nothing.
func GiveHomeToUser(home string) error {
	if !osfile.IsElevated() {
		return nil
	}
	return filepath.WalkDir(home, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return osfile.GiveToMe(p)
	})
}

// checkAncestors checks nothing on Windows: a directory's ACL, not its owner, says who may change
// it, and the home's own directories are checked (checkOwned).
func checkAncestors(dir, home string) error { return nil }
