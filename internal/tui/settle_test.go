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
		return &memberState{member: id, status: "succeeded", finished: true, didWork: didWork, hasTests: hasTests,
			testsServed: served, testsTotal: total, testsSkipped: skipped, testsRerun: rerun}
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
	tests := []struct {
		name string
		r    *Run
		verb string
		want string // a phrase the line says
	}{
		{"one project built", run("Build", 1, 1, false, built, built), "build", "Built project"},
		{"one project kept", run("Build", 1, 1, true, kept, kept), "build", "Built before, same inputs"},
		{"members kept", run("Build", 999, 999, true, kept, kept), "build", "Built before, same inputs"},
		{"members built and kept", run("Build", 999, 500, false, built, kept), "build", "Built 500 members, 499 unchanged"},
		{"tests ran", run("Test", 999, 999, false, ranTests, ranTests), "test", "Tests passed for 999 members; 8991 tests skipped"},
		{"tests passed before", run("Test", 999, 999, false, servedTests, servedTests), "test", "Tests passed before, same inputs; 8991 tests skipped"},
		{"one project's tests passed before", run("Test", 1, 1, false, servedTests, servedTests), "test", "Tests passed before, same inputs"},
		{"some passed before", run("Test", 999, 998, false, servedTests, ranTests), "test", "Tests passed, 998 before, same inputs; 8991 skipped"},
		{"some passed before, some only on a rerun", run("Test", 999, 900, false, servedTests, flaky), "test", "Tests passed, 900 members before; 99 flaky"},
		{"reruns", run("Test", 999, 900, false, ranTests, flaky), "test", "Tests passed; 9090 skipped; 99 flaky"},
		{"reruns and passed before", run("Test", 999, 450, false, servedTests, flaky), "test", "Tests passed, 450 members before; 549 flaky"},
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
