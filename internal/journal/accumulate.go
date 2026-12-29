package journal

import (
	"strings"

	"jumpkick.build/jk/protocol"
)

// Caps on what a record holds inline. The details transcript keeps everything.
const (
	maxRecordDiagnostics = 2000
	maxDiagMessageBytes  = 16 << 10
	maxDiagStackBytes    = 16 << 10
	maxNotes             = 100
	maxTestOutputBytes   = 4 << 10
)

// accumulator folds one job's events into its record and test report. It is pure: the caller
// supplies the wall clock, so a live recorder and a recovery replay of details.jsonl build the
// same record from the same events.
type accumulator struct {
	rec        *Record
	members    map[string]int     // member → index in rec.Members
	steps      map[stepKey][2]int // → member index, step index
	inflight   map[stepKey]struct{}
	textIDs    map[int]string
	cases      []CaseRecord
	caseIndex  map[string]int // member \x00 test key → index in cases
	containers []ContainerRecord
	// spill, when set, takes the passed and skipped cases and the quiet nested containers to disk
	// (spill.go): cases and containers then hold only what a report shows. Unset, every case and
	// container is held.
	spill *spill
	// outers are the outermost containers that reported a container result (kept or spilled).
	outers    map[string]struct{}
	holdStart int64
	holding   bool
	suspended bool
	// acted is whether any step finished with a result: not cancelled, skipped or interrupted.
	acted bool
}

type stepKey struct{ member, step string }

func newAccumulator(rec *Record) *accumulator {
	return &accumulator{
		rec:       rec,
		members:   map[string]int{},
		steps:     map[stepKey][2]int{},
		inflight:  map[stepKey]struct{}{},
		textIDs:   map[int]string{},
		caseIndex: map[string]int{},
		outers:    map[string]struct{}{},
	}
}

// t is the event's time in milliseconds since the job started: its own T when it carries one,
// else measured from the wall clock.
func (a *accumulator) t(e protocol.JobEvent, nowMs int64) int64 {
	if t := e.Header().T; t > 0 {
		return t
	}
	if a.rec.StartedAt > 0 && nowMs > a.rec.StartedAt {
		return nowMs - a.rec.StartedAt
	}
	return 0
}

func (a *accumulator) member(m string) *MemberRecord {
	if m == "" {
		m = protocol.RootMember
	}
	if i, ok := a.members[m]; ok {
		return &a.rec.Members[i]
	}
	a.rec.Members = append(a.rec.Members, MemberRecord{Member: m})
	a.members[m] = len(a.rec.Members) - 1
	return &a.rec.Members[len(a.rec.Members)-1]
}

func (a *accumulator) step(ref protocol.StepRef) *StepRecord {
	m := ref.Member
	if m == "" {
		m = protocol.RootMember
	}
	k := stepKey{m, ref.Step}
	if ix, ok := a.steps[k]; ok {
		return &a.rec.Members[ix[0]].Steps[ix[1]]
	}
	mr := a.member(m)
	mi := a.members[m]
	mr.Steps = append(mr.Steps, StepRecord{Step: ref.Step})
	a.steps[k] = [2]int{mi, len(mr.Steps) - 1}
	return &mr.Steps[len(mr.Steps)-1]
}

func (a *accumulator) markInflightSuspended() {
	for k := range a.inflight {
		a.step(protocol.StepRef{Member: k.member, Step: k.step}).Suspended = true
	}
}

