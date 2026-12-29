package pack

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// EventSink receives the client-contract events of running actions: step-label, output,
// diagnostic, test-case and test-container, each naming its member and step (the action id).
// Headers are left for the daemon to stamp. Step starts, finishes, cache hits and progress come
// from the scheduler's own events. It may be called from several goroutines at once.
type EventSink interface {
	Event(protocol.JobEvent)
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(protocol.JobEvent)

// Event calls f.
func (f EventSinkFunc) Event(e protocol.JobEvent) { f(e) }

// PackageFetcher lays a resolved package's file down on disk for an execution and says where.
type PackageFetcher interface {
	Fetch(ctx context.Context, pkg protocol.ResolvedPackage, file protocol.PackageFile) (path string, err error)
}

// RunOptions configure one execution of a plan.
type RunOptions struct {
	Sink EventSink
	// Cache is the action cache with the job's own remote tier (action.Cache.Sharing); the
	// manager's (Config.Cache) when nil.
	Cache *action.Cache
	// LookupEnv reads the environment variables actions take as inputs (the submitting client's
	// environment); os.LookupEnv by default. It must agree with Env.
	LookupEnv func(name string) (string, bool)
	// Env is the job's environment ("NAME=value"), the base of every exec action's process: the
	// submitting client's. Every variable an action takes as an input is removed from it and only
	// the keyed value put back, so a variable keyed as unset is unset in the process. Nil takes
	// the manager's base environment (Config.Env), the one hosts and workers get.
	Env []string
	// Secrets is what the job holds secret: key material that holds one of its values enters the
	// record as a digest, and a result keyed on that or on a variable that is a credential
	// (secrets.Set.Credential) stays on this machine. What the actions print and report is kept with
	// its values masked (masked.go).
	Secrets  *secrets.Set
	Packages PackageFetcher
	// Force runs every action, storing the results, without consulting the cache.
	Force bool
	// Offline is the job's setting: every execution is told (ExecuteParams.Offline), and jkd
	// refuses the fetch/get and fetch/put an offline execution sends.
	Offline bool
	// RerunTests runs every test action (one that reports tests) as Force does; the others keep
	// their cache.
	RerunTests bool
	// GraphReports runs an action whose result is cached but not a graph report it declares, as this
	// build of its pack writes it: a job that is there for the facts (protocol.TriggerJkd). Any
	// other job takes the result, and the graph waits for the facts.
	GraphReports bool
	// ReplayCounts: a test action served from the cache sends its containers (which carry the
	// counts), its diagnostics and any case that did not pass, not each passed or skipped case
	// (a client that shows only failures, the job's submitter, asked for no more). The cases stay
	// in the action's restored report. Unset, every case is sent again, as a client that prints
	// every event (-O jsonl) asks.
	ReplayCounts bool
	// OnProcess, when set, hears every exec action's process as it starts (the leader of its
	// process group or job) and returns what to call when it ended: the job's suspend stops and
	// continues them. Processes of shared workers are not reported (other jobs use them).
	OnProcess func(pid int) (ended func())
	// Publishing: the job's verb publishes (publish, release). Only then does a step that names
	// a publishing secret (protocol.Action.Secrets: the signing passphrase) keep it; every
	// other one of jk's own secrets is taken out of every action's processes and jobEnv.
	Publishing bool
	// Quarantined, when set, says whether a member's outermost test container is in quarantine:
	// a test action whose failures are all in such containers succeeds with a warning
	// (core:test-quarantined-failed), and its result is not stored, so the next run runs it again.
	Quarantined func(member, container string) bool
	// TestTimes, when set, are the remembered walls of member's tests (one slice per test asked,
	// newest last, nil where none was timed): what a case cut as hung took before (testtimes.go).
	TestTimes func(member string, tests []protocol.TestID) [][]int64
	// ContainerTimes, when set, is what each of member's outermost test containers took before:
	// the file ${testTimes} names, from which a pack's runner bounds a hung test.
	ContainerTimes func(member string) map[string]protocol.ContainerTimes
	// Early holds the actions the job ran ahead of its resolve's end (Manager.NewEarly), sealed:
	// an action the plan keys as its early run was keyed is not looked up but taken over, as run
	// in this job.
	Early *Early
}

// TestRerun is an outermost test container that passed on a re-run under an unchanged key.
type TestRerun struct {
	Member, Container string
}

// OutputInfo is one output of a finished action as dependents see it.
type OutputInfo struct {
	Path string
	Kind string
	// Content is the output's digest (lower-case SHA-256 hex; see files.go), or "absent" for an
	// optional output that was not written.
	Content string
	// Rooted says the output is a report that names its checkout: Content is of the form the cache
	// keeps, not of the bytes on disk (checkout.go).
	Rooted bool
	// Interface is its interface digest, when it declares one.
	Interface string
	// Marker is a marked output's marker digest (or absent) as stored (protocol.StoreMarked).
	Marker string
}

const absent = "absent"

// Executor runs one plan's actions: it is both the sched.Cache and the sched.Runner of the job.
// Keys are computed when an action is ready, because they include its upstream outputs'
// digests.
type Executor struct {
	m    *Manager
	plan *Plan
	opts RunOptions

	mu       sync.Mutex
	results  map[string]map[string]OutputInfo
	prepared map[string]*prepared
	restored map[string]time.Duration
	phases   map[string][]protocol.StepPhase // stepphases.go
	workerID map[string]string               // "<kind>\x00<home>" -> token, for this run
	reset    map[string]bool                 // actions whose state a forced run has reset
	// left counts the actions of each worker pool ("<pack>/<pool>") this run has not finished, and
	// process names the worker process each pool ran on ("<pack>/<process>", once one ran): when
	// a pool has nothing left, its idle workers give memory back now rather than after the idle
	// wait (a compiler idle beside a test run's JVMs).
	left    map[string]int
	process map[string]string
	// reruns are the test containers that passed on a re-run under an unchanged key, and
	// quarantinedFailed the quarantined ones whose failures this run did not fail on.
	reruns            []TestRerun
	quarantinedFailed []string
	// envMap is the job's environment (opts.Env) as a map, made once: a worker pool's toolchain
	// is resolved with it (WithJobEnv), so a home the client's environment names is found.
	envOnce sync.Once
	envMap  map[string]string
	// seal is envSeal's answer, asked for once.
	sealOnce sync.Once
	seal     *action.EnvSeal
	// keepWorkers: the run trims no worker process when its pools are done (an early run, whose
	// workers the job's real schedule goes on with).
	keepWorkers bool
}

// cache is the job's action cache (RunOptions.Cache), else the manager's.
func (x *Executor) cache() *action.Cache {
	if x.opts.Cache != nil || x.m == nil {
		return x.opts.Cache
	}
	return x.m.cfg.Cache
}

// withJobEnv carries the job's environment on ctx (WithJobEnv) unless ctx has one already; a run
// without one (opts.Env nil) leaves ctx as it is.
func (x *Executor) withJobEnv(ctx context.Context) context.Context {
	if x.opts.Env == nil || JobEnvOf(ctx) != nil {
		return ctx
	}
	x.envOnce.Do(func() { x.envMap = environMap(x.opts.Env) })
	return WithJobEnv(ctx, x.envMap)
}

// Executor returns the executor of one run of plan.
func (m *Manager) Executor(plan *Plan, opts RunOptions) *Executor {
	if opts.Sink == nil {
		opts.Sink = EventSinkFunc(func(protocol.JobEvent) {})
	}
	if opts.LookupEnv == nil {
		opts.LookupEnv = os.LookupEnv
	}
	left := map[string]int{}
	if plan != nil {
		for _, pa := range plan.Actions {
			if pa.Run.Worker != nil {
				left[pa.Pack+"/"+pa.Run.Worker.Pool]++
			}
		}
	}
	// A pool the job's early runs ran on is the run's as if it had run there: its workers are
	// trimmed when the run is done with the pool, as finished and Done trim the ones it ran on.
	process := map[string]string{}
	for pool, key := range opts.Early.handOver() {
		if left[pool] > 0 {
			process[pool] = key
		}
	}
	return &Executor{m: m, plan: plan, opts: opts, results: map[string]map[string]OutputInfo{},
		prepared: map[string]*prepared{}, restored: map[string]time.Duration{}, phases: map[string][]protocol.StepPhase{}, workerID: map[string]string{}, reset: map[string]bool{},
		left: left, process: process}
}

// finished notes that pa will not run on its pool again in this run (it ran, or the cache had
// it). The pool's last one trims the idle workers of the process it ran on, unless another pool
// sharing that process still has work in this run: at once while another process of the run has
// work left (a compiler idle beside a test run's processes gives them its memory), RunTrimWait
// later when none has (the run is ending, and the next command may start on it).
func (x *Executor) finished(pa *PlannedAction) {
	if pa.Run.Worker == nil || x.keepWorkers {
		return
	}
	pool := pa.Pack + "/" + pa.Run.Worker.Pool
	x.mu.Lock()
	x.left[pool]--
	key, ran := x.process[pool]
	idle := x.left[pool] <= 0 && ran
	rest := false
	for other, k := range x.process {
		if k == key && other != pool && x.left[other] > 0 {
			idle = false
		}
		if x.left[other] > 0 {
			rest = true
		}
	}
	x.mu.Unlock()
	if idle {
		x.m.trimProcess(key, false, !rest)
	}
}

// Run executes plan on s: a convenience over sched.Scheduler.Run with this package's Executor as
// runner and cache.
func (m *Manager) Run(ctx context.Context, s *sched.Scheduler, id string, plan *Plan, opts RunOptions, sink sched.EventSink, mode sched.Mode) (*sched.Result, error) {
	x := m.Executor(plan, opts)
	defer x.Done()
	return s.Run(ctx, sched.Job{ID: id, Graph: plan.Graph, Runner: x, Cache: x, Sink: sink, Mode: mode})
}

// Done ends the run. A pool some of whose actions neither ran nor came from the cache (steps the
// run skipped after a failure, a cancelled job) never reached its last action, so finished never
// trimmed the process it ran on: it is trimmed now, not after the idle wait. Without it, a host
// that had grown its heap kept it through the next builds of the next seconds (a no-op 0.1 s and
// a body edit 3.5 s after a cold build) until the idle trim or its own periodic collection. The trim
// says the run ended (protocol.TrimParams.RunEnded): a process that also serves another job gives
// nothing back while that job runs anything in it.
func (x *Executor) Done() {
	if x.keepWorkers {
		return
	}
	x.mu.Lock()
	var keys []string
	for pool, key := range x.process {
		if x.left[pool] > 0 {
			x.left[pool] = 0
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	x.mu.Unlock()
	for _, k := range keys {
		x.m.trimProcess(k, true, true)
	}
}

// Outputs returns what a finished action produced (nil before it finished).
func (x *Executor) Outputs(id string) map[string]OutputInfo {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.results[id]
}

// Key is the action key an action was looked up or stored under ("" before it was computed, or
// for an action that is not cacheable and never keyed).
func (x *Executor) Key(id string) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if p := x.prepared[id]; p != nil {
		return p.spec.Key.String()
	}
	return ""
}

// Restored reports whether a cache hit laid the action's outputs down from the CAS, and how long
// that took (false: they were already current on disk, or the action ran).
func (x *Executor) Restored(id string) (time.Duration, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	took, ok := x.restored[id]
	return took, ok
}

func (x *Executor) setResults(id string, outs map[string]OutputInfo) {
	x.mu.Lock()
	x.results[id] = outs
	x.mu.Unlock()
}

// later is the later of a and b (a zero time is the earliest).
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func cacheable(pa *PlannedAction) bool { return pa.Cacheable == nil || *pa.Cacheable }

// outputDeclRole is the key role of an action's declared outputs (outputDeclToken).
const outputDeclRole = "output-decl"

// outputDeclToken is the part of an output's declaration that decides where and how its files
// are kept: its path, what that is relative to, its kind, its store, its marker and what is left out.
func outputDeclToken(o protocol.OutputDecl) string {
	base := o.Base
	if base == "" {
		base = protocol.BaseOut
	}
	store := o.Store
	if store == "" {
		store = protocol.StoreFiles
	}
	if o.Marker != "" {
		store += "|" + o.Marker
	}
	tok := base + "/" + o.Path + "|" + o.Kind + "|" + store
	if len(o.Scratch) > 0 {
		tok += "|-" + strings.Join(o.Scratch, "|-")
	}
	return tok
}

// Check implements sched.Cache: compute the key, look it up, restore the outputs.
func (x *Executor) Check(ctx context.Context, n *sched.Node) (bool, error) {
	pa := n.Data.(*PlannedAction)
	c := x.cache()
	if c == nil || !cacheable(pa) || x.opts.Force || (x.opts.RerunTests && pa.Tests != nil) {
		return false, nil
	}
	if x.ranEarly(ctx, pa) != nil {
		return false, nil // Run takes the early run over, as run in this job
	}
	t0 := time.Now()
	var tPrep, tLook, tReads, tRestore, tReports time.Time
	hf := phases.Hashed.Files.Load()
	if phases.On() {
		defer func() {
			end := time.Now()
			ms := func(a, b time.Time) any {
				if a.IsZero() || b.IsZero() {
					return "-"
				}
				return b.Sub(a).Microseconds()
			}
			phases.Mark("check", t0, "action", pa.ID, "prepareUs", ms(t0, tPrep), "lookupUs", ms(tPrep, tLook), "readsUs", ms(tLook, tReads),
				"restoreUs", ms(later(tLook, tReads), tRestore), "reportsUs", ms(tRestore, tReports), "ledgerUs", ms(tReports, end),
				"hashedFiles", phases.Hashed.Files.Load()-hf)
		}()
	}
	p, err := x.prepare(ctx, pa)
	if err != nil {
		return false, err
	}
	if p.untreed != "" {
		return false, nil
	}
	tPrep = time.Now()
	want := action.Want{Toolchains: p.spec.Toolchains, LocalOnly: p.spec.HostOnly}
	var r *action.Record
	if pa.Tests != nil {
		// A test action's newest run under its stable key answers, or nothing does (lastrun.go).
		rec, spec, why := x.lookupNewest(ctx, pa, p, want)
		tLook = time.Now()
		if rec == nil {
			x.mu.Lock()
			p.ranAgain = why
			x.mu.Unlock()
			return false, nil
		}
		r = rec
		x.mu.Lock()
		p.spec = spec
		x.mu.Unlock()
	} else {
		var ok bool
		r, ok = c.Restorable(ctx, p.spec.Key, want)
		tLook = time.Now()
		if !ok && c.Failed(p.spec.Key) {
			return false, nil // nor does an older run's result, whatever it read
		}
		if !ok {
			// The stable key leads to what earlier runs read beyond it, valued now (reads.go).
			var spec action.Spec
			r, spec = x.lookupReads(ctx, pa, p.spec, want, false)
			tReads = time.Now()
			if r == nil {
				return false, nil
			}
			x.mu.Lock()
			p.spec = spec
			x.mu.Unlock()
		}
	}
	if x.opts.GraphReports && x.lacksReports(ctx, pa, r.Key, want) {
		return false, nil
	}
	outs := map[string]OutputInfo{}
	for _, o := range pa.Outputs {
		if pa.detached(o.Name) {
			continue // kept apart (detached.go): not this record's
		}
		info := OutputInfo{Path: pa.outputPath(o), Kind: o.Kind,
			Content: r.Derived["content:"+o.Name], Interface: r.Derived["interface:"+o.Name],
			Rooted: r.Derived["rooted:"+o.Name] != ""}
		if o.Store == protocol.StoreMarked {
			info.Marker = r.Derived["marker:"+o.Name]
		}
		if info.Content == "" || (o.Interface != nil && info.Interface == "") || (o.Store == protocol.StoreMarked && info.Marker == "") {
			return false, nil // a record this scheme did not write
		}
		outs[o.Name] = info
	}
	begun := time.Now()
	restored, ok, err := x.restore(ctx, pa, r, outs)
	tRestore = time.Now()
	if err != nil || !ok {
		return false, err
	}
	if fit, err := x.restoredReports(pa, outs); err != nil || !fit {
		if !fit {
			x.mu.Lock()
			p.ranAgain = "its last run's report holds what is a secret now"
			x.mu.Unlock()
		}
		return false, err
	}
	_ = c.PointAt(r)
	x.setResults(pa.ID, outs)
	if restored {
		x.mu.Lock()
		x.restored[pa.ID] = tRestore.Sub(begun)
		x.mu.Unlock()
	}
	if len(pa.Reports) > 0 {
		// The reports came back with the outputs: their diagnostics and results replay.
		var from int64
		if !r.Created.IsZero() {
			from = r.Created.UnixMilli()
		}
		ev := &stepEvents{sink: x.opts.Sink, secrets: x.opts.Secrets, ref: protocol.StepRef{Member: pa.Member, Step: pa.ID}}
		var seen *seenOuters
		if pa.Tests != nil {
			seen = &seenOuters{next: x.opts.Sink, names: map[string]bool{}}
			ev.sink = seen
		}
		countsOnly := pa.Tests != nil && x.opts.ReplayCounts
		x.collectReportsAs(ctx, pa, outs, ev, func(string) int64 { return from }, nil, countsOnly, false)
		tReports = time.Now()
		if seen != nil {
			// A green run that left settled containers out was stored without them: they are in
			// the key's ledger.
			l := readLedger(x.m.cfg.StateRoot, p.spec.Key.String())
			var missing []string
			for name := range l.Passed {
				if !seen.names[name] {
					missing = append(missing, name)
				}
			}
			replayLedger(x.opts.Sink, ev.ref, x.m.here, x.m.cfg.StateRoot, p.spec.Key.String(), l, missing, countsOnly)
		}
	}
	x.finished(pa)
	return true, nil
}

// ranEarly is the job's early run of pa that this run takes over (Early.take): one keyed as this
// plan keys pa. Nil without one.
func (x *Executor) ranEarly(ctx context.Context, pa *PlannedAction) *earlyAction {
	if !x.opts.Early.has(pa.ID) {
		return nil
	}
	p, err := x.prepare(ctx, pa)
	if err != nil {
		return nil
	}
	x.mu.Lock()
	stable := p.stable
	x.mu.Unlock()
	ea := x.opts.Early.take(pa.ID, stable.Key.String())
	if ea == nil || ea.reads.Empty() {
		return ea
	}
	// What the run read beyond its key, valued now as a cache lookup values a stored run's
	// (readsWith): a file it read that moved since makes it a run of other content.
	if !ea.readsKeyed {
		x.m.logf("action %s: its early run is not taken over: what it read beyond its key was not keyed", pa.ID)
		return nil
	}
	if now, why := x.readsWith(pa, stable, ea.reads, time.Time{}); why != "" || now.Key != ea.spec.Key {
		if why == "" {
			why = "what it read beyond its key moved since"
		}
		x.m.logf("action %s: its early run is not taken over: %s", pa.ID, why)
		return nil
	}
	return ea
}

// takeOver ends pa as its early run ended: its outputs (already in place, and stored under its
// key when it succeeded), what it said, its wall and its error.
func (x *Executor) takeOver(pa *PlannedAction, ea *earlyAction, step *sched.Step) error {
	if phases.On() {
		phases.Mark("action.early", time.Now(), "action", pa.ID, "member", pa.Member, "kind", pa.Kind, "wallMs", ea.wall.Milliseconds(), "ok", ea.err == nil)
	}
	if ea.err == nil {
		x.setResults(pa.ID, ea.outs)
		x.mu.Lock()
		if p := x.prepared[pa.ID]; p != nil {
			p.spec = ea.spec
		}
		x.mu.Unlock()
	}
	for _, ev := range ea.events {
		x.opts.Sink.Event(ev)
	}
	if step != nil {
		step.RanFor(ea.wall)
	}
	return ea.err
}

// Run implements sched.Runner: execute on a worker or as a process, collect and store outputs.
func (x *Executor) Run(ctx context.Context, n *sched.Node, step *sched.Step) (err error) {
	pa := n.Data.(*PlannedAction)
	defer x.finished(pa)
	if ea := x.ranEarly(ctx, pa); ea != nil {
		return x.takeOver(pa, ea, step)
	}
	if phases.On() {
		defer phases.Mark("action.run", time.Now(), "action", pa.ID, "member", pa.Member, "kind", pa.Kind)
	}
	p, err := x.prepare(ctx, pa)
	if err != nil {
		return err
	}
	if err := x.materializePackages(ctx, pa, p); err != nil {
		return err
	}
	if p.activate, err = x.activation(ctx, pa); err != nil {
		return err
	}
	outs := map[string]OutputInfo{}
	var mats []protocol.MaterialOutput
	for _, o := range pa.Outputs {
		abs := pa.outputPath(o)
		outs[o.Name] = OutputInfo{Path: abs, Kind: o.Kind}
		mats = append(mats, protocol.MaterialOutput{Name: o.Name, Path: abs, Kind: o.Kind})
		if err := x.m.judgeOutput(pa, o); err != nil {
			return err
		}
		if !inPlace(o) && !x.keepsReport(pa, o) {
			// The tool that owns a digest-only or marked output updates it in place; a kept
			// report is settled after the run (keptreports.go).
			_ = os.RemoveAll(abs)
		}
		if err := makeRoom(pa, o, abs); err != nil {
			return err
		}
		x.layPrevious(ctx, pa, o, abs)
	}
	ev := &stepEvents{sink: x.opts.Sink, secrets: x.opts.Secrets, step: step, ref: protocol.StepRef{Member: pa.Member, Step: pa.ID}, kept: x.snapKept(pa, outs)}
	var watch *testWatch
	var prev ledger
	key := ""
	stable := p.stable
	stored := false
	if c := x.cache(); c != nil && cacheable(pa) && pa.Tests == nil { // a test action has its last run (lastrun.go)
		defer func() {
			// What an earlier run left under the key is not this one's: a failed run's next one
			// must fail too, and a forced one was asked for in its place.
			if stored || ctx.Err() != nil || (err == nil && !x.opts.Force) {
				return
			}
			if ferr := c.Fail(stable.Key); ferr != nil {
				x.m.logf("action %s: its older result is still in the cache: %v", pa.ID, ferr)
			}
		}()
	}
	// last is how this run ends for the newest-run rule (lastrun.go), set once it is known.
	var last *action.LastRun
	var before map[string]string
	var lastRun action.LastRun // the run before this one under stable
	if pa.Tests != nil && x.cache() != nil {
		x.mu.Lock()
		ranAgain := p.ranAgain
		x.mu.Unlock()
		if ranAgain != "" {
			x.infoDiag(pa, CodeTestRanAgain, "tests ran again: "+ranAgain)
		}
		lastRun, _ = x.cache().LastRun(stable.Key)
		if !selection(pa) {
			x.noteSuite(pa, p)
		} else if k, err := x.wholeKey(ctx, pa, p); err == nil { // keyed before the run: the inputs it ran with
			// The whole suite went red running fresh: so does this part of it.
			if wl, ok := x.cache().LastRun(k); ok && wl.Red && wl.Fresh {
				lastRun.Red, lastRun.Fresh = true, true
			}
		}
		before = x.outBefore(pa, lastRun)
		defer func() {
			if last == nil {
				return
			}
			if !last.Red && !last.Kept && last.Why == "" {
				x.mu.Lock()
				last.Why = cmp.Or(p.uncacheable, p.unkept)
				x.mu.Unlock()
			}
			x.noteLastRun(ctx, pa, p, *last)
		}()
	}
	if pa.Tests != nil {
		if cacheable(pa) {
			// Under the key the suite's newest read set gives now: the one its last run of
			// these values was stored under.
			key = x.newestReadsKey(pa, stable).Key.String()
		}
		if err := x.m.JudgePath(pa.ID+": test ledger", filepath.Dir(ledgerPath(x.m.cfg.StateRoot, key)), true); err != nil {
			return err
		}
		prev = readLedger(x.m.cfg.StateRoot, key)
		// Asked to run them, or red under this key after a run that ran them so (its own, or a
		// selection's that held the whole suite red): a tool's own cache must not answer them
		// (ledger.Fresh says why a plain red run does not count).
		x.mu.Lock()
		p.fresh = x.opts.RerunTests || x.opts.Force || (len(prev.Failed) > 0 && prev.Fresh) || (lastRun.Red && lastRun.Fresh)
		x.mu.Unlock()
		watch = newTestWatch(x.opts.Sink, prev, x.m.here, x.m.cfg.StateRoot, key)
		defer watch.spill.remove()
		ev.sink = watch
		// What passed under this key before is not left out: a class may fail on what one before
		// it in its JVM left (a property, a locale, a static field), so a red suite runs again
		// whole and a failed class never runs alone.
	}
	if hasMarked(pa) {
		x.beginPhase(pa, protocol.PhaseRun, "running "+withoutFlags(pa.Label))
	}
	start := time.Now()
	var produced []protocol.ProducedOutput
	if pa.Core != nil {
		err = pa.Core(ctx, &CoreRun{p: p, outs: outs, ev: ev})
	} else if pa.Run.Worker != nil {
		produced, err = x.runWorker(ctx, pa, p, mats, outs, step, ev)
	} else {
		err = x.runExec(ctx, pa, p, outs, step, ev)
	}
	phases.Mark("action.exec", start, "action", pa.ID)
	if hasMarked(pa) {
		x.endPhase(pa, protocol.PhaseRun, start, treeCount{})
	}
	// What of a kept report is not this run's goes before anything reads or stores it.
	keptFrom := ev.kept.settle()
	why, merr := x.maskReports(pa, outs)
	switch {
	case merr != nil && err == nil:
		err = fmt.Errorf("%s: %w", pa.ID, merr)
	case merr != nil:
		x.m.logf("action %s: %v", pa.ID, merr)
	case why != "" && p.uncacheable == "":
		p.uncacheable = why
		if pa.Tests != nil && err == nil && cacheable(pa) {
			x.infoDiag(pa, CodeTestNotCached, "test results not cached: "+why)
		}
	}
	if kept := x.detachReports(pa, outs, err == nil && ctx.Err() == nil); len(kept) > 0 {
		defer x.keepReports(ctx, pa, kept)
	}
	if ctx.Err() == nil {
		// A failed action's reports matter most; a pack may say from them that the run must not be
		// stored (CollectResult.Uncacheable).
		why, unread := x.collectReports(ctx, pa, outs, ev, keptFrom, p.tail, err != nil)
		if why != "" && p.uncacheable == "" {
			p.uncacheable = why
		}
		if err == nil && watch != nil {
			err = x.ranWhole(pa, watch, unread)
		}
	}
	// What a test run read under the output root is sorted first: its own output is no input, and
	// a file it may have rewritten keeps the result out this once (settleOutReads).
	reads := p.reads
	var exempt map[string]bool
	var outReads []string
	notKept := ""
	if pa.Tests != nil && ctx.Err() == nil {
		reads, exempt, outReads, notKept = x.settleOutReads(p.reads, before, start)
		if notKept != "" && p.uncacheable == "" && err == nil && cacheable(pa) {
			x.infoDiag(pa, CodeTestNotCached, "test results not cached: "+notKept)
		}
	}
	if pa.Tests != nil {
		switch {
		case ctx.Err() != nil:
			if watch != nil && watch.ranAny() {
				last = &action.LastRun{Why: "it was cancelled"}
			}
		case err != nil:
			last = &action.LastRun{Red: true, Fresh: p.fresh, OutReads: outReads}
		default:
			last = &action.LastRun{Why: notKept, OutReads: outReads}
		}
		for i, f := range outReads {
			outReads[i] = relPath(readsBase(pa), f)
		}
	}
	// The key the result is kept under: the stable one, or the one what the run read gives.
	final, unkept, settled := stable, "", false
	if !reads.Empty() && cacheable(pa) && p.uncacheable == "" && notKept == "" && ctx.Err() == nil {
		settled = true
		final, unkept = x.settleReads(ctx, pa, stable, reads, start, exempt)
		x.mu.Lock()
		if unkept == "" {
			p.spec, p.readsKeyed = final, true
		} else {
			p.unkept = unkept
		}
		x.mu.Unlock()
	}
	quarantined := false
	if watch != nil && ctx.Err() == nil {
		replayLedger(ev.sink, ev.ref, x.m.here, x.m.cfg.StateRoot, key, prev, p.leftOut, false)
		// The ledger goes under the key the run's own reads give; a run whose reads were not
		// settled (a red one its pack would not keep) keeps the key the next run looks up, so
		// what failed in it holds that key red.
		if key != "" && settled {
			key = ""
			if unkept == "" {
				key = final.Key.String()
			}
		}
		x.settleTests(pa, watch, prev, key, err, p.leftOut, p.fresh)
		if err != nil && x.opts.Quarantined != nil {
			if names, ok := watch.quarantineVerdict(func(c string) bool { return x.opts.Quarantined(pa.Member, c) }); ok {
				if _, cerr := collect(ctx, pa, outs, produced, keeping{here: x.m.here}); cerr == nil {
					x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
						Severity: protocol.SeverityWarning, Code: CodeQuarantinedFailed,
						Message: "quarantined flaky test failed, not your change: " + joinNames(names)}})
					x.mu.Lock()
					x.quarantinedFailed = append(x.quarantinedFailed, names...)
					x.mu.Unlock()
					err, quarantined = nil, true
				}
			}
		}
	}
	if err != nil {
		return err
	}
	kept := keptWork()
	t := phases.Clock()
	saving := time.Now()
	into := keeping{here: x.m.here, begin: func(n treeCount) {
		if n.said() {
			x.beginPhase(pa, protocol.PhaseSave, "saving "+n.words()+" to cache")
		}
	}}
	if cacheable(pa) && p.uncacheable == "" && p.untreed == "" && notKept == "" && unkept == "" && !quarantined && ctx.Err() == nil {
		into.cache = x.cache()
	}
	st, err := collect(ctx, pa, outs, produced, into)
	if err != nil {
		return err
	}
	phases.Mark("action.collect", t, append([]any{"action", pa.ID, "files", len(st.files)}, kept.since()...)...)
	if st.unrestorable != "" && p.uncacheable == "" {
		p.uncacheable = st.unrestorable
	}
	if p.untreed != "" && p.uncacheable == "" {
		p.uncacheable = p.untreed
		if pa.Tests != nil {
			x.infoDiag(pa, CodeTestNotCached, "test results not cached: "+p.untreed)
		}
	}
	if notKept != "" {
		x.m.logf("action %s: not cached: %s", pa.ID, notKept)
		return nil
	}
	x.setResults(pa.ID, outs)
	if ctx.Err() != nil {
		// Cancelled as it ended: what its reports say of keeping it was not collected, nor what
		// it read keyed, so the key at hand may not hold all it ran with.
		x.m.logf("action %s: not cached: it was cancelled", pa.ID)
		return nil
	}
	if quarantined {
		x.m.logf("action %s: not cached: its quarantined tests failed", pa.ID)
		return nil
	}
	if p.uncacheable != "" {
		x.m.logf("action %s: not cached: %s", pa.ID, p.uncacheable)
	}
	if p.uncacheable == "" && unkept != "" {
		x.m.logf("action %s: not cached: %s", pa.ID, unkept)
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityWarning, Code: CodeInputChanged,
			Message: unkept + "; its result is not cached, and the next build runs it again"}})
		return nil
	}
	if c := x.cache(); c != nil && cacheable(pa) && p.uncacheable == "" {
		if moved, own := p.inputsMoved(pa); moved != "" {
			// The run may have read the new content: its outputs are not the old key's.
			x.m.logf("action %s: not cached: %s", pa.ID, moved)
			x.mu.Lock()
			p.unkept = moved
			x.mu.Unlock()
			if own {
				return nil // what the run itself may write (Input.Written)
			}
			x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityWarning, Code: CodeInputChanged,
				Message: moved + " while " + pa.ID + " ran; its result is not cached, and the next build runs it again"}})
			return nil
		}
		if moved := p.treesMoved(pa); moved != "" {
			// The run may have written there itself, so this is no warning.
			x.m.logf("action %s: not cached: %s", pa.ID, moved)
			if last != nil {
				last.Why = moved
				x.infoDiag(pa, CodeTestNotCached, "test results not cached: "+moved)
			}
			return nil
		}
		spec := final
		spec.Wall = time.Since(start).Milliseconds()
		spec.Derived = map[string]string{}
		for name, o := range outs {
			spec.Derived["content:"+name] = o.Content
			if o.Rooted {
				spec.Derived["rooted:"+name] = "yes"
			}
			if o.Interface != "" {
				spec.Derived["interface:"+name] = o.Interface
			}
			if o.Marker != "" {
				spec.Derived["marker:"+name] = o.Marker
			}
		}
		kept, t := keptWork(), phases.Clock()
		err := x.store(ctx, pa, spec, outs, st)
		if len(st.trees) > 0 && err == nil {
			x.endPhase(pa, protocol.PhaseSave, saving, st.kept)
		}
		phases.Mark("action.store", t, append([]any{"action", pa.ID}, kept.since()...)...)
		if err != nil {
			x.m.logf("action %s: not cached: %v", pa.ID, err)
			if last != nil {
				last.Why = "it could not be stored"
			}
		} else {
			stored = true
			if spec.Key != stable.Key {
				c.Mend(stable.Key)
			}
		}
		if err == nil && last != nil {
			last.Kept, last.Key = true, spec.Key
			if settled && !reads.Empty() {
				if b, err := json.Marshal(relReads(readsBase(pa), normalReads(reads))); err == nil {
					last.Reads = b
				}
				last.Values = readValues(stable, spec)
			}
		}
	}
	return nil
}

