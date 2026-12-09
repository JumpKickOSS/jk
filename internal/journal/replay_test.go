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
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the run's settle waited for its record's sync")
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
