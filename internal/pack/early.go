package pack

import (
	"context"
	"fmt"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// Early is what one job runs ahead of its resolve's end (docs/design/early.md). A pack that
// declares early step kinds (StepKindDecl.Early) is asked, on a lock-mode resolve, to say when a
// member's early resolution is kept (PackEventEarly). Early plans that member from it
// (PlanParams.Early: never through the plan cache), validates the actions of early kinds, and
// runs them on the job's scheduler, under its leases and cancellation, once the early actions
// they read (a sibling's compile) have run. What the runs say is kept, not shown.
//
// The job's real schedule takes a run over (Executor.Check and Run) only when the real plan keys
// that action as the early plan did: the step then reports as run in this job, with the run's
// wall and what it said. An action keyed otherwise runs again: a wasted run, never a wrong hit.
// Wait seals it before the real schedule; Stop, after a failed plan, cancels and discards it.
type Early struct {
	m    *Manager
	ctx  context.Context
	stop context.CancelFunc
	run  func(ctx context.Context, job sched.Job) (*sched.Result, error)
	x    *Executor

	mu      sync.Mutex
	sealed  bool // Wait or Stop: nothing starts any more
	dropped bool // Stop: nothing is taken over
	handed  bool // a real executor took the early runs' worker processes (handOver)
	members map[string]*earlyMember
	actions map[string]*earlyAction
	known   map[string]*PlannedAction // the started members' actions, which a sibling's may read
	wg      sync.WaitGroup
}

// EarlyOptions configure a job's Early.
type EarlyOptions struct {
	// Run runs a graph of early actions on the job's scheduler; job carries the graph, runner,
	// cache and mode, and Run adds the job's id and parallelism.
	Run func(ctx context.Context, job sched.Job) (*sched.Result, error)
	// Options are the job's run options. Their sink is not used: what an early run says is kept
	// until the real schedule takes it over.
	Options RunOptions
}

// NewEarly returns the early runs of a job whose context is ctx: cancelling it stops them.
func (m *Manager) NewEarly(ctx context.Context, o EarlyOptions) *Early {
	ctx, stop := context.WithCancel(ctx)
	e := &Early{m: m, ctx: ctx, stop: stop, run: o.Run, members: map[string]*earlyMember{},
		actions: map[string]*earlyAction{}, known: map[string]*PlannedAction{}}
	opts := o.Options
	opts.Sink = EventSinkFunc(e.record)
	opts.Early = nil
	e.x = m.Executor(nil, opts)
	e.x.keepWorkers = true // the real schedule's compiles want the warm workers these leave
	return e
}

type earlyState int

const (
	earlyPlanning earlyState = iota
	earlyPlanned
	earlyStarted
	earlyDropped
)

// earlyMember is one member from its early event on.
type earlyMember struct {
	id      string
	deps    []string
	state   earlyState
	call    *earlyCall
	pm      PlannedMember
	pkgs    map[string]protocol.ResolvedPackage
	actions []protocol.Action // its early plan's actions of early kinds
}

// earlyAction is one action an early run started, and what came of it (set before done closes).
type earlyAction struct {
	pa   *PlannedAction
	done chan struct{}
	once sync.Once

	ran, cached, cancelled bool
	key                    string      // the stable key it was prepared under
	spec                   action.Spec // the key its result was kept under
	outs                   map[string]OutputInfo
	err                    error
	errorDiag              bool // it reported an error diagnostic
	wall                   time.Duration
	events                 []protocol.JobEvent
	// unkept says why its result was not kept though it ran (an input moved while it ran): what it
	// made may be of content its key does not hold, so it is never taken over.
	unkept string
	// reads are what its run read beyond its key (ExecuteResult.Reads); readsKeyed, that its kept
	// key holds them. Take-over values them again, as a cache lookup does.
	reads      *protocol.ExecReads
	readsKeyed bool
}

func (a *earlyAction) finish() { a.once.Do(func() { close(a.done) }) }

// succeeded reports whether a sibling's early run may build on this one.
func (a *earlyAction) succeeded() bool {
	return a.cached || a.ran && a.err == nil && !a.cancelled
}

// earlyCall is what an early plan of one pack's member needs from its plan.
type earlyCall struct {
	h        *Host
	pack     string
	desc     protocol.Descriptor
	members  map[string]PlannedMember // the pack's members as read, before the resolve
	verb     string
	request  *protocol.BuildRequest
	env      map[string]string
	platform protocol.Platform
	binds    *bindMemo
}

// earlyKinds are the step kinds d lets run early in a plan of verb (StepKindDecl.Verbs); nil
// when none.
func earlyKinds(d protocol.Descriptor, verb string) map[string]bool {
	var out map[string]bool
	for _, k := range d.StepKinds {
		if k.Early && (len(k.Verbs) == 0 || slices.Contains(k.Verbs, verb)) {
			if out == nil {
				out = map[string]bool{}
			}
			out[k.Kind] = true
		}
	}
	return out
}

// open reports whether e still takes members.
func (e *Early) open() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.sealed
}

