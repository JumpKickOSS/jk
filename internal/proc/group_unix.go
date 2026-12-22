//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func softStop(pgid int) bool { return signalGroup(pgid, syscall.SIGTERM) == nil }
