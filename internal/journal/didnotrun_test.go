package journal

import (
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/protocol"
)

// TestContainersThatDidNotRun: a package that does not compile fails with no test known of it. It
// is said apart, in every channel, and is no failure out of the tests that ran.
func TestContainersThatDidNotRun(t *testing.T) {
	const s = "go:test"
	down := func(name string) ContainerRecord {
		return ContainerRecord{Member: ".", Step: s, Result: protocol.TestContainerResult{Container: []string{name}, Failed: 1}}
	}
	for _, c := range []struct {
		name       string
		tr         *TestReport
		total      TestTotals
		headline   string
		results    []string
		notResults []string
	}{
		{"beside failures", &TestReport{
			Cases: []CaseRecord{
				{Member: ".", Step: s, Result: tc("p/a", "T1", protocol.TestFailed, 1)},
				{Member: ".", Step: s, Result: tc("p/a", "T2", protocol.TestPassed, 1)},
			},
			Containers: []ContainerRecord{{Member: ".", Step: s, Result: protocol.TestContainerResult{Container: []string{"p/a"}, Tests: 2, Failed: 1}}, down("p/b"), down("p/c")},
		}, TestTotals{Total: 2, Passed: 1, Failed: 1, FailedContainers: 2},
			"1 of 2 failed, 2 test containers did not run",
			[]string{"**1 failed** · 1 passed (2 total) · **2 test containers did not run**", "**50%** pass rate · **1 failure** out of **2** tests · **2 test containers did not run**", "| p/b (did not run) | 0 | 0 | 0 | 0 |"}, []string{"3 failed"}},
		{"alone", &TestReport{Containers: []ContainerRecord{down("p/b")}},
			TestTotals{FailedContainers: 1}, "1 error, 1 test container did not run",
			[]string{"**1 test container did not run**"}, []string{"1 failed", "100%"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := record(protocol.JobFailed, []MemberRecord{member(".", "failed", 5, StepRecord{Step: s, Status: "failed", Tests: true})},
				[]DiagRecord{diag(protocol.SeverityError, ".", s, "go:compile", "undefined: x")})
			r.Verb = "test"
			a := &accumulator{cases: c.tr.Cases, containers: c.tr.Containers}
			tot := a.totals()
			if tot == nil {
				t.Fatal("no totals")
			}
			r.Tests = tot
			got := TestTotals{Total: tot.Total, Passed: tot.Passed, Failed: tot.Failed, FailedContainers: tot.FailedContainers}
			if got != c.total {
				t.Errorf("totals %+v, want %+v", got, c.total)
			}
			if code := exitCode(r); code != 1 {
				t.Errorf("exit code %d", code)
			}
			md := render(r, c.tr)
			mustContain(t, md, c.results...)
			mustNotContain(t, md, c.notResults...)
			mustContain(t, AgentVerdict(r, c.tr, callform.CLI), c.headline)
		})
	}
}

// A container the tool passed with no test of it run is a warning in the verdict and the results,
// which say of the run that no test ran, a replay too, and count it beside the tests that did.
func TestContainersThatRanNoTest(t *testing.T) {
	const s, text = "go:test", "no test of p/idle ran: it ended first"
	passed := &TestReport{Cases: []CaseRecord{{Member: ".", Step: s, Result: tc("p/a", "T1", protocol.TestPassed, 1)}}}
	for _, c := range []struct {
		name          string
		tr            *TestReport
		noop          string
		verdict, md   []string
		never, neverM []string
	}{
		{"nothing ran", &TestReport{}, "", []string{"no test ran", text}, []string{"**none ran**", text}, []string{agentAllProven, "FAIL"}, []string{agentAllProven}},
		{"nothing ran, replayed", &TestReport{}, "up to date", []string{"no test ran", agentNoneAgain, text}, []string{"**none ran**", agentNoneAgain, text}, []string{agentAllProven, "FAIL"}, []string{agentAllProven}},
		{"beside one that ran", passed, "", []string{"1 test passes", text}, []string{"**1 test container ran no test**", text}, []string{"no test ran", "FAIL"}, []string{"none ran"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := diag(protocol.SeverityWarning, ".", s, "go"+protocol.NoTestRanSuffix, text)
			w.Diagnostic.Test = &protocol.TestID{Container: []string{"p/idle"}}
			status := "succeeded"
			if c.noop != "" {
				status = "cached"
			}
			r := record(protocol.JobSucceeded, []MemberRecord{member(".", "succeeded", 5, StepRecord{Step: s, Status: status, Tests: true})}, []DiagRecord{w})
			r.Verb, r.Noop = "test", c.noop
			r.Tests = (&accumulator{cases: c.tr.Cases}).totals()
			v := AgentVerdict(r, c.tr, callform.CLI)
			mustContain(t, v, c.verdict...)
			mustNotContain(t, v, c.never...)
			md := render(r, c.tr)
			mustContain(t, md, c.md...)
			mustNotContain(t, md, c.neverM...)
		})
	}
}
