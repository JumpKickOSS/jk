package graphsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// What the project's ignore files name is not a source: not read, and not counted, so an
// all-exact answer is complete beside it; a file over the size bound is unread; a package in a
// directory named target below the root is indexed; the root's output directory and a pack's skip
// directories are left out silently (G1, N6). An ignored file a pack says it compiles (an exact
// answer covers it) is unread again.
func TestSkippedFilesAreUnread(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	writeTree(t, root, map[string]string{
		"internal/target/t.go": "package target\n\nfunc Aim() { Hello() }\n",
		"big.go":               "package m\n\nfunc Big() { Hello() }\n" + strings.Repeat("// pad\n", MaxFileBytes/7+1),
		"web/dist/app.js":      "function a(){Hello()}\n",
		"web/.gitignore":       "dist\n",
	})
	src := &fakeSource{root: root, exact: true}
	s := newService(t, state, src, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Graph.Node(graph.FileID("internal/target/t.go")); !ok {
		t.Error("a package under internal/target is not indexed")
	}
	unread := func(g *graph.Graph) (got, noext []string) {
		for _, u := range g.Unread() {
			if u.Unsearched {
				noext = append(noext, u.Path)
				continue
			}
			got = append(got, u.Path+" ("+u.Reason+")")
		}
		return got, noext
	}
	got, noext := unread(v.Graph)
	// Every walked text file no extractor reads is counted too (binary files are not).
	if want := []string{".gitignore", "NOTES.txt", "go.mod", "web/.gitignore"}; !slices.Equal(noext, want) {
		t.Errorf("no extractor: %v, want %v", noext, want)
	}
	if want := []string{"big.go (over the size bound)"}; !slices.Equal(got, want) {
		t.Errorf("unread:\n%v\nwant\n%v", got, want)
	}
	u := query.Usages(v.Graph, "Hello")
	if u.Complete || u.Coverage.Unread != 1 || !strings.Contains(u.Text(0), "big.go (over the size bound)") {
		t.Errorf("usages beside an oversized Go file: complete %v coverage %+v\n%s", u.Complete, u.Coverage, u.Text(0))
	}
	// Without the oversized file, the answer is complete: what the ignore files name is no source.
	if err := os.Remove(filepath.Join(root, "big.go")); err != nil {
		t.Fatal(err)
	}
	if v, err = s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if u := query.Usages(v.Graph, "Hello"); !u.Complete || u.Coverage.Unread != 0 {
		t.Errorf("usages beside ignored files: complete %v coverage %+v\n%s", u.Complete, u.Coverage, u.Text(0))
	}
	// A pack that compiles an ignored file says so (its answer covers it): unread again. One the
	// walk left out for another reason (a pack's skip directory) is not counted.
	src.set(func(f *fakeSource) { f.unasked = []string{"gen/skip.go", "vendor/v/v.go"} })
	writeTree(t, root, map[string]string{"a.go": fixture["a.go"] + "\n// edited\n"})
	v, err = s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := unread(v.Graph); !slices.Equal(got, []string{"gen/skip.go (" + reasonIgnoredCompiled + ")"}) {
		t.Errorf("unread with a compiled ignored file: %v", got)
	}
	if u := query.Usages(v.Graph, "Hello"); u.Complete || u.Coverage.Unread != 1 {
		t.Errorf("usages beside a compiled ignored file: complete %v coverage %+v", u.Complete, u.Coverage)
	}
}

// Each answer's tier comes from its own coverage: in a workspace whose exact passes all landed,
// a question about files no pack type-checks is syntactic, and its note says so (G3).
func TestAnswerTierFromCoverage(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.27\n",
		"a.go":         "package m\n\nfunc Hello() {}\n",
		"web/app.ts":   "export function hello() { return 1 }\n",
		"web/other.ts": "import { hello } from './app'\nhello()\n",
	})
	// A parse deadline no loaded host (or -race) runs out of: a partial parse would make the
	// answer honestly mixed.
	o := syntactic.Discover([]string{"go.mod"}, func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(root, p)) })
	o.Deadline = time.Minute
	src := &fakeSource{root: root, exact: true, syntax: &o}
	s := newService(t, state, src, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Tier != "exact" {
		t.Fatalf("workspace tier %q", v.Tier)
	}
	ts := query.Usages(v.Graph, "hello")
	a := v.For(ts.Coverage)
	if a.Tier != "syntactic" || !strings.HasPrefix(a.Note, "tier syntactic: no type checker read the files this answer rests on") {
		t.Errorf("a TypeScript question in an exact workspace: tier %q note %q (coverage %+v)", a.Tier, a.Note, ts.Coverage)
	}
	gs := query.Usages(v.Graph, "Hello")
	if b := v.For(gs.Coverage); b.Tier != "exact" || b.Note != v.Note {
		t.Errorf("a Go question: tier %q note %q", b.Tier, b.Note)
	}
}

