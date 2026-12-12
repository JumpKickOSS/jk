//go:build unix

package e2e

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"jumpkick.build/jk/internal/proc"
)

// detachReaper puts the reaper in a session of its own, out of reach of the terminal's signals
// and of a kill sent to the test binary's process group.
func detachReaper(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// ignoreStopSignals keeps the reaper running through the signals that end its parent.
func ignoreStopSignals() { signal.Ignore(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP) }

// terminate sends SIGTERM to o when it still is the process recorded: jkd drains and stops its
// children.
func terminate(o proc.Owner) {
	if o.StartMillis > 0 && o.Alive() && o.PID != os.Getpid() {
		_ = syscall.Kill(o.PID, syscall.SIGTERM)
	}
}

// servesHome reports whether pid's command line is jkd's for home: `--home <home>`, home as
// transport.Paths names it (by its real path).
func servesHome(pid int, home string) bool {
	if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil {
		args := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
		for i, a := range args {
			if a == "--home="+home || a == "--home" && i+1 < len(args) && args[i+1] == home {
				return true
			}
		}
		return false
	}
	// No procfs (macOS): ps prints the command line with spaces between the arguments.
	out, err := exec.Command("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(out)) + " "
	return strings.Contains(line, " --home "+home+" ") || strings.Contains(line, " --home="+home+" ")
}

// lockRun takes an exclusive lock on f, a run's lock file, without waiting; unlock drops it and
// closes f. The kernel drops it too when the process ends, however it ends.
func lockRun(f *os.File) (unlock func(), err error) {
	if err := flock(f, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, err
	}
	return func() { _ = flock(f, unix.LOCK_UN); f.Close() }, nil
}

// lockHeld reports whether a run holds the lock file at path. A missing file is not held; a file
// that cannot be tried is taken for held, so a run is never reaped on a doubt.
func lockHeld(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	err = flock(f, unix.LOCK_EX|unix.LOCK_NB)
	if err == nil {
		_ = flock(f, unix.LOCK_UN)
		return false
	}
	return true
}

func flock(f *os.File, how int) error {
	for {
		err := unix.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
