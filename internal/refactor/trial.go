package refactor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// A rename is kept only when it proves, whatever it renames. The proof is the compiler's for a
// symbol (the check build passes and its references are the planned ones) and the graph's for an
// anchor, which no compiler reads (the extractors read the new name at every planned site), and,
// when check is set, the edited members' tests passing. When the planned edits do not prove and
// uses matched by name only remain (the candidates), the rename tries once more with every
// candidate edited too and keeps that if it proves, its answer naming each site it took by name.
// When neither proves, every file is restored and the answer says why each failed. A run that was
// cancelled judged nothing: it is not tried again.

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
	// tests: the edited members' tests failed (what proves before them held).
	tests bool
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
	var b strings.Builder
	if f.detail != "" {
		b.WriteString("\n" + f.detail)
	}
	if f.tests {
		b.WriteString("\nIf these tests failed before the rename, rename again with check=false: the rename is then proven without them.")
	}
	return b.String()
}

// trial is a rename ready to write: its planned edits and moves, the candidates it may take,
// and how to prove the tree once written.
type trial struct {
	r       tools.RefactorRequest
	root    string
	members []graphsvc.Member
	edits   map[string][]Edit
	moves   []Move
	cands   []Candidate
	// prove proves the tree as written: edits are the planned ones with taken (candidates edited
	// too) among them.
	prove func(ctx context.Context, edits map[string][]Edit, taken []Candidate) (proof, error)
}

// outcome is a kept rename.
type outcome struct {
	taken   []Candidate // the candidates its edits include, when the planned edits alone did not prove
	first   failure     // why the planned edits alone did not prove, when taken
	checked string
	tests   string // the tests' sentence (with its leading space or newline), "" without check
}

// attempt writes t's planned edits and proves them; when that fails and candidates remain, it
// writes them with every candidate and proves that. It returns the kept rename, or the refusal
// that says why nothing was kept.
func (e *Engine) attempt(ctx context.Context, t trial) (outcome, error) {
	out, f, err := e.try(ctx, t, nil)
	if err != nil || f == nil {
		return out, err
	}
	if f.cancelled || len(t.cands) == 0 {
		return outcome{}, f.refusal()
	}
	e.log.Info("refactor: the planned edits did not prove, trying with the candidates", "address", t.r.Address, "candidates", len(t.cands), "why", f.why)
	out, f2, err := e.try(ctx, t, t.cands)
	if err != nil {
		return outcome{}, err
	}
	if f2 == nil {
		out.first = *f
		return out, nil
	}
	if f2.cancelled {
		return outcome{}, f2.refusal()
	}
	lines := candidateLines(t.cands)
	lines[0] = fmt.Sprintf("Matched by name only, edited in the second attempt and restored (%d):", len(t.cands))
	return outcome{}, refuse("Nothing was kept: %s; edited with the %d use%s matched by name only too, %s; so every file was restored.%s\n%s",
		f.why, len(t.cands), plural(len(t.cands)), f2.why, f2.trailer(), strings.Join(lines, "\n"))
}

// try writes t's edits with taken, proves them and, with check, runs the edited members' tests.
// Unless all of that holds, every file is restored and the failure says why.
func (e *Engine) try(ctx context.Context, t trial, taken []Candidate) (outcome, *failure, error) {
	edits := withTaken(t.edits, taken)
	u, err := apply(t.root, e.stateDir(t.root), edits, t.moves)
	if err != nil {
		return outcome{}, nil, err
	}
	e.keep(u)
	pr, err := t.prove(ctx, edits, taken)
	var tests string
	if err == nil && pr.ok && t.r.Check {
		tests, pr.fail, err = e.testEdited(ctx, t, touchedPaths(edits, t.moves))
		pr.ok = pr.fail.why == ""
	}
	if err != nil {
		if uerr := u.undo(); uerr != nil {
			return outcome{}, nil, fmt.Errorf("refactor: %w, and undoing the rename failed: %w", err, uerr)
		}
		return outcome{}, nil, err
	}
	if !pr.ok {
		if uerr := u.undo(); uerr != nil {
			return outcome{}, nil, fmt.Errorf("refactor: %s, and undoing it failed: %w", pr.fail.why, uerr)
		}
		if pr.fail.run != nil {
			pr.fail.detail = e.failText(ctx, *pr.fail.run)
		}
		return outcome{}, &pr.fail, nil
	}
	u.forget()
	return outcome{taken: taken, checked: pr.checked, tests: tests}, nil, nil
}

// testEdited runs the tests of the members whose files the rename edited: the sentence that says
// they passed or did not run, or the failure when they failed.
func (e *Engine) testEdited(ctx context.Context, t trial, touched []string) (string, failure, error) {
	ms := members(t.members, touched)
	test, err := e.job(ctx, tools.JobSpec{Kind: "test", Dir: t.r.Dir, Members: ms, Session: t.r.Session, Goal: t.r.Goal})
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return "", failure{}, err
		}
		return fmt.Sprintf(" The tests of %s did not run: %v.", strings.Join(ms, ", "), err), failure{}, nil
	case test.Success():
		n := 0
		if test.Tests != nil {
			n = test.Tests.Passed
		}
		return fmt.Sprintf(" Tests of %s: %d passed (build #%d).", strings.Join(ms, ", "), n, test.BuildNumber), failure{}, nil
	case test.Cancelled():
		return "", failure{why: fmt.Sprintf("the tests of %s were cancelled before they finished", strings.Join(ms, ", ")), run: &test, cancelled: true}, nil
	}
	return "", failure{why: fmt.Sprintf("the tests of %s failed (build #%d)", strings.Join(ms, ", "), test.BuildNumber), run: &test, tests: true}, nil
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
// did not prove.
func (o outcome) takenLines() []string {
	if len(o.taken) == 0 {
		return nil
	}
	lines := candidateLines(o.taken)
	lines[0] = fmt.Sprintf("Edited by name only (%d), as without them %s:", len(o.taken), o.first.why)
	return lines
}

// render is a kept rename's answer: the body lines, the sites taken by name, what proved it, the
// tests, and, when candidates are left to apply, notDone.
func (o outcome) render(body []string, left []Candidate, start time.Time, notDone string) string {
	var b strings.Builder
	for _, l := range body {
		b.WriteString(l + "\n")
	}
	for _, l := range o.takenLines() {
		b.WriteString(l + "\n")
	}
	fmt.Fprintf(&b, "Checked by JumpKick: %s (%s).%s", o.checked, since(start), o.tests)
	if len(left) > 0 {
		b.WriteString("\n" + notDone)
	}
	return b.String()
}
