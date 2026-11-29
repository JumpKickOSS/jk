package graphsvc

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// dirSource is one directory as a single-member workspace. With exact, the member's exact tier
// is the Go pack's extractor run in-process: gograph.Member (what the pack's graph/extract runs
// once it delegates to it), or with legacy the pack's passes as of 41a5898 (legacyExtract).
type dirSource struct {
	root   string
	exact  bool
	legacy bool
	env    []string
	t      *testing.T

	once sync.Once
	m    *gograph.Member
	// last is the last extract's wall: in the extractor, and in graphwire.Result.
	lastExtract, lastWire time.Duration
}

func (d *dirSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	// The Go pack's own skip list, as jkd's pipeline passes it (gopack's graph.skipDirs): the tree
	// is walked as jkd walks it (web/static/vendor's minified libraries are not this repository's
	// sources).
	w := Workspace{Root: d.root, Members: []Member{{Dir: ".", Packs: []string{"go"}}},
		SkipDirs: map[string][]string{"go": {"testdata", "vendor"}}}
	if d.exact {
		w.ExactPacks = []string{"go"}
		w.Extract = d.extract
	}
	return w, nil
}

func (d *dirSource) goEnv() []string {
	return append([]string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod"}, d.env...)
}

func (d *dirSource) extract(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
	if d.legacy {
		frags, _ := legacyExtract(d.t, ctx, d.root, d.goEnv(), p.Files)
		return graphwire.Result(frags, nil)
	}
	d.once.Do(func() { d.m = &gograph.Member{Env: d.goEnv(), Root: d.root, Dir: d.root} })
	t0 := time.Now()
	r, err := d.m.Extract(ctx, p.Files)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	t1 := time.Now()
	res, err := graphwire.Result(r.Fragments, r.Diagnostics)
	d.lastExtract, d.lastWire = t1.Sub(t0), time.Since(t1)
	return res, err
}

// memFigures is the process's resident set and live heap (after a collection).
func memFigures() string {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return fmt.Sprintf("RSS %d MiB (anon %d, file %d), heap in use %d MiB (live %d MiB), released to the OS %d MiB", rssMiB(), statusMiB("RssAnon:"), statusMiB("RssFile:"), ms.HeapInuse>>20, ms.HeapAlloc>>20, ms.HeapReleased>>20)
}

// rssMiB reads VmRSS from /proc (Linux); 0 elsewhere.
func rssMiB() int { return statusMiB("VmRSS:") }

// statusMiB reads a kB figure of /proc/self/status (Linux); 0 elsewhere.
func statusMiB(key string) int {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, key); ok {
			f := strings.Fields(v)
			if len(f) > 0 {
				kb, _ := strconv.Atoi(f[0])
				return kb >> 10
			}
		}
	}
	return 0
}

// peakRSS samples the resident set every 20 ms until stop is closed.
func peakRSS(stop <-chan struct{}) <-chan int {
	out := make(chan int, 1)
	go func() {
		peak := 0
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		for {
			if r := rssMiB(); r > peak {
				peak = r
			}
			select {
			case <-stop:
				out <- peak
				return
			case <-t.C:
			}
		}
	}()
	return out
}

