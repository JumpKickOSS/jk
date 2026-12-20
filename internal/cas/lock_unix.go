//go:build !windows

package cas

import (
	"errors"
	"io/fs"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// LockFile takes an exclusive advisory lock on path, creating it, and blocks until it has it.
// The lock belongs to the open file, so two lockers in one process exclude each other too.
func LockFile(path string) (func(), error) {
	unlock, _, err := lockPath(path, unix.LOCK_EX)
	return unlock, err
}

// TryLockFile is LockFile without the wait: ok is false, and nothing is held, while another
// holder has the lock.
func TryLockFile(path string) (unlock func(), ok bool, err error) {
	return lockPath(path, unix.LOCK_EX|unix.LOCK_NB)
}

// relockTries bounds how often TryLockFile opens path again after it found the file it locked
// unlinked meanwhile; LockFile, which waits, tries until it has the lock.
const relockTries = 100

// lockPath opens path (creating it) and locks it with how. The lock is kept only while path still
// names the file locked: RemoveLockFile unlinks a lock file nobody holds, and a file opened before
// that unlink and locked after it is no lock (another locker opens the new file at path), so it is
// let go and path opened again: without end for a blocking lock, relockTries times for a try.
func lockPath(path string, how int) (unlock func(), ok bool, err error) {
	for try := 0; ; try++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, false, err
		}
		if h := testHookLockOpened; h != nil {
			h(path)
		}
		err = flock(f, how)
		if err != nil {
			f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, false, nil
			}
			return nil, false, err
		}
		release := func() {
			_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
			f.Close()
		}
		if linked(f, path) {
			return release, true, nil
		}
		release()
		if how&unix.LOCK_NB != 0 && try == relockTries {
			return nil, false, errors.New(path + ": the lock file was removed under every lock taken on it")
		}
	}
}

func flock(f *os.File, how int) error {
	for {
		err := unix.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// linked reports whether path still names the file f has open.
func linked(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// RemoveLockFile removes the lock file at path when no holder has it (LockFile, TryLockFile):
// removed is false, and the file stays, while one does. It is unlinked while this call holds its
// lock and only if path still names the file locked; a locker that opened it before the unlink
// finds its file unlinked once it has the lock, and takes the new one at path instead (lockPath).
func RemoveLockFile(path string) (removed bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	if err := flock(f, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, nil
		}
		return false, err
	}
	defer unix.Flock(int(f.Fd()), unix.LOCK_UN)
	if !linked(f, path) {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}

// TryLockOpen is TryLockFile on f, a file the caller opened where it checked it is: ok is false
// while another holder has the lock. f stays open either way; unlock only releases the lock.
func TryLockOpen(f *os.File) (unlock func(), ok bool, err error) {
	err = flock(f, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }, true, nil
}
