package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Defaults of a Job's zero fields.
const (
	// DefaultDrainTimeout bounds how long a stopped job waits for its running nodes to return. A
	// runner that ignores its context delays a failed build by this much and no more.
	DefaultDrainTimeout = 5 * time.Second
	// DefaultCacheParallel bounds the cache checks one job runs at once.
	DefaultCacheParallel = 16
)

// Mode says what a failure does to the rest of the job.
type Mode int

// Modes.
const (
	// FailFast stops the job at the first failure: running nodes are cancelled through their
	// context, nothing else starts.
	FailFast Mode = iota
	// KeepGoing skips only what depends on a failure; everything else runs.
	KeepGoing
)

// Runner runs one node. It returns nil on success. It should return soon after ctx ends.
type Runner interface {
	Run(ctx context.Context, n *Node, step *Step) error
}

// RunnerFunc adapts a function to a Runner.
type RunnerFunc func(ctx context.Context, n *Node, step *Step) error

// Run calls f.
func (f RunnerFunc) Run(ctx context.Context, n *Node, step *Step) error { return f(ctx, n, step) }

// Cache satisfies a node without running it: a hit means its outputs are in place.
type Cache interface {
	Check(ctx context.Context, n *Node) (hit bool, err error)
}

// CacheFunc adapts a function to a Cache.
type CacheFunc func(ctx context.Context, n *Node) (bool, error)

// Check calls f.
func (f CacheFunc) Check(ctx context.Context, n *Node) (bool, error) { return f(ctx, n) }

// Job is one graph to run.
type Job struct {
	ID     string
	Graph  *Graph
	Runner Runner
	// Cache, when set, is asked about every ready node before it waits for resources. An error is
	// a miss.
	Cache Cache
	Sink  EventSink
	Mode  Mode
	// MaxParallel caps the job's running nodes; zero leaves only the scheduler's budget.
	MaxParallel int
	// Price, when set, is what each node is expected to run for (remembered runs): ready nodes are
	// admitted longest remaining chain first by it rather than by weights alone (chainHeights). It
	// steers order only.
	Price         PriceModel
	DrainTimeout  time.Duration
	CacheParallel int
}

// Status is a node's outcome.
type Status int

// Statuses.
const (
	Pending Status = iota
	Succeeded
	CachedHit
	FailedStatus
	CancelledStatus
	SkippedStatus
)

func (s Status) String() string {
	return [...]string{"pending", "succeeded", "cache-hit", "failed", "cancelled", "skipped"}[s]
}

// OK reports a status a dependent may build on.
func (s Status) OK() bool { return s == Succeeded || s == CachedHit }

// NodeResult is one node's outcome.
type NodeResult struct {
	Status  Status
	Err     error
	Cause   string
	Waited  time.Duration
	Elapsed time.Duration
}

// Result is a job's outcome.
type Result struct {
	Job string
	// Success: every node succeeded or was a cache hit, and the job was not cancelled.
	Success   bool
	Cancelled bool
	// Failed lists the nodes that failed, in the order they failed.
	Failed  []string
	Nodes   map[string]NodeResult
	Elapsed time.Duration
}

// ErrAbandoned is the error of a node that did not return within the drain after its job stopped.
var ErrAbandoned = errors.New("did not stop within the drain window")

// Step is a running node's handle back to its job.
type Step struct {
	j    *jobRun
	node int
}

// Progress reports done of total units of the node's own work.
func (s *Step) Progress(done, total int64) {
	s.j.post(msg{kind: msgProgress, node: s.node, done: done, total: total})
}

// Cached says the node found its outputs current and did no real work: it ends as a cache hit.
func (s *Step) Cached() { s.j.post(msg{kind: msgCached, node: s.node}) }

// RanFor says the node's work was done before its step started, for d: a run ahead of the job's
// schedule (one the job started while it was still planning) whose result the step takes over.
// The step ends with d as its elapsed time, so what reports and prices it sees the work's own
// wall, not the moment it took to take it over.
func (s *Step) RanFor(d time.Duration) { s.j.post(msg{kind: msgRanFor, node: s.node, ran: d}) }

