package proc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// slottedWorker is a fakeWorker that accepts at most accept runs at once.
type slottedWorker struct {
	fakeWorker
	accept int
}

func (w *slottedWorker) Slots() int { return w.accept }

// gatedStarter starts slotted workers once gate is closed, counting the starts.
type gatedStarter struct {
	mu      sync.Mutex
	gate    chan struct{}
	accept  int
	err     error
	started []*slottedWorker
}

func (s *gatedStarter) start(ctx context.Context) (*slottedWorker, error) {
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	w := &slottedWorker{fakeWorker: fakeWorker{id: len(s.started) + 1}, accept: s.accept}
	s.started = append(s.started, w)
	return w, nil
}

func (s *gatedStarter) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started)
}

// takeAll takes n slots at once, while the starter is held, and returns the leases.
func takeAll(t *testing.T, p *Pool[*slottedWorker], s *gatedStarter, n, slots int) []*Lease[*slottedWorker] {
	t.Helper()
	s.gate = make(chan struct{})
	var mu sync.Mutex
	var leases []*Lease[*slottedWorker]
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := p.TakeShared(context.Background(), "a", GiB, offer(slots), s.start)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			leases = append(leases, l)
			mu.Unlock()
		}()
	}
	// Let every taker reach the pool before the first worker is up.
	deadline := time.Now().Add(5 * time.Second)
	for p.reserved() < min(n, slots) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(s.gate)
	wg.Wait()
	return leases
}

// reserved is the slots held or reserved across workers.
func (p *Pool[W]) reserved() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, e := range p.workers {
		n += e.inflight
	}
	return n
}

func TestTakeSharedStartsOneWorkerPerSlotsWorth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		runs, slots, accpt int
		want               int
	}{
		{"one run", 1, 4, 4, 1},
		{"a burst within one worker's slots", 4, 4, 4, 1},
		{"a burst past it", 9, 4, 4, 3},
		{"the worker accepts fewer slots than offered", 4, 4, 2, 2},
		{"one slot each", 3, 1, 1, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
			s := &gatedStarter{accept: tt.accpt}
			leases := takeAll(t, p, s, tt.runs, tt.slots)
			if got := s.count(); got != tt.want {
				t.Errorf("%d runs at %d slots started %d workers, want %d", tt.runs, tt.slots, got, tt.want)
			}
			per := map[*slottedWorker]int{}
			for _, l := range leases {
				per[l.Worker()]++
			}
			for w, n := range per {
				if n > w.accept {
					t.Errorf("worker %d serves %d runs, accepted %d", w.id, n, w.accept)
				}
			}
			for _, l := range leases {
				l.Done(true)
			}
			if p.Busy() != 0 {
				t.Errorf("busy %d after every run ended", p.Busy())
			}
		})
	}
}

func TestTakeSharedJoinsTheBusiestWorker(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &gatedStarter{accept: 4}
	ctx := context.Background()
	a, _ := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
	b, _ := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
	if a.Worker() != b.Worker() || s.count() != 1 {
		t.Fatalf("second run started a worker of its own (%d started)", s.count())
	}
	// A run of another identity or a larger size does not join.
	c, _ := p.TakeShared(ctx, "b", GiB, offer(4), s.start)
	d, _ := p.TakeShared(ctx, "a", 2*GiB, offer(4), s.start)
	if c.Worker() == a.Worker() || d.Worker() == a.Worker() || s.count() != 3 {
		t.Fatalf("a run joined a worker it does not fit (%d started)", s.count())
	}
	for _, l := range []*Lease[*slottedWorker]{a, b, c, d} {
		l.Done(true)
	}
	// The idle 1 GiB worker of "a" is covered by the 2 GiB one and exits.
	if got := s.started[0].closed.Load(); got != 1 {
		t.Errorf("covered idle worker closed %d times, want 1", got)
	}
	if p.Idle() != 2 {
		t.Errorf("idle %d, want 2 (b, and a at 2 GiB)", p.Idle())
	}
}

func TestSharedWorkerGivenBackUnkeptClosesAfterItsLastRun(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &gatedStarter{accept: 4}
	ctx := context.Background()
	a, _ := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
	b, _ := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
	w := a.Worker()
	a.Done(false)
	if w.closed.Load() != 0 {
		t.Fatal("closed while another run was in flight")
	}
	c, _ := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
	if c.Worker() == w {
		t.Error("a retiring worker took a new run")
	}
	b.Done(true)
	if w.closed.Load() != 1 {
		t.Errorf("closed %d times after its last run, want 1", w.closed.Load())
	}
	c.Done(true)
}

