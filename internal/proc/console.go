package proc

import (
	"os/exec"
	"sync/atomic"
)

// No process jk starts opens a console window. Windows gives a console program a new window when
// the process that starts it has no console, so a child gets a console of its own without a window
// (quietConsole) whenever this process is not at a terminal, or is the daemon or its supervisor
// (OwnConsoles). What the child starts inherits it, and what a library starts here (go/packages
// runs go itself) inherits the daemon's, which has none to show either (Detach). Every launch in
// the product goes through this package (TestEveryLaunchIsHere).
//
// A child of a jk at a terminal shares that terminal, as jk run's program must. The window of a
// program that is not a console program is its own and is left alone: STARTUPINFO's hidden window
// (SysProcAttr.HideWindow) would hide it, so it is never set. A program that asks for a new window
// itself (cmd's start), or gives up its console before it starts others, is out of reach.

// ownConsoles is set by OwnConsoles.
var ownConsoles atomic.Bool

// OwnConsoles gives every child started from here on a console of its own on Windows, without a
// window. A console's Ctrl-C and Ctrl-Break reach every process on it, so on a shared one a
// program that sends itself a break would stop the daemon and other jobs' programs. A console
// break from here reaches no such child either: stopping one is a kill after its grace.
func OwnConsoles() { ownConsoles.Store(true) }

// Detach has cmd (not started) outlive this process and its terminal: a session of its own on
// Unix, a console of its own without a window on Windows, so no Ctrl-C or hangup reaches it. On
// Windows it runs with this process's token, elevated or not.
func Detach(cmd *exec.Cmd) { detach(cmd) }
