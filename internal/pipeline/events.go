package pipeline

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// run turns one job's scheduler and pack events into client-contract events, and keeps what the
// outcome needs. The scheduler's sink is called from one goroutine; pack events come from the
// runners' goroutines, so the shared state is under mu.
type run struct {
	p    *Pipeline
	job  *daemon.Job
	w    *workspace.Workspace
	emit func(protocol.JobEvent)
	x    *pack.Executor

	plan     *pack.Plan
	progress *sched.Progress
	prices   priceModel
	total    int64
	started  time.Time

	mu         sync.Mutex
	steps      map[string]stepRef // action id -> member and step name
	memberLeft map[string]int
	memberSeen map[string]time.Time
	memberBad  map[string]string // member -> failed / cancelled
	membersOut int
	errors     int
	unreadable map[string]bool // directories no step could list, each said once
	errorSteps map[string]bool // actions an error diagnostic was reported for
	// sourceErrs are the actions that reported an error located in a source file and attached to
	// no test: a compile error, which fails a test step as a build, not as failing tests.
	sourceErrs map[string]bool
	testFails  map[string]int // action -> failed test cases
	testCases  int
	left       suitesLeft
	testsRan   bool    // a test case ran (ranTest), here or in a replay from the cache
	skipped    *string // why the first skipped case was (skippedTest)
	hits, ran  int
	// checkKinds are the kinds of the check stage's steps that passed (checked).
	checkKinds map[string]bool
	lastProg   time.Time
}

type stepRef struct {
	member, step, kind, stage string
	test                      bool
}

func newRun(p *Pipeline, job *daemon.Job, w *workspace.Workspace, emit func(protocol.JobEvent)) *run {
	return &run{p: p, job: job, w: w, emit: emit, steps: map[string]stepRef{}, memberLeft: map[string]int{},
		memberSeen: map[string]time.Time{}, memberBad: map[string]string{}, errorSteps: map[string]bool{}, unreadable: map[string]bool{}, sourceErrs: map[string]bool{},
		testFails: map[string]int{}, started: time.Now()}
}

// start emits the plan and the first estimate.
func (r *run) start(plan *pack.Plan) {
	r.plan = plan
	r.progress = sched.NewProgress(plan.Graph, nil)
	r.prices = r.p.prices(r.w.Root)
	byMember := map[string][]protocol.PlanStep{}
	weights := map[string]int64{}
	ids := make([]string, 0, len(plan.Actions))
	for id := range plan.Actions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		a := plan.Actions[id]
		step := strings.TrimPrefix(id, a.Member+":")
		r.steps[id] = stepRef{member: a.Member, step: step, kind: a.Kind, stage: a.Stage, test: a.Tests != nil}
		byMember[a.Member] = append(byMember[a.Member], protocol.PlanStep{Step: step, Kind: a.Kind, Label: a.Label, Stage: a.Stage})
		w := int64(1)
		if a.Cost != nil && a.Cost.Weight > 0 {
			w = a.Cost.Weight
		}
		weights[a.Member] += w
		r.total += w
		r.memberLeft[a.Member]++
	}
	ev := &protocol.Plan{Weight: r.total}
	for _, id := range sortedMembers(plan) {
		pm := plan.Members[id]
		name := pm.Read.Name
		if m := r.w.Member(id); m != nil && m.Name != "" {
			name = m.Label()
		}
		if name == "" {
			name = id
		}
		ev.Members = append(ev.Members, protocol.PlanMember{Member: id, Name: name, Packs: []string{pm.Pack},
			Weight: weights[id], Steps: byMember[id]})
	}
	r.emit(ev)
	if left, ok := r.progress.Remaining(r.prices, r.p.cfg.Slots, time.Now()); ok {
		r.emit(&protocol.Eta{RemainingMs: left.Milliseconds()})
	}
}

