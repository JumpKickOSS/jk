package journal

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// Walking a transcript page by page from its newest end reads every matching line once, in
// order, whatever the page's size against the ring's.
func TestDetailsWalkReadsEveryLineOnce(t *testing.T) {
	t.Parallel()
	const lines = 1000
	path := writeTranscript(t, lines)
	for _, tail := range []int{1, 7, 80, 400} {
		var walked []string
		next := 0
		for {
			p, err := ReadDetails(path, DetailsQuery{Tail: tail, Next: next, MaxBytes: 1 << 20})
			if err != nil {
				t.Fatal(err)
			}
			if p.Count != lines {
				t.Fatalf("count %d", p.Count)
			}
			page := make([]string, len(p.Events))
			for i, e := range p.Events {
				page[i] = string(e)
			}
			walked = append(page, walked...)
			if !p.Truncated {
				break
			}
			next = p.Next
		}
		if len(walked) != lines {
			t.Fatalf("tail %d: walked %d lines of %d", tail, len(walked), lines)
		}
		for i, l := range walked {
			if !strings.Contains(l, fmt.Sprintf(`"line %d"`, i)) {
				t.Fatalf("tail %d: line %d is %s", tail, i, l)
			}
		}
	}
	// Past the oldest there is nothing.
	if p, err := ReadDetails(path, DetailsQuery{Next: lines + 5}); err != nil || len(p.Events) != 0 || p.Truncated {
		t.Fatalf("past the oldest: %+v %v", p, err)
	}
}

// longLine is a transcript line past what a reader takes.
func longLine() string {
	return `{"type":"output","job":1,"seq":2,"line":"` + strings.Repeat("x", detailsLineMax) + `"}` + "\n"
}

