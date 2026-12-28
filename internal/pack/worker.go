package pack

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// worker is one started worker: a process or an in-process Serve, after worker/hello.
type worker struct {
	label string
	ep    *endpoint
	grant *proc.Grant
	hello protocol.WorkerHelloResult

	calls atomic.Int64
	// trimmed is when the last run before the last worker/trim ended (Unix nanoseconds): one trim
	// per idle spell.
	trimmed atomic.Int64
	subs    sync.Map                              // exec token -> func(protocol.WorkerEvent)
	growers sync.Map                              // exec token -> leaseGrower
	logins  sync.Map                              // exec token -> loginGranter
	off     offlineCalls                          // executions that asked for no network
	report  atomic.Pointer[protocol.WorkerReport] // the last worker/report or trim answer
	// retire: an idle report asked to be ended (WorkerReport.Retire); an execution clears it.
	retire atomic.Bool
	// giving is set while a worker/trim that says memory is wanted is in flight (giveBack);
	// gaveBack is when the last one was sent (Unix nanoseconds).
	giving   atomic.Bool
	gaveBack atomic.Int64
	once     sync.Once
	ended    func() // tells the manager the worker is gone
	final    func() // records what it learned, before its lease goes back
	// host is the pack host that serves this pool itself (WorkerLaunch.ServedBy "host"): ep is the
	// host's own connection, which closing or killing the worker leaves alone.
	host *hostProc
	// pool is the pool a host-served worker serves: the host's phase while it executes.
	pool string
	// mem is what jkd learns from this worker (learn.go); nil for one with no lease of its own.
	// A pool the host serves shares the host's: its executions run in the host process, so a
	// death of memory is the host's and a retry raises the host's ceiling.
	mem *workerMemory
	// tree is the grant whose process tree holds what this worker's executions start (Demand.Parent
	// of their child leases): its own grant, or the serving host's.
	tree *proc.Grant
}

// workerMemory is a worker's ceiling and what it records of its peak under its memory key.
type workerMemory struct {
	key string
	// base is the size the run asked for (raised when a retry raised it), ceiling the size the
	// worker started at (base and its slots).
	base, ceiling int64
	raised        bool
	oom           *protocol.OutOfMemory
	// argv is the process's launch as it started, which says the limits apart from the ceiling
	// it set (limitArg).
	argv []string
	// limit is the most a retry may raise this ceiling to; 0 lets the executor work it out from
	// the pool (memoryLimit).
	limit    int64
	mu       sync.Mutex
	recorded int64
}

// outOfMemory is how this process dies of memory.
func (wm *workerMemory) outOfMemory() *protocol.OutOfMemory {
	wm.mu.Lock()
	defer wm.mu.Unlock()
	return wm.oom
}

// rememberPeak records peak under wm's key, in the daemon's book of process memory (HostSet:
// the process is the daemon's, whichever workspace's job launched it), when it rose since the last
// record; false when not.
func (m *Manager) rememberPeak(wm *workerMemory, peak int64) bool {
	if wm == nil || peak <= 0 {
		return false
	}
	wm.mu.Lock()
	defer wm.mu.Unlock()
	if peak <= wm.recorded {
		return false
	}
	wm.recorded = peak
	sample := journal.MemorySample{Peak: peak, Ceiling: wm.base, Scale: wm.ceiling, Raised: wm.raised}
	m.rememberProcess(wm.key, sample)
	return true
}

// record remembers w's peak so far, when it rose since the last record.
func (m *Manager) record(w *worker) {
	if w.mem == nil || w.grant == nil || !m.rememberPeak(w.mem, w.grant.Peak()) {
		return
	}
	peak := w.grant.Peak()
	m.logf("%s: peak %s resident of a %s ceiling remembered", w.label, proc.FormatBytes(peak), proc.FormatBytes(w.mem.ceiling))
}

// Slots implements proc.SlottedWorker: the executions it accepted to run at once.
func (w *worker) Slots() int { return max(1, w.hello.Concurrency) }

// Alive implements proc.PoolWorker.
func (w *worker) Alive() bool { return w.ep != nil && w.ep.alive() }

