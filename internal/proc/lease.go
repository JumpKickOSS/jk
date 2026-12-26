package proc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// Lease pricing and limits.
const (
	// FlatLeaseBytes is the lease of a process whose memory is not bounded by a heap limit it was
	// given: a tool, a script, a native compiler.
	FlatLeaseBytes = 64 * MiB
	// HeapOverheadFloor is the resident cost above a heap limit that does not shrink with a small
	// heap: code caches, class or module metadata and thread stacks of a real worker.
	HeapOverheadFloor = 160 * MiB
	// HeapOverheadFraction of the heap limit is reserved for the collector's own structures.
	// Filling a managed heap measured about 6% resident above it; 12% leaves margin.
	HeapOverheadFraction = 0.12
	// OverbookFactor bounds what held leases may grow to together, and what may be reserved
	// while overbooking: this many times the budget.
	OverbookFactor = 2
	// DefaultWaitAtMost is how long the line may stand still, no lease granted to anyone and the
	// room not held by the waiter's own group, before a waiting lease fails.
	DefaultWaitAtMost = 10 * time.Minute
	// farOverFloor is the least excess over a lease that names a worker as far over it.
	farOverFloor = GiB
	// publishedStep rounds the resident excess recorded for other processes, so page-sized
	// movement of a resident set does not rewrite the shared file.
	publishedStep = 16 * MiB
	// holdersShown is how many holders a wait line names before it counts the rest.
	holdersShown = 3
	// hostPoll bounds a wait between two looks at capacity and the other processes' file.
	hostPoll = 250 * time.Millisecond
)

// HeapLease prices a process whose heap is capped at heapBytes: the heap plus the larger of
// HeapOverheadFloor and HeapOverheadFraction of it.
func HeapLease(heapBytes int64) int64 {
	heap := max(0, heapBytes)
	return heap + max(HeapOverheadFloor, int64(float64(heap)*HeapOverheadFraction))
}

// Ceiling is what held leases' ceilings, and an overbooked reservation, stay under: OverbookFactor
// times budget, or one and a half times when cautious (CI); saturating.
func Ceiling(budget int64, cautious bool) int64 {
	b := max(0, budget)
	if b > math.MaxInt64/OverbookFactor {
		return math.MaxInt64
	}
	if cautious {
		return b + b/2
	}
	return b * OverbookFactor
}

// OverbookHeadroom is the free memory that must remain after an overbooked lease's ceiling: the
// larger of 1 GiB and 10% of the budget, or of 2 GiB and 20% when cautious.
func OverbookHeadroom(budget int64, cautious bool) int64 {
	if cautious {
		return max(2*GiB, max(0, budget)/5)
	}
	return max(GiB, max(0, budget)/10)
}

// FarOverLease reports whether a worker resident at rss is far over its lease: by more than the
// larger of 1 GiB and a quarter of the lease.
func FarOverLease(lease, rss int64) bool {
	if rss <= 0 {
		return false
	}
	lease = max(0, lease)
	return rss-lease > max(farOverFloor, lease/4)
}

// HoldReason says why a ready lease is not granted.
type HoldReason string

// Hold reasons.
const (
	HoldNone   HoldReason = ""
	HoldSlot   HoldReason = "slot"
	HoldMemory HoldReason = "memory"
)

// Demand is what a lease asks for.
type Demand struct {
	// Bytes is the expected resident cost, charged against the budget.
	Bytes int64
	// Ceiling is the most the process may grow to (for a heap-limited process, its heap lease);
	// held ceilings together stay under Ceiling(budget). Zero means Bytes.
	Ceiling int64
	// Slot takes one of the run slots (cores) while held.
	Slot bool
	// Owner names the holder in wait lines and logs, such as "job 7 compile app".
	Owner string
	// Group ties leases of one request together: CancelGroup drops its queued leases, and a wait
	// whose room is held by its own group's working leases is not standing still. 0 is no group.
	Group int64
	// Resident marks a helper that stays up between requests: it takes no slot, its ceiling does
	// not count while it is idle, and it is asked to exit when the head of the queue needs its room.
	Resident Resident
	// OnWait hears each change in why the lease waits; Reason HoldNone once granted.
	OnWait func(Wait)
	// Parent is the grant of the process that starts this demand's processes (a worker whose
	// execution forks test JVMs): the child lease waits and is charged like any other, and the
	// parent's resident set, which is read over its whole process tree, is charged less what its
	// granted children hold, so the same bytes are not counted twice.
	Parent *Grant
	// Holding are leases the requester holds for as long as this demand waits and runs (an
	// execution's lease for the processes it starts, when it asks for more for them): like its
	// ancestors', their room is never waited for, since they go only once this demand is answered.
	Holding []*Grant
}

// Resident is a helper that holds a lease between requests.
type Resident interface {
	// Idle reports whether it is between requests. It is called with the ledger's lock held and
	// must not call back into the ledger.
	Idle() bool
	// Yield asks it to exit once the request in flight, if any, ends. Called on its own goroutine.
	Yield()
}

// Wait describes a lease that waits.
type Wait struct {
	Reason HoldReason
	Need   int64
	Free   int64
	Waited time.Duration
	// Line is the status sentence: what the head of the line needs and who holds the memory.
	Line string
}

// RefusedError is a lease the ledger will not grant: larger than it can ever hold, or not granted
// before the line stood still too long.
type RefusedError struct{ Msg string }

func (e *RefusedError) Error() string { return e.Msg }

// ErrLeaseCancelled ends a wait whose group was cancelled.
var ErrLeaseCancelled = errors.New("cancelled while waiting for a memory lease")

// OverbookReading is a host sample: whether overbooking is allowed at all, free memory, and
// whether memory pressure is low.
type OverbookReading struct {
	Enabled     bool
	FreeBytes   int64
	PressureLow bool
}

