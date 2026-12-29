package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// Exit codes a job's settle returns (the earlier client's Exit).
const (
	ExitOK          = 0
	ExitFailure     = 1
	ExitConfig      = 2
	ExitTestsFailed = 4
	ExitUsage       = 64
	ExitSoftware    = 70
	ExitInterrupted = 130
)

// Renderer turns one job's event stream into output. Event and Finish may be called from
// different goroutines; implementations lock.
type Renderer interface {
	// Event renders one job event.
	Event(e protocol.JobEvent)
	// Finish settles the run with its outcome, or with err when the submit failed before one
	// arrived, and returns the process exit code.
	Finish(outcome *protocol.JobOutcome, err error) int
}

// Options configure a job's renderer.
type Options struct {
	// Title is the plan name on the chip ("Build", "Test", "Run").
	Title string
	// Verb is the job's verb, which picks the settle line's words (build, test, run).
	Verb     string
	Decision output.Decision
	// Console carries the human streams (and the live region's frames, through Raw).
	Console *Console
	// Printer writes the machine stream when the decision is machine output.
	Printer *output.Printer
	// Verbose and Quiet are -v and -q.
	Verbose, Quiet bool
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Size is the terminal's size for the live region; term.CurrentSize when nil.
	Size func() term.Window
	// Status reports to the terminal (OSC 9;4 or 7501) from the live region; nil sends nothing.
	Status *TerminalStatus
	// NoTicker turns off the renderer's own animator or heartbeat goroutine; tests call Tick.
	NoTicker bool
	// Interrupted reports whether the user pressed Ctrl-C (the cancel was theirs).
	Interrupted func() bool
	// WindowTitle is the terminal title's base a live region keeps while it paints ("JumpKick -
	// Building shop..."); "" sets none. The caller has applied --no-osc.
	WindowTitle string
	// PeekOpen opens the process-output window (Ctrl-O) from the start (build-output = true).
	PeekOpen bool
	// Notify sends the desktop notification when the run settles; nil sends none.
	Notify *Notifier
}

// Suspender is a renderer that gives the terminal back while the process is stopped (Ctrl-Z) and
// takes it again on fg.
type Suspender interface {
	Suspend()
	Resume()
}

// NewRenderer picks the renderer the decision calls for: machine for -O jsonl, the live region
// on a live ANSI terminal, else append-only lines (with the plain progress cadence on a terminal
// under --no-ansi).
func NewRenderer(o Options) Renderer {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Size == nil {
		o.Size = term.CurrentSize
	}
	if o.Title == "" {
		o.Title = capitalize(o.Verb)
	}
	d := o.Decision
	if d.Machine {
		return newMachine(o)
	}
	if o.Verb == protocol.VerbDev {
		return newDev(o)
	}
	animate := d.Out.Terminal && !d.NoProgress && !o.Quiet && !o.Verbose
	if animate && d.Out.Live && d.Out.ANSI {
		return newLive(o)
	}
	return newAppend(o, animate && !d.Out.ANSI)
}

// Ticker is a renderer with a clock of its own (an animator, a heartbeat).
type Ticker interface {
	// Tick advances the renderer's clock-driven output once.
	Tick()
}

// startTicker calls tick every period until stop is closed.
func startTicker(period time.Duration, tick func()) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		t := time.NewTicker(period)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				tick()
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

// ---- settle ----

// rerunHint is the one hint a failed run leaves under its settle line: the command that runs only
// its failed tests (protocol.Rerun), when it fits a hint; "" otherwise and on a run that did not
// fail. The agent channels carry the rerun whole.
func rerunHint(o *protocol.JobOutcome) string {
	if o == nil || o.Status != protocol.JobFailed || o.Rerun == nil || o.Rerun.Command == "" {
		return ""
	}
	words := []string{"rerun only the failed tests: ", "rerun the failed tests: ", "rerun: "}
	if o.Rerun.Wider {
		words = []string{"rerun the failed tests and the cases beside them: ", "rerun these and more: ", "rerun: "}
	}
	for _, w := range words {
		if s := w + o.Rerun.Command; HintFits(s) {
			return s
		}
	}
	return ""
}

