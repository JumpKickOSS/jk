//go:build !windows

package proc

import (
	"errors"
	"syscall"
)

// killTree kills pid's process group, which a worker this package started leads, then pid itself
// in case it does not lead one.
func killTree(pid int) error {
	gerr := syscall.Kill(-pid, syscall.SIGKILL)
	perr := syscall.Kill(pid, syscall.SIGKILL)
	if gerr == nil || perr == nil {
		return nil
	}
	if errors.Is(perr, syscall.ESRCH) {
		return perr
	}
	return errors.Join(gerr, perr)
}

// groupsSupported: children lead process groups of their own here (Setpgid).
const groupsSupported = true

// killGroup sends SIGKILL to process group pgid; true when some member took it.
func killGroup(pgid int) bool { return syscall.Kill(-pgid, syscall.SIGKILL) == nil }