func TestTakeSharedWhileTheWorkerStarts(t *testing.T) {
	t.Parallel()
	t.Run("a start that fails fails every run waiting for it", func(t *testing.T) {
		p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
		boom := errors.New("no room")
		s := &gatedStarter{accept: 4, err: boom, gate: make(chan struct{})}
		errs := make(chan error, 3)
		for range 3 {
			go func() {
				_, err := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
				errs <- err
			}()
		}
		for p.reserved() < 3 {
			time.Sleep(time.Millisecond)
		}
		close(s.gate)
		for range 3 {
			if err := <-errs; !errors.Is(err, boom) {
				t.Errorf("err %v, want %v", err, boom)
			}
		}
		if p.reserved() != 0 || p.Busy() != 0 {
			t.Errorf("reserved %d busy %d after the failed start", p.reserved(), p.Busy())
		}
	})
	t.Run("a waiter whose context ends gives its slot back", func(t *testing.T) {
		p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
		s := &gatedStarter{accept: 4, gate: make(chan struct{})}
		first := make(chan *Lease[*slottedWorker], 1)
		go func() {
			l, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
			first <- l
		}()
		for p.reserved() < 1 {
			time.Sleep(time.Millisecond)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, err := p.TakeShared(ctx, "a", GiB, offer(4), s.start)
			done <- err
		}()
		for p.reserved() < 2 {
			time.Sleep(time.Millisecond)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("err %v, want context.Canceled", err)
		}
		close(s.gate)
		l := <-first
		if p.reserved() != 1 {
			t.Errorf("reserved %d, want 1 (the first run's)", p.reserved())
		}
		l.Done(true)
	})
	t.Run("the starter's cancellation does not fail a waiter", func(t *testing.T) {
		p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
		s := &gatedStarter{accept: 4, gate: make(chan struct{})}
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _, _ = p.TakeShared(ctx, "a", GiB, offer(4), s.start) }()
		for p.reserved() < 1 {
			time.Sleep(time.Millisecond)
		}
		got := make(chan *Lease[*slottedWorker], 1)
		go func() {
			l, err := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
			if err != nil {
				t.Error(err)
			}
			got <- l
		}()
		for p.reserved() < 2 {
			time.Sleep(time.Millisecond)
		}
		cancel() // the first start fails with the starter's context
		for p.reserved() < 1 || s.count() > 0 {
			time.Sleep(time.Millisecond)
		}
		close(s.gate)
		if l := <-got; l != nil {
			l.Done(true)
		}
		if s.count() != 1 {
			t.Errorf("%d workers started, want 1", s.count())
		}
	})
}

func TestNegativeLingerGivesEveryRunItsOwnWorker(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch), Linger: -1})
	s := &gatedStarter{accept: 4}
	a, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
	b, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
	if a.Worker() == b.Worker() {
		t.Error("two runs share a single-use worker")
	}
	a.Done(true)
	b.Done(true)
	if s.started[0].closed.Load() != 1 || s.started[1].closed.Load() != 1 || p.Idle() != 0 {
		t.Error("single-use workers stayed up")
	}
}

func TestResidentOfASharedWorker(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &gatedStarter{accept: 4}
	a, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
	b, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), s.start)
	w := a.Worker()
	r := p.Resident(w)
	if r.Idle() {
		t.Error("idle with two runs in flight")
	}
	r.Yield()
	a.Done(true)
	if w.closed.Load() != 0 {
		t.Error("yielded worker closed with a run in flight")
	}
	b.Done(true)
	if w.closed.Load() != 1 {
		t.Error("yielded worker did not close after its runs")
	}
}

// offer offers every new worker slots slots at 1 GiB.
func offer(slots int) func(int64) (Offer, bool) {
	return func(int64) (Offer, bool) { return Offer{Slots: slots, Size: GiB}, true }
}

func TestTakeSharedWaitsForRoomWhenTheOfferHasNone(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	s := &gatedStarter{accept: 2}
	budget := int64(GiB) // room for one 1 GiB worker
	o := func(running int64) (Offer, bool) { return Offer{Slots: 2, Size: GiB}, running+GiB <= budget }
	ctx := context.Background()
	a, _ := p.TakeShared(ctx, "a", GiB, o, s.start)
	b, _ := p.TakeShared(ctx, "a", GiB, o, s.start)
	got := make(chan *Lease[*slottedWorker], 1)
	go func() {
		l, err := p.TakeShared(ctx, "a", GiB, o, s.start)
		if err != nil {
			t.Error(err)
		}
		got <- l
	}()
	select {
	case <-got:
		t.Fatal("a third run started past the budget")
	case <-time.After(50 * time.Millisecond):
	}
	a.Done(true)
	c := <-got
	if c.Worker() != b.Worker() || s.count() != 1 {
		t.Errorf("the waiting run did not take the freed slot (%d started)", s.count())
	}
	b.Done(true)
	c.Done(true)
	// Another identity with no worker starts one, room or not.
	d, err := p.TakeShared(ctx, "b", GiB, o, s.start)
	if err != nil || s.count() != 2 {
		t.Fatalf("an identity with no worker did not start one: %v", err)
	}
	d.Done(true)
}

