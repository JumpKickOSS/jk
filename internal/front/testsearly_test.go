package front

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol/graphwire"
)

// builtSource is a Java workspace whose build compiled member m's main sources (its fact report
// covers src/A.java) and nothing else: no plan declared a report for member n.
type builtSource struct{ root string }

func (b builtSource) Workspace(context.Context, string) (graphsvc.Workspace, error) {
	report := filepath.Join(b.root, "m", "target", "compile.jsonl")
	return graphsvc.Workspace{Root: b.root, Members: []graphsvc.Member{{Dir: "m", Packs: []string{"java"}}, {Dir: "n", Packs: []string{"java"}}},
		Reports: []graphsvc.Report{{Action: "m:java:compile", Member: "m", Dir: filepath.Join(b.root, "m"), Pack: "java", Output: "graph"}},
		// The build's record of the report: here the file the test wrote.
		ReportKey: func(string, string, string) string { return "built" },
		OpenReport: func(context.Context, string) (io.ReadCloser, time.Time, error) {
			fi, err := os.Stat(report)
			if err != nil {
				return nil, time.Time{}, err
			}
			f, err := os.Open(report)
			return f, fi.ModTime(), err
		}}, nil
}

// builtWorkspace writes builtSource's tree: m/src/A.java and its report, and files (path: text),
// all an hour older than the report.
func builtWorkspace(t *testing.T, files map[string]string) builtSource {
	t.Helper()
	root := t.TempDir()
	const a = "package p;\nclass A {\n  void run() {}\n}\n"
	files["m/src/A.java"] = a
	old := time.Now().Add(-time.Hour)
	for p, text := range files {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(fn, old, old); err != nil {
			t.Fatal(err)
		}
	}
	f := &graph.Fragment{Unit: "src/A.java", Tier: graph.Exact, Extractor: "javac", Version: "1",
		Files: []graph.File{{Path: "src/A.java", Digest: graph.Digest([]byte(a)), Kind: "code"}},
		Decls: []graph.Decl{{Symbol: "java . . . p/A#", Kind: graph.KindType, Name: "A", Span: graph.SpanOn(2, 7, 8)}}}
	raw, err := graphwire.Encode(f)
	if err != nil {
		t.Fatal(err)
	}
	rp := filepath.Join(root, "m", "target", "compile.jsonl")
	if err := os.MkdirAll(filepath.Dir(rp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rp, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	return builtSource{root: root}
}

// syncBuffer is a log sink safe for the background compile's goroutine.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (f *fakeJobs) submits() []tools.JobSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.submitted)
}

// earlyGraphs is graphs over src with a background compile on jobs, logging to log.
func earlyGraphs(t *testing.T, src graphsvc.Source, jobs *fakeJobs, log *syncBuffer) (*graphs, *testCompiles) {
	t.Helper()
	svc := graphsvc.New(graphsvc.Config{StateDir: t.TempDir()}, src)
	t.Cleanup(func() { svc.Close() })
	tc := newTestCompiles(jobs, passingJournal{}, func() []string { return []string{"java:test"} }, slog.New(slog.NewTextHandler(log, nil)))
	tc.poll, tc.idleFor = time.Millisecond, 2*time.Millisecond
	return &graphs{svc: svc, tests: tc}, tc
}

// A question whose refresh is a first index starts the background compile from inside that index,
// once it has read the reports (jk's Java tree: 8 s of index the compile used to wait out), with
// the members it expects uncompiled (m: a test source no report covers). The view the index makes
// adopts the run: the answer names its files as the answer that starts a compile does, and its
// one build, submitted once the view is out, holds the members only the view knew of (n, no
// build planned).
func TestTestsCompileDuringTheFirstIndex(t *testing.T) {
	src := builtWorkspace(t, map[string]string{
		"m/src/test/AT.java": "package p;\nclass AT {\n  void t() { new A().run(); }\n}\n",
		"n/src/N.java":       "package q;\nclass N {}\n",
	})
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	var log syncBuffer
	g, tc := earlyGraphs(t, src, jobs, &log)
	v, err := g.view(context.Background(), src.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "background test compile started during the first index") {
		t.Fatalf("the compile did not start during the index; log:\n%s", log.String())
	}
	if !strings.Contains(v.Note, "jkd started compiling 1 member this jk has not compiled yet and the tests of 1 more in the background (") ||
		!strings.Contains(v.Note, "to make 2 files exact; ask again in a minute.") {
		t.Errorf("note %q", v.Note)
	}
	// Its build waits for the view, which adopted it with the member only the view knew of.
	waitUntil(t, "the early build", func() bool { return len(jobs.submits()) == 1 })
	if s := jobs.submits()[0]; !slices.Equal(s.Members, []string{"m", "n"}) || !slices.Equal(s.SkipKinds, []string{"java:test"}) || s.Workers != testCompileWorkers {
		t.Errorf("the early build: %+v", s)
	}
	jobs.settle(1)
	waitUntil(t, "the end", func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.runs[src.root].ended.IsZero() })
	if !tc.noBuild(src.root, "m/src/test/AT.java") {
		t.Errorf("the passing run does not hold the view's files")
	}
	if n := len(jobs.submits()); n != 1 {
		t.Errorf("%d builds, want 1", n)
	}
}