// OverbookSource samples the host for overbooking. It is read under the ledger's lock, so it should
// answer from a cache.
type OverbookSource interface {
	Read() OverbookReading
}

// RSSReader reads a process tree's resident set in bytes.
type RSSReader interface {
	TreeRSS(pid int) (int64, error)
}

// LeaseConfig builds a Leases. Capacity and Slots are read whenever a lease is judged, so they may
// change without replacing the ledger.
type LeaseConfig struct {
	Capacity   func() int64
	Slots      func() int
	Clock      Clock
	WaitAtMost time.Duration
	// Cautious narrows overbooking as a CI host wants: a 1.5x ceiling and more headroom.
	Cautious bool
	// Overbook, when set, lets a lease past the budget while the host has room.
	Overbook OverbookSource
	// RSS, when set, is read by Sample for every watched worker.
	RSS RSSReader
	// Host, when set, shares the budget with the other processes of its file.
	Host *HostLeases
	Log  func(string)
	// hostPoll, for tests: how often a waiter looks again with no wake (default hostPoll).
	hostPoll time.Duration
}

// Snapshot is the ledger as a status line reads it.
type Snapshot struct {
	Budget     int64
	Charged    int64 // each held lease or its larger resident set, plus other processes
	Reserved   int64 // the held leases' bytes alone, this process's
	Resident   int64 // the watched processes' resident sets, as last sampled
	Overbooked int64 // the part of Charged above Budget
	// What Charged holds beyond this process's reservations: resident sets above their leases
	// (Excess) and other processes' leases (Others); and how many held leases were granted past
	// the budget on the machine's free memory (OverbookedLeases, holding OverbookedBytes).
	Excess, Others   int64
	OverbookedLeases int
	OverbookedBytes  int64
	Queued           int
	Slots            int // slotted leases running, other processes included
	SlotCap          int
	Waiting          string // what the head needs and who holds it; "" when none waits
	OverLease        string // workers far over their lease, largest first; "" when none
}

// Leases is a ledger of byte leases with one queue of waiters. A lease that fits is granted at
// once; one that does not waits, first in line first, until the line stands still for WaitAtMost,
// then fails naming what it needed and who held the memory. A lease whose ceiling is past
// Ceiling(budget) is refused at once: nothing could ever grant it. A lease bigger than the budget
// is clamped to it and runs alone. A running process is never killed to make room.
//
// Lock order: the shared file's lock (HostLeases.Exchange), then Leases.mu, then HostLeases.mu or
// a Pool's mu (Resident.Idle). Nothing asks for the file, or for anything that waits, while it
// holds Leases.mu: a Resident.Yield runs on a goroutine of its own, and a changed line is
// published by one.
type Leases struct {
	cfg LeaseConfig

	mu         sync.Mutex
	queue      []*leaseWaiter
	held       []*leaseWaiter
	leased     int64
	excess     int64
	overLease  int
	running    int
	lastGrant  time.Time
	version    int64
	publishing bool
	wake       chan struct{}
	spent      overbookSpent
}

// NewLeases returns a ledger.
func NewLeases(cfg LeaseConfig) *Leases {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.WaitAtMost <= 0 {
		cfg.WaitAtMost = DefaultWaitAtMost
	}
	if cfg.Capacity == nil {
		cfg.Capacity = func() int64 { return 0 }
	}
	if cfg.Slots == nil {
		cfg.Slots = func() int { return 1 }
	}
	if cfg.Log == nil {
		cfg.Log = func(string) {}
	}
	if cfg.hostPoll <= 0 {
		cfg.hostPoll = hostPoll
	}
	l := &Leases{cfg: cfg, wake: make(chan struct{})}
	if cfg.Host != nil {
		l.mu.Lock()
		l.version++
		seq, line := l.version, l.line()
		l.mu.Unlock()
		if !cfg.Host.Publish(seq, line) {
			l.mu.Lock()
			l.changed()
			l.mu.Unlock()
		}
	}
	return l
}

type leaseWaiter struct {
	d          Demand
	clamped    bool
	granted    bool
	released   bool
	cancelled  bool
	overbooked bool
	yieldAsked bool
	reason     HoldReason
	worker     Owner
	rss, peak  int64
	// own is the largest resident set sampled less what its granted children then held: what
	// the process itself peaked at.
	own int64
	// since is own since the last MarkPeak: what the process peaked at in its current phase.
	since   int64
	farOver bool
	named   bool
	// parent is the worker whose tree holds a child lease (Demand.Parent); children are the child
	// leases a worker's tree holds, each from its grant (take) to its end (untake, release), so one
	// that waits, or that no grant came of, is never among them.
	parent   *leaseWaiter
	children []*leaseWaiter
	// holding are the leases its requester holds while it waits (Demand.Holding).
	holding []*leaseWaiter
}

// excess is what w's tree holds past its lease and its granted children's leases.
func (w *leaseWaiter) excess() int64 { return max(0, w.rss-w.d.Bytes-w.childHeld()) }

func (w *leaseWaiter) childHeld() int64 {
	var n int64
	for _, c := range w.children {
		n += c.d.Bytes
	}
	return n
}

// linkChild and unlinkChild add w to its parent's children and take it out. Under the lock,
// through reparent.
func (w *leaseWaiter) linkChild() {
	if p := w.parent; p != nil {
		p.children = append(p.children, w)
	}
}

func (w *leaseWaiter) unlinkChild() {
	if p := w.parent; p != nil {
		p.children = slices.DeleteFunc(p.children, func(c *leaseWaiter) bool { return c == w })
	}
}

// reparent runs change, which moves a child's granted bytes, keeping the ledger's excess right for
// the parent whose charge depends on them.
func (l *Leases) reparent(w *leaseWaiter, change func()) {
	p := w.parent
	if p == nil || p.released {
		change()
		return
	}
	l.excess = max(0, l.excess-p.excess())
	change()
	l.excess += p.excess()
}

