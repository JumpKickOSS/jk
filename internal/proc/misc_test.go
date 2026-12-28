package proc

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"jumpkick.build/jk/internal/secrets"
)

func TestReadLines(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		max  int
		want []string
	}{
		{"plain", "a\nb\n", 0, []string{"a", "b"}},
		{"crlf", "a\r\nb\r\n", 0, []string{"a", "b"}},
		{"unterminated last line", "a\nb", 0, []string{"a", "b"}},
		{"empty lines kept", "\n\nx\n", 0, []string{"", "", "x"}},
		{"long line in pieces", strings.Repeat("y", 10) + "\n", 4, []string{"yyyy", "yyyy", "yy"}},
		{"a long line cut between words", "aaaaaaaaa secret-word bbb\n", 16, []string{"aaaaaaaaa ", "secret-word bbb"}},
		{"a gathered line cut between words", strings.Repeat("g", 2*readBuffer-4) + " secret " + strings.Repeat("h", readBuffer) + "\n", 2 * readBuffer,
			[]string{strings.Repeat("g", 2*readBuffer-4) + " ", "secret " + strings.Repeat("h", readBuffer)}},
		{"nothing", "", 0, nil},
		{"a line exactly the buffer's size", strings.Repeat("z", 16) + "\nnext\n", 16, []string{strings.Repeat("z", 16), "next"}},
		// Bounds past the reader's own buffer: a line is gathered across reads.
		{"a line over several reads", strings.Repeat("g", 3*readBuffer+5) + "\nend\n", 4 * readBuffer, []string{strings.Repeat("g", 3*readBuffer+5), "end"}},
		{"a gathered line in pieces", strings.Repeat("p", 5*readBuffer) + "\n", 2 * readBuffer, []string{strings.Repeat("p", 2*readBuffer), strings.Repeat("p", 2*readBuffer), strings.Repeat("p", readBuffer)}},
		{"a gathered line exactly a piece", strings.Repeat("e", 2*readBuffer) + "\nnext\n", 2 * readBuffer, []string{strings.Repeat("e", 2*readBuffer), "next"}},
		{"crlf split across reads", strings.Repeat("c", readBuffer-1) + "\r\nx\n", 4 * readBuffer, []string{strings.Repeat("c", readBuffer-1), "x"}},
		{"a gathered unterminated last line", "a\n" + strings.Repeat("u", readBuffer+3), 4 * readBuffer, []string{"a", strings.Repeat("u", readBuffer+3)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			if err := readLines(strings.NewReader(tt.in), tt.max, nil, func(s string) { got = append(got, s) }); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
	err := readLines(iotest.ErrReader(io.ErrClosedPipe), 0, nil, func(string) {})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("err %v", err)
	}
}

// A line too long to be one is masked in its pieces too: no piece ends within a secret, wherever the bound
// falls and however much of the line was read by then.
func TestASecretIsWholeInAPiece(t *testing.T) {
	const secret = `hunter-22 & "x"`
	held := secrets.New(secret)
	for _, form := range []string{secret, `hunter-22 \u0026 \"x\"`, `hunter-22 &amp; &quot;x&quot;`} {
		for before := range 80 {
			for _, slow := range []bool{false, true} {
				var in io.Reader = strings.NewReader(strings.Repeat("-", before) + form + strings.Repeat("=", 70) + form + "\nend\n")
				if slow {
					in = iotest.OneByteReader(in)
				}
				var got []string
				if err := readLines(in, 40, held, func(s string) { got = append(got, s) }); err != nil {
					t.Fatal(err)
				}
				if all := strings.Join(got, ""); all != strings.Repeat("-", before)+secrets.Mask+strings.Repeat("=", 70)+secrets.Mask+"end" {
					t.Fatalf("%s after %d: %q", form, before, got)
				}
			}
		}
	}
}

func TestMeminfoAndCgroupParsing(t *testing.T) {
	t.Parallel()
	info := "MemTotal:       16384 kB\nMemFree: 1 kB\nMemAvailable:    8192 kB\nHugePages_Total: 0\n"
	tests := []struct {
		key  string
		want int64
	}{{"MemTotal", 16384 * 1024}, {"MemAvailable", 8192 * 1024}, {"HugePages_Total", 0}, {"Missing", -1}}
	for _, tt := range tests {
		if got := meminfoBytes(info, tt.key); got != tt.want {
			t.Errorf("%s = %d", tt.key, got)
		}
	}
	limits := []struct {
		text string
		ok   bool
		want int64
	}{{"max\n", true, -1}, {"", true, -1}, {"1073741824\n", true, GiB}, {"9223372036854771712", true, -1}, {"x", true, -1}, {"5", false, -1}}
	for _, tt := range limits {
		if got := cgroupLimit(tt.text, tt.ok); got != tt.want {
			t.Errorf("cgroupLimit(%q) = %d", tt.text, got)
		}
	}
	paths := []struct{ text, want string }{
		{"0::/user.slice/a.scope\n", "/user.slice/a.scope"},
		{"12:memory:/x\n0::\n", "/"},
		{"12:memory:/x\n", ""},
	}
	for _, tt := range paths {
		if got := unifiedCgroupPath(tt.text); got != tt.want {
			t.Errorf("unifiedCgroupPath(%q) = %q", tt.text, got)
		}
	}
}

func TestPressureLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		text string
		want PressureLevel
	}{
		{"some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n", PressureNormal},
		{"some avg10=12.50 avg60=1.00 avg300=0.00 total=9\nfull avg10=2.00 avg60=0.00 avg300=0.00 total=1\n", PressureWarn},
		{"some avg10=40.00 avg60=1.00 avg300=0.00 total=9\nfull avg10=10.00 avg60=0.00 avg300=0.00 total=1\n", PressureCritical},
		{"garbage\n", PressureNormal},
	}
	for _, tt := range tests {
		if got := psiLevel(tt.text); got != tt.want {
			t.Errorf("psiLevel = %v, want %v for %q", got, tt.want, tt.text)
		}
	}
	for kernel, want := range map[uint32]PressureLevel{1: PressureNormal, 2: PressureWarn, 4: PressureCritical, 0: PressureNormal} {
		if got := macPressureLevel(kernel); got != want {
			t.Errorf("macPressureLevel(%d) = %v", kernel, got)
		}
	}
	_ = LivePressure{}.Level() // must not fail on this host
}