func sortedMembers(plan *pack.Plan) []string {
	out := make([]string, 0, len(plan.Members))
	for id := range plan.Members {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// schedEvent translates the scheduler's events.
func (r *run) schedEvent(e sched.Event) {
	r.progress.Event(e)
	if e.Node == nil {
		return
	}
	r.mu.Lock()
	ref := r.steps[e.Node.ID]
	r.mu.Unlock()
	sr := protocol.StepRef{Member: ref.member, Step: ref.step}
	switch e.Kind {
	case sched.Held:
		w := &protocol.StepWaiting{StepRef: sr}
		if e.Hold.Reason != sched.HoldNone {
			r.memberStarted(ref.member)
			w.For = strings.TrimSpace(string(e.Hold.Reason) + ": " + e.Hold.Detail)
		}
		r.emit(w)
	case sched.Started:
		r.memberStarted(ref.member)
		r.emit(&protocol.StepStarted{StepRef: sr, Kind: ref.kind})
	case sched.Progressed:
		r.emit(&protocol.StepProgress{StepRef: sr, Done: e.Done, Total: e.Total})
	case sched.CacheHit:
		r.memberStarted(ref.member)
		r.mu.Lock()
		r.hits++
		r.checked(ref)
		r.mu.Unlock()
		fin := &protocol.StepFinished{StepRef: sr, Status: "cached", Key: r.x.Key(e.Node.ID), Phases: r.x.Phases(e.Node.ID),
			DurationMs: e.Elapsed.Milliseconds(), WaitMs: e.Waited.Milliseconds()}
		if took, ok := r.x.Restored(e.Node.ID); ok {
			// The scheduler counts a hit's whole check as waiting; laying the outputs down is this
			// step's work, and its wall, as a run's is.
			fin.Restored, fin.DurationMs, fin.WaitMs = true, took.Milliseconds(), 0
		}
		r.emit(fin)
		r.settled(ref.member, "")
	case sched.Finished:
		r.mu.Lock()
		r.ran++
		r.checked(ref)
		r.mu.Unlock()
		r.emit(&protocol.StepFinished{StepRef: sr, Status: "succeeded", Key: r.x.Key(e.Node.ID), Phases: r.x.Phases(e.Node.ID),
			DurationMs: e.Elapsed.Milliseconds(), WaitMs: e.Waited.Milliseconds(), PredictedMs: r.predicted(e.Node)})
		r.settled(ref.member, "")
	case sched.Failed:
		r.mu.Lock()
		r.ran++
		reported := r.errorSteps[e.Node.ID] || r.testFails[e.Node.ID] > 0
		// A directory nobody can list is one error, however many steps read it: the project's.
		var closed *pack.UnreadableDir
		if errors.As(e.Err, &closed) {
			ref.member, ref.step = "", ""
			reported = r.unreadable[closed.Dir]
			r.unreadable[closed.Dir] = true
		}
		r.mu.Unlock()
		msg := ""
		if e.Err != nil {
			msg = osfile.Plain(e.Err).Error()
		}
		if !reported && msg != "" {
			r.diagnostic(ref.member, ref.step, protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:step"})
		}
		r.emit(&protocol.StepFinished{StepRef: sr, Status: "failed", Key: r.x.Key(e.Node.ID), Phases: r.x.Phases(e.Node.ID),
			DurationMs: e.Elapsed.Milliseconds(), WaitMs: e.Waited.Milliseconds(), Label: firstLine(msg)})
		r.settled(sr.Member, "failed")
	case sched.Cancelled:
		r.memberStarted(ref.member)
		r.emit(&protocol.StepFinished{StepRef: sr, Status: "cancelled", DurationMs: e.Elapsed.Milliseconds(), Label: e.Cause, Phases: r.x.Phases(e.Node.ID)})
		r.settled(ref.member, "cancelled")
	case sched.Skipped:
		r.memberStarted(ref.member)
		r.emit(&protocol.StepFinished{StepRef: sr, Status: "skipped", Label: e.Cause})
		r.settled(ref.member, "skipped")
	default:
		return
	}
	r.reportProgress(e.Kind == sched.Progressed)
}

func (r *run) predicted(n *sched.Node) int64 {
	if d, ok := r.prices.known(n); ok {
		return d.Milliseconds()
	}
	return 0
}

func (r *run) memberStarted(member string) {
	r.mu.Lock()
	_, seen := r.memberSeen[member]
	if !seen {
		r.memberSeen[member] = time.Now()
	}
	r.mu.Unlock()
	if !seen {
		r.emit(&protocol.MemberStarted{Member: member})
	}
}

// settled counts one of a member's actions as ended; the last one finishes the member.
func (r *run) settled(member, bad string) {
	r.mu.Lock()
	switch {
	case bad == "failed":
		r.memberBad[member] = "failed"
	case bad == "cancelled" && r.memberBad[member] == "":
		r.memberBad[member] = "cancelled"
	case bad == "skipped" && r.memberBad[member] == "":
		r.memberBad[member] = "skipped"
	}
	r.memberLeft[member]--
	done := r.memberLeft[member] == 0
	status := r.memberBad[member]
	t0 := r.memberSeen[member]
	if done {
		r.membersOut++
	}
	r.mu.Unlock()
	if !done {
		return
	}
	if status == "" {
		status = "succeeded"
	}
	r.emit(&protocol.MemberFinished{Member: member, Status: status, DurationMs: time.Since(t0).Milliseconds()})
}

// reportProgress emits the job's progress: after every step that ends, and at most every 250 ms
// for progress within steps.
func (r *run) reportProgress(tick bool) {
	now := time.Now()
	r.mu.Lock()
	if tick && now.Sub(r.lastProg) < 250*time.Millisecond {
		r.mu.Unlock()
		return
	}
	r.lastProg = now
	done, total := r.membersOut, len(r.plan.Members)
	r.mu.Unlock()
	ev := &protocol.Progress{
		Done: int64(r.progress.Fraction() * float64(r.total)), Total: r.total, Phase: string(r.progress.Phase()),
		MembersDone: done, MembersTotal: total,
	}
	if left, ok := r.progress.Remaining(r.prices, r.p.cfg.Slots, now); ok {
		ms := left.Milliseconds()
		ev.RemainingMs = &ms
	}
	r.emit(ev)
}

// packEvent forwards what running actions report, naming the step as the plan event did.
func (r *run) packEvent(e protocol.JobEvent) {
	switch ev := e.(type) {
	case *protocol.StepLabel:
		ev.StepRef = r.ref(ev.StepRef)
		if ev.Phase != "" { // a restore is said before the scheduler says anything of its step
			r.memberStarted(ev.Member)
		}
	case *protocol.Output:
		ref := r.ref(protocol.StepRef{Member: ev.Member, Step: ev.Step})
		ev.Member, ev.Step = ref.Member, ref.Step
	case *protocol.DiagnosticEvent:
		ref := r.ref(protocol.StepRef{Member: ev.Member, Step: ev.Step})
		if ev.Diagnostic.Code == protocol.CodeSuiteLeft && r.suiteLeft(ref.Member, ev.Diagnostic) {
			return // the outcome says it, summed over the members
		}
		r.mu.Lock()
		if ev.Diagnostic.Severity == protocol.SeverityError {
			r.errorSteps[ev.Step] = true
			if ev.Diagnostic.Test == nil && ev.Diagnostic.Location != nil && ev.Diagnostic.Location.File != "" {
				r.sourceErrs[ev.Step] = true
			}
		}
		r.mu.Unlock()
		r.diagnostic(ref.Member, ref.Step, ev.Diagnostic)
		return
	case *protocol.TestCase:
		r.mu.Lock()
		r.testsRan = r.testsRan || ranTest(e)
		if r.skipped == nil || *r.skipped == "" {
			if why := skippedTest(e); why != nil {
				r.skipped = why
			}
		}
		r.testCases++
		if ev.Result.Outcome == protocol.TestFailed || ev.Result.Outcome == protocol.TestAborted {
			r.testFails[ev.Step]++
		}
		r.mu.Unlock()
		ev.StepRef = r.ref(ev.StepRef)
		r.locate(ev.StepRef.Member, ev.Result.Location)
	case *protocol.TestContainer:
		r.mu.Lock()
		r.testsRan = r.testsRan || ranTest(e)
		if r.skipped == nil || *r.skipped == "" {
			if why := skippedTest(e); why != nil {
				r.skipped = why
			}
		}
		r.mu.Unlock()
		ev.StepRef = r.ref(ev.StepRef)
	}
	r.emit(e)
}

// skippedFor is why the first case the job skipped was, nil when it skipped none.
func (r *run) skippedFor() *string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.skipped
}

// ranTests reports whether a test case ran in the job.
func (r *run) ranTests() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.testsRan
}

// errorCount is how many error diagnostics the job reported.
func (r *run) errorCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.errors
}