// keptAt is phases.Kept at one moment, for a phase to report its change.
type keptAt struct{ read, hash, lookup, write int64 }

func keptWork() keptAt {
	k := &phases.Kept
	return keptAt{k.Read.Load(), k.Hash.Load(), k.Lookup.Load(), k.Write.Load()}
}

func (a keptAt) since() []any {
	b := keptWork()
	us := func(from, to int64) int64 { return (to - from) / 1000 }
	return []any{"readUs", us(a.read, b.read), "hashUs", us(a.hash, b.hash), "lookupUs", us(a.lookup, b.lookup), "writeUs", us(a.write, b.write)}
}

func emptyDir(p string) bool {
	es, err := os.ReadDir(p)
	return err == nil && len(es) == 0
}

// prepared is an action's key and materialised inputs for one run.
type prepared struct {
	spec    action.Spec
	stable  action.Spec // spec as prepare made it: the key every read set of the action hangs off
	inputs  []protocol.MaterialInput
	env     map[string]string // env inputs: name to value
	fresh   bool              // its tests run whatever a tool's own cache holds (TestReporting.FreshEnv)
	envIn   []string          // every env input's name, set or unset
	unset   []string          // env inputs keyed as unset
	pkgs    []pkgInput        // the package inputs, until materializePackages puts them among inputs
	tcToken string
	// checks are the path inputs as keyed (absolute path to digest, or a glob match's token) and
	// globs the glob inputs' matches, re-checked after a run before its outputs are stored.
	checks map[string]inputCheck
	globs  []globCheck
	// trees are the tree inputs as keyed, digested again before the outputs are stored.
	trees []treeCheck
	// activate is what the action's toolchains contribute to its processes' environment.
	activate *protocol.EnvActivation
	// tail followed the exec's jk:jsonl reports while it ran (they are not read again after).
	tail *reportTail
	// uncacheable is why the run's result is not stored, as its worker said (ExecuteResult).
	uncacheable string
	// reads are what the run read beyond the key, as its worker said: the result is stored under
	// the key they give (reads.go); readsKeyed, that spec is that key.
	reads      *protocol.ExecReads
	readsKeyed bool
	// unkept says why a run that ended was not stored: an input moved while it ran (its outputs
	// may be of content its key does not hold).
	unkept string
	// settled are the test containers the worker may leave out (passed under this key before);
	// leftOut those it did.
	settled, leftOut []string
	// untreed says why a tree input could not be keyed: the action neither hits nor is stored.
	untreed string
	// names are the action's names inputs as keyed; ranAgain says why a test action's lookup
	// missed (lastrun.go), for its run to say.
	names    []namesInput
	ranAgain string
	// whole is the stable key of the whole suite a selection is of (TestReporting.Whole), keyed
	// once (wholeOnce); wholeErr says why it could not be.
	wholeOnce sync.Once
	whole     action.Key
	wholeErr  error
}

