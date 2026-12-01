package pack

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// caseNames are the test cases the run reported so far, as "<container>/<case>".
func (w *ws) caseNames() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.events {
		if c, ok := e.(*protocol.TestCase); ok {
			out = append(out, strings.Join(c.Result.Test.Container, "/")+"/"+c.Result.Test.Case)
		}
	}
	return out
}

// A worker's jk:jsonl file report is read while the worker runs (the Java pack writes each test
// class that passed as it ends), not all after it: guava's test step spent 45 s after its last
// JVM ended reading, journaling and sending 864,000 cases. Read as it was written, it is not read
// again when the action ends.
func TestWorkerFileReportIsReadWhileItRuns(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_HOLD="+hold))
	lib := w.member("lib", "toy", `{"liveTests":"pass a/one\npass a/two\npass b/three"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	done := make(chan bool, 1)
	go func() { done <- w.run(context.Background(), w.plan(lib)).Success }()
	deadline := time.Now().Add(20 * time.Second)
	for len(w.caseNames()) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-done:
		t.Fatal("the action ended before it was let go")
	default:
	}
	if got := w.caseNames(); !slices.Equal(got, []string{"a/one", "a/two", "b/three"}) {
		t.Fatalf("while it ran: %q", got)
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Fatal("run failed")
	}
	if got := w.caseNames(); len(got) != 3 {
		t.Errorf("cases after it ended: %q, want each once", got)
	}
}

// A worker that dies after its report named whole containers runs again leaving them out (as it
// leaves out what passed under the key before): every case is reported once.
func TestWorkerRunAgainLeavesOutWhatItReported(t *testing.T) {
	die := filepath.Join(t.TempDir(), "died")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_DIE="+die))
	lib := w.member("lib", "toy", `{"liveTests":"pass a/one\npass a/two\npass b/three"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	r := w.run(context.Background(), w.plan(lib))
	if !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if _, err := os.Stat(die); err != nil {
		t.Fatal("the first execution did not die")
	}
	got := w.caseNames()
	slices.Sort(got)
	if !slices.Equal(got, []string{"a/one", "a/two", "b/three"}) {
		t.Errorf("cases: %q, want each once", got)
	}
}

// A result stored from a run whose classes were read live replays whole: every case once for a
// submitter that shows every case, the containers' counts and no passed case for one that shows
// only failures.
func TestLiveReportedRunReplaysWhole(t *testing.T) {
	for _, died := range []bool{false, true} {
		t.Run(map[bool]string{false: "whole", true: "died"}[died], func(t *testing.T) {
			var env []string
			if died {
				env = append(env, "JK_TOY_DIE="+filepath.Join(t.TempDir(), "died"))
			}
			w := newWS(t, []string{"toy"}, withEnv(env...))
			lib := w.member("lib", "toy", `{"liveTests":"pass a/one\npass a/two\npass b/three"}`, map[string]string{"src/a.txt": "pub fn a\n"})
			if r, _ := w.runX(w.plan(lib), RunOptions{}); !r.Success {
				t.Fatalf("run: %v", statuses(r))
			}
			for _, counts := range []bool{false, true} {
				w.reset()
				r, _ := w.runX(w.plan(lib), RunOptions{ReplayCounts: counts})
				if r.Nodes["lib:toy:live"].Status != sched.CachedHit {
					t.Fatalf("replay (counts %v): %v", counts, statuses(r))
				}
				tests := 0
				for _, c := range w.containers() {
					tests += c.Tests
				}
				got := w.caseNames()
				slices.Sort(got)
				want := []string{"a/one", "a/two", "b/three"}
				if counts {
					want = nil
				}
				if tests != 3 || !slices.Equal(got, want) {
					t.Errorf("replay (counts %v): containers count %d tests, cases %q; want 3 and %q", counts, tests, got, want)
				}
			}
		})
	}
}
