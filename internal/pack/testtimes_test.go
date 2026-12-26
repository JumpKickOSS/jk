package pack

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A case its pack cut is failed, carries the longest its outermost container took before, and its message says so
// first, the runner's word on where it was blocked after.
func TestCutCase(t *testing.T) {
	id := protocol.TestID{Container: []string{"example.com/p", "TestRPC"}, Case: "log_find"}
	pa := &PlannedAction{Action: protocol.Action{ID: "m:go:test", Member: "m"}}
	cases := []struct {
		name  string
		times [][]int64
		bound int64
		ran   int64
		want  string
		bfr   int64
	}{
		{"timed before", [][]int64{{4, 15, 9}}, 90_000, 90_400,
			"hung: still running after 1m30s, cut at jk's 1m30s bound (example.com/p took at most 15ms before); blocked (chan receive) in rpc.(*Client).Call", 15},
		{"timed at 0 ms", [][]int64{{0, 0}}, 90_000, 90_100,
			"hung: still running after 1m30s, cut at jk's 1m30s bound (example.com/p took under 10ms before); blocked (chan receive) in rpc.(*Client).Call", 1},
		{"never timed", [][]int64{nil}, 360_000, 0,
			"hung: still running after 6m0s, cut at jk's 6m0s bound (no earlier run of example.com/p was timed); blocked (chan receive) in rpc.(*Client).Call", 0},
		{"a runner's own cut", [][]int64{{2_400}}, 0, 30_000,
			"hung: still running after 30s, when its runner stopped it (example.com/p took at most 2.4s before); blocked (chan receive) in rpc.(*Client).Call", 2_400},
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
			}}}
			r := protocol.TestResult{Test: id, Outcome: protocol.TestAborted, DurationMs: c.ran, Cut: &protocol.TestCut{BoundMs: c.bound},
				Message: "blocked (chan receive) in rpc.(*Client).Call"}
			x.cutCase(pa, &r)
			if r.Message != c.want || r.Outcome != protocol.TestFailed || r.Cut.BoundMs != c.bound || r.Cut.BeforeMs != c.bfr {
				t.Errorf("got %+v %+v", r, *r.Cut)
			}
			// The container the bound was drawn from, not the case: a package that took 400 ms
			// holding a case timed at 0 ms is bounded, and said to have taken, 400 ms.
			if len(asked) != 1 || asked[0].Case != "" || !slices.Equal(asked[0].Container, []string{"example.com/p"}) {
				t.Errorf("asked %v, want the outermost container", asked)
			}
		})
	}
}

// ${testTimes} is a file of what the member's containers took before, written for the run.
func TestWriteTestTimes(t *testing.T) {
	pa := &PlannedAction{Action: protocol.Action{ID: "m:go:test", Member: "m"}}
	for _, c := range []struct {
		name string
		x    *Executor
		want map[string]protocol.ContainerTimes
	}{
		{"no history", &Executor{}, nil},
		{"the member's containers", &Executor{opts: RunOptions{ContainerTimes: func(member string) map[string]protocol.ContainerTimes {
			if member != "m" {
				t.Errorf("member %q", member)
			}
			return map[string]protocol.ContainerTimes{"a": {WallsMs: []int64{100, 90}}, "b": {Cut: true}}
		}}}, map[string]protocol.ContainerTimes{"a": {WallsMs: []int64{100, 90}}, "b": {Cut: true}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, err := c.x.writeTestTimes(pa)
			if err != nil {
				t.Fatal(err)
			}
			defer os.Remove(path)
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var got protocol.TestTimes
			if err := json.Unmarshal(b, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Containers) != len(c.want) {
				t.Fatalf("got %s", b)
			}
			for k, w := range c.want {
				if g := got.Containers[k]; !slices.Equal(g.WallsMs, w.WallsMs) || g.Cut != w.Cut {
					t.Errorf("%s: %+v, want %+v", k, g, w)
				}
			}
		})
	}
}

// ${testTimes} is an exec's only in an action that runs tests.
func TestTestTimesNeedsTests(t *testing.T) {
	d := protocol.Descriptor{Pack: "toy", StepKinds: []protocol.StepKindDecl{{Kind: "toy:t"}}}
	act := func(tests *protocol.TestReporting) protocol.Action {
		return protocol.Action{ID: "m:t", Member: "m", Kind: "toy:t", Tests: tests,
			Key: protocol.KeyMaterial{Version: "1"}, Run: protocol.Run{Exec: &protocol.Exec{Argv: []string{"watch", "-times", "${testTimes}", "--", "run"}}}}
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act(nil)}); !strings.Contains(strings.Join(ps, "\n"), "runs no tests") {
		t.Errorf("without tests: %v", ps)
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act(&protocol.TestReporting{Results: "native"})}); strings.Contains(strings.Join(ps, "\n"), "testTimes") {
		t.Errorf("with tests: %v", ps)
	}
	if !asksTestTimes(act(nil).Run.Exec) || asksTestTimes(&protocol.Exec{Argv: []string{"go"}, Env: map[string]string{"A": "${memoryMiB}"}}) {
		t.Error("asksTestTimes")
	}
}

// ${quotedOutput:<name>} is a path as one word for a reader that splits at spaces and reads
// quotes and backslashes.
func TestQuotedWord(t *testing.T) {
	for in, want := range map[string]string{
		"/a b/r.xml": `"/a b/r.xml"`, `C:\My Projects\r.xml`: `"C:\\My Projects\\r.xml"`, `/a"b`: `"/a\"b"`,
	} {
		if got := quotedWord(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}
