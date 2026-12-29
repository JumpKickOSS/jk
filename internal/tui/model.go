package tui

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/protocol"
)

type rowState uint8

const (
	rowActive rowState = iota
	rowDone
	rowFailed
)

// row is one step of one member in the live tree.
type row struct {
	member, step string
	stage, kind  string
	state        rowState
	message      string
	waiting      string
	waitingSince time.Time
	// startedAt and heardAt are when a test step started and last gave a sign of life: a result, a count,
	// a line of output.
	startedAt, heardAt time.Time
	brief              string
	seq                int64
	// remainingTests is the plain "running N tests" count, -1 when the step has none.
	remainingTests int
	// override is the plain status a label set ("running 80 tests", "compiling 12 sources").
	override string
	// restoring is the label of a restore, kept so its count can follow it.
	restoring string
	// output is the step's process output, a failed tool step's only evidence in plain mode.
	output []string
}

// memberState is what the run knows of one member.
type memberState struct {
	member, name string
	steps        map[string]protocol.PlanStep
	status       string
	durationMs   int64
	waitMs       int64
	finished     bool
	didWork      bool
	began        bool // some step of it ended well, run or from the cache
	hasTests     bool
	// testContainers counts the outermost containers its tests reported.
	testContainers int
	// testStepsRan and testStepsKept count its test steps (isTestStep) that ran and those answered
	// from the cache.
	testStepsRan, testStepsKept int
	testsTotal                  int
	// testsKept counts the tests of testsTotal whose outcome an earlier run of the same inputs gave.
	testsKept    int
	testsSkipped int
	testsFailed  int
	// ranNone counts the test containers their tool passed with no test of them run.
	ranNone int
	// testsRerun counts the outermost test containers that passed only on a rerun.
	testsRerun int
	// block is the member's output to print as one piece: its diagnostics, in arrival order.
	block []string
	// output is its process output that names no step.
	output []string
}

// phaseNode is a coarse job phase (lock, sync, …) shown before any member runs.
type phaseNode struct {
	name, label, status string
}

// Run is the state of one job, fed by its events. Renderers read it; nothing here writes output.
type Run struct {
	Title string // the plan name on the chip: "Build", "Test", …
	now   func() time.Time
	start time.Time

	job         int64
	dir         string
	buildNumber int64
	queued      *protocol.JobQueued

	members map[string]*memberState
	order   []string // members in plan order
	planned int

	rows   []*row
	rowIdx map[string]*row
	seq    int64

	phases     []*phaseNode
	phaseIdx   map[string]*phaseNode
	phaseLabel string

	done, total int64
	haveTotal   bool

	remainingMs int64
	remainingAt time.Time
	haveETA     bool
	belowMs     int64 // the likely range around the estimate; -1 when unknown
	aboveMs     int64

	holdSince time.Time
	heldTotal time.Duration

	suspendedMs int64
	downloads   *protocol.Downloads

	completions    []string
	completedCount int
	notes          []string
	jobLevel       []string // job-level diagnostics and output, in order
	testFailures   int
	toolFailures   int

	outcome *protocol.JobOutcome
	// slowest ranks the containers and cases that ran.
	slowest Slowest
	// estimateMs is the largest whole-run estimate the run was told (for the notification policy).
	estimateMs int64
}

// NewRun starts the state of a job titled title, timed by now.
func NewRun(title string, now func() time.Time) *Run {
	if now == nil {
		now = time.Now
	}
	return &Run{
		Title: title, now: now, start: now(),
		members: map[string]*memberState{}, rowIdx: map[string]*row{}, phaseIdx: map[string]*phaseNode{},
		belowMs: -1, aboveMs: -1,
	}
}

// elapsed is the wall time since the run began.
func (r *Run) elapsed() time.Duration { return r.now().Sub(r.start) }

// held is how long the current hold has lasted, or -1 when not on hold.
func (r *Run) held() time.Duration {
	if r.holdSince.IsZero() {
		return -1
	}
	return max(0, r.now().Sub(r.holdSince))
}

// remaining is the estimate of the work left, counted down since it was told; -1 when none.
func (r *Run) remaining() int64 {
	if !r.haveETA {
		return -1
	}
	since := r.now().Sub(r.remainingAt).Milliseconds()
	if !r.holdSince.IsZero() {
		since = r.holdSince.Sub(r.remainingAt).Milliseconds()
	}
	return max(0, r.remainingMs-max(0, since))
}

