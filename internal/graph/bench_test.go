package graph

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// The synthetic workspace: benchFiles files in 100 packages, each declaring
// one type and 20 methods (two of them overloads), with 80 exact references
// and 20 mentions per file (10 bare names, 5 members, 5 env reads) and 2 env
// definitions: 1,000,000 occurrences at 10,000 files.
const (
	benchFiles    = 10000
	benchMethods  = 20
	benchRefs     = 80
	benchMentions = 20
)

func benchSym(file, method int) string {
	pkg := file % 100
	if method < 0 {
		return fmt.Sprintf("lang mgr bench 1.0 p%02d/T%d#", pkg, file)
	}
	dis := ""
	if method == 1 {
		dis = "+1"
	} else if method == 2 {
		dis = "+2"
		method = 1
	}
	return fmt.Sprintf("lang mgr bench 1.0 p%02d/T%d#m%d(%s).", pkg, file, method, dis)
}

func benchFragment(r *rand.Rand, i int, edit int) *Fragment {
	p := fmt.Sprintf("p%02d/T%d.x", i%100, i)
	f := &Fragment{Unit: p, Tier: Exact, Extractor: "bench", Version: "1",
		Files: []File{{Path: p, Digest: fmt.Sprintf("sha256:%x", i*31+edit), Kind: "code"}}}
	typ := benchSym(i, -1)
	f.Decls = append(f.Decls, Decl{Symbol: typ, Kind: KindType, Name: fmt.Sprintf("T%d", i), Span: SpanOn(1, 7, 12)})
	for m := 0; m < benchMethods; m++ {
		name := fmt.Sprintf("m%d", m)
		if m == 2 {
			name = "m1"
		}
		f.Decls = append(f.Decls, Decl{Symbol: benchSym(i, m), Kind: KindMethod, Name: name, Parent: typ,
			Span: SpanOn(2+m*10, 5, 9), Extent: Span{Pos{2 + m*10, 1}, Pos{11 + m*10, 2}}})
	}
	for k := 0; k < benchRefs; k++ {
		from := benchSym(i, k%benchMethods)
		to := benchSym(r.IntN(benchFiles), r.IntN(benchMethods))
		rel := RelCall
		if k%4 == 0 {
			rel = RelReference
		}
		f.Refs = append(f.Refs, Ref{From: from, To: to, Rel: rel, Span: SpanOn(3+k*2+edit, 9, 14)})
	}
	for k := 0; k < benchMentions; k++ {
		from := benchSym(i, k%benchMethods)
		line := 200 + k
		var m Mention
		switch {
		case k < 10:
			m = Mention{From: from, Kind: MentionName, Text: fmt.Sprintf("T%d", r.IntN(benchFiles))}
		case k < 15:
			j := r.IntN(benchFiles)
			m = Mention{From: from, Kind: MentionMember, Text: fmt.Sprintf("p%02d.T%d#m%d", j%100, j, r.IntN(benchMethods))}
		default:
			m = Mention{From: from, Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: fmt.Sprintf("VAR_%d", r.IntN(benchFiles))}
		}
		m.Span = SpanOn(line, 3, 9)
		f.Mentions = append(f.Mentions, m)
	}
	for k := 0; k < 2; k++ {
		f.Anchors = append(f.Anchors, AnchorFact{Kind: AnchorEnv, Name: fmt.Sprintf("VAR_%d", i*2+k), Rel: RelDefines, Grade: Declared, Span: SpanOn(300+k, 1, 8)})
	}
	return f
}

type benchState struct {
	frags  []*Fragment
	linker *Linker
	graph  *Graph
	snap   []byte
}

var (
	benchOnce sync.Once
	bench     benchState
)

