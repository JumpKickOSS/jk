package pack

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// A hung test is reported when its container runs far longer than it ever took before, not after
// one fixed time that would cut a legitimately long suite. An exec action that runs tests asks for
// a bound by writing ${testBoundSeconds} where its runner takes one (the Go pack's go test
// -timeout, which stops a package's tests there and names each still running and where it is
// blocked), and names the outermost containers it runs (protocol.TestReporting.Containers). The bound is the most any of those containers needs:
//
//	a container with remembered walls: max(floor, testBoundTimes x the longest of them)
//	a container none of whose runs was timed:  testBoundUnknown x floor
//
// rounded up to the next rung of floor x 1, 2.5, 5, 10, 20, 40, ... The floor is two minutes, so a
// container remembered at 15 ms is taken for hung after 2 minutes, one remembered at 50 s after 5,
// and one never timed after 10 (go test's own default: with no history the Go pack cuts nothing
// go test would not). The walls are a container's last ten timed runs (the journal's test
// history, what jk slowest ranks), failed ones included: a run that failed on an assertion still
// finished. A run cut at the bound is not timed (it took the bound, not what the tests take), so
// a test that hangs again is cut again at the same bound rather than at five times it.
//
// Why these numbers. jk's own packages took up to 91 s each in its last timed run (internal/graphsvc;
// e2e 59 s, internal/pack 35 s, most under 25 s), and a hung test's package (Woodpecker's addon
// RPC test, the e2e fixture's) well under a second. Five times a package's slowest remembered run
// leaves a loaded machine (parallel agents, a cold cache) room to run it several times slower
// without a cut, and two minutes is longer than any of those packages takes. A runner that runs
// several containers under one bound (one go test over every package) gives each the slowest's
// allowance: jk's tree would be cut at 10 minutes, a module whose packages all take under 24 s at
// 2. The rungs keep the value stable between runs: a runner may key its own cache on it (go test
// does), and a bound that moved with every remembered wall would miss that cache every run.
//
// The bound is jk's on every caller (jk test, jk build, MCP build, a refactoring's proof): a hang
// is a hang. A bound the caller set on the runner itself wins: the pack leaves ${testBoundSeconds}
// out when the request or the environment already bounds its runner (a -timeout in GOFLAGS).
const (
	testBoundTimes   = 5
	testBoundUnknown = 5
)

// testBoundFloor is the bound's floor. JKD_TEST_BOUND_FLOOR (a duration) shortens it for the
// end-to-end tests, which cannot wait minutes for a hang.
var testBoundFloor = sync.OnceValue(func() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("JKD_TEST_BOUND_FLOOR")); err == nil && d > 0 {
		return d
	}
	return 2 * time.Minute
})

// testBound is the bound of a run of containers given each one's remembered walls (nil where none
// was timed), and the floor; none asked is a container never timed.
func testBound(walls [][]int64, floor time.Duration) time.Duration {
	need := time.Duration(testBoundUnknown) * floor
	if len(walls) > 0 {
		need = 0
	}
	for _, w := range walls {
		n := time.Duration(testBoundUnknown) * floor
		if len(w) > 0 {
			var longest int64
			for _, ms := range w {
				longest = max(longest, ms)
			}
			n = max(floor, time.Duration(testBoundTimes*longest)*time.Millisecond)
		}
		need = max(need, n)
	}
	return testBoundRung(need, floor)
}

// testBoundRung is the first rung of floor x 1, 2.5, 5, 10, 20, ... at or above d.
func testBoundRung(d, floor time.Duration) time.Duration {
	if d <= floor {
		return floor
	}
	if r := floor * 5 / 2; d <= r {
		return r
	}
	r := floor * 5
	for r < d {
		r *= 2
	}
	return r
}

// asksTestBound reports whether an exec action takes ${testBoundSeconds}.
func asksTestBound(e *protocol.Exec) bool {
	if e == nil {
		return false
	}
	for _, s := range e.Argv {
		if strings.Contains(s, "${testBoundSeconds}") {
			return true
		}
	}
	for _, s := range e.Env {
		if strings.Contains(s, "${testBoundSeconds}") {
			return true
		}
	}
	return false
}

// testBoundOf is the bound of pa's run: its declared containers' remembered walls through
// RunOptions.TestTimes (none remembered without it).
func (x *Executor) testBoundOf(pa *PlannedAction) time.Duration {
	var walls [][]int64
	if pa.Tests != nil && len(pa.Tests.Containers) > 0 {
		ids := make([]protocol.TestID, len(pa.Tests.Containers))
		for i, c := range pa.Tests.Containers {
			ids[i] = protocol.TestID{Container: []string{c}}
		}
		if x.opts.TestTimes != nil {
			walls = x.opts.TestTimes(pa.Member, ids)
		} else {
			walls = make([][]int64, len(ids))
		}
	}
	b := testBound(walls, testBoundFloor())
	x.mu.Lock()
	if x.bounds == nil {
		x.bounds = map[string]time.Duration{}
	}
	x.bounds[pa.ID] = b
	x.mu.Unlock()
	return b
}

// cutCase completes a case its runner cut at pa's bound: the bound, what the case took before,
// and the sentence every channel shows first (a person's terminal, -O jsonl, the results file, an
// agent's verdict), the runner's word on where it was blocked after it.
func (x *Executor) cutCase(pa *PlannedAction, c *protocol.TestResult) {
	x.mu.Lock()
	bound := x.bounds[pa.ID]
	x.mu.Unlock()
	c.Cut.BoundMs = bound.Milliseconds()
	if x.opts.TestTimes != nil {
		if w := x.opts.TestTimes(pa.Member, []protocol.TestID{c.Test}); len(w) == 1 {
			for _, ms := range w[0] {
				c.Cut.BeforeMs = max(c.Cut.BeforeMs, ms)
			}
		}
	}
	c.Outcome = protocol.TestFailed
	c.Message = joinNonEmpty(cutSentence(c.DurationMs, c.Cut), c.Message)
}

// cutSentence says a case was cut: how long it ran against how long it took before.
func cutSentence(ranMs int64, cut *protocol.TestCut) string {
	ran := time.Duration(ranMs) * time.Millisecond
	if ran <= 0 {
		ran = time.Duration(cut.BoundMs) * time.Millisecond
	}
	before := "no earlier run timed it"
	if cut.BeforeMs > 0 {
		before = "it took at most " + shortDuration(time.Duration(cut.BeforeMs)*time.Millisecond) + " before"
	}
	if cut.BoundMs <= 0 {
		return fmt.Sprintf("hung: still running after %s, when its runner stopped it (%s)", shortDuration(ran), before)
	}
	return fmt.Sprintf("hung: still running after %s, cut at jk's %s bound (%s)", shortDuration(ran), shortDuration(time.Duration(cut.BoundMs)*time.Millisecond), before)
}

// shortDuration is d as a person reads it: 15ms, 2.4s, 2m0s.
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func joinNonEmpty(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}
