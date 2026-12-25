package daemoncmd

import (
	"errors"
	"os"

	"jumpkick.build/jk/internal/proc"
)

// endWithParent ends this process, and with it the daemon in its job, once the process that
// started it is gone; an error says it is gone already, or cannot be watched. The logon task runs
// the supervisor under conhost --headless (internal/service, schtasks.go), and ending the task ends
// conhost alone: nothing else tells a program that its console is gone that way.
func endWithParent() error {
	ppid := os.Getppid()
	parent, err := os.FindProcess(ppid) // held open: its pid names no other process from here on
	if err != nil {
		return err
	}
	started, ok := proc.ProcessStart(ppid)
	if own, mine := proc.ProcessStart(os.Getpid()); ok && mine && started.After(own) {
		return errors.New("another process has its pid")
	}
	go func() {
		_, _ = parent.Wait()
		os.Exit(0)
	}()
	return nil
}
