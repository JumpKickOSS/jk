package proc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

func ownGroup(cmd *exec.Cmd) { creationFlags(cmd, windows.CREATE_NEW_PROCESS_GROUP) }

// keptGroup is the hold on a group whose members outlive a good end of its head.
func keptGroup() *sysProc { return &sysProc{keep: true} }

func softStop(int) bool { return false }