// A file the type checker reported a problem in counts as not read whole: an answer over it is
// not complete beside "reported 1 problem" (G4).
func TestCheckerProblemsMarkFilesPartial(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.27\n",
		"a.go":   "package m\n\nfunc Hello() {}\n",
		"b.go":   "package m\n\nfunc World() { Hello(); x }\n",
	})
	src := &fakeSource{root: root, exact: true}
	s := newService(t, t.TempDir(), src, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if u := query.Usages(v.Graph, "Hello"); !u.Complete {
		t.Fatalf("no problem reported: not complete\n%s", u.Text(0))
	}
	src.set(func(f *fakeSource) { f.diagAt = "b.go" })
	writeFile(t, root, "b.go", "package m\n\nfunc World() { Hello(); y }\n")
	if v, err = s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	u := query.Usages(v.Graph, "Hello")
	if u.Complete || u.Coverage.Partial != 1 || !strings.Contains(v.Note, "reported 1 problem") {
		t.Errorf("with a problem in b.go: complete %v coverage %+v note %q", u.Complete, u.Coverage, v.Note)
	}
	if st, _ := s.Status(context.Background(), root); st.PartialFiles != 1 {
		t.Errorf("status partial files %d", st.PartialFiles)
	}
}

// When a changed file's syntactic extract fails, the exact facts read from its old content are
// not kept as current, and the file counts as unread until a pass reads it (G5).
func TestFailedExtractDropsStaleExactFacts(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"x.brk": "func Alpha(\n"})
	src := &fakeSource{root: root, exact: true}
	s := newService(t, t.TempDir(), src, nil)
	s.register = func(r *graph.Registry) error {
		return r.Register(graph.ExtractorFunc{ExtractorName: "brk", ExtractorVersion: "1", ExtractorTier: graph.Syntactic,
			Func: func(p string, src []byte) (*graph.Fragment, error) {
				if strings.Contains(string(src), "BROKEN") {
					return nil, errors.New("cannot read it")
				}
				return graph.NewBuilder(graph.ExtractorFunc{ExtractorName: "brk", ExtractorVersion: "1", ExtractorTier: graph.Syntactic}, p, src, "code").Build(), nil
			}}, graph.Rule{Glob: "*.brk"})
	}
	ctx := context.Background()
	v, err := s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := findDecl(t, v.Graph, "Alpha"); !ok || n.Tier != graph.Exact {
		t.Fatalf("Alpha %+v", n)
	}
	gate := make(chan struct{})
	defer close(gate)
	src.set(func(f *fakeSource) { f.gate = gate })
	writeFile(t, root, "x.brk", "BROKEN\nfunc Beta(\n")
	v = mustGraph(t, s, root)
	if n, ok := findDecl(t, v.Graph, "Alpha"); ok && n.Tier == graph.Exact {
		t.Errorf("Alpha is still an exact fact after its file changed and the extract failed: %+v", n)
	}
	f := query.Find(v.Graph, "*")
	if f.Complete || f.Coverage.Unread != 1 || !strings.Contains(f.Text(0), "x.brk (its extractor failed)") {
		t.Errorf("find: complete %v coverage %+v\n%s", f.Complete, f.Coverage, f.Text(0))
	}
}

