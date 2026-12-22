package proc

import (
	"context"
	"math"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// Verdict is how an admission wait ended.
type Verdict int

// Verdicts.
const (
	Admitted Verdict = iota
	// AdmitCancelled: Cancel or CancelDir named the job, or its context ended.
	AdmitCancelled
	// AdmitDraining: the daemon began draining while the job waited.
	AdmitDraining
	// AdmitTimedOut: the job waited QueueWait without being admitted.
	AdmitTimedOut
	// AdmitTooLarge: the estimate exceeds what the whole budget could hold; refused at once.
	AdmitTooLarge
)

func (v Verdict) String() string {
	return [...]string{"admitted", "cancelled", "draining", "timed out", "too large"}[v]
}

// Heap is the daemon's own memory as admission reads it.
type Heap interface {
	// Max is the most the daemon should hold.
	Max() int64
	// Committed is what it holds from the OS now, garbage included.
	Committed() int64
	// Used is what is in use; right after Collect it is the live set.
	Used() int64
	// Collect runs a full collection so Used reflects live data.
	Collect()
}

// RuntimeHeap is this Go process's heap. Max is the runtime's soft memory limit (GOMEMLIMIT) when
// one is set, else Limit.
type RuntimeHeap struct{ Limit int64 }

// Max implements Heap.
func (h RuntimeHeap) Max() int64 {
	if l := debug.SetMemoryLimit(-1); l > 0 && l < math.MaxInt64 {
		return l
	}
	return h.Limit
}

// Committed implements Heap.
func (RuntimeHeap) Committed() int64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapSys - m.HeapReleased)
}

// Used implements Heap.
func (RuntimeHeap) Used() int64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}

// Collect implements Heap.
func (RuntimeHeap) Collect() { runtime.GC() }

// AdmissionTiming holds admission's clocks. FairWait: how long the head of the queue waits before
// the ledger of estimates alone judges it. QueueWait: how long any job waits before it gives up
// (0 = no bound). Report: how often a waiting job hears its position.
type AdmissionTiming struct {
	FairWait, QueueWait, Report time.Duration
}

// DefaultAdmissionTiming is five minutes' fair wait, no queue bound, a report a minute.
var DefaultAdmissionTiming = AdmissionTiming{FairWait: 5 * time.Minute, Report: time.Minute}

// Admission defaults.
const (
	// DefaultAdmissionReserve is headroom admission never hands out: the daemon's own churn.
	DefaultAdmissionReserve = 32 * MiB
	// HostHeadroom is free host memory a fairness admission leaves beyond the job's estimate: for
	// the workers it will start and the rest of the machine.
	HostHeadroom = 256 * MiB
	collectEvery = 2 * time.Second
	admitPoll    = 500 * time.Millisecond
)

// AdmissionConfig builds an Admission.
type AdmissionConfig struct {
	Heap    Heap
	Host    MemoryReader
	Timing  AdmissionTiming
	Reserve int64
	Clock   Clock
}

// Job is one request for admission.
type Job struct {
	ID       int64
	Kind     string
	Dir      string
	Estimate int64
	// Brief marks a job that is quick and not a build of the whole tree (a format, a lock, an
	// explain): it is judged by the fairness view from the start and does not wait its turn
	// behind queued long jobs.
	Brief bool
}

// QueuedJob is a waiting job as a status row reads it.
type QueuedJob struct {
	Job
	Since time.Time
	Ahead int
}

// AdmissionCounts is what admission has done: jobs that waited, collections it ran.
type AdmissionCounts struct {
	Waits, Collections int64
}

// Admission admits jobs against the daemon's own memory. A job is admitted when Max - Reserve
// still covers what is spoken for plus its estimate, and queues otherwise, first come first served,
// until a running job releases its share. Spoken for is the larger of two views: the idle footprint
// plus the admitted estimates (so two jobs admitted in one instant cannot count the same free
// memory), and what is committed now (so a job running past its estimate still holds the door).
// When the committed view refuses, one full collection (at most every two seconds) measures the
// live set, and the job is judged by that. An empty daemon admits any job the budget could hold
// alone; a job larger than that is refused at once.
//
// Two fairness rules keep one long job from holding the door for hours; both read the estimates
// and the host's free memory, never the committed heap. A brief job is judged that way from the
// start. The head of the queue is judged that way once it has waited FairWait.
type Admission struct {
	cfg AdmissionConfig

	mu          sync.Mutex
	wake        chan struct{}
	queue       []*admitWaiter
	admitted    map[int64]int64
	admittedSum int64
	idle        int64
	measuring   bool
	lastCollect time.Time
	collected   bool
	live        int64
	waits       int64
	collections int64
}

