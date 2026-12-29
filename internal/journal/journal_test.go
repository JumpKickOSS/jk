package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/protocol"
)

// stream builds a small job's events: one member, the given steps (each succeeded unless named in
// statuses), test cases, and a finish with status.
type streamSpec struct {
	job     int64
	member  string
	steps   map[string]string // step → status
	order   []string
	cases   []protocol.TestResult
	ctrs    []protocol.TestContainerResult
	outputs int
	status  protocol.JobStatus
	noop    string
	exit    int
}

func (s streamSpec) events() []protocol.JobEvent {
	var out []protocol.JobEvent
	seq := int64(0)
	add := func(e protocol.JobEvent, t int64) {
		seq++
		protocol.Stamp(e, s.job, seq)
		e.Header().T = t
		out = append(out, e)
	}
	add(&protocol.JobStarted{Verb: "build", Dir: "/ws"}, 0)
	var ps []protocol.PlanStep
	for _, st := range s.order {
		ps = append(ps, protocol.PlanStep{Step: st, Kind: "test:" + st, Stage: st})
	}
	add(&protocol.Plan{Members: []protocol.PlanMember{{Member: s.member, Name: s.member, Steps: ps}}}, 1)
	t := int64(2)
	for _, st := range s.order {
		add(&protocol.StepStarted{StepRef: protocol.StepRef{Member: s.member, Step: st}, Kind: "test:" + st}, t)
		for i := 0; i < s.outputs; i++ {
			add(&protocol.Output{Member: s.member, Step: st, Line: strings.Repeat("o", 100)}, t)
		}
		if st == "test" {
			for _, c := range s.cases {
				add(&protocol.TestCase{StepRef: protocol.StepRef{Member: s.member, Step: st}, Result: c}, t)
			}
			for _, c := range s.ctrs {
				add(&protocol.TestContainer{StepRef: protocol.StepRef{Member: s.member, Step: st}, Result: c}, t)
			}
		}
		t += 100
		status := s.steps[st]
		if status == "" {
			status = "succeeded"
		}
		add(&protocol.StepFinished{StepRef: protocol.StepRef{Member: s.member, Step: st}, Status: status, DurationMs: 100}, t)
	}
	add(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: s.job, Status: s.status, DurationMs: t, Noop: s.noop, ExitCode: s.exit}}, t)
	return out
}