// etaText is the countdown for remainingMs: a bare point when the likely range is narrow or
// little is left, "~a–b" when it is wide, "~a (rough)" past ±50%, "~a" with no range.
func (r *Run) etaText(remainingMs int64, dash string) string {
	point := ClockMillis(remainingMs)
	if r.belowMs < 0 {
		return "~" + point
	}
	if remainingMs < 10_000 || float64(r.belowMs+r.aboveMs) <= 0.4*float64(remainingMs) {
		return point
	}
	if float64(r.belowMs+r.aboveMs) > 2*0.5*float64(remainingMs) {
		return "~" + point + " (rough)"
	}
	return "~" + ClockMillis(max(0, remainingMs-r.belowMs)) + dash + ClockMillis(remainingMs+r.aboveMs)
}

// workspace is the subject of the run's own lines: the root member's name, else the directory's
// base name.
func (r *Run) workspace() string {
	if m, ok := r.members[protocol.RootMember]; ok && m.name != "" {
		return m.name
	}
	if r.dir == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(r.dir, "\\", "/"))
}

// memberName is how a member is named on screen: its manifest name, else its path.
func (r *Run) memberName(member string) string {
	if m, ok := r.members[member]; ok && m.name != "" {
		return m.name
	}
	if member == "" {
		return r.workspace()
	}
	return member
}

func (r *Run) member(id string) *memberState {
	m, ok := r.members[id]
	if !ok {
		m = &memberState{member: id, steps: map[string]protocol.PlanStep{}}
		r.members[id] = m
	}
	return m
}

func (r *Run) row(member, step string) *row {
	key := member + "\x00" + step
	if w, ok := r.rowIdx[key]; ok {
		return w
	}
	w := &row{member: member, step: step, remainingTests: -1}
	if ps, ok := r.member(member).steps[step]; ok {
		w.stage, w.kind = ps.Stage, ps.Kind
	}
	r.rowIdx[key] = w
	r.rows = append(r.rows, w)
	return w
}

// newestActive is the newest active row (the step that just started owns the status).
func (r *Run) newestActive() *row {
	var last *row
	for _, w := range r.rows {
		if w.state == rowActive {
			last = w
		}
	}
	return last
}

// quietTests is the test step under way that has said nothing for longest, nil when none runs.
func (r *Run) quietTests() *row {
	var out *row
	for _, w := range r.rows {
		if w.state == rowActive && w.waiting == "" && !w.heardAt.IsZero() && (out == nil || w.heardAt.Before(out.heardAt)) {
			out = w
		}
	}
	return out
}

// heard notes a sign of life of a test step.
func (r *Run) heard(ref protocol.StepRef) {
	if w := r.row(ref.Member, ref.Step); !w.heardAt.IsZero() {
		w.heardAt = r.now()
	}
}

// phaseKey is what names a row's phase: its stage, else its kind's name after the pack, else
// its step.
func (w *row) phaseKey() string {
	if w.stage != "" {
		return w.stage
	}
	if i := strings.LastIndexByte(w.kind, ':'); i >= 0 && i < len(w.kind)-1 {
		return w.kind[i+1:]
	}
	if w.kind != "" {
		return w.kind
	}
	return w.step
}