// events wraps a resolve's event handler: an early event starts its member's early plan, every
// other event goes on to next.
func (e *Early) events(c *earlyCall, next func(protocol.PackEventParams)) func(protocol.PackEventParams) {
	return func(ev protocol.PackEventParams) {
		if ev.Type != protocol.PackEventEarly {
			if next != nil {
				next(ev)
			}
			return
		}
		e.arrived(c, ev)
	}
}

// arrived takes a member's early event: its member is planned early, once.
func (e *Early) arrived(c *earlyCall, ev protocol.PackEventParams) {
	defer e.survive(ev.Member, "its early event", nil) // on the resolve's event reader
	pm, ok := c.members[ev.Member]
	if !ok {
		e.m.logf("early: pack %s named %q, not a member it resolves", c.pack, ev.Member)
		return
	}
	pkgs := map[string]protocol.ResolvedPackage{}
	for _, p := range ev.Packages {
		pkgs[p.Package+"@"+p.Version] = p
		pkgs[p.Package] = p
	}
	em := &earlyMember{id: ev.Member, deps: pm.Read.DependsOn, call: c, pm: pm, pkgs: pkgs}
	if !e.admit(em) {
		return
	}
	if phases.On() {
		phases.Mark("early.event", time.Now(), "member", ev.Member, "packages", len(ev.Packages))
	}
	go func() {
		defer e.wg.Done()
		defer e.survive(em.id, "its early planning", func() {
			e.mu.Lock()
			em.state = earlyDropped
			e.advance()
			e.mu.Unlock()
		})
		acts, why := e.plan(em)
		e.mu.Lock()
		defer e.mu.Unlock()
		if why != "" {
			e.m.logf("early: member %s: not run early: %s", em.id, why)
			em.state = earlyDropped
		} else {
			em.actions, em.state = acts, earlyPlanned
		}
		e.advance()
	}()
}

// admit records em as arrived and counts its planning in e.wg: false when e is sealed or em's
// member arrived before.
func (e *Early) admit(em *earlyMember) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sealed || e.members[em.id] != nil {
		return false
	}
	e.members[em.id] = em
	e.wg.Add(1)
	return true
}

// plan binds em's toolchains and asks its pack for its early actions: those of early kinds, or a
// reason there are none to run.
func (e *Early) plan(em *earlyMember) (_ []protocol.Action, why string) {
	defer func() {
		if r := recover(); r != nil {
			e.m.logf("early: member %s: its early plan panicked: %v\n%s", em.id, r, debug.Stack())
			why = fmt.Sprintf("its early plan panicked: %v", r)
		}
	}()
	fault("plan", em.id)
	c, t0 := em.call, time.Now()
	var bound []protocol.BoundToolchain
	if c.binds != nil && len(em.pm.Read.Toolchains) > 0 {
		b, err := c.binds.bind(e.ctx, c.h, em.id, em.pm.Read.Toolchains)
		if err != nil {
			return nil, "toolchain: " + err.Error()
		}
		bound = b
	}
	params := protocol.PlanParams{Verb: c.verb, Request: c.request, Platform: c.platform, Env: c.env, Early: true,
		Members: []protocol.PlanInput{{Member: em.id, Dir: em.pm.Dir}}, Toolchains: bound}
	r, err := c.h.PlanActions(e.ctx, params, nil)
	if phases.On() {
		phases.Mark("early.plan", t0, "member", em.id, "actions", len(r.Actions), "ok", err == nil)
	}
	if err != nil {
		return nil, "plan/actions: " + err.Error()
	}
	// Its diagnostics are an early view's (a check against a lock the resolve has not finished):
	// none is shown, and an error leaves the member to the real plan.
	for _, d := range r.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return nil, "its early plan said: " + d.Message
		}
	}
	kinds := earlyKinds(c.desc, c.verb)
	var out []protocol.Action
	for _, a := range r.Actions {
		if a.Member == em.id && kinds[a.Kind] {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, "no early action planned"
	}
	return out, ""
}