// Close implements proc.PoolWorker: worker/shutdown, then a stop, then the lease goes back.
func (w *worker) Close() {
	w.once.Do(func() {
		if w.final != nil {
			w.final()
		}
		if w.ended != nil {
			w.ended()
		}
		if w.ep != nil && w.host == nil {
			w.ep.shutdown("worker/shutdown", 2*time.Second)
		}
		if w.host != nil {
			w.host.served.CompareAndSwap(w, nil)
		}
		if w.grant != nil {
			w.grant.Release()
		}
	})
}

// kill ends the worker at once (after a cancelled or failed execution it cannot be trusted).
func (w *worker) kill() {
	w.once.Do(func() {
		if w.final != nil {
			w.final()
		}
		if w.ended != nil {
			w.ended()
		}
		if w.ep != nil && w.host == nil {
			w.ep.close()
			<-w.ep.done
		}
		if w.host != nil {
			w.host.served.CompareAndSwap(w, nil)
		}
		if w.grant != nil {
			w.grant.Release()
		}
	})
}

// dialWorker starts spec and says worker/hello.
func dialWorker(ctx context.Context, spec peerSpec, hello protocol.WorkerHelloParams, logf func(string, ...any)) (*worker, error) {
	w := &worker{label: spec.label}
	if err := w.connect(ctx, spec, hello, logf); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *worker) connect(ctx context.Context, spec peerSpec, hello protocol.WorkerHelloParams, logf func(string, ...any)) error {
	mux := rpc.NewMux()
	var strays strayEvents
	mux.Register(protocol.MethodWorkerEvent, rpc.Notification(func(_ context.Context, ev protocol.WorkerEvent) {
		if f, ok := w.subs.Load(ev.Exec); ok {
			f.(func(protocol.WorkerEvent))(ev)
			return
		}
		strays.say(logf, spec.label, ev)
	}))
	mux.Register("worker/report", rpc.Notification(func(_ context.Context, r protocol.WorkerReport) {
		w.report.Store(&r)
		w.retire.Store(r.Retire && r.Inflight == 0)
	}))
	mux.Register("worker/lease", rpc.Typed(func(ctx context.Context, p protocol.WorkerLeaseParams) (protocol.WorkerLeaseResult, error) {
		g, ok := w.growers.Load(p.Exec)
		if !ok {
			return protocol.WorkerLeaseResult{Refused: "no execution " + p.Exec + " is running"}, nil
		}
		return g.(leaseGrower)(ctx, p), nil
	}))
	mux.Register("worker/logins", rpc.Typed(func(ctx context.Context, p protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error) {
		return w.grantLogins(ctx, p)
	}))
	if spec.register != nil {
		spec.register(mux)
	}
	ep, err := startEndpoint(spec, mux, logf)
	if err != nil {
		return err
	}
	w.ep = ep
	w.calls.Add(1)
	err = ep.conn.Call(ctx, "worker/hello", hello, &w.hello)
	if err == nil && (w.hello.Concurrency < 1 || w.hello.Concurrency > hello.Concurrency) {
		err = fmt.Errorf("accepted concurrency %d of %d offered", w.hello.Concurrency, hello.Concurrency)
	}
	if err == nil {
		err = CheckContract(w.hello.Contract)
	}
	if err != nil {
		ep.close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, rpc.ErrClosed) {
			return fmt.Errorf("%s %s during worker/hello", spec.label, ep.gone())
		}
		return fmt.Errorf("%s: worker/hello: %w", spec.label, err)
	}
	return nil
}

// asks is the record of what is in flight on the connection that carries w's fetch/get and
// fetch/put: the serving host's, else its own.
func (w *worker) asks() *offlineCalls {
	if w.host != nil {
		return &w.host.off
	}
	return &w.off
}

