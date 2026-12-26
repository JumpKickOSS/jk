package proc

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

type fakeHeap struct {
	mu          sync.Mutex
	max         int64
	committed   int64
	live        int64 // what a collection leaves
	collections int
	block       chan struct{} // when set, Collect waits on it
}

func (h *fakeHeap) Max() int64 { return h.max }
func (h *fakeHeap) Committed() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.committed
}
func (h *fakeHeap) Used() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live
}
func (h *fakeHeap) Collect() {
	if h.block != nil {
		<-h.block
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.collections++
	h.committed = h.live
}
func (h *fakeHeap) setCommitted(b int64) { h.mu.Lock(); h.committed = b; h.mu.Unlock() }

type fakeHost struct{ avail atomic.Int64 }

func (f *fakeHost) Read() HostMemory { return HostMemory{Total: 64 * GiB, Available: f.avail.Load()} }

func newAdmission(heap *fakeHeap, timing AdmissionTiming) (*Admission, *FakeClock, *fakeHost) {
	clock := NewFakeClock(epoch)
	host := &fakeHost{}
	host.avail.Store(32 * GiB)
	if timing.Report == 0 {
		timing.Report = time.Minute
	}
	if timing.FairWait == 0 {
		timing.FairWait = 5 * time.Minute
	}
	a := NewAdmission(AdmissionConfig{Heap: heap, Host: host, Timing: timing, Reserve: 32 * MiB, Clock: clock})
	return a, clock, host
}

func admitAsync(a *Admission, j Job, draining func() bool) <-chan Verdict {
	out := make(chan Verdict, 1)
	go func() { out <- a.Admit(context.Background(), j, nil, draining) }()
	return out
}

func awaitAdmissionQueued(t *testing.T, a *Admission, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for a.Queued() < n {
		if time.Now().After(deadline) {
			t.Fatalf("queued %d, want %d", a.Queued(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func verdict(t *testing.T, c <-chan Verdict) Verdict {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no verdict within 5s")
		return 0
	}
}

func noVerdict(t *testing.T, c <-chan Verdict) {
	t.Helper()
	select {
	case v := <-c:
		t.Fatalf("decided early: %v", v)
	case <-time.After(10 * time.Millisecond):
	}
}

func TestTwoJobsFitTheThirdQueuesAndIsAdmittedWhenOneFinishes(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	if v := a.Admit(context.Background(), Job{ID: 1, Kind: "build", Estimate: 200 * MiB}, nil, nil); v != Admitted {
		t.Fatal(v)
	}
	if v := a.Admit(context.Background(), Job{ID: 2, Kind: "build", Estimate: 200 * MiB}, nil, nil); v != Admitted {
		t.Fatal(v)
	}
	third := admitAsync(a, Job{ID: 3, Kind: "build", Estimate: 200 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	noVerdict(t, third)
	a.Release(1)
	if v := verdict(t, third); v != Admitted {
		t.Fatal(v)
	}
	a.mu.Lock()
	admitted := len(a.admitted)
	a.mu.Unlock()
	if admitted != 2 || a.Counts().Waits != 1 {
		t.Fatalf("admitted %d counts %+v", admitted, a.Counts())
	}
}

func TestAJobLargerThanTheWholeBudgetIsRefusedAtOnce(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	tests := []struct {
		estimate int64
		want     Verdict
	}{
		{512 * MiB, AdmitTooLarge},
		{480*MiB + 1, AdmitTooLarge},
		{480 * MiB, Admitted}, // fits alone in an empty daemon
	}
	for _, tt := range tests {
		if v := a.Admit(context.Background(), Job{ID: 9, Estimate: tt.estimate}, nil, nil); v != tt.want {
			t.Errorf("estimate %d: %v, want %v", tt.estimate, v, tt.want)
		}
		a.Release(9)
	}
}

// A committed heap past the estimates holds the door; when it is mostly garbage, one collection
// measures the live set and the job is judged by that.
func TestACommittedHeapOfGarbageIsCollectedAndJudgedByWhatIsLive(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 100 * MiB}, nil, nil)
	heap.setCommitted(450 * MiB) // the running job churned
	heap.live = 120 * MiB
	if v := a.Admit(context.Background(), Job{ID: 2, Estimate: 200 * MiB}, nil, nil); v != Admitted {
		t.Fatalf("verdict %v", v)
	}
	if heap.collections != 1 || a.Counts().Collections != 1 {
		t.Fatalf("collections %d / %+v", heap.collections, a.Counts())
	}
}

func TestCommittedHeapThatIsLiveHoldsTheDoorUntilItShrinks(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, clock, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 100 * MiB}, nil, nil)
	heap.setCommitted(450 * MiB)
	heap.live = 450 * MiB // all of it is live
	second := admitAsync(a, Job{ID: 2, Estimate: 200 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	noVerdict(t, second)
	heap.live = 100 * MiB
	clock.BlockUntil(1)
	clock.Advance(2 * time.Second) // the next collection is due
	if v := verdict(t, second); v != Admitted {
		t.Fatal(v)
	}
}

func TestAQueuedJobIsCancelledByIDByDirOrByItsContext(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 400 * MiB}, nil, nil)
	dir := t.TempDir()
	byID := admitAsync(a, Job{ID: 2, Estimate: 400 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	byDir := admitAsync(a, Job{ID: 3, Dir: dir, Estimate: 400 * MiB}, nil)
	awaitAdmissionQueued(t, a, 2)
	ctx, cancel := context.WithCancel(context.Background())
	byCtx := make(chan Verdict, 1)
	go func() { byCtx <- a.Admit(ctx, Job{ID: 4, Estimate: 400 * MiB}, nil, nil) }()
	awaitAdmissionQueued(t, a, 3)
	if rows := a.QueuedJobs(); len(rows) != 3 || rows[1].ID != 3 || rows[1].Ahead != 1 || rows[1].Dir != dir {
		t.Fatalf("rows %+v", rows)
	}
	if !a.Cancel(2) || a.Cancel(99) {
		t.Fatal("cancel by id")
	}
	if v := verdict(t, byID); v != AdmitCancelled {
		t.Fatal(v)
	}
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, dir, link)
	if n := a.CancelDir(link + "/."); n != 1 { // the job's directory by another path
		t.Fatalf("cancelled %d by dir", n)
	}
	if v := verdict(t, byDir); v != AdmitCancelled {
		t.Fatal(v)
	}
	cancel()
	if v := verdict(t, byCtx); v != AdmitCancelled {
		t.Fatal(v)
	}
	if a.Queued() != 0 {
		t.Fatal("queue not empty")
	}
}

func TestTheQueueIsReadAndCancelledWhileACollectionRuns(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 100 * MiB}, nil, nil)
	heap.setCommitted(450 * MiB)
	heap.live = 450 * MiB
	heap.block = make(chan struct{})
	collecting := admitAsync(a, Job{ID: 2, Estimate: 200 * MiB}, nil) // claims the collection
	time.Sleep(10 * time.Millisecond)
	other := admitAsync(a, Job{ID: 3, Estimate: 200 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	if !a.Cancel(3) {
		t.Fatal("cancel waited on the collection")
	}
	if v := verdict(t, other); v != AdmitCancelled {
		t.Fatal(v)
	}
	close(heap.block)
	awaitAdmissionQueued(t, a, 1)
	a.Cancel(2)
	if v := verdict(t, collecting); v != AdmitCancelled {
		t.Fatal(v)
	}
}

func TestADrainEndsTheWait(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, clock, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 400 * MiB}, nil, nil)
	var draining atomic.Bool
	waiting := admitAsync(a, Job{ID: 2, Estimate: 400 * MiB}, draining.Load)
	awaitAdmissionQueued(t, a, 1)
	draining.Store(true)
	clock.BlockUntil(1)
	clock.Advance(time.Second)
	if v := verdict(t, waiting); v != AdmitDraining {
		t.Fatal(v)
	}
}

func TestTheQueueIsFirstComeFirstServedEvenWhenALaterSmallJobWouldFit(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Kind: "build", Estimate: 300 * MiB}, nil, nil)
	big := admitAsync(a, Job{ID: 2, Kind: "build", Estimate: 300 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	small := admitAsync(a, Job{ID: 3, Kind: "build", Estimate: 10 * MiB}, nil)
	awaitAdmissionQueued(t, a, 2)
	noVerdict(t, small)
	a.Release(1)
	if v := verdict(t, big); v != Admitted {
		t.Fatal(v)
	}
	if v := verdict(t, small); v != Admitted {
		t.Fatal(v)
	}
}

func TestABriefJobRunsBesideALongJobWhoseCommittedHeapWouldRefuseIt(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 400 * MiB}
	a, _, host := newAdmission(heap, AdmissionTiming{})
	a.Admit(context.Background(), Job{ID: 1, Kind: "build", Estimate: 100 * MiB}, nil, nil)
	heap.setCommitted(480 * MiB)
	long := admitAsync(a, Job{ID: 2, Kind: "build", Estimate: 100 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	if v := a.Admit(context.Background(), Job{ID: 3, Kind: "format", Brief: true, Estimate: 50 * MiB}, nil, nil); v != Admitted {
		t.Fatalf("brief job: %v", v)
	}
	// While the host itself is short, the brief job waits too.
	host.avail.Store(100 * MiB)
	short := admitAsync(a, Job{ID: 4, Kind: "lock", Brief: true, Estimate: 50 * MiB}, nil)
	awaitAdmissionQueued(t, a, 2)
	noVerdict(t, short)
	a.Cancel(2)
	verdict(t, long)
	a.Cancel(4)
	verdict(t, short)
}

func TestTheHeadIsJudgedByTheEstimatesAloneAfterTheFairWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		avail int64
		want  bool
	}{
		{name: "the host has room", avail: 32 * GiB, want: true},
		{name: "the host has none", avail: 100 * MiB, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 470 * MiB}
			a, clock, host := newAdmission(heap, AdmissionTiming{FairWait: time.Minute, Report: time.Hour})
			host.avail.Store(tt.avail)
			a.Admit(context.Background(), Job{ID: 1, Kind: "build", Estimate: 100 * MiB}, nil, nil)
			heap.setCommitted(480 * MiB)
			waiting := admitAsync(a, Job{ID: 2, Kind: "build", Estimate: 100 * MiB}, nil)
			awaitAdmissionQueued(t, a, 1)
			for i := 0; i < 120; i++ { // the fair wait, in poll steps
				clock.BlockUntil(1)
				clock.Advance(500 * time.Millisecond)
			}
			if tt.want {
				if v := verdict(t, waiting); v != Admitted {
					t.Fatal(v)
				}
				return
			}
			for i := 0; i < 10; i++ {
				clock.BlockUntil(1)
				clock.Advance(500 * time.Millisecond)
			}
			noVerdict(t, waiting)
			a.Cancel(2)
			verdict(t, waiting)
		})
	}
}

