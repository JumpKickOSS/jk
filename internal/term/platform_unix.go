//go:build unix

package term

import (
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

const isWindows = false

func platformBootstrap()        {}
func platformRestoreCodePages() {}

// WindowsConsoleAttended reports whether a person can type into this process's Windows console.
// Always true off Windows.
func WindowsConsoleAttended() bool { return true }

// probeNativeSize asks /dev/tty, then whichever of stdout, stderr and stdin is a terminal.
func probeNativeSize() (Window, bool) {
	if fd, err := unix.Open("/dev/tty", unix.O_RDONLY|unix.O_CLOEXEC, 0); err == nil {
		w, ok := winsize(fd)
		unix.Close(fd)
		if ok {
			return w, true
		}
	}
	for _, fd := range []int{1, 2, 0} {
		if w, ok := winsize(fd); ok {
			return w, true
		}
	}
	return Window{}, false
}

func winsize(fd int) (Window, bool) {
	ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
	if err != nil || ws.Row == 0 || ws.Col == 0 {
		return Window{}, false
	}
	return Window{Rows: int(ws.Row), Cols: int(ws.Col)}, true
}

// startResizeWatch calls notify on every SIGWINCH. The handler only drops the size cache; it
// never probes and never touches the terminal's modes.
func startResizeWatch(notify func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	go func() {
		for range ch {
			notify()
		}
	}()
}

func stopSelf() bool { return unix.Kill(os.Getpid(), unix.SIGSTOP) == nil }

func cancelSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
}

func stopSignal() (os.Signal, bool) { return syscall.SIGTSTP, true }
