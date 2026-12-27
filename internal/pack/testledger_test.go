package pack

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// runX runs p through an executor of its own, so the test can read what the run recorded.
func (w *ws) runX(p *Plan, opts RunOptions) (*sched.Result, *Executor) {
	w.t.Helper()
	opts.Sink = w
	x := w.m.Executor(p, opts)
	r, err := w.s.Run(context.Background(), sched.Job{ID: "job", Graph: p.Graph, Runner: x, Cache: x, Mode: sched.KeepGoing})
	if err != nil {
		w.t.Fatal(err)
	}
	return r, x
}

func (w *ws) diagnosticCodes() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.events {
		if d, ok := e.(*protocol.DiagnosticEvent); ok && d.Diagnostic.Code != "" {
			out = append(out, d.Diagnostic.Code)
		}
	}
	return out
}

func (w *ws) containers() []protocol.TestContainerResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []protocol.TestContainerResult
	for _, e := range w.events {
		if c, ok := e.(*protocol.TestContainer); ok {
			out = append(out, c.Result)
		}
	}
	return out
}

func (w *ws) reset() {
	w.mu.Lock()
	w.events = nil
	w.mu.Unlock()
}

// A container that failed and then passes under the same key passed on a re-run: its container
// result says so, the run warns, and the executor names it. A green run leaves no ledger.
func TestPassedOnRerunUnderTheSameKey(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "flaky-now")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_FLAKY="+flag))
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\nflaky Shaky/b"}`, map[string]string{"src/a.txt": "x\n"})
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r, x := w.runX(w.plan(lib), RunOptions{})
	if r.Success || len(x.Reruns()) != 0 {
		t.Fatalf("first run: %v reruns %v", statuses(r), x.Reruns())
	}
	ledgers, _ := filepath.Glob(filepath.Join(w.root, "ws", "target", ".state", ".tests", "*.json"))
	if len(ledgers) != 1 {
		t.Fatalf("a red run keeps its ledger: %v", ledgers)
	}
	_ = os.Remove(flag)
	w.reset()
	r, x = w.runX(w.plan(lib), RunOptions{})
	if !r.Success {
		t.Fatalf("second run: %v", statuses(r))
	}
	if got := x.Reruns(); len(got) != 1 || got[0] != (TestRerun{Member: "lib", Container: "Shaky"}) {
		t.Fatalf("reruns %+v", got)
	}
	var marked []string
	for _, c := range w.containers() {
		if c.PassedOnRerun {
			marked = append(marked, c.Container[0])
		}
	}
	if !slices.Equal(marked, []string{"Shaky"}) || !slices.Contains(w.diagnosticCodes(), CodePassedOnRerun) {
		t.Fatalf("marked %v codes %v", marked, w.diagnosticCodes())
	}
	// Green, the suite run whole: no ledger is left.
	if ledgers, _ = filepath.Glob(filepath.Join(w.root, "ws", "target", ".state", ".tests", "*.json")); len(ledgers) != 0 {
		t.Fatalf("a green run leaves no ledger: %v", ledgers)
	}
	// Another key: a container that failed under the old one says nothing under the new one.
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w.runX(w.plan(lib), RunOptions{})
	_ = os.Remove(flag)
	w.write("lib", "src/a.txt", "y\n")
	w.reset()
	if _, x = w.runX(w.plan(lib), RunOptions{}); len(x.Reruns()) != 0 {
		t.Fatalf("a changed input is not a re-run: %v", x.Reruns())
	}
}