// settlement is how a run ends on screen: the wedge and the exit code.
type settlement struct {
	wedge Wedge
	code  int
}

// errorText is what a failed submit says: the daemon's message, or the transport's.
func errorText(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Message
	}
	return err.Error()
}

// errorExit is the exit code of a request that failed with err.
func errorExit(err error) int {
	if errors.Is(err, context.Canceled) {
		return ExitInterrupted
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		return codeExit(re.Code)
	}
	return ExitSoftware
}

func codeExit(c rpc.Code) int {
	switch c {
	case rpc.CodeRequestFailed, rpc.CodeDeadline, rpc.CodeQueueWait, rpc.CodeMemoryBudget, rpc.CodeDisk,
		rpc.CodeAlreadyRunning:
		return ExitFailure
	case rpc.CodeVersionSkew, rpc.CodeAuth, rpc.CodeInvalidParams:
		return ExitConfig
	case rpc.CodeRequestCancelled:
		return ExitInterrupted
	}
	return ExitSoftware
}

// took is the run's duration suffix.
func (r *Run) took(t Theme) string {
	d := r.elapsed()
	if r.outcome != nil && r.outcome.DurationMs > 0 {
		d = time.Duration(r.outcome.DurationMs) * time.Millisecond
	}
	return t.Took(d, r.suspendedMs)
}

// standalone reports whether the run is one project, not a workspace: it planned only the root.
func (r *Run) standalone() bool {
	return len(r.order) == 1 && r.order[0] == protocol.RootMember
}

// settle decides the closing wedge for the outcome (or the submit error).
func (r *Run) settle(t Theme, verb string, err error, byUser bool) settlement {
	if r.outcome == nil {
		if err == nil {
			err = errors.New("the daemon closed the job without an outcome")
		}
		if errors.Is(err, context.Canceled) {
			return settlement{CancelledWedge(t, r.Title, "job", true, r.took(t)), ExitInterrupted}
		}
		return settlement{FailedTo(t, r.Title, errorText(err)), errorExit(err)}
	}
	o := r.outcome
	s := r.settleOutcome(t, verb, byUser)
	if o.ExitCode != 0 {
		// The daemon decides the exit status when it says one.
		s.code = o.ExitCode
	}
	return s
}

func (r *Run) settleOutcome(t Theme, verb string, byUser bool) settlement {
	o := r.outcome
	switch o.Status {
	case protocol.JobCancelled:
		return settlement{CancelledWedge(t, r.Title, "job", byUser, r.took(t)), ExitFailure}
	case protocol.JobSucceeded, protocol.JobDetached:
		if verb == "run" {
			return settlement{WorkWedge(r.Title, r.successTail(t, verb)), ExitOK}
		}
		return settlement{OKWedge(r.Title, r.successTail(t, verb)), ExitOK}
	}
	failed := r.membersWith("failed")
	if len(failed) == 0 && o.Error != nil {
		return settlement{FailedTo(t, r.Title, o.Error.Message), codeExit(rpc.Code(o.Error.Code))}
	}
	// The failure names what failed: a member, a count of them, else the project (a job that
	// failed before any member ran), never the verb again ("Failed to build build").
	subject := "project"
	switch {
	case len(failed) == 1:
		subject = r.memberName(failed[0])
	case len(failed) > 1:
		subject = plural(len(failed), "member")
	}
	if n := len(r.membersWith("cancelled")); n > 0 {
		subject += "; " + fmt.Sprint(n) + " stopped"
	}
	if n := len(r.membersWith("skipped")); n > 0 {
		subject += "; " + fmt.Sprint(n) + " not built"
	}
	tail := subject + " " + r.took(t)
	if verb == "test" {
		tail = subject + " — failed " + r.took(t)
	}
	code := ExitFailure
	if r.testFailures > 0 && r.toolFailures == 0 {
		code = ExitTestsFailed
	}
	return settlement{FailedTo(t, r.Title, tail), code}
}

