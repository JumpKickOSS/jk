package journal

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

// spillStream is a test run's events: two members, nested containers (quiet and failed),
// passed, skipped, failed and aborted cases, a case that failed then passed (a re-run), one that
// passed then failed, one reported twice, replayed cases and a slow one.
func spillStream(job int64) []protocol.JobEvent {
	var out []protocol.JobEvent
	seq := int64(0)
	add := func(e protocol.JobEvent) {
		seq++
		protocol.Stamp(e, job, seq)
		e.Header().T = seq * 10
		out = append(out, e)
	}
	add(&protocol.JobStarted{Verb: "test", Dir: "/ws"})
	tc := func(member string, container []string, name string, o protocol.TestOutcome, ms int64, replayed int64) {
		r := protocol.TestResult{Test: protocol.TestID{Container: container, Case: name}, Outcome: o, DurationMs: ms, ReplayedFrom: replayed}
		if o == protocol.TestFailed || o == protocol.TestAborted {
			r.Message, r.Exception, r.Stack = "boom "+name, "java.lang.AssertionError", "at X.y(X.java:1)"
		}
		if name == "retried" && o == protocol.TestPassed {
			r.Attempt = 2
		}
		add(&protocol.TestCase{StepRef: protocol.StepRef{Member: member, Step: "test"}, Result: r})
	}
	cont := func(member string, container []string, tests, failed, skipped int, ms int64) {
		add(&protocol.TestContainer{StepRef: protocol.StepRef{Member: member, Step: "test"},
			Result: protocol.TestContainerResult{Container: container, Tests: tests, Failed: failed, Skipped: skipped, DurationMs: ms}})
	}
	for _, m := range []string{"lib", "app"} {
		add(&protocol.StepStarted{StepRef: protocol.StepRef{Member: m, Step: "test"}, Kind: "toy:test"})
		for c := 0; c < 3; c++ {
			outer := fmt.Sprintf("org.example.Suite%d", c)
			nested := []string{outer, "nested"}
			for i := 0; i < 40; i++ {
				o := protocol.TestPassed
				if i%13 == 5 {
					o = protocol.TestSkipped
				}
				tc(m, nested, fmt.Sprint("case", i), o, int64(i%4), 0)
			}
			cont(m, nested, 40, 0, 4, 20)
			cont(m, []string{outer}, 40, 0, 4, 25)
		}
		tc(m, []string{"org.example.Flaky"}, "retried", protocol.TestFailed, 3, 0)
		tc(m, []string{"org.example.Flaky"}, "retried", protocol.TestPassed, 2, 0)
		tc(m, []string{"org.example.Flaky"}, "turned", protocol.TestPassed, 2, 0)
		tc(m, []string{"org.example.Flaky"}, "turned", protocol.TestFailed, 2, 0)
		tc(m, []string{"org.example.Flaky"}, "twice", protocol.TestPassed, 1, 0)
		tc(m, []string{"org.example.Flaky"}, "twice", protocol.TestPassed, 1, 0)
		tc(m, []string{"org.example.Flaky"}, "aborted", protocol.TestAborted, 1, 0)
		tc(m, []string{"org.example.Flaky"}, "slow", protocol.TestPassed, 4200, 0)
		cont(m, []string{"org.example.Flaky", "inner"}, 2, 1, 0, 3)
		cont(m, []string{"org.example.Flaky"}, 7, 3, 0, 4300)
		tc(m, []string{"org.example.Cached"}, "one", protocol.TestPassed, 5, 777)
		tc(m, []string{"org.example.Cached"}, "two", protocol.TestSkipped, 0, 777)
		add(&protocol.StepFinished{StepRef: protocol.StepRef{Member: m, Step: "test"}, Status: "failed", DurationMs: 5000})
	}
	add(&protocol.JobFinished{Outcome: protocol.JobOutcome{Status: protocol.JobFailed, DurationMs: 6000}})
	return out
}

// heldReport folds events as the accumulator did before it spilled: every case and container held.
func heldReport(events []protocol.JobEvent) (*Record, *TestReport) {
	rec := &Record{BegunAt: base, State: StateRunning}
	a := newAccumulator(rec)
	for _, e := range events {
		a.apply(e, base+100+e.Header().T)
	}
	a.finish(StateFinished, "")
	return rec, a.report()
}

type caseLine struct {
	member, test, outcome string
	rerun                 bool
}

