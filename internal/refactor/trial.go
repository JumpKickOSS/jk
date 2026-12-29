package refactor

import (
	"context"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/osfile"
)

// A rename is kept when it proves, whatever it renames, and restored when it does not. The proof
// is the compiler's for a symbol (the check build passes and its references are the planned ones)
// and the graph's for an anchor, which no compiler reads (the extractors read the new name at every
// planned site).
//
// A use matched by name only (a candidate) may be of anything of that name. That the project
// compiles with it edited says nothing of it: an unrelated literal compiles under any name. So the
// rename edits one unasked only where the compiler itself points at it: the planned edits do not
// compile, and an error is at that very place (pointed). Those alone are tried with the planned
// edits, then any the errors left point at, while each try points at another; the result is kept
// when it proves, naming each site it took by name. Every other candidate is left as written and
// listed, for the person to choose (also); where no try proves, every file is restored and the
// answer lists them.
//
// A rename or a move changes no behaviour the compiler does not see: the compile of every member
// it reaches is its whole proof, and no test runs. Uses matched by name only are what the compiler
// does not see; while any remain, the edited members' tests run after a proven attempt, under the
// test deadline, and the answer gives their verdict. A test may be red for a reason the rename did
// not cause, and says nothing of which use it needs, so its verdict neither undoes the rename nor
// edits a use. Asked (check), the tests run whatever remains. A change of parameters may change
// behaviour, but no selection of the tests it reaches is sound yet: they run only when asked, and
// its answer says so (testsNotRun).

// proof is what a prover found after the edits were written.
type proof struct {
	ok      bool
	checked string    // proven: what proved it, after "Checked by JumpKick: "
	fail    failure   // not proven
	run     tools.Run // the build, when one ran
	apart   string    // what checked ends with of what the build did not cover (apartOf, outsideOf)
	left    []string  // the files not read that write the name (outsideOf)
	// stood: the build failed as the tree without the change does, and no error is the change's.
	stood bool
	// unjudged is the scope of a failed build that no build of the tree without the change covers.
	unjudged *buildScope
}

// build is what checked says of the compiler's part: a build, and the steps it ran or did not.
func (p proof) build() string { return strings.TrimSuffix(p.checked, p.apart) }

// failure is why an attempt did not prove: a clause (after "Nothing was kept: ") and the failed
// run's verdict, if any, read once the files are restored (its source lines are theirs).
type failure struct {
	why, detail string
	run         *tools.Run // the failed run, whose verdict is the detail
	// cancelled: the run was cancelled before it judged anything; the answer says to ask again.
	cancelled bool
	at        []place  // where the compiler's errors are, in the tree as edited
	undone    restored // what undoing the attempt left
}

// place is where an error is in the tree as edited: a workspace-relative path, a 1-based line and
// byte column (0: the compiler did not say).
type place struct {
	path      string
	line, col int
}

// buildFailure is the failure of a check build that did not pass after what ("the edits").
func (e *Engine) buildFailure(ctx context.Context, run tools.Run, what string) failure {
	if run.Cancelled() {
		return failure{why: fmt.Sprintf("the build after %s was cancelled before it finished", what), run: &run, cancelled: true}
	}
	f := failure{why: "after " + what + " the build failed", run: &run}
	for _, x := range run.Findings {
		if x.Error && x.File != "" {
			f.at = append(f.at, place{path: x.File, line: x.Line, col: byteCol(x.File, x.Line, x.Col)})
		}
	}
	return f
}

// byteCol is col of file's line as a byte column, 0 where that is not sure: compilers count a tab,
// or a character of several bytes, each in its own way.
func byteCol(file string, line, col int) int {
	b, err := os.ReadFile(file)
	if err != nil || line < 1 {
		return 0
	}
	ls := strings.Split(string(b), "\n")
	if line > len(ls) || strings.ContainsFunc(ls[line-1], func(r rune) bool { return r == '\t' || r >= utf8.RuneSelf }) {
		return 0
	}
	return col
}

// verdictOf is f with what undoing the change left and the failed run's verdict, read once the files are back.
func (e *Engine) verdictOf(ctx context.Context, f failure, back restored) failure {
	f.undone = back
	if f.run != nil {
		f.detail = e.verdictIn(ctx, *f.run)
	}
	return f
}

// refusal is the answer when f is the last attempt's failure, its edits undone.
func (f failure) refusal() error {
	return &refusal{msg: fmt.Sprintf("Nothing was kept: %s, so %s%s.%s", f.why, f.undone.said(), f.after(), f.trailer())}
}

