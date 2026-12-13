package journal

import (
	"slices"
	"strconv"
	"strings"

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
	if sel := rerunTests(rec, tr, failed); len(sel) > 0 {
		out.Tests = sel
		out.Command = "jk test -S " + strings.Join(sel, ",")
		return out
	}
	if out.Members < 2 {
		return nil
	}
	return out
}

// rerunTests are the selectors that run the failed members' failed tests and nothing else they
// need: nil when a failed member failed other than by its tests (a compile error, a test run that
// reported no failed case), or when the selectors would not fit a call. A case is named in its
// container (<container>#<case>) when every failed case sits in a container of one level; else
// each failed case's outermost container is named whole, as a selection crosses its containers
// with its cases.
func rerunTests(rec *Record, tr *TestReport, failed map[string]bool) []string {
	type sel struct{ container, cs string }
	var sels []sel
	seen := map[string]bool{}
	byCase := map[string]bool{}
	add := func(member string, t protocol.TestID) {
		if !failed[member] || len(t.Container) == 0 || t.Container[0] == "" {
			return
		}
		cs := t.Case
		if len(t.Container) > 1 {
			cs = ""
		}
		k := t.Container[0] + "#" + cs
		if seen[k] {
			return
		}
		seen[k] = true
		byCase[member] = true
		sels = append(sels, sel{t.Container[0], cs})
	}
	for _, c := range tr.Cases {
		if o := c.Result.Outcome; o == protocol.TestFailed || o == protocol.TestAborted {
			add(c.Member, c.Result.Test)
		}
	}
	for _, d := range rec.Diagnostics {
		if isError(d) && d.Diagnostic.Test != nil {
			add(normMember(d.Member), *d.Diagnostic.Test)
		}
	}
	for m := range failed {
		if !byCase[m] {
			return nil
		}
	}
	for _, d := range rec.Diagnostics {
		if isError(d) && !isTestDiag(d) && d.Diagnostic.Code != "cancelled" && (d.Member == "" || failed[normMember(d.Member)]) {
			return nil
		}
	}
	for _, m := range rec.Members {
		if !failed[m.Member] {
			continue
		}
		for _, s := range m.Steps {
			if s.Status == "failed" && !s.Tests {
				return nil
			}
		}
	}
	whole := slices.ContainsFunc(sels, func(s sel) bool { return s.cs == "" })
	var out []string
	for _, s := range sels {
		x := s.container
		if !whole {
			x += "#" + s.cs
		}
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(strings.Join(out, ",")) > rerunMaxCall {
		if whole {
			return nil
		}
		var containers []string
		for _, s := range sels {
			if !slices.Contains(containers, s.container) {
				containers = append(containers, s.container)
			}
		}
		if len(strings.Join(containers, ",")) > rerunMaxCall {
			return nil
		}
		return containers
	}
	return out
}

// rerunCall is the rerun's call as the build tool takes it, build(kind=test, tests=[…]); "" when
// there is none.
func rerunCall(r *protocol.Rerun) string {
	if len(r.Tests) == 0 {
		return ""
	}
	quoted := make([]string, len(r.Tests))
	for i, s := range r.Tests {
		quoted[i] = strconv.Quote(s)
	}
	return "build(kind=test, tests=[" + strings.Join(quoted, ",") + "])"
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
	sb.WriteString("Rerun only the failed tests: " + call + "; once they pass, run the same call again" + cache + ".")
	return sb.String()
}
