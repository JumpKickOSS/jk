package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/protocol"
)

// TestSettleLineFitsPlainColumns renders every form of the success settle line with the widest
// numbers it plausibly carries (999 members, 9,999 skipped tests, 99 reruns, a run of 59m 59s)
// and holds each plain line to PlainColumns: a plain milestone is at most 80 columns, and a line
// that fits only while the duration is short broke TestOutputFlags (421ms against 99ms). The
// words never say a result was skipped or stale.
func TestSettleLineFitsPlainColumns(t *testing.T) {
	const took = 59*time.Minute + 59*time.Second
	member := func(id string, didWork, hasTests, served bool, total, skipped, rerun int) *memberState {
		m := &memberState{member: id, status: "succeeded", finished: true, didWork: didWork, hasTests: hasTests,
			testsTotal: total, testsSkipped: skipped, testsRerun: rerun}
		switch {
		case served:
			m.testStepsKept, m.testsKept = 1, total
		case hasTests:
			m.testStepsRan = 1
		}
		return m
	}
	// run is a run of n members, the first k of them shaped by first, the rest by rest.
	run := func(title string, n, k int, noop bool, first, rest func(id string) *memberState) *Run {
		r := &Run{Title: title, members: map[string]*memberState{}, planned: n, now: time.Now, start: time.Now()}
		for i := range n {
			id := fmt.Sprintf("m%03d", i)
			if n == 1 {
				id = protocol.RootMember
			}
			if i < k {
				r.members[id] = first(id)
			} else {
				r.members[id] = rest(id)
			}
			r.order = append(r.order, id)
		}
		r.outcome = &protocol.JobOutcome{Status: protocol.JobSucceeded, DurationMs: took.Milliseconds()}
		if noop {
			r.outcome.Noop = "up to date"
		}
		return r
	}
	built := func(id string) *memberState { return member(id, true, false, false, 0, 0, 0) }
	kept := func(id string) *memberState { return member(id, false, false, false, 0, 0, 0) }
	ranTests := func(id string) *memberState { return member(id, true, true, false, 9999/999+1, 9, 0) }
	servedTests := func(id string) *memberState { return member(id, false, true, true, 9999/999+1, 9, 0) }
	flaky := func(id string) *memberState { return member(id, true, true, false, 20, 10, 1) }
	partly := func(id string) *memberState { // one test step ran, another passed before
		m := member(id, true, true, false, 20, 10, 0)
		m.testStepsKept, m.testsKept = 1, 5
		return m
	}
	partlyFlaky := func(id string) *memberState {
		m := partly(id)
		m.testsRerun = 1
		return m
	}
	tests := []struct {
		name string
		r    *Run
		verb string
		want string // a phrase the line says
	}{
		{"one project built", run("Build", 1, 1, false, built, built), "build", "Built project"},
		{"one project kept", run("Build", 1, 1, true, kept, kept), "build", "Built before, same inputs"},
		{"a lock built nothing", run("Lock", 1, 1, false, kept, kept), "lock", "Dependencies locked"},
		{"a publish", run("Publish", 1, 1, true, kept, kept), "publish", "Publish finished"},
		{"members kept", run("Build", 999, 999, true, kept, kept), "build", "Built before, same inputs"},
		{"members built and kept", run("Build", 999, 500, false, built, kept), "build", "Built 500 members, 499 unchanged"},
		{"tests ran", run("Test", 999, 999, false, ranTests, ranTests), "test", "Tests passed for 999 members; 8991 tests skipped"},
		{"tests passed before", run("Test", 999, 999, false, servedTests, servedTests), "test", "Tests passed before, same inputs; 8991 tests skipped"},
		{"one project's tests passed before", run("Test", 1, 1, false, servedTests, servedTests), "test", "Tests passed before, same inputs"},
		{"some passed before", run("Test", 999, 998, false, servedTests, ranTests), "test", "Tests passed, 998 before, same inputs; 8991 skipped"},
		{"some passed before, some only on a rerun", run("Test", 999, 900, false, servedTests, flaky), "test", "Tests passed, 900 members before; 99 flaky"},
		{"reruns", run("Test", 999, 900, false, ranTests, flaky), "test", "Tests passed; 9090 skipped; 99 flaky"},
		{"reruns and passed before", run("Test", 999, 450, false, servedTests, flaky), "test", "Tests passed, 450 members before; 549 flaky"},
		{"one project's tests ran in part", run("Test", 1, 1, false, partly, partly), "test", "Tests passed: 15 ran, 5 before; 10 skipped"},
		{"members' tests ran in part", run("Test", 999, 999, false, partly, partly), "test", "Tests passed: 14985 ran, 4995 before; 9990 skipped"},
		{"members' tests ran in part, some only on a rerun", run("Test", 999, 999, false, partlyFlaky, partlyFlaky), "test", "Tests passed: 14985 ran, 4995 before; 999 flaky"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			line := PlainWedge(PlainCheck, tc.r.Title, tc.r.successTail(Plain, tc.verb))
			if n := utf8.RuneCountInString(line); n > PlainColumns {
				t.Errorf("%d columns: %q", n, line)
			}
			if !strings.Contains(line, tc.want) {
				t.Errorf("%q lacks %q", line, tc.want)
			}
			for _, w := range []string{"up to date", "cached", "served", "not run", "replayed"} {
				if strings.Contains(line, w) {
					t.Errorf("%q says %q", line, w)
				}
			}
			t.Log(line)
		})
	}
}

