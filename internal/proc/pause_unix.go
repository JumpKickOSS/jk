//go:build !windows

package proc

import (
	"errors"
	"syscall"
)

// Pause stops the process tree a child of this package leads (Start puts each child in a process
// group of its own): SIGSTOP to the group, then to the pid in case it left it. A descendant that
// started its own group is not reached.
func Pause(pid int) error { return signalTree(pid, syscall.SIGSTOP) }

// Continue resumes what Pause stopped: SIGCONT to the group and the pid.
func Continue(pid int) error { return signalTree(pid, syscall.SIGCONT) }

func signalTree(pid int, sig syscall.Signal) error {
	if pid <= 0 {
		return errors.New("proc: no pid")
	}
	gerr := syscall.Kill(-pid, sig)
	perr := syscall.Kill(pid, sig)
	if gerr != nil && perr != nil {
		return perr
	}
	return nil
}