// refusalWith is refusal, with the uses matched by name only listed after it: the change may need
// some of them, and only the person can say which (a cancelled run judged nothing, and neither do
// they).
func (f failure) refusalWith(cands []Candidate, form callform.Form) error {
	if f.cancelled || len(cands) == 0 {
		return f.refusal()
	}
	lines := candidateLines(cands)
	return &refusal{msg: fmt.Sprintf("Nothing was kept: %s, so %s.%s\n%s\nThe compiler points at none of them; if the change needs some, name them in the same call: %s.",
		f.why, f.undone.said(), f.trailer(), strings.Join(lines, "\n"), form.Also("c1,c2"))}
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

// trial is a rename ready to write: its planned edits and moves, the candidates it may take where
// the compiler points at one, and what proves the tree once written.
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
	check check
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

// proven writes cs, the whole of a change planned from c.v, and proves it ([call.prove]); else it is
// undone and the error says so. Where the build alone proves the change (buildProves), a graph that
// could not be read leaves it, and the error is a graphUnread.
func (e *call) proven(ctx context.Context, r tools.RefactorRequest, cs []fileChange, buildProves bool, c check) (proof, error) {
	for _, f := range cs {
		if d, ok := c.v.Digest(f.path); ok && d != graph.Digest(f.old) {
			return proof{}, refuse("Nothing was edited: %s changed since its facts were read; build and ask again.", f.path)
		}
	}
	var ch changed
	for _, f := range cs {
		if f.to != "" {
			ch.paths = append(ch.paths, f.to)
		} else {
			ch.paths = append(ch.paths, f.path)
		}
	}
	u, pr, err := e.tried(ctx, r, c, ch, func() (*undoRec, error) { return writer{}.write(c.v.Root, e.stateDir(c.v.Root), cs) })
	if u == nil {
		return proof{}, err
	}
	var unread *graphUnread
	switch {
	case errors.As(err, &unread) && buildProves:
		u.forget()
		return pr, err
	case err != nil:
		return pr, undone(err, u.undo())
	case !pr.ok:
		return pr, e.verdictOf(ctx, pr.fail, u.undo()).refusal()
	}
	u.forget()
	return pr, nil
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
	taken   []Candidate // the candidates its edits include, each where the compiler pointed
	first   string      // why the planned edits alone did not prove, when taken
	checked string
	aside   []string // proof.left
	tests   string   // the tests' sentence or verdict (with its leading space or newline), or why none ran
	// lead is the answer's first line when the tests did not finish ("" else).
	lead string
	// edited is the edited files as the answer lists them (editedLines): their changed lines as
	// they now read when they are few, else each file's line numbers.
	edited []string
	// edits are the edits written, the candidates taken among them.
	edits map[string][]Edit
}

// attempt writes t's planned edits and proves them; where they do not prove, it tries them again
// with the candidates the compiler's errors point at, and those only, until a try proves or points
// at no other. It returns the kept rename, or the refusal that says why nothing was kept.
func (e *call) attempt(ctx context.Context, t trial) (outcome, error) {
	var taken []Candidate
	first := ""
	for {
		w, err := e.write(ctx, t, taken)
		if err != nil {
			return outcome{}, err
		}
		if w.proof.ok {
			w.u.forget()
			return e.kept(ctx, t, w, first), nil
		}
		f := w.proof.fail
		if f.cancelled || !f.undone.whole() {
			return outcome{}, f.refusal()
		}
		left := without(t.cands, taken)
		more := pointed(t.root, left, w.edits, t.moves, f.at)
		if len(more) == 0 {
			if len(taken) > 0 {
				f.why = fmt.Sprintf("%s; edited with the %d use%s matched by name only that the compiler pointed at (%s), %s",
					first, len(taken), plural(len(taken)), strings.Join(firstN(placesOf(taken), 5), ", "), f.why)
			}
			return outcome{}, f.refusalWith(left, callform.Of(ctx))
		}
		if first == "" {
			first = f.why
		}
		e.log.Info("refactor: the compiler points at uses matched by name only, trying with them", "address", t.r.Address, "uses", placesOf(more), "why", f.why)
		taken = append(taken, more...)
	}
}

// pointed are the candidates an error is at, edits and moves as written when it was reported: one
// on the error's line whose name the error's column is in, or just before it (a compiler may point
// at the dot or the quote before a name). An error that names a line alone points at a candidate
// only when nothing else of the change is on that line.
func pointed(root string, cs []Candidate, edits map[string][]Edit, moves []Move, at []place) []Candidate {
	var out []Candidate
	for _, x := range at {
		var on []Candidate
		hit := false
		for _, c := range cs {
			file := c.Path
			for _, m := range moves {
				if m.From == c.Path {
					file = m.To
				}
			}
			if c.Span.Start.Line != x.line || !isFile(root, x.path, file) {
				continue
			}
			on = append(on, c)
			from, to := shift(edits[c.Path], c.Span.Start).Col, shift(edits[c.Path], c.Span.End).Col
			if x.col > 0 && x.col >= from-1 && x.col < to {
				out, hit = append(out, c), true
			}
		}
		if x.col == 0 && !hit && len(on) == 1 && !slices.ContainsFunc(edits[on[0].Path], func(e Edit) bool { return e.Span.Start.Line == x.line }) {
			out = append(out, on[0])
		}
	}
	return distinct(out)
}

// isFile reports whether path (absolute, or relative to root) is root's file rel. A compiler may
// name a file by its real path where the workspace is reached through a link.
func isFile(root, path, rel string) bool {
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(filepath.Clean(path)) == rel
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	return path == abs || osfile.RealPath(path) == osfile.RealPath(abs)
}

// distinct is cs, each once.
func distinct(cs []Candidate) []Candidate {
	var out []Candidate
	for _, c := range cs {
		if !slices.ContainsFunc(out, c.same) {
			out = append(out, c)
		}
	}
	return out
}

// without is cs but for those of taken.
func without(cs, taken []Candidate) []Candidate {
	return slices.DeleteFunc(slices.Clone(cs), func(c Candidate) bool { return slices.ContainsFunc(taken, c.same) })
}

// placesOf are the places of cs, as "file:line".
func placesOf(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%s:%d", c.Path, c.Span.Start.Line))
	}
	return out
}

