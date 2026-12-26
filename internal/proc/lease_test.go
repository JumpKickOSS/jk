package proc

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var epoch = time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

type ledgerOpt func(*LeaseConfig)

func newLedger(budget int64, slots int, opts ...ledgerOpt) (*Leases, *FakeClock) {
	clock := NewFakeClock(epoch)
	cfg := LeaseConfig{
		Capacity: func() int64 { return budget },
		Slots:    func() int { return slots },
		Clock:    clock,
	}
	for _, o := range opts {
		o(&cfg)
	}
	return NewLeases(cfg), clock
}

func waitAtMost(d time.Duration) ledgerOpt { return func(c *LeaseConfig) { c.WaitAtMost = d } }

type result struct {
	g   *Grant
	err error
}

func acquireAsync(l *Leases, d Demand) <-chan result {
	out := make(chan result, 1)
	go func() {
		g, err := l.Acquire(context.Background(), d)
		out <- result{g, err}
	}()
	return out
}

func job(n int64, bytes int64) Demand {
	return Demand{Bytes: bytes, Slot: true, Owner: "job #" + strconv.FormatInt(n, 10), Group: n}
}

func awaitQueued(t *testing.T, l *Leases, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for l.Queued() < n {
		if time.Now().After(deadline) {
			t.Fatalf("queued %d, want %d", l.Queued(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func get(t *testing.T, c <-chan result) result {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no answer within 5s")
		return result{}
	}
}

func granted(t *testing.T, c <-chan result) *Grant {
	t.Helper()
	r := get(t, c)
	if r.err != nil {
		t.Fatalf("refused: %v", r.err)
	}
	return r.g
}

func refused(t *testing.T, c <-chan result) error {
	t.Helper()
	r := get(t, c)
	if r.err == nil {
		r.g.Release()
		t.Fatalf("granted %d bytes", r.g.Bytes())
	}
	return r.err
}

func pending(t *testing.T, c <-chan result) {
	t.Helper()
	select {
	case r := <-c:
		t.Fatalf("answered early: %+v", r)
	default:
	}
}

func mustAcquire(t *testing.T, l *Leases, d Demand) *Grant {
	t.Helper()
	g, err := l.Acquire(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestHeapLeaseIsTheLargerOfTheFloorAndTwelvePercent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		heap, want int64
	}{
		{0, 160 * MiB},
		{128 * MiB, 288 * MiB},
		{1 * GiB, 1*GiB + 160*MiB},
		{4 * GiB, 4*GiB + 515396075}, // 12% of 4 GiB, truncated
		{-5, 160 * MiB},
	}
	for _, tt := range tests {
		if got := HeapLease(tt.heap); got != tt.want {
			t.Errorf("HeapLease(%s) = %d, want %d", FormatBytes(tt.heap), got, tt.want)
		}
	}
}

func TestCeilingAndHeadroom(t *testing.T) {
	t.Parallel()
	tests := []struct {
		budget       int64
		cautious     bool
		ceil, headrm int64
	}{
		{4 * GiB, false, 8 * GiB, GiB},
		{4 * GiB, true, 6 * GiB, 2 * GiB},
		{40 * GiB, false, 80 * GiB, 4 * GiB},
		{40 * GiB, true, 60 * GiB, 8 * GiB},
	}
	for _, tt := range tests {
		if c := Ceiling(tt.budget, tt.cautious); c != tt.ceil {
			t.Errorf("Ceiling(%d,%v) = %d", tt.budget, tt.cautious, c)
		}
		if h := OverbookHeadroom(tt.budget, tt.cautious); h != tt.headrm {
			t.Errorf("OverbookHeadroom(%d,%v) = %d", tt.budget, tt.cautious, h)
		}
	}
}

func TestFarOverLease(t *testing.T) {
	t.Parallel()
	tests := []struct {
		lease, rss int64
		want       bool
	}{
		{GiB, 2 * GiB, false},         // 1 GiB over: not past the floor
		{GiB, 2*GiB + MiB, true},      // past the 1 GiB floor
		{8 * GiB, 9*GiB + MiB, false}, // a quarter of 8 GiB is 2 GiB
		{8 * GiB, 10*GiB + MiB, true}, // past the quarter
		{GiB, 0, false},
	}
	for _, tt := range tests {
		if got := FarOverLease(tt.lease, tt.rss); got != tt.want {
			t.Errorf("FarOverLease(%s, %s) = %v", FormatBytes(tt.lease), FormatBytes(tt.rss), got)
		}
	}
}

func TestALeaseLargerThanTheBudgetIsClampedAndRunsAlone(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	g := mustAcquire(t, l, Demand{Bytes: 3 * GiB / 2, Ceiling: 3 * GiB / 2, Owner: "big"})
	if g.Bytes() != GiB || !g.Clamped() {
		t.Fatalf("lease %d clamped=%v", g.Bytes(), g.Clamped())
	}
	next := acquireAsync(l, Demand{Bytes: MiB, Owner: "small"})
	awaitQueued(t, l, 1)
	g.Release()
	granted(t, next).Release()
}

func TestACeilingPastTwiceTheBudgetIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	_, err := l.Acquire(context.Background(), Demand{Bytes: GiB, Ceiling: 4 * GiB, Owner: "job #7"})
	var r *RefusedError
	if !errors.As(err, &r) {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"job #7 needs 4.0 GiB", "2.0 GiB", "1.0 GiB worker budget"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q lacks %q", err, want)
		}
	}
	if l.Queued() != 0 {
		t.Error("a refused lease stayed queued")
	}
}

func TestAQueuedLeaseIsRefusedOnceTheBudgetFallsBelowHalfOfIt(t *testing.T) {
	t.Parallel()
	var budget atomic.Int64
	budget.Store(4 * GiB)
	clock := NewFakeClock(epoch)
	l := NewLeases(LeaseConfig{Capacity: budget.Load, Slots: func() int { return 8 }, Clock: clock})
	held := mustAcquire(t, l, job(3, 3*GiB))
	defer held.Release()
	waiting := acquireAsync(l, Demand{Bytes: 3 * GiB, Ceiling: 3 * GiB, Owner: "job #7"})
	awaitQueued(t, l, 1)
	budget.Store(GiB)
	clock.BlockUntil(1)
	clock.Advance(time.Second)
	var r *RefusedError
	if err := refused(t, waiting); !errors.As(err, &r) {
		t.Fatalf("err %v", err)
	}
}

func TestWaitersAreGrantedInArrivalOrder(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	held := mustAcquire(t, l, job(1, GiB))
	var order []string
	var mu sync.Mutex
	var chans []<-chan result
	for i, name := range []string{"a", "b", "c"} {
		d := Demand{Bytes: GiB, Owner: name}
		c := make(chan result, 1)
		go func() {
			g, err := l.Acquire(context.Background(), d)
			mu.Lock()
			order = append(order, d.Owner)
			mu.Unlock()
			c <- result{g, err}
		}()
		chans = append(chans, c)
		awaitQueued(t, l, i+1)
	}
	held.Release()
	for _, c := range chans {
		granted(t, c).Release()
	}
	if strings.Join(order, "") != "abc" {
		t.Fatalf("granted %v", order)
	}
}

// A small lease that would fit does not jump a larger one waiting ahead of it.
func TestASmallLeaseDoesNotJumpTheQueue(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	held := mustAcquire(t, l, Demand{Bytes: GiB / 2, Owner: "holder"})
	big := acquireAsync(l, Demand{Bytes: GiB, Owner: "big"})
	awaitQueued(t, l, 1)
	small := acquireAsync(l, Demand{Bytes: MiB, Owner: "small"})
	awaitQueued(t, l, 2)
	pending(t, small)
	held.Release()
	b := granted(t, big)
	pending(t, small)
	b.Release()
	granted(t, small).Release()
}

func TestCancellingAGroupDropsItsQueuedLease(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	held := mustAcquire(t, l, job(1, GiB))
	defer held.Release()
	waiting := acquireAsync(l, job(7, GiB))
	other := acquireAsync(l, job(8, MiB))
	awaitQueued(t, l, 2)
	l.CancelGroup(7)
	if err := refused(t, waiting); !errors.Is(err, ErrLeaseCancelled) {
		t.Fatalf("err %v", err)
	}
	if l.Queued() != 1 {
		t.Fatalf("queued %d", l.Queued())
	}
	pending(t, other)
}

func TestALeaseWhoseContextEndsLeavesTheQueueAndTheNextIsGranted(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	held := mustAcquire(t, l, job(1, GiB/2))
	defer held.Release()
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := l.Acquire(ctx, job(2, GiB))
		first <- err
	}()
	awaitQueued(t, l, 1)
	second := acquireAsync(l, job(3, GiB/4))
	awaitQueued(t, l, 2)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	granted(t, second).Release()
}

func TestASlottedLeaseWaitsForASlotEvenWhenMemoryIsFree(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(8*GiB, 1)
	held := mustAcquire(t, l, job(1, MiB))
	var waits []Wait
	var mu sync.Mutex
	d := job(2, MiB)
	d.OnWait = func(w Wait) { mu.Lock(); waits = append(waits, w); mu.Unlock() }
	waiting := acquireAsync(l, d)
	awaitQueued(t, l, 1)
	if s := l.Snapshot(); !strings.Contains(s.Waiting, "needs a slot (1/1 running)") {
		t.Errorf("waiting line %q", s.Waiting)
	}
	held.Release()
	granted(t, waiting).Release()
	mu.Lock()
	defer mu.Unlock()
	if len(waits) < 2 || waits[0].Reason != HoldSlot || waits[len(waits)-1].Reason != HoldNone {
		t.Fatalf("waits %+v", waits)
	}
}

func TestAMemoryWaitIsReportedAsMemory(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(GiB, 8)
	held := mustAcquire(t, l, job(1, GiB))
	reasons := make(chan HoldReason, 4)
	d := job(2, GiB/2)
	d.OnWait = func(w Wait) { reasons <- w.Reason }
	waiting := acquireAsync(l, d)
	if r := <-reasons; r != HoldMemory {
		t.Fatalf("reason %q", r)
	}
	held.Release()
	granted(t, waiting).Release()
}

type fakeResident struct {
	idle    atomic.Bool
	yielded chan struct{}
	onYield func()
}

func newResident(idle bool) *fakeResident {
	r := &fakeResident{yielded: make(chan struct{}, 1)}
	r.idle.Store(idle)
	return r
}

func (r *fakeResident) Idle() bool { return r.idle.Load() }

func (r *fakeResident) Yield() {
	if r.onYield != nil {
		r.onYield()
	}
	r.yielded <- struct{}{}
}

func TestAResidentLeasesMemoryButLeavesTheSlotToRunningWork(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 1)
	res := mustAcquire(t, l, Demand{Bytes: GiB, Slot: true, Owner: "script host", Resident: newResident(true)})
	defer res.Release()
	work := mustAcquire(t, l, job(1, GiB))
	work.Release()
}