// Hold says the node waits on something of its own (a memory lease, another process's lock); a
// zero Hold says the wait ended.
func (s *Step) Hold(h Hold) { s.j.post(msg{kind: msgHold, node: s.node, hold: h, fromRun: true}) }

type msgKind int

const (
	msgCacheDone msgKind = iota
	msgGranted
	msgDone
	msgHold
	msgProgress
	msgCached
	msgRanFor
)

type msg struct {
	kind        msgKind
	node        int
	hit         bool
	err         error
	hold        Hold
	fromRun     bool
	done, total int64
	ran         time.Duration
}

type phase int

const (
	waitingDeps phase = iota
	checking
	waitingRes
	running
	settled
)

type nodeState struct {
	phase        phase
	status       Status
	pending      int
	queuedAt     time.Time
	started      time.Time
	req          *request
	cancel       context.CancelFunc
	cached       bool
	ranFor       time.Duration // the work's own wall, when it ran ahead of the step (Step.RanFor)
	hold         Hold
	stopped      bool // its run was cancelled by the job stopping
	checkStarted bool
	result       NodeResult
}

type jobRun struct {
	s     *Scheduler
	job   Job
	g     *Graph
	clock Clock
	// heights are the nodes' remaining chains, the order ready nodes are admitted in; estimated
	// says they are times (or the pack's weights), not node counts (chainHeights).
	heights   []int64
	costs     []int64
	estimated bool
	// priced says costs are times, in milliseconds: the price model knows some of the nodes.
	priced bool
	// offWork is the slot-time (cost × slots) of the nodes not yet settled; the scheduler reads it
	// under its lock (Scheduler.settled), as the work a lead's headroom would delay.
	offWork     int64
	settledWork []bool

	mu     sync.Mutex
	inbox  []msg
	wake   chan struct{}
	closed bool

	// Owned by the goroutine in Run.
	nodes      []nodeState
	seq        uint64
	stopping   bool
	cause      string
	cancelled  bool
	failed     []string
	inflight   int // checking or running
	checks     int
	checkQueue []int
	runCtx     context.Context
	cancelRuns context.CancelFunc
	// batch collects the requests made while one message is handled; flush hands them to the
	// scheduler together with the release that message brought.
	batch []*request
}

func (j *jobRun) post(m msg) {
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return
	}
	j.inbox = append(j.inbox, m)
	j.mu.Unlock()
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

func (j *jobRun) limited(sh *share) bool {
	return j.job.MaxParallel > 0 && sh != nil && sh.running >= j.job.MaxParallel
}