// A parse that stopped early is neither cached for its content nor kept for good: a later
// refresh parses the file again and the answer improves (G5).
func TestPartialParseIsRetried(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"x.brk": "func Alpha(\n"})
	var offset atomic.Int64 // the clock is read by the service's background work too
	src := &fakeSource{root: root, exact: true}
	s := New(Config{StateDir: t.TempDir(), Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}, src)
	t.Cleanup(func() { s.Close() })
	var calls atomic.Int32
	x := graph.ExtractorFunc{ExtractorName: "brk", ExtractorVersion: "1", ExtractorTier: graph.Syntactic}
	x.Func = func(p string, src []byte) (*graph.Fragment, error) {
		n := calls.Add(1)
		f := graph.NewBuilder(x, p, src, "code").Build()
		f.Files[0].Partial = n == 1 // the first parse ran out of time
		f.Files[0].Stopped = n == 1
		return f, nil
	}
	s.register = func(r *graph.Registry) error { return r.Register(x, graph.Rule{Glob: "*.brk"}) }
	partial := func() bool { // after a refresh: the file's last syntactic parse stopped early
		mustGraph(t, s, root)
		st := wsOf(s, root)
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.files["x.brk"] != nil && st.files["x.brk"].Stopped
	}
	if !partial() {
		t.Fatal("the first parse is not partial")
	}
	if !partial() || calls.Load() != 1 {
		t.Fatalf("retried before readRetry: %d parses", calls.Load())
	}
	if _, err := s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	passes := src.callCount()
	offset.Store(int64(readRetry + time.Second))
	if p := partial(); p || calls.Load() != 2 {
		t.Errorf("after readRetry: partial %v, %d parses", p, calls.Load())
	}
	if _, err := s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if n := src.callCount(); n != passes {
		t.Errorf("reading a partial file again (same content) queued an exact pass: %d calls, was %d", n, passes)
	}
	if _, ok := s.keys.get(graph.CacheKey(x, "x.brk", graph.Digest([]byte("func Alpha(\n")))); !ok {
		t.Error("the whole parse is not cached")
	}
}

// A file read in part for what it holds (a syntax error, a form the grammar lacks) is read once: any
// parse of that content gives the same, so it is cached, by this service and for the next one, and
// not parsed again until its content changes; no answer over it is complete, and it is not named
// as stopped.
func TestSyntaxErrorIsFinal(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{"x.brk": "func Alpha(\n"})
	var offset atomic.Int64
	var calls atomic.Int32
	x := graph.ExtractorFunc{ExtractorName: "brk", ExtractorVersion: "1", ExtractorTier: graph.Syntactic}
	x.Func = func(p string, src []byte) (*graph.Fragment, error) {
		calls.Add(1)
		f := graph.NewBuilder(x, p, src, "code").Build()
		f.Files[0].Partial = true
		return f, nil
	}
	open := func() *Service {
		s := New(Config{StateDir: state, Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}, &fakeSource{root: root})
		s.register = func(r *graph.Registry) error { return r.Register(x, graph.Rule{Glob: "*.brk"}) }
		return s
	}
	check := func(s *Service, when string, parses int32) {
		t.Helper()
		v := mustGraph(t, s, root)
		if n, ok := v.Graph.Node(graph.FileID("x.brk")); !ok || !n.Partial {
			t.Errorf("%s: the file is not partial: %+v", when, n)
		}
		if len(v.Stopped) != 0 {
			t.Errorf("%s: named as stopped: %v", when, v.Stopped)
		}
		if n := calls.Load(); n != parses {
			t.Errorf("%s: %d parses, want %d", when, n, parses)
		}
	}
	s := open()
	check(s, "first", 1)
	offset.Store(int64(readRetry + time.Second))
	check(s, "after readRetry", 1)
	s.Close()
	if err := os.RemoveAll(s.stateDirOf(root)); err != nil { // another workspace's index of it
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	check(s, "a new index", 1)
	writeTree(t, root, map[string]string{"x.brk": "func Beta(\n"})
	check(s, "edited", 2)
}

// A file whose parse a limit stopped is named in every answer's note (a listing or a name no
// node matches would otherwise omit what it holds, unsaid), unlike one with a syntax error; a
// later parse that reads it whole drops the name, and so does deleting it.
func TestStoppedParseIsNamed(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"a.brk": "one\n", "b.brk": "two\n"})
	var offset atomic.Int64
	s := New(Config{StateDir: t.TempDir(), Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}, &fakeSource{root: root})
	t.Cleanup(func() { s.Close() })
	var whole atomic.Bool
	x := graph.ExtractorFunc{ExtractorName: "brk", ExtractorVersion: "1", ExtractorTier: graph.Syntactic}
	x.Func = func(p string, src []byte) (*graph.Fragment, error) {
		f := graph.NewBuilder(x, p, src, "code").Build()
		if !whole.Load() {
			f.Files[0].Partial = true         // both read in part:
			f.Files[0].Stopped = p == "a.brk" // a.brk by the limit, b.brk by a syntax error
		}
		return f, nil
	}
	s.register = func(r *graph.Registry) error { return r.Register(x, graph.Rule{Glob: "*.brk"}) }
	v := mustGraph(t, s, root)
	if !slices.Equal(v.Stopped, []string{"a.brk"}) || !strings.Contains(v.Note, "a parse stopped at its limit in 1 file (a.brk)") || strings.Contains(v.Note, "b.brk") {
		t.Errorf("stopped %v, note %q", v.Stopped, v.Note)
	}
	if v = v.For(graph.Coverage{}); !strings.Contains(v.Note, "a parse stopped at its limit in 1 file (a.brk)") {
		t.Errorf("an answer's view lost the note: %q", v.Note)
	}
	whole.Store(true)
	offset.Store(int64(readRetry + time.Second))
	if v = mustGraph(t, s, root); len(v.Stopped) != 0 || strings.Contains(v.Note, "stopped at its limit") {
		t.Errorf("read whole: stopped %v, note %q", v.Stopped, v.Note)
	}
	whole.Store(false)
	writeTree(t, root, map[string]string{"a.brk": "one, edited\n"})
	if v = mustGraph(t, s, root); !slices.Equal(v.Stopped, []string{"a.brk"}) {
		t.Fatalf("stopped again: %v", v.Stopped)
	}
	if err := os.Remove(filepath.Join(root, "a.brk")); err != nil {
		t.Fatal(err)
	}
	if v = mustGraph(t, s, root); len(v.Stopped) != 0 {
		t.Errorf("deleted: stopped %v, note %q", v.Stopped, v.Note)
	}
}