func TestAWholeBudgetHeadMakesAnIdleResidentLetGoAndTheQueueDrains(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 8)
	r := newResident(true)
	var res *Grant
	r.onYield = func() { res.Release() }
	res = mustAcquire(t, l, Demand{Bytes: GiB, Owner: "script host", Resident: r})
	head := acquireAsync(l, job(1, 4*GiB))
	g := granted(t, head)
	select {
	case <-r.yielded:
	default:
		t.Fatal("the resident was not asked to exit")
	}
	g.Release()
}

func TestAResidentIsNotAskedToExitWhileWorkingLeasesHoldTheMemory(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 8)
	r := newResident(true)
	res := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "script host", Resident: r})
	defer res.Release()
	work := mustAcquire(t, l, job(1, 3*GiB))
	head := acquireAsync(l, job(2, 2*GiB))
	awaitQueued(t, l, 1)
	select {
	case <-r.yielded:
		t.Fatal("the resident was asked to exit while a working lease held the room")
	case <-time.After(20 * time.Millisecond):
	}
	if s := l.Snapshot(); !strings.Contains(s.Waiting, "held by script host 1.0 GiB, job #1 3.0 GiB") {
		t.Errorf("waiting line %q", s.Waiting)
	}
	work.Release()
	granted(t, head).Release()
}