// A test action whose only failures are in quarantined containers succeeds with a warning and is
// not cached; a failure in any other container still fails it.
func TestQuarantinedFailuresDoNotFail(t *testing.T) {
	w := newWS(t, []string{"toy"})
	held := func(member, container string) bool { return member == "lib" && container == "Shaky" }
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\nfail Shaky/b"}`, map[string]string{"src/a.txt": "x\n"})
	r, x := w.runX(w.plan(lib), RunOptions{Quarantined: held})
	if !r.Success || r.Nodes["lib:toy:test"].Status != sched.Succeeded {
		t.Fatalf("quarantined failure: %v", statuses(r))
	}
	if !slices.Equal(x.QuarantinedFailed(), []string{"Shaky"}) || !slices.Contains(w.diagnosticCodes(), CodeQuarantinedFailed) {
		t.Fatalf("quarantined %v codes %v", x.QuarantinedFailed(), w.diagnosticCodes())
	}
	w.executed()
	if r, _ := w.runX(w.plan(lib), RunOptions{Quarantined: held}); r.Nodes["lib:toy:test"].Status == sched.CachedHit {
		t.Fatalf("a quarantined failure is not cached: %v", statuses(r))
	}
	if ran := strings.Join(w.executed(), "\n"); !strings.Contains(ran, "test") {
		t.Fatalf("the test ran again: %q", ran)
	}
	both := w.member("two", "toy", `{"tests":"fail Steady/a\nfail Shaky/b"}`, map[string]string{"src/a.txt": "x\n"})
	if r, _ := w.runX(w.plan(both), RunOptions{Quarantined: func(_, c string) bool { return c == "Shaky" }}); r.Success {
		t.Fatalf("a failure outside quarantine fails: %v", statuses(r))
	}
}

// A test whose result was lost fails the run whatever the quarantine holds, and its passing the next
// time under the same key is no pass on a re-run: nothing says it had failed.
func TestLostResultIsNeitherFlakyNorQuarantined(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "lost-now")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_FLAKY="+flag))
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\nlost Shaky/b"}`, map[string]string{"src/a.txt": "x\n"})
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	held := func(_, container string) bool { return container == "Shaky" }
	r, x := w.runX(w.plan(lib), RunOptions{Quarantined: held})
	if r.Success || len(x.QuarantinedFailed()) != 0 {
		t.Fatalf("a lost result in quarantine: %v, quarantined %v", statuses(r), x.QuarantinedFailed())
	}
	_ = os.Remove(flag)
	w.reset()
	r, x = w.runX(w.plan(lib), RunOptions{Quarantined: held})
	if !r.Success {
		t.Fatalf("second run: %v", statuses(r))
	}
	if len(x.Reruns()) != 0 || slices.Contains(w.diagnosticCodes(), CodePassedOnRerun) {
		t.Fatalf("called a pass on a re-run: %v, codes %v", x.Reruns(), w.diagnosticCodes())
	}
	for _, c := range w.containers() {
		if c.PassedOnRerun {
			t.Errorf("%v is marked passedOnRerun", c.Container)
		}
	}
}

func (w *ws) cases() []protocol.TestResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []protocol.TestResult
	for _, e := range w.events {
		if c, ok := e.(*protocol.TestCase); ok {
			out = append(out, c.Result)
		}
	}
	return out
}

// A red test action run again under the same key runs whole: what passed before is not left out,
// as a container may fail on what one before it left (a property, a static field), and a failed
// one never runs alone. A key whose last run went red (a --rerun after its green result was
// stored) is not answered from the cache until a run that runs what failed passes.
func TestARedSuiteRunsAgainWhole(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "flaky-now")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_FLAKY="+flag))
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\npass Steady/b\nflaky Shaky/c"}`, map[string]string{"src/a.txt": "x\n"})
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r, _ := w.runX(w.plan(lib), RunOptions{}); r.Success {
		t.Fatal("red first")
	}
	// Red again, nothing changed: every container runs, none replayed.
	w.reset()
	if r, _ := w.runX(w.plan(lib), RunOptions{}); r.Success {
		t.Fatalf("red again: %v", statuses(r))
	}
	ran, replayed := 0, 0
	for _, c := range w.cases() {
		if c.ReplayedFrom != 0 {
			replayed++
		} else {
			ran++
		}
	}
	if ran != 3 || replayed != 0 || slices.Contains(w.diagnosticCodes(), CodeTestsNotRerun) {
		t.Fatalf("red again: ran %d replayed %d codes %v, want all 3 run", ran, replayed, w.diagnosticCodes())
	}
	_ = os.Remove(flag)
	w.reset()
	r, _ := w.runX(w.plan(lib), RunOptions{})
	report, _ := os.ReadFile(filepath.Join(w.root, "ws", "target", "lib", "reports", "report.txt"))
	if !r.Success || !strings.Contains(string(report), "Steady/a") {
		t.Fatalf("green: %v %q", statuses(r), report)
	}
	w.reset()
	if r, _ = w.runX(w.plan(lib), RunOptions{}); r.Nodes["lib:toy:test"].Status != sched.CachedHit || len(w.cases()) != 3 {
		t.Fatalf("a hit on the green result: %v, %d cases", statuses(r), len(w.cases()))
	}
	// --rerun runs every container; red now, its key is red until what failed passes again.
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w.reset()
	if r, _ = w.runX(w.plan(lib), RunOptions{RerunTests: true}); r.Success || r.Nodes["lib:toy:test"].Status == sched.CachedHit {
		t.Fatalf("--rerun, red: %v", statuses(r))
	}
	w.reset()
	if r, _ = w.runX(w.plan(lib), RunOptions{}); r.Success || r.Nodes["lib:toy:test"].Status == sched.CachedHit {
		t.Fatalf("after a red --rerun the key is red: %v", statuses(r))
	}
	_ = os.Remove(flag)
	w.reset()
	if r, _ = w.runX(w.plan(lib), RunOptions{}); !r.Success || r.Nodes["lib:toy:test"].Status == sched.CachedHit {
		t.Fatalf("what failed passes in a run that runs it: %v", statuses(r))
	}
	w.reset()
	if r, _ = w.runX(w.plan(lib), RunOptions{}); r.Nodes["lib:toy:test"].Status != sched.CachedHit {
		t.Fatalf("green again, then a hit: %v", statuses(r))
	}
}