func TestAJobThatWaitsTheQueueWaitGivesUpAndLeavesTheQueue(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, clock, _ := newAdmission(heap, AdmissionTiming{QueueWait: 3 * time.Second})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 400 * MiB}, nil, nil)
	waiting := admitAsync(a, Job{ID: 2, Estimate: 400 * MiB}, nil)
	awaitAdmissionQueued(t, a, 1)
	for i := 0; i < 6; i++ {
		clock.BlockUntil(1)
		clock.Advance(500 * time.Millisecond)
	}
	if v := verdict(t, waiting); v != AdmitTimedOut {
		t.Fatal(v)
	}
	if a.Queued() != 0 {
		t.Fatal("still queued")
	}
}

func TestAWaitingJobHearsItsPositionEveryReportInterval(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 512 * MiB, committed: 64 * MiB, live: 64 * MiB}
	a, clock, _ := newAdmission(heap, AdmissionTiming{Report: 2 * time.Second})
	a.Admit(context.Background(), Job{ID: 1, Estimate: 400 * MiB}, nil, nil)
	type heard struct {
		ahead  int
		waited time.Duration
	}
	reports := make(chan heard, 16)
	done := make(chan Verdict, 1)
	go func() {
		done <- a.Admit(context.Background(), Job{ID: 2, Estimate: 400 * MiB}, func(ahead int, waited time.Duration) {
			reports <- heard{ahead, waited}
		}, nil)
	}()
	if h := <-reports; h != (heard{0, 0}) {
		t.Fatalf("first report %+v", h)
	}
	for i := 0; i < 4; i++ {
		clock.BlockUntil(1)
		clock.Advance(500 * time.Millisecond)
	}
	if h := <-reports; h != (heard{0, 2 * time.Second}) {
		t.Fatalf("second report %+v", h)
	}
	a.Cancel(2)
	<-done
}

// Many small jobs for a small budget queue and never overfill it: the degradation is queueing.
func TestManyConcurrentSmallJobsNeverOverfillASmallBudget(t *testing.T) {
	t.Parallel()
	heap := &fakeHeap{max: 256 * MiB, committed: 32 * MiB, live: 32 * MiB}
	a, _, _ := newAdmission(heap, AdmissionTiming{})
	var running, peak atomic.Int64
	var wg sync.WaitGroup
	for i := int64(1); i <= 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v := a.Admit(context.Background(), Job{ID: i, Estimate: 48 * MiB}, nil, nil); v != Admitted {
				t.Errorf("job %d: %v", i, v)
				return
			}
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(time.Millisecond)
			running.Add(-1)
			a.Release(i)
		}()
	}
	wg.Wait()
	// (256 - 32 reserve - 32 idle) / 48 = 4 at most.
	if p := peak.Load(); p > 4 || p < 1 {
		t.Fatalf("peak %d jobs", p)
	}
}
