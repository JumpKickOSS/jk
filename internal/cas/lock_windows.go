package cas

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// LockFile takes an exclusive lock on path, creating it, and blocks until it has it. The lock
// belongs to the handle, so two lockers in one process exclude each other too.
func LockFile(path string) (func(), error) {
	var f *os.File
	for wait := time.Millisecond; ; {
		g, busy, err := openLock(path)
		if err != nil {
			return nil, err
		}
		if !busy {
			f = g
			break
		}
		time.Sleep(wait)
		if wait < 16*time.Millisecond {
			wait *= 2
		}
	}
	if h := testHookLockOpened; h != nil {
		h(path)
	}
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, ol); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = windows.UnlockFileEx(h, 0, 1, 0, ol)
		f.Close()
	}, nil
}

// TryLockFile is LockFile without the wait: ok is false, and nothing is held, while another
// holder has the lock.
func TryLockFile(path string) (unlock func(), ok bool, err error) {
	f, busy, err := openLock(path)
	if err != nil || busy {
		return nil, false, err
	}
	if h := testHookLockOpened; h != nil {
		h(path)
	}
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() {
		_ = windows.UnlockFileEx(h, 0, 1, 0, ol)
		f.Close()
	}, true, nil
}

// accessDeniedRetry is how long openLock tries again an open refused with access denied.
const accessDeniedRetry = 50 * time.Millisecond

// openLock opens the lock file at path, creating it. While RemoveLockFile's delete has the file
// open, an open is refused with a sharing violation: that is busy, as a held lock is. Once the
// delete is under way (the name pending deletion) an open is refused with access denied, which a
// real permission problem gives too: it is tried again for accessDeniedRetry, by which time a
// deletion has finished, and only then returned.
func openLock(path string) (f *os.File, busy bool, err error) {
	deadline := time.Now().Add(accessDeniedRetry)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		switch {
		case err == nil:
			return f, false, nil
		case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
			return nil, true, nil
		case errors.Is(err, windows.ERROR_ACCESS_DENIED) && time.Now().Before(deadline):
			time.Sleep(time.Millisecond)
			continue
		}
		return nil, false, err
	}
}

// RemoveLockFile removes the lock file at path when no holder has it (LockFile, TryLockFile):
// removed is false, and the file stays, while one does. Every locker opens the file without
// delete sharing and keeps it open while it holds the lock, so the removal succeeds only while no
// process has it open: none holds it, and none has opened it to lock it next.
func RemoveLockFile(path string) (removed bool, err error) {
	err = os.Remove(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return false, nil
	}
	return false, err
}

// TryLockOpen is TryLockFile on f, a file the caller opened where it checked it is: ok is false
// while another holder has the lock. f stays open either way; unlock only releases the lock.
func TryLockOpen(f *os.File) (unlock func(), ok bool, err error) {
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, ol) }, true, nil
}
