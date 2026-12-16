package refactor

import (
	"context"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// A rename is kept when it proves, whatever it renames, and restored when it does not. The proof
// is the compiler's for a symbol (the check build passes and its references are the planned ones)
// and the graph's for an anchor, which no compiler reads (the extractors read the new name at every
// planned site). When the planned edits do not prove and uses matched by name only remain (the
// candidates), the rename tries once more with every candidate edited too, and keeps that if it
// proves, naming each site it took by name; when neither proves every file is restored and the
// answer says why each failed.
//
// A rename or a move changes no behaviour the compiler does not see: the compile of every member
// it reaches is its whole proof, and no test runs. Uses matched by name only (the candidates) are
// what the compiler does not see; while any remain, the edited members' tests run after a proven
// attempt, under the test deadline, and choose between the two attempts. They are not part of the
// proof (a test may be red for a reason the rename did not cause): when the planned edits prove
// but tests fail, the rename tries the candidates too; it keeps that attempt when its tests pass,
// or fail fewer of the same; else it keeps the planned edits, with their verdict, and says the
// candidates did not help. A cancelled run judged nothing: no second attempt follows it. Asked
// (check), the tests run whatever remains. A change of parameters may change behaviour, but no
// selection of the tests it reaches is sound yet: they run only when asked, and its answer says
// so (testsNotRun).

// proof is what a prover found after the edits were written.
type proof struct {
	ok      bool
	checked string  // proven: what proved it, after "Checked by JumpKick: "
	fail    failure // not proven
}

// failure is why an attempt did not prove: a clause (after "Nothing was kept: ") and the failed
// run's verdict, if any, read once the files are restored (its source lines are theirs).
type failure struct {
	why, detail string
	run         *tools.Run // the failed run, whose verdict is the detail
	// cancelled: the run was cancelled before it judged anything; the answer says to ask again,
	// and no second attempt is made.
	cancelled bool
}

// buildFailure is the failure of a check build that did not pass after what ("the edits").
func (e *Engine) buildFailure(ctx context.Context, run tools.Run, what string) failure {
	if run.Cancelled() {
		return failure{why: fmt.Sprintf("the build after %s was cancelled before it finished", what), run: &run, cancelled: true}
	}
	return failure{why: "after " + what + " the build failed", run: &run}
}

// refusal is the answer when f is the last attempt's failure and every file was restored.
func (f failure) refusal() error {
	return refuse("Nothing was kept: %s, so every file was restored%s.%s", f.why, f.after(), f.trailer())
}

// after is what the restored sentence adds: a cancelled run judged nothing.
func (f failure) after() string {
	if f.cancelled {
		return "; nothing says the edits are wrong, so ask again"
	}
	return ""
}

func (f failure) trailer() string {
	if f.detail == "" {
		return ""
	}
	return "\n" + f.detail
}

// trial is a rename ready to write: its planned edits and moves, the candidates it may take,
// and how to prove the tree once written.
type trial struct {
	r       tools.RefactorRequest
	root    string
	members []graphsvc.Member
	edits   map[string][]Edit
	moves   []Move
	// creates and deletes are the files the change writes new (path to text) and deletes.
	creates map[string]string
	deletes []string
	cands   []Candidate
	// literals: the edits include strings taken on the caller's word (also), whose text the
	// compile does not prove; the tests run.
	literals bool
	// move: the change moves a declaration or a file to another place (its answer says "a move").
	move bool
	// prove proves the tree as written: edits are the planned ones with taken (candidates edited
	// too) among them.
	prove func(ctx context.Context, edits map[string][]Edit, taken []Candidate) (proof, error)
}

// tests reports whether t's proven attempts run the edited members' tests: asked (check), uses
// matched by name only remain, or strings were edited, neither of which a compile proves.
func (t trial) tests() bool { return t.r.Check || len(t.cands) > 0 || t.literals }

// tested is what the edited members' tests said of an attempt.
type tested struct {
	ran     bool      // a test job ran to a verdict (passed or failed)
	passed  bool      // it passed
	run     tools.Run // its record
	label   string    // the members, for the answer
	failed  []string  // the failed tests (or members) by name, when the journal names them
	nFailed int       // how many tests failed, when it counts them
	note    string    // the sentence when no verdict came (did not run, cancelled)
	cut     bool      // they ran past the deadline and were cancelled
}

// written is one attempt on disk: its undo record, its proof and its tests.
type written struct {
	u     *undoRec
	edits map[string][]Edit
	taken []Candidate
	proof proof
	tests tested
}

// outcome is a kept rename.
type outcome struct {
	taken   []Candidate // the candidates its edits include, when the planned edits alone fell short
	first   string      // why the planned edits alone fell short, when taken
	checked string
	tests   string // the tests' sentence or verdict (with its leading space or newline), or why none ran
	dropped string // the candidates tried and not kept, and why ("" when none were)
	// edited is the edited files as the answer lists them (editedLines): their changed lines as
	// they now read when they are few, else each file's line numbers.
	edited []string
	// edits are the edits written, the candidates taken among them.
	edits map[string][]Edit
}

// attempt writes t's planned edits and proves them; when they do not prove, or their tests fail,
// and candidates remain, it tries them too. It returns the kept rename, or the refusal that says
// why nothing was kept.
func (e *Engine) attempt(ctx context.Context, t trial) (outcome, error) {
	a1, err := e.write(ctx, t, nil)
	if err != nil {
		return outcome{}, err
	}
	if !a1.proof.ok {
		f := a1.proof.fail
		if f.cancelled || len(t.cands) == 0 {
			return outcome{}, f.refusal()
		}
		e.log.Info("refactor: the planned edits did not prove, trying with the candidates", "address", t.r.Address, "candidates", len(t.cands), "why", f.why)
		a2, err := e.write(ctx, t, t.cands)
		if err != nil {
			return outcome{}, err
		}
		if a2.proof.ok {
			a2.u.forget()
			return e.kept(ctx, t, a2, f.why, ""), nil
		}
		f2 := a2.proof.fail
		if f2.cancelled {
			return outcome{}, f2.refusal()
		}
		lines := candidateLines(t.cands)
		lines[0] = fmt.Sprintf("Matched by name only, edited in the second attempt and restored (%d):", len(t.cands))
		return outcome{}, refuse("Nothing was kept: %s; edited with the %d use%s matched by name only too, %s; so every file was restored.%s\n%s",
			f.why, len(t.cands), plural(len(t.cands)), f2.why, f2.trailer(), strings.Join(lines, "\n"))
	}
	if !a1.tests.ran || a1.tests.passed || len(t.cands) == 0 {
		a1.u.forget()
		return e.kept(ctx, t, a1, "", ""), nil
	}
	// Proven, its tests red: the candidates may be what the tests need.
	e.log.Info("refactor: the tests failed after the planned edits, trying with the candidates", "address", t.r.Address, "candidates", len(t.cands))
	failed1 := fmt.Sprintf("the tests of %s failed (build #%d)", a1.tests.label, a1.tests.run.BuildNumber)
	if err := a1.u.undo(); err != nil {
		return outcome{}, fmt.Errorf("refactor: undoing the planned edits to try the candidates: %w", err)
	}
	a2, err := e.write(ctx, t, t.cands)
	if err != nil {
		return outcome{}, err
	}
	n := fmt.Sprintf("%d use%s matched by name only", len(t.cands), plural(len(t.cands)))
	var dropped string
	switch {
	case !a2.proof.ok:
		dropped = fmt.Sprintf("Edited with the %s too, %s; so they were not kept.", n, a2.proof.fail.why)
	case a2.tests.ran && (a2.tests.passed || fewer(a2.tests, a1.tests)):
		a2.u.forget()
		return e.kept(ctx, t, a2, failed1, ""), nil
	default:
		if a2.tests.ran {
			dropped = fmt.Sprintf("Edited with the %s too, the tests failed as they did without them (build #%d); so they were not kept.", n, a2.tests.run.BuildNumber)
		} else {
			dropped = fmt.Sprintf("Edited with the %s too, the tests did not give a verdict (%s); so they were not kept.", n, strings.TrimSuffix(strings.TrimSpace(a2.tests.note), "."))
		}
		if err := a2.u.undo(); err != nil {
			return outcome{}, fmt.Errorf("refactor: undoing the candidates, which did not help: %w", err)
		}
	}
	// Back to the planned edits, proven before: written again as they were.
	u, err := applyFiles(t.root, e.stateDir(t.root), a1.edits, t.moves, t.creates, t.deletes)
	if err != nil {
		return outcome{}, fmt.Errorf("refactor: writing the planned edits again after the candidates did not help: %w", err)
	}
	e.keep(u)
	u.forget()
	return e.kept(ctx, t, a1, "", dropped), nil
}

// fewer reports whether b's tests failed fewer than a's, and none that a's did not: the
// candidates fixed some and broke none. By name when the journal names them, else by count.
func fewer(b, a tested) bool {
	if len(a.failed) > 0 && len(b.failed) > 0 {
		for _, f := range b.failed {
			if !slices.Contains(a.failed, f) {
				return false
			}
		}
		return len(b.failed) < len(a.failed)
	}
	return b.nFailed > 0 && a.nFailed > 0 && b.nFailed < a.nFailed
}

// write writes t's edits with taken, proves them and, when proven and asked, runs the edited
// members' tests. Unless proven, every file is restored before it returns.
func (e *Engine) write(ctx context.Context, t trial, taken []Candidate) (written, error) {
	edits := withTaken(t.edits, taken)
	u, err := applyFiles(t.root, e.stateDir(t.root), edits, t.moves, t.creates, t.deletes)
	if err != nil {
		return written{}, err
	}
	e.keep(u)
	w := written{u: u, edits: edits, taken: taken}
	w.proof, err = t.prove(ctx, edits, taken)
	if err == nil && w.proof.ok && t.tests() {
		w.tests, err = e.testEdited(ctx, t, touchedPaths(edits, t.moves))
	}
	if err != nil {
		if uerr := u.undo(); uerr != nil {
			return written{}, fmt.Errorf("refactor: %w, and undoing the rename failed: %w", err, uerr)
		}
		return written{}, err
	}
	if !w.proof.ok {
		if uerr := u.undo(); uerr != nil {
			return written{}, fmt.Errorf("refactor: %s, and undoing it failed: %w", w.proof.fail.why, uerr)
		}
		if w.proof.fail.run != nil {
			w.proof.fail.detail = e.verdictIn(ctx, *w.proof.fail.run)
		}
	}
	return w, nil
}

// kept is the outcome of the attempt w left on disk: first is why the planned edits alone fell
// short when w took candidates, dropped the candidates tried and not kept. Its tests' verdict is
// read now, from the files as kept.
func (e *Engine) kept(ctx context.Context, t trial, w written, first, dropped string) outcome {
	out := outcome{taken: w.taken, first: first, checked: w.proof.checked, dropped: dropped,
		edited: editedLines(t.root, w.edits, t.moves), edits: w.edits}
	switch {
	case !t.tests():
		out.tests = testsNotRun(t.r.Op, t.move, callform.Of(ctx))
	default:
		out.tests = e.testsSaid(ctx, w.tests)
	}
	switch {
	case t.r.Check || !t.tests():
	case len(t.cands) > 0:
		out.tests = " The tests ran, as uses matched by name only remain, which the compile does not prove." + out.tests
	default:
		out.tests = stringsTested + out.tests
	}
	return out
}

// stringsTested says why tests ran after strings were edited.
const stringsTested = " The tests ran, as strings were edited, which the compile does not prove."

// testsSaid is what the edited members' tests said, as the answer says it after its proof (a
// leading space, or a newline before a failed run's verdict).
func (e *Engine) testsSaid(ctx context.Context, ts tested) string {
	switch {
	case ts.note != "":
		return ts.note
	case ts.passed && ts.run.Tests != nil && ts.run.Tests.Total > 0:
		return fmt.Sprintf(" Tests of %s: %d passed (build #%d).", ts.label, ts.run.Tests.Passed, ts.run.BuildNumber)
	case ts.passed:
		return fmt.Sprintf(" No tests of %s ran (build #%d).", ts.label, ts.run.BuildNumber)
	}
	return fmt.Sprintf("\nThe tests of %s failed (the rename is kept: its proof holds, and a test may fail for a reason the rename did not cause):\n%s",
		ts.label, e.verdictIn(ctx, ts.run))
}

// testsNotRun is the clause a kept refactoring's proof line ends with when no test ran: that the
// proof is whole (a rename or a move changes no behaviour the compiler does not see), or that it
// is not (a change of parameters may change behaviour), and the call that runs them.
func testsNotRun(op string, move bool, form callform.Form) string {
	switch {
	case op == "signature":
		return " Tests not run: a change of parameters may change behaviour; " + form.AllTests() + " runs them."
	case op == "move" || move:
		return " Tests not run: a move needs only the proof above; " + form.AllTests() + " runs them."
	}
	return " Tests not run: a rename needs only the proof above; " + form.AllTests() + " runs them."
}

// DefaultTestDeadline is how long a refactoring's tests may run inside its call: past it they are
// cancelled, and the answer says what was proven (the compile) and how to run them.
const DefaultTestDeadline = 90 * time.Second

// testDeadline is the engine's deadline for a refactoring's tests.
func (e *Engine) testDeadline() time.Duration {
	if e.cfg.TestDeadline > 0 {
		return e.cfg.TestDeadline
	}
	return DefaultTestDeadline
}

// testEdited runs the tests of the members whose files the rename edited, for at most the test
// deadline: past it the run is cancelled and its answer says so, with the call that runs them.
func (e *Engine) testEdited(ctx context.Context, t trial, touched []string) (tested, error) {
	ms := members(t.members, touched)
	label := strings.Join(ms, ", ")
	if label == "" || label == "." {
		label = "the workspace"
	}
	spec := tools.JobSpec{Kind: "test", Dir: t.r.Dir, Members: ms, Session: t.r.Session, Goal: t.r.Goal, Env: t.r.Env}
	id, err := e.cfg.Jobs.Submit(ctx, spec)
	var test tools.Run
	if err == nil {
		deadline := e.testDeadline()
		wctx, cancel := context.WithTimeout(ctx, deadline)
		err = e.cfg.Jobs.Wait(wctx, id)
		cancel()
		if err != nil && ctx.Err() == nil && wctx.Err() != nil {
			// Past the deadline: cancel the run and wait for its record.
			if _, cerr := e.cfg.Jobs.Cancel(ctx, id); cerr != nil {
				return tested{}, cerr
			}
			if err := e.cfg.Jobs.Wait(ctx, id); err != nil {
				return tested{}, err
			}
			run, _, _ := e.cfg.Journal.FindJob(ctx, id)
			return tested{label: label, run: run, cut: true, note: fmt.Sprintf(" The tests of %s ran past %s and were cancelled (build #%d): they prove nothing either way. To run them: %s.",
				label, deadline.Round(time.Second), run.BuildNumber, callform.Of(ctx).AllTests())}, nil
		}
		if err == nil {
			var ok bool
			test, ok, err = e.cfg.Journal.FindJob(ctx, id)
			if err == nil && !ok {
				err = fmt.Errorf("refactor: job %d has no record", id)
			}
		}
	}
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return tested{}, err
		}
		return tested{label: label, note: fmt.Sprintf(" The tests of %s did not run: %v.", label, err)}, nil
	case test.Cancelled():
		return tested{label: label, run: test, note: fmt.Sprintf(" The tests of %s were cancelled before they finished (build #%d).", label, test.BuildNumber)}, nil
	}
	ts := tested{ran: true, passed: test.Success(), run: test, label: label}
	if !ts.passed {
		if test.Tests != nil {
			ts.nFailed = test.Tests.Failed
		}
		if ft, ok := e.cfg.Journal.(failedTests); ok {
			ts.failed, _ = ft.FailedTests(ctx, test)
		}
	}
	return ts, nil
}

