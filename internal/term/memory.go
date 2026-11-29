package term

import (
	"bytes"
	"io"
	"sync"
	"time"
)

// Memory is an in-memory session for tests: keystrokes come from bytes fed to it, and what is
// written to Out is kept. Enter records modes but changes nothing. Running out of input is idle,
// not end of input: a read times out, as a terminal nobody types into does. Close ends it.
type Memory struct {
	mu       sync.Mutex
	input    []byte
	arrived  chan struct{} // closed and replaced whenever input arrives or the session closes
	pushback int
	stack    []Mode
	closed   bool
	size     Window
	written  bytes.Buffer
}

// NewMemory returns a live in-memory session whose input starts with input.
func NewMemory(input []byte) *Memory {
	return &Memory{
		input:    append([]byte(nil), input...),
		arrived:  make(chan struct{}),
		pushback: -1,
		size:     DefaultWindow,
	}
}

// Feed appends keystrokes to the input.
func (m *Memory) Feed(p []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.input = append(m.input, p...)
	m.wake()
}

// FeedAfter appends keystrokes after d, as a person typing later would: for the ESC timeout and
// other timed paths.
func (m *Memory) FeedAfter(d time.Duration, p []byte) {
	p = append([]byte(nil), p...)
	time.AfterFunc(d, func() { m.Feed(p) })
}

// Written returns a copy of everything written to Out.
func (m *Memory) Written() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	return bytes.Clone(m.written.Bytes())
}

// SetSize sets what Size reports.
func (m *Memory) SetSize(w Window) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.size = w
}

func (m *Memory) wake() {
	close(m.arrived)
	m.arrived = make(chan struct{})
}

// Live reports whether the session is still open.
func (m *Memory) Live() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed
}

// Mode is the mode on top of the stack.
func (m *Memory) Mode() Mode {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.stack) == 0 {
		return ModeCooked
	}
	return m.stack[len(m.stack)-1]
}

// Enter pushes mode.
func (m *Memory) Enter(mode Mode) *ModeGuard {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return noopGuard()
	}
	m.stack = append(m.stack, mode)
	return &ModeGuard{pop: func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.stack) > 0 {
			m.stack = m.stack[:len(m.stack)-1]
		}
	}}
}

// ReadKey waits up to timeout (zero: forever) for one key.
func (m *Memory) ReadKey(timeout time.Duration) (Key, bool) {
	requireTimeout(timeout)
	b := m.read(timeout)
	if b < 0 {
		return Key{}, false
	}
	return decodeKey(b, m), true
}

// ReadReply collects a reply's raw bytes.
func (m *Memory) ReadReply(first, idle time.Duration) string {
	requireTimeout(first)
	return collectReply(m, first, idle)
}

// Drain discards the input queued now.
func (m *Memory) Drain(max time.Duration) {
	requireTimeout(max)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.input = m.input[:0]
	m.pushback = -1
}

// Out collects what is written.
func (m *Memory) Out() io.Writer { return memoryWriter{m} }

// Size reports the size set with SetSize, 24x80 by default.
func (m *Memory) Size() Window {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.size
}

// Close ends the session: it stops being live and its input is gone.
func (m *Memory) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.closed = true
		m.stack = nil
		m.input = nil
		m.wake()
	}
	return nil
}

func (m *Memory) read(timeout time.Duration) int {
	var deadline <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		deadline = t.C
	}
	for {
		m.mu.Lock()
		if m.pushback >= 0 {
			b := m.pushback
			m.pushback = -1
			m.mu.Unlock()
			return b
		}
		if m.closed {
			m.mu.Unlock()
			return readDead
		}
		if len(m.input) > 0 {
			b := int(m.input[0])
			m.input = m.input[1:]
			m.mu.Unlock()
			return b
		}
		arrived := m.arrived
		m.mu.Unlock()
		select {
		case <-arrived:
		case <-deadline:
			return readTimeout
		}
	}
}

func (m *Memory) unread(b int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pushback = b
}

type memoryWriter struct{ m *Memory }

func (w memoryWriter) Write(p []byte) (int, error) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	return w.m.written.Write(p)
}