// ref maps an action id to the member and step the plan event named.
func (r *run) ref(s protocol.StepRef) protocol.StepRef {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ref, ok := r.steps[s.Step]; ok {
		return protocol.StepRef{Member: ref.member, Step: ref.step}
	}
	return s
}

// diagnostic emits a diagnostic with its location made workspace-relative and a manifest key
// turned into a location.
func (r *run) diagnostic(member, step string, d protocol.Diagnostic) {
	if d.ManifestKey != "" && d.Location == nil {
		d.Location = r.keyLocation(member, d.ManifestKey)
	}
	r.locate(member, d.Location)
	r.mu.Lock()
	if d.Severity == protocol.SeverityError {
		r.errors++
	}
	r.mu.Unlock()
	r.emit(&protocol.DiagnosticEvent{Member: member, Step: step, Diagnostic: d})
}

// packDiagnostics emits what the packs said while the job was planned. A key of the workspace root's
// that every member's read refuses is said once.
func (r *run) packDiagnostics(ds []pack.PackDiagnostic) {
	said := map[string]bool{}
	for _, d := range ds {
		if d.ManifestKey != "" && d.Location == nil {
			if d.Location = r.keyLocation(d.Member, d.ManifestKey); d.Location != nil {
				id := fmt.Sprintf("%v\x00%s", *d.Location, d.Message)
				if said[id] {
					continue
				}
				said[id] = true
			}
		}
		r.diagnostic("", "", d.Diagnostic)
	}
}