func (w *leaseWaiter) owner() string {
	if w.d.Owner != "" {
		return w.d.Owner
	}
	return "a worker"
}

// ancestors is what w's ancestors (its Demand.Parent, that one's, and so on) and the leases its
// requester holds while it waits (Demand.Holding, and their ancestors) are charged and may grow
// to, each counted once. Under the lock.
func (w *leaseWaiter) ancestors() (bytes, heaps int64) {
	seen := map[*leaseWaiter]bool{}
	w.eachServed(func(p *leaseWaiter) {
		if !seen[p] {
			seen[p] = true
			bytes = satAdd(bytes, p.d.Bytes+p.excess())
			heaps = satAdd(heaps, p.heap())
		}
	})
	return bytes, heaps
}

// eachServed calls f on each held lease that goes only once w is answered: its ancestors and the
// leases its requester holds while it waits, and theirs (a lease may come more than once). Under
// the lock.
func (w *leaseWaiter) eachServed(f func(*leaseWaiter)) {
	for p := w.parent; p != nil; p = p.parent {
		if p.granted && !p.released {
			f(p)
		}
	}
	for _, h := range w.holding {
		for p := h; p != nil; p = p.parent {
			if p.granted && !p.released {
				f(p)
			}
		}
	}
}

// serves reports whether held leases wait for w: a child of a held lease (Demand.Parent) or a lease
// asked for while its requester holds others (Demand.Holding).
func (w *leaseWaiter) serves() bool { return w.parent != nil || len(w.holding) > 0 }

// stuck is the room a lease that serves held leases never waits for (JK-VEZWM): the leases it
// serves, and the held leases that the other queued leases serve. Such room comes back only once
// a lease in the line is granted (a host's lease goes once the executions it serves end, and they
// wait for their children's leases), so a wait for it is a wait for the line itself: two hosts
// each serving an execution that waits for room the other holds waited for good. The set holds
// each lease once, with what it is charged and may grow to. Under the lock.
func (l *Leases) stuck(w *leaseWaiter) (set map[*leaseWaiter]bool, bytes, heaps int64) {
	set = map[*leaseWaiter]bool{}
	add := func(p *leaseWaiter) {
		if !set[p] {
			set[p] = true
			bytes = satAdd(bytes, p.d.Bytes+p.excess())
			heaps = satAdd(heaps, p.heap())
		}
	}
	w.eachServed(add)
	for _, q := range l.queue {
		if q != w && !q.cancelled {
			q.eachServed(add)
		}
	}
	return set, bytes, heaps
}

// heap is w's ceiling, or none while it is a resident between requests.
func (w *leaseWaiter) heap() int64 {
	if w.d.Resident != nil && w.d.Resident.Idle() {
		return 0
	}
	return w.d.Ceiling
}

// Grant is a held lease. Release returns it; a second Release does nothing.
type Grant struct {
	l *Leases
	w *leaseWaiter
}

// Bytes is the lease's current size.
func (g *Grant) Bytes() int64 {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	return g.w.d.Bytes
}

// Clamped reports that the demand was larger than the room it could ever have, and the lease is
// that room: the whole budget, or for a child lease the budget its ancestors leave (Ceiling and
// Bytes say what it got).
func (g *Grant) Clamped() bool { return g.w.clamped }

// Overbooked reports that the lease was granted past the budget on a host sample.
func (g *Grant) Overbooked() bool {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	return g.w.overbooked
}

// Watch charges the lease the resident set of pid from now on; Sample reads it. The worker is also
// named on this process's line of the shared file, so a successor can stop it if this process dies.
func (g *Grant) Watch(pid int) { g.l.watch(g.w, OwnerOf(pid)) }

// Resize moves the lease to bytes, at least one and at most the budget: for a worker that reports
// what it holds while it runs. Growing past what is free is not refused (the process already holds
// the memory); shrinking lets waiters in at once.
func (g *Grant) Resize(bytes int64) { g.l.resize(g.w, bytes) }

// Release returns the lease.
func (g *Grant) Release() { g.l.close(g.w) }

// Peak is the most the watched process held resident at any sample, less what the leases of the
// processes it started (Demand.Parent) then held; 0 before the first sample.
func (g *Grant) Peak() int64 {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	return max(0, g.w.own)
}

// MarkPeak ends a phase of the watched process: it answers the most it held of its own (as Peak
// counts it) since the last mark, and starts the next phase from what it holds now (memory the
// last phase left resident is the next one's too). 0 before the first sample.
func (g *Grant) MarkPeak() int64 {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	w := g.w
	p := max(0, w.since)
	w.since = max(0, w.rss-w.childHeld())
	return p
}

// Resident is the watched process's resident set at the last sample; 0 before the first.
func (g *Grant) Resident() int64 {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	return max(0, g.w.rss)
}

// Ceiling is the lease's ceiling: the most its process may grow to.
func (g *Grant) Ceiling() int64 {
	g.l.mu.Lock()
	defer g.l.mu.Unlock()
	return g.w.d.Ceiling
}

// CapacityBytes is the budget this ledger hands out: its own, or the one the first process of the
// shared file recorded.
func (l *Leases) CapacityBytes() int64 {
	own := max(0, l.cfg.Capacity())
	if l.cfg.Host == nil {
		return own
	}
	return l.cfg.Host.Budget(own)
}

// SlotCap is how many slotted leases may be held at once, host-wide when shared.
func (l *Leases) SlotCap() int {
	own := max(1, l.cfg.Slots())
	if l.cfg.Host == nil {
		return own
	}
	return l.cfg.Host.SlotCap(own)
}

func (l *Leases) others() HostReading {
	if l.cfg.Host == nil {
		return HostReading{}
	}
	return l.cfg.Host.Cached()
}

func (l *Leases) refresh() HostReading {
	if l.cfg.Host == nil {
		return HostReading{}
	}
	return l.cfg.Host.Recent()
}