// Run executes job's graph against the scheduler's budget and returns when every node has an
// outcome, or the drain after a stop has run out. It returns an error only for a job it cannot
// start; a failed node is in the Result.
func (s *Scheduler) Run(ctx context.Context, job Job) (*Result, error) {
	if job.Graph == nil {
		return nil, errors.New("sched: job has no graph")
	}
	if job.Runner == nil {
		return nil, errors.New("sched: job has no runner")
	}
	if job.DrainTimeout <= 0 {
		job.DrainTimeout = DefaultDrainTimeout
	}
	if job.CacheParallel <= 0 {
		job.CacheParallel = DefaultCacheParallel
	}
	if job.Sink == nil {
		job.Sink = SinkFunc(func(Event) {})
	}
	j := &jobRun{s: s, job: job, g: job.Graph, clock: s.cfg.Clock, wake: make(chan struct{}, 1)}
	j.heights, j.costs, j.estimated = chainHeights(job.Graph, job.Price)
	j.priced = job.Price != nil && slices.ContainsFunc(j.g.nodes, func(n *Node) bool {
		_, ok := job.Price.Price(n)
		return ok
	})
	j.settledWork = make([]bool, len(j.costs))
	for i, c := range j.costs {
		j.offWork += c * int64(j.slotsOf(i))
	}
	j.nodes = make([]nodeState, j.g.Len())
	j.runCtx, j.cancelRuns = context.WithCancel(context.WithoutCancel(ctx))
	defer j.cancelRuns()
	s.join(j)
	defer s.leave(j)
	start := j.clock.Now()
	j.emit(Event{Kind: JobStarted})

	var ready []int
	for i := range j.nodes {
		j.nodes[i].pending = len(j.g.deps[i])
		if j.nodes[i].pending == 0 {
			ready = append(ready, i)
		}
	}
	j.becomeReady(ready)
	j.flush(nil)

	done := ctx.Done()
	var drain <-chan time.Time
	var drainTimer *time.Timer
	for !j.finished() {
		if j.stopping && drain == nil {
			drainTimer = time.NewTimer(job.DrainTimeout)
			drain = drainTimer.C
		}
		select {
		case <-j.wake:
		case <-done:
			done = nil
			j.cancelled = true
			j.stop("cancelled")
		case <-drain:
			j.abandon()
		}
		j.mu.Lock()
		batch := j.inbox
		j.inbox = nil
		j.mu.Unlock()
		for _, m := range batch {
			j.flush(j.handle(m))
		}
	}
	if drainTimer != nil {
		drainTimer.Stop()
	}
	j.mu.Lock()
	j.closed = true
	j.mu.Unlock()

	res := &Result{Job: job.ID, Cancelled: j.cancelled, Failed: j.failed, Nodes: make(map[string]NodeResult, len(j.nodes)), Elapsed: j.clock.Now().Sub(start)}
	res.Success = !j.cancelled
	for i, n := range j.g.nodes {
		r := j.nodes[i].result
		r.Status = j.nodes[i].status
		res.Nodes[n.ID] = r
		res.Success = res.Success && r.Status.OK()
	}
	j.emit(Event{Kind: JobFinished, Result: res})
	return res, nil
}

func (j *jobRun) finished() bool {
	if j.inflight > 0 {
		return false
	}
	for i := range j.nodes {
		if j.nodes[i].phase != settled {
			return false
		}
	}
	return true
}

func (j *jobRun) emit(e Event) {
	j.seq++
	e.Seq = j.seq
	e.Job = j.job.ID
	e.At = j.clock.Now()
	j.job.Sink.Event(e)
}