type admitWaiter struct {
	job       Job
	since     time.Time
	cancelled bool
}

// NewAdmission returns an admission gate.
func NewAdmission(cfg AdmissionConfig) *Admission {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.Reserve <= 0 {
		cfg.Reserve = DefaultAdmissionReserve
	}
	if cfg.Timing.Report <= 0 {
		cfg.Timing.Report = DefaultAdmissionTiming.Report
	}
	if cfg.Host == nil {
		cfg.Host = LiveMemory{}
	}
	return &Admission{cfg: cfg, wake: make(chan struct{}), admitted: map[int64]int64{}, idle: cfg.Heap.Committed()}
}

func (a *Admission) broadcast() {
	close(a.wake)
	a.wake = make(chan struct{})
}

// Admit waits until job may start. onQueued, when set, hears the job's place in line when it first
// waits (waited 0) and every Report after; it runs outside the lock. draining, when set, is polled
// so a drain ends the wait.
func (a *Admission) Admit(ctx context.Context, job Job, onQueued func(ahead int, waited time.Duration), draining func() bool) Verdict {
	job.Estimate = max(0, job.Estimate)
	if job.Estimate > a.cfg.Heap.Max()-a.cfg.Reserve {
		return AdmitTooLarge
	}
	clock := a.cfg.Clock
	arrived := clock.Now()
	w := &admitWaiter{job: job, since: arrived}
	ahead := 0
	for {
		a.mu.Lock()
		if (len(a.queue) == 0 && a.fits(job.Estimate)) || (job.Brief && a.fitsBeside(job.Estimate)) {
			a.take(job)
			a.mu.Unlock()
			return Admitted
		}
		if len(a.queue) > 0 || !a.claimMeasure(job.Estimate) {
			a.queue = append(a.queue, w)
			a.waits++
			ahead = len(a.queue) - 1
			a.mu.Unlock()
			break
		}
		a.mu.Unlock()
		a.measure()
	}
	defer func() {
		a.mu.Lock()
		for i, q := range a.queue {
			if q == w {
				a.queue = append(a.queue[:i], a.queue[i+1:]...)
				break
			}
		}
		a.broadcast()
		a.mu.Unlock()
	}()
	if onQueued != nil {
		onQueued(ahead, 0)
	}
	lastReport := arrived
	for {
		a.mu.Lock()
		now := clock.Now()
		waited := now.Sub(arrived)
		if v, done := a.judge(ctx, w, waited, draining); done {
			a.mu.Unlock()
			return v
		}
		position := a.positionOf(w)
		measure := a.isHead(w) && a.claimMeasure(job.Estimate)
		reportDue := now.Sub(lastReport) >= a.cfg.Timing.Report
		wake := a.wake
		a.mu.Unlock()
		if measure {
			a.measure()
			continue
		}
		if reportDue {
			lastReport = now
			if onQueued != nil {
				onQueued(position, waited)
			}
			continue
		}
		poll := min(admitPoll, a.cfg.Timing.Report-now.Sub(lastReport))
		timer, stop := clock.Timer(poll)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer:
		}
		stop()
	}
}

func (a *Admission) judge(ctx context.Context, w *admitWaiter, waited time.Duration, draining func() bool) (Verdict, bool) {
	if w.cancelled || ctx.Err() != nil {
		return AdmitCancelled, true
	}
	if draining != nil && draining() {
		return AdmitDraining, true
	}
	if t := a.cfg.Timing.QueueWait; t > 0 && waited >= t {
		return AdmitTimedOut, true
	}
	head := a.isHead(w)
	e := w.job.Estimate
	if (head && a.fits(e)) || (w.job.Brief && a.fitsBeside(e)) ||
		(head && waited >= a.cfg.Timing.FairWait && a.fitsBeside(e)) {
		a.take(w.job)
		return Admitted, true
	}
	return 0, false
}

// Release gives back id's share; idempotent. Waiters are judged again after a collection.
func (a *Admission) Release(id int64) {
	a.mu.Lock()
	est, ok := a.admitted[id]
	if !ok {
		a.mu.Unlock()
		return
	}
	delete(a.admitted, id)
	a.admittedSum -= est
	measure := len(a.queue) > 0 && !a.measuring
	if measure {
		a.measuring = true
		a.lastCollect, a.collected = a.cfg.Clock.Now(), true
	}
	if len(a.admitted) == 0 {
		a.idle = min(a.idle, a.cfg.Heap.Committed())
	}
	a.broadcast()
	a.mu.Unlock()
	if measure {
		a.measure()
	}
}

