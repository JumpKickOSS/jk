package e2e

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/proc"
)

const createNewProcessGroup = 0x00000200

// detachReaper starts the reaper in a process group of its own, so the console's Ctrl-C that
// ends the test binary does not reach it.
func detachReaper(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup, HideWindow: true}
}

// ignoreStopSignals is a no-op: the reaper's own process group gets no console Ctrl-C.
func ignoreStopSignals() {}

// terminate is a no-op: Windows has no SIGTERM; reapHome goes on to the kill.
func terminate(proc.Owner) {}

// servesHome is false: reading another process's command line takes more than this harness
// should carry, so only a daemon that answered on the home, or was recorded from its PID file,
// is stopped.
func servesHome(int, string) bool { return false }

// lockRun takes an exclusive lock on f, a run's lock file, without waiting; unlock drops it and
// closes f. Windows drops it too when the process ends, however it ends.
func lockRun(f *os.File) (unlock func(), err error) {
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		return nil, err
	}
	return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, ol); f.Close() }, nil
}

// lockHeld reports whether a run holds the lock file at path. A missing file is not held; a file
// that cannot be tried is taken for held, so a run is never reaped on a doubt.
func lockHeld(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		return true
	}
	_ = windows.UnlockFileEx(h, 0, 1, 0, ol)
	return false
}