func (l *Leases) charged() int64     { return l.leased + l.excess }
func (l *Leases) hostCharged() int64 { return satAdd(l.charged(), l.others().Bytes) }
func (l *Leases) hostSlots() int     { return l.running + l.others().Slots }

func (l *Leases) ceiling(budget int64) int64 { return Ceiling(budget, l.cfg.Cautious) }

// resident is what the watched held processes held at the last sample. Under the lock.
func (l *Leases) resident() int64 {
	var s int64
	for _, w := range l.held {
		if w.worker.PID > 0 {
			s += max(0, w.rss)
		}
	}
	return s
}

func (l *Leases) heaps() int64 {
	var s int64
	for _, w := range l.held {
		s = satAdd(s, w.heap())
	}
	return s
}

// broadcast wakes every waiter. Under the lock.
func (l *Leases) broadcast() {
	close(l.wake)
	l.wake = make(chan struct{})
}

// changed marks the ledger's line changed and wakes waiters. The line is recorded for the other
// processes on a goroutine of its own, so no grant, release or cancel waits on the shared file.
func (l *Leases) changed() {
	l.version++
	l.broadcast()
	if l.cfg.Host == nil || l.publishing {
		return
	}
	l.publishing = true
	go l.publishPending()
}

func (l *Leases) publishPending() {
	failures := 0
	for {
		l.mu.Lock()
		h := l.cfg.Host
		if h.RecordedSeq() >= l.version {
			l.publishing = false
			l.mu.Unlock()
			return
		}
		seq, line := l.version, l.line()
		l.mu.Unlock()
		if h.Publish(seq, line) {
			failures = 0
			continue
		}
		failures++
		c, stop := l.cfg.Clock.Timer(RetryPause(failures))
		<-c
		stop()
	}
}

// recorded reports that no line of this ledger waits to be written to the shared file.
func (l *Leases) recorded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.publishing
}

// line is what this ledger records for the other processes. Under the lock.
func (l *Leases) line() HostLine {
	ex := (l.excess + publishedStep - 1) / publishedStep * publishedStep
	var workers []Owner
	for _, w := range l.held {
		if w.worker.PID > 0 {
			workers = append(workers, w.worker)
		}
	}
	return HostLine{
		Budget:  max(0, l.cfg.Capacity()),
		SlotCap: max(1, l.cfg.Slots()),
		Bytes:   l.leased + ex,
		Slots:   l.running,
		Waiting: len(l.queue),
		Workers: workers,
	}
}

// Queued is how many leases wait.
func (l *Leases) Queued() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.queue)
}

