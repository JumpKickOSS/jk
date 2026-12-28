package pack

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// A run of tests is green only when all of it that was to run has said that it ended. A pack says
// what has not as an aborted case (protocol.TestAborted): a test, or what stands for the tests an
// engine, a file or a process was to run. Its tool's own success says less: a tool that a test ends
// with status 0 has succeeded, too. The rule is here alone, for every pack: a run whose tool
// succeeded is red for an aborted case, and for a report that cannot be read.

// CodeTestFailuresIgnored is the code of failed tests that their tool let pass.
const CodeTestFailuresIgnored = "core:test-failures-ignored"

// unended is what a run said that keeps it from being green whatever its tool said.
type unended struct {
	cases  []unendedCase
	unread string // why a report of the run could not be read
}

type unendedCase struct{ id, why string }

// settled notes a case's result: the last one counts, so a case run again after its process died is
// no longer in the way.
func (u *unended) settled(r protocol.TestResult) {
	id := caseID(r.Test)
	i := slices.IndexFunc(u.cases, func(c unendedCase) bool { return c.id == id })
	switch why, _, _ := strings.Cut(r.Message, "\n"); {
	case r.Outcome != protocol.TestAborted && i >= 0:
		u.cases = slices.Delete(u.cases, i, i+1)
	case r.Outcome == protocol.TestAborted && i < 0:
		u.cases = append(u.cases, unendedCase{id, why})
	}
}

// caseID is a case's name in a run: its containers and itself.
func caseID(t protocol.TestID) string {
	return strings.Join(append(slices.Clone(t.Container), t.Case), " > ")
}

// err is why the run is no pass; nil when all of it ended.
func (u *unended) err(step string) error {
	switch {
	case u.unread != "":
		return fmt.Errorf("%s: its results could not be read, so nothing says its tests passed: %s", step, u.unread)
	case len(u.cases) == 0:
		return nil
	}
	first := u.cases[0]
	why := cmp.Or(first.why, "it never said that it ended")
	if more := len(u.cases) - 1; more > 0 {
		why += fmt.Sprintf(" (and %d more)", more)
	}
	return fmt.Errorf("%s: the tests did not run to their end: %s: %s", step, first.id, why)
}

// ranWhole is why a test action whose tool succeeded is no pass; nil when it is one. unread is why a
// report could not be read, if one could not. Failed tests the tool let pass (an ignored failure)
// keep its verdict, and are said.
func (x *Executor) ranWhole(pa *PlannedAction, w *testWatch, unread error) error {
	w.mu.Lock()
	u := unended{cases: slices.Clone(w.unended.cases), unread: w.unended.unread}
	var ignored []string
	for _, name := range w.order {
		if o := w.outers[name]; len(o.red) > 0 {
			ignored = append(ignored, name)
		}
	}
	w.mu.Unlock()
	if unread != nil {
		u.unread = unread.Error()
	}
	if err := u.err(pa.ID); err != nil {
		return err
	}
	if len(ignored) > 0 {
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityWarning, Code: CodeTestFailuresIgnored,
			Message: "tests failed, and their tool is set to pass all the same: " + joinNames(ignored)}})
	}
	return nil
}