// Apply folds one event into the run. It reports what changed for the plain cadence.
func (r *Run) Apply(e protocol.JobEvent) change {
	switch ev := e.(type) {
	case *protocol.JobQueued:
		r.queued = ev
	case *protocol.JobStarted:
		r.queued = nil
		r.job, r.dir, r.buildNumber = ev.Job, ev.Dir, ev.BuildNumber
		if ev.EtaMs != nil {
			r.setRemaining(*ev.EtaMs)
			return changeETAKnown
		}
		return changeStarted
	case *protocol.Phase:
		n, ok := r.phaseIdx[ev.Phase]
		if !ok {
			n = &phaseNode{name: ev.Phase}
			r.phaseIdx[ev.Phase] = n
			r.phases = append(r.phases, n)
		}
		n.status, n.label = ev.Status, ev.Label
		if ev.Status == "started" {
			r.phaseLabel = ev.Label
		} else if r.phaseLabel == ev.Label {
			r.phaseLabel = ""
		}
	case *protocol.Plan:
		r.order = r.order[:0]
		for _, pm := range ev.Members {
			m := r.member(pm.Member)
			m.name = pm.Name
			for _, s := range pm.Steps {
				m.steps[s.Step] = s
			}
			r.order = append(r.order, pm.Member)
		}
		r.planned = len(ev.Members)
		return changePlan
	case *protocol.MemberStarted:
		r.member(ev.Member)
	case *protocol.StepStarted:
		w := r.row(ev.Member, ev.Step)
		if w.kind == "" {
			w.kind = ev.Kind
		}
		w.state, w.message, w.waiting, w.override, w.restoring = rowActive, "", "", "", ""
		if isTestStep(w) {
			w.startedAt, w.heardAt = r.now(), r.now()
		}
		return changeStep
	case *protocol.StepLabel:
		w := r.row(ev.Member, ev.Step)
		w.message = ev.Text
		if ev.Phase != "" {
			w.override, w.restoring = ev.Text, ""
			if ev.Phase == protocol.PhaseRestore {
				w.restoring = ev.Text
			}
			return changeStep
		}
		if n, ok := runningTestsCount(ev.Text); ok {
			w.remainingTests = n
			w.override = runningTests(n)
			return changeStep
		}
		if s, ok := compileSourcesStatus(ev.Text); ok {
			w.override = s
			return changeStep
		}
	case *protocol.StepWaiting:
		w := r.row(ev.Member, ev.Step)
		if w.waiting == "" || ev.For == "" {
			w.waitingSince = r.now()
		}
		w.waiting = ev.For
		if w.heardAt.Equal(w.startedAt) { // its tests have not begun
			r.heard(ev.StepRef)
			w.startedAt = w.heardAt
		}
	case *protocol.StepProgress:
		r.heard(ev.StepRef)
		// The aggregate bar is the daemon's; a step's own count only keeps a plain "running N
		// tests" fresh for the next line that prints it, and a live restore's files moving.
		w := r.row(ev.Member, ev.Step)
		if w.remainingTests >= 0 && ev.Total > 0 {
			w.remainingTests = int(max(0, ev.Total-ev.Done))
			w.override = runningTests(w.remainingTests)
		}
		if w.restoring != "" {
			w.message = fmt.Sprintf("%s, %d done", w.restoring, ev.Done)
		}
	case *protocol.StepFinished:
		w := r.row(ev.Member, ev.Step)
		m := r.member(ev.Member)
		r.seq++
		w.seq, w.message, w.waiting = r.seq, "", ""
		switch ev.Status {
		case "failed":
			w.state = rowFailed
			if !isTestStep(w) {
				r.toolFailures++
			}
		case "cancelled":
			w.state = rowFailed
		default:
			w.state = rowDone
		}
		if ev.Status == "succeeded" {
			m.didWork = true
		}
		m.began = m.began || ev.Status == "succeeded" || ev.Status == "cached"
		if isTestStep(w) {
			m.hasTests = true
			switch ev.Status {
			case "cached":
				m.testStepsKept++
			case "skipped":
			default:
				m.testStepsRan++
			}
		}
	case *protocol.MemberFinished:
		m := r.member(ev.Member)
		m.finished, m.status, m.durationMs = true, ev.Status, ev.DurationMs
		ok := ev.Status == "succeeded"
		for _, w := range r.rows {
			if w.member == ev.Member && w.state == rowActive {
				r.seq++
				w.seq, w.message = r.seq, ""
				if ok {
					w.state = rowDone
				} else {
					w.state = rowFailed
				}
			}
		}
		if ok {
			return changeBuilt
		}
		return changeMemberFailed
	case *protocol.Output:
		if ev.Member == "" && ev.Step == "" {
			r.jobLevel = append(r.jobLevel, ev.Line)
		} else if ev.Step == "" {
			m := r.member(ev.Member)
			m.output = append(m.output, ev.Line)
		} else {
			r.heard(protocol.StepRef{Member: ev.Member, Step: ev.Step})
			w := r.row(ev.Member, ev.Step)
			w.output = append(w.output, ev.Line)
		}
	case *protocol.DiagnosticEvent:
		d := ev.Diagnostic
		if d.Severity == protocol.SeverityError && ev.Member != "" {
			w := r.row(ev.Member, ev.Step)
			if w.brief == "" {
				w.brief = firstLine(d.Message)
			}
		}
		switch {
		case testFailure(d):
			r.testFailures++
		case strings.HasSuffix(d.Code, protocol.NoTestRanSuffix):
			r.member(ev.Member).ranNone++
		}
	case *protocol.TestCase:
		r.heard(ev.StepRef)
		if ev.Result.Outcome == protocol.TestFailed || ev.Result.Outcome == protocol.TestAborted {
			r.testFailures++
		}
	case *protocol.TestContainer:
		m := r.member(ev.Member)
		m.hasTests = true
		if len(ev.Result.Container) <= 1 { // an outermost container counts its nested ones' tests too
			m.testContainers++
			m.testsTotal += ev.Result.Tests
			m.testsSkipped += ev.Result.Skipped
			m.testsFailed += ev.Result.Failed
			if ev.Result.ReplayedFrom != 0 || ev.Result.FromCache {
				m.testsKept += ev.Result.Tests
			}
		}
		if ev.Result.PassedOnRerun && len(ev.Result.Container) == 1 {
			m.testsRerun++
		}
		r.slowest.Add(r.memberName(ev.Member), ev.Result)
	case *protocol.Progress:
		r.done, r.total, r.haveTotal = ev.Done, ev.Total, ev.Total > 0
		if ev.MembersTotal > 0 && r.planned == 0 {
			r.planned = ev.MembersTotal
		}
		if ev.RemainingMs != nil {
			r.setRemaining(*ev.RemainingMs)
		}
		return changeProgress
	case *protocol.Eta:
		first := !r.haveETA
		r.setRemaining(ev.RemainingMs)
		if ev.LowMs != nil && ev.HighMs != nil {
			r.belowMs = max(0, ev.RemainingMs-*ev.LowMs)
			r.aboveMs = max(0, *ev.HighMs-ev.RemainingMs)
		}
		if first {
			return changeETAKnown
		}
	case *protocol.HoldStarted:
		if r.holdSince.IsZero() {
			r.holdSince = r.now()
		}
		return changeHold
	case *protocol.HoldEnded:
		if !r.holdSince.IsZero() {
			// Shift the countdown's anchor so the hold does not eat the estimate.
			r.remainingAt = r.remainingAt.Add(r.now().Sub(r.holdSince))
			r.heldTotal += r.now().Sub(r.holdSince)
		}
		r.holdSince = time.Time{}
		return changeResume
	case *protocol.ClockGap:
		r.suspendedMs += ev.GapMs
		return changeSuspended
	case *protocol.Downloads:
		r.downloads = ev
		return changeDownloads
	case *protocol.JobFinished:
		o := ev.Outcome
		r.outcome = &o
	}
	return changeNone
}

