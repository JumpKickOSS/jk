package tui

import (
	"fmt"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// HeartbeatInterval is how long a plain run may stay silent while a stage runs before it says
// again where it is.
const HeartbeatInterval = 30 * time.Second

// BlockedAfter is how long a plain run whose every step waits says nothing of it.
const BlockedAfter = 5 * time.Second

// QuietTestsAfter is how long tests may say nothing (no result, no line) before a plain run says that
// they still run, and again while they stay so: they may be slow, or never end, which only a person can
// tell apart.
const QuietTestsAfter = time.Minute

// Lines a plain run prints about memory holds and suspends.
const (
	holdStartedLine = "JumpKick build paused - Waiting for system memory to become available..."
)

// appendRenderer prints lines and never moves the cursor: on a pipe, a file, under -v, -q or
// --no-progress, each member's block and completion line as the member finishes; on a terminal
// under --no-ansi (cadence) the "jk: * Build > …" progress lines too, with member blocks held for
// the settle as the live region holds them.
type appendRenderer struct {
	mu      sync.Mutex
	o       Options
	run     *Run
	t       Theme
	cadence bool
	blocks  *blocks

	deferred  []string
	held      heldNotes
	completed int
	done      bool
	stop      func()

	// The cadence's memory of what it already said (the earlier client's JkManagerPlainView).
	chromeStarted   bool
	progressStarted bool
	progressMode    bool
	etaAnnounced    bool
	lastSubject     string
	lastStatus      string
	lastPrinted     time.Time
	downloadsAt     time.Time

	// blockedAt is when the wait blockedFor was last told (tellBlocked).
	blockedAt  time.Time
	blockedFor string

	// quietAt is when tests that say nothing were last told (tellQuietTests).
	quietAt time.Time
}

func newAppend(o Options, cadence bool) *appendRenderer {
	a := &appendRenderer{o: o, run: NewRun(o.Title, o.Now), t: o.Console.OutTheme(), cadence: cadence, blocks: newBlocks()}
	if cadence {
		a.t = Plain
	}
	o.Console.Begin()
	if !o.Quiet && !o.NoTicker {
		a.stop = startTicker(time.Second, a.Tick)
	}
	return a
}

func (a *appendRenderer) println(s string) { a.o.Console.Out(s) }

// Event implements Renderer.
func (a *appendRenderer) Event(e protocol.JobEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done {
		return
	}
	ch := a.run.Apply(e)
	switch ev := e.(type) {
	case *protocol.DiagnosticEvent:
		if !humanSees(ev.Diagnostic.Severity, a.o.Verbose) {
			break
		}
		if ev.Member == "" {
			lines := RenderDiagnostic(a.t, "", ev.Step, ev.Diagnostic)
			if a.cadence {
				a.deferred = append(a.deferred, lines...)
			} else {
				a.println(joinLines(lines))
			}
			return
		}
		a.blocks.diagnostic(a.t, a.run.memberName(ev.Member), ev.Member, ev.Step, ev.Diagnostic)
	case *protocol.TestCase:
		a.blocks.testCase(ev.Member, ev.Result)
	case *protocol.Output:
		switch {
		case ev.Member == "" && ev.Step == "":
			if a.cadence && !a.o.Verbose {
				return
			}
			a.println(ev.Line)
		case a.o.Verbose:
			// A tool's own output is shown under -v; otherwise only a failed tool's (memberFinished).
			// The details transcript and -O jsonl keep every line.
			a.blocks.output(ev.Member, ev.Line)
		}
	case *protocol.Note:
		a.deferred = append(a.deferred, a.held.note(ev, a.o.Verbose)...)
	case *protocol.MemberFinished:
		a.memberFinished(ev)
	}
	if !a.cadence {
		return
	}
	switch ch {
	case changeStarted:
		a.printStarting()
	case changeETAKnown:
		a.emitETAKnown()
	case changeProgress:
		a.ensureProgressStarted()
	case changeStep:
		a.emitPhaseChange()
	case changeBuilt:
		if ev, ok := e.(*protocol.MemberFinished); ok {
			a.emitBuilt(a.run.memberName(ev.Member))
		}
	case changeHold:
		a.printPlain(holdStartedLine)
	case changeResume:
		if ev, ok := e.(*protocol.HoldEnded); ok {
			a.printPlain("JumpKick build resumed after " + ClockMillis(ev.HeldMs) + " on hold")
		}
		a.lastSubject, a.lastStatus = "", ""
	case changeSuspended:
		if ev, ok := e.(*protocol.ClockGap); ok {
			a.printPlain("JumpKick build suspended " + ClockMillis(ev.GapMs) + " - the machine slept or JumpKick was stopped")
		}
		a.lastSubject, a.lastStatus = "", ""
	case changeDownloads:
		a.onDownloads()
	}
}

func joinLines(lines []string) string {
	s := ""
	for i, l := range lines {
		if i > 0 {
			s += "\n"
		}
		s += l
	}
	return s
}

func (a *appendRenderer) memberFinished(ev *protocol.MemberFinished) {
	m := a.run.members[ev.Member]
	name := a.run.memberName(ev.Member)
	block := a.blocks.take(a.t, name, ev.Member)
	if m.status == "failed" && !a.o.Verbose {
		// No peek pane in plain mode: a failed tool's output is its only evidence.
		block = append(a.run.toolEvidence(ev.Member), block...)
	}
	if a.cadence {
		a.deferred = append(a.deferred, block...)
		return
	}
	var completion string
	if !a.run.standalone() {
		a.completed++
		completion = a.run.completionLine(a.t, m, a.completed)
	}
	if completion != "" {
		block = append(block, completion)
	}
	if len(block) > 0 {
		a.o.Console.Out(block...)
	}
}

// Tick implements Ticker: the plain heartbeat.
func (a *appendRenderer) Tick() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done {
		return
	}
	now := a.run.now()
	if a.tellBlocked(now) || a.tellQuietTests(now) || !a.cadence {
		return
	}
	if held := a.run.held(); held >= 0 {
		if now.Sub(a.lastPrinted) < HeartbeatInterval {
			return
		}
		a.printPlain(fmt.Sprintf("On hold %ds", held/time.Second))
		return
	}
	if !a.progressMode || !a.progressStarted || a.lastPrinted.IsZero() {
		return
	}
	if now.Sub(a.lastPrinted) < HeartbeatInterval {
		return
	}
	active := a.run.newestActive()
	if active == nil {
		return
	}
	status := a.currentStatus()
	switch status {
	case statusPrepare, statusDone, statusBuilt, statusStarting, "compiling", statusRunningTests:
		return
	}
	a.snapshot(a.percent(), status, false, a.currentSubject(), "", true)
}

