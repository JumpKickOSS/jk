package term

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestMemoryModeStack(t *testing.T) {
	m := NewMemory(nil)
	defer m.Close()
	if m.Mode() != ModeCooked {
		t.Fatalf("initial mode %v", m.Mode())
	}
	g := m.Enter(ModePrompt)
	inner := m.Enter(ModePlanKeys)
	if m.Mode() != ModePlanKeys {
		t.Errorf("mode %v, want plan-keys", m.Mode())
	}
	inner.Close()
	inner.Close() // idempotent: must not pop the prompt
	if m.Mode() != ModePrompt {
		t.Errorf("mode %v, want prompt", m.Mode())
	}
	g.Close()
	if m.Mode() != ModeCooked || !m.Live() {
		t.Errorf("mode %v live %v", m.Mode(), m.Live())
	}
}

func TestMemoryCloseEndsTheSession(t *testing.T) {
	m := NewMemory([]byte("a"))
	g := m.Enter(ModePrompt)
	m.Close()
	g.Close() // a guard after close is a no-op
	if m.Live() {
		t.Error("live after close")
	}
	if _, ok := m.ReadKey(5 * time.Millisecond); ok {
		t.Error("read a key after close")
	}
	if m.Enter(ModePrompt); m.Mode() != ModeCooked {
		t.Error("enter after close pushed a mode")
	}
}

func TestMemoryReadKeyTimesOutWhenIdle(t *testing.T) {
	m := NewMemory(nil)
	defer m.Close()
	start := time.Now()
	if _, ok := m.ReadKey(40 * time.Millisecond); ok {
		t.Fatal("read a key from no input")
	}
	// A lower bound only: load can make a wait longer, never shorter.
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Errorf("returned after %v instead of waiting out the timeout", elapsed)
	}
	if !m.Live() {
		t.Error("a timeout ended the session")
	}
}

func TestMemoryReadForeverWakesOnFeedAndOnClose(t *testing.T) {
	m := NewMemory(nil)
	m.FeedAfter(10*time.Millisecond, []byte{0x0F})
	if k, ok := m.ReadKey(0); !ok || k != CtrlO {
		t.Fatalf("ReadKey(0) = %v, %v", k, ok)
	}
	done := make(chan bool)
	go func() {
		_, ok := m.ReadKey(0)
		done <- ok
	}()
	time.Sleep(10 * time.Millisecond)
	m.Close()
	select {
	case ok := <-done:
		if ok {
			t.Error("read a key from a closed session")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a forever read did not wake on close")
	}
}

func TestMemoryOutAndDrainAndReply(t *testing.T) {
	m := NewMemory([]byte("junk"))
	defer m.Close()
	m.Drain(10 * time.Millisecond)
	if _, ok := m.ReadKey(5 * time.Millisecond); ok {
		t.Error("drain left input")
	}
	fmt.Fprint(m.Out(), "hi ●")
	if got := string(m.Written()); got != "hi ●" {
		t.Errorf("written %q", got)
	}
	m.Feed([]byte("\x1b[?62;22c"))
	if got := m.ReadReply(50*time.Millisecond, 10*time.Millisecond); got != "\x1b[?62;22c" {
		t.Errorf("reply %q", got)
	}
	if got := m.ReadReply(5*time.Millisecond, 5*time.Millisecond); got != "" {
		t.Errorf("reply from silence %q", got)
	}
	m.SetSize(Window{Rows: 10, Cols: 33})
	if m.Size() != (Window{10, 33}) {
		t.Errorf("size %v", m.Size())
	}
}

func TestNegativeTimeoutPanics(t *testing.T) {
	for _, s := range []Session{NewMemory(nil), deadSession{}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%T: ReadKey(-1) did not panic", s)
				}
			}()
			s.ReadKey(-1)
		}()
	}
}