// inputCheck is one file input as its key holds it.
type inputCheck struct {
	token string
	match bool // a glob match: entryDigest's token (a link is not followed)
	own   bool // the run may write it itself (protocol.Input.Written)
}

// globCheck is one glob input as its key holds it: the matches, joined.
type globCheck struct {
	dir, pattern string
	exclude      []string
	matched      string
	own          bool // as inputCheck's
}

// treeCheck is one tree input as its key holds it.
type treeCheck struct {
	root, name, token string
}

// treesMoved digests the action's tree inputs again and names one that is no longer what the key
// holds: something under it changed while the action ran, by the run or beside it, and what the
// run saw of it is not known. "" when none moved. File digests are memoized: it costs the stats.
func (p *prepared) treesMoved(pa *PlannedAction) string {
	for _, t := range p.trees {
		d, err := pa.treeDigest(t.root)
		if err != nil || d != t.token {
			return "a file under " + t.name + " changed while " + pa.ID + " ran"
		}
	}
	return ""
}

// treeDigest is the key of the tree at root less what the plan's other actions write there.
func (pa *PlannedAction) treeDigest(root string) (string, error) {
	return treekey.Digest(root, func(abs string) bool { return pa.skip[abs] })
}

// inputsMoved re-checks the action's file inputs against what its key holds: a file or tree whose
// digest moved, or a glob that matches other files, is named (an edit made while the action
// waited or ran). "" when nothing moved. own says that all that moved is what the run may have
// written itself. Each check is a stat while the digest memo holds.
func (p *prepared) inputsMoved(pa *PlannedAction) (moved string, own bool) {
	note := func(what string, mine bool) bool {
		if moved == "" || own && !mine {
			moved, own = what, mine
		}
		return !own
	}
	for _, abs := range slices.Sorted(maps.Keys(p.checks)) {
		c := p.checks[abs]
		if own && c.own {
			continue
		}
		var d string
		var err error
		if c.match {
			d, _, err = entryDigest(abs)
		} else {
			d, _, err = digestPath(abs)
		}
		if err != nil || d != c.token {
			rel, ok := osfile.Below(pa.Dir, abs)
			if !ok {
				if rel, err = filepath.Rel(pa.Root, abs); err != nil {
					rel = abs
				}
			}
			if note(filepath.ToSlash(rel)+" changed", c.own) {
				return moved, own
			}
		}
	}
	for _, g := range p.globs {
		if own && g.own {
			continue
		}
		rels, err := globFiles(g.dir, g.pattern, g.exclude, pa.skip)
		if (err != nil || strings.Join(rels, "\x00") != g.matched) && note("the files matching "+g.pattern+" changed", g.own) {
			return moved, own
		}
	}
	return moved, own
}

