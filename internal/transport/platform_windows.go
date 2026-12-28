//go:build windows

package transport

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

const defaultTransport = transportTCP

// lastSocketBase is empty: Windows has no short fixed directory for the (opt-in) unix transport.
const lastSocketBase = ""

// tryLock takes an exclusive lock on path without blocking. ok is false when another process
// holds it.
func tryLock(path string) (f *os.File, ok bool, err error) {
	f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	ol := new(windows.Overlapped)
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if osfile.IsElevated() {
		_ = osfile.MakeOwnerOnly(path, false)
	}
	return f, true, nil
}

func unlock(f *os.File) {
	ol := new(windows.Overlapped)
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
	_ = f.Close()
}

// ensureHome makes the jk home, its user's alone, or closes one that others have rights in. Outside a
// user's profile a folder inherits them for everyone who can log in (C:\ grants Authenticated Users
// modify), and what jk keeps in the home (the history, the cache, its own executable) would have them
// too. What is made in the home inherits its rights, so this is one check of one folder; closing a home
// that an installer or an earlier start made hands the new rights down to what is in it, once. A home
// that someone else owns, or that is a volume's root, is left as it is.
func ensureHome(home string) error {
	if err := osfile.MkdirAllMine(home); err != nil || filepath.Dir(home) == home {
		return err
	}
	return osfile.MkdirPrivate(home)
}

// ensurePrivateDir makes dir (what it makes this user owns, an elevated client's first run in a
// new home included) and checks it is a real directory this user owns, then gives it a
// protected DACL granting this user alone full access, inherited by what is made inside: on a
// drive other users can write, a directory they planted (or opened) would let them plant an
// endpoint and token and answer this user's clients.
func ensurePrivateDir(dir string) error {
	if err := osfile.MkdirAllMine(dir); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if err := osfile.OwnedByMe(dir); err != nil {
		return err
	}
	return osfile.MakeOwnerOnly(dir, true)
}

// checkPrivateDir fails unless dir is a real directory (not a link) this user owns that grants no
// one else any access, as a POSIX directory with no group or other bits. It creates and changes
// nothing: a client's check.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if err := osfile.OwnedByMe(dir); err != nil {
		return err
	}
	if err := osfile.OpenToOthers(dir, osfile.ReadAccess|osfile.WriteAccess); err != nil {
		return fmt.Errorf("%w: the daemon makes it owner-only when it starts", err)
	}
	return nil
}

// ownedByMe fails unless path's owner is this user (osfile.OwnedByMe).
func ownedByMe(path string) error { return osfile.OwnedByMe(path) }

// openDaemonFile opens a daemon file for reading, sharing delete (osfile.Open).
func openDaemonFile(path string) (*os.File, error) { return osfile.Open(path) }

// openedByMe fails unless the owner of the file f is open on is this user (osfile.OpenedByMe).
func openedByMe(f *os.File) error { return osfile.OpenedByMe(f) }

func restrictSocket(string) error { return nil }

// deleting reports whether err may be a file in the middle of its deletion: until the last
// handle to it closes (another reader's, an antivirus scan's), its name stays and every open of
// it is denied.
func deleting(err error) bool { return errors.Is(err, windows.ERROR_ACCESS_DENIED) }

// isReset reports whether err is the peer resetting (or aborting) the connection.
func isReset(err error) bool {
	return errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, windows.WSAECONNABORTED) ||
		errors.Is(err, syscall.ECONNRESET)
}

func isRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, os.ErrNotExist)
}

// restrictFile makes path owner-only: owned by the current user (not BUILTIN\Administrators when
// an elevated process writes it) with a protected DACL granting the current user alone full access.
func restrictFile(path string) error { return osfile.MakeOwnerOnly(path, false) }

// restrictDaemonSecret restricts a daemon authentication secret (jkd.token, jkd.http-token): when
// jkd itself runs elevated, a High Mandatory Integrity Label with NO_READ_UP blocks unelevated
// processes of the same user from reading the secret and escalating through jkd.
func restrictDaemonSecret(path string) error {
	if osfile.IsElevated() {
		return osfile.RestrictToElevated(path)
	}
	return osfile.MakeOwnerOnly(path, false)
}

// checkSecret fails unless the daemon token f is open on is one an elevated jkd wrote, when p's
// daemon is the elevated one: it carries the High integrity label with no read-up
// (restrictDaemonSecret), which a process of lower integrity can neither read nor put on a file.
// The user's unelevated processes may write in the daemon directory; one that wrote the elevated
// daemon's endpoint and token would otherwise be handed the elevated client's requests.
func checkSecret(p DaemonPaths, f *os.File) error {
	if !p.Elevated {
		return nil
	}
	if err := osfile.ElevatedOnly(f); err != nil {
		return fmt.Errorf("%w; it is not an elevated jkd's: remove it", err)
	}
	return nil
}

// elevatedTransport refuses the unix transport to an elevated daemon: a socket has no token an
// unelevated process of the same user cannot read, so it would let every such process drive a
// daemon that runs as Administrator.
func elevatedTransport(kind string) error {
	if kind == transportUnix && osfile.IsElevated() {
		return errors.New("transport: an elevated jkd serves only loopback TCP, whose token unelevated processes cannot read; unset JK_DAEMON_TRANSPORT")
	}
	return nil
}
