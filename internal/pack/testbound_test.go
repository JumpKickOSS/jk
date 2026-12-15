package pack

import (
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// The bound on a hung test is the most any of the run's containers needs: five times its longest
// remembered wall and at least the floor, five floors for one never timed, rounded up to a rung.
func TestTestBound(t *testing.T) {
	const floor = 2 * time.Minute
	cases := []struct {
		name  string
		walls [][]int64
		want  time.Duration
	}{
		{"no container named", nil, 10 * time.Minute},
		{"never timed: go test's own default", [][]int64{nil}, 10 * time.Minute},
		{"a hung RPC test's package, 15 ms", [][]int64{{12, 15, 9}}, 2 * time.Minute},
		{"24 s: five times is the floor", [][]int64{{24_000}}, 2 * time.Minute},
		{"30 s: the next rung", [][]int64{{30_000}}, 5 * time.Minute},
		{"the longest wall counts, not the last", [][]int64{{50_000, 1_000}}, 5 * time.Minute},
		{"jk's graphsvc, 91 s", [][]int64{{91_000}}, 10 * time.Minute},
		{"3 min", [][]int64{{180_000}}, 20 * time.Minute},
		{"the slowest container decides", [][]int64{{15}, {91_000}, {2_000}}, 10 * time.Minute},
		{"one never timed decides", [][]int64{{15}, nil}, 10 * time.Minute},
		{"one in an hour", [][]int64{{3_600_000}}, 320 * time.Minute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := testBound(c.walls, floor); got != c.want {
				t.Errorf("testBound(%v) = %v, want %v", c.walls, got, c.want)
			}
		})
	}
}

func TestTestBoundRung(t *testing.T) {
	floor := time.Second
	for in, want := range map[time.Duration]time.Duration{
		0: time.Second, time.Second: time.Second, 1001 * time.Millisecond: 2500 * time.Millisecond,
		2500 * time.Millisecond: 2500 * time.Millisecond, 3 * time.Second: 5 * time.Second,
		6 * time.Second: 10 * time.Second, 39 * time.Second: 40 * time.Second,
	} {
		if got := testBoundRung(in, floor); got != want {
			t.Errorf("testBoundRung(%v) = %v, want %v", in, got, want)
		}
	}
}

// A case its runner cut is failed, carries the run's bound and the longest it took before, and
// its message says so first, the runner's word on where it was blocked after.
func TestCutCase(t *testing.T) {
	id := protocol.TestID{Container: []string{"example.com/p", "TestRPC"}, Case: "log_find"}
	pa := &PlannedAction{Action: protocol.Action{ID: "m:go:test", Member: "m"}}
	cases := []struct {
		name  string
		times [][]int64
		bound time.Duration
		ran   int64
		want  string
		bfr   int64
	}{
		{"timed before", [][]int64{{4, 15, 9}}, 2 * time.Minute, 119_000,
			"hung: still running after 1m59s, cut at jk's 2m0s bound (it took at most 15ms before); blocked (chan receive) in rpc.(*Client).Call", 15},
		{"never timed", [][]int64{nil}, 10 * time.Minute, 0,
			"hung: still running after 10m0s, cut at jk's 10m0s bound (no earlier run timed it); blocked (chan receive) in rpc.(*Client).Call", 0},
		{"a runner's own cut", [][]int64{{2_400}}, 0, 30_000,
			"hung: still running after 30s, when its runner stopped it (it took at most 2.4s before); blocked (chan receive) in rpc.(*Client).Call", 2_400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var asked []protocol.TestID
			x := &Executor{opts: RunOptions{TestTimes: func(member string, tests []protocol.TestID) [][]int64 {
				if member != "m" {
					t.Errorf("member %q", member)
				}
				asked = append(asked, tests...)
				return c.times
			}}, bounds: map[string]time.Duration{}}
			if c.bound > 0 {
				x.bounds[pa.ID] = c.bound
			}
			r := protocol.TestResult{Test: id, Outcome: protocol.TestAborted, DurationMs: c.ran, Cut: &protocol.TestCut{},
				Message: "blocked (chan receive) in rpc.(*Client).Call"}
			x.cutCase(pa, &r)
			if r.Message != c.want || r.Outcome != protocol.TestFailed || r.Cut.BoundMs != c.bound.Milliseconds() || r.Cut.BeforeMs != c.bfr {
				t.Errorf("got %+v %+v", r, *r.Cut)
			}
			if len(asked) != 1 || asked[0].Case != "log_find" {
				t.Errorf("asked %v, want the case", asked)
			}
		})
	}
}

// The bound an action asks for comes from its declared containers' walls, and is kept for its
// cut cases.
func TestTestBoundOf(t *testing.T) {
	pa := &PlannedAction{Action: protocol.Action{ID: "m:go:test", Member: "m",
		Tests: &protocol.TestReporting{Results: "native", Containers: []string{"a", "b"}}}}
	x := &Executor{opts: RunOptions{TestTimes: func(_ string, tests []protocol.TestID) [][]int64 {
		if len(tests) != 2 || tests[1].Container[0] != "b" || tests[1].Case != "" {
			t.Errorf("asked %v", tests)
		}
		return [][]int64{{100}, {30_000}}
	}}}
	if got, want := x.testBoundOf(pa), testBound([][]int64{{100}, {30_000}}, testBoundFloor()); got != want {
		t.Errorf("bound %v, want %v", got, want)
	}
	if x.bounds[pa.ID] == 0 {
		t.Error("bound not kept for the action's cut cases")
	}
}

// ${testBoundSeconds} is an exec's only in an action that runs tests.
func TestTestBoundNeedsTests(t *testing.T) {
	d := protocol.Descriptor{Pack: "toy", StepKinds: []protocol.StepKindDecl{{Kind: "toy:t"}}}
	act := func(tests *protocol.TestReporting) protocol.Action {
		return protocol.Action{ID: "m:t", Member: "m", Kind: "toy:t", Tests: tests,
			Key: protocol.KeyMaterial{Version: "1"}, Run: protocol.Run{Exec: &protocol.Exec{Argv: []string{"run", "-timeout=${testBoundSeconds}s"}}}}
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act(nil)}); !strings.Contains(strings.Join(ps, "\n"), "runs no tests") {
		t.Errorf("without tests: %v", ps)
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act(&protocol.TestReporting{Results: "native"})}); strings.Contains(strings.Join(ps, "\n"), "testBoundSeconds") {
		t.Errorf("with tests: %v", ps)
	}
	if !asksTestBound(act(nil).Run.Exec) || asksTestBound(&protocol.Exec{Argv: []string{"go"}, Env: map[string]string{"A": "${memoryMiB}"}}) {
		t.Error("asksTestBound")
	}
}
