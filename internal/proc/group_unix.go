//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// keptGroup is the hold on a group whose members outlive a good end of its head.
func keptGroup() *sysProc { return &sysProc{send: syscall.Kill} }

func softStop(pgid int) bool { return signalGroup(pgid, syscall.SIGTERM) == nil }