// measure runs the collection a caller claimed, outside the lock, records the live set it leaves
// and wakes the waiters to be judged again.
func (a *Admission) measure() {
	used := int64(-1)
	defer func() {
		committed := a.cfg.Heap.Committed()
		a.mu.Lock()
		a.measuring = false
		a.collections++
		if used >= 0 {
			a.live = used
		}
		if len(a.admitted) == 0 {
			a.idle = min(a.idle, committed)
		}
		a.broadcast()
		a.mu.Unlock()
	}()
	a.cfg.Heap.Collect()
	used = a.cfg.Heap.Used()
}

// Cancel ends id's wait; false when it is not waiting.
func (a *Admission) Cancel(id int64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, w := range a.queue {
		if w.job.ID == id {
			w.cancelled = true
			a.broadcast()
			return true
		}
	}
	return false
}

// CancelDir cancels every waiting job for dir and says how many.
func (a *Admission) CancelDir(dir string) int {
	want := canonicalDir(dir)
	if want == "" {
		return 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, w := range a.queue {
		if !w.cancelled && canonicalDir(w.job.Dir) == want {
			w.cancelled = true
			n++
		}
	}
	if n > 0 {
		a.broadcast()
	}
	return n
}

func canonicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := osfile.EvalLinks(abs); err == nil {
		return real
	}
	return abs
}

// Queued is how many jobs wait.
func (a *Admission) Queued() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.queue)
}

// QueuedJobs lists the waiting jobs in arrival order.
func (a *Admission) QueuedJobs() []QueuedJob {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]QueuedJob, len(a.queue))
	for i, w := range a.queue {
		out[i] = QueuedJob{Job: w.job, Since: w.since, Ahead: i}
	}
	return out
}

// AdmittedCount is how many jobs hold a share.
func (a *Admission) AdmittedCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.admitted)
}

// Counts is what admission has done so far.
func (a *Admission) Counts() AdmissionCounts {
	a.mu.Lock()
	defer a.mu.Unlock()
	return AdmissionCounts{Waits: a.waits, Collections: a.collections}
}

// fits judges estimate by the ledger of estimates and by what the heap holds: the committed heap
// when that leaves room, else the live set the last collection measured. Under the lock.
func (a *Admission) fits(estimate int64) bool {
	if len(a.admitted) == 0 {
		return true
	}
	room := a.cfg.Heap.Max() - a.cfg.Reserve
	ledger := a.idle + a.admittedSum
	if estimate > room-ledger {
		return false
	}
	if estimate <= room-a.cfg.Heap.Committed() {
		return true
	}
	if a.measuring || a.measureDue() {
		return false
	}
	return estimate <= room-max(ledger, a.live)
}

// claimMeasure claims the collection fits waits for, when one is due and none runs. The caller runs
// measure once it has let the lock go.
func (a *Admission) claimMeasure(estimate int64) bool {
	if a.measuring || len(a.admitted) == 0 || !a.measureDue() {
		return false
	}
	room := a.cfg.Heap.Max() - a.cfg.Reserve
	if estimate > room-(a.idle+a.admittedSum) || estimate <= room-a.cfg.Heap.Committed() {
		return false
	}
	a.measuring = true
	a.lastCollect, a.collected = a.cfg.Clock.Now(), true
	return true
}

func (a *Admission) measureDue() bool {
	return !a.collected || a.cfg.Clock.Now().Sub(a.lastCollect) >= collectEvery
}

// fitsBeside is the fairness view: the estimates say the budget holds it beside the admitted jobs,
// and the host has room for it.
func (a *Admission) fitsBeside(estimate int64) bool {
	if len(a.admitted) == 0 {
		return true
	}
	if estimate > a.cfg.Heap.Max()-a.cfg.Reserve-(a.idle+a.admittedSum) {
		return false
	}
	avail := a.cfg.Host.Read().Available
	return avail < 0 || avail >= estimate+HostHeadroom
}

func (a *Admission) positionOf(w *admitWaiter) int {
	for i, q := range a.queue {
		if q == w {
			return i
		}
	}
	return len(a.queue)
}

func (a *Admission) isHead(w *admitWaiter) bool { return len(a.queue) > 0 && a.queue[0] == w }

func (a *Admission) take(job Job) {
	a.admitted[job.ID] = job.Estimate
	a.admittedSum += job.Estimate
}
