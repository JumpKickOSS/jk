package e2e

import (
	"os/exec"
	"syscall"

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