// execute sends one worker/execute with a fresh exec token ("e" and the call's number on the
// worker's connection, which every worker a host serves shares) and routes its worker/event notifications to onEvent.
// grow, when not nil, answers the execution's worker/lease requests; job is the
// workspace and environment that what it asks of a registry is answered for.
func (w *worker) execute(ctx context.Context, p protocol.ExecuteParams, onEvent func(protocol.WorkerEvent), grow leaseGrower, logins loginGranter, job callJob) (protocol.ExecuteResult, error) {
	n := w.calls.Add(1)
	if w.host != nil {
		n = w.host.calls.Add(1)
	}
	p.Exec = "e" + strconv.FormatInt(n, 10)
	if w.host != nil {
		w.host.execs.Store(p.Exec, w)
		defer w.host.execs.Delete(p.Exec)
	}
	w.retire.Store(false)
	if onEvent == nil {
		onEvent = func(protocol.WorkerEvent) {}
	}
	w.subs.Store(p.Exec, onEvent)
	defer w.subs.Delete(p.Exec)
	if grow != nil {
		w.growers.Store(p.Exec, grow)
		defer w.growers.Delete(p.Exec)
	}
	if logins != nil {
		w.logins.Store(p.Exec, logins)
		defer w.logins.Delete(p.Exec)
	}
	off := w.asks()
	defer off.begin(p.Exec, p.Offline)()
	defer off.serving(p.Exec, job)()
	if w.host != nil {
		// The host serves the pool: it may not idle out while it runs an execution, and one that
		// restarted since is not this worker.
		c, err := w.host.acquire(ctx, nil)
		if err != nil {
			return protocol.ExecuteResult{}, err
		}
		defer c.release()
		if c.endpoint != w.ep {
			return protocol.ExecuteResult{}, w.replaced(p.Action)
		}
		defer c.phases.enter(w.pool)()
	}
	var r protocol.ExecuteResult
	var answered *rpc.Error
	err := w.ep.conn.Call(ctx, "worker/execute", p, &r)
	switch {
	case err == nil:
		if r.Exec != p.Exec {
			return r, fmt.Errorf("%s answered execution %q with result for %q", w.label, p.Exec, r.Exec)
		}
		return r, nil
	case ctx.Err() != nil:
		return r, ctx.Err()
	case errors.Is(err, rpc.ErrClosed):
		return r, w.diedError(p.Action)
	case errors.As(err, &answered) && answered.Code == rpc.CodeRequestFailed:
		return r, &executionError{answered}
	default:
		return r, fmt.Errorf("%s: worker/execute: %w", w.label, err)
	}
}

// executionError is a worker's own word on why an execution failed (a file it could not write), as a
// person reads it: without the wire's code or the worker's name around it.
type executionError struct{ answered *rpc.Error }

func (e *executionError) Error() string { return e.answered.Message }
func (e *executionError) Unwrap() error { return e.answered }

// diedError is the error of a call for action that found w's process gone: how it ended, and
// whether it died of its memory ceiling, of a limit apart from it or at its cgroup cap, by how its
// process dies of memory.
func (w *worker) diedError(action string) *WorkerError {
	we := &WorkerError{Worker: w.label, Action: action, How: w.ep.gone()}
	if w.mem == nil {
		return we
	}
	d := w.ep.memoryDeath(w.mem.outOfMemory())
	switch {
	case d.atCap:
		we.AtCap = true
	case d.limit != nil:
		we.Ran, we.Key = d.limit, w.mem.key
		if _, size, ok := limitArg(w.mem.argv, d.limit.Arg); ok {
			we.LimitSize = size
		}
	case d.ceiling:
		we.OutOfMemory, we.Ceiling, we.Key, we.Limit = true, w.mem.ceiling, w.mem.key, w.mem.limit
	default:
		return we
	}
	if w.host != nil {
		we.Process = w.host.label()
	}
	return we
}

// leaseGrower answers an execution's worker/lease: more memory for the processes it starts.
type leaseGrower func(ctx context.Context, p protocol.WorkerLeaseParams) protocol.WorkerLeaseResult

// loginGranter answers an execution's worker/logins: the logins of the registries its action
// declared (Action.Logins), and nothing for any other.
type loginGranter func(ctx context.Context, p protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error)

// grantLogins answers worker/logins for the execution p.Exec names, refusing one that is not
// running or whose action declared no registry.
func (w *worker) grantLogins(ctx context.Context, p protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error) {
	g, ok := w.logins.Load(p.Exec)
	if !ok {
		return protocol.WorkerLoginsResult{}, fmt.Errorf("worker/logins: no running execution %s declared registries", p.Exec)
	}
	return g.(loginGranter)(ctx, p)
}