// apply folds one event. nowMs is the wall clock (Unix ms) when it arrived.
func (a *accumulator) apply(e protocol.JobEvent, nowMs int64) {
	h := e.Header()
	r := a.rec
	r.Events++
	if h.Seq > r.LastSeq {
		r.LastSeq = h.Seq
	}
	if r.Job == 0 {
		r.Job = h.Job
	}
	switch ev := e.(type) {
	case *protocol.JobQueued:
		if r.Origin == "" {
			r.Origin = ev.Origin
		}
	case *protocol.JobStarted:
		if r.Origin == "" {
			r.Origin = ev.Origin
		}
		if r.Verb == "" {
			r.Verb = ev.Verb
		}
		if r.Dir == "" {
			r.Dir = ev.Dir
		}
		if ev.EtaMs != nil && r.EtaMs == nil {
			v := *ev.EtaMs
			r.EtaMs = &v
		}
		if r.StartedAt == 0 {
			r.StartedAt = nowMs - h.T
			if r.BegunAt > 0 && r.StartedAt > r.BegunAt {
				r.QueuedMs = r.StartedAt - r.BegunAt
			}
		}
	case *protocol.JobSuspended:
		a.suspended = true
		a.markInflightSuspended()
	case *protocol.JobResumed:
		a.suspended = false
		r.SuspendedMs += ev.SuspendedMs
		a.markInflightSuspended()
	case *protocol.ClockGap:
		r.SuspendedMs += ev.GapMs
		a.markInflightSuspended()
	case *protocol.JobFinished:
		o := ev.Outcome
		r.Status = o.Status
		r.ExitCode = o.ExitCode
		r.DurationMs = o.DurationMs
		r.Errors = o.Errors
		r.Noop = o.Noop
		r.Checks = o.Checks
		r.SuitesLeft = o.SuitesLeft
		r.Warning = o.Warning
		r.Error = o.Error
		r.FinishedAt = nowMs
		if r.DurationMs == 0 && r.StartedAt > 0 && nowMs > r.StartedAt {
			r.DurationMs = nowMs - r.StartedAt
		}
	case *protocol.Phase:
		t := a.t(e, nowMs)
		for i := range r.Phases {
			if r.Phases[i].Phase == ev.Phase {
				p := &r.Phases[i]
				p.Status = ev.Status
				if ev.Label != "" {
					p.Label = ev.Label
				}
				if ev.Status != "started" {
					p.EndMs = t
				}
				return
			}
		}
		p := PhaseRecord{Phase: ev.Phase, Status: ev.Status, Label: ev.Label, StartMs: t}
		if ev.Status != "started" {
			p.EndMs = t
		}
		r.Phases = append(r.Phases, p)
	case *protocol.Note:
		if len(r.Notes) < maxNotes {
			r.Notes = append(r.Notes, ev.Text)
		}
	case *protocol.Plan:
		for _, pm := range ev.Members {
			m := a.member(pm.Member)
			if pm.Name != "" {
				m.Name = pm.Name
			}
			if len(pm.Packs) > 0 {
				m.Packs = append([]string(nil), pm.Packs...)
			}
			for _, ps := range pm.Steps {
				s := a.step(protocol.StepRef{Member: pm.Member, Step: ps.Step})
				s.Kind, s.Stage = ps.Kind, ps.Stage
				if ps.Label != "" && s.Label == "" {
					s.Label = ps.Label
				}
			}
		}
	case *protocol.MemberStarted:
		m := a.member(ev.Member)
		if m.StartMs == 0 {
			m.StartMs = a.t(e, nowMs)
		}
	case *protocol.MemberFinished:
		m := a.member(ev.Member)
		m.Status = ev.Status
		m.DurationMs = ev.DurationMs
	case *protocol.StepStarted:
		s := a.step(ev.StepRef)
		if ev.Kind != "" {
			s.Kind = ev.Kind
		}
		s.StartMs = a.t(e, nowMs)
		s.Status = "running"
		s.Suspended = s.Suspended || a.suspended
		a.inflight[a.key(ev.StepRef)] = struct{}{}
	case *protocol.StepLabel:
		if ev.Phase == "" {
			a.step(ev.StepRef).Label = ev.Text
		}
	case *protocol.StepWaiting:
		a.step(ev.StepRef).Waiting = ev.For
	case *protocol.StepFinished:
		s := a.step(ev.StepRef)
		s.Status = ev.Status
		a.acted = a.acted || (ev.Status != "cancelled" && ev.Status != "skipped" && ev.Status != StatusInterrupted)
		s.CacheHit = ev.Status == "cached"
		s.DurationMs = ev.DurationMs
		s.WaitMs = ev.WaitMs
		s.PredictedMs = ev.PredictedMs
		s.Rung = ev.Rung
		s.Phases = ev.Phases
		if ev.Label != "" {
			s.Label = ev.Label
		}
		s.EndMs = a.t(e, nowMs)
		if s.StartMs == 0 && s.EndMs >= ev.DurationMs {
			s.StartMs = s.EndMs - ev.DurationMs
		}
		delete(a.inflight, a.key(ev.StepRef))
	case *protocol.Output:
		r.OutputLines++
	case *protocol.DiagnosticEvent:
		a.diagnostic(ev)
	case *protocol.TestCase:
		a.testCase(ev)
	case *protocol.TestContainer:
		a.step(ev.StepRef).Tests = true
		c := ContainerRecord{Member: normMember(ev.Member), Step: ev.Step, Result: ev.Result}
		a.outers[c.Member+"\x00"+joinKey(outermost(c.Result.Container))] = struct{}{}
		if a.spill != nil && spillsContainer(c.Result) {
			a.spill.addContainer(c)
			return
		}
		a.containers = append(a.containers, c)
	case *protocol.Eta:
		if r.EtaMs == nil {
			v := ev.RemainingMs
			r.EtaMs = &v
		}
	case *protocol.HoldStarted:
		a.holding = true
		a.holdStart = a.t(e, nowMs)
	case *protocol.HoldEnded:
		r.HeldMs += ev.HeldMs
		end := a.t(e, nowMs)
		start := end - ev.HeldMs
		if a.holding && a.holdStart > 0 {
			start = a.holdStart
		}
		for k := range a.inflight {
			s := a.step(protocol.StepRef{Member: k.member, Step: k.step})
			from := max(start, s.StartMs)
			if end > from {
				s.HoldMs += min(end-from, ev.HeldMs)
			}
		}
		a.holding = false
	}
}

