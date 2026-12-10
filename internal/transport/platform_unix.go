//go:build !windows

package transport

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const defaultTransport = transportUnix

// lastSocketBase is the short directory a socket goes under when $XDG_RUNTIME_DIR and the temp
// directory are missing or too long: jk-<uid> in it is made owner-only and refused if another user
// has it.
const lastSocketBase = "/tmp"

// tryLock takes an exclusive advisory lock on path without blocking. ok is false when another
// process (or another open file in this one) holds it.
func tryLock(path string) (f *os.File, ok bool, err error) {
	f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

func unlock(f *os.File) {
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}

// ensurePrivateDir makes dir (and parents) and checks it is a real directory this user owns with
// no group or other access, tightening the mode when it is ours.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("%s is open to other users: %w", dir, err)
		}
	}
	return nil
}

// checkPrivateDir fails unless dir is a real directory (not a link) this user owns with no group
// or other access. Unlike ensurePrivateDir it creates and changes nothing: a client's check.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", dir)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is open to other users (mode %o)", dir, fi.Mode().Perm())
	}
	return nil
}

// ownedByMe fails unless this user owns path.
func ownedByMe(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", path)
	}
	return nil
}

// openDaemonFile opens a daemon file for reading; a link in its place is refused (ELOOP), as
// another user's would be.
func openDaemonFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

// openedByMe fails unless this user owns the file f is open on.
func openedByMe(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s belongs to another user", f.Name())
	}
	return nil
}

// restrictSocket makes a bound socket file owner-only.
func restrictSocket(path string) error { return os.Chmod(path, 0o600) }

// detach puts the spawned daemon in its own session, so the terminal's signals and hangup do not
// reach it.
func detach(cmd *exec.Cmd) (func(), error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return func() {}, nil
}

// isRefused reports a connect error that means nothing listens there.
func isRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) ||
		errors.Is(err, syscall.ENOTSOCK)
}

// restrictFile is a no-op on POSIX: the file was created 0600.
func restrictFile(string) error { return nil }

// restrictDaemonSecret is a no-op on POSIX: the file was created 0600 and there is no UAC split token.
func restrictDaemonSecret(string) error { return nil }

// elevatedDaemonError is nil on POSIX: there is no UAC elevation boundary within one uid.
func elevatedDaemonError(DaemonPaths, string, error) error { return nil }

// elevatedTransport is nil on POSIX: every transport is open to the same uid alike.
func elevatedTransport(string) error { return nil }

// deleting is false: a Unix file goes from its directory at once when it is removed.
func deleting(error) bool { return false }

// isReset reports whether err is the peer resetting the connection.
func isReset(err error) bool { return errors.Is(err, syscall.ECONNRESET) }