// DefaultTrimAfter is how long a warm worker sits idle before jkd asks it to give memory back
// (worker/trim), once per idle spell (Config.TrimAfter).
const DefaultTrimAfter = 5 * time.Second

// trimIdle sends worker/trim to w when it has been idle Config.TrimAfter since a run that ended at since,
// unless that spell was trimmed already. It does not wait for the answer.
func (m *Manager) trimIdle(w *worker, since, now time.Time) {
	m.trimIdleAfter(w, since, now, m.cfg.TrimAfter, protocol.TrimParams{})
}

// RunTrimWait is how long after a run has nothing left for any process the idle workers of the
// processes it ran on are trimmed (trimProcess): long enough that the next command of a script or an agent (a build, then
// its tests) starts on the grown process, short beside the idle trim. A trim collects the whole
// heap (the Java host's System.gc: 30-80 ms with every GC thread on a small build's host), and one
// sent at once paused the next build's first planning call in 64 of 90 back-to-back builds, and
// left it a shrunken heap to grow again.
const RunTrimWait = time.Second

// trimProcess trims every idle worker of the process key names ("<pack>/<process>"): a run has
// nothing left for it. With wait, RunTrimWait from now and only a worker idle since then: one that
// ran again in the meantime is left to its own run's trim. runEnded says the run ended
// (Executor.Done): the process gives nothing back while anything else runs in it.
func (m *Manager) trimProcess(key string, runEnded, wait bool) {
	if m.cfg.TrimAfter < 0 {
		return
	}
	m.pools.mu.Lock()
	pool := m.pools.pools[key]
	m.pools.mu.Unlock()
	if pool == nil {
		return
	}
	if !wait {
		now := m.cfg.Clock.Now()
		pool.EachIdle(func(w *worker, since time.Time) {
			m.trimIdleAfter(w, since, now, 0, protocol.TrimParams{RunEnded: runEnded})
		})
		return
	}
	m.goBackground(func(ctx context.Context) {
		ch, stop := m.cfg.Clock.Timer(RunTrimWait)
		defer stop()
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
		now := m.cfg.Clock.Now()
		pool.EachIdle(func(w *worker, since time.Time) {
			m.trimIdleAfter(w, since, now, RunTrimWait, protocol.TrimParams{RunEnded: runEnded})
		})
	})
}

// trimIdleAfter is trimIdle with the idle wait after.
func (m *Manager) trimIdleAfter(w *worker, since, now time.Time, after time.Duration, p protocol.TrimParams) {
	if after < 0 || w.ep == nil || now.Sub(since) < after || !w.Alive() {
		return
	}
	at := since.UnixNano()
	if old := w.trimmed.Load(); old >= at || !w.trimmed.CompareAndSwap(old, at) {
		return
	}
	m.goBackground(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if r, err := w.trim(ctx, p); err == nil {
			m.logf("%s trimmed: %s resident", w.label, proc.FormatBytes(r.RSSBytes))
		}
		m.record(w)
	})
}

// giveBackWait is the most giveBack waits for the worker's answer.
const giveBackWait = 20 * time.Second

// giveBack sends worker/trim with MemoryWanted to w and waits for its answer: memory is wanted
// now (why says by whom), so w gives back also what it keeps warm only for speed, even while it
// runs other work. An idle or run-ended trim keeps that state for the next run, because closing it
// costs every edit that follows (the Java pack's idle plugin loaders: e2e/BENCH.md, "Branch
// host-rest"); memory wanted is when that trade turns. At most one is in flight per worker, and
// none is sent more often than every since when since is positive. Whether it was answered.
func (m *Manager) giveBack(ctx context.Context, w *worker, why string, since time.Duration) bool {
	if w == nil || w.ep == nil || m.cfg.TrimAfter < 0 || !w.Alive() {
		return false
	}
	now := m.cfg.Clock.Now()
	if since > 0 && now.Sub(time.Unix(0, w.gaveBack.Load())) < since {
		return false
	}
	if !w.giving.CompareAndSwap(false, true) {
		return false
	}
	defer w.giving.Store(false)
	w.gaveBack.Store(now.UnixNano())
	ctx, cancel := context.WithTimeout(ctx, giveBackWait)
	defer cancel()
	r, err := w.trim(ctx, protocol.TrimParams{MemoryWanted: true})
	if err != nil {
		m.logf("%s: memory is wanted (%s), and it did not answer worker/trim: %v", w.label, why, err)
		return false
	}
	m.logf("%s gave back what it keeps warm, %s: %s resident", w.label, why, proc.FormatBytes(r.RSSBytes))
	m.record(w)
	return true
}

