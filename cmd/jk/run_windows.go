package main

import (
	"os"
	"os/exec"

	"jumpkick.build/jk/internal/proc"
)

// exitStatus is a finished program's exit code.
func exitStatus(st *os.ProcessState) int { return st.ExitCode() }

// isInterrupt: a console's Ctrl-C reaches every process attached to it.
func isInterrupt(s os.Signal) bool { return s == os.Interrupt }

// catchBrokenPipe does nothing: a write to a closed pipe fails with an error on Windows.
func catchBrokenPipe() (stop func()) { return func() {} }

// rerunAs runs exe with argv's arguments as a child on this process's streams and exits with its
// code: Windows has no exec.
func rerunAs(exe string, argv []string) error {
	cmd := proc.Command(exe, argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		return err
	}
	os.Exit(0)
	return nil
}
