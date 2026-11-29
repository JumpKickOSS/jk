package term

import (
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Mode is a named line-discipline contract. [ModeCooked] and [ModeInheritChild] both apply the
// original settings captured when the terminal was opened and must not diverge.
type Mode uint8

const (
	// ModeCooked restores the parent shell's settings: canonical input, echo, IEXTEN and ISIG as
	// originally saved.
	ModeCooked Mode = iota
	// ModePrompt is for wizards and prompts: byte at a time, no echo, IEXTEN off so Ctrl-O
	// arrives, ISIG off so Ctrl-C is the byte 0x03, IXON off so Ctrl-S cannot freeze output.
	ModePrompt
	// ModePlanKeys is for a live plan's key listener: as ModePrompt but ISIG on, so Ctrl-C stays
	// SIGINT.
	ModePlanKeys
	// ModeInheritChild hands the terminal to a child process: the original settings.
	ModeInheritChild
)

func (m Mode) String() string {
	switch m {
	case ModeCooked:
		return "cooked"
	case ModePrompt:
		return "prompt"
	case ModePlanKeys:
		return "plan-keys"
	case ModeInheritChild:
		return "inherit-child"
	}
	return fmt.Sprintf("Mode(%d)", m)
}

// raw reports whether the mode replaces the original settings (rather than restoring them).
func (m Mode) raw() bool { return m == ModePrompt || m == ModePlanKeys }

// ModeGuard pops the mode a [Session.Enter] pushed. Close is idempotent, and a no-op after the
// session was closed or shut down, whose stack is already empty.
type ModeGuard struct {
	once sync.Once
	pop  func()
}

// Close pops the mode. It always returns nil.
func (g *ModeGuard) Close() error {
	if g != nil && g.pop != nil {
		g.once.Do(g.pop)
	}
	return nil
}

func noopGuard() *ModeGuard { return &ModeGuard{} }

// Session is one controlling terminal, or an in-memory stand-in for tests. Production code never
// closes the process's controlling session with defer; only a [Memory] session is owned that way.
type Session interface {
	// Live reports whether the terminal can still be read and written. It turns false when the
	// terminal goes away (a read sees it hang up) or after [Shutdown].
	Live() bool
	// Mode is the mode on top of the stack, [ModeCooked] when the stack is empty.
	Mode() Mode
	// Enter pushes mode and applies it; the guard pops it and applies the one beneath.
	Enter(mode Mode) *ModeGuard
	// ReadKey waits up to timeout for one key. A zero timeout waits forever. It returns false on
	// a timeout, or when the terminal is not live (check Live to tell them apart: a wizard aborts
	// on a dead terminal instead of polling it). A negative timeout panics.
	ReadKey(timeout time.Duration) (Key, bool)
	// ReadReply returns the raw bytes of a reply to a query just written to Out, as Latin-1
	// runes: it waits up to first for the first byte, then reads until idle passes with none.
	// Escape sequences are returned verbatim, not decoded as keys.
	ReadReply(first, idle time.Duration) string
	// Drain discards pending input for up to max.
	Drain(max time.Duration)
	// Out writes to the controlling terminal, not to stdout. Each Write is written whole before
	// it returns, so a frame written in one call never reaches the terminal split.
	Out() io.Writer
	// Size is the terminal's size.
	Size() Window
	// Close restores the original settings and clears the mode stack. On the process's
	// controlling session it keeps the terminal open and live; on a [Memory] session it ends it.
	Close() error
}

func requireTimeout(d time.Duration) {
	if d < 0 {
		panic("term: timeout must be >= 0")
	}
}

// deadSession is the session when no terminal can be opened.
type deadSession struct{}

func (deadSession) Live() bool              { return false }
func (deadSession) Mode() Mode              { return ModeCooked }
func (deadSession) Enter(Mode) *ModeGuard   { return noopGuard() }
func (deadSession) Out() io.Writer          { return io.Discard }
func (deadSession) Size() Window            { return DefaultWindow }
func (deadSession) Close() error            { return nil }
func (deadSession) Drain(max time.Duration) { requireTimeout(max) }
func (deadSession) ReadReply(first, _ time.Duration) string {
	requireTimeout(first)
	return ""
}

func (deadSession) ReadKey(timeout time.Duration) (Key, bool) {
	requireTimeout(timeout)
	return Key{}, false
}

// device is one platform's terminal: the POSIX /dev/tty or the Windows console.
type device interface {
	// apply sets mode's settings, derived from the original ones.
	apply(mode Mode)
	// restore puts the original settings back.
	restore()
	// readByte waits for one byte: a byte, readTimeout, or readDead. A zero timeout is forever.
	// It gives up early once live reports false.
	readByte(timeout time.Duration, live func() bool) int
	// write writes all of p, retrying short writes, best-effort.
	write(p []byte, live func() bool)
	// close restores the original settings and closes the device.
	close()
}

// nativeSession is the process's controlling terminal over a device: the mode stack, liveness
// and the single pushed-back byte. The lock covers mode changes and restores, never a wait.
type nativeSession struct {
	mu        sync.Mutex
	stack     []Mode
	dev       device
	live      atomic.Bool
	fdsClosed atomic.Bool
	pushback  atomic.Int32
}

func newNativeSession(dev device) *nativeSession {
	s := &nativeSession{dev: dev}
	s.live.Store(true)
	s.pushback.Store(-1)
	return s
}

func (s *nativeSession) Live() bool { return s.live.Load() }

func (s *nativeSession) Mode() Mode {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stack) == 0 {
		return ModeCooked
	}
	return s.stack[len(s.stack)-1]
}