// advance starts every planned member whose actions read only its own actions and those of
// members already started, and drops one that waits for nothing that may still come. Under e.mu.
func (e *Early) advance() {
	for changed := true; changed; {
		changed = false
		for _, id := range slices.Sorted(maps.Keys(e.members)) {
			em := e.members[id]
			if em.state != earlyPlanned {
				continue
			}
			if e.sealed {
				em.state, changed = earlyDropped, true
				continue
			}
			if len(e.missing(em)) == 0 {
				e.start(em)
				changed = true
				continue
			}
			// It reads an action no started member has: wait while a member it depends on may
			// still bring it (not arrived yet, or still being planned).
			waiting := false
			for _, d := range em.deps {
				if dm := e.members[d]; dm == nil || dm.state == earlyPlanning || dm.state == earlyPlanned {
					waiting = true
				}
			}
			if !waiting {
				e.m.logf("early: member %s: not run early: it reads %v, which no early run makes", em.id, e.missing(em))
				em.state, changed = earlyDropped, true
			}
		}
	}
}

// missing are the actions em's early actions read that are neither its own nor a started
// member's.
func (e *Early) missing(em *earlyMember) []string {
	own := map[string]bool{}
	for _, a := range em.actions {
		own[a.ID] = true
	}
	var out []string
	for _, a := range em.actions {
		for _, in := range a.Inputs {
			if in.Action != "" && !in.State && !own[in.Action] && e.known[in.Action] == nil && !slices.Contains(out, in.Action) {
				out = append(out, in.Action)
			}
		}
	}
	return out
}

// start validates em's early actions and runs them. Under e.mu.
func (e *Early) start(em *earlyMember) {
	var mine []*earlyAction
	defer func() {
		if r := recover(); r != nil {
			// Nothing of it runs: its actions are forgotten, and a sibling that waits on one finds
			// it ended without success.
			e.m.logf("early: member %s: not run early: starting it panicked: %v\n%s", em.id, r, debug.Stack())
			for _, ea := range mine {
				if e.actions[ea.pa.ID] == ea {
					delete(e.actions, ea.pa.ID)
					delete(e.known, ea.pa.ID)
				}
				ea.finish()
			}
			em.state = earlyDropped
		}
	}()
	c := em.call
	v := validator{pack: c.pack, desc: c.desc, members: map[string]bool{em.id: true}, known: e.known, packages: em.pkgs}
	fresh := v.check(em.actions)
	if len(v.problems) > 0 || len(fresh) != len(em.actions) {
		e.m.logf("early: member %s: not run early: %v", em.id, v.problems)
		em.state = earlyDropped
		return
	}
	own := map[string]*PlannedAction{}
	for _, a := range fresh {
		own[a.ID] = &PlannedAction{Action: a, Pack: c.pack, Dir: em.pm.Dir, OutDir: e.m.outDir(em.id), Root: e.m.cfg.WorkspaceRoot, packages: em.pkgs}
	}
	inTree, problems := checkTreeOutputs(own, e.m.cfg.OutputRoot)
	if len(problems) > 0 {
		e.m.logf("early: member %s: not run early: %v", em.id, problems)
		em.state = earlyDropped
		return
	}
	if e.m.cfg.OutputRoot != "" {
		inTree[e.m.cfg.OutputRoot] = true
	}
	var nodes []*sched.Node
	upstream := map[string]*earlyAction{}
	for _, id := range slices.Sorted(maps.Keys(own)) {
		pa := own[id]
		pa.skip = inTree
		n := node(pa, c.desc)
		n.Deps = slices.DeleteFunc(n.Deps, func(d string) bool {
			if own[d] != nil {
				return false
			}
			if up := e.actions[d]; up != nil {
				upstream[d] = up
			}
			return true
		})
		nodes = append(nodes, n)
		ea := &earlyAction{pa: pa, done: make(chan struct{})}
		e.actions[id] = ea
		e.known[id] = pa
		mine = append(mine, ea)
	}
	fault("start", em.id) // its actions are known: a sibling may wait on them
	g, err := sched.NewGraph(nodes...)
	if err != nil {
		e.m.logf("early: member %s: not run early: %v", em.id, err)
		for _, ea := range mine {
			ea.finish()
		}
		em.state = earlyStarted
		return
	}
	em.state = earlyStarted
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		defer func() {
			for _, ea := range mine {
				ea.finish()
			}
		}()
		// An action that had not ended keeps ran false: the real schedule runs it.
		defer e.survive(em.id, "its early run", nil)
		fault("run", em.id)
		// A sibling's early compile first: this member runs only on what it made.
		for _, id := range slices.Sorted(maps.Keys(upstream)) {
			up := upstream[id]
			select {
			case <-up.done:
			case <-e.ctx.Done():
				return
			}
			if !up.succeeded() {
				return
			}
		}
		t0 := time.Now()
		res, err := e.run(e.ctx, sched.Job{Graph: g, Mode: sched.FailFast,
			Runner: sched.RunnerFunc(e.runOne), Cache: sched.CacheFunc(e.checkOne)})
		if phases.On() {
			ok := err == nil && res != nil && res.Success
			phases.Mark("early.run", t0, "member", em.id, "actions", len(mine), "ok", ok)
		}
		if err != nil {
			e.m.logf("early: member %s: %v", em.id, err)
		}
	}()
}

