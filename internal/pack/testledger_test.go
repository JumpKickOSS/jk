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
	// Green, with Steady left out: the ledger keeps what passed and nothing failed.
	ledgers, _ = filepath.Glob(filepath.Join(w.root, "ws", "target", ".state", ".tests", "*.json"))
	if len(ledgers) != 1 {
		t.Fatalf("ledgers %v", ledgers)
	}
	if b, _ := os.ReadFile(ledgers[0]); strings.Contains(string(b), `"failed":[`) || !strings.Contains(string(b), `"Steady"`) {
		t.Fatalf("ledger after the green run: %s", b)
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

// The per-container test cache: a red action run again under the same key leaves out the
// containers that passed, replays what they reported, and says so; its green result, stored
// without them, replays them from the ledger on a hit. --rerun runs everything.
func TestSettledContainersAreLeftOut(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "flaky-now")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_FLAKY="+flag))
	lib := w.member("lib", "toy", `{"tests":"pass Steady/a\npass Steady/b\nflaky Shaky/c"}`, map[string]string{"src/a.txt": "x\n"})
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r, _ := w.runX(w.plan(lib), RunOptions{}); r.Success {
		t.Fatal("red first")
	}
	_ = os.Remove(flag)
	w.reset()
	r, _ := w.runX(w.plan(lib), RunOptions{})
	if !r.Success {
		t.Fatalf("green second: %v", statuses(r))
	}
	ran, replayed := 0, 0
	for _, c := range w.cases() {
		if c.ReplayedFrom != 0 {
			replayed++
		} else {
			ran++
		}
	}
	report, _ := os.ReadFile(filepath.Join(w.root, "ws", "target", "lib", "reports", "report.txt"))
	if ran != 1 || replayed != 2 || strings.Contains(string(report), "Steady") || !slices.Contains(w.diagnosticCodes(), CodeTestsNotRerun) {
		t.Fatalf("ran %d replayed %d report %q codes %v", ran, replayed, report, w.diagnosticCodes())
	}
	// A hit on the stored green result replays the container it left out from the ledger.
	w.reset()
	r, _ = w.runX(w.plan(lib), RunOptions{})
	if r.Nodes["lib:toy:test"].Status != sched.CachedHit {
		t.Fatalf("third run: %v", statuses(r))
	}
	names := map[string]int{}
	for _, c := range w.cases() {
		names[c.Test.Container[0]+"/"+c.Test.Case]++
	}
	if len(names) != 3 || names["Steady/a"] != 1 || names["Shaky/c"] != 1 {
		t.Fatalf("a hit replays %v", names)
	}
	// --rerun runs every container.
	w.reset()
	r, _ = w.runX(w.plan(lib), RunOptions{RerunTests: true})
	report, _ = os.ReadFile(filepath.Join(w.root, "ws", "target", "lib", "reports", "report.txt"))
	if !r.Success || r.Nodes["lib:toy:test"].Status == sched.CachedHit || !strings.Contains(string(report), "Steady/a") {
		t.Fatalf("--rerun: %v %q", statuses(r), report)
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