// failedTests is a journal that names a failed run's failed tests (or, where no test failed,
// its failed members), as a rerun of only them takes them.
type failedTests interface {
	FailedTests(ctx context.Context, r tools.Run) ([]string, error)
}

// verdictIn is a run's verdict inside a rename's answer: its next step names the build or the
// tests to run again, never "the same call", which there would read as the rename.
func (e *Engine) verdictIn(ctx context.Context, run tools.Run) string {
	again := "build again"
	if run.Kind == "test" {
		again = "run the tests again"
	}
	return strings.ReplaceAll(e.failText(ctx, run), "run the same call again", again)
}

// settled is cs as the files read once edits (as written) and moves are: each span's columns moved
// by the edits before it on its line, a moved file's path its new one, its line as it now reads.
// A candidate on a line the rename edited is applied later (also) only while that line still reads
// so.
func settled(root string, cs []Candidate, edits map[string][]Edit, moves []Move) []Candidate {
	fs := newFiles(root)
	out := slices.Clone(cs)
	for i, c := range out {
		es := edits[c.Path]
		c.Span.Start, c.Span.End = shift(es, c.Span.Start), shift(es, c.Span.End)
		for _, m := range moves {
			if m.From == c.Path {
				c.Path = m.To
			}
		}
		if l, ok := fs.line(c.Path, c.Span.Start.Line); ok {
			c.Line = l
		}
		out[i] = c
	}
	return out
}