// TestReplayCountsLeavesPassedCasesOut: a test step served from the cache, for a submitter that
// shows only failures (RunOptions.ReplayCounts), sends its containers, which carry the counts, and
// no passed case; without it every case is sent again.
func TestReplayCountsLeavesPassedCasesOut(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\npass Steady/b\npass Other/c"}`, map[string]string{"src/a.txt": "x\n"})
	if r, _ := w.runX(w.plan(lib), RunOptions{}); !r.Success {
		t.Fatalf("first run: %v", statuses(r))
	}
	w.reset()
	r, _ := w.runX(w.plan(lib), RunOptions{ReplayCounts: true})
	if r.Nodes["lib:toy:test"].Status != sched.CachedHit {
		t.Fatalf("second run: %v", statuses(r))
	}
	tests := 0
	for _, c := range w.containers() {
		tests += c.Tests
		if c.ReplayedFrom == 0 {
			t.Errorf("container %v not marked replayed", c.Container)
		}
	}
	if n := len(w.cases()); n != 0 || tests != 3 {
		t.Fatalf("a replay for counts sent %d cases and containers counting %d tests, want 0 and 3", n, tests)
	}
	w.reset()
	if r, _ := w.runX(w.plan(lib), RunOptions{}); r.Nodes["lib:toy:test"].Status != sched.CachedHit || len(w.cases()) != 3 {
		t.Fatalf("a replay for every case sent %d cases", len(w.cases()))
	}
}

// TestJSONLReplayForCounts: a jk:jsonl report replayed for counts forwards its diagnostics, its
// containers, the cases that did not pass and a re-run's attempt, and drops the passed and
// skipped cases, whatever the spacing of their lines.
func TestJSONLReplayForCounts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "results.jsonl")
	lines := []string{
		`{"type":"test-case","result":{"test":{"container":["A"],"case":"a"},"outcome":"passed","durationMs":3}}`,
		`{"type":"test-case","result":{"test":{"container":["A"],"case":"b"},"outcome":"skipped"}}`,
		`{"type": "test-case", "result": {"test": {"container": ["A"], "case": "spaced"}, "outcome": "passed"}}`,
		`{"type":"test-case","result":{"test":{"container":["A"],"case":"c"},"outcome":"failed","message":"\"outcome\":\"passed\""}}`,
		`{"type":"test-case","result":{"test":{"container":["A"],"case":"d"},"outcome":"passed","attempt":2}}`,
		`{"type":"test-container","result":{"container":["A"],"tests":5,"failed":1,"skipped":1,"durationMs":9}}`,
		`{"type":"diagnostic","diagnostic":{"severity":"warning","message":"w"}}`,
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	readJSONLReportAs(p, 42, func(ev protocol.WorkerEvent) {
		switch {
		case ev.Case != nil:
			got = append(got, "case "+ev.Case.Test.Case)
		case ev.Container != nil:
			got = append(got, "container")
		case ev.Diagnostic != nil:
			got = append(got, "diagnostic")
		}
	}, true)
	want := []string{"case c", "case d", "container", "diagnostic"}
	if !slices.Equal(got, want) {
		t.Fatalf("forwarded %v, want %v", got, want)
	}
}