// Snapshot reads the ledger for a status line. The other processes are read before the ledger's
// lock is taken, so a lease or a cancel never waits behind a status request for the shared file.
func (l *Leases) Snapshot() Snapshot {
	var others HostReading
	if l.cfg.Host != nil {
		others = l.cfg.Host.Fresh()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	budget := l.CapacityBytes()
	charged := satAdd(l.charged(), others.Bytes)
	s := Snapshot{
		Budget:    budget,
		Charged:   charged,
		Reserved:  l.leased,
		Resident:  l.resident(),
		Queued:    len(l.queue),
		Slots:     l.hostSlots(),
		SlotCap:   l.SlotCap(),
		OverLease: l.overLeaseLine(),
	}
	if charged > budget {
		s.Overbooked = charged - budget
	}
	s.Excess, s.Others = l.excess, max(0, others.Bytes)
	for _, w := range l.held {
		if w.overbooked {
			s.OverbookedLeases++
			s.OverbookedBytes += w.d.Bytes
		}
	}
	for _, w := range l.queue {
		if !w.cancelled {
			s.Waiting = w.owner() + " " + l.waitLine(w, budget, false)
			break
		}
	}
	return s
}

// Acquire blocks until d's lease is granted, ctx ends, its group is cancelled, or the line stands
// still for WaitAtMost.
func (l *Leases) Acquire(ctx context.Context, d Demand) (*Grant, error) {
	w := &leaseWaiter{d: d}
	if d.Parent != nil {
		if d.Parent.l != l {
			return nil, errors.New("lease: a child of another ledger's grant")
		}
		w.parent = d.Parent.w
		w.d.Parent = nil
	}
	var holding []*leaseWaiter
	for _, h := range d.Holding {
		if h == nil {
			continue
		}
		if h.l != l {
			return nil, errors.New("lease: holding another ledger's grant")
		}
		holding = append(holding, h.w)
	}
	w.d.Holding = nil
	w.holding = holding
	// Only this call reports waits (through d); the waiter outlives it for as long as the grant
	// is held (a warm worker's whole life), and must not keep what the callback closes over.
	w.d.OnWait = nil
	if w.d.Bytes < 1 {
		w.d.Bytes = 1
	}
	if w.d.Ceiling < w.d.Bytes {
		w.d.Ceiling = w.d.Bytes
	}
	if w.d.Resident != nil {
		w.d.Slot = false
	}
	clock := l.cfg.Clock
	arrived := clock.Now()
	l.refresh()
	l.mu.Lock()
	capacity := max(1, l.CapacityBytes())
	if w.d.Bytes > capacity {
		w.d.Bytes, w.clamped = capacity, true
	}
	if w.parent != nil || len(w.holding) > 0 {
		// A child lease never waits for room its own ancestors hold: they hold it for as long as
		// the child runs (a worker's execution waits for the processes it starts), so the line
		// would stand still until the give-up, and asking an idle ancestor to yield would stop
		// the very worker or host that serves the execution. Nor for room the requester itself
		// holds while it waits (Demand.Holding). It is clamped to the room they leave, as a lease
		// past the budget is clamped to the budget.
		bytes, heaps := w.ancestors()
		if room := max(1, capacity-bytes); w.d.Bytes > room {
			w.d.Bytes, w.clamped = room, true
		}
		if room := l.ceiling(capacity) - heaps; w.d.Ceiling > room {
			w.d.Ceiling, w.clamped = max(1, room), true
			w.d.Bytes = min(w.d.Bytes, w.d.Ceiling)
		}
	}
	if err := l.refuseIfItNeverFits(w); err != nil {
		l.mu.Unlock()
		return nil, err
	}
	head := l.firstInLine(w) && l.admit(w, l.others())
	if head {
		l.take(w)
	} else {
		l.enqueue(w, false)
		l.changed()
	}
	l.mu.Unlock()
	if head && l.confirm(w) {
		return &Grant{l, w}, nil
	}
	var lastReport Wait
	reported := false
	var ownHeld time.Time
	for {
		l.refresh()
		l.mu.Lock()
		if w.cancelled || ctx.Err() != nil {
			err := ctx.Err()
			if err == nil {
				err = ErrLeaseCancelled
			}
			l.abandon(w)
			l.mu.Unlock()
			return nil, err
		}
		l.grantQueued()
		if w.granted {
			l.mu.Unlock()
			if l.confirm(w) {
				if reported && d.OnWait != nil {
					d.OnWait(Wait{Reason: HoldNone, Waited: clock.Now().Sub(arrived)})
				}
				return &Grant{l, w}, nil
			}
			continue
		}
		now := clock.Now()
		if l.heldByItsOwnGroup(w) {
			ownHeld = now
		}
		since := arrived
		if l.lastGrant.After(since) {
			since = l.lastGrant
		}
		if ownHeld.After(since) {
			since = ownHeld
		}
		left := l.cfg.WaitAtMost - now.Sub(since)
		if left <= 0 {
			still := time.Duration(-1)
			if since.After(arrived) {
				still = now.Sub(since)
			}
			err := l.giveUp(w, now.Sub(arrived), still)
			l.abandon(w)
			l.mu.Unlock()
			return nil, err
		}
		if err := l.refuseIfItNeverFits(w); err != nil {
			l.abandon(w)
			l.mu.Unlock()
			return nil, err
		}
		reason := w.reason
		if len(l.queue) > 0 {
			reason = l.queue[0].reason
		}
		budget := l.CapacityBytes()
		report := Wait{
			Reason: reason,
			Need:   w.d.Bytes,
			Free:   max(0, budget-l.hostCharged()),
			Waited: now.Sub(arrived),
			Line:   w.owner() + " " + l.waitLine(w, budget, false),
		}
		wake := l.wake
		l.mu.Unlock()
		if d.OnWait != nil && (!reported || report.Reason != lastReport.Reason || report.Free != lastReport.Free) {
			reported, lastReport = true, report
			d.OnWait(report)
		}
		// Capacity, the slot cap and the other processes' file can change with no wake: look
		// again at least every hostPoll.
		poll := min(left, l.cfg.hostPoll)
		timer, stop := clock.Timer(poll)
		select {
		case <-ctx.Done():
		case <-wake:
		case <-timer:
		}
		stop()
	}
}

// abandon takes w out of the queue, undoing a grant not yet handed out. Under the lock.
func (l *Leases) abandon(w *leaseWaiter) {
	l.removeQueued(w)
	if w.granted {
		l.release(w)
	}
	l.grantQueued()
	l.changed()
}

func (l *Leases) removeQueued(w *leaseWaiter) {
	for i, q := range l.queue {
		if q == w {
			l.queue = append(l.queue[:i], l.queue[i+1:]...)
			return
		}
	}
}

// firstInLine reports whether w would be first in line: nothing waits, or w serves held leases and
// nothing that does waits. Under the lock.
func (l *Leases) firstInLine(w *leaseWaiter) bool {
	return len(l.queue) == 0 || w.serves() && !l.queue[0].serves()
}

// enqueue puts w in line. A lease that serves held leases (a child of a host's or worker's lease,
// or one asked for while holding others) goes ahead of every lease that does not, behind those
// already waiting: the leases it serves, and the room they hold, go only once it is granted, so a
// lease ahead of it that waits for that room would wait for good (JK-VEZWM: a host start at the
// head waited for a busy host asked to yield, whose executions' children waited behind it). front
// puts w first of its kind (a tentative grant the shared file refused). Under the lock.
func (l *Leases) enqueue(w *leaseWaiter, front bool) {
	serving := 0
	for serving < len(l.queue) && l.queue[serving].serves() {
		serving++
	}
	at := len(l.queue)
	switch {
	case w.serves() && front:
		at = 0
	case w.serves() || front:
		at = serving
	}
	l.queue = append(l.queue, nil)
	copy(l.queue[at+1:], l.queue[at:])
	l.queue[at] = w
}

// CancelGroup drops every queued lease of group. Held leases stay; their holders release them.
func (l *Leases) CancelGroup(group int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.queue {
		if w.d.Group != 0 && w.d.Group == group {
			w.cancelled = true
		}
	}
	l.broadcast()
}

// AdmitsNow reports whether d would be granted now without waiting. Nothing is granted.
func (l *Leases) AdmitsNow(d Demand) bool {
	l.refresh()
	l.mu.Lock()
	defer l.mu.Unlock()
	w := &leaseWaiter{d: d}
	w.d.Bytes = max(1, min(w.d.Bytes, max(1, l.CapacityBytes())))
	if w.d.Ceiling < w.d.Bytes {
		w.d.Ceiling = w.d.Bytes
	}
	if len(l.queue) > 0 || w.d.Ceiling > l.ceiling(l.CapacityBytes()) {
		return false
	}
	return l.admit(w, l.others())
}

func (l *Leases) refuseIfItNeverFits(w *leaseWaiter) error {
	budget := l.CapacityBytes()
	most := l.ceiling(budget)
	if w.d.Ceiling <= most {
		return nil
	}
	return &RefusedError{Msg: fmt.Sprintf("%s needs %s, over the %s a %s worker budget allows; lower its memory limit or raise the budget",
		w.owner(), FormatBytes(w.d.Ceiling), FormatBytes(most), FormatBytes(budget))}
}

func (l *Leases) giveUp(w *leaseWaiter, waited, still time.Duration) error {
	budget := l.CapacityBytes()
	what := "memory"
	if w.d.Slot && l.hostSlots() >= l.SlotCap() {
		what = "a slot"
	}
	phrase := fmt.Sprintf("waited %s for %s", seconds(waited), what)
	if still >= 0 {
		phrase += fmt.Sprintf(", the last %s with no lease granted to anyone,", seconds(still))
	}
	var line string
	if len(l.queue) == 0 || l.queue[0] == w {
		line = l.waitLine(w, budget, true)
	} else {
		first := l.queue[0]
		line = fmt.Sprintf("needs %s behind %s, first in line, which %s", FormatBytes(w.d.Bytes), first.owner(), l.waitLine(first, budget, true))
	}
	return &RefusedError{Msg: w.owner() + " " + phrase + " and gave up: " + line}
}

func seconds(d time.Duration) string { return fmt.Sprintf("%.1fs", d.Seconds()) }

// heldByItsOwnGroup reports whether w would fit were the working leases of its own group gone: its
// group frees that room as those workers end, so the line is not standing still.
func (l *Leases) heldByItsOwnGroup(w *leaseWaiter) bool {
	if w.d.Group == 0 {
		return false
	}
	var bytes, heaps int64
	slots := 0
	for _, h := range l.held {
		if h.d.Resident != nil || h.d.Group != w.d.Group {
			continue
		}
		bytes += h.d.Bytes + h.excess()
		heaps += h.d.Ceiling
		if h.d.Slot {
			slots++
		}
	}
	if bytes == 0 {
		return false
	}
	budget := l.CapacityBytes()
	if w.d.Slot && l.SlotCap()-l.hostSlots()+slots <= 0 {
		return false
	}
	if l.ceiling(budget)-l.heaps()+heaps < w.d.Ceiling {
		return false
	}
	return w.d.Bytes <= budget-l.hostCharged()+bytes
}

// grantQueued grants the front of the queue while it fits. Under the lock.
func (l *Leases) grantQueued() {
	for len(l.queue) > 0 {
		head := l.queue[0]
		if head.cancelled {
			l.queue = l.queue[1:]
			l.changed()
			continue
		}
		if !l.admit(head, l.others()) {
			l.reclaimFor(head)
			return
		}
		l.queue = l.queue[1:]
		l.take(head)
		l.changed()
	}
}

// reclaimFor asks residents to exit when the head is short only of what they hold. Each resident
// is asked once; while working leases still hold what the head needs, residents are left alone.
func (l *Leases) reclaimFor(head *leaseWaiter) {
	if head.d.Slot && l.hostSlots() >= l.SlotCap() {
		return
	}
	budget := l.CapacityBytes()
	bytesShort := head.d.Bytes - (budget - l.hostCharged())
	heapsShort := l.heaps() + head.d.Ceiling - l.ceiling(budget)
	var stuck map[*leaseWaiter]bool
	if head.serves() {
		// Short only of what other holders take of the room the stuck leases leave
		// (fitsBesideItsOwn); those are never asked: they go once the line moves.
		var bytes, heaps int64
		stuck, bytes, heaps = l.stuck(head)
		bytesShort = max(0, l.hostCharged()-bytes) + head.d.Bytes - max(budget-bytes, head.d.Bytes)
		heapsShort = max(0, l.heaps()-heaps) + head.d.Ceiling - max(l.ceiling(budget)-heaps, head.d.Ceiling)
	}
	var bytesLeft, heapsLeft int64
	for _, w := range l.held {
		if w.d.Resident == nil || stuck[w] {
			continue
		}
		b, h := w.d.Bytes+w.excess(), w.heap()
		if w.yieldAsked {
			bytesShort -= b
			heapsShort -= h
		} else {
			bytesLeft += b
			heapsLeft += h
		}
	}
	if bytesShort > bytesLeft || heapsShort > heapsLeft {
		return
	}
	var ask []*leaseWaiter
	for _, w := range l.held {
		if bytesShort <= 0 && heapsShort <= 0 {
			break
		}
		h := w.heap()
		if w.d.Resident == nil || w.yieldAsked || (bytesShort <= 0 && h == 0) || stuck[w] {
			continue
		}
		w.yieldAsked = true
		bytesShort -= w.d.Bytes + w.excess()
		heapsShort -= h
		ask = append(ask, w)
	}
	for _, w := range ask {
		l.cfg.Log(fmt.Sprintf("asking %s to exit: %s needs %s and it holds %s", w.owner(), head.owner(), FormatBytes(head.d.Bytes), FormatBytes(w.d.Bytes)))
		go w.d.Resident.Yield()
	}
}

// admit decides w against others, the other processes' holdings: a slot when it takes one, room
// under the ceiling for what held leases may grow to, and the bytes, or an overbook. Under the lock.
func (l *Leases) admit(w *leaseWaiter, others HostReading) bool {
	if w.d.Slot && l.running+others.Slots >= l.SlotCap() {
		w.reason = HoldSlot
		return false
	}
	budget := l.CapacityBytes()
	if w.serves() && l.fitsBesideItsOwn(w, budget, others) {
		w.overbooked = false
		return true
	}
	if l.heaps() > l.ceiling(budget)-w.d.Ceiling {
		w.reason = HoldMemory
		return false
	}
	charged := satAdd(l.charged(), max(0, others.Bytes))
	if charged <= budget && w.d.Bytes <= budget-charged {
		w.overbooked = false
		return true
	}

	if l.overbook(w, budget, charged) {
		return true
	}
	w.reason = HoldMemory
	return false
}

// fitsBesideItsOwn reports whether w, a child lease or one whose requester holds others, fits in
// what the stuck leases leave (its ancestors and those leases, and the held leases the other queued
// leases serve: stuck), counting only what other holders take of it: the stuck leases go only once
// the line moves, so room they hold is never waited for, even when they hold the whole budget or
// ceiling (a host resident past its lease, a host whose ceiling is most of what held leases may
// grow to, hosts each serving an execution that waits); then w runs once nothing else holds room,
// and the ledger charges what its processes hold. Room other holders take is waited for, and a
// lease granted so is one of them for the next: such grants past the room run one at a time.
// Under the lock.
func (l *Leases) fitsBesideItsOwn(w *leaseWaiter, budget int64, others HostReading) bool {
	_, bytes, heaps := l.stuck(w)
	charged := satAdd(l.charged(), max(0, others.Bytes))
	otherBytes, otherHeaps := max(0, charged-bytes), max(0, l.heaps()-heaps)
	return satAdd(otherBytes, w.d.Bytes) <= max(budget-bytes, w.d.Bytes) &&
		satAdd(otherHeaps, w.d.Ceiling) <= max(l.ceiling(budget)-heaps, w.d.Ceiling)
}

func (l *Leases) overbook(w *leaseWaiter, budget, charged int64) bool {
	if budget <= 0 || l.cfg.Overbook == nil || l.overLease > 0 {
		return false
	}
	ceiling := l.ceiling(budget)
	if w.d.Bytes > ceiling || charged > ceiling-w.d.Bytes {
		return false
	}
	r := l.spent.left(l.cfg.Overbook.Read())
	if !r.Enabled || !r.PressureLow || r.FreeBytes < w.d.Ceiling {
		return false
	}
	if r.FreeBytes-w.d.Ceiling < OverbookHeadroom(budget, l.cfg.Cautious) {
		return false
	}
	w.overbooked = true
	return true
}

// confirm lets a tentative grant stand only when a fresh reading of the other processes, taken
// under the shared file's lock, still admits it, and records the line that counts it before that
// lock is let go: that is what keeps two processes from both granting the last room. A grant the
// fresh reading refuses goes back to the front of the queue. Always true when shared with none.
func (l *Leases) confirm(w *leaseWaiter) bool {
	h := l.cfg.Host
	if h == nil {
		l.logOverbook(w)
		return true
	}
	stands := false
	var seq int64 = -1
	h.Exchange(func(others HostReading) *Publication {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.untake(w)
		stands = l.admit(w, others)
		if stands {
			l.take(w)
		} else {
			l.enqueue(w, true)
		}
		l.version++
		seq = l.version
		return &Publication{Seq: seq, Line: l.line()}
	})
	l.mu.Lock()
	if h.RecordedSeq() < seq {
		l.changed()
	}
	if !stands {
		l.broadcast()
	}
	l.mu.Unlock()
	if stands {
		l.logOverbook(w)
	}
	return stands
}

func (l *Leases) logOverbook(w *leaseWaiter) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w.overbooked {
		l.cfg.Log(fmt.Sprintf("%s leased %s past the %s budget (%s charged): the host has room",
			w.owner(), FormatBytes(w.d.Bytes), FormatBytes(l.CapacityBytes()), FormatBytes(l.hostCharged())))
	}
}

