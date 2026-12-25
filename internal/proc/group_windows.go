package proc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

func ownGroup(cmd *exec.Cmd) { creationFlags(cmd, windows.CREATE_NEW_PROCESS_GROUP) }

func softStop(int) bool { return false }