// tellBlocked says what the run waits for, once every step of it that could run has waited for
// BlockedAfter (another run has what it needs), and again when that changes or a heartbeat later.
func (a *appendRenderer) tellBlocked(now time.Time) bool {
	w := a.run.blockedOn()
	if w == nil || a.run.held() >= 0 {
		a.blockedFor = ""
		return false
	}
	since := now.Sub(w.waitingSince)
	quiet := now.Sub(a.blockedAt)
	if since < BlockedAfter || a.blockedFor != "" && (quiet < BlockedAfter || a.blockedFor == w.waiting && quiet < HeartbeatInterval) {
		return a.blockedFor != ""
	}
	a.blockedAt, a.blockedFor = now, w.waiting
	line := PlainWedge(PlainPulse, a.run.Title, joinLabel(a.run.memberName(w.member),
		fmt.Sprintf("waiting %ds for %s", since/time.Second, stepWaitPhrase(w.waiting))))
	a.printPlain(clipPlain(line, 80))
	return true
}

// tellQuietTests says which tests have said nothing for QuietTestsAfter, and how long they have run.
func (a *appendRenderer) tellQuietTests(now time.Time) bool {
	w := a.run.quietTests()
	if w == nil || a.run.held() >= 0 || now.Sub(w.heardAt) < QuietTestsAfter {
		return false
	}
	if now.Sub(a.quietAt) < QuietTestsAfter {
		return true
	}
	a.quietAt = now
	told := func(d time.Duration) string { return ClockMillis(d.Milliseconds()) }
	tail := fmt.Sprintf("tests still running after %s", told(now.Sub(w.startedAt)))
	if w.heardAt.After(w.startedAt) {
		tail += ", silent for " + told(now.Sub(w.heardAt))
	} else {
		tail += ", silent so far"
	}
	a.printPlain(clipPlain(PlainWedge(PlainPulse, a.run.Title, joinLabel(a.run.memberName(w.member), tail)), 80))
	return true
}

func (a *appendRenderer) printStarting() {
	if a.chromeStarted {
		return
	}
	a.println(PlainWedge(PlainPulse, a.run.Title, statusStarting))
	a.chromeStarted = true
}

func (a *appendRenderer) ensureProgressStarted() {
	if a.progressStarted || !a.run.haveTotal {
		return
	}
	a.progressMode = true
	a.printStarting()
	status, subject := a.currentStatus(), a.currentSubject()
	if status == statusPrepare || a.run.newestActive() == nil {
		status = statusPrepare
		if subject == "" {
			subject = a.run.workspace()
		}
	}
	a.snapshot(0, status, false, subject, "", false)
}

func (a *appendRenderer) emitETAKnown() {
	if a.etaAnnounced {
		return
	}
	a.progressMode = true
	a.printStarting()
	root := a.run.workspace()
	if a.lastStatus != statusPrepare && a.run.newestActive() == nil && root != "" {
		a.snapshot(0, statusPrepare, false, root, "", false)
	}
	a.etaAnnounced = true
	a.snapshot(a.percent(), statusStart, false, root, "", false)
}

func (a *appendRenderer) emitPhaseChange() {
	a.progressMode = true
	a.printStarting()
	if a.run.haveETA {
		a.etaAnnounced = true
	}
	status := a.currentStatus()
	if status == statusPrepare || status == "compiling" || status == statusRunningTests {
		// Wait for "compiling N sources" / "running N tests" before the first line of those.
		return
	}
	a.snapshot(a.percent(), status, false, a.currentSubject(), "", false)
}