// byPriority orders nodes by remaining chain, then declaration.
func (j *jobRun) byPriority(ids []int) {
	slices.SortFunc(ids, func(a, b int) int {
		if c := cmp.Compare(j.heights[b], j.heights[a]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
}

func (j *jobRun) becomeReady(ids []int) {
	j.byPriority(ids)
	if j.estimated && j.s.cfg.Headroom > 0 && len(ids) > 0 {
		j.s.ready(j, ids)
	}
	for _, i := range ids {
		st := &j.nodes[i]
		st.queuedAt = j.clock.Now()
		j.emit(Event{Kind: Queued, Node: j.g.nodes[i]})
		if j.job.Cache != nil {
			st.phase = checking
			j.inflight++
			j.checkQueue = append(j.checkQueue, i)
		} else {
			j.request(i)
		}
	}
	j.startChecks()
}

func (j *jobRun) startChecks() {
	for j.checks < j.job.CacheParallel && len(j.checkQueue) > 0 {
		i := j.checkQueue[0]
		j.checkQueue = j.checkQueue[1:]
		j.checks++
		j.nodes[i].checkStarted = true
		n := j.g.nodes[i]
		go func() {
			hit, err := safeCheck(j.runCtx, j.job.Cache, n)
			j.post(msg{kind: msgCacheDone, node: i, hit: hit && err == nil})
		}()
	}
}

func safeCheck(ctx context.Context, c Cache, n *Node) (hit bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			hit, err = false, fmt.Errorf("cache check panicked: %v", r)
		}
	}()
	return c.Check(ctx, n)
}

// request asks the scheduler for i's resources, in the batch flush hands over.
func (j *jobRun) request(i int) {
	st := &j.nodes[i]
	st.phase = waitingRes
	st.req = j.s.newRequest(j, i, j.g.nodes[i], j.heights[i])
	j.batch = append(j.batch, st.req)
}

// flush releases done (nil for none) and submits the batched requests in one scheduler pass.
func (j *jobRun) flush(done *request) {
	if done == nil && len(j.batch) == 0 {
		return
	}
	add := j.batch
	j.batch = nil
	j.s.exchange(done, add)
}

// handle applies one message and returns the request it ended, for flush to release.
func (j *jobRun) handle(m msg) (released *request) {
	st := &j.nodes[m.node]
	n := j.g.nodes[m.node]
	switch m.kind {
	case msgCacheDone:
		if st.phase != checking {
			return nil // abandoned
		}
		j.checks--
		j.inflight--
		switch {
		case j.stopping:
			j.skip(m.node, j.cause)
		case m.hit:
			st.result.Waited = j.clock.Now().Sub(st.queuedAt)
			j.emit(Event{Kind: CacheHit, Node: n, Waited: st.result.Waited})
			j.settle(m.node, CachedHit)
		default:
			j.request(m.node)
		}
		j.startChecks()
	case msgGranted:
		if st.phase != waitingRes {
			return nil // the job stopped since, and gave the grant back (stop)
		}
		j.start(m.node)
	case msgHold:
		if (m.fromRun && st.phase != running) || (!m.fromRun && st.phase != waitingRes) || st.hold == m.hold {
			return nil
		}
		st.hold = m.hold
		j.emit(Event{Kind: Held, Node: n, Hold: m.hold})
	case msgProgress:
		if st.phase == running {
			j.emit(Event{Kind: Progressed, Node: n, Done: m.done, Total: m.total})
		}
	case msgCached:
		if st.phase == running {
			st.cached = true
		}
	case msgRanFor:
		if st.phase == running {
			st.ranFor = m.ran
		}
	case msgDone:
		if st.phase != running {
			return nil // abandoned after the drain
		}
		j.inflight--
		released = st.req
		st.cancel()
		st.result.Elapsed = j.clock.Now().Sub(st.started)
		if st.ranFor > 0 {
			st.result.Elapsed = st.ranFor
		}
		switch {
		case m.err == nil && st.cached:
			j.emit(Event{Kind: CacheHit, Node: n, Elapsed: st.result.Elapsed})
			j.settle(m.node, CachedHit)
		case m.err == nil:
			j.emit(Event{Kind: Finished, Node: n, Elapsed: st.result.Elapsed})
			j.settle(m.node, Succeeded)
		case st.stopped:
			// A sibling of a failure, or a cancel: it stopped because it was told to.
			st.result.Err, st.result.Cause = m.err, j.cause
			j.emit(Event{Kind: Cancelled, Node: n, Elapsed: st.result.Elapsed, Err: m.err, Cause: j.cause})
			j.settle(m.node, CancelledStatus)
		default:
			st.result.Err = m.err
			j.failed = append(j.failed, n.ID)
			j.emit(Event{Kind: Failed, Node: n, Elapsed: st.result.Elapsed, Err: m.err})
			j.settle(m.node, FailedStatus)
			if j.job.Mode == FailFast {
				j.stop(fmt.Sprintf("stopped after %s failed", n.ID))
			} else {
				j.skipDependents(m.node)
			}
		}
	}
	return released
}

func (j *jobRun) start(i int) {
	st := &j.nodes[i]
	n := j.g.nodes[i]
	st.phase = running
	st.hold = Hold{}
	st.started = j.clock.Now()
	st.result.Waited = st.started.Sub(st.queuedAt)
	j.inflight++
	ctx, cancel := context.WithCancel(j.runCtx)
	st.cancel = cancel
	j.emit(Event{Kind: Started, Node: n, Waited: st.result.Waited})
	step := &Step{j: j, node: i}
	go func() {
		err := safeRun(ctx, j.job.Runner, n, step)
		j.post(msg{kind: msgDone, node: i, err: err})
	}()
}

func safeRun(ctx context.Context, r Runner, n *Node, step *Step) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%s panicked: %v", n.ID, p)
		}
	}()
	return r.Run(ctx, n, step)
}

