package journal

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// TestReplayLeavesTheHistoryAlone: a run whose every test outcome was replayed (a test step
// served from the cache) gives the history no mark, so the history file is neither read nor
// written again (it was rewritten whole, a line per test, on every replay); a run with an
// outcome of its own still marks it.
func TestReplayLeavesTheHistoryAlone(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	cases := func(replayed int64) []protocol.TestResult {
		var out []protocol.TestResult
		for _, n := range []string{"a", "b", "c"} {
			out = append(out, protocol.TestResult{Test: protocol.TestID{Container: []string{"S"}, Case: n}, Outcome: protocol.TestPassed, ReplayedFrom: replayed})
		}
		return out
	}
	spec := func(job int64, replayed int64) streamSpec {
		return streamSpec{job: job, member: ".", order: []string{"test"}, cases: cases(replayed), status: protocol.JobSucceeded}
	}
	runJob(t, j, nil, meta, spec(1, 0))
	path := filepath.Join(j.wsDir(WorkspaceKey(meta.Workspace)), testHistoryFile)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	clk.Set(base + 5000)
	runJob(t, j, nil, meta, spec(2, base))
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a run of replayed outcomes rewrote the test history")
	}
	clk.Set(base + 9000)
	runJob(t, j, nil, meta, spec(3, 0))
	ws, _ := j.workspace(meta.Workspace, false)
	marks := ""
	j.eachTestHistory(ws, func(h *TestHistory) {
		if h.Test.Case == "a" {
			marks = h.History
		}
	})
	if marks != "PP" {
		t.Fatalf("history of a after a run, a replay and a run: %q, want PP", marks)
	}
}

// TestSettleDoesNotWaitForTheSync: a run's record is synced to disk after the run settled, off
// the job's path (the sync ran before the client heard the job finish: 4–13 ms a job, 65 ms after a
// large build); the settled record is readable at once, and Synced waits for the sync.
func TestSettleDoesNotWaitForTheSync(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	synced := make(chan string, 4)
	j, _, tmp := openTest(t, Options{})
	j.syncWritten = func(p string) error {
		<-release
		synced <- p
		return nil
	}
	meta := testMeta(tmp)
	done := make(chan *Recorder)
	go func() { done <- runJob(t, j, nil, meta, simple(1, protocol.JobSucceeded)) }()
	var r *Recorder
	select {
	case r = <-done:
	case <-time.After(hungAfter):
		close(release)
		t.Fatalf("the run's settle waited for its record's sync: %s", hung("settle"))
	}
	rec, err := j.Get(meta.Workspace, r.BuildNumber())
	if err != nil || rec.State != StateFinished {
		t.Fatalf("the settled record before its sync: %+v %v", rec, err)
	}
	close(release)
	j.Synced()
	select {
	case p := <-synced:
		if filepath.Base(p) != RecordFile {
			t.Errorf("synced %s", p)
		}
	default:
		t.Fatal("Synced returned before the record was synced")
	}
}

// TestCountTestsUpToDate: a test whose outcome was kept from an earlier run under the same inputs
// counts as replayed, whether jk replayed its step (ReplayedFrom on its cases or its container) or
// the test tool answered its container from its own cache (FromCache), with its cases reported one
// by one or by the container's counts alone.
func TestCountTestsUpToDate(t *testing.T) {
	t.Parallel()
	pass := func(cont, name string, from int64) CaseRecord {
		return CaseRecord{Member: ".", Result: protocol.TestResult{Test: protocol.TestID{Container: []string{cont}, Case: name}, Outcome: protocol.TestPassed, ReplayedFrom: from}}
	}
	cont := func(name string, tests int, from int64, cached bool) ContainerRecord {
		return ContainerRecord{Member: ".", Result: protocol.TestContainerResult{Container: []string{name}, Tests: tests, ReplayedFrom: from, FromCache: cached}}
	}
	tests := []struct {
		name            string
		cases           []CaseRecord
		conts           []ContainerRecord
		total, replayed int
	}{
		{name: "ran", cases: []CaseRecord{pass("a", "x", 0), pass("a", "y", 0)}, conts: []ContainerRecord{cont("a", 2, 0, false)}, total: 2},
		{name: "replayed by jk, cases one by one", cases: []CaseRecord{pass("a", "x", base), pass("a", "y", base)},
			conts: []ContainerRecord{cont("a", 2, base, false)}, total: 2, replayed: 2},
		{name: "from the tool's cache, cases one by one", cases: []CaseRecord{pass("a", "x", 0), pass("b", "y", 0), pass("b", "z", 0)},
			conts: []ContainerRecord{cont("a", 1, 0, true), cont("b", 2, 0, false)}, total: 3, replayed: 1},
		{name: "from the tool's cache, counts alone", conts: []ContainerRecord{cont("a", 4, 0, true), cont("b", 2, 0, false)}, total: 6, replayed: 4},
		{name: "replayed by jk, files under a suite with no record of its own",
			cases: []CaseRecord{
				{Member: "web", Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"web", "a.test.ts"}, Case: "x"}, Outcome: protocol.TestPassed, ReplayedFrom: base}},
				{Member: "web", Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"web", "b.test.ts"}, Case: "y"}, Outcome: protocol.TestPassed}},
			},
			conts: []ContainerRecord{
				{Member: "web", Result: protocol.TestContainerResult{Container: []string{"web", "a.test.ts"}, Tests: 1, ReplayedFrom: base}},
				{Member: "web", Result: protocol.TestContainerResult{Container: []string{"web", "b.test.ts"}, Tests: 1}},
			}, total: 2, replayed: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			total, replayed := 0, 0
			for _, c := range countTests(tc.cases, tc.conts) {
				total += c.total
				replayed += c.replayed
			}
			if total != tc.total || replayed != tc.replayed {
				t.Fatalf("total %d, replayed %d; want %d, %d", total, replayed, tc.total, tc.replayed)
			}
		})
	}
}