// membersWith is the finished members of that status.
func (r *Run) membersWith(status string) []string {
	var out []string
	for _, id := range r.finishOrder() {
		if r.members[id].status == status {
			out = append(out, id)
		}
	}
	return out
}

// finishOrder is the finished members, in plan order then any the plan did not name.
func (r *Run) finishOrder() []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range r.order {
		seen[id] = true
		if m := r.members[id]; m != nil && m.finished {
			out = append(out, id)
		}
	}
	for id, m := range r.members {
		if !seen[id] && m.finished {
			out = append(out, id)
		}
	}
	return out
}

// successTail is the green wedge's message: the fullest of its forms whose plain line ("jk: +
// Title > tail - took 12m 34s") holds PlainColumns, else its shortest (fitTail). What passed on
// identical inputs before is said so, never "up to date" or "cached": a reader takes those for
// not checked (bench series t6); the agents' channels carry the longer phrase and the counts.
func (r *Run) successTail(t Theme, verb string) string {
	switch verb {
	case "test":
		return r.fitTail(t, r.testTail)
	case "lock":
		return t.Paint("Dependencies locked", t.success()) + " " + r.took(t)
	case "publish":
		return t.Paint("Publish finished", t.success()) + " " + r.took(t)
	case "selftest":
		return t.Paint("Selftest passed", t.success()) + " " + r.took(t)
	}
	return r.fitTail(t, r.buildTail)
}

// PlainColumns is the widest a plain milestone line may be.
const PlainColumns = 80

// tailLevels is how many forms a tail composer has, the fullest first.
const tailLevels = 5

// fitTail is compose's fullest form (level 0 up to tailLevels-1) whose plain line under the run's
// title fits PlainColumns, in theme t; its shortest when none does.
func (r *Run) fitTail(t Theme, compose func(t Theme, level int) string) string {
	for level := 0; level < tailLevels-1; level++ {
		if utf8.RuneCountInString(PlainWedge(PlainCheck, r.Title, compose(Plain, level))) <= PlainColumns {
			return compose(t, level)
		}
	}
	return compose(t, tailLevels-1)
}

// buildTail is a build's success message (every level alike, fitTail): "Build successful. Built
// 3 members, 2 unchanged", "Build successful. Built before, same inputs".
func (r *Run) buildTail(t Theme, _ int) string {
	ok := t.Paint("Build successful", t.success())
	upToDate := "Built before, same inputs"
	count := func(n int) string {
		return t.Paint(fmt.Sprint(n), t.focused()) + " member" + map[bool]string{true: "", false: "s"}[n == 1]
	}
	built, checked := 0, 0
	for _, id := range r.finishOrder() {
		m := r.members[id]
		if m.status != "succeeded" {
			continue
		}
		if m.didWork {
			built++
		} else {
			checked++
		}
	}
	noop := r.outcome != nil && r.outcome.Noop != "" || built == 0
	if r.standalone() {
		if noop {
			return ok + ". " + upToDate + " " + r.took(t)
		}
		return ok + ". Built project " + r.took(t)
	}
	var frag string
	switch {
	case noop:
		frag = upToDate // "(N members checked)" after it would not fit a plain line
	default:
		frag = "Built " + count(built)
		if checked > 0 {
			frag += fmt.Sprintf(", %d unchanged", checked)
		}
	}
	return ok + ". " + frag + " " + r.took(t)
}

