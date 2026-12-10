//go:build windows

package transport

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"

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

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// detach starts the daemon without a console and in its own process group, so Ctrl-C in the
// spawning console does not reach it. A client that runs elevated (an elevated terminal, an
// administrator's OpenSSH session, a CI runner) starts it with the token the same user's
// unelevated processes get (osfile.DeElevatedToken): jkd runs every build, test and tool, and none
// of them should run as Administrator because the terminal that started jkd did. When that token
// cannot be made the spawn fails with the reason rather than starting an elevated jkd: one would
// run everything elevated and turn away every unelevated client. The cleanup closes the token
// once cmd.Start has returned.
func detach(cmd *exec.Cmd) (func(), error) {
	attr := &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup, HideWindow: true}
	cmd.SysProcAttr = attr
	tok, err := osfile.DeElevatedToken()
	if err != nil {
		return nil, fmt.Errorf("an elevated jk starts jkd unelevated and could not: %w; run jk from a terminal that is not elevated", err)
	}
	if tok == 0 {
		return func() {}, nil
	}
	attr.Token = syscall.Token(tok)
	return func() { _ = tok.Close() }, nil
}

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

// elevatedDaemonError explains a token this unelevated client may not read (err, a permission
// error): an elevated jkd labels it High NO_READ_UP so the user's unelevated processes cannot
// drive a daemon that runs as Administrator. When nothing listens at addr the token is a dead
// elevated jkd's, and errNoAnswer lets Dial spawn an unelevated one, which removes it once it
// holds the election; when something does, the elevated jkd is alive and the client is refused.
// The lock is not probed: taking it for an instant would make a jkd starting at that moment lose
// its election. nil when this does not apply.
func elevatedDaemonError(p DaemonPaths, addr string, err error) error {
	if osfile.IsElevated() || !errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if !isLoopback(addr) {
		return fmt.Errorf("transport: endpoint %q is not a loopback address", addr)
	}
	c, derr := net.DialTimeout("tcp", addr, time.Second)
	if derr != nil {
		return fmt.Errorf("%w: the token of an elevated jkd that is gone: %w", errNoAnswer, err)
	}
	c.Close()
	who := "jkd"
	if pid := ReadPID(p); pid > 0 {
		who = fmt.Sprintf("jkd (pid %d)", pid)
	}
	return &refusedError{why: who + " runs elevated and serves no unelevated jk; stop it from an elevated terminal (jk daemon stop)"}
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