// keyLocation is where key, dotted, of a pack's table that member reads is written: in the member's
// jk.toml, else in the workspace root's, whose tables it inherits ([go], [workspace.go]); else the
// table it would stand in. Nil when there is no such file.
func (r *run) keyLocation(member, key string) *protocol.Location {
	var own *workspace.Manifest
	root := r.w.Manifest
	if m := r.w.Member(member); m != nil {
		own = m.Manifest
		if m.From != nil {
			root = nil // an included project's root is another
		}
	}
	path := strings.Split(key, ".")
	at := func(p workspace.Pos) *protocol.Location {
		return &protocol.Location{File: p.File, Line: p.Line, Col: p.Col}
	}
	for n := len(path); n > 0; n-- {
		if own != nil {
			if p, ok := own.Written(path[:n]...); ok {
				return at(p)
			}
		}
		if root != nil {
			for _, up := range [][]string{path[:n], append([]string{"workspace"}, path[:n]...)} {
				if p, ok := root.Written(up...); ok {
					return at(p)
				}
			}
		}
	}
	if own == nil {
		own = root
	}
	if own == nil || own.At().File == "" {
		return nil
	}
	return at(own.At())
}

// locate makes a location's file relative to the workspace root, with forward slashes; a relative
// file is read against the member's directory first.
func (r *run) locate(member string, l *protocol.Location) {
	if l == nil || l.File == "" {
		return
	}
	f := filepath.FromSlash(l.File)
	if !filepath.IsAbs(f) {
		base := r.w.Root
		if m := r.w.Member(member); m != nil {
			base = m.Dir
		}
		f = filepath.Join(base, f)
	}
	if rel, ok := osfile.BelowReal(r.w.Root, f); ok {
		l.File = filepath.ToSlash(rel)
	} else {
		l.File = filepath.ToSlash(f)
	}
}

// outcome settles the job from the scheduler's result.
func (r *run) outcome(ctx context.Context, res *sched.Result) protocol.JobOutcome {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := protocol.JobOutcome{Errors: r.errors, Checks: r.checks(), SuitesLeft: r.left.sorted()}
	switch {
	case res.Cancelled || ctx.Err() != nil:
		out.Status = protocol.JobCancelled
	case res.Success:
		out.Status = protocol.JobSucceeded
		if r.ran == 0 && r.hits > 0 {
			out.Noop = "up to date"
		}
	default:
		out.Status = protocol.JobFailed
		out.ExitCode = protocol.ExitFailed
		onlyTests := len(res.Failed) > 0
		for _, id := range res.Failed {
			if !r.steps[id].test || r.testFails[id] == 0 || r.sourceErrs[id] {
				onlyTests = false
			}
		}
		if onlyTests {
			out.ExitCode = protocol.ExitTestsFailed
		}
	}
	return out
}

// checkStage is the stage of the step kinds that check code without building it (a type-check,
// vet, a formatter's check): a run names the ones that ran, so an agent that sees one ran after
// its tests passed does not ask for it again.
const checkStage = "check"

// checked notes a step of the check stage that passed, run or from the cache. r.mu is held.
func (r *run) checked(ref stepRef) {
	if ref.stage != checkStage {
		return
	}
	if r.checkKinds == nil {
		r.checkKinds = map[string]bool{}
	}
	r.checkKinds[ref.kind] = true
}

// checks are the labels of the check kinds that passed, once each, sorted. r.mu is held.
func (r *run) checks() []string {
	var out []string
	for kind := range r.checkKinds {
		if l := r.p.kindLabel(kind); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return secrets.Shorten(s, 200) // what it is of is not masked yet
}