func benchSetup(b *testing.B) *benchState {
	benchOnce.Do(func() {
		r := rand.New(rand.NewPCG(42, 42))
		for i := 0; i < benchFiles; i++ {
			bench.frags = append(bench.frags, benchFragment(r, i, 0))
		}
		bench.linker = NewLinker("bench")
		for _, f := range bench.frags {
			if err := bench.linker.Put(f); err != nil {
				panic(err)
			}
		}
		bench.graph = bench.linker.Graph()
		var buf bytes.Buffer
		if err := WriteSnapshot(&buf, bench.graph); err != nil {
			panic(err)
		}
		bench.snap = buf.Bytes()
	})
	b.ResetTimer()
	return &bench
}

func BenchmarkLinkFull(b *testing.B) {
	s := benchSetup(b)
	b.ReportAllocs()
	for b.Loop() {
		l := NewLinker("bench")
		for _, f := range s.frags {
			if err := l.Put(f); err != nil {
				b.Fatal(err)
			}
		}
		g := l.Graph()
		n, e := g.Size()
		b.ReportMetric(float64(n), "nodes")
		b.ReportMetric(float64(e), "edges")
	}
}

// BenchmarkRelinkOneFile replaces one file's fragment (its references moved
// down a line) and gets the graph again, then asks it who calls one of the
// file's methods: the incremental path a refresh after one edit takes.
func BenchmarkRelinkOneFile(b *testing.B) {
	s := benchSetup(b)
	r := rand.New(rand.NewPCG(1, 1))
	edit := 0
	b.ReportAllocs()
	var worst time.Duration
	for b.Loop() {
		edit++
		t0 := time.Now()
		if err := s.linker.Put(benchFragment(r, 1234, edit)); err != nil {
			b.Fatal(err)
		}
		g := s.linker.Graph()
		g.Callers(benchSym(1234, 3))
		worst = max(worst, time.Since(t0))
	}
	b.ReportMetric(float64(worst.Microseconds())/1000, "worst-ms")
}

// BenchmarkRelinkWalk edits a different file every time, so the overlay
// grows until a background compaction replaces the base: the steady state of
// a session of edits. worst-ms is the slowest single Put+Graph+query.
func BenchmarkRelinkWalk(b *testing.B) {
	s := benchSetup(b)
	r := rand.New(rand.NewPCG(3, 3))
	edit := 0
	b.ReportAllocs()
	var worst time.Duration
	compactions := 0
	for b.Loop() {
		edit++
		i := (edit * 7919) % benchFiles
		t0 := time.Now()
		before := s.linker.base
		if err := s.linker.Put(benchFragment(r, i, edit)); err != nil {
			b.Fatal(err)
		}
		g := s.linker.Graph()
		g.Callers(benchSym(i, 3))
		worst = max(worst, time.Since(t0))
		if s.linker.base != before {
			compactions++
		}
	}
	b.ReportMetric(float64(worst.Microseconds())/1000, "worst-ms")
	b.ReportMetric(float64(compactions), "bases-adopted")
}

// BenchmarkResolveOneFile is the incremental re-link alone, without the graph
// build.
func BenchmarkResolveOneFile(b *testing.B) {
	s := benchSetup(b)
	r := rand.New(rand.NewPCG(2, 2))
	edit := 0
	b.ReportAllocs()
	for b.Loop() {
		edit++
		if err := s.linker.Put(benchFragment(r, 4321, edit)); err != nil {
			b.Fatal(err)
		}
		s.linker.resolve()
	}
}

func BenchmarkSnapshotWrite(b *testing.B) {
	s := benchSetup(b)
	b.ReportAllocs()
	for b.Loop() {
		var buf bytes.Buffer
		buf.Grow(len(s.snap))
		if err := WriteSnapshot(&buf, s.graph); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(s.snap))/(1<<20), "MiB")
}

