package refactor

import (
	"context"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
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
	undone    restored // what undoing the attempt left
}

// buildFailure is the failure of a check build that did not pass after what ("the edits").
func (e *Engine) buildFailure(ctx context.Context, run tools.Run, what string) failure {
	if run.Cancelled() {
		return failure{why: fmt.Sprintf("the build after %s was cancelled before it finished", what), run: &run, cancelled: true}
	}
	return failure{why: "after " + what + " the build failed", run: &run}
}

// refusal is the answer when f is the last attempt's failure, its edits undone.
func (f failure) refusal() error {
	return &refusal{msg: fmt.Sprintf("Nothing was kept: %s, so %s%s.%s", f.why, f.undone.said(), f.after(), f.trailer()), undone: f.undone}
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
	// graph and seeds choose the tests a proven attempt runs (selectTests): the graph before the
	// change and the declarations it renames or re-parameterises. Without seeds the edited
	// members' tests run whole.
	graph *graph.Graph
	seeds []string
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
	// lead is the answer's first line when the tests did not finish (cut): that nothing was
	// verified by them, and the call that runs them.
	lead    string
	sel     testSel // the tests chosen
	subject string  // what changed, as asked (the address)
}

// graphUnread is the graph not being readable after a change that built and was kept.
type graphUnread struct{ err error }

func (g *graphUnread) Error() string {
	return "refactor: reading the graph after the change: " + g.err.Error()
}

func (g *graphUnread) Unwrap() error { return g.err }

// proven writes cs, the whole of what ("the move"), planned from v, and proves it: every member
// builds, and the graph after passes check (whose reason is a clause) and [checkedClean]. names are
// what a use of what changed spells: apart is what the proof says of the projects the build did not
// cover ([apartOf]). Else it is undone and the
// error says so. Where the build alone proves the change (buildProves), a graph that could not be
// read leaves it, and the error is a graphUnread.
func (e *call) proven(ctx context.Context, r tools.RefactorRequest, v graphsvc.View, cs []fileChange, what string, buildProves bool, names []string, check func(*graph.Graph) (bool, string)) (_ tools.Run, apart string, _ error) {
	for _, c := range cs {
		if d, ok := v.Digest(c.path); ok && d != graph.Digest(c.old) {
			return tools.Run{}, "", refuse("Nothing was edited: %s changed since its facts were read; build and ask again.", c.path)
		}
	}
	u, err := writer{}.write(v.Root, e.stateDir(v.Root), cs)
	if err != nil {
		return tools.Run{}, "", err
	}
	e.keep(u)
	run, err := e.build(ctx, r, nil)
	if err != nil {
		return run, "", undone(err, u.undo())
	}
	if !run.Success() {
		return run, "", e.notKept(ctx, run, what, u.undo())
	}
	var touched []string
	for _, c := range cs {
		if c.to != "" {
			touched = append(touched, c.to)
		} else {
			touched = append(touched, c.path)
		}
	}
	ok, why, apart, err := e.graphProof(ctx, r.Dir, v, touched, names, check)
	if err != nil {
		if !buildProves {
			return run, "", undone(err, u.undo())
		}
		u.forget()
		return run, "", &graphUnread{err}
	}
	if !ok {
		return run, "", refuse("Nothing was kept: the build passed, but %s, so %s.", why, u.undo().said())
	}
	u.forget()
	return run, apart, nil
}

