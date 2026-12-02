//go:build windows

package transport

import (
	"errors"
	"fmt"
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
// spawning console does not reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup, HideWindow: true}
}

func isRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, os.ErrNotExist)
}

// restrictFile gives path a protected DACL that grants the current user, and no one else, full
// access, so a secret written into it next is owner-only whatever its directory inherits.
func restrictFile(path string) error { return osfile.RestrictFile(path) }