// A file whose extractor read it to the end but could not follow a part (graph.File.Gaps) is
// final: not parsed again after readRetry, yet not read whole in answers and counted among the
// status's partial files; its gaps survive the snapshot a restart loads.
func TestGapsAreFinalButPartial(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{"x.gap": "line one\nDO something\n"})
	var offset atomic.Int64
	src := &fakeSource{root: root, exact: true}
	var calls atomic.Int32
	x := graph.ExtractorFunc{ExtractorName: "gap", ExtractorVersion: "1", ExtractorTier: graph.Syntactic}
	x.Func = func(p string, src []byte) (*graph.Fragment, error) {
		calls.Add(1)
		f := graph.NewBuilder(x, p, src, "sql").Build()
		f.Files[0].Order = "\x001"
		f.Files[0].Gaps = []graph.Gap{{Line: 2, Text: "DO something", Why: "a DO block"}}
		return f, nil
	}
	open := func() *Service {
		s := New(Config{StateDir: state, Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}, src)
		s.register = func(r *graph.Registry) error { return r.Register(x, graph.Rule{Glob: "*.gap"}) }
		return s
	}
	s := open()
	v := mustGraph(t, s, root)
	if gs := v.Graph.FileGaps("x.gap"); len(gs) != 1 || gs[0].Line != 2 {
		t.Fatalf("gaps: %+v", gs)
	}
	if n, _ := v.Graph.Node(graph.FileID("x.gap")); !n.Partial {
		t.Error("a file with gaps is read whole")
	}
	if st, _ := s.Status(context.Background(), root); st.PartialFiles != 1 {
		t.Errorf("status partial files %d", st.PartialFiles)
	}
	offset.Store(int64(readRetry + time.Second))
	mustGraph(t, s, root)
	if calls.Load() != 1 {
		t.Errorf("a file with gaps was parsed %d times", calls.Load())
	}
	if _, err := s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	t.Cleanup(func() { s.Close() })
	v = mustGraph(t, s, root)
	if gs := v.Graph.FileGaps("x.gap"); len(gs) != 1 || calls.Load() != 1 {
		t.Errorf("after a restart: gaps %+v, %d parses", gs, calls.Load())
	}
	if s, p, ok := v.Graph.FileOrder("x.gap"); !ok || s != "" || p != "1" {
		t.Errorf("order after a restart: %q %q %v", s, p, ok)
	}
}

// A file only the outline tier read, cut off past the scanner's bound (Woodpecker CI's
// pnpm-lock.yaml), is an outline file, not a partial one: status counts partial code files, as
// answers do.
func TestStatusPartialCountsCode(t *testing.T) {
	root := t.TempDir()
	big := strings.Repeat("key: value\n", outline.MaxBytes/10)
	writeTree(t, root, map[string]string{"go.mod": "module example.com/m\n", "a.go": "package m\n\nfunc Hello() {}\n", "lock.yaml": big})
	s := newService(t, t.TempDir(), &fakeSource{root: root, exact: true}, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := v.Graph.Node("file:lock.yaml"); !ok || !n.Partial || n.Tier != graph.Outline {
		t.Fatalf("lock.yaml: %+v %v (want an outline file cut off)", n, ok)
	}
	st, _ := s.Status(context.Background(), root)
	if st.PartialFiles != 0 || st.OutlineFiles == 0 {
		t.Errorf("status: %d partial, %d outline; want 0 partial", st.PartialFiles, st.OutlineFiles)
	}
}