func (a *appendRenderer) emitBuilt(name string) {
	a.progressMode = true
	a.printStarting()
	a.snapshot(a.percent(), statusBuilt, false, name, "", false)
}

func (a *appendRenderer) onDownloads() {
	d := a.run.downloads
	if d == nil {
		return
	}
	if d.Settled >= d.Files && d.Files > 0 || (d.Files == 0 && d.Bytes == 0) {
		a.downloadsAt = time.Time{}
		return
	}
	now := a.run.now()
	if !a.downloadsAt.IsZero() && now.Sub(a.downloadsAt) < HeartbeatInterval {
		return
	}
	a.downloadsAt = now
	detail := fmt.Sprintf("%d/%d", d.Settled, d.Files)
	a.printStarting()
	a.println(PlainStatusLine(a.run.Title, "downloading "+detail+" · "+Size(d.Bytes), TailBare))
}

func (a *appendRenderer) printPlain(line string) {
	a.println(line)
	a.chromeStarted = true
	a.lastPrinted = a.run.now()
}

func (a *appendRenderer) snapshot(percent int, status string, doneLine bool, subject, detail string, force bool) {
	var line string
	if doneLine {
		line = PlainWedge(PlainPulse, a.run.Title, plainTail(subject, 100, "", statusDone, ""))
	} else {
		if !force && !a.shouldPrint(status, subject, detail) {
			return
		}
		line = PlainWedge(PlainPulse, a.run.Title, plainTail(subject, percent, a.etaClock(), status, detail))
	}
	a.lastSubject, a.lastStatus = subject, status
	a.println(line)
	a.chromeStarted, a.progressStarted = true, true
	a.lastPrinted = a.run.now()
}

func (a *appendRenderer) shouldPrint(status, subject, detail string) bool {
	if detail != "" {
		return true
	}
	return subject != a.lastSubject || !sameFamily(status, a.lastStatus)
}

// plainTail is "subject :: N% (ETA …) - status = detail".
func plainTail(subject string, percent int, eta, status, detail string) string {
	if status == "" {
		status = statusPrepare
	}
	tail := fmt.Sprintf("%d%%", percent)
	if eta != "" && status != statusPrepare && status != statusDone {
		tail += " (ETA " + eta + ")"
	}
	tail += " - " + status
	if detail != "" {
		tail += " = " + detail
	}
	return joinLabel(subject, tail)
}

func (a *appendRenderer) etaClock() string {
	rem := a.run.remaining()
	if rem < 0 {
		return ""
	}
	return a.run.etaText(rem, "-")
}

func (a *appendRenderer) percent() int {
	if !a.run.haveTotal {
		return 0
	}
	return Percent(a.run.done, a.run.total)
}

func (a *appendRenderer) currentStatus() string {
	if w := a.run.newestActive(); w != nil {
		if w.override != "" {
			return w.override
		}
		if w.remainingTests >= 0 {
			return runningTests(w.remainingTests)
		}
		return phaseStatus(w.phaseKey())
	}
	if a.run.phaseLabel != "" {
		return phaseStatus(a.run.phaseLabel)
	}
	return statusPrepare
}

func (a *appendRenderer) currentSubject() string {
	if w := a.run.newestActive(); w != nil {
		if w.member != "" {
			return a.run.memberName(w.member)
		}
		if w.message != "" {
			return w.message
		}
		return w.step
	}
	return a.run.workspace()
}

func (a *appendRenderer) printDone() {
	switch {
	case a.progressMode:
		a.printStarting()
		a.snapshot(100, statusDone, true, a.run.workspace(), "", false)
	case a.chromeStarted:
		a.println(PlainStatusLine(a.run.Title, "", TailPercentDone))
	}
}

// Finish implements Renderer.
func (a *appendRenderer) Finish(outcome *protocol.JobOutcome, err error) int {
	if a.stop != nil {
		a.stop()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.done {
		return ExitSoftware
	}
	a.done = true
	if outcome != nil && a.run.outcome == nil {
		o := *outcome
		a.run.outcome = &o
	}
	// Whatever a member never finished still has its block to show.
	for _, id := range a.run.order {
		if m := a.run.members[id]; m != nil && !m.finished {
			a.deferred = append(a.blocks.take(a.t, a.run.memberName(id), id), a.deferred...)
		}
	}
	if a.cadence {
		a.printDone()
	}
	byUser := a.o.Interrupted != nil && a.o.Interrupted()
	s := a.run.settle(a.t, a.o.Verb, err, byUser)
	var above []string
	for _, l := range a.deferred {
		if l != "" {
			above = append(above, l)
		}
	}
	above = append(above, a.held.settle(a.run.outcome)...)
	above = append(above, a.run.slowest.Lines(a.t)...)
	if len(above) > 0 {
		above = append(above, "")
	}
	a.o.Console.Out(append(above, s.wedge.Line(a.t, 0))...)
	if h := rerunHint(a.run.outcome); h != "" {
		a.o.Console.Hint(h)
	}
	a.o.Notify.finished(a.run, a.run.outcome)
	return s.code
}