func (r *Run) setRemaining(ms int64) {
	r.remainingMs, r.remainingAt, r.haveETA = ms, r.now(), true
	r.estimateMs = max(r.estimateMs, ms+r.elapsed().Milliseconds())
}

// change is what an event did that the plain cadence speaks about.
type change uint8

const (
	changeNone change = iota
	changeStarted
	changePlan
	changeStep
	changeBuilt
	changeMemberFailed
	changeProgress
	changeETAKnown
	changeHold
	changeResume
	changeSuspended
	changeDownloads
)

// toolEvidence is what a failed member shows of its process output: the output of its failed
// steps that are not test runs (a failed tool's output is its only evidence; a failed test run has
// its failed tests), after the output that names no step. Nil when no tool step of the member
// failed: another member's failure, or this member's failed tests, print no raw output.
func (r *Run) toolEvidence(member string) []string {
	var out []string
	failed := false
	for _, w := range r.rows {
		if w.member == member && w.state == rowFailed && !isTestStep(w) {
			failed = true
			out = append(out, w.output...)
		}
	}
	if !failed {
		return nil
	}
	if m := r.members[member]; m != nil {
		out = append(append([]string(nil), m.output...), out...)
	}
	return out
}

// isTestStep reports whether a row runs tests: its kind says so. A step of another kind in the
// test stage (a coverage report, a plugin's step that prepares the tests) runs none. A row the plan
// gave no kind is known by its stage or its step's name.
func isTestStep(w *row) bool {
	if w.kind != "" {
		return w.kind == "test" || strings.HasSuffix(w.kind, ":test")
	}
	k := w.phaseKey()
	return k == "test" || k == "tests"
}

// noTestRan reports whether m has tests and none of them ran, though their tool passed.
func (m *memberState) noTestRan() bool { return m.ranNone > 0 && m.testsTotal == 0 }

