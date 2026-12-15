package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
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

// A hung test is cut at a bound that comes from what its package took before, not after Go's ten
// minutes, and every channel names it, with how long it ran against how long it took before and
// where it is blocked; nothing cut is a pass or is kept. go test runs as written (no -timeout), so
// its cache keys every result as a plain run's: an unchanged workspace replays, and the package
// beside the hung one is answered from go's cache. The floor is two seconds here
// (JK_TEST_HUNG_FLOOR; ninety by default): a package never timed may run four floors, one that took
// milliseconds the floor, one timed five times its longest wall.
func TestHungTestIsCut(t *testing.T) {
	e := newEnv(t)
	e.vars = append(e.vars, "JK_TEST_HUNG_FLOOR=2s")
	dir := hungFixture(t)
	jk := filepath.Join(bin, exe("jk"))
	const hangCase = "example.com/hung/hang.TestRoundTrip.log_find"
	type run struct {
		cut        map[string]any
		slow       map[string]any
		containers map[string]map[string]any
		results    string
		stepFailed bool
	}
	jsonl := func(env []string) (result, run) {
		t.Helper()
		r := e.run(dir, env, jk, "-O", "jsonl", "test")
		var got run
		got.containers = map[string]map[string]any{}
		for _, ev := range events(t, r.stdout) {
			switch ev["type"] {
			case "test-case":
				res := jobj(ev["result"])
				switch fmt.Sprint(jobj(res["test"])["case"]) {
				case "log_find":
					got.cut = res
				case "TestSlow":
					got.slow = res
				}
			case "test-container":
				res := jobj(ev["result"])
				got.containers[fmt.Sprint(res["container"])] = res
			case "step-finished":
				if ev["step"] == "go:test" {
					got.stepFailed = ev["status"] == "failed"
				}
			case "job-finished":
				got.results = fmt.Sprint(jobj(ev["outcome"])["resultsPath"])
			}
		}
		return r, got
	}
	wantCut := func(what string, got run, boundMs float64, before string) {
		t.Helper()
		if got.cut == nil || got.cut["outcome"] != "failed" {
			t.Fatalf("%s: the hung test is not a failed case: %v", what, got.cut)
		}
		c := jobj(got.cut["cut"])
		if jnum(c["boundMs"]) != boundMs {
			t.Errorf("%s: cut %v, want a %v ms bound", what, c, boundMs)
		}
		if ran := jnum(got.cut["durationMs"]); ran < boundMs-500 || ran > boundMs+1500 {
			t.Errorf("%s: the hung test ran %v ms, want about the bound", what, ran)
		}
		msg := fmt.Sprint(got.cut["message"])
		// Where it is blocked comes from the dump a quit signal writes; Windows has no such signal,
		// so there the test is named with its time and no place.
		blocked := `; blocked \(chan receive\) in hang\.TestRoundTrip\.func1 at hang_test\.go:\d+`
		if runtime.GOOS == "windows" {
			blocked = ""
		}
		re := regexp.MustCompile(`^hung: still running after [0-9.]+s, cut at jk's ` + regexp.QuoteMeta(fmt.Sprint(boundMs/1000)) +
			`s bound \((?:` + before + `)\)` + blocked + `$`)
		if !re.MatchString(msg) {
			t.Errorf("%s: message %q, want %s", what, msg, re)
		}
		if loc := jobj(got.cut["location"]); runtime.GOOS != "windows" && (loc["file"] != "hang/hang_test.go" || jnum(loc["line"]) == 0) {
			t.Errorf("%s: location %v", what, loc)
		}
		if ct := got.containers["[example.com/hung/hang]"]; ct == nil || ct["cut"] != true {
			t.Errorf("%s: hang container %v", what, ct)
		}
		if !got.stepFailed {
			t.Errorf("%s: the test step did not fail", what)
		}
	}

	// No history: a package never timed may run 8 s. The hung test is cut there; the slow one
	// (1.5 s) passes.
	hang := []string{"FX_HANG=1", "FX_SLOW_TENTHS=15"}
	r, got := jsonl(hang)
	if r.code != 4 {
		t.Fatalf("a hung test: want exit 4 (tests failed): %s", r)
	}
	wantCut("no history", got, 8000, "no earlier run timed it")
	if got.slow == nil || got.slow["outcome"] != "passed" || got.slow["cut"] != nil {
		t.Errorf("the slow test %v", got.slow)
	}
	t.Logf("a hung test with no history: %v", r.wall)

	// Nothing hangs: both packages are timed, and the same run again replays (go's cache keys the
	// results as a plain go test's; jk's watch changes nothing of it).
	calm := []string{"FX_HANG=0", "FX_SLOW_TENTHS=15"}
	if r, _ = jsonl(calm); r.code != 0 {
		t.Fatalf("nothing hangs: %s", r)
	}
	r, got = jsonl(calm)
	if r.code != 0 {
		t.Fatalf("again: %s", r)
	}
	for name, ct := range got.containers {
		if ct["replayedFrom"] == nil && ct["fromCache"] != true {
			t.Errorf("an unchanged workspace ran %s again: %v", name, ct)
		}
	}

	// It hangs again: the hung package, timed at milliseconds, may run the 2 s floor; the slow
	// package beside it is answered from go's cache. A person's plain output, the results file and
	// an agent's verdict all name the cut.
	r = e.run(dir, append([]string{"NO_COLOR=1"}, hang...), jk, "--no-ansi", "test")
	if r.code != 4 {
		t.Fatalf("hangs again: want exit 4: %s", r)
	}
	person := r.stdout + r.stderr
	if !regexp.MustCompile(`TestRoundTrip[\s\S]*hung: still running after [0-9.]+s, cut at jk's 2s bound`).MatchString(person) {
		t.Errorf("a person's plain output lacks the cut:\n%s", person)
	}
	t.Logf("a hung test with history: %v", r.wall)
	m := e.mcpFor(t, dir)
	m.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	m.notify("notifications/initialized")
	text, _ := m.tool("build", map[string]any{"id": "last"})
	wants := []string{"FAIL test hung · 1 of ", "\nT " + hangCase + "\n  hung: still running after ", "cut at jk's 2s bound"}
	if runtime.GOOS != "windows" {
		wants = append(wants, "blocked (chan receive) in hang.TestRoundTrip.func1 at hang_test.go:", "\n  at hang/hang_test.go:")
	}
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("MCP verdict lacks %q:\n%s", want, text)
		}
	}
	r, got = jsonl(hang)
	if r.code != 4 {
		t.Fatalf("hangs a third time: %s", r)
	}
	wantCut("with history", got, 2000, "it took under 10ms before|it took at most [0-9.]+m?s before")
	if ct := got.containers["[example.com/hung/slow]"]; ct == nil || ct["fromCache"] != true || ct["cut"] != nil {
		t.Errorf("the slow package beside the hung one, unchanged: %v, want go's cached pass", ct)
	}
	res, err := os.ReadFile(got.results)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res), "hung: still running after ") {
		t.Errorf("results file lacks the cut:\n%s", res)
	}

	// Nothing hangs; the slow test runs 6 s, past the 2 s floor: its remembered 1.5 s allow it
	// 7.5 s, and it passes.
	r, got = jsonl([]string{"FX_HANG=0", "FX_SLOW_TENTHS=60"})
	if r.code != 0 {
		t.Fatalf("a slow test inside its allowance: %s", r)
	}
	if got.slow == nil || got.slow["cut"] != nil || got.slow["outcome"] != "passed" {
		t.Errorf("the slow test %v", got.slow)
	}
}