// trim is worker/trim.
func (w *worker) trim(ctx context.Context, p protocol.TrimParams) (protocol.WorkerReport, error) {
	var r protocol.WorkerReport
	w.calls.Add(1)
	var params any // an idle trim sends no params
	if p.RunEnded || p.MemoryWanted {
		params = p
	}
	err := w.ep.conn.Call(ctx, "worker/trim", params, &r)
	if err == nil {
		w.report.Store(&r)
		w.retire.Store(r.Retire && r.Inflight == 0)
	}
	return r, err
}

// WorkerError says a worker went away during an execution.
type WorkerError struct {
	Worker string
	Action string
	How    string
	// OutOfMemory: it died the way its pool says its runtime dies of memory, at Ceiling bytes.
	// Key is the memory key whose ceiling ran out (the worker's, or the serving host's), Limit
	// the most a retry may raise it to (0: the pool's memoryLimit).
	OutOfMemory bool
	Ceiling     int64
	Key         string
	Limit       int64
	// Ran is the limit apart from the memory ceiling the process died of (a larger ceiling does
	// not cure it), nil for none; LimitSize is the size its launch set it to when that launch's
	// own argument set it alone (limitArg), 0 when not. Key is then the process's memory key.
	Ran       *protocol.MemoryLimit
	LimitSize int64
	// AtCap: the kernel killed it at its own cgroup cap (How says so). Running it again, on more or
	// on as much, ends the same way.
	AtCap bool
	// Process names the process that died when it is not the worker's own (the serving host).
	Process string
	// Stale: the worker was gone before the execution reached it (its serving host restarted
	// since it was leased), or asked to be ended before it ran anything (ExtractResult.Retire), so
	// nothing ran and the execution may run again on a fresh worker.
	Stale bool
}

// replaced is the error of an execution that found w's serving host restarted since w was leased.
func (w *worker) replaced(action string) *WorkerError {
	return &WorkerError{Worker: w.label, Action: action, How: "was replaced by a restarted host", Stale: true}
}

// pinHost holds a host-served worker's host from its lease to the end of its execution: the
// memory lease the execution takes for its processes may wait, and a waiting lease asks idle
// hosts to give their memory back (hostResident), which would stop the very host that serves
// it. It reports a stale worker (its host restarted since the worker was leased). A worker of
// its own process needs no pin; the returned func releases it.
func (w *worker) pinHost(ctx context.Context, action string) (func(), error) {
	if w.host == nil {
		return func() {}, nil
	}
	c, err := w.host.acquire(ctx, nil)
	if err != nil {
		return nil, err
	}
	if c.endpoint != w.ep {
		c.release()
		return nil, w.replaced(action)
	}
	return c.release, nil
}

func (e *WorkerError) Error() string {
	return fmt.Sprintf("%s %s while running %s", e.Worker, e.How, e.Action)
}