func testsLines(t *testing.T, path string) (cases []caseLine, containers []string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l struct {
			Kind   string `json:"kind"`
			Member string `json:"member"`
			Rerun  bool   `json:"rerun"`
			Result struct {
				Test      protocol.TestID `json:"test"`
				Outcome   string          `json:"outcome"`
				Container []string        `json:"container"`
			} `json:"result"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("tests.jsonl line %q: %v", sc.Text(), err)
		}
		switch l.Kind {
		case "case":
			cases = append(cases, caseLine{l.Member, joinTest(l.Result.Test), l.Result.Outcome, l.Rerun})
		case "container":
			containers = append(containers, l.Member+" "+strings.Join(l.Result.Container, "/"))
		}
	}
	sort.Slice(cases, func(a, b int) bool { return fmt.Sprint(cases[a]) < fmt.Sprint(cases[b]) })
	sort.Strings(containers)
	return cases, containers
}

// A run that spills its passed cases settles as one that held them all: the same totals, the same
// results file, every case once in tests.jsonl with its last outcome, the same history; and its
// details transcript and its memory hold no passed case.
func TestSpilledRunSettlesAsAHeldOne(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	events := spillStream(7)
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	feed(clk, r, events)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	rec, err := j.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	wantRec, wantTR := heldReport(events)
	if !reflect.DeepEqual(rec.Tests, wantRec.Tests) {
		t.Errorf("totals %+v, held %+v", rec.Tests, wantRec.Tests)
	}
	// Per member: 120 nested cases, the Flaky container's 7 (5 reported, its count says 7), 2 cached.
	if rec.Tests == nil || rec.Tests.Total != 2*(3*40+7+2) || rec.Tests.Aborted != 2 || rec.Tests.PassedOnRerun != 2 {
		t.Errorf("totals %+v", rec.Tests)
	}
	opts := RenderOptions{DetailsPath: filepath.Join(r.RunDir(), DetailsFile), ResultsPath: meta.LatestResults}
	md, _ := j.Results(meta.Workspace, r.BuildNumber())
	if want := Render(rec, wantTR, opts); string(md) != want {
		t.Errorf("results file differs from the held run's:\n--- spilled\n%s\n--- held\n%s", md, want)
	}
	for _, s := range []string{"Slowest tests", "Flaky#slow", "boom turned", "boom aborted"} {
		if !strings.Contains(string(md), s) {
			t.Errorf("results file lacks %q", s)
		}
	}
	// tests.jsonl: every case once, as the held report has it.
	cases, containers := testsLines(t, filepath.Join(r.RunDir(), TestsFile))
	var want []caseLine
	for _, c := range wantTR.Cases {
		want = append(want, caseLine{c.Member, joinTest(c.Result.Test), string(c.Result.Outcome), c.Rerun})
	}
	sort.Slice(want, func(a, b int) bool { return fmt.Sprint(want[a]) < fmt.Sprint(want[b]) })
	if !reflect.DeepEqual(cases, want) {
		t.Errorf("tests.jsonl cases (%d) differ from the held run's (%d):\n%v\n%v", len(cases), len(want), cases, want)
	}
	var wantConts []string
	for _, c := range wantTR.Containers {
		wantConts = append(wantConts, c.Member+" "+strings.Join(c.Result.Container, "/"))
	}
	sort.Strings(wantConts)
	if !reflect.DeepEqual(containers, wantConts) {
		t.Errorf("tests.jsonl containers %v, want %v", containers, wantConts)
	}
	// Read back (the MCP verdict and problems read it so), the report counts as the live one.
	tr, err := j.Tests(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	if got := Render(rec, tr, opts); got != string(md) {
		t.Errorf("results rendered from tests.jsonl differ:\n%s", got)
	}
	if AgentProblems(rec, tr, "", 0) != AgentProblems(rec, wantTR, "", 0) || AgentVerdict(rec, tr, callform.MCP) != AgentVerdict(rec, wantTR, callform.MCP) {
		t.Error("the agent report from tests.jsonl differs from the held run's")
	}
	// The spill is gone; the transcript holds the failures, not the passes.
	for _, f := range []string{casesSpillFile, containersSpillFile} {
		if _, err := os.Stat(filepath.Join(r.RunDir(), f)); err == nil {
			t.Errorf("%s left behind", f)
		}
	}
	details, _ := os.ReadFile(r.DetailsPath())
	if strings.Contains(string(details), `"case0"`) || !strings.Contains(string(details), `boom turned`) {
		t.Error("the transcript holds a passed case, or lacks a failure")
	}
	// The history: each case's mark, once per run; replayed ones not.
	hist, _ := j.readTestHistory(j.workspaces[WorkspaceKey(meta.Workspace)])
	mark := func(member string, container []string, name string) string {
		if h := hist[historyKey(member, protocol.TestID{Container: container, Case: name})]; h != nil {
			return h.History
		}
		return "-"
	}
	for _, c := range []struct {
		container []string
		name      string
		want      string
	}{
		{[]string{"org.example.Suite1", "nested"}, "case3", "P"},
		{[]string{"org.example.Suite1", "nested"}, "case5", "S"},
		{[]string{"org.example.Flaky"}, "retried", "R"},
		{[]string{"org.example.Flaky"}, "turned", "F"},
		{[]string{"org.example.Flaky"}, "twice", "P"},
		{[]string{"org.example.Flaky"}, "aborted", "A"},
		{[]string{"org.example.Cached"}, "one", "-"},
		{[]string{"org.example.Suite2", "nested"}, "", "P"},
		{[]string{"org.example.Flaky", "inner"}, "", "F"},
	} {
		for _, m := range []string{"lib", "app"} {
			if got := mark(m, c.container, c.name); got != c.want {
				t.Errorf("%s %v %s: history %q, want %q", m, c.container, c.name, got, c.want)
			}
		}
	}
	n := len(hist)
	// A second run adds a mark to each, and no line.
	r2 := runEvents(t, j, clk, meta, spillStream(8))
	_ = r2
	hist, _ = j.readTestHistory(j.workspaces[WorkspaceKey(meta.Workspace)])
	if len(hist) != n {
		t.Errorf("history lines %d after a second run, %d after the first", len(hist), n)
	}
	if h := hist[historyKey("lib", protocol.TestID{Container: []string{"org.example.Suite0", "nested"}, Case: "case1"})]; h == nil || h.History != "PP" || len(h.Durations) != 2 {
		t.Errorf("after two runs: %+v", h)
	}
}

func runEvents(t *testing.T, j *Journal, clk *fakeClock, meta Meta, events []protocol.JobEvent) *Recorder {
	t.Helper()
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	feed(clk, r, events)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

// A daemon that dies mid-run leaves its spill: recovery counts the passed cases it holds.
func TestRecoveryCountsTheSpilledCases(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	events := spillStream(9)
	feed(clk, r, events[:len(events)-1]) // no job-finished
	r.mu.Lock()
	r.flushLocked()
	r.mu.Unlock()
	// A torn last line, as a crash mid-write leaves.
	f, _ := os.OpenFile(filepath.Join(r.RunDir(), casesSpillFile), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"kind":"case","member":"lib","res`)
	f.Close()
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := j2.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	wantRec, wantTR := heldReport(events[:len(events)-1])
	if rec.State != StateIncomplete || rec.Tests == nil || rec.Tests.Total != wantRec.Tests.Total || rec.Tests.Passed != wantRec.Tests.Passed {
		t.Fatalf("recovered %s, tests %+v, want %+v", rec.State, rec.Tests, wantRec.Tests)
	}
	cases, _ := testsLines(t, filepath.Join(r.RunDir(), TestsFile))
	if len(cases) != len(wantTR.Cases) {
		t.Errorf("tests.jsonl holds %d cases, want %d", len(cases), len(wantTR.Cases))
	}
}