func runJob(t testing.TB, j *Journal, clk *fakeClock, meta Meta, s streamSpec) *Recorder {
	t.Helper()
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.events() {
		if clk != nil {
			clk.mu.Lock()
			clk.t++
			clk.mu.Unlock()
		}
		r.Consume(e)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

func simple(job int64, status protocol.JobStatus) streamSpec {
	return streamSpec{job: job, member: ".", order: []string{"compile"}, status: status}
}

// The record and the results file give the code the command exits with, whatever jk would derive.
func TestTheRecordHasTheOutcomesExitCode(t *testing.T) {
	for _, tc := range []struct {
		status     protocol.JobStatus
		exit, want int
	}{
		{protocol.JobFailed, 6, 6},
		{protocol.JobFailed, 0, 1}, // an outcome that names none
		{protocol.JobSucceeded, 0, 0},
	} {
		j, _, _ := openTest(t, Options{})
		s := simple(1, tc.status)
		s.exit = tc.exit
		ws := t.TempDir()
		runJob(t, j, nil, Meta{Workspace: ws, Dir: ws, Verb: "lock", Trigger: "cli"}, s)
		b, err := os.ReadFile(filepath.Join(ws, "target", "jk-results.md"))
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf("exit %d", tc.want); !strings.Contains(string(b), want) {
			t.Errorf("%s, exit %d: the results file has no %q:\n%s", tc.status, tc.exit, want, b)
		}
	}
}

func TestBuildNumbersListAndFilters(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	a, b := testMeta(tmp), testMeta(tmp)
	b.Workspace = "/other/ws"
	b.Trigger = "mcp"
	for i := 0; i < 3; i++ {
		clk.Set(base + int64(i)*1000)
		r := runJob(t, j, nil, a, simple(int64(10+i), protocol.JobSucceeded))
		if r.BuildNumber() != int64(i+1) {
			t.Fatalf("build %d, want %d", r.BuildNumber(), i+1)
		}
	}
	clk.Set(base + 5000)
	rb := runJob(t, j, nil, b, simple(20, protocol.JobFailed))
	if rb.BuildNumber() != 1 {
		t.Fatalf("other workspace numbers from 1, got %d", rb.BuildNumber())
	}

	// A run names its workspace in the host's separators, as a job names its directory (\other\ws
	// on Windows, not the /other/ws it was given).
	all := j.List(Filter{})
	if len(all.Runs) != 4 || all.Runs[0].Workspace != filepath.Clean("/other/ws") || all.Runs[1].BuildNumber != 3 {
		t.Fatalf("newest first: %+v", all.Runs)
	}
	if p := j.List(Filter{Workspace: "/contract/ws"}); len(p.Runs) != 3 {
		t.Errorf("workspace filter: %d", len(p.Runs))
	}
	if p := j.List(Filter{Failed: true}); len(p.Runs) != 1 || p.Runs[0].Job != 20 {
		t.Errorf("failed filter: %+v", p.Runs)
	}
	if p := j.List(Filter{Trigger: "mcp"}); len(p.Runs) != 1 {
		t.Errorf("trigger filter: %d", len(p.Runs))
	}
	if p := j.List(Filter{DirPrefix: "/contract"}); len(p.Runs) != 3 {
		t.Errorf("dir prefix: %d", len(p.Runs))
	}
	if p := j.List(Filter{Since: base + 1000, Until: base + 5000}); len(p.Runs) != 2 {
		t.Errorf("since/until: %d", len(p.Runs))
	}
	// Paging walks every run once.
	var seen []int64
	f := Filter{Limit: 1}
	for {
		p := j.List(f)
		for _, s := range p.Runs {
			seen = append(seen, s.Job)
		}
		if p.Next == "" {
			break
		}
		f.Cursor = p.Next
	}
	if fmt.Sprint(seen) != "[20 12 11 10]" {
		t.Errorf("pages: %v", seen)
	}
	if s, ok := j.FindJob(11); !ok || s.BuildNumber != 2 || s.ResultsPath == "" {
		t.Errorf("find job: %+v", s)
	}
	if s, ok := j.Last("/contract/ws", Filter{}); !ok || s.BuildNumber != 3 {
		t.Errorf("last: %+v", s)
	}
	if _, err := j.Get("/contract/ws", 99); err != ErrNotFound {
		t.Errorf("missing run: %v", err)
	}

	// A reopened journal reads the same index, and numbering continues.
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	if p := j2.List(Filter{}); len(p.Runs) != 4 {
		t.Errorf("reopened: %d runs", len(p.Runs))
	}
	if r := runJob(t, j2, nil, a, simple(30, protocol.JobSucceeded)); r.BuildNumber() != 4 {
		t.Errorf("numbering after reopen: %d", r.BuildNumber())
	}
}

func TestCrashRecoveryRebuildsAnIncompleteRecord(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, err := j.Begin(meta)
	if err != nil {
		t.Fatal(err)
	}
	events := loadStream(t, "conformance:build-stream")
	// The daemon dies after the test step started: the transcript holds what reached it.
	var cut int
	for i, e := range events {
		if e.EventType() == protocol.EvStepWaiting {
			cut = i
			break
		}
	}
	feed(clk, r, events[:cut+1])
	r.mu.Lock()
	r.flushLocked()
	r.mu.Unlock()
	// A torn last line, as a crash mid-write leaves.
	f, _ := os.OpenFile(r.DetailsPath(), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"job":7,"seq":99,"type":"out`)
	f.Close()

	clk.Set(base + 60_000)
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := j2.Get(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != StateIncomplete || rec.IncompleteReason == "" || rec.Status != "" || rec.Owner != nil {
		t.Fatalf("state %s reason %q status %q owner %v", rec.State, rec.IncompleteReason, rec.Status, rec.Owner)
	}
	var test, compile *StepRecord
	for i := range rec.Members {
		for k := range rec.Members[i].Steps {
			s := &rec.Members[i].Steps[k]
			switch rec.Members[i].Member + "/" + s.Step {
			case "app/test":
				test = s
			case "lib/compile":
				compile = s
			}
		}
	}
	if test == nil || test.Status != StatusInterrupted || compile == nil || compile.Status != "succeeded" || compile.DurationMs != 629 {
		t.Fatalf("steps: test %+v compile %+v", test, compile)
	}
	if len(rec.Diagnostics) != 1 {
		t.Errorf("diagnostics kept: %d", len(rec.Diagnostics))
	}
	md, err := j2.Results(meta.Workspace, r.BuildNumber())
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, string(md), "# jk results — INCOMPLETE", "- `app` `test` interrupted", "| app | `test` | INTERRUPTED |")
	if s := j2.List(Filter{State: StateIncomplete}); len(s.Runs) != 1 {
		t.Errorf("listed incomplete: %d", len(s.Runs))
	}
	// An incomplete run teaches the step history nothing.
	if runs := j2.StepRuns(meta.Workspace, 0); len(runs) != 0 {
		t.Errorf("step history from an incomplete run: %+v", runs)
	}
}

func TestRecoveryOfARunWhoseFinishReachedTheTranscript(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	events := loadStream(t, "conformance:build-stream")
	// Simulate a crash between the transcript and the record: write the whole transcript by hand.
	var buf bytes.Buffer
	for _, e := range events {
		b, _ := json.Marshal(e)
		buf.Write(append(b, '\n'))
	}
	os.WriteFile(r.DetailsPath(), buf.Bytes(), 0o600)
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := j2.Get(meta.Workspace, r.BuildNumber())
	if rec.State != StateFinished || rec.Status != protocol.JobFailed || rec.Tests == nil || rec.Tests.Total != 3 {
		t.Fatalf("%+v", rec)
	}
}

func TestCloseWithoutFinishIsIncomplete(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	events := loadStream(t, "conformance:build-stream")
	feed(clk, r, events[:10])
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil { // idempotent
		t.Fatal(err)
	}
	r.Consume(events[10]) // after settling: ignored
	rec, _ := j.Get(meta.Workspace, r.BuildNumber())
	if rec.State != StateIncomplete || rec.LastSeq != 10 {
		t.Fatalf("state %s lastSeq %d", rec.State, rec.LastSeq)
	}
}

// A successor daemon opened while its predecessor still drains a job must leave that run alone:
// it reads it as running while the predecessor lives, sees it finish, and recovers it only once
// the predecessor is gone (review C9).
func TestSuccessorFollowsALivePredecessorsRun(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	feed(clk, r, loadStream(t, "conformance:build-stream")[:5])
	if rec, _ := j.Get(meta.Workspace, r.BuildNumber()); rec.State != StateRunning {
		t.Fatalf("own live run: %s", rec.State)
	}
	// A second run, of another workspace, whose daemon will die before it finishes.
	meta2 := meta
	meta2.Workspace = "/contract/ws2"
	meta2.LatestResults = "-"
	r2, _ := j.Begin(meta2)
	feed(clk, r2, loadStream(t, "conformance:build-stream")[:5])
	r2.mu.Lock()
	r2.flushLocked()
	r2.mu.Unlock()
	var mu sync.Mutex
	alive := true
	j2, err := Open(j.Root(), Options{Now: clk.Now, OwnerAlive: func(Owner) bool { mu.Lock(); defer mu.Unlock(); return alive }})
	if err != nil {
		t.Fatal(err)
	}
	if rec, _ := j2.Get(meta.Workspace, r.BuildNumber()); rec.State != StateRunning {
		t.Fatalf("live predecessor's run read by the successor: %s", rec.State)
	}
	if s, ok := j2.Last(meta.Workspace, Filter{}); ok {
		t.Fatalf("a running run is not the last settled one: %+v", s)
	}
	feed(clk, r, loadStream(t, "conformance:build-stream")[5:])
	r.Close()
	rec, _ := j2.Get(meta.Workspace, r.BuildNumber())
	if rec.State != StateFinished {
		t.Fatalf("predecessor's run after it finished: %s", rec.State)
	}
	if p := j2.List(Filter{Workspace: meta.Workspace}); len(p.Runs) != 1 || p.Runs[0].State != StateFinished {
		t.Fatalf("successor's list after the predecessor finished: %+v", p.Runs)
	}

	// The second run's daemon dies (it never settles the run): the successor recovers it on the
	// next query.
	if p := j2.List(Filter{Workspace: meta2.Workspace}); len(p.Runs) != 1 || p.Runs[0].State != StateRunning {
		t.Fatalf("second run while its daemon lives: %+v", p.Runs)
	}
	mu.Lock()
	alive = false
	mu.Unlock()
	if p := j2.List(Filter{Workspace: meta2.Workspace}); len(p.Runs) != 1 || p.Runs[0].State != StateIncomplete {
		t.Fatalf("second run after its daemon died: %+v", p.Runs)
	}
	rec2, _ := j2.Get(meta2.Workspace, r2.BuildNumber())
	if rec2.State != StateIncomplete || len(rec2.Members) == 0 {
		t.Fatalf("recovered record: %s %+v", rec2.State, rec2.Members)
	}
}

// Two daemons recording runs of one workspace at once (a successor and a draining predecessor)
// must not lose each other's history rows (review C9).
func TestTwoJournalsShareOneWorkspacesHistory(t *testing.T) {
	t.Parallel()
	j1, _, tmp := openTest(t, Options{})
	j2, err := Open(j1.Root(), Options{OwnerAlive: func(Owner) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	meta := testMeta(tmp)
	meta.LatestResults = "-"
	const runs = 20
	var wg sync.WaitGroup
	for _, j := range []*Journal{j1, j2} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < runs; i++ {
				cs := []protocol.TestResult{tc("pkg", "TestShared", protocol.TestPassed, 10)}
				runJob(t, j, nil, meta, streamSpec{job: int64(i), member: ".", order: []string{"test"}, cases: cs, status: protocol.JobSucceeded})
			}
		}()
	}
	wg.Wait()
	hist, _ := j1.readTestHistory(j1.workspaces[WorkspaceKey(meta.Workspace)])
	for _, h := range hist {
		if len(h.History) != 2*runs {
			t.Fatalf("test history kept %d of %d runs: %q", len(h.History), 2*runs, h.History)
		}
	}
	if n := len(j1.readStepRuns(j1.workspaces[WorkspaceKey(meta.Workspace)], 0)); n != 2*runs {
		t.Fatalf("step history kept %d of %d runs", n, 2*runs)
	}
}

func TestRetentionKeepsTheNewestAndDropsNoopsFirst(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{MaxRuns: 3, MaxAge: 48 * time.Hour})
	meta := testMeta(tmp)
	specs := []streamSpec{
		simple(1, protocol.JobSucceeded),
		{job: 2, member: ".", order: []string{"compile"}, steps: map[string]string{"compile": "cached"}, status: protocol.JobSucceeded, noop: "up to date"},
		simple(3, protocol.JobFailed),
		{job: 4, member: ".", order: []string{"compile"}, steps: map[string]string{"compile": "cached"}, status: protocol.JobSucceeded, noop: "up to date"},
		simple(5, protocol.JobSucceeded),
	}
	for i, s := range specs {
		clk.Set(base + int64(i)*1000)
		runJob(t, j, nil, meta, s)
	}
	var kept []int64
	for _, s := range j.List(Filter{}).Runs {
		kept = append(kept, s.Job)
	}
	// Five runs, three kept: the no-ops go before any run that did work.
	if fmt.Sprint(kept) != "[5 3 1]" {
		t.Fatalf("kept %v", kept)
	}
	if _, err := os.Stat(filepath.Join(j.wsDir(WorkspaceKey(meta.Workspace)), runsDir, "2")); !os.IsNotExist(err) {
		t.Errorf("run 2 still on disk: %v", err)
	}
	// What a jkd killed mid-write staged goes too, an hour later.
	staged := filepath.Join(j.wsDir(WorkspaceKey(meta.Workspace)), ".put-w-1-x-1.tmp")
	if err := os.WriteFile(staged, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(staged, time.UnixMilli(base), time.UnixMilli(base)); err != nil {
		t.Fatal(err)
	}
	// Past the age, everything settled goes; numbers keep rising.
	clk.Set(base + 72*int64(time.Hour/time.Millisecond))
	if n, err := j.Prune(); err != nil || n != 3 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Errorf("a dead writer's staged file is still there: %v", err)
	}
	if r := runJob(t, j, nil, meta, simple(6, protocol.JobSucceeded)); r.BuildNumber() != 6 {
		t.Errorf("number after pruning: %d", r.BuildNumber())
	}
}

// TestRetentionKeepsTheRunThatJustSettled: with the count full of runs that did work, a no-op run
// that settles is kept (its verdict is about to be read), and the oldest run goes instead.
func TestRetentionKeepsTheRunThatJustSettled(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{MaxRuns: 2, MaxAge: 48 * time.Hour})
	meta := testMeta(tmp)
	noop := func(job int64) streamSpec {
		return streamSpec{job: job, member: ".", order: []string{"compile"}, steps: map[string]string{"compile": "cached"}, status: protocol.JobSucceeded, noop: "up to date"}
	}
	for i, s := range []streamSpec{simple(1, protocol.JobSucceeded), simple(2, protocol.JobSucceeded), noop(3), noop(4)} {
		clk.Set(base + int64(i)*1000)
		runJob(t, j, nil, meta, s)
		if _, ok := j.FindJob(s.job); !ok {
			t.Errorf("job %d is gone as it settled", s.job)
		}
	}
	var kept []int64
	for _, s := range j.List(Filter{}).Runs {
		kept = append(kept, s.Job)
	}
	if fmt.Sprint(kept) != "[4 2]" {
		t.Fatalf("kept %v", kept)
	}
}

func TestConcurrentRecorders(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{FlushInterval: time.Millisecond})
	const workers, perWorker = 8, 6
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			meta := testMeta(tmp)
			if w%2 == 1 {
				meta.Workspace = fmt.Sprintf("/ws/%d", w)
			}
			meta.LatestResults = "-"
			for i := 0; i < perWorker; i++ {
				job := int64(w*100 + i)
				s := streamSpec{job: job, member: ".", order: []string{"compile", "test"}, outputs: 3, status: protocol.JobFailed,
					cases: []protocol.TestResult{
						tc("pkg", "TestA", protocol.TestPassed, 5),
						tc("pkg", fmt.Sprintf("TestB%d", i%2), protocol.TestFailed, 7),
					}}
				r, err := j.Begin(meta)
				if err != nil {
					errs <- err
					return
				}
				for _, e := range s.events() {
					r.Consume(e)
					if i%3 == 0 {
						go j.List(Filter{Limit: 5}) // readers race the writers
					}
				}
				if err := r.Close(); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	all := j.List(Filter{Limit: 1000})
	if len(all.Runs) != workers*perWorker {
		t.Fatalf("%d runs", len(all.Runs))
	}
	seen := map[string]bool{}
	for _, s := range all.Runs {
		k := fmt.Sprintf("%s#%d", s.Workspace, s.BuildNumber)
		if seen[k] {
			t.Fatalf("build number handed out twice: %s", k)
		}
		seen[k] = true
		if s.State != StateFinished {
			t.Errorf("%s: %s", k, s.State)
		}
		rec, err := j.Get(s.Workspace, s.BuildNumber)
		if err != nil || rec.Tests == nil || rec.Tests.Total != 2 {
			t.Errorf("%s: %v %+v", k, err, rec)
		}
	}
	// The shared workspace's test history saw every run of TestA.
	hist, _ := j.readTestHistory(j.workspaces[WorkspaceKey("/contract/ws")])
	h := hist[historyKey(".", protocol.TestID{Container: []string{"pkg"}, Case: "TestA"})]
	if h == nil || len(h.History) != 4*perWorker {
		t.Fatalf("history: %+v", h)
	}
}

func TestDetailsPaging(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	feed(clk, r, loadStream(t, "conformance:build-stream"))
	r.Close()
	n := r.BuildNumber()

	p, err := j.Details(meta.Workspace, n, DetailsQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// Default: diagnostics and step finishes: 2 diagnostics, 4 step-finished.
	if p.Count != 6 || len(p.Events) != 6 || p.Truncated {
		t.Fatalf("default page: count %d events %d truncated %v", p.Count, len(p.Events), p.Truncated)
	}
	first, _ := protocol.DecodeJobEvent(p.Events[0])
	if first.EventType() != protocol.EvDiagnostic {
		t.Errorf("oldest first: %s", first.EventType())
	}
	// Paging from the newest end.
	p1, _ := j.Details(meta.Workspace, n, DetailsQuery{Tail: 4})
	if len(p1.Events) != 4 || !p1.Truncated || p1.Next != 4 {
		t.Fatalf("page 1: %d %v %d", len(p1.Events), p1.Truncated, p1.Next)
	}
	p2, _ := j.Details(meta.Workspace, n, DetailsQuery{Tail: 4, Next: p1.Next})
	if len(p2.Events) != 2 || p2.Truncated {
		t.Fatalf("page 2: %d %v", len(p2.Events), p2.Truncated)
	}
	if string(p2.Events[1]) == string(p1.Events[0]) {
		t.Error("pages overlap")
	}
	// The byte budget keeps the newest event and says what it left.
	p3, _ := j.Details(meta.Workspace, n, DetailsQuery{MaxBytes: 10})
	if len(p3.Events) != 1 || !p3.Truncated || p3.Next != 1 {
		t.Fatalf("budget: %d %v %d", len(p3.Events), p3.Truncated, p3.Next)
	}
	last, _ := protocol.DecodeJobEvent(p3.Events[0])
	if sf, ok := last.(*protocol.StepFinished); !ok || sf.Step != "test" {
		t.Errorf("newest kept: %+v", last)
	}
	pAll, _ := j.Details(meta.Workspace, n, DetailsQuery{Types: []string{"*"}, Tail: 1000, MaxBytes: 1 << 20})
	if pAll.Count != 29 || len(pAll.Events) != 29 {
		t.Errorf("all: %d %d", pAll.Count, len(pAll.Events))
	}
	if _, err := j.Details(meta.Workspace, 42, DetailsQuery{}); err != ErrNotFound {
		t.Errorf("missing: %v", err)
	}
}

func TestDetailsAreWrittenLiveAndCapped(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{FlushInterval: 5 * time.Millisecond, MaxDetailsBytes: 4096})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	events := streamSpec{job: 1, member: ".", order: []string{"compile"}, outputs: 100, status: protocol.JobSucceeded}.events()
	r.Consume(events[0])
	r.Consume(&protocol.Output{EventHeader: protocol.EventHeader{Job: 1, Seq: 2, Type: protocol.EvOutput}, Line: "one line"})
	waitUntil(t, "transcript in the file mid-run", func() bool {
		b, _ := os.ReadFile(r.DetailsPath())
		return bytes.Contains(b, []byte("job-started"))
	})
	for _, e := range events[1:] {
		r.Consume(e)
	}
	r.Close()
	rec, _ := j.Get(meta.Workspace, r.BuildNumber())
	if rec.OutputDropped == 0 || rec.OutputLines != 101 {
		t.Fatalf("dropped %d lines %d", rec.OutputDropped, rec.OutputLines)
	}
	b, _ := os.ReadFile(r.DetailsPath())
	if !bytes.Contains(b, []byte(`"type":"job-finished"`)) || len(b) > 4096+1024 {
		t.Errorf("cap: %d bytes, finished %v", len(b), bytes.Contains(b, []byte("job-finished")))
	}
}

func TestFlakyAndSlowestTests(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	outcomes := []struct{ x, y protocol.TestOutcome }{
		{protocol.TestPassed, protocol.TestPassed},
		{protocol.TestFailed, protocol.TestPassed},
		{protocol.TestPassed, protocol.TestPassed},
		{protocol.TestPassed, protocol.TestPassed},
	}
	for i, o := range outcomes {
		cs := []protocol.TestResult{
			tc("pkg", "TestFlips", o.x, 10),
			tc("pkg", "TestStable", protocol.TestPassed, int64(2000+i*100)),
		}
		if i == 2 { // fails, then passes on its retry in the same run
			f := tc("pkg", "TestRerun", protocol.TestFailed, 5)
			f.Attempt = 1
			p := tc("pkg", "TestRerun", protocol.TestPassed, 5)
			p.Attempt = 2
			cs = append(cs, f, p)
		}
		if i == 3 {
			cs = append(cs, tc("pkg", "TestFlips", protocol.TestFailed, 10)) // a parameterised row fails the run's mark
		}
		clk.Set(base + int64(i)*1000)
		runJob(t, j, nil, meta, streamSpec{job: int64(i), member: ".", order: []string{"test"}, cases: cs, status: protocol.JobSucceeded})
	}
	fl, err := j.Flaky(meta.Workspace, FlakyQuery{})
	if err != nil {
		t.Fatal(err)
	}
	// TestFlips broke, was fixed and broke again over runs of different sources: not flaky.
	if len(fl) != 1 || fl[0].Test.Case != "TestRerun" || fl[0].Reruns != 1 {
		t.Fatalf("flaky: %+v", fl)
	}
	slow, _ := j.SlowestTests(meta.Workspace, SlowQuery{})
	if len(slow) != 1 || slow[0].Test.Case != "TestStable" || slow[0].MedianMs != 2150 || slow[0].LastMs != 2300 || slow[0].Samples != 4 {
		t.Fatalf("slowest: %+v", slow)
	}
	if s, _ := j.SlowestTests(meta.Workspace, SlowQuery{MinMs: 1}); len(s) != 3 {
		t.Errorf("min 1ms: %+v", s)
	}
}

// A run that lost a test's result says nothing of its flakiness, nor does its passing on a later
// attempt.
func TestAnAbortedTestIsNotFlaky(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	for i, cs := range [][]protocol.TestResult{
		{tc("pkg", "TestLost", protocol.TestPassed, 10)},
		{tc("pkg", "TestLost", protocol.TestAborted, 10)},
		{tc("pkg", "TestLost", protocol.TestAborted, 10), tc("pkg", "TestLost", protocol.TestPassed, 10)},
	} {
		clk.Set(base + int64(i)*1000)
		runJob(t, j, nil, meta, streamSpec{job: int64(i), member: ".", order: []string{"test"}, cases: cs, status: protocol.JobSucceeded})
	}
	fl, err := j.Flaky(meta.Workspace, FlakyQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fl) != 0 {
		t.Errorf("flaky: %+v", fl)
	}
}

// Two cases reported under one name in one run, neither said to be a later attempt, are no test
// that failed and passed: the failure stands, in either order, and the test is not flaky. A pass
// at a later attempt is one.
func TestASecondReportTakesNoFailureBack(t *testing.T) {
	t.Parallel()
	failed, passed := tc("pkg", "Same", protocol.TestFailed, 10), tc("pkg", "Same", protocol.TestPassed, 10)
	later := passed
	later.Attempt = 2
	for _, c := range []struct {
		name  string
		cases []protocol.TestResult
		want  protocol.TestOutcome
		flaky int
	}{
		{"fails first", []protocol.TestResult{failed, passed}, protocol.TestFailed, 0},
		{"fails last", []protocol.TestResult{passed, failed}, protocol.TestFailed, 0},
		{"fails between", []protocol.TestResult{passed, failed, passed}, protocol.TestFailed, 0},
		{"a later attempt", []protocol.TestResult{failed, later}, protocol.TestPassed, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			j, _, tmp := openTest(t, Options{})
			meta := testMeta(tmp)
			runJob(t, j, nil, meta, streamSpec{job: 1, member: ".", order: []string{"test"}, cases: c.cases, status: protocol.JobFailed})
			tr, err := j.Tests(meta.Workspace, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(tr.Cases) != 1 || tr.Cases[0].Result.Outcome != c.want || tr.Cases[0].Rerun != (c.flaky > 0) {
				t.Errorf("cases %+v, want one %s", tr.Cases, c.want)
			}
			fl, err := j.Flaky(meta.Workspace, FlakyQuery{})
			if err != nil || len(fl) != c.flaky {
				t.Errorf("flaky: %+v, %v", fl, err)
			}
		})
	}
}

func TestStepRunsForTheEtaModel(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{StepHistoryRuns: 3})
	meta := testMeta(tmp)
	for i := 0; i < 8; i++ {
		m := meta
		if i%2 == 1 {
			m.Request = &protocol.BuildRequest{Force: true}
		}
		s := streamSpec{job: int64(i), member: "lib", order: []string{"compile", "test"}, status: protocol.JobSucceeded}
		if i == 7 {
			s.steps = map[string]string{"compile": "cached"}
		}
		clk.Set(base + int64(i)*1000)
		runJob(t, j, nil, m, s)
	}
	runs := j.StepRuns(meta.Workspace, 0)
	// Compacted past twice the runs kept: never more than 2×3 lines, newest first.
	if len(runs) > 6 || runs[0].Build != 8 {
		t.Fatalf("runs: %d, newest %d", len(runs), runs[0].Build)
	}
	if fmt.Sprint(runs[0].Frontier) != "[lib]" || runs[0].Shape != "forced" || runs[1].Shape != "default" {
		t.Errorf("frontier %v shapes %q %q", runs[0].Frontier, runs[0].Shape, runs[1].Shape)
	}
	slow := j.SlowestSteps(meta.Workspace, SlowQuery{MinMs: 1})
	if len(slow) != 2 || slow[0].MedianMs != 100 {
		t.Errorf("slowest steps: %+v", slow)
	}
}

