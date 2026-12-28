package journal

import (
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/secrets"

	"jumpkick.build/jk/protocol"
)

// A failed run's next step (protocol.Rerun): how many members passed, which failed, and, where
// it saves time, the call that runs only the failed tests. Every channel says it from the one
// value: the outcome a client reads (-O jsonl, the terminal's hint), the agent verdict (MCP) and
// the results file.
//
// Measured on five Go members, one with a failed test (2026-12-13): after the fix the whole job
// and a job of the failed member alone took the same wall, 3.1 s, as the passing members replay
// from the cache (and the whole job after the member's was 12 ms). The failed test alone, in a
// member with four more 2 s tests, took 2.1 s against 10.1 s for its member's every test. So a
// call naming the failed members would cost a turn and save nothing: the words say to run the
// same call again, the passing members replaying; only failed tests that can be named get a
// call of their own, to iterate on before that.

// rerunVerbs are the verbs a rerun is suggested for: the jobs that judge the code.
var rerunVerbs = []string{"build", "test"}

const (
	rerunMaxCall  = 200 // bytes of selectors a call may name
	rerunMaxNames = 5   // failed members named in the sentence
)

// Rerun is a settled run's next step; nil when it did not fail, was cancelled or interrupted,
// failed with no member to blame, or ran one member and has no failed test to name.
func Rerun(rec *Record, tr *TestReport) *protocol.Rerun {
	if rec == nil || !slices.Contains(rerunVerbs, rec.Verb) {
		return nil
	}
	if tr == nil {
		tr = &TestReport{}
	}
	v := newView(rec, tr)
	if rec.Status != protocol.JobFailed || v.incomplete {
		return nil
	}
	out := &protocol.Rerun{Members: len(rec.Members)}
	failed := map[string]bool{}
	for _, m := range rec.Members {
		switch {
		case m.Status == "succeeded":
			out.Passed++
		case isFailedStatus(m.Status) && !v.stoppedMember(m):
			out.Failed = append(out.Failed, m.Member)
			failed[m.Member] = true
		}
	}
	if len(out.Failed) == 0 {
		return nil
	}
	if sel, wider := rerunTests(rec, tr, failed); len(sel) > 0 {
		out.Tests, out.Wider = sel, wider
		out.Command = callform.CLI.Tests(sel, rerunSuites(rec))
		return out
	}
	if out.Members < 2 {
		return nil
	}
	return out
}