// settle records a terminal status and readies the dependents it unblocks.
func (j *jobRun) settle(i int, s Status) {
	st := &j.nodes[i]
	if st.phase != running {
		j.notGranted(i)
	} else if j.estimated && j.s.cfg.Headroom > 0 {
		j.s.settled(j, i, true)
	}
	st.phase = settled
	st.status = s
	if !s.OK() || j.stopping {
		return
	}
	var ready []int
	for _, d := range j.g.dependents[i] {
		if ds := &j.nodes[d]; ds.phase == waitingDeps {
			if ds.pending--; ds.pending == 0 {
				ready = append(ready, d)
			}
		}
	}
	j.becomeReady(ready)
}

// notGranted tells the scheduler that ready node i ends without a grant.
func (j *jobRun) notGranted(i int) {
	if j.estimated && j.s.cfg.Headroom > 0 {
		j.s.settled(j, i, false)
	}
}

func (j *jobRun) slotsOf(i int) int { return min(max(1, j.g.nodes[i].Needs.Slots), j.s.cfg.Slots) }

func (j *jobRun) skip(i int, cause string) {
	if j.nodes[i].phase != running {
		j.notGranted(i)
	}
	st := &j.nodes[i]
	st.result.Cause = cause
	j.emit(Event{Kind: Skipped, Node: j.g.nodes[i], Cause: cause})
	st.phase = settled
	st.status = SkippedStatus
}

// skipDependents skips everything that depends, directly or not, on failed i, in declaration
// order.
func (j *jobRun) skipDependents(i int) {
	cause := fmt.Sprintf("dependency %s failed", j.g.nodes[i].ID)
	var out []int
	seen := map[int]bool{}
	stack := slices.Clone(j.g.dependents[i])
	for len(stack) > 0 {
		d := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[d] || j.nodes[d].phase != waitingDeps {
			continue
		}
		seen[d] = true
		out = append(out, d)
		stack = append(stack, j.g.dependents[d]...)
	}
	slices.Sort(out)
	for _, d := range out {
		j.skip(d, cause)
	}
}

// stop starts nothing more: running nodes are cancelled, waiting ones withdrawn (with a grant that
// came before the job read it) and skipped, cache checks in flight end as skipped when they answer.
func (j *jobRun) stop(cause string) {
	if j.stopping {
		return
	}
	j.stopping = true
	j.cause = cause
	j.checkQueue = nil
	j.batch = nil // never submitted
	var unstarted []*request
	for i := range j.nodes {
		if j.nodes[i].phase == waitingRes {
			unstarted = append(unstarted, j.nodes[i].req)
		}
	}
	j.s.withdraw(j, unstarted)
	for i := range j.nodes {
		st := &j.nodes[i]
		switch st.phase {
		case running:
			st.stopped = true
			st.cancel()
		case waitingRes, waitingDeps:
			j.skip(i, cause)
		case checking:
			// A check that never started is settled now; a running one answers later.
			if !st.checkStarted {
				j.inflight--
				j.skip(i, cause)
			}
		}
	}
	j.cancelRuns()
}

// abandon settles every node still in flight once the drain has run out. Their goroutines may still
// run; what they report later is dropped, and their resources are released now.
func (j *jobRun) abandon() {
	for i := range j.nodes {
		st := &j.nodes[i]
		switch st.phase {
		case running:
			j.inflight--
			j.s.release(st.req)
			st.result.Elapsed = j.clock.Now().Sub(st.started)
			st.result.Err, st.result.Cause = ErrAbandoned, j.cause
			j.emit(Event{Kind: Cancelled, Node: j.g.nodes[i], Elapsed: st.result.Elapsed, Err: ErrAbandoned, Cause: j.cause})
			st.phase = settled
			st.status = CancelledStatus
		case checking:
			j.inflight--
			j.skip(i, j.cause)
		}
	}
	j.checks = 0
}