func TestAResizedLeaseChargesWhatTheWorkerReportsAndAShrinkLetsAWaiterIn(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 8)
	g := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "compiler"})
	g.Resize(4 * GiB)
	if s := l.Snapshot(); s.Charged != 4*GiB {
		t.Fatalf("charged %d", s.Charged)
	}
	waiting := acquireAsync(l, job(1, 2*GiB))
	awaitQueued(t, l, 1)
	g.Resize(GiB)
	granted(t, waiting).Release()
	g.Release()
	g.Release() // a second release does nothing
	if s := l.Snapshot(); s.Charged != 0 || s.Slots != 0 {
		t.Fatalf("after release %+v", s)
	}
}

// Deadline cases, on a clock the test advances.

func TestALeaseThatFitsButStaysBlockedFailsAtItsDeadlineNamingTheMemory(t *testing.T) {
	t.Parallel()
	l, clock := newLedger(4*GiB, 8, waitAtMost(300*time.Millisecond))
	held := mustAcquire(t, l, job(3, 3*GiB))
	waiting := acquireAsync(l, job(7, 2*GiB))
	awaitQueued(t, l, 1)
	clock.BlockUntil(1)
	pending(t, waiting)
	clock.Advance(300 * time.Millisecond)
	err := refused(t, waiting)
	msg := err.Error()
	for _, want := range []string{
		"job #7 waited 0.3s for memory and gave up",
		"needs 2.0 GiB (1.0 GiB free of the 4.0 GiB worker budget)",
		"held by job #3 3.0 GiB",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q lacks %q", msg, want)
		}
	}
	if l.Queued() != 0 || l.Snapshot().Charged != 3*GiB {
		t.Fatalf("after giving up %+v", l.Snapshot())
	}
	held.Release()
	mustAcquire(t, l, job(8, 2*GiB)).Release()
}

