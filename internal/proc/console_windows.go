package proc

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// creationFlags adds flags to those cmd is created with.
func creationFlags(cmd *exec.Cmd, flags uint32) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= flags
}

var getConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

// atTerminal reports whether this process has a console with a window, its own or the one that
// stands for a terminal program's: not one without a console, or with one that has no window.
func atTerminal() bool {
	h, _, _ := getConsoleWindow.Call()
	return h != 0
}

func quietConsole(cmd *exec.Cmd) {
	if ownConsoles.Load() || !atTerminal() {
		creationFlags(cmd, windows.CREATE_NO_WINDOW)
	}
}

func detach(cmd *exec.Cmd) {
	creationFlags(cmd, windows.CREATE_NO_WINDOW|windows.CREATE_NEW_PROCESS_GROUP)
}