// BenchmarkSnapshotLoad reads a snapshot already in memory: checksum, bounds
// checks, slicing.
func BenchmarkSnapshotLoad(b *testing.B) {
	s := benchSetup(b)
	b.ReportAllocs()
	b.SetBytes(int64(len(s.snap)))
	for b.Loop() {
		if _, err := ReadSnapshot(s.snap); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSnapshotLoadFile includes reading the file (from the page cache).
func BenchmarkSnapshotLoadFile(b *testing.B) {
	s := benchSetup(b)
	p := filepath.Join(b.TempDir(), "graph.bin")
	if err := os.WriteFile(p, s.snap, 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := ReadSnapshotFile(p); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQueries(b *testing.B) {
	s := benchSetup(b)
	g, err := ReadSnapshot(s.snap)
	if err != nil {
		b.Fatal(err)
	}
	benchQueries(b, g)
}

// BenchmarkQueriesOverlay asks the same questions of a graph with 100 files
// changed since its base (an overlay of about 12,000 edges).
func BenchmarkQueriesOverlay(b *testing.B) {
	s := benchSetup(b)
	l := NewLinker("bench")
	for _, f := range s.frags {
		if err := l.Put(f); err != nil {
			b.Fatal(err)
		}
	}
	l.Graph()
	l.tune.background = false
	r := rand.New(rand.NewPCG(9, 9))
	for i := 0; i < 100; i++ {
		if err := l.Put(benchFragment(r, i*97, 1)); err != nil {
			b.Fatal(err)
		}
	}
	g := l.Graph()
	if ok, n := g.Overlaid(); !ok || n == 0 {
		b.Fatal("not overlaid")
	}
	g.Size() // build the overlay's indices off the clock
	b.ResetTimer()
	benchQueries(b, g)
}

func benchQueries(b *testing.B, g *Graph) {
	hot := benchSym(77, 5)
	queries := []struct {
		name string
		run  func(i int)
	}{
		{"NodeByID", func(i int) { g.Node(benchSym(i%benchFiles, i%benchMethods)) }},
		{"FindName", func(i int) { g.Find(fmt.Sprintf("T%d", i%benchFiles), 0) }},
		{"Prefix20", func(i int) { g.Prefix(fmt.Sprintf("t%d", i%1000), 20) }},
		{"Callers", func(i int) { g.Callers(benchSym(i%benchFiles, i%benchMethods)) }},
		{"CallersHot", func(int) { g.Callers(hot) }},
		{"Callees", func(i int) { g.Callees(benchSym(i%benchFiles, i%benchMethods)) }},
		{"FileEdges", func(i int) { g.FileEdges(fmt.Sprintf("p%02d/T%d.x", i%100, i%benchFiles)) }},
		{"FileAnchors", func(i int) { g.FileAnchors(fmt.Sprintf("p%02d/T%d.x", i%100, i%benchFiles)) }},
		{"Neighbors", func(i int) { g.Neighbors(benchSym(i%benchFiles, -1), Both) }},
		{"ShortestPath", func(i int) {
			g.ShortestPath(benchSym(i%benchFiles, 3), benchSym((i*7919)%benchFiles, 4), PathOptions{MaxHops: 6, SkipContains: true})
		}},
		{"Reach3Callers", func(i int) { g.Reach(benchSym(i%benchFiles, i%benchMethods), In, 3, RelCall) }},
	}
	for _, q := range queries {
		b.Run(q.name, func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				q.run(i)
				i++
			}
		})
	}
}

// TestBenchMemory reports the heap the fragments, a linker and the graphs
// hold. It runs only with JKD_GRAPH_BENCH=1 (it builds the 1M-occurrence
// workspace).
func TestBenchMemory(t *testing.T) {
	if os.Getenv("JKD_GRAPH_BENCH") == "" {
		t.Skip("set JKD_GRAPH_BENCH=1")
	}
	heap := func() uint64 {
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	r := rand.New(rand.NewPCG(42, 42))
	base := heap()
	var frags []*Fragment
	byUnit := map[string]*Fragment{}
	for i := 0; i < benchFiles; i++ {
		f := benchFragment(r, i, 0)
		frags = append(frags, f)
		byUnit[f.Unit] = f
	}
	afterFrags := heap()
	var binBytes, jsonBytes int
	for _, f := range frags[:1000] {
		b, _ := f.MarshalBinary()
		j, _ := f.MarshalJSON()
		binBytes += len(b)
		jsonBytes += len(j)
	}
	l := NewLinker("bench")
	// The fragments stay alive in byUnit (the cache), so the delta below is
	// the linker's own state; it keeps none of them.
	l.SetLoader(func(unit string, _ Tier) (*Fragment, error) { return byUnit[unit], nil })
	for _, f := range frags {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	l.resolve()
	afterLink := heap()
	g := l.Graph()
	afterGraph := heap()
	// One edit laid over the base.
	if err := l.Put(benchFragment(r, 77, 1)); err != nil {
		t.Fatal(err)
	}
	g2 := l.Graph()
	afterOverlay := heap()
	var buf bytes.Buffer
	if err := WriteSnapshot(&buf, g); err != nil {
		t.Fatal(err)
	}
	snap := buf.Bytes()
	n, e := g.Size()
	g, g2 = nil, nil
	l.base = nil
	before := heap()
	loaded, err := ReadSnapshot(snap)
	if err != nil {
		t.Fatal(err)
	}
	afterLoad := heap()
	t.Logf("nodes %d, edges %d, snapshot %.1f MiB", n, e, float64(len(snap))/(1<<20))
	t.Logf("fragments %.1f MiB (as cached: binary %.1f MiB, JSON %.1f MiB, extrapolated from 1,000)",
		mib(afterFrags-base), float64(binBytes)*float64(benchFiles)/1000/(1<<20), float64(jsonBytes)*float64(benchFiles)/1000/(1<<20))
	t.Logf("linker state %.1f MiB (fragments dropped), base graph %.1f MiB, one-edit overlay %.2f MiB, loaded snapshot %.1f MiB (beyond its bytes)",
		mib(afterLink-afterFrags), mib(afterGraph-afterLink), mib(afterOverlay-afterGraph), mib(afterLoad-before))
	runtime.KeepAlive(loaded)
	runtime.KeepAlive(l)
	runtime.KeepAlive(frags)
	runtime.KeepAlive(g2)
}

func mib(b uint64) float64 { return float64(int64(b)) / (1 << 20) }

// BenchmarkCompactOnDisk builds the synthetic workspace's base on disk (a first index's link),
// its segments built by 1, 2 or 4 workers, at the default batch and at a quarter of it; with the
// most the heap rose over its level before the build.
func BenchmarkCompactOnDisk(b *testing.B) {
	s := benchSetup(b)
	for _, c := range []struct{ workers, batch int }{{4, defaultDiskBatch / 4}, {4, defaultDiskBatch}, {2, defaultDiskBatch}, {1, defaultDiskBatch}} {
		b.Run(fmt.Sprintf("workers=%d/batch=%d", c.workers, c.batch), func(b *testing.B) {
			l := NewLinker("bench")
			for _, f := range s.frags {
				if err := l.Put(f); err != nil {
					b.Fatal(err)
				}
			}
			l.resolve()
			dir := b.TempDir()
			l.BuildOnDisk(dir)
			l.tune.diskWorkers, l.tune.diskBatch = c.workers, c.batch
			var peak, over uint64
			for b.Loop() {
				runtime.GC()
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				peak = 0
				stop := heapPeak(&peak)
				g, err := l.compactOnDisk()
				stop()
				if err != nil {
					b.Fatal(err)
				}
				over = max(over, peak-min(peak, ms.HeapAlloc))
				os.Remove(g.SnapshotFile())
			}
			b.ReportMetric(float64(over>>20), "heap-over-MiB")
		})
	}
}

// heapPeak samples the live heap every millisecond into peak until stop is called.
func heapPeak(peak *uint64) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var ms runtime.MemStats
		t := time.NewTicker(time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				runtime.ReadMemStats(&ms)
				*peak = max(*peak, ms.HeapAlloc)
			}
		}
	}()
	return func() { close(done); <-finished }
}
