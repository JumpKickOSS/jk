//go:build !windows

package release

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// euid is the effective user an entry point checks a home against (a test's stand-in for another).
var euid = os.Geteuid

// statPath is p's owner and mode, not followed when a link (a test's stand-in for another owner).
var statPath = func(p string) (uid int, mode os.FileMode, err error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, fmt.Errorf("%s: its owner cannot be read", p)
	}
	return int(st.Uid), fi.Mode(), nil
}

// mkdirHome makes home and the directories above it that are missing (0755).
func mkdirHome(home string) error { return os.MkdirAll(home, 0o755) }

// GiveHomeToUser does nothing on Unix: what a process makes is its effective user's.
func GiveHomeToUser(string) error { return nil }

// checkHomeLink checks the home as it was named: nothing on Unix, where a home named through a
// link is the directory it leads to (checked at its real path).
func checkHomeLink(string) error { return nil }

// checkOwned fails unless every path is owned by the effective user and writable by no one else:
// root never runs or installs into another user's home, and no other user can change what an
// entry point runs. One error names every path that fails, and one remedy covers them all.
func checkOwned(paths ...string) error {
	me := euid()
	var foreign, open []string
	for _, p := range paths {
		uid, mode, err := statPath(p)
		if err != nil {
			return err
		}
		switch {
		case uid != me:
			foreign = append(foreign, fmt.Sprintf("%s (user %d)", p, uid))
		case mode.Perm()&0o022 != 0:
			open = append(open, fmt.Sprintf("%s (mode %04o)", p, mode.Perm()))
		}
	}
	switch {
	case len(foreign) > 0 && me == 0:
		return refuse("%s belong to another user, and this jk runs as root: root never runs or installs into another user's jk home; run jk as that user, or set JK_HOME to a home root owns",
			strings.Join(foreign, ", "))
	case len(foreign) > 0:
		return refuse("%s belong to another user, not to this user (%d): jk runs only a home its user owns; run jk as its owner, or set JK_HOME to a home of your own",
			strings.Join(foreign, ", "), me)
	case len(open) > 0:
		return refuse("%s writable by its group or by others: only its owner may change what jk runs; chmod go-w %s",
			strings.Join(open, ", "), strings.Join(paths, " "))
	}
	return nil
}

// checkAncestors fails unless dir and every directory above it is owned by the effective user or
// root, and writable by no one else unless sticky (ssh's StrictModes rule): no other user can
// rename the home's directory, or put another in its place. As root only root's directories pass.
// home names the home in the message.
func checkAncestors(dir, home string) error {
	me := euid()
	for p := dir; ; {
		uid, mode, err := statPath(p)
		if err != nil {
			return err
		}
		switch {
		case uid != me && uid != 0 && me == 0:
			return refuse("%s, above the jk home %s, belongs to user %d, and this jk runs as root: root never makes or runs a home under a directory another user can change; run jk as that user, or set JK_HOME to a home under root's own directories", p, home, uid)
		case uid != me && uid != 0:
			return refuse("%s, above the jk home %s, belongs to user %d: another user could put another home in its place; set JK_HOME to a home under directories only you (or root) can change", p, home, uid)
		case mode.Perm()&0o022 != 0 && mode&os.ModeSticky == 0:
			return refuse("%s, above the jk home %s, is writable by its group or by others (mode %04o) and not sticky: another user could put another home in its place; chmod go-w %s, or set JK_HOME to a home under directories only you (or root) can change", p, home, mode.Perm(), p)
		}
		up := filepath.Dir(p)
		if up == p {
			return nil
		}
		p = up
	}
}