// A run's cases cost the recorder a few bytes each while it runs, not their results: a passed
// case is an entry of 16 bytes and a line on disk.
func TestSpilledCasesCostBytesEach(t *testing.T) {
	if testing.Short() {
		t.Skip("a quarter of a million cases")
	}
	j, clk, tmp := openTest(t, Options{})
	r, err := j.Begin(testMeta(tmp))
	if err != nil {
		t.Fatal(err)
	}
	const n = 250_000
	ref := protocol.StepRef{Member: "lib", Step: "test"}
	feed(clk, r, []protocol.JobEvent{&protocol.JobStarted{Verb: "test"}, &protocol.StepStarted{StepRef: ref}})
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	for i := 0; i < n; i++ {
		r.Consume(&protocol.TestCase{StepRef: ref, Result: protocol.TestResult{
			Test:    protocol.TestID{Container: []string{fmt.Sprintf("org.example.generated.Suite%04d", i/500), "Suite [size: ONE]"}, Case: fmt.Sprintf("testAddAll_supportedSomePresent_%d", i)},
			Outcome: protocol.TestPassed, DurationMs: int64(i % 7)}})
	}
	grown := int64(heap()) - int64(before)
	per := float64(grown) / n
	t.Logf("%d passed cases: the recorder grew %d KiB, %.1f bytes per case", n, grown>>10, per)
	if per > 32 {
		t.Errorf("%.1f bytes per passed case held, want at most 32", per)
	}
	r.Consume(&protocol.JobFinished{Outcome: protocol.JobOutcome{Status: protocol.JobSucceeded}})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if rec, _ := j.Get("/contract/ws", r.BuildNumber()); rec.Tests == nil || rec.Tests.Total != n || rec.Tests.Passed != n {
		t.Fatalf("totals %+v", rec.Tests)
	}
}

