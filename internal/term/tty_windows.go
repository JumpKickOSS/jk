package term

import (
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	procPeekConsoleInputW = kernel32.NewProc("PeekConsoleInputW")
	procReadConsoleInputW = kernel32.NewProc("ReadConsoleInputW")
	procGetConsoleWindow  = kernel32.NewProc("GetConsoleWindow")
)

// sliceDuration is the pause after the input handle signalled with nothing to read.
const sliceDuration = 50 * time.Millisecond

// windowsConsole is the session's CONIN$/CONOUT$. Input waits on the handle, then peeks one
// record and only then reads it, so an empty buffer never blocks; never ReadFile on CONIN$,
// which after a key-up or focus record waits for a character past the timeout. Output is a
// blocking WriteFile on CONOUT$, with virtual-terminal processing ORed on at open and left on.
type windowsConsole struct {
	in, out           windows.Handle
	savedIn, savedOut uint32
	open              atomic.Bool
	closeOnce         sync.Once

	mu     sync.Mutex // guards queued and high: one reader at a time in practice
	queued []byte
	high   uint16
}

func openDevice() device {
	if c := openConsole(); c != nil {
		return c
	}
	return nil
}

func openConsole() *windowsConsole {
	in, err := openConsoleHandle("CONIN$")
	if err != nil {
		return nil
	}
	out, err := openConsoleHandle("CONOUT$")
	if err != nil {
		windows.CloseHandle(in)
		return nil
	}
	// Not inherited: a child given the terminal must not also get our handles.
	_ = windows.SetHandleInformation(in, windows.HANDLE_FLAG_INHERIT, 0)
	_ = windows.SetHandleInformation(out, windows.HANDLE_FLAG_INHERIT, 0)
	var savedIn, savedOut uint32
	if windows.GetConsoleMode(in, &savedIn) != nil || windows.GetConsoleMode(out, &savedOut) != nil {
		windows.CloseHandle(in)
		windows.CloseHandle(out)
		return nil
	}
	// Console mode is per handle: the session's CONOUT$ needs its own VT processing.
	_ = windows.SetConsoleMode(out, savedOut|consoleVTProcessing)
	c := &windowsConsole{in: in, out: out, savedIn: savedIn, savedOut: savedOut}
	c.open.Store(true)
	return c
}

func openConsoleHandle(name string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
}

func (c *windowsConsole) apply(mode Mode) {
	if c.open.Load() {
		_ = windows.SetConsoleMode(c.in, consoleInputMode(c.savedIn, mode))
	}
}

func (c *windowsConsole) restore() {
	if !c.open.Load() {
		return
	}
	_ = windows.SetConsoleMode(c.in, c.savedIn)
	_ = windows.SetConsoleMode(c.out, c.savedOut|consoleVTProcessing)
}

func (c *windowsConsole) popQueued() (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queued) == 0 {
		return 0, false
	}
	b := c.queued[0]
	c.queued = c.queued[1:]
	return int(b), true
}

func (c *windowsConsole) readByte(timeout time.Duration, live func() bool) int {
	requireTimeout(timeout)
	if b, ok := c.popQueued(); ok {
		return b
	}
	forever := timeout == 0
	deadline := time.Now().Add(timeout)
	for live() && c.open.Load() {
		now := time.Now()
		if !forever && !now.Before(deadline) {
			return readTimeout
		}
		if b, ok := c.popQueued(); ok {
			return b
		}
		waitMs := uint32(windows.INFINITE)
		if !forever {
			waitMs = uint32(max(0, deadline.Sub(now)/time.Millisecond))
		}
		t0 := time.Now()
		event, err := windows.WaitForSingleObject(c.in, waitMs)
		if err != nil {
			return readDead
		}
		if event == uint32(windows.WAIT_TIMEOUT) {
			return readTimeout
		}
		b, consumed, err := c.takeRecord()
		if err != nil {
			return readDead
		}
		if b >= 0 {
			return b
		}
		if consumed {
			// A key-up, a modifier or a mouse record: the next may already be waiting.
			continue
		}
		if event == windows.WAIT_OBJECT_0 && time.Since(t0) < time.Millisecond {
			time.Sleep(sliceDuration)
		}
	}
	return readTimeout
}

// takeRecord peeks the front record and only then reads it. It returns the first byte the record
// queued, or -1 with consumed telling whether a record was read that gave nothing.
func (c *windowsConsole) takeRecord() (b int, consumed bool, err error) {
	var rec [inputRecordSize]byte
	var n uint32
	r, _, e := procPeekConsoleInputW.Call(uintptr(c.in), uintptr(unsafe.Pointer(&rec[0])), 1, uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return -1, false, e
	}
	if n == 0 {
		return -1, false, nil
	}
	r, _, e = procReadConsoleInputW.Call(uintptr(c.in), uintptr(unsafe.Pointer(&rec[0])), 1, uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return -1, false, e
	}
	if n == 0 {
		return -1, false, nil
	}
	kr := parseInputRecord(&rec)
	c.mu.Lock()
	defer c.mu.Unlock()
	bytes := consoleKeyBytes(kr, &c.high)
	if len(bytes) == 0 {
		return -1, true, nil
	}
	for range max(1, int(kr.repeat)) {
		c.queued = append(c.queued, bytes...)
	}
	first := c.queued[0]
	c.queued = c.queued[1:]
	return int(first), true, nil
}

func (c *windowsConsole) write(p []byte, live func() bool) {
	for len(p) > 0 && c.open.Load() && live() {
		var n uint32
		if err := windows.WriteFile(c.out, p, &n, nil); err != nil || n == 0 {
			return
		}
		p = p[n:]
	}
}

func (c *windowsConsole) close() {
	c.closeOnce.Do(func() {
		c.restore()
		c.open.Store(false)
		windows.CloseHandle(c.in)
		windows.CloseHandle(c.out)
	})
}