// testless reports whether m's test tool ran and found no test in any container it named (go test
// over packages without test files): there was nothing to run.
func (m *memberState) testless() bool {
	return m.testContainers > 0 && m.testsTotal == 0 && m.testsFailed == 0 && m.ranNone == 0
}

// testFailure reports whether d is a failed test: an error about one. A warning that names a test
// container is a warning.
func testFailure(d protocol.Diagnostic) bool {
	return d.Code == "test-failure" || d.Test != nil && d.Severity == protocol.SeverityError
}

// testsServed reports whether m's tests all passed before: a test step was answered from the
// cache and none ran.
func (m *memberState) testsServed() bool { return m.testStepsKept > 0 && m.testStepsRan == 0 }

// testsMixed reports whether some of m's tests ran and others passed before: some of its test
// steps ran and others were answered from the cache, or a step that ran took some of its outcomes
// from the test tool's own cache.
func (m *memberState) testsMixed() bool {
	return m.testStepsRan > 0 && (m.testStepsKept > 0 || m.testsKept > 0 && m.testsKept < m.testsTotal)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// The plain status vocabulary (the earlier client's PlainPhase).
const (
	statusPrepare      = "prepare"
	statusStart        = "start"
	statusBuilt        = "built"
	statusDone         = "done"
	statusStarting     = "starting..."
	statusRunningTests = "running tests"
)

// phaseStatus is the plain status for a stage or step key: compile is "compiling", test is
// "running tests"; unknown work is "prepare".
func phaseStatus(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "resolve", "resolving", "graph", "fetch":
		return "resolving"
	case "generate", "generating":
		return "generating"
	case "compile", "compiling", "build":
		return "compiling"
	case "test", "tests", "testing":
		return statusRunningTests
	case "package", "packaging":
		return "packaging"
	case "native":
		return "native compiling"
	case "image":
		return "building image"
	case "publish", "publishing":
		return "publishing"
	case "checking":
		return "checking"
	case "lock", "locking":
		return "locking"
	}
	return statusPrepare
}

func runningTests(n int) string { return "running " + strconv.Itoa(max(0, n)) + " tests" }

// runningTestsCount reads "running 80 tests" (after any "subject :: ").
func runningTestsCount(label string) (int, bool) {
	body := strings.ToLower(stripLabel("", label))
	f := strings.Fields(body)
	if len(f) != 3 || f[0] != "running" || f[2] != "tests" {
		return 0, false
	}
	n, err := strconv.Atoi(f[1])
	return n, err == nil
}

// compileSourcesStatus reads "compiling 12 sources" or "compiling 12 Go sources".
func compileSourcesStatus(label string) (string, bool) {
	body := stripLabel("", label)
	if isCompileSources(body) {
		return body, true
	}
	return "", false
}

func isCompileSources(s string) bool {
	f := strings.Fields(strings.ToLower(s))
	if len(f) < 3 || f[0] != "compiling" || f[len(f)-1] != "sources" {
		return false
	}
	_, err := strconv.Atoi(f[1])
	return err == nil
}

func isRunningTests(s string) bool {
	if s == statusRunningTests {
		return true
	}
	_, ok := runningTestsCount(s)
	return ok
}

// sameFamily reports whether two statuses are one phase (a count ticking down stays one).
func sameFamily(a, b string) bool {
	return a == b || (isRunningTests(a) && isRunningTests(b)) || (isCompileSources(a) && isCompileSources(b))
}

// blockedOn is the step that waited longest where every step of the run that is under way waits,
// so that nothing of it runs; nil otherwise.
func (r *Run) blockedOn() *row {
	var out *row
	for _, w := range r.rows {
		switch {
		case w.state != rowActive:
		case w.waiting == "":
			return nil
		case out == nil || w.waitingSince.Before(out.waitingSince):
			out = w
		}
	}
	return out
}

// stepWaitPhrase is what a waiting step waits for, in words: the reason's name, and its detail
// after a colon.
func stepWaitPhrase(reason string) string {
	name, detail, more := strings.Cut(reason, ": ")
	switch name {
	case "":
		return ""
	case "slot":
		name = "a free slot"
	case "memory":
	case "thread":
		name = "a free daemon thread"
	}
	if more {
		return name + ": " + detail
	}
	return name
}

func waitingDetail(reason string) string {
	if w := stepWaitPhrase(reason); w != "" {
		return "Waiting for " + w + GlyphEllipsis
	}
	return ""
}