// testTail is the test verb's success message at level (fitTail): "Tests passed before, same
// inputs; 3 tests skipped", "Tests passed for 4 members, 2 before, same inputs". Where one member's
// tests ran in part, the tests are counted, not the members: "Tests passed: 3 ran, 5 before, same
// inputs". Level 1 counts
// skipped tests and reruns tersely, level 2 drops the member count, level 3 says only how many
// members passed before and calls a rerun flaky, level 4 leaves the skipped out beside a rerun
// (each member's line has them); a rerun is always said.
func (r *Run) testTail(t Theme, level int) string {
	count := func(n int) string {
		return t.Paint(fmt.Sprint(n), t.focused()) + " member" + map[bool]string{true: "", false: "s"}[n == 1]
	}
	n, served, total, kept, skipped, rerun := 0, 0, 0, 0, 0, 0
	stepsRan, stepsKept, mixed := 0, 0, false
	none := 0 // test containers that ran no test, though their tool passed them
	for _, id := range r.finishOrder() {
		m := r.members[id]
		none += m.ranNone
		if !m.hasTests || m.noTestRan() || m.testless() {
			continue
		}
		n++
		if m.testsServed() {
			served++
			kept += m.testsTotal
		} else {
			kept += m.testsKept
		}
		mixed = mixed || m.testsMixed()
		stepsRan += m.testStepsRan
		stepsKept += m.testStepsKept
		total += m.testsTotal
		skipped += m.testsSkipped
		rerun += m.testsRerun
	}
	switch {
	case n == 0 && none > 0: // the warning says why
		return "No test ran " + r.took(t)
	case n == 0:
		return "No tests to run"
	}
	skips := ""
	if skipped > 0 {
		if level == 0 {
			skips = "; " + plural(skipped, "test") + " skipped"
		} else {
			skips = fmt.Sprintf("; %d skipped", skipped)
		}
	}
	if served == 0 && skipped > 0 && skipped >= total {
		return "No test ran" + skips + " " + r.took(t)
	}
	lead := "Tests passed"
	if n > 1 && level < 2 && served < n {
		lead = "Tests passed for " + count(n)
	}
	switch {
	case mixed:
		ran, before := fmt.Sprint(total-kept), kept
		if kept == 0 || kept >= total { // a pack that reports no counts of one half
			ran, before = plural(stepsRan, "test step"), stepsKept
		}
		lead += ": " + t.Paint(ran, t.focused()) + " ran, " + t.Paint(fmt.Sprint(before), t.focused()) + " before"
		if level < 3 {
			lead += ", same inputs"
		}
	case served == 0:
	case served >= n:
		lead += " before, same inputs"
	case level < 3:
		lead += ", " + t.Paint(fmt.Sprint(served), t.focused()) + " before, same inputs"
	default:
		lead += ", " + count(served) + " before"
	}
	if rerun > 0 {
		// Never green silently: what passed only when run again is counted where the run is told.
		switch {
		case level == 0:
			skips += "; " + plural(rerun, "test container") + " passed only on a rerun"
		case level < 3:
			skips += fmt.Sprintf("; %d passed only on a rerun", rerun)
		case level == 3:
			skips += fmt.Sprintf("; %d flaky", rerun) // passed only on a rerun
		default:
			skips = fmt.Sprintf("; %d flaky", rerun) // the skipped are on the member lines
		}
	}
	if none > 0 {
		if level == 0 {
			skips += "; " + plural(none, "test container") + " ran no test"
		} else {
			skips += fmt.Sprintf("; %d ran no test", none)
		}
	}
	return lead + skips + " " + r.took(t)
}

// countBracket is "[01 of 16]": the numerator zero-padded to the total's width, the brackets
// dark gray.
func countBracket(t Theme, n, total int) string {
	w := len(fmt.Sprint(total))
	return t.Paint("[", t.darkGray()) + fmt.Sprintf("%0*d of %d", w, n, total) + t.Paint("]", t.darkGray())
}

