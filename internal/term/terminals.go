package term

import (
	"os"
	"sync"

	xterm "golang.org/x/term"
)

// The process's controlling terminal. Only Shutdown closes it.
var (
	controlMu   sync.Mutex
	controlling *nativeSession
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

// StderrIsTTY reports whether stderr is a terminal.
func StderrIsTTY() bool { return xterm.IsTerminal(int(os.Stderr.Fd())) }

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

// StopSelf stops this process (SIGSTOP), returning once it is continued; false where a process
// cannot stop itself (Windows). Call SuspendForStop first and ResumeAfterStop after.
func StopSelf() bool { return stopSelf() }

// CancelSignals are the signals that mean "stop now": Ctrl-C, and the two ways a process is told
// to go without one (SIGTERM; SIGHUP on POSIX, console close on Windows). Pass them to
// signal.Notify; the handler calls Shutdown before the process exits.
func CancelSignals() []os.Signal { return cancelSignals() }

// StopSignal is the terminal's stop signal (SIGTSTP, Ctrl-Z) where there is one.
func StopSignal() (os.Signal, bool) { return stopSignal() }