// The deadline counts from the line's last grant: a long wait in a moving line is not a stall.
func TestALeaseInALineThatKeepsMovingOutlastsTheDeadline(t *testing.T) {
	t.Parallel()
	l, clock := newLedger(4*GiB, 8, waitAtMost(400*time.Millisecond))
	held := mustAcquire(t, l, job(3, 3*GiB))
	first := acquireAsync(l, job(4, 3*GiB))
	awaitQueued(t, l, 1)
	second := acquireAsync(l, job(5, 3*GiB))
	awaitQueued(t, l, 2)
	last := acquireAsync(l, job(7, 3*GiB))
	awaitQueued(t, l, 3)
	for _, next := range []<-chan result{first, second} {
		clock.BlockUntil(l.Queued())
		clock.Advance(250 * time.Millisecond)
		held.Release()
		held = granted(t, next)
	}
	clock.BlockUntil(1)
	clock.Advance(250 * time.Millisecond)
	held.Release()
	g := granted(t, last)
	if clock.Now().Sub(epoch) <= 600*time.Millisecond {
		t.Errorf("clock %v", clock.Now().Sub(epoch))
	}
	g.Release()
}

func TestALeaseThatGivesUpAfterTheLineMovedSaysHowLongItStoodStill(t *testing.T) {
	t.Parallel()
	l, clock := newLedger(4*GiB, 8, waitAtMost(400*time.Millisecond))
	held := mustAcquire(t, l, job(3, 3*GiB))
	first := acquireAsync(l, job(4, 3*GiB))
	awaitQueued(t, l, 1)
	last := acquireAsync(l, job(7, 3*GiB))
	awaitQueued(t, l, 2)
	clock.BlockUntil(2)
	clock.Advance(250 * time.Millisecond)
	held.Release()
	moved := granted(t, first)
	defer moved.Release()
	clock.BlockUntil(1)
	clock.Advance(400 * time.Millisecond)
	msg := refused(t, last).Error()
	if !strings.HasPrefix(msg, "job #7 waited ") ||
		!strings.Contains(msg, "s for memory, the last 0.4s with no lease granted to anyone, and gave up: needs 3.0 GiB") {
		t.Fatalf("message %q", msg)
	}
	if l.Queued() != 0 {
		t.Error("still queued")
	}
}

// A lease whose own group's working lease holds the room it needs waits past the deadline: that
// holder frees it as it ends, and giving up would only fail the request that holds the memory.
func TestALeaseBehindItsOwnGroupOutlastsTheDeadline(t *testing.T) {
	t.Parallel()
	l, clock := newLedger(4*GiB, 8, waitAtMost(200*time.Millisecond))
	sibling := mustAcquire(t, l, job(7, 3*GiB))
	waiting := acquireAsync(l, job(7, 2*GiB))
	awaitQueued(t, l, 1)
	for i := 0; i < 3; i++ {
		clock.BlockUntil(1)
		clock.Advance(250 * time.Millisecond)
	}
	clock.BlockUntil(1)
	pending(t, waiting)
	sibling.Release()
	granted(t, waiting).Release()
}

func TestALeaseItsOwnGroupCannotMakeRoomForStillFailsAtItsDeadline(t *testing.T) {
	t.Parallel()
	l, clock := newLedger(4*GiB, 8, waitAtMost(300*time.Millisecond))
	other := mustAcquire(t, l, job(3, 3*GiB))
	defer other.Release()
	own := mustAcquire(t, l, job(7, GiB/2))
	defer own.Release()
	waiting := acquireAsync(l, job(7, 2*GiB))
	awaitQueued(t, l, 1)
	clock.BlockUntil(1)
	clock.Advance(300 * time.Millisecond)
	msg := refused(t, waiting).Error()
	if !strings.HasPrefix(msg, "job #7 waited 0.3s for memory and gave up") || !strings.Contains(msg, "held by job #3 3.0 GiB") {
		t.Fatalf("message %q", msg)
	}
}