// A line longer than a reader takes is skipped alone: the page and a recovered run hold what
// follows it.
func TestOneHugeLineHidesNothingAfterIt(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	events := loadStream(t, "conformance:build-stream")
	half := len(events) / 2
	feed(clk, r, events[:half])
	r.mu.Lock()
	r.flushLocked()
	r.mu.Unlock()
	f, err := os.OpenFile(r.DetailsPath(), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(longLine()); err != nil {
		t.Fatal(err)
	}
	f.Close()
	feed(clk, r, events[half:len(events)-1]) // all but job-finished: the daemon died
	r.mu.Lock()
	r.flushLocked()
	r.mu.Unlock()

	p, err := j.Details(meta.Workspace, r.BuildNumber(), DetailsQuery{})
	if err != nil || p.Count != 6 {
		t.Fatalf("a page past the huge line: %+v %v", p, err)
	}
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := j2.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != StateIncomplete || len(rec.Diagnostics) != 2 {
		t.Fatalf("recovered %s with %d diagnostics, want both sides of the huge line", rec.State, len(rec.Diagnostics))
	}
}

// The newest runs are read from the end of the history: a longer history costs no more, and a
// line a crash tore among them is not counted for a run.
func TestNewestStepRunsAreReadFromTheEnd(t *testing.T) {
	j, _, _ := openTest(t, Options{})
	short, long := "/ws/short", "/ws/long"
	stepHistory(t, j, short, 10, 50)
	ws := stepHistory(t, j, long, 118, 50)
	a := testing.AllocsPerRun(5, func() { j.StepRuns(short, 5) })
	b := testing.AllocsPerRun(5, func() { j.StepRuns(long, 5) })
	if b > a*1.2 {
		t.Errorf("5 newest of 118 runs cost %v allocations, of 10 %v", b, a)
	}

	path := filepath.Join(j.wsDir(ws.key), stepHistoryFile)
	add := func(s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	add(`{"build":119,"st` + "\n" + `{"build":120,"at":120}` + "\n" + `{"build":12`)
	builds := func(limit int) (out []int64) {
		for _, r := range j.StepRuns(long, limit) {
			out = append(out, r.Build)
		}
		return out
	}
	if got := builds(3); !slices.Equal(got, []int64{120, 118, 117}) {
		t.Errorf("newest three: %v", got)
	}
	if got := builds(0); len(got) != 119 {
		t.Errorf("every run: %d", len(got))
	}
}

// Settling a run counts the history's lines; it decodes none.
func TestCompactionKeepsTheNewestRuns(t *testing.T) {
	j, _, _ := openTest(t, Options{StepHistoryRuns: 10})
	dir := "/ws/c"
	ws := stepHistory(t, j, dir, 18, 200)
	settle := func(build int64) float64 {
		return testing.AllocsPerRun(1, func() {
			if err := j.appendStepHistory(ws, oneStep(build)); err != nil {
				t.Fatal(err)
			}
		})
	}
	if n := settle(20); n > 200 { // AllocsPerRun runs it twice: 20 lines, not yet over
		t.Errorf("a settle under the limit cost %v allocations: it decodes the history", n)
	}
	if n := len(j.StepRuns(dir, 0)); n != 20 {
		t.Fatalf("%d runs before the compaction", n)
	}
	if err := j.appendStepHistory(ws, oneStep(21)); err != nil {
		t.Fatal(err)
	}
	runs := j.StepRuns(dir, 0)
	if len(runs) != 10 || runs[0].Build != 21 || runs[9].Build != 12 {
		t.Fatalf("compacted to %d runs, %d down to %d", len(runs), runs[0].Build, runs[len(runs)-1].Build)
	}
}

func TestLastLines(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 300<<10)
	for _, c := range []struct {
		text string
		n    int
		want string
	}{
		{"", 1, ""},
		{"a\n", 1, "a\n"},
		{"a\nb\n", 1, "b\n"},
		{"a\nb", 1, "b"},
		{"a\nb\nc\n", 2, "b\nc\n"},
		{"a\nb\nc\n", 3, "a\nb\nc\n"},
		{"a\nb\nc\n", 9, "a\nb\nc\n"},
		{"a\n" + big + "\n" + big + "\n", 2, big + "\n" + big + "\n"},
		{"a\n\nb\n", 2, "\nb\n"},
	} {
		at, err := lastLines(strings.NewReader(c.text), int64(len(c.text)), c.n)
		if err != nil || c.text[at:] != c.want {
			t.Errorf("last %d of %.20q: at %d (%v)", c.n, c.text, at, err)
		}
	}
}

// What the maintenance pass does: old runs go in a workspace nobody builds in, and a workspace
// whose directory is gone goes with its last; one that is there, or was built lately, stays.
func TestPruneForgetsAGoneWorkspace(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{MaxAge: 48 * time.Hour})
	now := time.Now()
	clk.Set(now.UnixMilli())
	run := func(dir string) string {
		meta := testMeta(tmp)
		meta.Workspace, meta.LatestResults = dir, "-"
		runJob(t, j, nil, meta, simple(1, protocol.JobSucceeded))
		return j.wsDir(WorkspaceKey(dir))
	}
	here := t.TempDir()
	gone := filepath.Join(tmp, "gone")
	kept, dropped := run(here), run(gone)
	if n, err := j.Prune(); n != 0 || err != nil {
		t.Fatalf("within the age: pruned %d, %v", n, err)
	}
	if _, err := os.Stat(dropped); err != nil {
		t.Fatalf("a gone workspace built lately was forgotten: %v", err)
	}
	clk.Set(now.Add(72 * time.Hour).UnixMilli())
	recent := run(filepath.Join(tmp, "recent"))
	if n, err := j.Prune(); n != 2 || err != nil {
		t.Fatalf("pruned %d, %v", n, err)
	}
	for dir, want := range map[string]bool{kept: true, dropped: false, recent: true} {
		if _, err := os.Stat(dir); (err == nil) != want {
			t.Errorf("%s: kept %v, want %v", filepath.Base(dir), err == nil, want)
		}
	}
	if ws := j.Workspaces(); slices.Contains(ws, gone) || !slices.Contains(ws, here) {
		t.Errorf("workspaces after the prune: %v", ws)
	}
	// Built again, it starts anew; also under a journal that still holds the removed one.
	run(gone)
	if p := j.List(Filter{Workspace: gone}); len(p.Runs) != 1 {
		t.Errorf("built again: %d runs", len(p.Runs))
	}
}

// A journal that still indexes a workspace the home's other daemon removed makes it again.
func TestBeginInAWorkspaceTheOtherDaemonRemoved(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	meta.LatestResults = "-"
	runJob(t, j, nil, meta, simple(1, protocol.JobSucceeded))
	if err := os.RemoveAll(j.wsDir(WorkspaceKey(meta.Workspace))); err != nil {
		t.Fatal(err)
	}
	r := runJob(t, j, nil, meta, simple(2, protocol.JobSucceeded))
	if s, ok := j.FindJob(2); !ok || s.BuildNumber != r.BuildNumber() {
		t.Fatalf("the run after: %+v %v", s, ok)
	}
}