type pkgInput struct {
	role, name string
	at         int // how many of prepared.inputs the plan names before it
	pkg        protocol.ResolvedPackage
	file       protocol.PackageFile
}

// prepare computes the action's key (protocol README, Actions): kind, the pack's key version
// as producer, the task (action id), the toolchain (its exact identity unless toolchainSoft, then
// only its kind: any install the pack's key material admits may build and take hits; for a worker
// action, the worker's own install too),
// the target when declared, every input digest under its role (an interface input under its
// upstream output's interface digest), environment inputs by digest, and the key material.
func (x *Executor) prepare(ctx context.Context, pa *PlannedAction) (*prepared, error) {
	x.mu.Lock()
	if p := x.prepared[pa.ID]; p != nil {
		x.mu.Unlock()
		return p, nil
	}
	x.mu.Unlock()
	p, err := x.keyAction(ctx, pa)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	if q := x.prepared[pa.ID]; q != nil {
		p = q
	} else {
		x.prepared[pa.ID] = p
	}
	x.mu.Unlock()
	return p, nil
}

// keyAction keys pa's inputs as they are now: the work of prepare, not kept.
func (x *Executor) keyAction(ctx context.Context, pa *PlannedAction) (*prepared, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := &prepared{env: map[string]string{}, tcToken: pa.Toolchain,
		checks: map[string]inputCheck{}}
	kb := action.NewKey(pa.Kind).Task(pa.ID).Producer(pa.Key.Version)
	env := x.envKeys()
	seal := func(name, value string, vars []string) string {
		tok, home := env.token(name, value, vars)
		if home {
			kb.HostOnly()
		}
		return tok
	}
	kb.SealEnv(func(name, value string) string { return seal(name, value, []string{name}) })
	var soft []action.Toolchain
	if pa.Toolchain != "" {
		tc, err := action.ParseToolchain(pa.Toolchain)
		if err != nil {
			return nil, err
		}
		if !pa.ToolchainSoft {
			kb.Toolchain(tc)
		} else {
			kb.InputToken("toolchain", tc.Kind, "soft")
			soft = []action.Toolchain{tc}
		}
	}
	for _, t := range pa.Tools {
		tc, err := action.ParseToolchain(t)
		if err != nil {
			return nil, err
		}
		kb.InputToken("tool", tc.Kind, tc.String())
	}
	if pa.Run.Worker != nil && !pa.ToolchainSoft {
		kind, token, err := x.workerIdentity(ctx, pa)
		if err != nil {
			return nil, err
		}
		if kind != "" {
			kb.InputToken("worker-toolchain", kind, token)
		}
	}
	if t := pa.Target; t != nil {
		kb.Target(platformString(*t))
	}
	seen := map[string]string{}
	add := func(role, name, token string) error {
		k := role + "\x00" + name
		if prev, ok := seen[k]; ok {
			if prev != token {
				return fmt.Errorf("%s: input %s %s named twice with different content", pa.ID, role, name)
			}
			return nil
		}
		seen[k] = token
		kb.InputToken(role, name, token)
		return nil
	}
	mat := func(in protocol.Input, path, digest string) {
		mi := protocol.MaterialInput{Role: in.Role, Path: path, Name: in.Name}
		if digest != "" {
			mi.Digest = pdigest(digest)
		}
		p.inputs = append(p.inputs, mi)
	}
	for _, in := range pa.Inputs {
		if in.Base == protocol.BaseWorkspace && pa.Root == "" {
			return nil, fmt.Errorf("%s: an input relative to the workspace root, and jkd has none", pa.ID)
		}
		switch {
		case in.Tree:
			// Digested now, after the actions it follows wrote into it; the plan's in-tree
			// outputs under it are keyed as outputs (treeInputs), jkd's output root not at all.
			dir, prefix := pa.inputBase(in.Base)
			root := filepath.Join(dir, filepath.FromSlash(in.Path))
			d, err := pa.treeDigest(root)
			if err != nil {
				p.untreed = fmt.Sprintf("its tree %s%s could not be keyed: %v", prefix, in.Path, err)
				d = "untreed"
			} else {
				p.trees = append(p.trees, treeCheck{root: root, name: prefix + in.Path, token: d})
			}
			if err := add(in.Role, prefix+in.Path, d); err != nil {
				return nil, err
			}
		case in.Names:
			// Taken now, before the run: what a test found missing or listed is keyed by the names
			// it would have seen, whatever call it made. Not checked after the run.
			dir, prefix := pa.inputBase(in.Base)
			root := filepath.Join(dir, filepath.FromSlash(in.Path))
			skip := namesSkip(pa, dir, in.Exclude)
			d, err := treekey.Names(root, namesFilter(pa, in.Exclude), skip)
			if err != nil {
				if errors.Is(err, treekey.ErrTooLarge) {
					err = fmt.Errorf("more than %d entries", treekey.NamesLimit)
				}
				p.untreed = fmt.Sprintf("the names under %s%s could not be keyed: %v", prefix, in.Path, err)
				d = "untreed"
			} else {
				p.names = append(p.names, namesInput{key: in.Role + ":" + prefix + in.Path, root: root, skip: skip})
			}
			if err := add(in.Role, prefix+in.Path, d); err != nil {
				return nil, err
			}
		case in.Path != "":
			dir, prefix := pa.inputBase(in.Base)
			abs := filepath.Join(dir, filepath.FromSlash(in.Path))
			d, _, err := digestPath(abs)
			if err != nil {
				return nil, inputError(pa.ID, prefix+in.Path, err)
			}
			if err := add(in.Role, prefix+in.Path, d); err != nil {
				return nil, err
			}
			p.checks[abs] = inputCheck{token: d}
			mat(in, abs, d)
		case in.Glob != "":
			dir, prefix := pa.inputBase(in.Base)
			rels, err := globFiles(dir, in.Glob, in.Exclude, pa.skip)
			if err != nil {
				return nil, inputError(pa.ID, prefix+in.Glob, err)
			}
			p.globs = append(p.globs, globCheck{dir: dir, pattern: in.Glob, exclude: in.Exclude, matched: strings.Join(rels, "\x00"), own: in.Written})
			for _, rel := range rels {
				abs := filepath.Join(dir, filepath.FromSlash(rel))
				tok, d, err := entryDigest(abs)
				if err != nil {
					return nil, err
				}
				if err := add(in.Role, prefix+rel, tok); err != nil {
					return nil, err
				}
				was, met := p.checks[abs] // one that another input names too is no file of the run's own
				p.checks[abs] = inputCheck{token: tok, match: true, own: in.Written && (!met || was.own)}
				mat(in, abs, d)
			}
		case in.Action != "" && in.State:
			// A hint, never keyed: the producer's state directory as it is now, when it has one.
			dir, err := x.m.stateDirOf(in.Action)
			if err != nil {
				return nil, err
			}
			if dir != "" {
				mat(in, dir, "")
			}
		case in.Action != "":
			x.mu.Lock()
			o, ok := x.results[in.Action][in.Output]
			x.mu.Unlock()
			if !ok {
				return nil, fmt.Errorf("%s: input %s/%s has not been produced", pa.ID, in.Action, in.Output)
			}
			token := o.Content
			if in.Interface {
				token = "interface:" + o.Interface
			}
			if err := add(in.Role, in.Action+"/"+in.Output, token); err != nil {
				return nil, err
			}
			if o.Content != absent {
				mat(in, o.Path, o.Content)
			}
		case in.Package != "":
			key := in.Package
			if in.Version != "" {
				key += "@" + in.Version
			}
			pkg := pa.packages[key]
			for _, f := range pkg.Files {
				name := pkg.Package + "@" + pkg.Version + "/" + f.Name
				if err := add(in.Role, name, f.Digest); err != nil {
					return nil, err
				}
				p.pkgs = append(p.pkgs, pkgInput{role: in.Role, name: in.Name, at: len(p.inputs), pkg: pkg, file: f})
			}
		case in.Env != "":
			p.envIn = append(p.envIn, in.Env)
			if v, ok := x.opts.LookupEnv(in.Env); ok {
				kb.Env(in.Env, v)
				p.env[in.Env] = v
			} else {
				kb.EnvUnset(in.Env)
				p.unset = append(p.unset, in.Env)
			}
		case in.Digest != "":
			name := in.Name
			if name == "" {
				name = "digest"
			}
			if err := add(in.Role, name, in.Digest); err != nil {
				return nil, err
			}
		}
	}
	for _, k := range pa.Key.Material {
		if sealed(k) || k.Value != nil && env.secrets.In(*k.Value) {
			// It took a value from the environment: a record never holds one.
			kb.InputToken("key", k.Name, seal("key:"+k.Name, itemText(k), k.Env))
		} else if k.Value != nil {
			kb.Value(k.Name, *k.Value)
		} else {
			kb.InputToken("key", k.Name, k.Digest)
		}
	}
	// Where the outputs go is keyed: a record lays its files down at the paths it was stored
	// under, so two plans that name an output differently (a release build's jar and a snapshot
	// build's) never share one, and a hit never restores a file under a name the plan does not
	// declare.
	for _, o := range pa.Outputs {
		kb.InputToken(outputDeclRole, o.Name, outputDeclToken(o))
	}
	spec, err := kb.Build()
	if err != nil {
		return nil, fmt.Errorf("%s: key: %w", pa.ID, err)
	}
	// A soft toolchain is not keyed, but the record names it, so a reader prefers the record its
	// own toolchain made (action.Want.Toolchains).
	spec.Toolchains = soft
	p.spec, p.stable = spec, spec
	return p, nil
}

// materializePackages fetches the action's packages and puts each where the plan names it among the
// inputs: of a role's paths the order decides (a processor path, a class path).
func (x *Executor) materializePackages(ctx context.Context, pa *PlannedAction, p *prepared) error {
	if len(p.pkgs) == 0 {
		return nil
	}
	if x.opts.Packages == nil {
		return fmt.Errorf("%s: takes packages, and no package fetcher is configured", pa.ID)
	}
	// A login the fetch needs and jkd's store lacks is the planning pack's to look up.
	ctx = WithPlan(WithJobEnv(WithPack(ctx, pa.Pack), environMap(x.jobEnv())), x.plan)
	inputs, rest := make([]protocol.MaterialInput, 0, len(p.inputs)+len(p.pkgs)), 0
	for _, pi := range p.pkgs {
		path, err := x.opts.Packages.Fetch(ctx, pi.pkg, pi.file)
		if err != nil {
			return fmt.Errorf("%s: package %s: %w", pa.ID, pi.pkg.Package, err)
		}
		inputs = append(inputs, p.inputs[rest:pi.at]...)
		inputs, rest = append(inputs, protocol.MaterialInput{Role: pi.role, Path: path, Name: pi.name, Digest: pi.file.Digest}), pi.at
	}
	x.mu.Lock()
	p.inputs, p.pkgs = append(inputs, p.inputs[rest:]...), nil
	x.mu.Unlock()
	return nil
}

func platformString(t protocol.Platform) string {
	s := action.Platform(t.OS, t.Arch)
	if t.Variant != "" {
		s += "-" + t.Variant
	}
	if t.Libc != "" {
		s += "-" + t.Libc
	}
	return s
}

// stepEvents turns worker events and process output into client events of one step.
type stepEvents struct {
	sink EventSink
	// secrets are masked in what a worker says as it comes in; a process's lines are masked as they are
	// read (proc.Spec.Secrets).
	secrets *secrets.Set
	step    *sched.Step
	ref     protocol.StepRef
	mu      sync.Mutex
	errors  []string
	tail    []string
	// problems turn output lines into diagnostics (protocol.Exec.Problems), relative files
	// against problemDir.
	problems   []problemMatcher
	problemDir string
	chatter    []*regexp.Regexp // protocol.Exec.Chatter's
	seen       map[string]bool  // problems already made: a tool that repeats one in its summary makes one
	// kept are the run's kept report outputs, which a line may say the tool found current.
	kept *keptReports
}

// problemMatcher is a compiled protocol.ProblemPattern.
type problemMatcher struct {
	re *regexp.Regexp
	p  protocol.ProblemPattern
}

// compileProblems compiles an exec's problem patterns; validation refused a bad one already.
func compileProblems(ps []protocol.ProblemPattern) []problemMatcher {
	var out []problemMatcher
	for _, p := range ps {
		if re, err := regexp.Compile(p.Regexp); err == nil {
			out = append(out, problemMatcher{re: re, p: p})
		}
	}
	return out
}