// TestVerdictSaysWhichTestsRan holds the test verb's verdict to the run's events: a member's tests
// "passed before" only when none of its test steps ran, and a run of some of them counts both
// halves. A step of the test stage that runs no tests (a coverage report, a plugin's test model)
// decides nothing, whichever way it ended.
func TestVerdictSaysWhichTestsRan(t *testing.T) {
	type step struct {
		member, name, kind, status string
		tests                      int
		kept                       bool // its outcomes are an earlier run's
	}
	tests := []struct {
		name  string
		steps []step
		want  string
	}{
		{"no container ran a test", []step{{"a", "unit", "x:test", "succeeded", 0, false}, {"a", "unit", "", "none", 0, false}}, "No test ran"},
		{"none did, and the step is served", []step{{"a", "unit", "x:test", "cached", 0, false}, {"a", "unit", "", "none", 0, false}}, "No test ran"},
		{"one container ran none", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "unit", "", "none", 0, false}}, "Tests passed; 1 test container ran no test"},
		{"one container ran none, served", []step{{"a", "unit", "x:test", "cached", 3, true}, {"a", "unit", "", "none", 0, false}}, "Tests passed before, same inputs; 1 ran no test"},
		{"every step served", []step{{"a", "unit", "x:test", "cached", 3, true}, {"a", "slow", "x:test", "cached", 5, true}}, "Tests passed before, same inputs"},
		{"every step ran", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "slow", "x:test", "succeeded", 5, false}}, "Tests passed"},
		{"the first served, the second ran", []step{{"a", "unit", "x:test", "cached", 3, true}, {"a", "slow", "x:test", "succeeded", 5, false}}, "Tests passed: 5 ran, 3 before, same inputs"},
		{"the first ran, the second served", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "slow", "x:test", "cached", 5, true}}, "Tests passed: 3 ran, 5 before, same inputs"},
		{"a mix with no counts says the steps", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "slow", "x:test", "cached", 0, false}}, "Tests passed: 1 test step ran, 1 before, same inputs"},
		{"one step's tool answered some of its tests", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "unit", "x:test", "", 4, true}}, "Tests passed: 3 ran, 4 before, same inputs"},
		{"a served step of the stage that runs no tests", []step{{"a", "model", "x:plugin-step", "cached", 0, false}, {"a", "unit", "x:test", "succeeded", 3, false}}, "Tests passed"},
		{"a step of the stage that runs no tests ran", []step{{"a", "coverage", "x:coverage", "succeeded", 0, false}, {"a", "unit", "x:test", "cached", 3, true}}, "Tests passed before, same inputs"},
		{"one member served, one ran", []step{{"a", "unit", "x:test", "cached", 3, true}, {"b", "unit", "x:test", "succeeded", 5, false}}, "Tests passed for 2 members, 1 before, same inputs"},
		{"one member in part, one served", []step{{"a", "unit", "x:test", "succeeded", 3, false}, {"a", "slow", "x:test", "cached", 2, true}, {"b", "unit", "x:test", "cached", 5, true}}, "Tests passed for 2 members: 3 ran, 7 before, same inputs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRun("Test", time.Now)
			plan := &protocol.Plan{}
			members := map[string]int{}
			for _, s := range tc.steps {
				i, ok := members[s.member]
				if !ok {
					i = len(plan.Members)
					members[s.member] = i
					plan.Members = append(plan.Members, protocol.PlanMember{Member: s.member})
				}
				if s.kind != "" && s.status != "" {
					plan.Members[i].Steps = append(plan.Members[i].Steps, protocol.PlanStep{Step: s.name, Kind: s.kind, Stage: "test"})
				}
			}
			r.Apply(plan)
			for _, s := range tc.steps {
				if s.status == "none" {
					r.Apply(&protocol.DiagnosticEvent{Member: s.member, Step: s.name, Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning,
						Code: "x" + protocol.NoTestRanSuffix, Test: &protocol.TestID{Container: []string{"p"}}}})
					continue
				}
				if s.tests > 0 {
					res := protocol.TestContainerResult{Container: []string{s.name}, Tests: s.tests}
					if s.kept {
						res.ReplayedFrom = 1
					}
					r.Apply(&protocol.TestContainer{StepRef: protocol.StepRef{Member: s.member, Step: s.name}, Result: res})
					// A nested container's tests are in its outer one's count.
					res.Container, res.Tests = append(res.Container, "Nested"), 1
					r.Apply(&protocol.TestContainer{StepRef: protocol.StepRef{Member: s.member, Step: s.name}, Result: res})
				}
				if s.status != "" {
					r.Apply(&protocol.StepFinished{StepRef: protocol.StepRef{Member: s.member, Step: s.name}, Status: s.status})
				}
			}
			for m := range members {
				r.Apply(&protocol.MemberFinished{Member: m, Status: "succeeded"})
			}
			r.outcome = &protocol.JobOutcome{Status: protocol.JobSucceeded}
			if r.testFailures != 0 {
				t.Errorf("%d test failures in a run that passed", r.testFailures)
			}
			got := r.successTail(Plain, "test")
			if !strings.HasPrefix(got, tc.want+" ") || !strings.HasPrefix(strings.TrimPrefix(got, tc.want+" "), "- took") {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
}