func (e *Early) action(id string) *earlyAction {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.actions[id]
}

// checkOne is the early runs' cache: a hit is the action's result (the real schedule hits it
// too, and says it was cached).
func (e *Early) checkOne(ctx context.Context, n *sched.Node) (bool, error) {
	hit, err := e.x.Check(ctx, n)
	if hit && err == nil {
		if ea := e.action(n.ID); ea != nil {
			ea.cached = true
			ea.finish()
		}
	}
	return hit, err
}

// runOne runs one early action and keeps what came of it.
func (e *Early) runOne(ctx context.Context, n *sched.Node, step *sched.Step) error {
	pa := n.Data.(*PlannedAction)
	ea := e.action(pa.ID)
	p, err := e.x.prepare(ctx, pa)
	if err != nil {
		return err
	}
	e.x.mu.Lock()
	key := p.spec.Key.String()
	e.x.mu.Unlock()
	t0 := time.Now()
	err = e.x.Run(ctx, n, step)
	wall := time.Since(t0)
	if ea == nil {
		return err
	}
	e.x.mu.Lock()
	spec, unkept, reads, keyed := p.spec, p.unkept, p.reads, p.readsKeyed
	e.x.mu.Unlock()
	e.mu.Lock()
	ea.ran, ea.key, ea.spec, ea.err, ea.wall = true, key, spec, err, wall
	ea.unkept, ea.reads, ea.readsKeyed = unkept, reads, keyed
	ea.cancelled = ctx.Err() != nil
	ea.outs = e.x.Outputs(pa.ID)
	e.mu.Unlock()
	fault("ran", pa.Member)
	ea.finish()
	return err
}

// record keeps an event an early run said, with its action.
func (e *Early) record(ev protocol.JobEvent) {
	step := ""
	switch v := ev.(type) {
	case *protocol.DiagnosticEvent:
		step = v.Step
	case *protocol.Output:
		step = v.Step
	case *protocol.StepLabel:
		step = v.Step
	case *protocol.TestCase:
		step = v.Step
	case *protocol.TestContainer:
		step = v.Step
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ea := e.actions[step]
	if ea == nil {
		return
	}
	ea.events = append(ea.events, ev)
	if d, ok := ev.(*protocol.DiagnosticEvent); ok && d.Diagnostic.Severity == protocol.SeverityError {
		ea.errorDiag = true
	}
}

// Unfinished are the early actions started and not yet ended, sorted: what Wait would wait for
// (a caller says so before it waits). Nil-safe.
func (e *Early) Unfinished() []string {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, id := range slices.Sorted(maps.Keys(e.actions)) {
		select {
		case <-e.actions[id].done:
		default:
			out = append(out, id)
		}
	}
	return out
}

// Wait seals e and waits for every early plan and run it started: the real schedule then finds
// their results. Nil-safe.
func (e *Early) Wait() {
	if e == nil {
		return
	}
	t0 := time.Now()
	e.mu.Lock()
	e.sealed = true
	e.advance() // drops what still waits
	e.mu.Unlock()
	e.wg.Wait()
	if phases.On() {
		phases.Mark("early.wait", t0, "actions", len(e.actions))
	}
}

// Stop cancels every early plan and run, waits for them, and discards what they made: nothing of
// theirs is taken over. For a plan that failed; nil-safe and idempotent.
func (e *Early) Stop() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.sealed, e.dropped = true, true
	handed := e.handed
	e.mu.Unlock()
	e.stop()
	e.wg.Wait()
	if !handed {
		// No schedule went on with the workers these ran on: they give back now what the runs
		// grew, as a run's Done trims its pools.
		for _, key := range e.processes() {
			e.m.trimProcess(key, true, true)
		}
	}
}

