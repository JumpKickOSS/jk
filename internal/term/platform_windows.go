package term

import (
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const isWindows = true

const cpUTF8 = 65001

var (
	bootOnce            sync.Once
	cpMu                sync.Mutex
	prevOutCP, prevInCP uint32 // 0: nothing to restore
)

// platformBootstrap sets both console code pages to UTF-8 (so a child that inherits the console
// reads and writes UTF-8) and ORs virtual-terminal processing onto stdout's and stderr's console
// handles. Go writes console output as UTF-16 itself, so the code page is for children and for
// anything reading the console.
func platformBootstrap() {
	bootOnce.Do(func() {
		cpMu.Lock()
		if cp, err := windows.GetConsoleOutputCP(); err == nil && cp != cpUTF8 && windows.SetConsoleOutputCP(cpUTF8) == nil {
			prevOutCP = cp
		}
		if cp, err := windows.GetConsoleCP(); err == nil && cp != cpUTF8 && windows.SetConsoleCP(cpUTF8) == nil {
			prevInCP = cp
		}
		cpMu.Unlock()
		for _, std := range []uint32{windows.STD_OUTPUT_HANDLE, windows.STD_ERROR_HANDLE} {
			h, err := windows.GetStdHandle(std)
			if err != nil || h == 0 {
				continue
			}
			var mode uint32
			if windows.GetConsoleMode(h, &mode) == nil && mode&consoleVTProcessing == 0 {
				_ = windows.SetConsoleMode(h, mode|consoleVTProcessing)
			}
		}
	})
}

// platformRestoreCodePages puts the code pages back if they are still UTF-8 (someone else's chcp
// wins). Virtual-terminal processing stays on.
func platformRestoreCodePages() {
	cpMu.Lock()
	defer cpMu.Unlock()
	if prevOutCP != 0 {
		if cp, err := windows.GetConsoleOutputCP(); err == nil && cp == cpUTF8 {
			_ = windows.SetConsoleOutputCP(prevOutCP)
		}
		prevOutCP = 0
	}
	if prevInCP != 0 {
		if cp, err := windows.GetConsoleCP(); err == nil && cp == cpUTF8 {
			_ = windows.SetConsoleCP(prevInCP)
		}
		prevInCP = 0
	}
}

// WindowsConsoleAttended reports whether a person can type into this process's console: a
// pseudoconsole (Windows Terminal, ssh -t, an IDE terminal), or a console window that is
// visible. When the check cannot run the console counts as attended.
func WindowsConsoleAttended() bool {
	if procGetConsoleWindow.Find() != nil {
		return true
	}
	r, _, _ := procGetConsoleWindow.Call()
	hwnd := windows.HWND(r)
	if hwnd == 0 {
		return consoleAttended("", false, false)
	}
	var buf [256]uint16
	n, _ := windows.GetClassName(hwnd, &buf[0], int32(len(buf)))
	class := ""
	if n > 0 {
		class = windows.UTF16ToString(buf[:n])
	}
	return consoleAttended(class, true, windows.IsWindowVisible(hwnd))
}

// probeNativeSize reads the visible window of stdout's, then stderr's, console screen buffer.
func probeNativeSize() (Window, bool) {
	for _, std := range []uint32{windows.STD_OUTPUT_HANDLE, windows.STD_ERROR_HANDLE} {
		h, err := windows.GetStdHandle(std)
		if err != nil || h == 0 {
			continue
		}
		var info windows.ConsoleScreenBufferInfo
		if windows.GetConsoleScreenBufferInfo(h, &info) != nil {
			continue
		}
		cols := int(info.Window.Right) - int(info.Window.Left) + 1
		rows := int(info.Window.Bottom) - int(info.Window.Top) + 1
		if rows > 0 && cols > 0 {
			return Window{Rows: rows, Cols: cols}, true
		}
	}
	return Window{}, false
}

// resizePoll is how often the console's window size is checked: Windows has no SIGWINCH, and the
// resize records in the input queue reach only a reader with window input on, which the raw
// modes turn off.
const resizePoll = 250 * time.Millisecond

func startResizeWatch(notify func()) {
	go func() {
		last, _ := probeNativeSize()
		for range time.Tick(resizePoll) {
			if w, ok := probeNativeSize(); ok && w != last {
				last = w
				notify()
			}
		}
	}()
}

func stopSelf() bool { return false }

func cancelSignals() []os.Signal { return []os.Signal{os.Interrupt, syscall.SIGTERM} }

func stopSignal() (os.Signal, bool) { return nil, false }