// An offer that says Alone (a workspace's one process) never starts a second worker of the
// identity while one that fits takes runs: the run waits for its slot, room or not, and takes it
// when it frees. One that does not fit the run, or retires, does not hold it back; one that fails
// or is retired while a run waits wakes the run when its own run ends, and the run starts another.
func TestTakeSharedAloneWaitsForTheOneWorker(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		first  int64  // the size the first run started its worker at
		retire bool   // the first lease is asked to retire before the second run comes
		want   int64  // the second run's size
		waits  bool   // the second run waits for the first's slot
		then   string // while it waits, the first run: "done", "failed" (Done(false): its worker died or failed), "retired" (Retire, then Done)
		starts int    // workers started in all
	}{
		{"its slot taken: the run waits for it", GiB, false, GiB, true, "done", 1},
		{"too small for the run: a larger one starts", GiB, false, 2 * GiB, false, "", 2},
		{"retiring: another starts", GiB, true, GiB, false, "", 2},
		{"failed while the run waits: another starts", GiB, false, GiB, true, "failed", 2},
		{"retired while the run waits: another starts", GiB, false, GiB, true, "retired", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
			s := &gatedStarter{accept: 1}
			alone := func(size int64) func(int64) (Offer, bool) {
				return func(int64) (Offer, bool) { return Offer{Slots: 1, Size: size, Alone: true}, true }
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			a, err := p.TakeShared(ctx, "ws", c.first, alone(c.first), s.start)
			if err != nil {
				t.Fatal(err)
			}
			if c.retire {
				a.Retire()
			}
			got := make(chan *Lease[*slottedWorker], 1)
			go func() {
				l, err := p.TakeShared(ctx, "ws", c.want, alone(c.want), s.start)
				if err != nil {
					t.Error(err)
				}
				got <- l
			}()
			var b *Lease[*slottedWorker]
			if c.waits {
				// It waits: held there until the first run gives its slot back.
				for p.Waiting() == 0 {
					select {
					case b = <-got:
						t.Fatalf("the run did not wait: worker %d of %d started", b.Worker().id, s.count())
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(time.Millisecond):
					}
				}
				switch c.then {
				case "failed":
					a.Done(false)
				case "retired":
					a.Retire()
					a.Done(true)
				default:
					a.Done(true)
				}
				b = <-got
			} else {
				b = <-got
				a.Done(true)
			}
			if s.count() != c.starts || (c.starts == 1) != (b.Worker() == a.Worker()) {
				t.Errorf("%d workers started, the run on worker %d after worker %d's, want %d started", s.count(), b.Worker().id, a.Worker().id, c.starts)
			}
			if n := p.Waiting(); n != 0 {
				t.Errorf("%d runs still waiting", n)
			}
			b.Done(true)
		})
	}
}

func TestAYieldWhileTheWorkerStartsRetiresItOnceUp(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	w := &slottedWorker{fakeWorker: fakeWorker{id: 1}, accept: 4}
	start := func(context.Context) (*slottedWorker, error) {
		// The ledger asks the worker to yield while its lease is held and it is not up yet.
		p.Resident(w).Yield()
		return w, nil
	}
	l, err := p.TakeShared(context.Background(), "a", GiB, offer(4), start)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := p.TakeShared(context.Background(), "a", GiB, offer(4), (&gatedStarter{accept: 4}).start)
	if other.Worker() == w {
		t.Error("a worker asked to yield took a second run")
	}
	l.Done(true)
	if w.closed.Load() != 1 {
		t.Errorf("a worker asked to yield while starting closed %d times after its run, want 1", w.closed.Load())
	}
	other.Done(true)
}

// A yield is remembered for a worker that is still starting, and for none that is gone: the ledger
// may ask one whose entry has left the pool, and a pool that lives for weeks must not hold every
// such worker (JK-VEZAS).
func TestAYieldOfAWorkerThatIsGoneIsNotRemembered(t *testing.T) {
	t.Parallel()
	p := NewPool[*slottedWorker](PoolConfig{Clock: NewFakeClock(epoch)})
	remembered := func() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.yielded) }
	take := func(start func(context.Context) (*slottedWorker, error)) (*Lease[*slottedWorker], error) {
		return p.TakeShared(context.Background(), "a", GiB, offer(1), start)
	}
	gone := &slottedWorker{accept: 1}
	p.Resident(gone).Yield()
	if n := remembered(); n != 0 {
		t.Errorf("%d yields remembered with nothing starting", n)
	}
	// Asked while it starts, a worker retires once it is up; one gone, asked beside it, is let go.
	w := &slottedWorker{fakeWorker: fakeWorker{id: 1}, accept: 1}
	l, err := take(func(context.Context) (*slottedWorker, error) {
		p.Resident(gone).Yield()
		p.Resident(w).Yield()
		return w, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := remembered(); n != 0 {
		t.Errorf("%d yields remembered after the start", n)
	}
	l.Done(true)
	if w.closed.Load() != 1 {
		t.Error("a worker asked to yield while it started stayed up")
	}
	// A start that fails lets go of them too.
	if _, err := take(func(context.Context) (*slottedWorker, error) {
		p.Resident(w).Yield()
		return nil, errors.New("no start")
	}); err == nil {
		t.Fatal("no error")
	}
	if n := remembered(); n != 0 {
		t.Errorf("%d yields remembered after a failed start", n)
	}
}
