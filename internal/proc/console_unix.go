//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// quietConsole does nothing: only Windows opens a window for a program.
func quietConsole(*exec.Cmd) {}

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