func TestALeaseGrantedBeforeItsDeadlineIsNotFailed(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 8, waitAtMost(30*time.Second))
	held := mustAcquire(t, l, job(3, 3*GiB))
	waiting := acquireAsync(l, job(7, 2*GiB))
	awaitQueued(t, l, 1)
	held.Release()
	if g := granted(t, waiting); g.Bytes() != 2*GiB {
		t.Fatalf("bytes %d", g.Bytes())
	}
}

// Resident-set charging and overbooking.

type fakeRSS struct {
	mu  sync.Mutex
	rss map[int]int64
}

func (f *fakeRSS) TreeRSS(pid int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.rss[pid]; ok {
		return v, nil
	}
	return -1, errors.New("gone")
}

type fakeOverbook struct{ r OverbookReading }

func (f fakeOverbook) Read() OverbookReading { return f.r }

func TestAWorkerOverItsLeaseIsChargedItsResidentSet(t *testing.T) {
	t.Parallel()
	rss := &fakeRSS{rss: map[int]int64{}}
	var logs []string
	var mu sync.Mutex
	l, _ := newLedger(8*GiB, 8, func(c *LeaseConfig) {
		c.RSS = rss
		c.Log = func(s string) { mu.Lock(); logs = append(logs, s); mu.Unlock() }
	})
	g := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "test worker"})
	pid := selfPID() // any live pid; the reader is fake
	g.Watch(pid)
	rss.rss[pid] = 3 * GiB
	l.Sample()
	s := l.Snapshot()
	if s.Charged != 3*GiB {
		t.Fatalf("charged %s", FormatBytes(s.Charged))
	}
	if !strings.Contains(s.OverLease, "test worker using 3.0 GiB, leased 1.0 GiB") {
		t.Errorf("over-lease %q", s.OverLease)
	}
	mu.Lock()
	if len(logs) != 1 || !strings.Contains(logs[0], "nothing overbooked") {
		t.Errorf("logs %q", logs)
	}
	mu.Unlock()
	g.Release()
	if s := l.Snapshot(); s.Charged != 0 || s.OverLease != "" {
		t.Fatalf("after release %+v", s)
	}
}

func TestOverbookGrantsPastTheBudgetWhileTheHostHasRoomButNeverPastTwiceIt(t *testing.T) {
	t.Parallel()
	roomy := fakeOverbook{OverbookReading{Enabled: true, FreeBytes: 32 * GiB, PressureLow: true}}
	tests := []struct {
		name    string
		source  OverbookSource
		held    []int64
		next    int64
		granted bool
	}{
		{name: "the host has room", source: roomy, held: []int64{3 * GiB}, next: 3 * GiB, granted: true},
		{name: "up to twice the budget", source: roomy, held: []int64{4 * GiB, 2 * GiB}, next: 2 * GiB, granted: true},
		{name: "never past twice the budget", source: roomy, held: []int64{4 * GiB, 3 * GiB}, next: 2 * GiB},
		{name: "overbooking off", source: fakeOverbook{OverbookReading{FreeBytes: 32 * GiB, PressureLow: true}}, held: []int64{3 * GiB}, next: 3 * GiB},
		{name: "pressure high", source: fakeOverbook{OverbookReading{Enabled: true, FreeBytes: 32 * GiB}}, held: []int64{3 * GiB}, next: 3 * GiB},
		{name: "free does not cover the headroom", source: fakeOverbook{OverbookReading{Enabled: true, FreeBytes: 3*GiB + GiB/2, PressureLow: true}}, held: []int64{3 * GiB}, next: 3 * GiB},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, _ := newLedger(4*GiB, 8, func(c *LeaseConfig) { c.Overbook = tt.source })
			var held, overBytes int64
			overLeases := 0
			for _, b := range tt.held {
				g := mustAcquire(t, l, Demand{Bytes: b, Owner: "held"})
				defer g.Release()
				held += b
				if g.Overbooked() {
					overLeases++
					overBytes += b
				}
			}
			if ok := l.AdmitsNow(Demand{Bytes: tt.next, Owner: "next"}); ok != tt.granted {
				t.Fatalf("admits %v, want %v", ok, tt.granted)
			}
			if !tt.granted {
				return
			}
			g := mustAcquire(t, l, Demand{Bytes: tt.next, Owner: "next"})
			defer g.Release()
			if !g.Overbooked() {
				t.Error("grant not marked overbooked")
			}
			if s := l.Snapshot(); s.Overbooked != held+tt.next-4*GiB {
				t.Errorf("overbooked %s", FormatBytes(s.Overbooked))
			}
			// Status says what holds the part past the budget (ticket JK-4FR0Y).
			if s := l.Snapshot(); s.OverbookedLeases != overLeases+1 || s.OverbookedBytes != overBytes+tt.next || s.Excess != 0 || s.Others != 0 {
				t.Errorf("snapshot counts %d overbooked lease(s) of %s, excess %s, others %s; want %d of %s",
					s.OverbookedLeases, FormatBytes(s.OverbookedBytes), FormatBytes(s.Excess), FormatBytes(s.Others), overLeases+1, FormatBytes(overBytes+tt.next))
			}
		})
	}
}

