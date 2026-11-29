package term

import (
	"os"
	"sync"
	"sync/atomic"

	xterm "golang.org/x/term"
)

// The process's controlling terminal. Only Shutdown closes it.
var (
	controlMu   sync.Mutex
	controlling *nativeSession
	beforeFg    atomic.Pointer[func()]
)

// Bootstrap prepares the process's own output for terminal sequences: on Windows it sets the
// console code pages to UTF-8 and turns on virtual-terminal processing for stdout and stderr; on
// POSIX it does nothing. Call it before the first write. Idempotent. Shutdown puts the code pages
// back if they are still UTF-8.
func Bootstrap() { platformBootstrap() }

// Controlling returns the process's controlling terminal, opening it on first use: /dev/tty on
// POSIX, CONIN$/CONOUT$ on Windows, never file descriptors 0, 1 or 2. When there is none (no
// terminal, a background process group, a console nobody can reach) it returns a session that is
// not live, whose Enter and ReadKey do nothing.
func Controlling() Session {
	controlMu.Lock()
	defer controlMu.Unlock()
	if controlling != nil {
		return controlling
	}
	dev := openDevice()
	if dev == nil {
		return deadSession{}
	}
	controlling = newNativeSession(dev)
	return controlling
}

// ControllingIsTTY reports whether a person can type into this process: the input side of
// "can prompt". On POSIX, whether the controlling terminal opens. On Windows also that stdin is
// that console (not a file or pipe, as under Git Bash's mintty) and that the console is attended:
// a Windows process nearly always has a console, whether or not anyone is at it. It writes nothing.
func ControllingIsTTY() bool {
	return controllingIsTTY(isWindows, func() bool { return Controlling().Live() }, StdinIsTTY, WindowsConsoleAttended)
}

func controllingIsTTY(windows bool, live, stdin, attended func() bool) bool {
	return live() && (!windows || (stdin() && attended()))
}

// pseudoConsoleWindow is the window class of a pseudoconsole: Windows Terminal, ssh -t, an IDE.
const pseudoConsoleWindow = "PseudoConsoleWindow"

// consoleAttended decides from the console window's class (hasWindow false: the console has
// none) and visibility whether a person can type into it. A pseudoconsole's window is never
// visible yet always someone's terminal; a classic console window must be visible. The console
// of a process started by WMI, a scheduled task or a service sits on a window station nobody
// sees, and CREATE_NO_WINDOW gives none at all.
func consoleAttended(class string, hasWindow, visible bool) bool {
	if !hasWindow {
		return false
	}
	return class == pseudoConsoleWindow || visible
}

// StdinIsTTY reports whether the process's own stdin is a terminal: false under < file or a
// pipe even when a terminal or console is attached.
func StdinIsTTY() bool { return xterm.IsTerminal(int(os.Stdin.Fd())) }

// StdoutIsTTY reports whether stdout is a terminal: the output side of animation.
func StdoutIsTTY() bool { return xterm.IsTerminal(int(os.Stdout.Fd())) }

// StderrIsTTY reports whether stderr is a terminal.
func StderrIsTTY() bool { return xterm.IsTerminal(int(os.Stderr.Fd())) }

// SetBeforeForeground sets a hook run whenever something takes the terminal in the foreground:
// a raw or prompt mode, the controlling terminal's writer, or a child handoff. Their bytes bypass
// stdout, so a startup indicator painted there must be cleared first.
func SetBeforeForeground(hook func()) {
	if hook == nil {
		beforeFg.Store(nil)
		return
	}
	beforeFg.Store(&hook)
}

func foreground() {
	if h := beforeFg.Load(); h != nil {
		(*h)()
	}
}

// Shutdown restores the terminal's original settings (and on Windows the code pages, if still
// UTF-8), closes the controlling terminal and forgets it. Safe to call from any goroutine, more
// than once, and when nothing was opened. It returns quickly: an interrupt handler calls it
// before exiting.
func Shutdown() {
	controlMu.Lock()
	s := controlling
	controlling = nil
	controlMu.Unlock()
	if s != nil {
		s.shutdown()
	}
	platformRestoreCodePages()
}

// RestoreOnPanic is deferred at the top of main (and of any goroutine that may panic while the
// terminal is in a raw mode): on a panic it shuts the terminal down, then panics again with the
// same value, so the trace still prints, onto a terminal that echoes.
func RestoreOnPanic() {
	if r := recover(); r != nil {
		Shutdown()
		panic(r)
	}
}

// SuspendForStop gives the shell its terminal back before this process stops itself (Ctrl-Z):
// original settings, cursor shown. ResumeAfterStop puts jk's mode back.
func SuspendForStop() {
	controlMu.Lock()
	s := controlling
	controlMu.Unlock()
	if s != nil {
		s.suspendForStop()
	}
	// A redirected stderr never hid the cursor; the escape would only land in its file.
	if StderrIsTTY() {
		os.Stderr.WriteString(ShowCursor)
	}
}

// ResumeAfterStop applies jk's mode again after the process is continued (fg).
func ResumeAfterStop() {
	controlMu.Lock()
	s := controlling
	controlMu.Unlock()
	if s != nil {
		s.resumeAfterStop()
	}
}

// RestoreForChild applies the original settings and clears the mode stack, so a child process
// that inherits the terminal sees a normal one. A no-op when no terminal was opened.
func RestoreForChild() {
	foreground()
	controlMu.Lock()
	s := controlling
	controlMu.Unlock()
	if s != nil {
		s.restoreForChild()
	}
}

// StopSelf stops this process (SIGSTOP), returning once it is continued; false where a process
// cannot stop itself (Windows). Call SuspendForStop first and ResumeAfterStop after.
func StopSelf() bool { return stopSelf() }

// CancelSignals are the signals that mean "stop now": Ctrl-C, and the two ways a process is told
// to go without one (SIGTERM; SIGHUP on POSIX, console close on Windows). Pass them to
// signal.Notify; the handler calls Shutdown before the process exits.
func CancelSignals() []os.Signal { return cancelSignals() }

// StopSignal is the terminal's stop signal (SIGTSTP, Ctrl-Z) where there is one.
func StopSignal() (os.Signal, bool) { return stopSignal() }