// Asking what a workspace's processes needed makes no workspace of it.
func TestRecallingMemoryMakesNoWorkspace(t *testing.T) {
	t.Parallel()
	j, _, _ := openTest(t, Options{})
	if s := j.RecallMemory("/never/built", "k"); s != nil {
		t.Fatalf("samples %v", s)
	}
	if _, err := os.Stat(j.wsDir(WorkspaceKey("/never/built"))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a workspace was made: %v", err)
	}
}

// Two daemons of one home hand out no job id twice, and go on from a lost count.
func TestJobIDsAreTheHomes(t *testing.T) {
	t.Parallel()
	j1, _, tmp := openTest(t, Options{})
	j2, err := Open(j1.Root(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := map[int64]int{}
	var wg sync.WaitGroup
	for _, j := range []*Journal{j1, j2} {
		wg.Go(func() {
			for range 50 {
				id, err := j.NextJob(0)
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				seen[id]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != 100 || seen[1] != 1 || seen[100] != 1 {
		t.Fatalf("%d distinct ids of 100", len(seen))
	}
	meta := testMeta(tmp)
	meta.LatestResults = "-"
	runJob(t, j1, nil, meta, simple(500, protocol.JobSucceeded))
	for _, damage := range []string{"", "torn"} {
		if err := os.WriteFile(filepath.Join(j1.Root(), jobFile), []byte(damage), 0o600); err != nil {
			t.Fatal(err)
		}
		if id, err := j2.NextJob(0); err != nil || id != 501 {
			t.Fatalf("after the count held %q: %d, %v", damage, id, err)
		}
	}
	if id, err := j1.NextJob(700); err != nil || id != 701 {
		t.Fatalf("above what a daemon numbered itself: %d, %v", id, err)
	}
}

// Each daemon's queries see the runs the other recorded, finished and pruned since it started.
func TestAnIndexFollowsTheOtherDaemon(t *testing.T) {
	t.Parallel()
	j1, clk, tmp := openTest(t, Options{})
	alive := func(Owner) bool { return true }
	j2, err := Open(j1.Root(), Options{OwnerAlive: alive})
	if err != nil {
		t.Fatal(err)
	}
	meta := testMeta(tmp)
	meta.LatestResults = "-"
	r, err := j1.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	if p := j2.List(Filter{Workspace: meta.Workspace}); len(p.Runs) != 1 || p.Runs[0].State != StateRunning {
		t.Fatalf("the other's running run: %+v", p.Runs)
	}
	events := loadStream(t, "conformance:build-stream")
	feed(clk, r, events)
	r.Close()
	rec, err := j1.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := j2.FindJob(rec.Job); !ok || s.State != StateFinished {
		t.Fatalf("the other's finished job %d: %+v %v", rec.Job, s, ok)
	}
	if n := len(j2.StepRuns(meta.Workspace, 0)); n != 1 {
		t.Errorf("the other's step history: %d runs", n)
	}
	// A run reserved whose record comes later is seen once it is written, though the directory's
	// time stamp no longer moves.
	dir := j1.runDir(WorkspaceKey(meta.Workspace), 9)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Dir(dir), old, old); err != nil {
		t.Fatal(err)
	}
	if p := j2.List(Filter{}); len(p.Runs) != 1 {
		t.Fatalf("a run with no record is listed: %+v", p.Runs)
	}
	late := &Record{Workspace: rec.Workspace, BuildNumber: 9, Job: 77, State: StateFinished, Status: protocol.JobSucceeded, BegunAt: 1}
	if err := j1.writeRecord(WorkspaceKey(meta.Workspace), late); err != nil {
		t.Fatal(err)
	}
	if s, ok := j2.FindJob(77); !ok || s.BuildNumber != 9 {
		t.Fatalf("the record written late: %+v %v", s, ok)
	}
	// Pruned by the other.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if s, ok := j2.FindJob(77); ok {
		t.Fatalf("a run the other pruned: %+v", s)
	}
}