// problem is the diagnostic the first matching pattern makes of line, or nil.
func (s *stepEvents) problem(line string) *protocol.Diagnostic {
	for _, m := range s.problems {
		g := m.re.FindStringSubmatch(line)
		if g == nil {
			continue
		}
		group := func(name string) string {
			if i := m.re.SubexpIndex(name); i > 0 {
				return strings.TrimSpace(g[i])
			}
			return ""
		}
		d := &protocol.Diagnostic{Severity: m.p.Severity, Code: m.p.Code, Message: cmp.Or(m.p.Message, group("message"))}
		if d.Severity == "" {
			d.Severity = protocol.SeverityError
		}
		if d.Message == "" {
			d.Message = strings.TrimSpace(line)
		}
		if f := problemFile(group("file")); f != "" {
			if !filepath.IsAbs(f) && s.problemDir != "" {
				f = filepath.Join(s.problemDir, filepath.FromSlash(f))
			}
			loc := &protocol.Location{File: f}
			loc.Line, _ = strconv.Atoi(group("line"))
			loc.Col, _ = strconv.Atoi(group("col"))
			d.Location = loc
		}
		return d
	}
	return nil
}

// problemFile is a file as a tool printed it, in the platform's spelling: a tool on Windows may
// print C:/x/A.java or, from a file URI's path, /C:/x/A.java (javac through Maven does); the
// drive's leading slash is dropped and the separators are the platform's.
func problemFile(f string) string {
	if len(f) > 3 && f[0] == '/' && filepath.VolumeName(f[1:]) != "" {
		f = f[1:]
	}
	return filepath.FromSlash(f)
}

func (s *stepEvents) worker(ev protocol.WorkerEvent) {
	switch ev.Type {
	case protocol.WevProgress:
	case protocol.WevOutput: // a test may print a million lines: not by way of JSON
		if ev.Line != nil {
			line := s.secrets.String(*ev.Line)
			ev.Line = &line
		}
	default:
		masked, err := secrets.Masked(s.secrets, ev)
		if err != nil {
			masked = protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &protocol.Diagnostic{
				Severity: protocol.SeverityWarning, Message: "a " + string(ev.Type) + " event could not be masked and is left out: " + err.Error()}}
		}
		ev = masked
	}
	switch ev.Type {
	case protocol.WevProgress:
		var done int64
		if ev.Done != nil {
			done = *ev.Done
		}
		s.step.Progress(done, ev.Total)
	case protocol.WevLabel:
		s.sink.Event(&protocol.StepLabel{StepRef: s.ref, Text: ev.Text})
	case protocol.WevOutput:
		line := ""
		if ev.Line != nil {
			line = *ev.Line
		}
		s.output(ev.Stream, line)
	case protocol.WevDiagnostic:
		if ev.Diagnostic != nil {
			if ev.Diagnostic.Severity == protocol.SeverityError {
				s.mu.Lock()
				s.errors = append(s.errors, ev.Diagnostic.Message)
				s.mu.Unlock()
			}
			s.sink.Event(&protocol.DiagnosticEvent{Member: s.ref.Member, Step: s.ref.Step, Diagnostic: *ev.Diagnostic})
		}
	case protocol.WevTestCase:
		if ev.Case != nil {
			s.sink.Event(&protocol.TestCase{StepRef: s.ref, Result: *ev.Case})
		}
	case protocol.WevTestContainer:
		if ev.Container != nil {
			s.sink.Event(&protocol.TestContainer{StepRef: s.ref, Result: *ev.Container})
		}
	}
}

// output takes a line the action wrote, masked.
func (s *stepEvents) output(stream, line string) {
	s.remember(line)
	s.kept.line(line)
	s.sink.Event(&protocol.Output{Member: s.ref.Member, Step: s.ref.Step, Stream: stream, Line: line})
	if d := s.problem(line); d != nil {
		k := string(d.Severity) + "\x00" + d.Message
		if d.Location != nil {
			k += fmt.Sprintf("\x00%s:%d:%d", d.Location.File, d.Location.Line, d.Location.Col)
		}
		s.mu.Lock()
		dup := s.seen[k]
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		s.seen[k] = true
		if !dup && d.Severity == protocol.SeverityError {
			s.errors = append(s.errors, d.Message)
		}
		s.mu.Unlock()
		if dup {
			return
		}
		s.sink.Event(&protocol.DiagnosticEvent{Member: s.ref.Member, Step: s.ref.Step, Diagnostic: *d})
	}
}

// tailKept is how many of an action's last lines are kept, for why to find the reason in: a test
// runner's failure is as long as its stack. whyLines is how many of them why gives.
const (
	tailKept = 200
	whyLines = 5
)

// remember keeps line among the last the action wrote, for why. A line captured to a report
// is kept too (it is not sent as output): when the command fails before writing anything its
// reports parse, such as a tool that does not start, what it said is the only reason there is.
func (s *stepEvents) remember(line string) {
	s.mu.Lock()
	if s.tail = append(s.tail, line); len(s.tail) > tailKept {
		s.tail = s.tail[1:]
	}
	s.mu.Unlock()
}

// lines are the last lines the action wrote.
func (s *stepEvents) lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tail[max(0, len(s.tail)-whyLines):])
}

// forget drops what a run that is run again wrote, so the next run's failure is its own.
func (s *stepEvents) forget() {
	s.mu.Lock()
	s.tail, s.errors = nil, nil
	s.mu.Unlock()
}

// why is the action's failure as one line: its first error diagnostic, else its last output.
func (s *stepEvents) why() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.errors) > 0 {
		return s.errors[0]
	}
	if len(s.tail) > 0 {
		return "last output: " + strings.Join(s.reason(), " | ")
	}
	return ""
}