// withTaken is edits with the candidates taken edited too, each file's sorted.
func withTaken(edits map[string][]Edit, taken []Candidate) map[string][]Edit {
	if len(taken) == 0 {
		return edits
	}
	out := maps.Clone(edits)
	for p, es := range out {
		out[p] = slices.Clone(es)
	}
	for _, c := range taken {
		out[c.Path] = append(out[c.Path], Edit{Path: c.Path, Span: c.Span, Old: c.Old, New: c.New})
	}
	for p := range out {
		sortEdits(out[p])
	}
	return out
}

// takenLines say which sites a kept rename took by name only, and why: the planned edits alone
// fell short.
func (o outcome) takenLines() []string {
	if len(o.taken) == 0 {
		return nil
	}
	lines := candidateLines(o.taken)
	lines[0] = fmt.Sprintf("Edited by name only (%d), as without them %s:", len(o.taken), o.first)
	return lines
}

// render is a kept refactoring's answer: the body lines, the sites taken by name, what proved it,
// the tests, the candidates tried and dropped, and its closing line: notDone when candidates are
// left to apply, else done (each saying, after it, what was not searched).
func (o outcome) render(body []string, left []Candidate, start time.Time, notDone, done string) string {
	var b strings.Builder
	for _, l := range body {
		b.WriteString(l + "\n")
	}
	for _, l := range o.takenLines() {
		b.WriteString(l + "\n")
	}
	fmt.Fprintf(&b, "Checked by JumpKick: %s (%s).%s", o.checked, since(start), o.tests)
	if o.dropped != "" {
		b.WriteString("\n" + o.dropped)
	}
	switch {
	case len(left) > 0:
		b.WriteString("\n" + notDone)
	case done != "":
		b.WriteString("\n" + done)
	}
	return b.String()
}
