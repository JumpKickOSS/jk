//go:build windows

package transport

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

const defaultTransport = transportTCP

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

// ensurePrivateDir makes dir and checks it is a real directory this user owns, then gives it a
// protected DACL granting this user alone full access, inherited by what is made inside: on a
// drive other users can write, a directory they planted (or opened) would let them plant an
// endpoint and token and answer this user's clients.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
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

func restrictSocket(string) error { return nil }

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// detach starts the daemon without a console and in its own process group, so Ctrl-C in the
// spawning console does not reach it. When an elevated client spawns jkd (an administrator's
// elevated terminal or OpenSSH session), it passes a Medium-integrity LUA token so jkd runs
// unprivileged for this user instead of inheriting Administrator rights. The returned cleanup
// closes that token handle once cmd.Start has returned.
func detach(cmd *exec.Cmd) func() {
	attr := &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup, HideWindow: true}
	var cleanup func()
	if tok, err := osfile.DeElevatedToken(); err == nil && tok != 0 {
		attr.Token = syscall.Token(tok)
		cleanup = func() { _ = tok.Close() }
	}
	cmd.SysProcAttr = attr
	if cleanup == nil {
		return func() {}
	}
	return cleanup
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

// elevatedDaemonError interprets a permission error reading p.Token from an unelevated client:
// when the election lock is free the token is stale from a dead elevated jkd (return errNoAnswer
// so Dial spawns an unelevated replacement); when a live elevated jkd holds the lock, refuse
// Medium->High escalation with an actionable message.
func elevatedDaemonError(p DaemonPaths, err error) error {
	if osfile.IsElevated() || !errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if f, ok, lerr := tryLock(p.Lock); lerr == nil && ok {
		unlock(f)
		return fmt.Errorf("%w: stale elevated daemon token: %w", errNoAnswer, err)
	}
	if pid := ReadPID(p); pid > 0 {
		return fmt.Errorf("transport: jkd (pid %d) is running elevated; an unelevated jk will not connect to it — stop it from an elevated terminal (jk daemon stop), or install the user service (jk daemon install-service)", pid)
	}
	return fmt.Errorf("transport: jkd is running elevated; an unelevated jk will not connect to it — stop it from an elevated terminal (jk daemon stop), or install the user service (jk daemon install-service)")
}