func (a *accumulator) key(ref protocol.StepRef) stepKey {
	return stepKey{normMember(ref.Member), ref.Step}
}

func normMember(m string) string {
	if m == "" {
		return protocol.RootMember
	}
	return m
}

func (a *accumulator) diagnostic(ev *protocol.DiagnosticEvent) {
	d := ev.Diagnostic
	if d.TextID > 0 && d.Message != "" {
		a.textIDs[d.TextID] = d.Message
	}
	if d.SameAs > 0 && d.Message == "" {
		d.Message = a.textIDs[d.SameAs]
	}
	switch d.Severity {
	case protocol.SeverityError:
	case protocol.SeverityNotice, protocol.SeverityInfo:
	default:
		a.rec.Warnings++
	}
	if len(a.rec.Diagnostics) >= maxRecordDiagnostics {
		a.rec.DiagnosticsDropped++
		return
	}
	d.Message = clipBytes(d.Message, maxDiagMessageBytes)
	d.Stack = clipBytes(d.Stack, maxDiagStackBytes)
	member := ev.Member
	if member == "" && ev.Step != "" {
		member = protocol.RootMember
	}
	a.rec.Diagnostics = append(a.rec.Diagnostics, DiagRecord{Member: member, Step: ev.Step, Diagnostic: d})
}

func testKey(t protocol.TestID) string {
	return strings.Join(t.Container, "\x1f") + "\x1e" + t.Case
}

func (a *accumulator) testCase(ev *protocol.TestCase) {
	a.step(ev.StepRef).Tests = true
	res := ev.Result
	res.Output = clipBytes(res.Output, maxTestOutputBytes)
	member := normMember(ev.Member)
	k := member + "\x00" + testKey(res.Test)
	if i, ok := a.caseIndex[k]; ok {
		prev := &a.cases[i]
		again := res.Attempt > max(prev.Result.Attempt, 1)
		red := func(o protocol.TestOutcome) bool { return o == protocol.TestFailed || o == protocol.TestAborted }
		if !again && red(prev.Result.Outcome) && !red(res.Outcome) {
			// Only a later attempt takes a failure back: a second report that does not say it is one
			// is another case under the same name, and its pass is not this one's.
			return
		}
		// One that aborted had no result to be flaky against.
		failedBefore := prev.Result.Outcome == protocol.TestFailed || prev.Rerun
		prev.Result = res
		prev.Step = ev.Step
		prev.Rerun = again && failedBefore && res.Outcome == protocol.TestPassed
		return
	}
	// A case the pack ran again within the step, which passed at a later attempt than its
	// first: a rerun as much as one this job saw fail first.
	rerun := res.Attempt > 1 && res.Outcome == protocol.TestPassed
	if a.spill != nil {
		if res.Outcome != protocol.TestFailed && res.Outcome != protocol.TestAborted && !rerun {
			a.spill.addCase(k, CaseRecord{Member: member, Step: ev.Step, Result: res})
			return
		}
		a.spill.outer(member, res.Test.Container) // the counts' order is the order of first report
	}
	a.caseIndex[k] = len(a.cases)
	a.cases = append(a.cases, CaseRecord{Member: member, Step: ev.Step, Result: res, Rerun: rerun})
}