func TestDeadSession(t *testing.T) {
	var s Session = deadSession{}
	if s.Live() || s.Mode() != ModeCooked || s.Size() != DefaultWindow {
		t.Error("dead session claims a terminal")
	}
	s.Enter(ModePrompt).Close()
	if _, ok := s.ReadKey(time.Millisecond); ok {
		t.Error("dead session read a key")
	}
	if n, _ := s.Out().Write([]byte("x")); n != 1 {
		t.Error("dead writer refused bytes")
	}
}

// fakeDevice records what a native session asks of its device.
type fakeDevice struct {
	mu      sync.Mutex
	calls   []string
	input   []int
	written bytes.Buffer
}

func (d *fakeDevice) log(s string) { d.mu.Lock(); d.calls = append(d.calls, s); d.mu.Unlock() }
func (d *fakeDevice) apply(m Mode) { d.log("apply " + m.String()) }
func (d *fakeDevice) restore()     { d.log("restore") }
func (d *fakeDevice) close()       { d.log("close") }

func (d *fakeDevice) write(p []byte, _ func() bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.written.Write(p)
}

func (d *fakeDevice) readByte(time.Duration, func() bool) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.input) == 0 {
		return readTimeout
	}
	b := d.input[0]
	d.input = d.input[1:]
	return b
}

func (d *fakeDevice) history() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

func TestNativeSessionModeStackAndRestore(t *testing.T) {
	dev := &fakeDevice{}
	s := newNativeSession(dev)
	outer := s.Enter(ModePlanKeys)
	inner := s.Enter(ModePrompt)
	inner.Close()
	outer.Close()
	s.Enter(ModePrompt)
	s.Close() // singleton close: restore, clear, stay live
	if !s.Live() || s.Mode() != ModeCooked {
		t.Errorf("after close: live %v mode %v", s.Live(), s.Mode())
	}
	want := []string{"apply plan-keys", "apply prompt", "apply plan-keys", "apply cooked", "apply prompt", "restore"}
	if got := dev.history(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

func TestNativeSessionShutdownIsFinalAndIdempotent(t *testing.T) {
	dev := &fakeDevice{}
	s := newNativeSession(dev)
	g := s.Enter(ModePlanKeys)
	s.shutdown()
	s.shutdown()
	g.Close() // stale guard: no re-apply of plan keys
	if s.Live() {
		t.Error("live after shutdown")
	}
	if _, ok := s.ReadKey(time.Millisecond); ok {
		t.Error("read after shutdown")
	}
	s.Out().Write([]byte("x"))
	want := []string{"apply plan-keys", "restore", "close", "restore"}
	if got := dev.history(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if dev.written.Len() != 0 {
		t.Error("wrote to a closed device")
	}
}

func TestNativeSessionDecodesThroughItsDevice(t *testing.T) {
	dev := &fakeDevice{input: []int{0x1b, '[', 'B', 'x', readDead}}
	s := newNativeSession(dev)
	for _, want := range []Key{Down, Char('x')} {
		if k, ok := s.ReadKey(time.Second); !ok || k != want {
			t.Fatalf("ReadKey = %v, %v; want %v", k, ok, want)
		}
	}
	if _, ok := s.ReadKey(time.Second); ok || s.Live() {
		t.Error("a dead device must end the session")
	}
}

func TestSuspendResumeAndChildHandoff(t *testing.T) {
	dev := &fakeDevice{}
	s := newNativeSession(dev)
	s.Enter(ModePlanKeys)
	s.suspendForStop()
	s.resumeAfterStop()
	s.restoreForChild()
	s.resumeAfterStop() // stack cleared by the handoff: nothing to put back
	want := []string{"apply plan-keys", "restore", "apply plan-keys", "restore"}
	if got := dev.history(); !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

func TestBeforeForegroundRunsOnEnterAndOut(t *testing.T) {
	n := 0
	SetBeforeForeground(func() { n++ })
	defer SetBeforeForeground(nil)
	s := newNativeSession(&fakeDevice{})
	s.Enter(ModePrompt)
	io.WriteString(s.Out(), "x")
	if n != 2 {
		t.Errorf("hook ran %d times, want 2", n)
	}
}