func TestHoldAndSuspensionAreChargedToStepsInFlight(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	r, _ := j.Begin(meta)
	feed(clk, r, loadStream(t, "testdata/../keep-going"))
	r.Close()
	rec, _ := j.Get(meta.Workspace, r.BuildNumber())
	for _, m := range rec.Members {
		for _, s := range m.Steps {
			if m.Member == "c" && s.Step == "build" && s.HoldMs != 300 {
				t.Errorf("c/build hold %d", s.HoldMs)
			}
			if m.Member == "a" && s.HoldMs != 0 {
				t.Errorf("a/%s hold %d", s.Step, s.HoldMs)
			}
		}
	}
	r2, _ := j.Begin(meta)
	feed(clk, r2, loadStream(t, "cancelled"))
	r2.Close()
	rec, _ = j.Get(meta.Workspace, r2.BuildNumber())
	for _, m := range rec.Members {
		for _, s := range m.Steps {
			want := s.Step == "test" // both test steps ran across the suspension
			if s.Suspended != want {
				t.Errorf("%s/%s suspended %v", m.Member, s.Step, s.Suspended)
			}
		}
	}
	if rec.SuspendedMs != 60000 {
		t.Errorf("suspended %d", rec.SuspendedMs)
	}
}

func TestWorkspaceKey(t *testing.T) {
	t.Parallel()
	a, b := WorkspaceKey("/home/u/src/app"), WorkspaceKey("/home/u/other/app")
	if a == b || !strings.HasPrefix(a, "app-") || WorkspaceKey("/home/u/src/app/") != a {
		t.Errorf("%s %s", a, b)
	}
	if k := WorkspaceKey("/x/we ird:name"); strings.ContainsAny(k, " :") {
		t.Errorf("unsafe key %q", k)
	}
}

func TestShapeOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		req  *protocol.BuildRequest
		want string
	}{
		{nil, "default"},
		{&protocol.BuildRequest{}, "default"},
		{&protocol.BuildRequest{Force: true, Profile: "ci"}, "profile=ci forced"},
		{&protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"x"}, Suites: []string{"it", "e2e"}}}, "filtered suites=e2e,it"},
	} {
		if got := shapeOf(c.req); got != c.want {
			t.Errorf("%+v: %q want %q", c.req, got, c.want)
		}
	}
}

// A step-history line torn by a crash must not swallow the next run's line, and a test-history
// line too long to scan must not truncate the history when it is next rewritten (review C11).
func TestHistoriesSurviveATornOrOverlongLine(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	meta.LatestResults = "-"
	cs := []protocol.TestResult{tc("pkg", "TestA", protocol.TestPassed, 10), tc("pkg", "TestB", protocol.TestPassed, 10)}
	run := func() {
		runJob(t, j, nil, meta, streamSpec{job: 1, member: ".", order: []string{"test"}, cases: cs, status: protocol.JobSucceeded})
	}
	run()
	ws := j.workspaces[WorkspaceKey(meta.Workspace)]
	steps := filepath.Join(j.wsDir(ws.key), stepHistoryFile)
	f, err := os.OpenFile(steps, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"build":99,"torn`)
	f.Close()
	run()
	if n := len(j.readStepRuns(ws, 0)); n != 2 {
		t.Fatalf("step runs after a torn line: %d, want 2", n)
	}

	tests := filepath.Join(j.wsDir(ws.key), testHistoryFile)
	b, err := os.ReadFile(tests)
	if err != nil {
		t.Fatal(err)
	}
	long := `{"member":"x","test":{"case":"` + strings.Repeat("y", 5<<20) + `"},"history":"P"}` + "\n"
	if err := os.WriteFile(tests, append([]byte(long), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	run()
	hist, _ := j.readTestHistory(ws)
	if h := hist[historyKey(".", cs[1].Test)]; h == nil || h.History != "PPP" {
		t.Fatalf("history after an over-long line: %+v", h)
	}
}

// The copy of the results in the project is its owner's alone, wherever the project lies.
func TestTheLatestResultsAreTheOwnersAlone(t *testing.T) {
	ws := t.TempDir()
	osfiletest.Share(t, ws)
	j, err := Open(filepath.Join(t.TempDir(), "journal"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := j.Begin(Meta{Workspace: ws, Dir: ws, Verb: "build", Trigger: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range []protocol.JobEvent{&protocol.JobStarted{Verb: "build", Dir: ws}, &protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 1, Status: protocol.JobSucceeded}}} {
		r.Consume(protocol.Stamp(e, 1, int64(i+1)))
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := osfile.OpenToOthers(r.LatestResultsPath(), osfile.ReadAccess|osfile.WriteAccess); err != nil {
		t.Error(err)
	}
}

// A run cancelled before any step came to a result (a client that went away at once) keeps its own
// record and results copy, but leaves the latest results file to the run that did something. A
// cancelled run in which a step finished replaces it as any run does.
func TestCancelledRunThatRanNothingKeepsTheLatestResults(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	failing := simple(1, protocol.JobFailed)
	failing.steps = map[string]string{"compile": "failed"}
	runJob(t, j, clk, meta, failing)
	before, err := os.ReadFile(meta.LatestResults)
	if err != nil || !strings.Contains(string(before), "FAIL") {
		t.Fatalf("latest after the failure: %v\n%s", err, before)
	}

	for _, nothing := range []streamSpec{
		{job: 2, member: ".", status: protocol.JobCancelled}, // no step started
		{job: 2, member: ".", order: []string{"compile", "vet"}, steps: map[string]string{"compile": "cancelled", "vet": "skipped"}, status: protocol.JobCancelled},
	} {
		runJob(t, j, clk, meta, nothing)
		if after, _ := os.ReadFile(meta.LatestResults); !bytes.Equal(after, before) {
			t.Errorf("a cancelled run that came to nothing (%v) replaced the latest results:\n%s", nothing.steps, after)
		}
	}
	r := runJob(t, j, clk, meta, streamSpec{job: 3, member: ".", status: protocol.JobCancelled})
	if r.LatestResultsPath() != "" {
		t.Errorf("latest results path %q, want none written", r.LatestResultsPath())
	}
	own, err := os.ReadFile(r.ResultsPath())
	if err != nil || !strings.Contains(string(own), "CANCELLED") {
		t.Errorf("the run's own results copy: %v\n%s", err, own)
	}
	if rec, _ := j.Get(meta.Workspace, r.BuildNumber()); rec == nil || rec.Status != protocol.JobCancelled {
		t.Errorf("record %+v", rec)
	}

	ran := streamSpec{job: 4, member: ".", order: []string{"compile", "vet"}, steps: map[string]string{"vet": "cancelled"}, status: protocol.JobCancelled}
	runJob(t, j, clk, meta, ran)
	if after, _ := os.ReadFile(meta.LatestResults); !strings.Contains(string(after), "CANCELLED") {
		t.Errorf("a cancelled run in which a step finished kept the older latest results:\n%s", after)
	}
}

// A settled recorder lets its cases go once the run is on disk: the daemon keeps settled jobs
// (and their recorders) for late attachers, and each held every case of its run before.
func TestASettledRecorderHoldsNoCases(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{})
	var cases []protocol.TestResult
	for i := 0; i < 50; i++ {
		cases = append(cases, protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: fmt.Sprint("t", i)}, Outcome: protocol.TestPassed})
	}
	r := runJob(t, j, nil, testMeta(tmp), streamSpec{job: 1, member: ".", order: []string{"test"}, cases: cases, status: protocol.JobSucceeded})
	if r.acc != nil || r.buf != nil {
		t.Fatalf("a settled recorder still holds its accumulator (%v) or buffer (%d bytes)", r.acc != nil, len(r.buf))
	}
	if r.BuildNumber() != 1 || r.ResultsPath() == "" {
		t.Fatal("a settled recorder lost its build number or paths")
	}
	if b, err := os.ReadFile(filepath.Join(r.RunDir(), TestsFile)); err != nil || !bytes.Contains(b, []byte("t49")) {
		t.Fatalf("the run's tests were not written: %v", err)
	}
}

// The results file is whole when the run settles: the tail a service beside the journal gives
// (the front's stale-anchor section) ends both copies as the journal writes them, before the
// recorder's job-finished event returns; the tail is told the run and both paths, and a run it
// has nothing for keeps the file as rendered.
func TestResultsTailEndsTheFileAtSettle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status protocol.JobStatus
		tail   string
	}{
		{"passing, a tail", protocol.JobSucceeded, "## Stale anchors not checked\n\n- no active graph\n"},
		{"failing, no tail", protocol.JobFailed, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			j, clk, tmp := openTest(t, Options{})
			meta := testMeta(tmp)
			type call struct {
				build       int64
				status      protocol.JobStatus
				own, latest string
			}
			var calls []call
			j.SetResultsTail(func(rec *Record, own, latest string) string {
				calls = append(calls, call{rec.BuildNumber, rec.Status, own, latest})
				if rec.Status != protocol.JobSucceeded {
					return ""
				}
				return c.tail
			})
			spec := simple(1, c.status)
			if c.status == protocol.JobFailed {
				spec.steps = map[string]string{"compile": "failed"}
			}
			r := runJob(t, j, clk, meta, spec)
			want := []call{{r.BuildNumber(), c.status, r.ResultsPath(), meta.LatestResults}}
			if !slices.Equal(calls, want) {
				t.Errorf("tail calls %+v, want %+v", calls, want)
			}
			for _, p := range []string{r.ResultsPath(), meta.LatestResults} {
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				md := string(b)
				if c.tail != "" && !strings.HasSuffix(md, "\n\n"+c.tail) {
					t.Errorf("%s does not end with the tail:\n%s", p, md)
				}
				if c.tail == "" && strings.Contains(md, "Stale anchors") {
					t.Errorf("%s has a tail nobody gave:\n%s", p, md)
				}
			}
		})
	}
}