// TestIndexDirectory measures the service on a directory (reported in BENCH.md):
//
//	JK_GRAPHSVC_DIR=<dir> [JK_GRAPHSVC_EXACT=1|legacy] [JK_GOCACHE=<dir>] go test ./internal/graphsvc -run TestIndexDirectory -v
//
// The directory is edited (lines appended to JK_GRAPHSVC_EDIT, default internal/graph/linker.go,
// and to JK_GRAPHSVC_LEAF, default cmd/jk-gocacheprog/main.go), so point it at a copy. State goes
// under t.TempDir() (TMPDIR).
func TestIndexDirectory(t *testing.T) {
	dir := os.Getenv("JK_GRAPHSVC_DIR")
	if dir == "" || testing.Short() {
		t.Skip("set JK_GRAPHSVC_DIR to a copy of a tree to measure")
	}
	mode := os.Getenv("JK_GRAPHSVC_EXACT")
	exact := mode == "1" || mode == "legacy"
	if exact {
		if _, err := exec.LookPath("go"); err != nil {
			t.Skip("no go on PATH")
		}
	}
	edit := envOr("JK_GRAPHSVC_EDIT", "internal/graph/linker.go")
	leaf := envOr("JK_GRAPHSVC_LEAF", "cmd/jk-gocacheprog/main.go")
	var restore []func()
	for _, p := range []string{edit, leaf} {
		fn := filepath.Join(dir, filepath.FromSlash(p))
		orig, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		restore = append(restore, func() { os.WriteFile(fn, orig, 0o644) })
		t.Cleanup(func() { os.WriteFile(fn, orig, 0o644) })
	}
	state := os.Getenv("JK_GRAPHSVC_STATE") // kept for TestRestartFootprint when set
	if state == "" {
		state = t.TempDir()
	} else if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	src := &dirSource{root: dir, exact: exact, legacy: mode == "legacy", t: t}
	if c := os.Getenv("JK_GOCACHE"); c != "" {
		src.env = append(src.env, "GOCACHE="+c)
	}
	ctx := context.Background()
	timed := func(what string, f func() View) View {
		start := time.Now()
		v := f()
		n, e := v.Graph.Size()
		t.Logf("%-48s %10v  (%d nodes, %d edges, tier %s)", what, time.Since(start).Round(10*time.Microsecond), n, e, v.Tier)
		return v
	}
	graphOf := func(s *Service) func() View {
		return func() View {
			v, err := s.Graph(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	answer := func(s *Service) func() View {
		return func() View {
			v, err := s.Answer(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	settled := func(s *Service) func() View {
		return func() View {
			v, err := s.Settled(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			if v.Note != "" {
				t.Logf("note: %s", v.Note)
			}
			return v
		}
	}
	usages := func(v View, q string) {
		u := query.Usages(v.Graph, q)
		t.Logf("  usages %s: %d sites, tally %v, complete %v", q, len(u.Sites), u.Tally, u.Complete)
	}
	t.Logf("GOMAXPROCS %d, exact tier %q; before anything: %s", runtime.GOMAXPROCS(0), mode, memFigures())

	s1 := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1, Logger: testLogger(t)}, src)
	stop := make(chan struct{})
	peak := peakRSS(stop)
	v := timed("first question (Answer: index, then up to 1 s)", answer(s1))
	t.Logf("  note: %s", v.Note)
	usages(v, "Store.PutBytes")
	st := mustStatus(t, s1, dir)
	t.Logf("  %d files tracked, %d parsed, %d from the cache", st.Files, st.Extracted, st.CacheHits)
	if exact {
		for _, m := range st.Members {
			t.Logf("  status of member %s: %s", m.Dir, m.Progress)
		}
		v = timed("  + first exact pass (Settled)", settled(s1))
		usages(v, "Store.PutBytes")
	}
	close(stop)
	t.Logf("  peak RSS during the first index and exact pass: %d MiB", <-peak)
	time.Sleep(freeDelay + 300*time.Millisecond) // the service's own FreeOSMemory, debounced
	t.Logf("  settled: %s", memFigures())
	if p := os.Getenv("JK_GRAPHSVC_HEAPPROF"); p != "" {
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	debug.FreeOSMemory()
	t.Logf("  after FreeOSMemory: %s", memFigures())
	timed("refresh, nothing changed", graphOf(s1))
	timed("Answer, nothing changed", answer(s1))
	for i, p := range []string{leaf, edit, leaf} {
		appendLine(t, filepath.Join(dir, filepath.FromSlash(p)), fmt.Sprintf("\nfunc graphsvcBenchEdit%d() {}\n", i))
		v = timed("one-file edit of "+p+": Answer", answer(s1))
		if exact {
			if len(v.Passes) > 0 {
				timed("  + exact pass of the member (Settled)", settled(s1))
			}
			ms := mustStatus(t, s1, dir).Members[0]
			t.Logf("  exact pass wall %v (gograph.Member %v, graphwire encode %v)", ms.ExactWall.Round(time.Millisecond), src.lastExtract.Round(time.Millisecond), src.lastWire.Round(time.Millisecond))
			if src.m != nil {
				for _, p := range src.m.LastPasses() {
					if p.Checked > 0 {
						t.Logf("    %s", p)
					}
				}
			}
		}
	}
	s1.Close()
	t.Logf("closed: %s", memFigures())

	s2 := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
	v = timed("restart: first question (Answer)", answer(s2))
	t.Logf("  note: %q", v.Note)
	t.Logf("  loaded: %s", memFigures())
	timed("Answer, nothing changed", answer(s2))
	appendLine(t, filepath.Join(dir, filepath.FromSlash(edit)), "\nfunc graphsvcBenchEditC() {}\n")
	timed("first edit after restart (linker from cache)", graphOf(s2))
	v = timed("second edit after restart", func() View {
		appendLine(t, filepath.Join(dir, filepath.FromSlash(edit)), "\nfunc graphsvcBenchEditD() {}\n")
		return graphOf(s2)()
	})
	st = mustStatus(t, s2, dir)
	t.Logf("  after restart: %d parsed, %d from the cache; snapshot %s", st.Extracted, st.CacheHits, st.Snapshot)
	if exact {
		v = timed("  + exact pass of the member (Settled)", settled(s2))
	}
	t.Logf("  %s", memFigures())
	s2.mu.Lock()
	w := s2.ws[filepath.Clean(dir)]
	s2.mu.Unlock()
	w.mu.Lock()
	ok := w.onDisk() && !w.working
	w.mu.Unlock()
	if ok || exact {
		waitIdle(t, s2, dir)
		s2.dropIdleLinkers(time.Now().Add(time.Hour), time.Minute)
		t.Logf("after the idle linker drop: %s", memFigures())
		s2.unloadIdle(time.Now().Add(time.Hour), time.Minute)
		t.Logf("after idle unload: %s", memFigures())
		timed("question after the unload (snapshot load)", answer(s2))
	}
	s2.Close()

	// Never indexed here, but every fragment in the key index: a second checkout.
	s3state := t.TempDir()
	if err := os.CopyFS(filepath.Join(s3state, "graph", "keys"), os.DirFS(filepath.Join(state, "graph", "keys"))); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(s3state, "graph", "blobs"), os.DirFS(filepath.Join(state, "graph", "blobs"))); err != nil {
		t.Fatal(err)
	}
	s3 := New(Config{StateDir: s3state, IdleUnload: -1, SweepEvery: -1}, &dirSource{root: dir})
	timed("index with every fragment cached (no table)", graphOf(s3))
	st = mustStatus(t, s3, dir)
	t.Logf("  %d parsed, %d from the cache", st.Extracted, st.CacheHits)
	s3.Close()

	// The tree as it was, settled and on disk, for TestRestartFootprint.
	for _, f := range restore {
		f()
	}
	s4 := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
	waitIdle(t, s4, dir)
	s4.Close()

	// Query latency on the last graph (the first Usages on a graph computes every file's schemes
	// once, graph.Graph.Memo).
	g := v.Graph
	t0 := time.Now()
	query.Usages(g, "Linker.Put")
	t.Logf("%-48s %10v (first on this graph)", "query.Usages(\"Linker.Put\")", time.Since(t0).Round(time.Microsecond))
	for _, q := range []struct {
		name string
		f    func()
	}{
		{"query.Find(\"Graph\")", func() { query.Find(g, "Graph") }},
		{"query.Usages(\"Linker.Put\")", func() { query.Usages(g, "Linker.Put") }},
		{"query.FileOutline(linker.go)", func() { query.FileOutline(g, edit) }},
	} {
		const n = 200
		start := time.Now()
		for range n {
			q.f()
		}
		t.Logf("%-48s %10v per call", q.name, (time.Since(start) / n).Round(time.Microsecond))
	}
}

// TestRestartFootprint is a daemon restart in a fresh process (BENCH.md): the state a
// TestIndexDirectory run left in JK_GRAPHSVC_STATE is loaded, the first question answered, then
// the workspace is unloaded as idle.
//
//	JK_GRAPHSVC_DIR=<dir> JK_GRAPHSVC_STATE=<dir> [JK_GRAPHSVC_EXACT=1] go test ./internal/graphsvc -run TestRestartFootprint -v
func TestRestartFootprint(t *testing.T) {
	dir, state := os.Getenv("JK_GRAPHSVC_DIR"), os.Getenv("JK_GRAPHSVC_STATE")
	if dir == "" || state == "" || testing.Short() {
		t.Skip("set JK_GRAPHSVC_DIR and JK_GRAPHSVC_STATE (after TestIndexDirectory)")
	}
	mode := os.Getenv("JK_GRAPHSVC_EXACT")
	leafFn := filepath.Join(dir, filepath.FromSlash(envOr("JK_GRAPHSVC_LEAF", "cmd/jk-gocacheprog/main.go")))
	orig, err := os.ReadFile(leafFn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.WriteFile(leafFn, orig, 0o644) })
	src := &dirSource{root: dir, exact: mode == "1", t: t}
	if c := os.Getenv("JK_GOCACHE"); c != "" {
		src.env = append(src.env, "GOCACHE="+c)
	}
	t.Logf("fresh process: %s", memFigures())
	s := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
	defer s.Close()
	ctx := context.Background()
	start := time.Now()
	v, err := s.Answer(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	n, e := v.Graph.Size()
	t.Logf("first question after the restart (Answer): %v, %d nodes %d edges, tier %s, note %q", time.Since(start).Round(10*time.Microsecond), n, e, v.Tier, v.Note)
	u := query.Usages(v.Graph, "Store.PutBytes")
	t.Logf("  usages Store.PutBytes: %d sites, complete %v", len(u.Sites), u.Complete)
	t.Logf("  graph loaded and settled: %s", memFigures())
	waitIdle(t, s, dir)
	appendLine(t, filepath.Join(dir, filepath.FromSlash(envOr("JK_GRAPHSVC_LEAF", "cmd/jk-gocacheprog/main.go"))), "\nfunc graphsvcRestartEdit() {}\n")
	start = time.Now()
	v, err = s.Answer(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("first edit after the restart (linker rebuilt from the cache), Answer: %v, tier %s", time.Since(start).Round(time.Millisecond), v.Tier)
	waitIdle(t, s, dir)
	time.Sleep(freeDelay + 300*time.Millisecond) // the service's own FreeOSMemory, debounced
	t.Logf("  linker built, exact pass landed: %s", memFigures())
	s.dropIdleLinkers(time.Now().Add(time.Hour), time.Minute)
	t.Logf("  after the idle linker drop: %s", memFigures())
	s.unloadIdle(time.Now().Add(time.Hour), time.Minute)
	t.Logf("  after idle unload: %s", memFigures())
	// Leave the state as the tree will be, for the next run.
	os.WriteFile(leafFn, orig, 0o644)
	waitIdle(t, s, dir)
}

// waitIdle waits for the workspace's exact passes and snapshot writes.
func waitIdle(t *testing.T, s *Service, dir string) {
	t.Helper()
	if _, err := s.Settled(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	for range 500 {
		s.mu.Lock()
		w := s.ws[filepath.Clean(dir)]
		s.mu.Unlock()
		w.mu.Lock()
		ok := w.onDisk()
		w.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the state never reached the disk")
}

// testLogger logs the service's exact-pass timings to t.
func testLogger(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(tWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug, ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
}

type tWriter struct{ t *testing.T }

func (w tWriter) Write(b []byte) (int, error) {
	if s := string(b); strings.Contains(s, "exact pass timings") {
		w.t.Log(strings.TrimSpace(s))
	}
	return len(b), nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func appendLine(t *testing.T, p, line string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

var _ = graph.Exact