// Two grants on one cached sample cannot both count the same free memory.
func TestOverbookedGrantsSpendTheSample(t *testing.T) {
	t.Parallel()
	src := fakeOverbook{OverbookReading{Enabled: true, FreeBytes: 4 * GiB, PressureLow: true}}
	l, _ := newLedger(4*GiB, 8, func(c *LeaseConfig) { c.Overbook = src })
	a := mustAcquire(t, l, Demand{Bytes: 4 * GiB, Owner: "a"})
	defer a.Release()
	b := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "b"}) // 4 GiB free covers 2 + 1 headroom
	defer b.Release()
	if l.AdmitsNow(Demand{Bytes: 2 * GiB, Owner: "c"}) {
		t.Fatal("a second overbook counted the free memory the first one spent")
	}
}

// A granted lease keeps nothing of its wait: OnWait (which a caller closes over the step and the
// job that asked) is not reachable from the grant. A warm worker holds its grant for its whole
// life, and through OnWait it held the job that started it, every action that job prepared.
func TestGrantDropsOnWait(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(1<<30, 4)
	type jobState struct{ prepared [1 << 16]byte }
	freed := make(chan struct{})
	g := func() *Grant {
		s := &jobState{}
		runtime.AddCleanup(s, func(struct{}) { close(freed) }, struct{}{})
		g, err := l.Acquire(context.Background(), Demand{Bytes: 64 << 20, Owner: "worker",
			OnWait: func(Wait) { _ = s.prepared[0] }})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}()
	defer g.Release()
	for i := 0; i < 20; i++ {
		runtime.GC()
		select {
		case <-freed:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatal("the grant still reaches what its OnWait closed over")
}

// A child lease (Demand.Parent: the test JVMs a worker's execution starts) is charged on its own,
// and the worker's tree reading, which holds the children, is charged less what they lease: the
// ledger counts each byte once, and the worker's own overrun still shows.
func TestAChildLeaseIsNotChargedTwiceThroughItsParentsTree(t *testing.T) {
	t.Parallel()
	rss := &fakeRSS{rss: map[int]int64{}}
	l, _ := newLedger(8*GiB, 8, func(c *LeaseConfig) { c.RSS = rss })
	worker := mustAcquire(t, l, Demand{Bytes: 256 * MiB, Owner: "driver"})
	pid := selfPID()
	worker.Watch(pid)
	child := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "suite JVMs", Parent: worker})
	for _, c := range []struct {
		name string
		tree int64
		want int64
	}{
		{"children within their lease", 256*MiB + 2*GiB, 256*MiB + 2*GiB},
		{"children under their lease", 256*MiB + GiB, 256*MiB + 2*GiB},
		{"the tree past both leases", 256*MiB + 3*GiB, 256*MiB + 3*GiB},
	} {
		rss.rss[pid] = c.tree
		l.Sample()
		if got := l.Snapshot().Charged; got != c.want {
			t.Errorf("%s: charged %s, want %s", c.name, FormatBytes(got), FormatBytes(c.want))
		}
	}
	// The children exit: their lease goes, and the tree reading is the driver's alone again.
	child.Release()
	rss.rss[pid] = 300 * MiB
	l.Sample()
	if got := l.Snapshot().Charged; got != 300*MiB {
		t.Errorf("after the children: charged %s, want 300 MiB", FormatBytes(got))
	}
	worker.Release()
	if got := l.Snapshot().Charged; got != 0 {
		t.Errorf("after both: charged %s", FormatBytes(got))
	}
	if _, err := (&Leases{}).Acquire(context.Background(), Demand{Bytes: 1, Parent: worker}); err == nil {
		t.Error("a child of another ledger's grant was accepted")
	}
}