// A case cut as hung ran as long as the bound let it: its history marks the failure and keeps no
// wall, so the next run's bound is not lengthened by the hang. TestDurations reads a case's walls
// back; ContainerTimes says what each outermost container took, and which was cut before it was
// ever timed.
func TestCutCaseIsNotTimed(t *testing.T) {
	t.Parallel()
	j, clk, tmp := openTest(t, Options{})
	meta := testMeta(tmp)
	ctr := func(name string, ms int64, failed int, cut bool) protocol.TestContainerResult {
		return protocol.TestContainerResult{Container: []string{name}, Tests: 2, Failed: failed, DurationMs: ms, Cut: cut}
	}
	runs := []streamSpec{
		{cases: []protocol.TestResult{tc("pkg", "TestRPC", protocol.TestPassed, 15), tc("pkg", "TestOther", protocol.TestPassed, 7)},
			ctrs: []protocol.TestContainerResult{ctr("pkg", 40, 0, false), ctr("new", 90_000, 1, true), ctr("red", 300, 1, false)}},
		{cases: []protocol.TestResult{tc("pkg", "TestRPC", protocol.TestFailed, 120_000), tc("pkg", "TestOther", protocol.TestPassed, 9)},
			ctrs: []protocol.TestContainerResult{ctr("pkg", 90_000, 1, true), ctr("new", 360_000, 1, true)}},
	}
	runs[1].cases[0].Cut = &protocol.TestCut{BoundMs: 120_000, BeforeMs: 15}
	for i, s := range runs {
		clk.Set(base + int64(i)*1000)
		s.job, s.member, s.order, s.status = int64(i), ".", []string{"test"}, protocol.JobFailed
		runJob(t, j, nil, meta, s)
	}
	got := j.TestDurations(meta.Workspace, ".", []protocol.TestID{
		{Container: []string{"pkg"}, Case: "TestRPC"}, {Container: []string{"pkg"}, Case: "TestMissing"}, {Container: []string{"pkg"}, Case: "TestOther"},
	})
	if len(got) != 3 || !slices.Equal(got[0], []int64{15}) || got[1] != nil || !slices.Equal(got[2], []int64{7, 9}) {
		t.Fatalf("durations %v", got)
	}
	times := j.ContainerTimes(meta.Workspace, ".")
	want := map[string]protocol.ContainerTimes{"pkg": {WallsMs: []int64{40}}, "new": {Cut: true}, "red": {WallsMs: []int64{300}}}
	if len(times) != len(want) {
		t.Fatalf("container times %+v", times)
	}
	for k, w := range want {
		if g := times[k]; !slices.Equal(g.WallsMs, w.WallsMs) || g.Cut != w.Cut {
			t.Errorf("%s: %+v, want %+v", k, g, w)
		}
	}
	if other := j.ContainerTimes(meta.Workspace, "elsewhere"); len(other) != 0 {
		t.Errorf("another member's times: %+v", other)
	}
	if fl, _ := j.Flaky(meta.Workspace, FlakyQuery{Window: 2}); len(fl) != 0 {
		t.Errorf("flaky: %+v", fl)
	}
}