// The compile a first question starts during its first index builds the members the question
// touches first, as a compile a later question starts does (TestTestCompilesQuestionMembersFirst):
// m's test spells run, the question's name; n (no build planned it) follows in a second build.
// The view adopts the early run with the question's members before it is released.
func TestTestsCompileEarlyQuestionMembersFirst(t *testing.T) {
	for _, c := range []struct {
		name    string
		indexed bool // the graph indexed before the question: the run starts from the view
	}{
		{"first index", false},
		{"indexed", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := builtWorkspace(t, map[string]string{
				"m/src/test/AT.java": "package p;\nclass AT {\n  void t() { new A().run(); }\n}\n",
				"n/src/N.java":       "package q;\nclass N {}\n",
			})
			jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
			var log syncBuffer
			g, tc := earlyGraphs(t, src, jobs, &log)
			if c.indexed {
				g.tests = nil
				if _, err := g.view(context.Background(), src.root, nil); err != nil {
					t.Fatal(err)
				}
				g.tests = tc
			}
			ctx := graphask.With(context.Background(), graphask.Ask{Names: []string{"run"}})
			if _, err := g.view(ctx, src.root, nil); err != nil {
				t.Fatal(err)
			}
			if !c.indexed && !strings.Contains(log.String(), "started during the first index") {
				t.Fatalf("the compile did not start during the index; log:\n%s", log.String())
			}
			for i, want := range [][]string{{"m"}, {"m", "n"}} {
				waitUntil(t, "a build", func() bool { return len(jobs.submits()) == i+1 })
				if got := jobs.submits()[i].Members; !slices.Equal(got, want) {
					t.Errorf("build %d: members %v, want %v", i+1, got, want)
				}
				jobs.settle(int64(i + 1))
			}
			waitUntil(t, "the end", func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.runs[src.root].ended.IsZero() })
			if n := len(jobs.submits()); n != 2 {
				t.Errorf("%d builds, want 2", n)
			}
		})
	}
}

// When the view finds nothing to compile (the index counted a fixture its member's compile left
// out, which the view knows no build compiles), the early compile is cancelled or never submitted,
// the answer says nothing of it, and later questions start none.
func TestTestsCompileEarlyDropped(t *testing.T) {
	src := builtWorkspace(t, map[string]string{"m/src/Fixture.java": "package p;\nclass Fixture {}\n"})
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	var log syncBuffer
	g, tc := earlyGraphs(t, src, jobs, &log)
	v, err := g.view(context.Background(), src.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "started during the first index") || !strings.Contains(log.String(), "dropped") {
		t.Fatalf("log:\n%s", log.String())
	}
	if strings.Contains(v.Note, "compil") {
		t.Errorf("note %q", v.Note)
	}
	waitUntil(t, "the dropped run's end", func() bool {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		return tc.runs[src.root].job == 0
	})
	jobs.mu.Lock()
	submitted, cancelled := len(jobs.submitted), len(jobs.cancelled)
	jobs.mu.Unlock()
	if submitted != cancelled {
		t.Errorf("%d builds submitted, %d cancelled", submitted, cancelled)
	}
	if v, _ := g.view(context.Background(), src.root, nil); strings.Contains(v.Note, "compil") || len(jobs.submits()) != submitted {
		t.Errorf("asked again: note %q, %d builds", v.Note, len(jobs.submits()))
	}
}

// The compile a first index starts submits nothing until the index has answered (release):
// on jk's tree its two javac actions beside the index took the first answer from 8.5 to 10.7 s,
// and its plan alone beside it cost the index 0.1-0.3 s. Then it starts at once, without the
// second of idle wait other runs take.
func TestTestsCompileEarlyWaitsForTheAnswer(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, nil, func() []string { return []string{"java:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, time.Hour // an idle wait would never end here
	tc.early("/ws", []string{"m"})
	time.Sleep(20 * time.Millisecond)
	if n := len(jobs.submits()); n != 0 {
		t.Fatalf("%d builds submitted before the index answered", n)
	}
	tc.release("/other") // another workspace's question
	time.Sleep(10 * time.Millisecond)
	if n := len(jobs.submits()); n != 0 {
		t.Fatalf("another workspace's answer released it: %d builds", n)
	}
	tc.release("/ws")
	waitUntil(t, "the build after the answer", func() bool { return len(jobs.submits()) == 1 })
	if s := jobs.submits()[0]; !slices.Equal(s.Members, []string{"m"}) || !slices.Equal(s.SkipKinds, []string{"java:test"}) {
		t.Errorf("its build: %+v", s)
	}
	tc.release("") // nothing waits: a no-op
}

// A question's view lets the compile its first index started go once the question's request
// ends (it has been answered), whatever the index's timing.
func TestTestsCompileEarlyReleasedByTheView(t *testing.T) {
	src := builtWorkspace(t, map[string]string{"m/src/test/AT.java": "package p;\nclass AT {\n  void t() { new A().run(); }\n}\n"})
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	var log syncBuffer
	g, tc := earlyGraphs(t, src, jobs, &log)
	ctx, answered := context.WithCancel(context.Background()) // the question's request
	if _, err := g.view(ctx, src.root, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(jobs.submits()); n != 0 {
		t.Fatalf("%d builds submitted before the question was answered", n)
	}
	answered()
	waitUntil(t, "the early build", func() bool { return len(jobs.submits()) == 1 })
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if r := tc.runs[src.root]; r == nil || r.held || !strings.Contains(log.String(), "released: the first index answered") {
		t.Errorf("run %+v; log:\n%s", r, log.String())
	}
}