// completionLine is a finished member's line: "✓ [01 of 16] name took 16ms", "✘ … — failed",
// "⊛ … — stopped", "⊛ … — not built" (what it needs failed or was stopped first; "— not
// finished" when some of its steps ended well).
func (r *Run) completionLine(t Theme, m *memberState, index int) string {
	total := max(r.planned, index)
	name := r.memberName(m.member)
	var b strings.Builder
	switch m.status {
	case "succeeded":
		b.WriteString(t.Paint(GlyphCheck, t.success()) + " " + countBracket(t, index, total) + " ")
		b.WriteString(t.Paint(name, t.success().CrossedOut()) + " ")
		if m.hasTests && m.testsServed() && !m.didWork && !m.testless() {
			before := "passed before, same inputs"
			switch {
			case m.noTestRan():
				before = "no test ran, same inputs as before"
			case m.testsTotal > 0:
				before = fmt.Sprintf("%d %s", m.testsTotal, before)
			}
			b.WriteString(t.Paint(before, t.midGray()) + " ")
		}
		wait := m.waitMs
		if wait < 1000 {
			wait = 0
		}
		b.WriteString(t.TookWaiting(time.Duration(m.durationMs)*time.Millisecond, wait))
	case "cancelled":
		b.WriteString(t.Paint(GlyphCancelled, t.midGray()) + " " + countBracket(t, index, total) + " ")
		b.WriteString(t.Paint(name, t.coordName()) + " " + t.Paint("— stopped", t.midGray()))
	case "skipped":
		b.WriteString(t.Paint(GlyphCancelled, t.midGray()) + " " + countBracket(t, index, total) + " ")
		left := "— not built"
		if m.began {
			left = "— not finished"
		}
		b.WriteString(t.Paint(name, t.coordName()) + " " + t.Paint(left, t.midGray()))
	default:
		b.WriteString(t.Paint(GlyphCross, t.errorStyle()) + " " + countBracket(t, index, total) + " ")
		b.WriteString(t.Paint(name, t.coordName()) + " " + t.Paint("— failed", t.errorStyle()))
	}
	return b.String()
}

// blocks keeps each member's printable block: diagnostics (and, when asked, process output) in
// arrival order, its failed tests grouped at the end.
type blocks struct {
	texts     map[int]protocol.Diagnostic
	lines     map[string][]string
	testFails map[string][]protocol.Diagnostic
}

func newBlocks() *blocks {
	return &blocks{texts: map[int]protocol.Diagnostic{}, lines: map[string][]string{}, testFails: map[string][]protocol.Diagnostic{}}
}

// diagnostic records d under member, filling a repeat's text from its first telling.
func (b *blocks) diagnostic(t Theme, name, member, step string, d protocol.Diagnostic) {
	if d.TextID > 0 {
		b.texts[d.TextID] = d
	}
	if d.SameAs > 0 {
		if first, ok := b.texts[d.SameAs]; ok {
			if d.Message == "" {
				d.Message = first.Message
			}
			if d.Stack == "" {
				d.Stack = first.Stack
			}
		}
	}
	if testFailure(d) {
		b.addTestFail(member, d)
		return
	}
	b.lines[member] = append(b.lines[member], RenderDiagnostic(t, name, step, d)...)
}

// testCase records a failed or aborted case as a test failure of member: a pack may report a
// failure only as its case (the Go pack does), or as a diagnostic too (one block entry per test).
func (b *blocks) testCase(member string, r protocol.TestResult) {
	if r.Outcome != protocol.TestFailed && r.Outcome != protocol.TestAborted {
		return
	}
	msg := r.Message
	if msg == "" {
		msg = string(r.Outcome)
	}
	test := r.Test
	b.addTestFail(member, protocol.Diagnostic{Severity: protocol.SeverityError, Code: "test-failure", Message: msg,
		Exception: r.Exception, Location: r.Location, Stack: r.Stack, Test: &test})
}

// addTestFail adds d to member's failed tests unless that test is there already.
func (b *blocks) addTestFail(member string, d protocol.Diagnostic) {
	if d.Test != nil {
		key := testKey(*d.Test)
		for _, f := range b.testFails[member] {
			if f.Test != nil && testKey(*f.Test) == key {
				return
			}
		}
	}
	b.testFails[member] = append(b.testFails[member], d)
}

func testKey(id protocol.TestID) string { return strings.Join(id.Container, "\x00") + "\x01" + id.Case }

func (b *blocks) output(member, line string) { b.lines[member] = append(b.lines[member], line) }

// take returns and forgets member's block.
func (b *blocks) take(t Theme, name, member string) []string {
	out := append(b.lines[member], RenderTestFailures(t, name, b.testFails[member])...)
	delete(b.lines, member)
	delete(b.testFails, member)
	return out
}