// put writes edits, t's or with candidates, with t's moves, new files and deletions.
func (e *call) put(t trial, edits map[string][]Edit) (*undoRec, error) {
	cs, err := changesOf(t.root, edits, t.moves, t.creates, t.deletes)
	if err != nil {
		return nil, err
	}
	return writer{}.write(t.root, e.stateDir(t.root), cs)
}

// wrote are the files t with edits writes, as they are named after it.
func (t trial) wrote(edits map[string][]Edit) []string {
	out := touchedPaths(edits, t.moves)
	return append(out, slices.Collect(maps.Keys(t.creates))...)
}

// write writes t's edits with taken, proves them and, when proven and asked, runs the edited
// members' tests. Unless proven, it is undone before it returns.
func (e *call) write(ctx context.Context, t trial, taken []Candidate) (written, error) {
	edits := withTaken(t.edits, taken)
	w := written{edits: edits, taken: taken}
	ch := changed{edits: edits, taken: taken, moves: t.moves, paths: t.wrote(edits)}
	var err error
	if w.u, w.proof, err = e.tried(ctx, t.r, t.check, ch, func() (*undoRec, error) { return e.put(t, edits) }); w.u == nil {
		return written{}, err
	}
	if err == nil && w.proof.ok && t.tests() {
		w.tests, err = e.testEdited(ctx, t, touchedPaths(edits, t.moves))
	}
	if err != nil {
		return written{}, undone(err, w.u.undo())
	}
	if !w.proof.ok {
		w.proof.fail = e.verdictOf(ctx, w.proof.fail, w.u.undo())
	}
	return w, nil
}

// kept is the outcome of the attempt w left on disk: first is why the planned edits alone did not
// prove when w took candidates. Its tests' verdict is read now, from the files as kept.
func (e *call) kept(ctx context.Context, t trial, w written, first string) outcome {
	edited, full := editedLines(t.root, w.edits, t.moves)
	e.rec.add("Edited, each file with its changed lines as it now reads:", full)
	out := outcome{taken: w.taken, first: first, checked: w.proof.checked, aside: w.proof.left,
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
	case len(t.cands) > len(w.taken):
		out.tests = " The tests ran, as uses matched by name only remain, which the compile does not prove." + out.tests
	case len(w.taken) > 0:
		out.tests = " The tests ran, as uses matched by name only were edited." + out.tests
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

// takenLines say which sites a kept rename took by name only, and why: the compiler pointed at
// each once the planned edits were made.
func (o outcome) takenLines() []string {
	if len(o.taken) == 0 {
		return nil
	}
	return []string{byNameLine(o.taken, "the compiler pointed at each when "+o.first)}
}

// render is a kept refactoring's answer: the body lines, the sites taken by name, what proved it,
// the tests, and its closing line: notDone when candidates are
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
	switch {
	case len(left) > 0:
		b.WriteString("\n" + notDone)
	case done != "":
		b.WriteString("\n" + done)
	}
	return b.String()
}