// A run another version of jk recorded, of a shape this one does not read, is left out of every
// listing and counted (Page.Unread); the readable runs list and Last answers; Get of it says it is
// another version's; retention takes it by its directory's age alone.
func TestRunsAnotherVersionRecordedAreSkipped(t *testing.T) {
	t.Parallel()
	retype := func(t *testing.T, path string) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		v["exitCode"] = "zero" // a field whose type another version changed
		b, _ = json.Marshal(v)
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		damage func(t *testing.T, dir string)
		listed bool // the summary still reads: listed, though its record does not
	}{
		{"summary and record", func(t *testing.T, dir string) {
			retype(t, filepath.Join(dir, SummaryFile))
			retype(t, filepath.Join(dir, RecordFile))
		}, false},
		{"record, no summary", func(t *testing.T, dir string) {
			os.Remove(filepath.Join(dir, SummaryFile))
			retype(t, filepath.Join(dir, RecordFile))
		}, false},
		{"record only", func(t *testing.T, dir string) { retype(t, filepath.Join(dir, RecordFile)) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			j, clk, tmp := openTest(t, Options{})
			m := testMeta(tmp)
			for i := 0; i < 3; i++ {
				clk.Set(base + int64(i)*1000)
				runJob(t, j, nil, m, simple(int64(10+i), protocol.JobSucceeded))
			}
			dir := j.runDir(WorkspaceKey(m.Workspace), 2)
			c.damage(t, dir)

			j2, err := Open(j.Root(), Options{Now: clk.Now})
			if err != nil {
				t.Fatal(err)
			}
			want, unread := []int64{3, 1}, 1
			if c.listed {
				want, unread = []int64{3, 2, 1}, 0
			}
			p := j2.List(Filter{Workspace: m.Workspace})
			var got []int64
			for _, r := range p.Runs {
				got = append(got, r.BuildNumber)
			}
			if !slices.Equal(got, want) || p.Unread != unread || j2.Unread(m.Workspace) != unread {
				t.Fatalf("listed %v with %d unread, want %v with %d", got, p.Unread, want, unread)
			}
			if p := j2.List(Filter{Workspace: "/elsewhere"}); p.Unread != 0 {
				t.Errorf("another workspace counts %d unread", p.Unread)
			}
			if s, ok := j2.Last(m.Workspace, Filter{}); !ok || s.BuildNumber != 3 {
				t.Fatalf("last: %+v %v", s, ok)
			}
			if _, err := j2.Get(m.Workspace, 2); !errors.Is(err, ErrUnreadable) {
				t.Fatalf("get of the unread run: %v, want ErrUnreadable", err)
			}
			if _, err := j2.Details(m.Workspace, 2, DetailsQuery{}); err != nil {
				t.Errorf("its details, which are events this jk reads: %v", err)
			}
			if c.listed {
				return
			}
			// Retention: young, it stays; past MaxAge by its directory, it goes.
			if _, err := j2.Prune(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("a young unread run went: %v", err)
			}
			old := time.UnixMilli(clk.Now().UnixMilli()).Add(-DefaultMaxAge - time.Hour)
			if err := os.Chtimes(dir, old, old); err != nil {
				t.Fatal(err)
			}
			if _, err := j2.Prune(); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); err == nil || j2.Unread(m.Workspace) != 0 {
				t.Fatalf("an unread run past the age stayed (%v), %d unread", err, j2.Unread(m.Workspace))
			}
		})
	}
}
