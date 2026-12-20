//go:build !windows

package release

import (
	"fmt"
	"os"
	"syscall"
)

// euid is the effective user an entry point checks a home against (a test's stand-in for another).
var euid = os.Geteuid

// checkHomeLink checks the home as it was named: nothing on Unix, where a home named through a
// link is the directory it leads to (checked by checkEntryPath at its real path).
func checkHomeLink(string) error { return nil }

// checkEntryPath fails unless p (not followed when a link) is owned by the effective user and
// writable by no one else: root never runs or installs into another user's home, and no other
// user can change what an entry point runs.
func checkEntryPath(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: its owner cannot be read", p)
	}
	me := euid()
	switch {
	case int(st.Uid) != me && me == 0:
		return fmt.Errorf("%s belongs to user %d, and this jk runs as root: root never runs another user's jk; run jk as that user, or set JK_HOME to a home root owns", p, st.Uid)
	case int(st.Uid) != me:
		return fmt.Errorf("%s belongs to user %d, not to this user (%d): jk runs only a home its user owns; run jk as its owner, or set JK_HOME to a home of your own", p, st.Uid, me)
	case fi.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("%s is writable by its group or by others (mode %04o): only its owner may change what jk runs; chmod go-w %s", p, fi.Mode().Perm(), p)
	}
	return nil
}