func (l *Leases) take(w *leaseWaiter) {
	l.held = append(l.held, w)
	l.leased += w.d.Bytes
	if w.overbooked {
		l.spent.count(w.d.Ceiling)
	}
	l.lastGrant = l.cfg.Clock.Now()
	if w.d.Slot {
		l.running++
	}
	l.reparent(w, func() { w.granted = true; w.linkChild() })
}

func (l *Leases) untake(w *leaseWaiter) {
	if !l.removeHeld(w) {
		return
	}
	l.leased = max(0, l.leased-w.d.Bytes)
	if w.overbooked {
		l.spent.uncount(w.d.Ceiling)
	}
	if w.d.Slot {
		l.running = max(0, l.running-1)
	}
	l.reparent(w, func() { w.granted = false; w.unlinkChild() })
}

func (l *Leases) removeHeld(w *leaseWaiter) bool {
	for i, h := range l.held {
		if h == w {
			l.held = append(l.held[:i], l.held[i+1:]...)
			return true
		}
	}
	return false
}

func (l *Leases) release(w *leaseWaiter) {
	if w.released {
		return
	}
	l.reparent(w, func() { w.released = true; w.unlinkChild() })
	if l.removeHeld(w) {
		l.leased = max(0, l.leased-w.d.Bytes)
		l.excess = max(0, l.excess-w.excess())
		if w.overbooked {
			l.spent.uncount(w.d.Ceiling)
		}
		if w.farOver {
			l.overLease = max(0, l.overLease-1)
		}
		if w.d.Slot {
			l.running = max(0, l.running-1)
		}
	}
	l.changed()
	if w.named {
		l.cfg.Log(fmt.Sprintf("%s exited; resident set peaked at %s, leased %s", w.owner(), FormatBytes(w.peak), FormatBytes(w.d.Bytes)))
	}
}