func TestFormatBytes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		b    int64
		want string
	}{{0, "0 MiB"}, {512 * MiB, "512 MiB"}, {GiB, "1.0 GiB"}, {3 * GiB / 2, "1.5 GiB"}, {-5, "0 MiB"}}
	for _, tt := range tests {
		if got := FormatBytes(tt.b); got != tt.want {
			t.Errorf("FormatBytes(%d) = %q", tt.b, got)
		}
	}
}

func TestFakeClock(t *testing.T) {
	t.Parallel()
	c := NewFakeClock(epoch)
	at, stop := c.Timer(time.Second)
	never, stopNever := c.Timer(time.Hour)
	stopNever()
	now, _ := c.Timer(0)
	select {
	case <-now:
	default:
		t.Fatal("a zero timer did not fire at once")
	}
	if c.Timers() != 1 {
		t.Fatalf("timers %d", c.Timers())
	}
	c.Advance(999 * time.Millisecond)
	select {
	case <-at:
		t.Fatal("fired early")
	default:
	}
	c.Advance(time.Millisecond)
	if got := <-at; !got.Equal(epoch.Add(time.Second)) {
		t.Fatalf("fired at %v", got)
	}
	stop()
	c.Advance(2 * time.Hour)
	select {
	case <-never:
		t.Fatal("a stopped timer fired")
	default:
	}
}

// fakeWorker is a pool worker whose life the test controls.
type fakeWorker struct {
	id     int
	dead   atomic.Bool
	closed atomic.Int32
}

func (w *fakeWorker) Alive() bool { return !w.dead.Load() }
func (w *fakeWorker) Close()      { w.closed.Add(1); w.dead.Store(true) }

type starter struct {
	mu      sync.Mutex
	started []*fakeWorker
}

func (s *starter) start(context.Context) (*fakeWorker, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := &fakeWorker{id: len(s.started) + 1}
	s.started = append(s.started, w)
	return w, nil
}

func TestPoolReusesAnIdleWorkerOfTheSameIdentityThatFits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		firstSize int64
		identity  string
		size      int64
		reused    bool
	}{
		{"same identity and size", GiB, "a", GiB, true},
		{"a larger worker serves a smaller run", 2 * GiB, "a", GiB, true},
		{"a smaller worker does not serve a larger run", GiB, "a", 2 * GiB, false},
		{"another identity never shares", GiB, "b", GiB, false},
		{"a sized worker does not serve an unsized run", GiB, "a", -1, false},
		{"an unsized worker serves an unsized run", -1, "a", -1, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPool[*fakeWorker](PoolConfig{Clock: NewFakeClock(epoch)})
			s := &starter{}
			l, _ := p.Take(context.Background(), "a", tt.firstSize, s.start)
			l.Done(true)
			l2, err := p.Take(context.Background(), tt.identity, tt.size, s.start)
			if err != nil {
				t.Fatal(err)
			}
			if reused := l2.Worker().id == 1; reused != tt.reused {
				t.Fatalf("reused %v, want %v", reused, tt.reused)
			}
			l2.Done(true)
		})
	}
}