func (s *nativeSession) Enter(mode Mode) *ModeGuard {
	foreground()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.live.Load() {
		return noopGuard()
	}
	s.stack = append(s.stack, mode)
	s.dev.apply(mode)
	return &ModeGuard{pop: s.pop}
}

func (s *nativeSession) pop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.stack) == 0 {
		return
	}
	s.stack = s.stack[:len(s.stack)-1]
	if len(s.stack) == 0 {
		s.dev.apply(ModeCooked)
	} else {
		s.dev.apply(s.stack[len(s.stack)-1])
	}
}

func (s *nativeSession) ReadKey(timeout time.Duration) (Key, bool) {
	requireTimeout(timeout)
	if !s.live.Load() || s.fdsClosed.Load() {
		return Key{}, false
	}
	b := s.read(timeout)
	if !s.live.Load() {
		return Key{}, false // shut down while waiting
	}
	if b == readDead {
		s.live.Store(false)
		return Key{}, false
	}
	if b < 0 {
		return Key{}, false
	}
	return decodeKey(b, s), true
}

func (s *nativeSession) ReadReply(first, idle time.Duration) string {
	requireTimeout(first)
	return collectReply(s, first, idle)
}

func (s *nativeSession) Drain(max time.Duration) {
	requireTimeout(max)
	deadline := time.Now().Add(max)
	for s.Live() && time.Now().Before(deadline) {
		if _, ok := s.ReadKey(time.Millisecond); !ok {
			return
		}
	}
}

func (s *nativeSession) Out() io.Writer {
	foreground()
	return sessionWriter{s}
}

func (s *nativeSession) Size() Window { return CurrentSize() }

func (s *nativeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stack = nil
	s.dev.restore()
	return nil
}

// shutdown restores, ends liveness and closes the device. Idempotent.
func (s *nativeSession) shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stack = nil
	s.dev.restore()
	s.live.Store(false)
	if !s.fdsClosed.Swap(true) {
		s.dev.close()
	}
}

// suspendForStop hands the shell its original settings, keeping the stack for resumeAfterStop.
func (s *nativeSession) suspendForStop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dev.restore()
}

// resumeAfterStop puts back the mode on top of the stack.
func (s *nativeSession) resumeAfterStop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live.Load() && len(s.stack) > 0 {
		s.dev.apply(s.stack[len(s.stack)-1])
	}
}

func (s *nativeSession) restoreForChild() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stack = nil
	s.dev.restore()
}

// read and unread make the session the decoder's byte feed.
func (s *nativeSession) read(timeout time.Duration) int {
	if !s.live.Load() || s.fdsClosed.Load() {
		return readDead
	}
	if b := s.pushback.Swap(-1); b >= 0 {
		return int(b)
	}
	return s.dev.readByte(timeout, s.Live)
}

func (s *nativeSession) unread(b int) { s.pushback.Store(int32(b)) }

type sessionWriter struct{ s *nativeSession }

func (w sessionWriter) Write(p []byte) (int, error) {
	if len(p) > 0 && !w.s.fdsClosed.Load() {
		w.s.dev.write(p, w.s.Live)
	}
	return len(p), nil
}