// undone is err, what stopped a refactoring after its write, with what the undo left when it could
// not put every file back.
func undone(err error, r restored) error {
	if r.whole() {
		return err
	}
	return fmt.Errorf("refactor: %w; %s", err, r.said())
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
	// lead is the answer's first line when the tests did not finish ("" else).
	lead    string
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
func (e *call) attempt(ctx context.Context, t trial) (outcome, error) {
	a1, err := e.write(ctx, t, nil)
	if err != nil {
		return outcome{}, err
	}
	if !a1.proof.ok {
		f := a1.proof.fail
		if f.cancelled || len(t.cands) == 0 || !f.undone.whole() {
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
		return outcome{}, refuse("Nothing was kept: %s; edited with the %d use%s matched by name only too, %s; so %s.%s\n%s",
			f.why, len(t.cands), plural(len(t.cands)), f2.why, f2.undone.said(), f2.trailer(), strings.Join(lines, "\n"))
	}
	if !a1.tests.ran || a1.tests.passed || len(t.cands) == 0 {
		a1.u.forget()
		return e.kept(ctx, t, a1, "", ""), nil
	}
	// Proven, its tests red: the candidates may be what the tests need.
	e.log.Info("refactor: the tests failed after the planned edits, trying with the candidates", "address", t.r.Address, "candidates", len(t.cands))
	failed1 := fmt.Sprintf("the tests of %s failed (build #%d)", a1.tests.label, a1.tests.run.BuildNumber)
	n := fmt.Sprintf("%d use%s matched by name only", len(t.cands), plural(len(t.cands)))
	if changed, ok := a1.u.intact(); !ok {
		// Trying them means undoing the planned edits first, and with them what someone wrote since.
		a1.u.forget()
		return e.kept(ctx, t, a1, "", fmt.Sprintf("Not tried with the %s too, as %s changed while the tests ran.", n, strings.Join(firstN(changed, 5), ", "))), nil
	}
	if r := a1.u.undo(); !r.whole() {
		return outcome{}, refuse("Nothing was kept: the edits proved but %s, and undoing them to try the %s, %s.", failed1, n, r.said())
	}
	a2, err := e.write(ctx, t, t.cands)
	var ref *refusal
	if err != nil && !errors.As(err, &ref) {
		return outcome{}, err
	}
	var dropped string
	switch {
	case ref != nil:
		dropped = fmt.Sprintf("Not kept with the %s too: %s", n, ref.msg)
	case !a2.proof.ok && !a2.proof.fail.undone.whole():
		return outcome{}, a2.proof.fail.refusal()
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
		if r := a2.u.undo(); !r.whole() {
			return outcome{}, refuse("Nothing was kept: %s and undoing them, %s.", dropped, r.said())
		}
	}
	// Back to the planned edits, proven before: written again as they were.
	u, err := e.put(t, a1.edits)
	if err != nil {
		return outcome{}, fmt.Errorf("refactor: writing the planned edits again after the candidates did not help: %w", err)
	}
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

// put writes edits, t's or with candidates, with t's moves, new files and deletions.
func (e *call) put(t trial, edits map[string][]Edit) (*undoRec, error) {
	cs, err := changesOf(t.root, edits, t.moves, t.creates, t.deletes)
	if err != nil {
		return nil, err
	}
	u, err := writer{}.write(t.root, e.stateDir(t.root), cs)
	if err == nil {
		e.keep(u)
	}
	return u, err
}

// write writes t's edits with taken, proves them and, when proven and asked, runs the edited
// members' tests. Unless proven, it is undone before it returns.
func (e *call) write(ctx context.Context, t trial, taken []Candidate) (written, error) {
	edits := withTaken(t.edits, taken)
	u, err := e.put(t, edits)
	if err != nil {
		return written{}, err
	}
	w := written{u: u, edits: edits, taken: taken}
	w.proof, err = t.prove(ctx, edits, taken)
	if err == nil && w.proof.ok && t.tests() {
		w.tests, err = e.testEdited(ctx, t, touchedPaths(edits, t.moves))
	}
	if err != nil {
		return written{}, undone(err, u.undo())
	}
	if !w.proof.ok {
		w.proof.fail.undone = u.undo()
		if w.proof.fail.run != nil {
			w.proof.fail.detail = e.verdictIn(ctx, *w.proof.fail.run)
		}
	}
	return w, nil
}

// kept is the outcome of the attempt w left on disk: first is why the planned edits alone fell
// short when w took candidates, dropped the candidates tried and not kept. Its tests' verdict is
// read now, from the files as kept.
func (e *call) kept(ctx context.Context, t trial, w written, first, dropped string) outcome {
	edited, full := editedLines(t.root, w.edits, t.moves)
	e.rec.add("Edited, each file with its changed lines as it now reads:", full)
	out := outcome{taken: w.taken, first: first, checked: w.proof.checked, dropped: dropped,
		edited: edited, edits: w.edits}
	switch {
	case !t.tests():
		out.tests = testsNotRun(t.r.Op, t.move, callform.Of(ctx))
	default:
		out.tests = e.testsSaid(ctx, w.tests)
		out.lead = w.tests.lead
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

// testsSaid is what the chosen tests said, as the answer says it after its proof (a leading
// space, or a newline before a failed run's verdict): how many passed in how many containers that
// use what changed, and in how long, with the call that runs the rest; or which members' tests ran
// whole, and why.
func (e *Engine) testsSaid(ctx context.Context, ts tested) string {
	switch {
	case ts.note != "":
		return ts.note
	case ts.passed && ts.run.Tests != nil && ts.run.Tests.Total > 0:
		took := secs(ts.run.DurationMs)
		switch {
		case ts.sel.containers != nil:
			n, m := ts.run.Tests.Passed, len(ts.sel.containers)
			return fmt.Sprintf(" %d test%s in %d container%s that %s %s passed in %s (build #%d); the rest of the suite did not run: %s runs it.",
				n, plural(n), m, plural(m), use(m), ts.subject, took, ts.run.BuildNumber, callform.Of(ctx).AllTests())
		case ts.sel.whole != "":
			return fmt.Sprintf(" Every test of %s ran, as %s: %d passed in %s (build #%d).", ts.label, ts.sel.whole, ts.run.Tests.Passed, took, ts.run.BuildNumber)
		}
		return fmt.Sprintf(" Tests of %s: %d passed in %s (build #%d).", ts.label, ts.run.Tests.Passed, took, ts.run.BuildNumber)
	case ts.passed:
		return fmt.Sprintf(" No tests of %s ran (build #%d).", ts.label, ts.run.BuildNumber)
	}
	return fmt.Sprintf("\nThe tests of %s failed (the rename is kept: its proof holds, and a test may fail for a reason the rename did not cause):\n%s",
		ts.label, e.verdictIn(ctx, ts.run))
}

// use is the verb after n containers.
func use(n int) string {
	if n == 1 {
		return "uses"
	}
	return "use"
}

// secs is a run's wall as the answer says it ("7.9 s").
func secs(ms int64) string { return fmt.Sprintf("%.1f s", float64(ms)/1000) }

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

// testEdited runs the tests that reach the change (selectTests: the containers that use what it
// changed, or the edited members' tests whole when the graph links none), for at most the test
// deadline: past it the run is cancelled, and the answer's first line says the tests did not
// finish, with the call that runs them. A selection whose containers ran no test case falls back
// to the members' tests whole.
func (e *Engine) testEdited(ctx context.Context, t trial, touched []string) (tested, error) {
	sel := selectTests(t.graph, t.members, t.seeds, touched)
	ts, err := e.runTests(ctx, t, sel)
	if err == nil && sel.containers != nil && ts.ran && !ts.passed && ts.nFailed == 0 && (ts.run.Tests == nil || ts.run.Tests.Total == 0) {
		e.log.Info("refactor: the chosen containers ran no test, running the members' tests", "address", t.r.Address, "containers", sel.containers)
		ts, err = e.runTests(ctx, t, testSel{members: members(t.members, touched), whole: "the containers that use it ran no test"})
	}
	return ts, err
}

// runTests runs sel's tests for at most the test deadline.
func (e *Engine) runTests(ctx context.Context, t trial, sel testSel) (tested, error) {
	subject := t.r.Address
	label := strings.Join(sel.members, ", ")
	if label == "" || label == "." {
		label = "the workspace"
	}
	if sel.containers != nil {
		label = fmt.Sprintf("the %d test container%s that %s %s", len(sel.containers), plural(len(sel.containers)), use(len(sel.containers)), subject)
	}
	base := tested{label: label, sel: sel, subject: subject}
	spec := tools.JobSpec{Kind: "test", Dir: t.r.Dir, Members: sel.members, Tests: sel.containers, Session: t.r.Session, Goal: t.r.Goal, Env: t.r.Env}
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
			base.run, base.cut = run, true
			base.lead = cutLead(callform.Of(ctx), base, deadline)
			base.note = fmt.Sprintf(" The tests did not finish (build #%d): see the first line.", run.BuildNumber)
			return base, nil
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
		base.note = fmt.Sprintf(" The tests of %s did not run: %v.", label, err)
		return base, nil
	case test.Cancelled():
		base.run = test
		base.note = fmt.Sprintf(" The tests of %s were cancelled before they finished (build #%d).", label, test.BuildNumber)
		return base, nil
	}
	ts := base
	ts.ran, ts.passed, ts.run = true, test.Success(), test
	if !ts.passed {
		if test.Tests != nil {
			ts.nFailed = test.Tests.Failed + test.Tests.FailedContainers
		}
		if ft, ok := e.cfg.Journal.(failedTests); ok {
			ts.failed, _ = ft.FailedTests(ctx, test)
		}
	}
	return ts, nil
}

// cutLead is the first line of an answer whose tests ran past the deadline: that they did not
// finish, so they verify nothing, how far they got, and the one call that runs them.
func cutLead(form callform.Form, ts tested, deadline time.Duration) string {
	got := "no test had finished"
	if c := ts.run.Tests; c != nil && c.Passed+c.Failed > 0 {
		failed := "none failed"
		if c.Failed > 0 {
			failed = fmt.Sprintf("%d failed", c.Failed)
		}
		got = fmt.Sprintf("%d passed, %s so far", c.Passed, failed)
	}
	what, call := "the tests of "+ts.label, form.AllTests()
	switch {
	case ts.sel.containers != nil:
		what, call = ts.label, form.Tests(ts.sel.containers, callform.Suites{})
	case ts.sel.whole != "":
		what = fmt.Sprintf("every test of %s (as %s)", ts.label, ts.sel.whole)
	}
	limit := deadline.String()
	if deadline >= time.Second {
		limit = fmt.Sprintf("%.0f s", deadline.Seconds())
	}
	return fmt.Sprintf("Tests did NOT finish: %s ran past %s and were cancelled (build #%d; %s), so they verify nothing. To run them: %s.",
		what, limit, ts.run.BuildNumber, got, call)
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
	return []string{byNameLine(o.taken, "without them "+o.first)}
}

// render is a kept refactoring's answer: the body lines, the sites taken by name, what proved it,
// the tests, the candidates tried and dropped, and its closing line: notDone when candidates are
// left to apply, else done (each saying, after it, what was not searched).
func (o outcome) render(body []string, left []Candidate, start time.Time, notDone, done string) string {
	var b strings.Builder
	if o.lead != "" {
		b.WriteString(o.lead + "\n")
	}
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
