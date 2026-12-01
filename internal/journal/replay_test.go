package journal

import (
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestReplayLeavesTheHistoryAlone: a run whose every test outcome was replayed (a test step
// served from the cache) gives the history no mark, so the history file is neither read nor
// written again (it was rewritten whole, a line per test, on every replay); a run with an
// outcome of its own still marks it.
func TestReplayLeavesTheHistoryAlone(t *testing.T) {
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