// rerunTests are the selectors that run the failed members' failed tests and nothing else they
// need: nil when a failed member failed other than by its tests (a compile error, a test run that
// reported no failed case), when a failed case is one no selection reaches (its pack said so), or
// when the selectors would not fit a call. A case is named as its pack's selector says (a test
// file and the case in it, say); else in its container (<container>#<case>) when every failed case
// sits in a container of one level; else each failed case's outermost container is named whole,
// as a selection crosses its containers with its cases. wider says they run cases that did not fail
// too: the others of a container named whole, or of the template a failed invocation is of.
//
// The journal holds the run's events as they were masked. A name with a secret in it no longer selects
// what it named, and the secret is not said: a case whose name holds one is run with its whole
// container, and a container whose name does by nothing less than the same call.
func rerunTests(rec *Record, tr *TestReport, failed map[string]bool) (tests []string, wider bool) {
	type sel struct{ container, cs string }
	var sels []sel
	seen := map[string]bool{}
	byCase := map[string]bool{}
	unreached := false
	add := func(member string, t protocol.TestID, s *protocol.TestSelector) {
		if !failed[member] {
			return
		}
		var container, cs string
		switch {
		case s != nil && s.Container == "":
			unreached = true
			return
		case s != nil:
			container, cs = s.Container, s.Case
			wider = wider || cs != t.Case
		case len(t.Container) == 0 || t.Container[0] == "":
			return
		default:
			container, cs = t.Container[0], t.Case
			if len(t.Container) > 1 {
				cs = ""
				wider = true
			}
		}
		if strings.Contains(container, secrets.Mask) {
			unreached = true
			return
		}
		if strings.Contains(cs, secrets.Mask) {
			cs, wider = "", true
		}
		k := container + "#" + cs
		if seen[k] {
			return
		}
		seen[k] = true
		byCase[member] = true
		sels = append(sels, sel{container, cs})
	}
	// A diagnostic names a failed case by its id alone: its selector is its case record's.
	selectors := map[string]*protocol.TestSelector{}
	caseKey := func(member string, t protocol.TestID) string {
		return member + "\x00" + strings.Join(t.Container, "\x1f") + "\x00" + t.Case
	}
	for _, c := range tr.Cases {
		if o := c.Result.Outcome; o == protocol.TestFailed || o == protocol.TestAborted {
			add(c.Member, c.Result.Test, c.Result.Selector)
			if c.Result.Selector != nil {
				selectors[caseKey(c.Member, c.Result.Test)] = c.Result.Selector
			}
		}
	}
	for _, d := range rec.Diagnostics {
		if isError(d) && d.Diagnostic.Test != nil {
			m := normMember(d.Member)
			add(m, *d.Diagnostic.Test, selectors[caseKey(m, *d.Diagnostic.Test)])
		}
	}
	if unreached {
		return nil, false
	}
	for m := range failed {
		if !byCase[m] {
			return nil, false
		}
	}
	for _, d := range rec.Diagnostics {
		if isError(d) && !isTestDiag(d) && d.Diagnostic.Code != "cancelled" && (d.Member == "" || failed[normMember(d.Member)]) {
			return nil, false
		}
	}
	for _, m := range rec.Members {
		if !failed[m.Member] {
			continue
		}
		for _, s := range m.Steps {
			if s.Status == "failed" && !s.Tests {
				return nil, false
			}
		}
	}
	whole := slices.ContainsFunc(sels, func(s sel) bool { return s.cs == "" })
	var out []string
	for _, s := range sels {
		x := s.container
		if !whole {
			x += "#" + s.cs
		} else if s.cs != "" {
			wider = true
		}
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(strings.Join(out, ",")) > rerunMaxCall {
		if whole {
			return nil, false
		}
		var containers []string
		for _, s := range sels {
			if !slices.Contains(containers, s.container) {
				containers = append(containers, s.container)
			}
		}
		if len(strings.Join(containers, ",")) > rerunMaxCall {
			return nil, false
		}
		return containers, true
	}
	return out, wider
}

// rerunSuites are the suites the rerun of rec looks for its tests in: the ones rec's request chose.
// A selection finds a test only in the suites its run is of, and the journal knows a run's suites,
// not which of them a case belongs to; as every failed case ran in the run's, the same choice finds
// each again.
func rerunSuites(rec *Record) callform.Suites {
	if rec.Request == nil || rec.Request.Tests == nil {
		return callform.Suites{}
	}
	t := rec.Request.Tests
	return callform.Suites{Named: t.Suites, All: t.AllSuites, Guard: t.Guard}
}

// rerunCall is the call in form of r, rec's rerun: build(kind=test, tests=[…]) or jk test -S …, with
// the suites rec chose; "" when there is none, or form cannot say those suites.
func rerunCall(rec *Record, r *protocol.Rerun, form callform.Form) string {
	if len(r.Tests) == 0 {
		return ""
	}
	return form.Tests(r.Tests, rerunSuites(rec))
}

// rerunSentence says the rerun in words around call (the channel's form of it, "" for none),
// each member name through quote:
//
//	4 of 5 members passed; failed: beta. Rerun only the failed tests: <call>; once they pass,
//	run the same call again: passing members replay from the cache.
func rerunSentence(r *protocol.Rerun, call string, quote func(string) string) string {
	var sb strings.Builder
	if r.Members > 1 {
		sb.WriteString(strconv.Itoa(r.Passed) + " of " + strconv.Itoa(r.Members) + " members passed; failed: ")
		for i, m := range r.Failed {
			if i == rerunMaxNames {
				sb.WriteString(" +" + strconv.Itoa(len(r.Failed)-i) + " more")
				break
			}
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(quote(m))
		}
		sb.WriteString(". ")
	}
	cache := ""
	if r.Passed > 0 {
		cache = ": passing members replay from the cache"
	}
	if call == "" {
		sb.WriteString("After the fix, run the same call again" + cache + ".")
		return sb.String()
	}
	lead := "Rerun only the failed tests: "
	if r.Wider {
		lead = "Rerun the failed tests (the other cases of the same container or template run too): "
	}
	sb.WriteString(lead + call + "; once they pass, run the same call again" + cache + ".")
	return sb.String()
}