// A lease reserves its Bytes, not its Ceiling: a generous ceiling over a small reservation leaves
// room for other work, and the reservation follows the resident set up while the process runs.
// Peak is the process's own, less what its children lease.
func TestAReservationBelowItsCeiling(t *testing.T) {
	t.Parallel()
	rss := &fakeRSS{rss: map[int]int64{}}
	l, _ := newLedger(8*GiB, 8, func(c *LeaseConfig) { c.RSS = rss })
	worker := mustAcquire(t, l, Demand{Bytes: GiB, Ceiling: 5 * GiB, Owner: "compiler"})
	pid := selfPID()
	worker.Watch(pid)
	if !l.AdmitsNow(Demand{Bytes: 6 * GiB, Owner: "tests"}) {
		t.Fatal("6 GiB beside a 1 GiB reservation under a 5 GiB ceiling, on 8 GiB: refused")
	}
	if l.AdmitsNow(Demand{Bytes: 6 * GiB, Ceiling: 12 * GiB, Owner: "tests"}) {
		t.Fatal("ceilings past twice the budget together: admitted")
	}
	rss.rss[pid] = 3 * GiB
	l.Sample()
	if got := l.Snapshot().Charged; got != 3*GiB {
		t.Errorf("charged %s, want the resident 3.0 GiB", FormatBytes(got))
	}
	if l.AdmitsNow(Demand{Bytes: 6 * GiB, Owner: "tests"}) {
		t.Error("6 GiB beside 3 GiB resident, on 8 GiB: admitted")
	}
	child := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "children", Parent: worker})
	rss.rss[pid] = 4 * GiB
	l.Sample()
	child.Release()
	rss.rss[pid] = 2 * GiB
	l.Sample()
	if got := worker.Peak(); got != 3*GiB {
		t.Errorf("peak %s, want 3.0 GiB (4.0 less the children's 1.0)", FormatBytes(got))
	}
	if worker.Ceiling() != 5*GiB {
		t.Errorf("ceiling %s", FormatBytes(worker.Ceiling()))
	}
}

// A child lease that fits only if its own parent goes (a retest's test JVMs remembered at 2.7 GiB
// beside the 1 GiB host that drives them, under a 3 GiB budget) is clamped to the room its parent
// leaves and granted at once: the parent holds its lease while the child runs, so waiting would
// last until the give-up. One that fits is not clamped; room another holder takes is still waited
// for.
func TestAChildLeaseIsClampedToTheRoomItsParentLeaves(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(3*GiB, 8)
	host := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "host"})
	tests := mustAcquire(t, l, Demand{Bytes: 2*GiB + 700*MiB, Ceiling: 2*GiB + 700*MiB, Owner: "test JVMs", Parent: host})
	if !tests.Clamped() || tests.Bytes() != 2*GiB {
		t.Errorf("child lease: %s, clamped %v; want the 2 GiB its parent leaves, clamped", FormatBytes(tests.Bytes()), tests.Clamped())
	}
	tests.Release()
	small := mustAcquire(t, l, Demand{Bytes: 512 * MiB, Owner: "test JVMs", Parent: host})
	if small.Clamped() || small.Bytes() != 512*MiB {
		t.Errorf("a child that fits: %s, clamped %v", FormatBytes(small.Bytes()), small.Clamped())
	}
	small.Release()
	other := mustAcquire(t, l, Demand{Bytes: GiB + 512*MiB, Owner: "another job"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if g, err := l.Acquire(ctx, Demand{Bytes: GiB, Owner: "test JVMs", Parent: host}); err == nil {
		g.Release()
		t.Errorf("a child granted into room another holder takes")
	}
	other.Release()
	host.Release()
}

// A lease asked for by a requester that holds others while it waits (Demand.Holding: an execution
// that holds its test JVMs' lease and asks for more to run one again on a larger heap) is clamped to
// the room those and its ancestors leave, and granted at once: they go only once it is answered.
// Room another holder takes is still waited for.
func TestALeaseNeverWaitsForWhatItsRequesterHolds(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(3*GiB, 8)
	worker := mustAcquire(t, l, Demand{Bytes: 512 * MiB, Owner: "worker"})
	children := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "test JVMs", Parent: worker})
	more := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "test JVMs (more)", Parent: worker, Holding: []*Grant{children}})
	if !more.Clamped() || more.Bytes() != 512*MiB {
		t.Errorf("more: %s, clamped %v; want the 512 MiB its worker and its execution's lease leave, clamped", FormatBytes(more.Bytes()), more.Clamped())
	}
	more.Release()
	children.Release()
	other := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "another job"})
	children = mustAcquire(t, l, Demand{Bytes: 256 * MiB, Owner: "test JVMs", Parent: worker})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if g, err := l.Acquire(ctx, Demand{Bytes: 512 * MiB, Owner: "test JVMs (more)", Parent: worker, Holding: []*Grant{children}}); err == nil {
		g.Release()
		t.Errorf("granted into room another holder takes")
	}
	children.Release()
	other.Release()
	worker.Release()
}