// finish closes the record: steps still in flight are interrupted, test totals are summed and
// the exit code derived. state is StateFinished or StateIncomplete.
func (a *accumulator) finish(state RunState, reason string) {
	r := a.rec
	r.State = state
	r.Owner = nil
	if state == StateIncomplete {
		r.IncompleteReason = reason
		r.Status = ""
	}
	for i := range r.Members {
		for j := range r.Members[i].Steps {
			if r.Members[i].Steps[j].Status == "running" {
				r.Members[i].Steps[j].Status = StatusInterrupted
			}
		}
	}
	if a.spill != nil {
		keys := make([]string, 0, len(a.caseIndex))
		for k := range a.caseIndex {
			keys = append(keys, k)
		}
		a.spill.settle(keys)
	}
	r.Tests = a.totals()
	if r.ExitCode == 0 || state == StateIncomplete {
		r.ExitCode = exitCode(r)
	}
	if r.Errors == 0 {
		for _, d := range r.Diagnostics {
			if d.Diagnostic.Severity == protocol.SeverityError {
				r.Errors++
			}
		}
	}
}

// containerCount is one test container's counts in a job.
type containerCount struct {
	member    string
	container []string
	fail      int // failed and aborted
	aborted   int
	skip      int
	pass      int
	total     int
	replayed  int
	reruns    int
	ms        int64
	cases     bool // some of its cases were reported one by one
	// down: it failed before any test of it ran (it does not compile, its set-up crashed). No
	// test of it is known, so it is in none of the counts.
	down int
}

// countTests counts a job's tests per container. Each case counts once, at its final attempt. A
// container's own result is authoritative for how many tests it ran: a pack may stream only the
// cases that failed, so tests it counts beyond its reported cases are added (as failed or skipped
// up to its counts, the rest passed). A container reported by count alone (a pack that streams
// containers only, or one whose outcome was replayed from an earlier run) counts by its result.
// A container that says it failed and counts no test (a package that does not compile) is no test:
// it is counted apart (down).
// Durations are the cases' own time where cases were reported, else the container's (replayed
// containers are not timed).
//
// Counting is per outermost container: a container's counts include every case below it, in its
// nested containers too (a Go package counts its subtests; a test class its nested classes), so a
// case counts toward container[0] and a nested container's own result is kept in the report but
// not counted again.
func countTests(cases []CaseRecord, containers []ContainerRecord) []*containerCount {
	c := newCounter()
	for i := range cases {
		c.addCase(&cases[i])
	}
	for i := range containers {
		c.addContainer(&containers[i])
	}
	return c.result()
}

// counter counts cases and containers as countTests does, fed one at a time (a run's spilled
// cases never all stand in memory at once).
type counter struct {
	order []*containerCount
	by    map[string]*containerCount
	last  map[*containerCount]protocol.TestContainerResult
}

func newCounter() *counter {
	return &counter{by: map[string]*containerCount{}, last: map[*containerCount]protocol.TestContainerResult{}}
}

func (t *counter) get(member string, container []string) *containerCount {
	k := member + "\x00" + strings.Join(container, "\x1f")
	if c, ok := t.by[k]; ok {
		return c
	}
	c := &containerCount{member: member, container: container}
	t.by[k] = c
	t.order = append(t.order, c)
	return c
}