// A spill line's member and test are sliced out as written, escapes and nesting included; any
// other shape is left to a decode.
func TestSpillIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line, member, test string
		ok                 bool
	}{
		{`{"kind":"case","member":"lib","step":"test","result":{"test":{"container":["A","B [x: \"}\"]"],"case":"t\\\"1"},"outcome":"passed"}}`,
			`"lib"`, `{"container":["A","B [x: \"}\"]"],"case":"t\\\"1"}`, true},
		{`{"kind":"container","member":"a\"b","result":{"container":["A","[{]"],"tests":3}}`,
			`"a\"b"`, `{"container":["A","[{]"]}`, true},
		{`{"kind":"case","result":{"test":{"container":["A"]}}}`, "", "", false},
		{`{"kind":"case","member":"lib","result":{"outcome":"passed"}}`, "", "", false},
		{`{"kind":"case","member":"lib","result":{"test":{"container":["A"`, "", "", false},
	} {
		m, test, ok := spillIdentity([]byte(tc.line))
		if ok != tc.ok || string(m) != tc.member || string(test) != tc.test {
			t.Errorf("%s: %q %q %v", tc.line, m, test, ok)
		}
		if ok {
			var id protocol.TestID
			if err := json.Unmarshal(test, &id); err != nil {
				t.Errorf("%s: test %s does not parse: %v", tc.line, test, err)
			}
		}
	}
}

// A case the pack ran again within its step and that passed at its second attempt (a split suite's
// class run apart) is a rerun as much as one the job saw fail first: counted in the totals, kept
// in the report, said in the results file, whether the run spills its passed cases or holds them.
func TestLaterAttemptPassIsARerun(t *testing.T) {
	t.Parallel()
	var events []protocol.JobEvent
	seq := int64(0)
	add := func(e protocol.JobEvent) {
		seq++
		protocol.Stamp(e, 9, seq)
		e.Header().T = seq * 10
		events = append(events, e)
	}
	ref := protocol.StepRef{Member: "app", Step: "test"}
	add(&protocol.JobStarted{Verb: "test", Dir: "/ws"})
	add(&protocol.StepStarted{StepRef: ref, Kind: "toy:test"})
	add(&protocol.TestCase{StepRef: ref, Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"org.example.Apart"}, Case: "race"}, Outcome: protocol.TestPassed, DurationMs: 3, Attempt: 2}})
	add(&protocol.TestCase{StepRef: ref, Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"org.example.Apart"}, Case: "plain"}, Outcome: protocol.TestPassed, DurationMs: 1}})
	add(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"org.example.Apart"}, Tests: 2, DurationMs: 4, PassedOnRerun: true}})
	add(&protocol.StepFinished{StepRef: ref, Status: "succeeded", DurationMs: 50})
	add(&protocol.JobFinished{Outcome: protocol.JobOutcome{Status: protocol.JobSucceeded, DurationMs: 60}})

	held, heldTR := heldReport(events)
	if held.Tests == nil || held.Tests.Passed != 2 || held.Tests.PassedOnRerun != 1 {
		t.Errorf("held totals %+v, want 2 passed, 1 of them on a rerun", held.Tests)
	}
	var reruns int
	for _, c := range heldTR.Cases {
		if c.Rerun {
			reruns++
		}
	}
	if reruns != 1 {
		t.Errorf("held report: %d rerun cases, want 1: %+v", reruns, heldTR.Cases)
	}

	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	feed(clk, r, events)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	rec, err := j.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rec.Tests, held.Tests) {
		t.Errorf("spilled totals %+v, held %+v", rec.Tests, held.Tests)
	}
	md, _ := j.Results(meta.Workspace, r.BuildNumber())
	if !strings.Contains(string(md), "1 passed on a rerun") {
		t.Errorf("results file does not say the rerun:\n%s", md)
	}
}