func (l *Leases) close(w *leaseWaiter) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.release(w)
	l.grantQueued()
	l.broadcast()
}

func (l *Leases) watch(w *leaseWaiter, o Owner) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w.released {
		return
	}
	w.worker = o
	l.changed()
}

func (l *Leases) resize(w *leaseWaiter, bytes int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w.released || !w.granted {
		return
	}
	next := max(1, min(bytes, max(1, l.CapacityBytes())))
	if next == w.d.Bytes {
		return
	}
	l.excess = max(0, l.excess-w.excess())
	l.leased = max(0, l.leased+next-w.d.Bytes)
	w.d.Bytes = next
	if w.d.Ceiling < next {
		w.d.Ceiling = next
	}
	l.excess += w.excess()
	over := FarOverLease(next, w.rss)
	if over != w.farOver {
		if over {
			l.overLease++
		} else {
			l.overLease = max(0, l.overLease-1)
		}
	}
	w.farOver = over
	l.changed()
	l.grantQueued()
}

// Sample reads every watched worker's resident set once and charges the larger of it and the
// lease. A worker that first goes far over its lease is logged; while any is, nothing is
// overbooked. Reads happen off the lock.
func (l *Leases) Sample() {
	if l.cfg.RSS == nil {
		return
	}
	l.mu.Lock()
	var watched []*leaseWaiter
	for _, w := range l.held {
		if w.worker.PID > 0 {
			watched = append(watched, w)
		}
	}
	l.mu.Unlock()
	if len(watched) == 0 {
		return
	}
	readings := make([]int64, len(watched))
	for i, w := range watched {
		r, err := l.cfg.RSS.TreeRSS(w.worker.PID)
		if err != nil {
			r = -1
		}
		readings[i] = r
	}
	var crossed []string
	l.mu.Lock()
	for i, w := range watched {
		if w.released || readings[i] < 0 {
			continue
		}
		l.excess -= w.excess()
		w.rss = readings[i]
		w.peak = max(w.peak, w.rss)
		w.own = max(w.own, w.rss-w.childHeld())
		w.since = max(w.since, w.rss-w.childHeld())
		l.excess += w.excess()
		over := FarOverLease(w.d.Bytes, w.rss)
		if over != w.farOver {
			if over {
				l.overLease++
			} else {
				l.overLease--
			}
		}
		w.farOver = over
		if over && !w.named {
			w.named = true
			crossed = append(crossed, overLeasePhrase(w))
		}
	}
	l.changed()
	l.grantQueued()
	l.mu.Unlock()
	for _, c := range crossed {
		l.cfg.Log(c + "; charged at its resident set, nothing overbooked while it holds that")
	}
}