// workerFor takes a slot of a worker of pool for one execution: a warm one of the same identity
// with a slot free, or a new one under a memory lease, sized for the slots it is offered
// (offerFor). A new one is reserved estimate when positive and nothing of the pool's process is
// remembered (the execution's cost.reserveBytes; firstReservation).
func (m *Manager) workerFor(ctx context.Context, h *Host, launch protocol.WorkerLaunch, toolchainHome string, size, estimate int64, onWait func(proc.Wait)) (*proc.Lease[*worker], error) {
	linger := m.cfg.WorkerLinger
	if launch.IdleMs > 0 {
		linger = time.Duration(launch.IdleMs) * time.Millisecond
	}
	if m.cfg.HostIdleOverride > 0 {
		linger = m.cfg.HostIdleOverride
	}
	if launch.Reuse == "single" {
		linger = -1
	}
	// Pools that share a process (WorkerLaunch.Process) share its pool of processes and their slots.
	process := launch.Pool
	if launch.Process != "" {
		process = launch.Process
	}
	key := h.name + "/" + process
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrShutDown
	}
	m.mu.Unlock()
	pool := m.pools.pool(key, linger, m.cfg.Clock)
	if pool == nil {
		return nil, ErrShutDown
	}

	var serve Serve
	packDir := h.dir()
	if h.inproc != nil {
		serve = h.inproc.Workers[launch.Pool]
	}
	identity := strings.Join([]string{h.name, process, toolchainHome, packDir,
		strings.Join(launch.Argv, "\x00"), strings.Join(envPairs(launch.Env), "\x00")}, "\x01")
	label := "worker " + key
	memKey := workerMemoryKey(h.name, process)
	if launch.Scope == protocol.ScopeWorkspace {
		// One process per workspace, and its memory the workspace's: another workspace takes
		// another process, under its own remembered peak.
		identity += "\x01" + filepath.Clean(m.cfg.WorkspaceRoot)
		label += " (" + filepath.Base(m.cfg.WorkspaceRoot) + ")"
		memKey = workspaceMemoryKey(h.name, process, m.cfg.WorkspaceRoot)
	}
	if launch.ServedBy == "host" && h.inproc == nil {
		// Its executions run in the host process: the host's identity is part of the worker's.
		hp, err := h.proc(ctx)
		if err != nil {
			return nil, err
		}
		identity += "\x01" + hp.key
	}
	budget := m.poolBudget(h.name, launch.Pool)
	samples := m.recallProcess(memKey)
	declared := size
	// A ceiling a retry raised is the least a new worker of the pool starts at, whatever slots it
	// is offered (the slots' memory is not added to it again), and the least a warm one must have
	// to be taken.
	base, raisedNow := m.ceilingForProcess(memKey, size, samples)
	if limit := m.memoryLimit(h.name, &launch); limit > 0 && base > limit {
		base = max(size, limit)
	}
	if raisedNow {
		launch.Memory.MinBytes = max(launch.Memory.MinBytes, base)
	}
	size = base
	need := rememberedNeed(samples, launch.Memory.MinBytes)
	var offered proc.Offer
	offer := func(running int64) (proc.Offer, bool) {
		var ok bool
		offered, ok = offerFor(launch, declared, m.cfg.Leases.SlotCap(), budget, running, m.cfg.Leases.CapacityBytes(), need, m.cfg.HostMemory())
		// A workspace's warm state is one process's: an execution waits for its slot rather than
		// start a second process, which would answer from a cold program (a proof asked while
		// the graph's pass holds the one slot a small machine offered).
		offered.Alone = launch.Scope == protocol.ScopeWorkspace
		return offered, ok
	}
	return pool.TakeShared(ctx, identity, size, offer, func(ctx context.Context) (*worker, error) {
		size, slots := offered.Size, offered.Slots
		if launch.ServedBy == "host" {
			return m.hostServed(ctx, h, label, launch, size, slots, onWait, pool.Busy()+pool.Idle())
		}
		w := &worker{label: label}
		spec := peerSpec{label: label, serve: serve, memory: size, tap: m.cfg.Tap, held: m.cfg.Held, register: m.registryMethods(h.name, &w.off, nil, func(token, _ string) (*Manager, error) { return w.off.answersFor(token) })}
		reserved := size
		if serve == nil {
			// The ceiling is what it was sized at; the reservation what it last held, when that
			// is remembered (learn.go), else its declared size for one slot. The ledger charges
			// its resident set when that is more.
			reserved = reservation(firstReservation(launch.Memory, size, estimate, raisedNow), size, launch.Memory.MinBytes, samples, size)
			if err := m.machineRoom(ctx, label, need, size, onWait); err != nil {
				return nil, err
			}
			g, err := m.cfg.Leases.Acquire(ctx, proc.Demand{
				Bytes: reserved, Ceiling: size, Owner: label, Resident: pool.Resident(w), OnWait: onWait,
			})
			if err != nil {
				return nil, fmt.Errorf("%s: memory lease: %w", label, err)
			}
			w.grant, w.tree = g, g
			w.mem = &workerMemory{key: memKey, base: base, ceiling: size, raised: raisedNow, oom: launch.Memory.OutOfMemory}
			w.final = func() { m.record(w) }
			vals := launchVals{pack: packDir, toolchain: toolchainHome, tmp: m.cfg.Tmp, memoryBytes: size, platform: m.cfg.Platform}
			spec.argv = withRaisedLimits(vals.argv(launch.Argv), memKey, &m.cfg.Hosts.raised)
			w.mem.argv = spec.argv
			spec.env = vals.environ(applyActivation(m.baseEnv(), m.homeActivation(ctx, launch.Toolchain, toolchainHome)), launch.Env)
			spec.dir = packDir
			spec.onStart = func(pid int) {
				g.Watch(pid)
				m.cfg.Containment.Contain(pid, proc.WorkerCap(size, m.cfg.Leases.CapacityBytes()), label)
			}
			spec.killOf = m.killOf
			spec.onLine = func(line string) { m.logf("%s: %s", label, line) }
		}
		err := w.connect(ctx, spec, protocol.WorkerHelloParams{
			Contract:   protocol.ContractVersion,
			JkdVersion: m.cfg.JkdVersion, Pool: launch.Pool, MemoryBudgetBytes: size,
			Concurrency: slots, Offline: m.cfg.Offline, Fetch: m.cfg.Fetch != nil && m.packCache(h.name) != nil,
		}, m.logf)
		if err != nil {
			if w.grant != nil {
				w.grant.Release()
			}
			return nil, err
		}
		m.pools.live.Store(w, struct{}{})
		w.ended = func() { m.pools.live.Delete(w) }
		m.logf("%s started (pid %d): %d of %d slots offered at %s, %s reserved, %d workers of the pool up",
			label, w.hello.PID, w.Slots(), slots, proc.FormatBytes(size), proc.FormatBytes(reserved), pool.Busy()+pool.Idle())
		return w, nil
	})
}