// has reports whether an early run of action id ran to its end: only then is the action keyed to
// look for it. Nil-safe.
func (e *Early) has(id string) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ea := e.actions[id]
	return ea != nil && ea.ran
}

// take is the early run of action id the real schedule takes over when it keys the action as
// key: one that ran to its end (it succeeded, or failed with an error it reported). Nil when
// there is none: the action is looked up and run as without e.
func (e *Early) take(id, key string) *earlyAction {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ea := e.actions[id]
	if !e.sealed || e.dropped || ea == nil || !ea.ran || ea.cancelled || ea.key != key {
		return nil
	}
	if ea.err != nil && !ea.errorDiag {
		return nil // it failed without saying why in the code (a worker lost): the real run tries again
	}
	if ea.unkept != "" {
		return nil // it may have read content its key does not hold (A, then B while it ran, then A)
	}
	return ea
}

// survive, deferred on an early goroutine, turns a panic there into a log line and a member not
// run early: an early run never takes jkd down. Under no lock of e's.
func (e *Early) survive(member, where string, then func()) {
	if r := recover(); r != nil {
		e.m.logf("early: member %s: not run early: %s panicked: %v\n%s", member, where, r, debug.Stack())
		if then != nil {
			then()
		}
	}
}

// earlyFault, when set (tests), is called at each early stage of a member (plan, start, run, and
// ran after each of its actions ends): a panic there is one of that stage.
var earlyFault atomic.Pointer[func(stage, member string)]

func fault(stage, member string) {
	if f := earlyFault.Load(); f != nil {
		(*f)(stage, member)
	}
}

// processes are the worker processes the early runs ran on, by pool (Executor.process).
func (e *Early) processes() map[string]string {
	if e == nil {
		return nil
	}
	e.x.mu.Lock()
	defer e.x.mu.Unlock()
	return maps.Clone(e.x.process)
}

// handOver are the processes for the job's real executor, which trims them from then on.
func (e *Early) handOver() map[string]string {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	e.handed = true
	e.mu.Unlock()
	e.x.mu.Lock()
	defer e.x.mu.Unlock()
	return maps.Clone(e.x.process)
}

// bindMemo binds each member's toolchains once per plan, one bind at a time: an early plan and
// the plan's own toolchain pass share one binding of a member, and never bind at once.
type bindMemo struct {
	b    ToolchainBinder
	logf func(string, ...any)
	call sync.Mutex // held around every Bind: a binder keeps state across members
	mu   sync.Mutex
	m    map[string]*bindOnce
}

type bindOnce struct {
	done     chan struct{}
	out      []protocol.BoundToolchain
	err      error
	retrying bool // its caller's context ended, or the binder panicked: no answer, the next caller binds
}

func newBindMemo(b ToolchainBinder, logf func(string, ...any)) *bindMemo {
	if b == nil {
		return nil
	}
	return &bindMemo{b: b, logf: logf, m: map[string]*bindOnce{}}
}

// callBind is b.Bind of member into o, one bind at a time. A binder that panics answers an error,
// remembered by no one (the next caller binds again), and leaves the bind lock free and its
// waiters answered: an early plan runs it on a goroutine of its own, where a panic would end jkd.
func (bm *bindMemo) callBind(ctx context.Context, h *Host, member string, reqs []protocol.ToolchainRequest, o *bindOnce) (panicked bool) {
	bm.call.Lock()
	defer bm.call.Unlock()
	defer func() {
		if r := recover(); r != nil {
			if bm.logf != nil {
				bm.logf("toolchain: member %s: the binder panicked: %v\n%s", member, r, debug.Stack())
			}
			o.out, o.err, panicked = nil, fmt.Errorf("toolchain binder panicked: %v", r), true
		}
	}()
	o.out, o.err = bm.b.Bind(ctx, h, member, reqs)
	return false
}

// bind is b.Bind of member, at most once per member: a caller that finds it in flight waits.
func (bm *bindMemo) bind(ctx context.Context, h *Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	for {
		bm.mu.Lock()
		o := bm.m[member]
		if o == nil {
			o = &bindOnce{done: make(chan struct{})}
			bm.m[member] = o
			bm.mu.Unlock()
			panicked := bm.callBind(ctx, h, member, reqs, o)
			if o.err != nil && (ctx.Err() != nil || panicked) {
				bm.mu.Lock()
				delete(bm.m, member)
				bm.mu.Unlock()
				o.retrying = true
			}
			close(o.done)
			return o.out, o.err
		}
		bm.mu.Unlock()
		select {
		case <-o.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if !o.retrying {
			return o.out, o.err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
}