// RunSampler calls Sample every interval until ctx ends.
func (l *Leases) RunSampler(ctx context.Context, every time.Duration) {
	for {
		timer, stop := l.cfg.Clock.Timer(every)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-timer:
		}
		l.Sample()
	}
}

func overLeasePhrase(w *leaseWaiter) string {
	return fmt.Sprintf("%s using %s, leased %s", w.owner(), FormatBytes(w.rss), FormatBytes(w.d.Bytes))
}

func (l *Leases) overLeaseLine() string {
	if l.overLease == 0 {
		return ""
	}
	var over []*leaseWaiter
	for _, w := range l.held {
		if w.farOver {
			over = append(over, w)
		}
	}
	for i := 1; i < len(over); i++ {
		for j := i; j > 0 && over[j].rss > over[j-1].rss; j-- {
			over[j], over[j-1] = over[j-1], over[j]
		}
	}
	var parts []string
	for i, w := range over {
		if i == holdersShown {
			parts = append(parts, fmt.Sprintf("%d more", len(over)-holdersShown))
			break
		}
		parts = append(parts, overLeasePhrase(w))
	}
	return strings.Join(parts, "; ")
}

// waitLine is "needs 2.0 GiB (1.0 GiB free); held by job 3 3.0 GiB in 2 workers". Under the lock.
func (l *Leases) waitLine(head *leaseWaiter, budget int64, nameBudget bool) string {
	var b strings.Builder
	b.WriteString("needs ")
	if head.d.Slot && l.hostSlots() >= l.SlotCap() {
		fmt.Fprintf(&b, "a slot (%d/%d running)", l.hostSlots(), l.SlotCap())
	} else {
		heaps := l.heaps() > l.ceiling(budget)-head.d.Ceiling
		b.WriteString(FormatBytes(head.d.Bytes))
		if heaps {
			fmt.Fprintf(&b, " with a %s ceiling", FormatBytes(head.d.Ceiling))
		}
		fmt.Fprintf(&b, " (%s free", FormatBytes(max(0, budget-l.hostCharged())))
		if nameBudget {
			fmt.Fprintf(&b, " of the %s worker budget", FormatBytes(budget))
		}
		if heaps {
			fmt.Fprintf(&b, ", but the held workers may grow to %s of the %s allowed together", FormatBytes(l.heaps()), FormatBytes(l.ceiling(budget)))
		}
		b.WriteByte(')')
	}
	b.WriteString(l.holdersLine())
	return b.String()
}

func (l *Leases) holdersLine() string {
	type holder struct {
		name  string
		bytes int64
		n     int
		asked bool
	}
	var order []*holder
	by := map[string]*holder{}
	for _, w := range l.held {
		h := by[w.owner()]
		if h == nil {
			h = &holder{name: w.owner()}
			by[w.owner()] = h
			order = append(order, h)
		}
		h.bytes += w.d.Bytes + w.excess()
		h.n++
		h.asked = h.asked || w.yieldAsked
	}
	others := l.others().Bytes
	if len(order) == 0 && others <= 0 {
		return ""
	}
	var parts []string
	for i, h := range order {
		if i == holdersShown {
			parts = append(parts, fmt.Sprintf("%d more", len(order)-holdersShown))
			break
		}
		p := h.name + " " + FormatBytes(h.bytes)
		if h.n > 1 {
			p += fmt.Sprintf(" in %d workers", h.n)
		}
		if h.asked {
			p += " (asked to exit)"
		}
		parts = append(parts, p)
	}
	if others > 0 {
		parts = append(parts, "other processes "+FormatBytes(others))
	}
	return "; held by " + strings.Join(parts, ", ")
}

// overbookSpent counts what overbooked grants took since the host sample they were granted on, so
// a burst of grants on one cached sample cannot each count the same free memory.
type overbookSpent struct {
	sample OverbookReading
	bytes  int64
}

func (s *overbookSpent) left(r OverbookReading) OverbookReading {
	if r != s.sample {
		s.sample, s.bytes = r, 0
	}
	r.FreeBytes -= s.bytes
	return r
}

func (s *overbookSpent) count(b int64)   { s.bytes += b }
func (s *overbookSpent) uncount(b int64) { s.bytes = max(0, s.bytes-b) }