// namesError is a line that says what went wrong as most tools do: "error TS2322: …",
// "AssertionError [ERR_ASSERTION]: …", "error: …".
var namesError = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?:\b(?i:error)|[a-z]Error)\b[^:]{0,40}:\s*\S`)
})

// reason is the lines of the tail that say why the action failed: those from the last that names an
// error, else the last ones; of what the command itself wrote (protocol.Exec.Chatter), unless that
// is nothing.
func (s *stepEvents) reason() []string {
	all := make([]string, len(s.tail))
	for i, l := range s.tail {
		all[i] = strings.TrimRight(term.StripANSI(l), " \t\r")
	}
	own := slices.DeleteFunc(slices.Clone(all), func(l string) bool {
		l = strings.TrimSpace(l)
		return l == "" || slices.ContainsFunc(s.chatter, func(re *regexp.Regexp) bool { return re.MatchString(l) })
	})
	if len(own) == 0 {
		own = all
	}
	from := max(0, len(own)-whyLines)
	for i := len(own) - 1; i >= 0; i-- {
		if namesError().MatchString(own[i]) {
			from = i
			break
		}
	}
	return own[from:min(len(own), from+whyLines)]
}

func holdFor(step *sched.Step) func(proc.Wait) {
	return func(w proc.Wait) {
		if w.Reason == proc.HoldNone {
			step.Hold(sched.Hold{})
			return
		}
		r := sched.HoldMemory
		if w.Reason == proc.HoldSlot {
			r = sched.HoldSlots
		}
		step.Hold(sched.Hold{Reason: r, Detail: w.Line})
	}
}

// runWorker runs pa on a worker of its pool. An execution whose worker died of memory (its pool's
// outOfMemory) runs again on a worker of twice that worker's size, at most MemoryRetries times
// and never past memoryLimit, each retry a warning on the step; the larger size is remembered
// for the pool's next workers (learn.go). A pool the pack's host serves runs in the host process:
// the host died, and it is the host that starts again on twice its size. An execution whose
// worker's host restarted before the execution reached it (WorkerError.Stale) runs again on a
// worker of the new host, at most staleRetries times. One whose worker died otherwise (a crash,
// a kill jkd did not send) runs again once on a fresh worker, a warning on the step: the worker
// keeps nothing jkd cannot rebuild, and the death may be another execution's (a shared worker);
// a second death is the step's error.
func (x *Executor) runWorker(ctx context.Context, pa *PlannedAction, p *prepared, mats []protocol.MaterialOutput, outs map[string]OutputInfo, step *sched.Step, ev *stepEvents) ([]protocol.ProducedOutput, error) {
	var tried []int64
	var key string
	stale := 0
	var died *WorkerError // the death already run again on a fresh worker
	for {
		// A worker's file reports in jk:jsonl are read as it writes them (the Java pack's test
		// action writes each class that passed as it ends), so its results reach the client, the
		// journal and the ledger while it runs and not all after it.
		p.tail = tailReports(pa, outs, ev.worker)
		out, launch, err := x.runOnWorker(ctx, pa, p, mats, step, ev)
		p.tail.finish()
		if err != nil && ctx.Err() == nil {
			// What it reported of whole containers is final: a run again leaves them out, as it
			// leaves out what passed under this key before, so none is reported twice.
			p.settled = mergeSorted(p.settled, p.tail.containers())
		}
		var we *WorkerError
		if err != nil && ctx.Err() == nil && errors.As(err, &we) && we.Stale && stale < staleRetries {
			// Its worker's host restarted between the lease and the execution: nothing ran, so
			// it runs on a worker of the new host.
			stale++
			x.m.logf("%s: %v; running it again on a fresh worker", pa.ID, err)
			continue
		}
		if err != nil && ctx.Err() == nil && errors.As(err, &we) && we.Ran != nil {
			// It ran out of a limit apart from its ceiling: twice the ceiling does not cure it.
			who := we.Worker
			if we.Process != "" {
				who = we.Process
			}
			_, line, lerr := limitRetry(who, pa.ID, we.Ran, we.LimitSize, we.Key, &x.m.cfg.Hosts.raised)
			if lerr != nil {
				return nil, fmt.Errorf("%s: %w", pa.ID, lerr)
			}
			x.m.logf("%s", line)
			x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityInfo, Code: CodeMemoryRetry, Message: line}})
			ev.forget()
			if err := x.clearOutputs(pa); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil && ctx.Err() == nil && errors.As(err, &we) && !we.OutOfMemory && !we.Stale && !we.AtCap && launch != nil {
			if died != nil {
				return out, fmt.Errorf("%w (and %s before, run again on a fresh worker)", err, died.How)
			}
			died = we
			line := fmt.Sprintf("%s %s while running %s; ran it again on a fresh worker", we.Worker, we.How, pa.ID)
			if we.Process != "" {
				line = fmt.Sprintf("%s (serving %s) %s while running %s; ran it again on a fresh one", we.Process, we.Worker, we.How, pa.ID)
			}
			x.m.logf("%s", line)
			x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityWarning, Code: CodeWorkerReplay, Message: line}})
			ev.forget()
			if err := x.clearOutputs(pa); err != nil {
				return nil, err
			}
			continue
		}
		if err == nil && len(tried) > 0 && key != "" {
			// The ceiling that sufficed: the pool's next workers (or the host) start there, in
			// later runs too.
			x.m.rememberProcess(key, journal.MemorySample{Ceiling: x.m.cfg.Hosts.raised.get(key), Raised: true})
		}
		if err == nil || ctx.Err() != nil || !errors.As(err, &we) || !we.OutOfMemory || launch == nil {
			return out, err
		}
		key = we.Key
		if key == "" {
			key = workerMemoryKey(pa.Pack, processOf(launch))
		}
		who := we.Worker
		if we.Process != "" {
			who = we.Process
		}
		tried = append(tried, we.Ceiling)
		limit := we.Limit
		if limit <= 0 {
			limit = x.m.memoryLimit(pa.Pack, launch)
		}
		next, ok := nextCeiling(we.Ceiling, limit, len(tried)-1)
		if !ok {
			return nil, fmt.Errorf("%s: %s", pa.ID, spentLine(who, pa.ID, tried, limit))
		}
		x.m.cfg.Hosts.raised.raise(key, next)
		line := retryLine(who, pa.ID, we.Ceiling, next, len(tried))
		x.m.logf("%s", line)
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityInfo, Code: CodeMemoryRetry, Message: line}})
		ev.forget()
		if err := x.clearOutputs(pa); err != nil {
			return nil, err
		}
	}
}

// staleRetries bounds how often an execution runs again because its worker's host restarted
// before the execution reached it (WorkerError.Stale).
const staleRetries = 3

// afterWorkerLease, set by tests, runs once an execution holds its worker.
var afterWorkerLease func(*worker)

// makeRoom makes the directory output o of pa, at abs, is written in: the output itself when it is one.
// A directory of reports in jk's tree is its owner's alone, as a tool writes them before they are masked.
func makeRoom(pa *PlannedAction, o protocol.OutputDecl, abs string) error {
	if o.Kind != "dir" {
		return os.MkdirAll(filepath.Dir(abs), 0o755)
	}
	if o.Base != "" && o.Base != protocol.BaseOut || !slices.ContainsFunc(pa.Reports, func(r protocol.Report) bool { return r.Output == o.Name }) {
		return os.MkdirAll(abs, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	return os.MkdirAll(abs, 0o700)
}

// clearOutputs empties pa's outputs before a run, as Run does, but a store-digest or marked one,
// which the tool that owns it updates in place.
func (x *Executor) clearOutputs(pa *PlannedAction) error {
	for _, o := range pa.Outputs {
		abs := pa.outputPath(o)
		if err := x.m.judgeOutput(pa, o); err != nil {
			return err
		}
		if !inPlace(o) {
			_ = os.RemoveAll(abs) // a kept report too: a run that is run again must not find its own
		}
		if err := makeRoom(pa, o, abs); err != nil {
			return err
		}
		x.layPrevious(context.Background(), pa, o, abs)
	}
	return nil
}

// runOnWorker is one run of pa on a worker; it returns the pool's launch once it is known.
func (x *Executor) runOnWorker(ctx context.Context, pa *PlannedAction, p *prepared, mats []protocol.MaterialOutput, step *sched.Step, ev *stepEvents) (_ []protocol.ProducedOutput, launch *protocol.WorkerLaunch, _ error) {
	h, err := x.m.Host(pa.Pack)
	if err != nil {
		return nil, launch, err
	}
	desc, err := h.descriptor(ctx)
	if err != nil {
		return nil, launch, err
	}
	for i := range desc.Workers {
		if desc.Workers[i].Pool == pa.Run.Worker.Pool {
			launch = &desc.Workers[i]
		}
	}
	if launch == nil {
		return nil, launch, fmt.Errorf("%s: pack %s has no worker pool %s", pa.ID, pa.Pack, pa.Run.Worker.Pool)
	}
	home := ""
	if launch.Toolchain != "" && (h.inproc == nil || h.inproc.Workers[launch.Pool] == nil) {
		if home, err = x.m.workerToolchain(x.withJobEnv(ctx), launch, pa.Toolchain); err != nil {
			return nil, launch, fmt.Errorf("%s: %w", pa.ID, err)
		}
	}
	size := launch.Memory.DefaultBytes
	if pa.Cost != nil && pa.Cost.MemoryBytes > size {
		size = pa.Cost.MemoryBytes
	}
	if launch.Memory.MaxBytes > 0 && size > launch.Memory.MaxBytes {
		size = launch.Memory.MaxBytes
	}
	if size < launch.Memory.MinBytes {
		size = launch.Memory.MinBytes
	}
	process := launch.Pool
	if launch.Process != "" {
		process = launch.Process
	}
	x.mu.Lock()
	x.process[pa.Pack+"/"+pa.Run.Worker.Pool] = h.name + "/" + process
	x.mu.Unlock()
	var estimate int64
	if pa.Cost != nil {
		estimate = pa.Cost.ReserveBytes
	}
	lease, err := x.m.workerFor(ctx, h, *launch, home, size, estimate, holdFor(step))
	if err != nil {
		return nil, launch, fmt.Errorf("%s: %w", pa.ID, err)
	}
	w := lease.Worker()
	unpin, err := w.pinHost(ctx, pa.ID)
	if err != nil {
		w.kill()
		lease.Done(false)
		return nil, launch, err
	}
	defer unpin()
	if afterWorkerLease != nil {
		afterWorkerLease(w)
	}
	var childKey string
	var childCeiling, childScale, childDemandBytes int64
	var childRaised bool
	var childGrant *proc.Grant
	var childNarrow int64
	if pa.Cost != nil && pa.Cost.ChildBytes > 0 && x.m.cfg.Leases != nil {
		// The processes the execution starts: leased apart from the worker, charged out of its
		// tree. The ceiling is what the action declared, or what an earlier run's retries raised
		// it to; the reservation what they last held (learn.go), else what the action expects
		// them to hold (cost.childReserveBytes), else the ceiling.
		childKey = childMemoryKey(pa.Pack, pa.Run.Worker.Pool, pa.ID)
		childScale = pa.Cost.Scale
		samples := x.m.recall(childKey)
		childCeiling, childRaised = x.m.ceilingFor(childKey, pa.Cost.ChildBytes, samples)
		// What one of them needed last time, grown with this run's size (learn.go): the worker
		// sizes them by it, with its own headroom, instead of its first guess.
		childDemandBytes = childDemand(samples, pa.Cost.ChildSize, basisDigest(pa.Cost.ChildBasis))
		if c := x.m.cfg.Leases.CapacityBytes(); c > 0 && childCeiling > c {
			childCeiling = max(pa.Cost.ChildBytes, c)
		}
		reserved := reservation(childReserve(pa.Cost, childCeiling), childCeiling, 0, samples, childScale)
		// A wait for memory is memory wanted: the worker gives back what it keeps warm meanwhile.
		var waited atomic.Bool
		hold := holdFor(step)
		onWait := func(wt proc.Wait) {
			if wt.Reason == proc.HoldMemory && waited.CompareAndSwap(false, true) {
				go x.m.giveBack(context.WithoutCancel(ctx), w, pa.ID+" waits for memory for the processes it starts", 0)
			}
			hold(wt)
		}
		cg, err := x.m.cfg.Leases.Acquire(ctx, proc.Demand{
			Bytes: reserved, Ceiling: childCeiling, Owner: pa.ID + " (the processes it starts)", Parent: w.tree, OnWait: onWait,
		})
		if err != nil {
			lease.Done(true)
			return nil, launch, fmt.Errorf("%s: memory lease: %w", pa.ID, err)
		}
		defer cg.Release()
		childGrant = cg
		if childScale > 1 && cg.Bytes() < reserved {
			// Less than they were expected to hold: reserved for fewer of the action's units
			// (cost.scale: a suite's test JVMs), which a worker that can starts at once.
			childNarrow = max(1, int64(float64(childScale)*float64(cg.Bytes())/float64(reserved)))
		}
		if cg.Clamped() {
			// More than the budget leaves beside the worker's own lease: the processes get the
			// room there is, and their own ladder (worker/lease, a retry) climbs from it.
			narrower := ""
			if childNarrow > 0 && childNarrow < childScale {
				narrower = fmt.Sprintf(", for %d of its %d at once", childNarrow, childScale)
			}
			x.m.logf("%s: %s reserved under %s for the processes it starts is more than the budget leaves beside its worker; leased %s reserved under %s%s",
				pa.ID, proc.FormatBytes(reserved), proc.FormatBytes(childCeiling), proc.FormatBytes(cg.Bytes()), proc.FormatBytes(cg.Ceiling()), narrower)
			childCeiling = cg.Ceiling()
		} else {
			x.m.logf("%s: leased %s for the processes it starts, %s reserved", pa.ID, proc.FormatBytes(childCeiling), proc.FormatBytes(cg.Bytes()))
		}
		if why := childrenPressed(x.m.cfg.Leases, cg, waited.Load()); why != "" {
			// Before they start, so they start beside what the worker keeps, not its warm extras.
			x.m.giveBack(ctx, w, pa.ID+" starts processes "+why, 0)
		}
	}
	grow, releaseGrown, grown := x.grower(pa, w, childGrant, step)
	defer releaseGrown()
	stateDir, err := x.stateDir(pa)
	if err != nil {
		lease.Done(true)
		return nil, launch, err
	}
	params := protocol.ExecuteParams{
		Action: pa.ID, Kind: pa.Kind, Member: pa.Member, Spec: pa.Run.Worker.Spec,
		Inputs: p.inputs, Outputs: mats, Cwd: pa.Dir, StateDir: stateDir, Env: p.env, Unset: p.unset, Activate: p.activate, Offline: x.m.cfg.Offline || x.opts.Offline,
	}
	if pa.JobEnv {
		params.JobEnv = environMap(x.processEnv(pa))
	}
	params.Settled = p.settled
	params.ChildBytes = childCeiling
	params.ChildDemandBytes = childDemandBytes
	if childNarrow > 0 && childNarrow < childScale {
		params.Scale = childNarrow
	}
	keepAfter := func(res protocol.ExecuteResult) bool {
		return res.Status != "cancelled" && !res.Retire && launch.Reuse == "warm"
	}
	var res protocol.ExecuteResult
	// The pool's declared concurrency, not the slots this worker was offered: a worker built to
	// run several executions at once is offered one when memory is short, and is no less shared.
	if launch.Concurrency > 1 {
		res, err = x.executeShared(ctx, w, lease, params, ev, launch.Reuse == "warm", grow, x.loginGranter(pa))
	} else {
		res, err = w.execute(ctx, params, ev.worker, grow, x.loginGranter(pa), x.callJob())
		if err != nil {
			w.kill()
			lease.Done(false)
		} else {
			lease.Done(keepAfter(res))
		}
	}
	if err != nil {
		return nil, launch, err
	}
	if childKey != "" && res.Status != "cancelled" {
		// What the processes held, and the ceiling that sufficed when the execution's own ladder
		// asked for more (worker/lease), or climbed within what it already held and says what it
		// would need leased to start there (childCeilingBytes): the next run starts there.
		ceiling := max(childCeiling+grown(), res.ChildCeilingBytes)
		if res.ChildPeakBytes > 0 || ceiling > childCeiling || childRaised || res.ChildDemandBytes > 0 {
			x.m.remember(childKey, journal.MemorySample{Peak: res.ChildPeakBytes, Ceiling: ceiling, Scale: childScale,
				Raised: ceiling > pa.Cost.ChildBytes, Demand: res.ChildDemandBytes, Size: pa.Cost.ChildSize,
				Basis: basisDigest(pa.Cost.ChildBasis)})
		}
	}
	p.uncacheable = res.Uncacheable
	p.reads = res.Reads
	for _, c := range res.LeftOut {
		if slices.Contains(p.settled, c) && !slices.Contains(p.leftOut, c) {
			p.leftOut = append(p.leftOut, c)
		}
	}
	switch res.Status {
	case "succeeded":
		return res.Outputs, launch, nil
	case "cancelled":
		if ctx.Err() != nil {
			return nil, launch, ctx.Err()
		}
		return nil, launch, fmt.Errorf("%s: the worker cancelled it", pa.ID)
	default:
		msg := pa.ID + " failed"
		if res.ExitCode != nil {
			msg += " (exit " + strconv.Itoa(*res.ExitCode) + ")"
		}
		if why := ev.why(); why != "" {
			msg += ": " + why
		}
		return nil, launch, errors.New(msg)
	}
}

// executeShared runs one execution on a worker of a pool that runs several at once
// (WorkerLaunch.Concurrency above 1, however many slots this worker was offered), and gives the
// slot back. A cancelled execution never takes the worker down: the step sends $/cancel and ends
// at once, and the worker stays warm for its other executions and the next (it answers the
// cancelled one, or finishes it, on its own time; a pack whose executions share state across a
// cancel guards it in the worker). Only a worker that went away is killed.
func (x *Executor) executeShared(ctx context.Context, w *worker, lease *proc.Lease[*worker], params protocol.ExecuteParams, ev *stepEvents, warm bool, grow leaseGrower, logins loginGranter) (protocol.ExecuteResult, error) {
	res, err := w.execute(ctx, params, ev.worker, grow, logins, x.callJob())
	var we *WorkerError
	switch {
	case errors.As(err, &we):
		w.kill()
		lease.Done(false)
	case err != nil:
		lease.Done(warm && w.Alive())
	default:
		lease.Done(warm && !res.Retire)
	}
	return res, err
}

// childrenPressed says why the processes an execution starts, leased as g, are short of memory:
// their lease waited for memory, was clamped to what the budget leaves, or was granted past the
// budget on the machine's free memory, or what the ledger charges would pass the budget were they
// to grow to their ceiling. "" when the budget is roomy for them: then the worker keeps what it
// keeps warm, and the edits that follow keep their speed.
func childrenPressed(l *proc.Leases, g *proc.Grant, waited bool) string {
	switch {
	case waited:
		return "after waiting for memory"
	case g.Clamped():
		return "with less than they were expected to hold"
	case g.Overbooked():
		return "past the budget"
	}
	s := l.Snapshot()
	if s.Budget > 0 && s.Charged+max(0, g.Ceiling()-g.Bytes()) > s.Budget {
		return fmt.Sprintf("that would pass the budget at their ceiling (%s charged of %s, %s more at their ceiling)",
			proc.FormatBytes(s.Charged), proc.FormatBytes(s.Budget), proc.FormatBytes(max(0, g.Ceiling()-g.Bytes())))
	}
	return ""
}

// growWait bounds how long a worker/lease waits for room before it is refused: the execution
// asking holds its other leases meanwhile.
var growWait = 2 * time.Minute

// grower answers worker/lease for one execution of pa on w: each grant is a lease under the
// worker's, charged and waited for like the processes the action declared (cost.childBytes,
// children: nil when it declared none), and held until release, which the caller defers to the
// execution's end. It never waits for the room the execution's own leases hold (children and the
// grants before it): they go only once it is answered, so a demand they leave too little room for
// is clamped to what they leave and granted, with a line saying so. A demand past the whole
// budget, or one that waits longer than growWait for room others hold, is refused; without a
// ledger every one is granted.
func (x *Executor) grower(pa *PlannedAction, w *worker, children *proc.Grant, step *sched.Step) (leaseGrower, func(), func() int64) {
	var mu sync.Mutex
	var held []*proc.Grant
	var total int64
	grow := func(ctx context.Context, p protocol.WorkerLeaseParams) protocol.WorkerLeaseResult {
		l := x.m.cfg.Leases
		if l == nil {
			return protocol.WorkerLeaseResult{Granted: true}
		}
		if p.Bytes < 1 {
			return protocol.WorkerLeaseResult{Refused: "asked for no bytes"}
		}
		if c := l.CapacityBytes(); p.Bytes > c {
			return protocol.WorkerLeaseResult{Refused: fmt.Sprintf("%s is more than the whole budget (%s)", proc.FormatBytes(p.Bytes), proc.FormatBytes(c))}
		}
		why := p.Why
		if why == "" {
			why = "more for the processes it starts"
		}
		wctx, cancel := context.WithTimeout(ctx, growWait)
		defer cancel()
		mu.Lock()
		holding := append([]*proc.Grant{children}, held...)
		mu.Unlock()
		g, err := l.Acquire(wctx, proc.Demand{Bytes: p.Bytes, Owner: pa.ID + " (" + why + ")", Parent: w.tree, Holding: holding, OnWait: holdFor(step)})
		if err != nil {
			return protocol.WorkerLeaseResult{Refused: err.Error()}
		}
		got := g.Bytes()
		mu.Lock()
		held = append(held, g)
		total += got
		mu.Unlock()
		if g.Clamped() {
			x.m.logf("%s: %s more is more than the budget leaves beside its worker and its own leases; leased %s: %s", pa.ID, proc.FormatBytes(p.Bytes), proc.FormatBytes(got), why)
		} else {
			x.m.logf("%s: leased %s more: %s", pa.ID, proc.FormatBytes(got), why)
		}
		return protocol.WorkerLeaseResult{Granted: true}
	}
	release := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, g := range held {
			g.Release()
		}
		held = nil
	}
	grown := func() int64 {
		mu.Lock()
		defer mu.Unlock()
		return total
	}
	return grow, release, grown
}

// runExec runs pa's process. Its ceiling (${memoryBytes}) is what the action declared, or what an
// earlier run's retries raised it to; its reservation what it last held (learn.go). A process
// that died the way the action's outOfMemory says runs again with twice the memory, at most
// MemoryRetries times, each retry a warning on the step. One killed while within its own memory
// (the machine's ran out, or somebody killed it) runs again once, at the same size.
func (x *Executor) runExec(ctx context.Context, pa *PlannedAction, p *prepared, outs map[string]OutputInfo, step *sched.Step, ev *stepEvents) error {
	e := pa.Run.Exec
	declared := e.MemoryBytes
	if declared <= 0 {
		declared = proc.FlatLeaseBytes
	}
	key := execMemoryKey(pa)
	var scale int64
	if pa.Cost != nil {
		scale = pa.Cost.Scale
	}
	samples := x.m.recall(key)
	mem, raised := x.m.ceilingFor(key, declared, samples)
	limit := x.m.memoryLimit(pa.Pack, nil)
	if limit > 0 && mem > limit {
		mem = max(declared, limit)
	}
	var tried []int64
	killed := false
	for {
		exit, kill, peak, err := x.runExecOnce(ctx, pa, p, outs, step, ev, mem, reservation(mem, mem, 0, samples, scale))
		if peak > 0 || raised {
			x.m.remember(key, journal.MemorySample{Peak: peak, Ceiling: mem, Scale: scale, Raised: raised})
		}
		if err == nil || ctx.Err() != nil || exit == nil || exit.Success() {
			return err
		}
		d := readMemoryDeath(e.OutOfMemory, exit, kill, ev.lines())
		if d.limit != nil {
			// It ran out of a limit apart from its ceiling: twice the ceiling does not cure it.
			var size int64
			if _, s, ok := limitArg(withRaisedLimits(e.Argv, key, &x.m.raised), d.limit.Arg); ok {
				size = s
			}
			_, line, lerr := limitRetry(pa.ID, pa.ID, d.limit, size, key, &x.m.raised)
			if lerr != nil {
				return fmt.Errorf("%s: %w", pa.ID, lerr)
			}
			x.m.logf("%s", line)
			x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityInfo, Code: CodeMemoryRetry, Message: line}})
			ev.forget()
			if err := x.clearOutputs(pa); err != nil {
				return err
			}
			continue
		}
		if !d.ceiling && d.killed && !killed {
			killed = true
			line := fmt.Sprintf("%s %s; ran it again", pa.ID, kill)
			x.m.logf("%s", line)
			x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
				Severity: protocol.SeverityWarning, Code: CodeWorkerReplay, Message: line}})
			ev.forget()
			if err := x.clearOutputs(pa); err != nil {
				return err
			}
			continue
		}
		if !d.ceiling {
			return err
		}
		tried = append(tried, mem)
		next, ok := nextCeiling(mem, limit, len(tried)-1)
		if !ok {
			return fmt.Errorf("%s: %s", pa.ID, spentLine(pa.ID, pa.ID, tried, limit))
		}
		line := retryLine(pa.ID, pa.ID, mem, next, len(tried))
		x.m.logf("%s", line)
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityInfo, Code: CodeMemoryRetry, Message: line}})
		x.m.raised.raise(key, next)
		mem, raised, samples = next, true, nil
		ev.forget()
		if err := x.clearOutputs(pa); err != nil {
			return err
		}
	}
}

// execMemoryKey is the memory key of pa's exec process.
func execMemoryKey(pa *PlannedAction) string { return pa.Pack + "/exec/" + pa.ID }

// runExecOnce is one run of pa's process at mem bytes (its ceiling), reserving reserved: how it
// ended (nil when it did not start) and who killed it, the most it held resident, and the step's error.
func (x *Executor) runExecOnce(ctx context.Context, pa *PlannedAction, p *prepared, outs map[string]OutputInfo, step *sched.Step, ev *stepEvents, mem, reserved int64) (*proc.Exit, proc.MemoryKill, int64, error) {
	e := pa.Run.Exec
	home := ""
	if strings.Contains(strings.Join(append(append([]string{}, e.Argv...), mapValues(e.Env)...), " "), "${toolchain}") {
		var err error
		if home, err = x.m.resolveToolchain(x.withJobEnv(ctx), pa.Toolchain); err != nil {
			return nil, proc.MemoryKill{}, 0, fmt.Errorf("%s: toolchain %s: %w", pa.ID, pa.Toolchain, err)
		}
	}
	packDir := ""
	if h, err := x.m.Host(pa.Pack); err == nil {
		packDir = h.dir()
	}
	stateDir, err := x.stateDir(pa)
	if err != nil {
		return nil, proc.MemoryKill{}, 0, err
	}
	times := ""
	if asksTestTimes(e) {
		if times, err = x.writeTestTimes(pa); err != nil {
			return nil, proc.MemoryKill{}, 0, err
		}
		defer os.Remove(times)
	}
	sub := func(s string) string {
		return execRef().ReplaceAllStringFunc(s, func(m string) string {
			g := execRef().FindStringSubmatch(m)
			if pv, ok := platformVar(x.m.cfg.Platform, g[1]); ok && g[2] == "" {
				return pv
			}
			switch g[1] {
			case "toolchain":
				return home
			case "pack":
				return packDir
			case "memoryBytes":
				return strconv.FormatInt(mem, 10)
			case "memoryMiB":
				return strconv.FormatInt(mem>>20, 10)
			case "testTimes":
				return times
			case "state":
				return stateDir
			case "output":
				return outs[g[2]].Path
			case "env":
				return p.env[g[2]]
			case "input":
				return strings.Join(p.inputPaths(g[2]), string(os.PathListSeparator))
			}
			return m
		})
	}
	var argv []string
	for _, a := range withRaisedLimits(e.Argv, execMemoryKey(pa), &x.m.raised) {
		if g := execRef().FindStringSubmatch(a); g != nil && g[0] == a && g[1] == "input" {
			argv = append(argv, p.inputPaths(g[2])...)
			continue
		}
		argv = append(argv, sub(a))
	}
	env := map[string]string{}
	for k, v := range e.Env {
		env[k] = sub(v)
	}
	for k, v := range p.env {
		if !strings.Contains(e.Env[k], "${env:"+k+"}") { // the pack placed it itself
			env[k] = v
		}
	}
	if p.fresh && pa.Tests != nil {
		for k, v := range pa.Tests.FreshEnv {
			env[k] = sub(v)
		}
	}
	dir := pa.Dir
	if e.Cwd != "" {
		dir = filepath.Join(pa.Dir, filepath.FromSlash(e.Cwd))
	}
	g, err := x.m.cfg.Leases.Acquire(ctx, proc.Demand{Bytes: reserved, Ceiling: mem, Slot: true, Owner: pa.ID, OnWait: holdFor(step)})
	if err != nil {
		if ctx.Err() != nil {
			return nil, proc.MemoryKill{}, 0, ctx.Err()
		}
		return nil, proc.MemoryKill{}, 0, fmt.Errorf("%s: memory lease: %w", pa.ID, err)
	}
	defer g.Release()
	ev.problems, ev.problemDir = compileProblems(e.Problems), dir
	for _, c := range e.Chatter {
		if re, err := regexp.Compile(c); err == nil { // validation refused a bad one already
			ev.chatter = append(ev.chatter, re)
		}
	}
	stdout := func(l string) { ev.output("stdout", l) }
	stderr := func(l string) { ev.output("stderr", l) }
	captures := map[string]*capture{}
	for _, c := range []struct {
		name string
		to   *func(string)
	}{{e.Stdout, &stdout}, {e.Stderr, &stderr}} {
		if c.name == "" {
			continue
		}
		cp := captures[c.name]
		if cp == nil {
			f, err := createReport(outs[c.name].Path)
			if err != nil {
				return nil, proc.MemoryKill{}, 0, fmt.Errorf("%s: %w", pa.ID, err)
			}
			cp = &capture{f: f}
			captures[c.name] = cp
		}
		*c.to = func(l string) { cp.line(l); ev.remember(l) }
	}
	p.tail = tailReports(pa, outs, ev.worker)
	var ended func()
	exit, err := proc.Run(ctx, proc.Spec{
		Argv: argv, Env: overlaid(applyActivation(withoutNames(x.processEnv(pa), p.envIn), p.activate), env, mem), Dir: dir, Label: pa.ID, MemoryBytes: mem,
		Stdout: stdout, Stderr: stderr, Secrets: x.opts.Secrets,
		OnStart: func(pid int) {
			g.Watch(pid)
			// The kernel's victim before jkd and the session, in the shared workers group: an exec
			// action's own memory is not sized, so it gets no cap of its own.
			x.m.cfg.Containment.Contain(pid, 0, pa.ID)
			if x.opts.OnProcess != nil {
				ended = x.opts.OnProcess(pid)
			}
		},
		OnExit: func(int) {
			if ended != nil {
				ended()
			}
		},
	})
	kill := x.m.killOf(exit)
	p.tail.finish()
	for _, c := range captures {
		if cerr := c.close(); cerr != nil && err == nil {
			err = cerr
		}
	}
	if ctx.Err() != nil {
		return exit, kill, g.Peak(), ctx.Err()
	}
	if err != nil {
		return exit, kill, g.Peak(), fmt.Errorf("%s: %w", pa.ID, err)
	}
	if !exit.Success() {
		return exit, kill, g.Peak(), &actionFailed{msg: pa.ID + " " + describeExit(exit, kill, nil), ev: ev}
	}
	return exit, kill, g.Peak(), nil
}

// loginGranter answers the worker/logins of pa's execution: for each registry asked that pa
// declared (Action.Logins, the same realm and URL), the login jkd holds for it (Config.Login, with
// the job's environment, the planning pack asked when jkd's store has none); only the word that
// one exists for a registry pa withholds; nothing for a registry pa did not declare. Nil when pa
// declared none, so the worker is refused outright.
func (x *Executor) loginGranter(pa *PlannedAction) loginGranter {
	if len(pa.Logins) == 0 || x.m.cfg.Login == nil {
		return nil
	}
	declared := slices.Clone(pa.Logins)
	return func(ctx context.Context, p protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error) {
		ctx = WithPlan(WithJobEnv(WithPack(ctx, pa.Pack), environMap(x.jobEnv())), x.plan)
		var out protocol.WorkerLoginsResult
		for _, want := range p.Logins {
			i := slices.IndexFunc(declared, func(d protocol.LoginRef) bool { return d.Realm == want.Realm && d.URL == want.URL })
			if i < 0 {
				return protocol.WorkerLoginsResult{}, fmt.Errorf("worker/logins: %s did not declare the registry %s (%s)", pa.ID, want.Realm, webreq.Redact(want.URL))
			}
			ref := declared[i]
			l, ok, _ := x.m.cfg.Login(ctx, ref.Realm, ref.URL) // jkd's log says why one was not used
			if !ok {
				continue
			}
			if ref.Withheld {
				l = protocol.RegistryLogin{Withheld: true}
			}
			l.Realm, l.URL = ref.Realm, ref.URL
			out.Logins = append(out.Logins, l)
		}
		return out, nil
	}
}

// callJob is the job an execution's registry requests are answered for (a publish's fetch/put).
func (x *Executor) callJob() callJob {
	return callJob{env: environMap(x.jobEnv()), by: x.m, plan: x.plan}
}

// jobEnv is the base environment of the job's exec actions.
func (x *Executor) jobEnv() []string {
	if x.opts.Env != nil {
		return x.opts.Env
	}
	return x.m.baseEnv()
}

// processEnv is the job's environment as pa's processes get it (an exec's, a worker execution's
// jobEnv): without jk's own secrets (internal/secrets; a test keeps the rest of the caller's
// environment), but a publishing secret pa names (Action.Secrets) when the job publishes. A
// variable the action takes as an env input (a manifest that forwards a credential by name) is put
// back with its keyed value by the caller.
func (x *Executor) processEnv(pa *PlannedAction) []string {
	var keep []string
	if x.opts.Publishing {
		for _, n := range pa.Secrets {
			if secrets.PublishOnly(n) {
				keep = append(keep, n)
			}
		}
	}
	return secrets.WithoutOwn(x.jobEnv(), keep)
}

// withoutNames is environ without the variables named (case-insensitively on Windows, where
// names are).
func withoutNames(environ, names []string) []string {
	if len(names) == 0 {
		return environ
	}
	drop := map[string]bool{}
	for _, n := range names {
		drop[envName(n)] = true
	}
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[envName(k)] {
			out = append(out, kv)
		}
	}
	return out
}

func envName(n string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(n)
	}
	return n
}

// capture writes a captured stream's lines, masked already (masked.go), to its declared output.
type capture struct {
	mu  sync.Mutex
	f   *os.File
	w   *bufio.Writer
	err error
}

func (c *capture) line(l string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.w == nil {
		c.w = bufio.NewWriterSize(c.f, 64<<10)
	}
	if c.err == nil {
		if _, c.err = c.w.WriteString(l); c.err == nil {
			c.err = c.w.WriteByte('\n')
		}
	}
}

func (c *capture) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.w != nil && c.err == nil {
		c.err = c.w.Flush()
	}
	if err := c.f.Close(); c.err == nil {
		c.err = err
	}
	return c.err
}

// actionFailed is a process that ended unsuccessfully. Its message names the action's first
// error diagnostic (from its output or its reports, which are collected after it ends), else its
// last output lines.
type actionFailed struct {
	msg string
	ev  *stepEvents
}

func (e *actionFailed) Error() string {
	if why := e.ev.why(); why != "" {
		return e.msg + ": " + why
	}
	return e.msg
}

// stateDir is pa's state directory for this run. A forced run (RunOptions.Force: jk's --force and
// --redo) redoes work from nothing, as the Java jk's --rebuild does: the first time it runs an
// action it removes the state a previous run left (an incremental compiler's analysis would
// otherwise find itself up to date and compile nothing).
func (x *Executor) stateDir(pa *PlannedAction) (string, error) {
	if x.opts.Force && pa.State {
		x.mu.Lock()
		first := !x.reset[pa.ID]
		x.reset[pa.ID] = true
		x.mu.Unlock()
		if first {
			dir, err := x.m.stateDirOf(pa.ID)
			if err != nil {
				return "", err
			}
			if dir != "" {
				if err := x.m.JudgePath(pa.ID+": state", dir, false); err != nil {
					return "", err
				}
				if err := os.RemoveAll(dir); err != nil {
					return "", fmt.Errorf("%s: resetting its state: %w", pa.ID, err)
				}
			}
		}
	}
	return x.m.stateDir(pa)
}

// stateDir is the persistent directory of an action that asks for state ("" otherwise), created on
// first use: <StateRoot>/<the action id made a file name>. It survives runs and cache hits; jkd
// never keys, stores or restores it.
func (m *Manager) stateDir(pa *PlannedAction) (string, error) {
	if !pa.State {
		return "", nil
	}
	if m.cfg.StateRoot == "" {
		return "", fmt.Errorf("%s: asks for state, and the manager has no state root", pa.ID)
	}
	dir := filepath.Join(m.cfg.StateRoot, stateName(pa.ID))
	if err := m.JudgePath(pa.ID+": state", dir, true); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("%s: state: %w", pa.ID, err)
	}
	return dir, nil
}

// stateDirOf is the state directory of action id as it is on disk, "" when there is none yet
// (the action never ran here, or the manager keeps no state).
func (m *Manager) stateDirOf(id string) (string, error) {
	if m.cfg.StateRoot == "" {
		return "", nil
	}
	dir := filepath.Join(m.cfg.StateRoot, stateName(id))
	fi, err := os.Stat(dir)
	switch {
	case err == nil && fi.IsDir():
		return dir, nil
	case err == nil || errors.Is(err, fs.ErrNotExist):
		return "", nil
	default:
		return "", fmt.Errorf("state of %s: %w", id, err)
	}
}

// stateName turns an action id into one portable path segment, distinct for distinct ids.
func stateName(id string) string {
	b := []byte(id)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			b[i] = '_'
		}
	}
	sum := sha256.Sum256([]byte(id))
	return string(b) + "-" + hex.EncodeToString(sum[:4])
}

// inputPaths are the paths of the inputs called name, or, when none is, of the role name
// (${input:...}), in the plan's order.
func (p *prepared) inputPaths(name string) []string {
	var named, ofRole []string
	for _, in := range p.inputs {
		if in.Name == name {
			named = append(named, in.Path)
		}
		if in.Role == name {
			ofRole = append(ofRole, in.Path)
		}
	}
	if named != nil {
		return named
	}
	return ofRole
}

// collectReports hands an action's declared reports to its pack (test/collect, once per format)
// and forwards the neutral results: test cases and containers, and diagnostics, after the action
// ends, success or failure. A kept report the tool found current and the run did not write
// replays from when the tool wrote it (keptFrom, by output name). Best effort: a pack that cannot
// read them is logged.
func (x *Executor) collectReports(ctx context.Context, pa *PlannedAction, outs map[string]OutputInfo, ev *stepEvents, keptFrom map[string]int64, tail *reportTail, failed bool) (uncacheable string, unread error) {
	return x.collectReportsAs(ctx, pa, outs, ev, func(name string) int64 { return keptFrom[name] }, tail, false, failed)
}

// collectReportsAs is collectReports with the time each report output's results are replayed
// from (0: this run's; on a cache hit, the record's creation); countsOnly (a replay for
// RunOptions.ReplayCounts) leaves out the cases that passed or were skipped; failed is how the run
// that wrote the reports ended. It returns the first
// reason a pack gave why the run must not be stored (CollectResult.Uncacheable), "" for none, and
// why a report could not be read, nil when all were.
func (x *Executor) collectReportsAs(ctx context.Context, pa *PlannedAction, outs map[string]OutputInfo, ev *stepEvents, replayedFrom func(output string) int64, tail *reportTail, countsOnly, failed bool) (uncacheable string, unread error) {
	if len(pa.Reports) == 0 {
		return "", nil
	}
	// One test/collect per format and replay time: a replay's results are stamped as such.
	type batch struct {
		format string
		from   int64
	}
	byFormat := map[batch][]string{}
	var formats []batch
	for _, r := range pa.Reports {
		o, ok := outs[r.Output]
		if !ok || o.Content == absent {
			continue
		}
		if _, err := os.Stat(o.Path); err != nil {
			continue
		}
		if r.Format == protocol.ReportGraph {
			continue // read by the graph service (GraphReports), not a test or diagnostic report
		}
		from := replayedFrom(r.Output)
		if r.Format == protocol.ReportJSONL {
			if !tail.followed(o.Path) {
				readJSONLReportAs(o.Path, from, ev.worker, countsOnly)
			}
			continue
		}
		b := batch{r.Format, from}
		if _, seen := byFormat[b]; !seen {
			formats = append(formats, b)
		}
		byFormat[b] = append(byFormat[b], o.Path)
	}
	if len(formats) == 0 {
		return
	}
	h, err := x.m.Host(pa.Pack)
	if err != nil {
		return "", err
	}
	for _, b := range formats {
		f, replayedFrom := b.format, b.from
		var r protocol.CollectResult
		if err := x.m.collectCall(ctx, h, protocol.CollectParams{Action: pa.ID, Member: pa.Member, Format: f, Reports: byFormat[b], Failed: failed}, &r); err != nil {
			x.m.logf("action %s: test/collect %s: %v", pa.ID, f, err)
			if uncacheable == "" {
				uncacheable = "its " + f + " report could not be read"
			}
			unread = cmp.Or(unread, err)
			continue
		}
		if r, err = secrets.Masked(x.opts.Secrets, r); err != nil { // a tool's own report is not masked
			x.m.logf("action %s: %s report: it could not be masked: %v", pa.ID, f, err)
			continue
		}
		if uncacheable == "" && r.Uncacheable != "" {
			uncacheable = r.Uncacheable
		}
		for _, d := range r.Diagnostics {
			if replayedFrom > 0 && d.ReplayedFrom == 0 {
				d.ReplayedFrom = replayedFrom
			}
			if d.Severity == protocol.SeverityError {
				ev.mu.Lock()
				ev.errors = append(ev.errors, d.Message)
				ev.mu.Unlock()
			}
			ev.sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: d})
		}
		for _, c := range r.Cases {
			if countsOnly && quietCase(c) {
				continue
			}
			if replayedFrom > 0 && c.ReplayedFrom == 0 {
				c.ReplayedFrom = replayedFrom
			}
			if c.Cut != nil && c.ReplayedFrom == 0 {
				x.cutCase(pa, &c)
			}
			ev.sink.Event(&protocol.TestCase{StepRef: ev.ref, Result: c})
		}
		for _, c := range r.Containers {
			if replayedFrom > 0 && c.ReplayedFrom == 0 {
				c.ReplayedFrom = replayedFrom
			}
			ev.sink.Event(&protocol.TestContainer{StepRef: ev.ref, Result: c})
		}
	}
	return uncacheable, unread
}

// workerIdentity is what the key of an exact worker action holds of the install its worker runs
// on: the pool's toolchain kind and the install's token (its home's path when the resolver cannot
// name it). A pool without a toolchain, or one hosted in process, gives "".
func (x *Executor) workerIdentity(ctx context.Context, pa *PlannedAction) (kind, token string, err error) {
	h, err := x.m.Host(pa.Pack)
	if err != nil {
		return "", "", err
	}
	desc, err := h.descriptor(ctx)
	if err != nil {
		return "", "", err
	}
	for i := range desc.Workers {
		launch := &desc.Workers[i]
		if launch.Pool != pa.Run.Worker.Pool || launch.Toolchain == "" || (h.inproc != nil && h.inproc.Workers[launch.Pool] != nil) {
			continue
		}
		home, err := x.m.workerToolchain(x.withJobEnv(ctx), launch, pa.Toolchain)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", pa.ID, err)
		}
		id, ok := x.m.cfg.Toolchains.(ToolchainIdentifier)
		if !ok {
			return launch.Toolchain, "home:" + home, nil
		}
		memo := launch.Toolchain + "\x00" + home
		x.mu.Lock()
		tok, seen := x.workerID[memo]
		x.mu.Unlock()
		if !seen {
			if tok, err = id.Identify(ctx, launch.Toolchain, home); err != nil {
				return "", "", fmt.Errorf("%s: worker toolchain at %s: %w", pa.ID, home, err)
			}
			x.mu.Lock()
			x.workerID[memo] = tok
			x.mu.Unlock()
		}
		return launch.Toolchain, tok, nil
	}
	return "", "", nil
}

// workerToolchain is the install a worker of launch runs on for an action naming toolchain: one
// satisfying the pool's own request when it has one (resolved as a host's is, hostHome: a job
// without an environment runs its workers where the last job with one did), else the action's
// toolchain when it is of the pool's kind, else any install of the kind.
func (m *Manager) workerToolchain(ctx context.Context, launch *protocol.WorkerLaunch, toolchain string) (string, error) {
	if launch.ToolchainRequest != "" {
		if _, ok := m.cfg.Toolchains.(HostToolchainResolver); ok {
			home, err := m.hostHome(ctx, launch.Toolchain, launch.ToolchainRequest)
			if err != nil {
				return "", fmt.Errorf("worker pool %s: toolchain %s %s: %w", launch.Pool, launch.Toolchain, launch.ToolchainRequest, err)
			}
			return home, nil
		}
	}
	token := launch.Toolchain
	if tc, err := action.ParseToolchain(toolchain); err == nil && tc.Kind == launch.Toolchain {
		token = toolchain
	}
	home, err := m.resolveToolchain(ctx, token)
	if err != nil {
		return "", fmt.Errorf("toolchain %s: %w", token, err)
	}
	return home, nil
}

// environMap is environ ("NAME=value") as a map; a name given twice keeps its last value.
func environMap(environ []string) map[string]string {
	out := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// childReserve is what to set aside for the processes an execution starts while nothing of them
// is remembered: what the action expects them to hold (cost.childReserveBytes), at most ceiling;
// else ceiling.
func childReserve(c *protocol.Cost, ceiling int64) int64 {
	if c != nil && c.ChildReserveBytes > 0 && c.ChildReserveBytes < ceiling {
		return c.ChildReserveBytes
	}
	return ceiling
}
