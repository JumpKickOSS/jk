package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hungFixture is a Go module of two packages: hang, whose RPC round trip waits forever for an
// answer when FX_HANG=1 (as a mock whose expectation no longer matches leaves an RPC client
// waiting: Woodpecker's addon test), and slow, whose test runs FX_SLOW_TENTHS tenths of a second,
// logging as it goes.
func hungFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hung")
	files := map[string]string{
		"go.mod": "module example.com/hung\n\ngo 1.24\n",
		"hang/hang_test.go": `package hang

import (
	"net/rpc"
	"os"
	"testing"
)

func TestQuick(t *testing.T) {}

func TestRoundTrip(t *testing.T) {
	t.Run("log find", func(t *testing.T) {
		if os.Getenv("FX_HANG") != "1" {
			return
		}
		call := &rpc.Call{Done: make(chan *rpc.Call)}
		<-call.Done
	})
}
`,
		"slow/slow_test.go": `package slow

import (
	"os"
	"strconv"
	"testing"
	"time"
)

func TestSlow(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("FX_SLOW_TENTHS"))
	for i := 0; i < n; i++ {
		time.Sleep(100 * time.Millisecond)
		if i%5 == 0 {
			t.Log("tick", i)
		}
	}
}
`,
	}
	for p, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}
	return dir
}

// A hung test is cut at a bound that comes from what its packages took before, not after Go's ten
// minutes, and every channel names it, with how long it ran against how long it took before and
// where it is blocked; nothing cut is a pass or is kept. A slow test that stays inside its
// allowance is not cut, and its history lengthens the allowance. The floor is four seconds here
// (JKD_TEST_BOUND_FLOOR; five minutes by default): a package never run, or timed under a third of
// it, may run four; one cut before it was ever timed ten; one timed three times its longest wall,
// on rungs of 4, 10, 20, 40 s.
func TestHungTestIsCut(t *testing.T) {
	e := newEnv(t)
	e.vars = append(e.vars, "JKD_TEST_BOUND_FLOOR=4s")
	dir := hungFixture(t)
	jk := filepath.Join(bin, exe("jk"))
	const hangCase = "example.com/hung/hang.TestRoundTrip.log_find"

	// No history: the bound is 4 s. The hung test is cut there; the slow one (1.5 s) passes.
	hang := []string{"FX_HANG=1", "FX_SLOW_TENTHS=15"}
	r := e.run(dir, hang, jk, "-O", "jsonl", "test")
	if r.code != 4 {
		t.Fatalf("a hung test: want exit 4 (tests failed): %s", r)
	}
	var cut map[string]any
	var results string
	slowPassed, stepFailed := false, false
	for _, ev := range events(t, r.stdout) {
		switch ev["type"] {
		case "test-case":
			res := jobj(ev["result"])
			id := jobj(res["test"])
			switch fmt.Sprint(id["case"]) {
			case "log_find":
				cut = res
			case "TestSlow":
				slowPassed = res["outcome"] == "passed" && res["cut"] == nil
			}
		case "step-finished":
			if ev["step"] == "go:test" {
				stepFailed = ev["status"] == "failed"
			}
		case "job-finished":
			results = fmt.Sprint(jobj(ev["outcome"])["resultsPath"])
		}
	}
	if cut == nil || cut["outcome"] != "failed" {
		t.Fatalf("the hung test is not a failed case: %v\n%s", cut, r.stdout)
	}
	c := jobj(cut["cut"])
	if jnum(c["boundMs"]) != 4000 || c["beforeMs"] != nil {
		t.Errorf("cut %v: want the 4 s bound of packages never run, nothing before", c)
	}
	if ran := jnum(cut["durationMs"]); ran < 3000 || ran > 5000 {
		t.Errorf("the hung test ran %v ms, want about the 4 s bound", ran)
	}
	msg := fmt.Sprint(cut["message"])
	if !strings.HasPrefix(msg, "hung: still running after 4s, cut at jk's 4s bound (no earlier run timed it); blocked (chan receive) in hang.TestRoundTrip.func1 at hang_test.go:") {
		t.Errorf("message %q", msg)
	}
	if loc := jobj(cut["location"]); loc["file"] != "hang/hang_test.go" || jnum(loc["line"]) == 0 {
		t.Errorf("location %v", loc)
	}
	if !slowPassed || !stepFailed {
		t.Errorf("slow test passed %v, test step failed %v\n%s", slowPassed, stepFailed, r.stdout)
	}
	if r.wall > 2*time.Minute {
		t.Errorf("the run took %v", r.wall)
	}

	// The same run again: not answered from a cache (a cut is never kept), and the cut is not
	// remembered as the hung package's time: cut before it was ever timed, it may run 10 s.
	r = e.run(dir, append([]string{"NO_COLOR=1"}, hang...), jk, "--no-ansi", "test")
	if r.code != 4 {
		t.Fatalf("again: want exit 4: %s", r)
	}
	person := r.stdout + r.stderr
	for _, want := range []string{"TestRoundTrip", "hung: still running after 10s, cut at jk's 10s bound (no earlier run timed it)"} {
		if !strings.Contains(person, want) {
			t.Errorf("a person's plain output lacks %q:\n%s", want, person)
		}
	}
	res, err := os.ReadFile(results)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res), "hung: still running after 10s") {
		t.Errorf("results file lacks the cut:\n%s", res)
	}
	m := e.mcpFor(t, dir)
	m.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	m.notify("notifications/initialized")
	text, _ := m.tool("build", map[string]any{"id": "last"})
	for _, want := range []string{"FAIL test hung · 1 of ", "\nT " + hangCase + "\n  hung: still running after 10s, cut at jk's 10s bound (no earlier run timed it); blocked (chan receive) in hang.TestRoundTrip.func1 at hang_test.go:", "\n  at hang/hang_test.go:"} {
		if !strings.Contains(text, want) {
			t.Errorf("MCP verdict lacks %q:\n%s", want, text)
		}
	}

	// Nothing hangs; the slow test runs 6 s, past the 4 s a package never run may run: its
	// remembered 1.5 s allow it 4.5 s, a rung of 10, and it passes.
	r = e.run(dir, []string{"FX_HANG=0", "FX_SLOW_TENTHS=60"}, jk, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("a slow test inside its allowance: %s", r)
	}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "test-case" && jobj(ev["result"])["cut"] != nil {
			t.Errorf("cut: %v", ev)
		}
	}
}