func (t *counter) addCase(cr *CaseRecord) {
	c := t.get(cr.Member, outermost(cr.Result.Test.Container))
	c.cases = true
	c.total++
	if cr.Result.ReplayedFrom != 0 {
		// Replayed one by one: what counts when its outermost container reports nothing of its
		// own (a test file under a suite, a related run's other files).
		c.replayed++
	}
	switch cr.Result.Outcome {
	case protocol.TestFailed:
		c.fail++
	case protocol.TestAborted:
		c.fail++
		c.aborted++
	case protocol.TestSkipped:
		c.skip++
	default:
		c.pass++
	}
	if cr.Rerun {
		c.reruns++
	}
	c.ms += max(0, cr.Result.DurationMs)
}

func (t *counter) addContainer(cr *ContainerRecord) {
	if len(cr.Result.Container) > 1 {
		return // counted through its outermost container
	}
	t.last[t.get(cr.Member, cr.Result.Container)] = cr.Result // a rerun's result replaces the first
}

func (t *counter) result() []*containerCount {
	for _, c := range t.order {
		res, ok := t.last[c]
		if !ok {
			continue
		}
		notRun := res.ReplayedFrom != 0 || res.FromCache
		if !c.cases {
			if res.Tests == 0 && res.Failed > 0 {
				c.down = 1
				continue
			}
			c.total, c.fail, c.skip = res.Tests, res.Failed, res.Skipped
			c.pass = max(0, res.Tests-res.Failed-res.Skipped)
			if notRun {
				c.replayed = res.Tests
			} else {
				c.ms = max(0, res.DurationMs)
			}
			continue
		}
		if extra := res.Tests - c.total; extra > 0 {
			f := min(extra, max(0, res.Failed-c.fail))
			s := min(extra-f, max(0, res.Skipped-c.skip))
			c.fail += f
			c.skip += s
			c.pass += extra - f - s
			c.total = res.Tests
		}
		if notRun {
			// Its cases were reported one by one, as they passed in the earlier run.
			c.replayed = c.total
		}
	}
	return t.order
}

func outermost(c []string) []string {
	if len(c) > 1 {
		return c[:1]
	}
	return c
}

// totals sums the job's tests over its containers (see countTests).
func (a *accumulator) totals() *TestTotals {
	if len(a.cases) == 0 && len(a.containers) == 0 && (a.spill == nil || a.spill.caseEntries.n+a.spill.contEntries.n == 0) {
		return nil
	}
	t := &TestTotals{}
	t.Containers = len(a.outers)
	for _, c := range a.counts() {
		t.Total += c.total
		t.Failed += c.fail - c.aborted
		t.Aborted += c.aborted
		t.Skipped += c.skip
		t.Passed += c.pass
		t.Replayed += c.replayed
		t.PassedOnRerun += c.reruns
		t.FailedContainers += c.down
		t.DurationMs += c.ms
	}
	return t
}

// counts are the run's counts per outermost container: the spilled cases (in the order their
// containers first reported), then those kept whole and the containers' own results.
func (a *accumulator) counts() []*containerCount {
	if a.spill == nil {
		return countTests(a.cases, a.containers)
	}
	c := newCounter()
	a.spill.count(c)
	for i := range a.cases {
		c.addCase(&a.cases[i])
	}
	for i := range a.containers {
		c.addContainer(&a.containers[i])
	}
	return c.result()
}

func (a *accumulator) report() *TestReport {
	tr := &TestReport{Cases: a.cases, Containers: a.containers}
	if a.spill != nil {
		tr.spill = a.spill
		tr.Slow = a.spill.slow
		tr.counts = a.counts()
		tr.summarized = true
	}
	return tr
}

func exitCode(r *Record) int {
	switch r.Status {
	case protocol.JobSucceeded, protocol.JobDetached, "":
		return 0
	case protocol.JobCancelled:
		return 130
	}
	if r.Tests != nil && r.Tests.Failed+r.Tests.Aborted+r.Tests.FailedContainers > 0 {
		testsOnly := true
		for _, d := range r.Diagnostics {
			if d.Diagnostic.Severity == protocol.SeverityError && !isTestDiag(d) {
				testsOnly = false
				break
			}
		}
		for _, m := range r.Members {
			for _, s := range m.Steps {
				if s.Status == "failed" && !s.Tests {
					testsOnly = false
				}
			}
		}
		if testsOnly {
			return 4
		}
	}
	return 1
}

// clipBytes cuts s to at most n bytes on a UTF-8 boundary, marking the cut.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