func TestPoolSettlesOnTheLargestSizeAndDropsCoveredSiblings(t *testing.T) {
	t.Parallel()
	p := NewPool[*fakeWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &starter{}
	small, _ := p.Take(context.Background(), "a", GiB, s.start)
	big, _ := p.Take(context.Background(), "a", 2*GiB, s.start)
	small.Done(true)
	big.Done(true)
	if p.Idle() != 1 || s.started[0].closed.Load() != 1 || s.started[1].closed.Load() != 0 {
		t.Fatalf("idle %d; small closed %d, big closed %d", p.Idle(), s.started[0].closed.Load(), s.started[1].closed.Load())
	}
}

func TestPoolEndsWorkersThatMustNotServeAgain(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		keep   bool
		retire bool
		kill   bool
	}{
		{name: "the run failed", keep: false},
		{name: "retired for memory", keep: true, retire: true},
		{name: "it died", keep: true, kill: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPool[*fakeWorker](PoolConfig{Clock: NewFakeClock(epoch)})
			s := &starter{}
			l, _ := p.Take(context.Background(), "a", GiB, s.start)
			if tt.retire {
				l.Retire()
			}
			if tt.kill {
				l.Worker().dead.Store(true)
			}
			l.Done(tt.keep)
			l.Done(tt.keep) // a second Done does nothing
			if p.Idle() != 0 || p.Busy() != 0 || s.started[0].closed.Load() != 1 {
				t.Fatalf("idle %d busy %d closed %d", p.Idle(), p.Busy(), s.started[0].closed.Load())
			}
		})
	}
}

func TestPoolLingerMaxIdleAndPressure(t *testing.T) {
	t.Parallel()
	clock := NewFakeClock(epoch)
	p := NewPool[*fakeWorker](PoolConfig{Clock: clock, Linger: 10 * time.Minute, MaxIdle: 2})
	s := &starter{}
	var leases []*Lease[*fakeWorker]
	for _, id := range []string{"a", "b", "c"} {
		l, _ := p.Take(context.Background(), id, -1, s.start)
		leases = append(leases, l)
	}
	for i, l := range leases {
		clock.Advance(time.Duration(i) * 30 * time.Second)
		l.Done(true)
	}
	if p.Idle() != 2 || s.started[0].closed.Load() != 1 {
		t.Fatalf("MaxIdle: idle %d, oldest closed %d", p.Idle(), s.started[0].closed.Load())
	}
	if n := p.ShedFor(PressureNormal); n != 0 {
		t.Fatalf("normal pressure shed %d", n)
	}
	clock.Advance(40 * time.Second) // b idle 70 s, c idle 40 s
	if n := p.ShedFor(PressureWarn); n != 1 || s.started[1].closed.Load() != 1 {
		t.Fatalf("warn shed %d", n)
	}
	clock.Advance(10 * time.Minute)
	if n := p.Reap(); n != 1 || p.Idle() != 0 {
		t.Fatalf("reap %d idle %d", n, p.Idle())
	}
}

func TestPoolRunReapsOnTheLinger(t *testing.T) {
	t.Parallel()
	clock := NewFakeClock(epoch)
	p := NewPool[*fakeWorker](PoolConfig{Clock: clock, Linger: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx, nil, 0); close(done) }()
	s := &starter{}
	l, _ := p.Take(ctx, "a", -1, s.start)
	l.Done(true)
	// Advance whenever Run has a timer armed, without waiting for one: Run arms a timer only while
	// a worker idles, and a wake that races the timer makes it arm a second, so one advance is not
	// always enough. Waiting for a timer each turn (BlockUntil) hung the test for its whole
	// 25 minutes (CI run 47546075834): Run reaped between the turn's look at Idle and its wait, and
	// with nothing idle no timer comes.
	deadline := time.Now().Add(10 * time.Second)
	for p.Idle() == 1 {
		if clock.Timers() > 0 {
			clock.Advance(time.Minute)
		}
		if time.Now().After(deadline) {
			t.Fatal("never reaped")
		}
		time.Sleep(time.Millisecond)
	}
	if s.started[0].closed.Load() != 1 {
		t.Fatal("not closed")
	}
	cancel()
	<-done
}

func TestPoolAsALeaseResident(t *testing.T) {
	t.Parallel()
	p := NewPool[*fakeWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &starter{}
	l, _ := p.Take(context.Background(), "a", GiB, s.start)
	w := l.Worker()
	r := p.Resident(w)
	if r.Idle() {
		t.Fatal("a busy worker reads idle")
	}
	r.Yield() // busy: retire after the run
	l.Done(true)
	if w.closed.Load() != 1 {
		t.Fatal("a yielded busy worker went idle")
	}
	l2, _ := p.Take(context.Background(), "a", GiB, s.start)
	w2 := l2.Worker()
	l2.Done(true)
	r2 := p.Resident(w2)
	if !r2.Idle() {
		t.Fatal("an idle worker reads busy")
	}
	r2.Yield()
	if w2.closed.Load() != 1 || p.Idle() != 0 {
		t.Fatal("a yielded idle worker stayed")
	}
}

func TestPoolShutdown(t *testing.T) {
	t.Parallel()
	p := NewPool[*fakeWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &starter{}
	idle, _ := p.Take(context.Background(), "a", -1, s.start)
	busy, _ := p.Take(context.Background(), "a", -1, s.start)
	idle.Done(true)
	p.Shutdown()
	if s.started[0].closed.Load() != 1 {
		t.Fatal("idle worker survived shutdown")
	}
	busy.Done(true)
	if s.started[1].closed.Load() != 1 {
		t.Fatal("busy worker went idle after shutdown")
	}
	if _, err := p.Take(context.Background(), "a", -1, s.start); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("take after shutdown: %v", err)
	}
}