func envPairs(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

// hostServed is a worker of a pool the pack's host serves itself (WorkerLaunch.ServedBy "host"):
// worker/hello over the host's connection. It takes no lease of its own: the host's lease follows
// the one process's resident memory, which the pool's work is part of (a second lease would
// count it twice), and the host's launch sizes that process for both roles. What jkd learns of
// memory is the host's too (Host.start): its remembered peak, and a death of memory that runs
// the executions again on a host of twice the size.
func (m *Manager) hostServed(ctx context.Context, h *Host, label string, launch protocol.WorkerLaunch, size int64, slots int, _ func(proc.Wait), up int) (*worker, error) {
	c, err := h.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer c.release()
	hp := c.p
	w := &worker{label: label, ep: c.endpoint, host: hp, mem: c.mem, tree: c.grant, pool: launch.Pool}
	if c.mem != nil {
		// The host's own descriptor may say how it dies of memory; else its pool does.
		c.mem.mu.Lock()
		if c.mem.oom == nil {
			c.mem.oom = launch.Memory.OutOfMemory
		}
		c.mem.mu.Unlock()
	}
	hp.served.Store(w)
	w.calls.Add(1)
	hello := protocol.WorkerHelloParams{Contract: protocol.ContractVersion, JkdVersion: m.cfg.JkdVersion, Pool: launch.Pool,
		MemoryBudgetBytes: size, Concurrency: slots, Offline: m.cfg.Offline, Fetch: m.cfg.Fetch != nil && m.packCache(h.name) != nil}
	err = c.conn.Call(ctx, "worker/hello", hello, &w.hello)
	if err == nil && (w.hello.Concurrency < 1 || w.hello.Concurrency > slots) {
		err = fmt.Errorf("accepted concurrency %d of %d offered", w.hello.Concurrency, slots)
	}
	if err == nil {
		err = CheckContract(w.hello.Contract)
	}
	if err != nil {
		hp.served.CompareAndSwap(w, nil)
		return nil, fmt.Errorf("%s: worker/hello on the host: %w", label, err)
	}
	m.pools.live.Store(w, struct{}{})
	w.ended = func() { m.pools.live.Delete(w) }
	m.logf("%s served by the pack host (pid %d): %d of %d slots offered at %s, %d workers of the pool up",
		label, w.hello.PID, w.Slots(), slots, proc.FormatBytes(size), up)
	return w, nil
}