// A child lease whose ancestors take the whole budget (a host resident past its lease) is granted
// when nothing else is held: nothing could free room for it, and its parent waits for it. While
// another holder holds room, it waits for that holder.
func TestAChildOfAParentPastTheBudgetIsGrantedWhenNothingElseHolds(t *testing.T) {
	t.Parallel()
	rss := &fakeRSS{rss: map[int]int64{}}
	l, _ := newLedger(2*GiB, 8, func(c *LeaseConfig) { c.RSS = rss })
	host := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "host"})
	pid := selfPID()
	host.Watch(pid)
	rss.rss[pid] = 3 * GiB
	l.Sample()
	tests := mustAcquire(t, l, Demand{Bytes: 512 * MiB, Owner: "test JVMs", Parent: host})
	if !tests.Clamped() {
		t.Errorf("the child was not clamped: %s", FormatBytes(tests.Bytes()))
	}
	tests.Release()
	rss.rss[pid] = GiB
	l.Sample()
	other := mustAcquire(t, l, Demand{Bytes: 1, Owner: "another job"})
	rss.rss[pid] = 3 * GiB
	l.Sample()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if g, err := l.Acquire(ctx, Demand{Bytes: 512 * MiB, Owner: "test JVMs", Parent: host}); err == nil {
		g.Release()
		t.Errorf("granted while another holder holds room")
	}
	other.Release()
	host.Release()
}

// A child lease whose parent's ceiling is most of what held leases may grow to (the Java pack's
// host at 2.3 GiB under a 1.25 GiB budget, 2.5 GiB together) is granted at once, and the parent,
// which serves it, is never asked to exit for it: before, its ceiling was clamped to no less than
// its bytes and the line stood still until the give-up, asking the host to exit.
func TestAChildBesideAParentCeilingIsGrantedAndTheParentNotAskedToExit(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(1280*MiB, 8, waitAtMost(time.Second))
	host := newResident(false)
	parent := mustAcquire(t, l, Demand{Bytes: GiB, Ceiling: 2*GiB + 300*MiB, Owner: "host", Resident: host})
	g, err := l.Acquire(context.Background(), Demand{Bytes: 256 * MiB, Ceiling: GiB, Owner: "test JVMs", Parent: parent})
	if err != nil {
		t.Fatal(err)
	}
	if !g.Clamped() || g.Ceiling() > 212*MiB {
		t.Errorf("child: %s reserved under %s, clamped %v; want the ceiling clamped to the 212 MiB the host leaves", FormatBytes(g.Bytes()), FormatBytes(g.Ceiling()), g.Clamped())
	}
	select {
	case <-host.yielded:
		t.Errorf("the host serving the child was asked to exit")
	default:
	}
	g.Release()
	parent.Release()
}

// A child lease that is waiting, refused or cancelled is none of its parent's: a worker that lives
// for weeks keeps no record of the leases that never came of it (JK-VEZAS).
func TestAWorkerKeepsOnlyTheChildrenItHolds(t *testing.T) {
	t.Parallel()
	l, _ := newLedger(4*GiB, 8)
	worker := mustAcquire(t, l, Demand{Bytes: GiB, Owner: "host"})
	defer worker.Release()
	other := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "other"})
	children := func() int { l.mu.Lock(); defer l.mu.Unlock(); return len(worker.w.children) }
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := l.Acquire(ctx, Demand{Bytes: 2 * GiB, Owner: "children", Parent: worker})
		got <- err
	}()
	awaitQueued(t, l, 1)
	if n := children(); n != 0 {
		t.Errorf("%d children while one waits", n)
	}
	cancel()
	if err := <-got; err == nil {
		t.Fatal("a cancelled child lease was granted")
	}
	if n := children(); n != 0 {
		t.Errorf("%d children after one was cancelled", n)
	}
	other.Release()
	child := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "children", Parent: worker})
	if n := children(); n != 1 {
		t.Errorf("%d children while one is held", n)
	}
	child.Release()
	if n := children(); n != 0 {
		t.Errorf("%d children after the release", n)
	}
}
