package graphsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// TestAnswersEqualOnTree: the graph as the service keeps it (a base built on disk in segments,
// files changed since laid over it as a mapped delta, merged into a new base on disk when the
// delta grows, read back after a restart) answers every query exactly as the graph linked in
// the heap from the same fragments at once (the linker's Compact, which was the graph before
// the on-disk format), and their snapshots are byte for byte equal: after the first index, after
// edits (a delta), after a restart (snapshot and delta read back), and after a wide change (the
// merge). On this repository's tree by default (not -short), the Java pack's source under
// packs/java/jvm left out; JK_GRAPHSVC_EQUAL=<dir>[,<dir>] adds trees (jk's Java tree, say);
// JK_GRAPHSVC_EQUAL_EXACT=1 runs the Go pack's exact tier on this repository too.
func TestAnswersEqualOnTree(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a whole tree")
	}
	_, here, _, _ := runtime.Caller(0)
	trees := []string{filepath.Join(filepath.Dir(here), "..", "..")}
	if v := os.Getenv("JK_GRAPHSVC_EQUAL"); v != "" {
		trees = append(trees, strings.Split(v, ",")...)
	}
	for i, src := range trees {
		t.Run(fmt.Sprintf("tree%d", i), func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "tree")
			var leave []string
			if i == 0 {
				// The Java pack's source (7,500 of the repository's 9,400 files since the cutover
				// moved it here) is jk's Java tree, the one JK_GRAPHSVC_EQUAL adds: in the default
				// tree it made this test 4 to 6.5 minutes of every jk build and took the package
				// past go test's ten minutes on a Windows desktop (JK-JX8T4).
				leave = []string{"packs/java/jvm"}
			}
			copyTree(t, src, root, leave...)
			exact := i == 0 && os.Getenv("JK_GRAPHSVC_EQUAL_EXACT") == "1"
			equalOnTree(t, root, exact)
		})
	}
}

func equalOnTree(t *testing.T, root string, exact bool) {
	oldMin := mergeMin
	mergeMin = 1 << 10
	t.Cleanup(func() { mergeMin = oldMin })
	state := t.TempDir()
	src := &dirSource{root: root, exact: exact}
	cfg := Config{StateDir: state, IdleUnload: -1, LinkerIdle: -1, SweepEvery: -1, QuietDrop: -1}
	s := New(cfg, src)
	ask := func(s *Service) *graph.Graph {
		var v View
		var err error
		if exact {
			v, err = s.Settled(context.Background(), root)
		} else {
			v, err = s.Graph(context.Background(), root)
		}
		if err != nil {
			t.Fatal(err)
		}
		waitWritten(t, s, root)
		st := wsOf(s, root)
		st.mu.Lock()
		defer st.mu.Unlock()
		if st.graph != v.Graph && !st.graph.StandsFor(v.Graph) {
			t.Fatal("the graph moved on")
		}
		return st.graph // as written and mapped back
	}
	check := func(what string, s *Service, g *graph.Graph) {
		t.Helper()
		start := time.Now()
		want := heapGraph(t, s, root)
		files, edges := g.Overlay()
		same := compareAnswers(t, g, want)
		t.Logf("%s: %d queries equal (overlay of %d files, %d edges) in %v", what, same, files, edges, time.Since(start).Round(time.Millisecond))
	}
	g := ask(s)
	if f, _ := g.Overlay(); f != 0 {
		t.Fatalf("the first index has an overlay of %d files", f)
	}
	check("first index (built on disk)", s, g)

	paths := codeFiles(t, g)
	if len(paths) < 20 {
		t.Fatalf("only %d code files", len(paths))
	}
	edit := func(p, text string) {
		f, err := os.OpenFile(filepath.Join(root, filepath.FromSlash(p)), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(text)
		f.Close()
		// A clock tick later than the index, whatever the file system's time resolution.
		later := time.Now().Add(2 * time.Second)
		os.Chtimes(filepath.Join(root, filepath.FromSlash(p)), later, later)
	}
	decl := func(p string, i int) string {
		switch {
		case strings.HasSuffix(p, ".go"):
			return fmt.Sprintf("\nfunc EqualEdit%d() { _ = EqualEdit%d }\n", i, i+1)
		case strings.HasSuffix(p, ".java"):
			return fmt.Sprintf("\nclass EqualEdit%d { void m() { new EqualEdit%d(); } }\n", i, i+1)
		}
		return fmt.Sprintf("\n// equal edit %d\n", i)
	}
	// Three edits: a delta over the base.
	for i, p := range []string{paths[0], paths[len(paths)/2], paths[len(paths)-1]} {
		edit(p, decl(p, i))
	}
	g = ask(s)
	if f, _ := g.Overlay(); f == 0 {
		t.Fatal("edits made no overlay")
	}
	check("three edits (a delta)", s, g)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// A restart reads the snapshot and the delta back.
	s2 := New(cfg, src)
	defer s2.Close()
	g = ask(s2)
	check("after a restart (snapshot and delta read)", s2, g)

	// A wide change: past an eighth of the base the linker builds a new base on disk; a smaller
	// one past the service's merge fraction is a delta merged into a new base on disk.
	for _, every := range []int{40, 4} {
		before := readTable(t, s2, root).Snapshot
		for i := 0; i < len(paths); i += every {
			edit(paths[i], decl(paths[i], 1000*every+i))
		}
		g = ask(s2)
		st := wsOf(s2, root)
		st.pmu.Lock()
		merges := st.merges
		st.pmu.Unlock()
		tb := readTable(t, s2, root)
		if f, _ := g.Overlay(); f != 0 && every == 4 || tb.Snapshot == before && every == 4 {
			t.Fatalf("a change of a quarter of the files: overlay of %d files, snapshot %s (was %s)", f, tb.Snapshot, before)
		}
		check(fmt.Sprintf("a change of every %dth file (%d merges so far, snapshot %s, delta %q)", every, merges, tb.Snapshot, tb.Delta), s2, g)
	}
}

// heapGraph is the graph linked at once in the heap from every fragment the service holds for
// root: the graph as it was built before the on-disk format.
func heapGraph(t *testing.T, s *Service, root string) *graph.Graph {
	st := wsOf(s, root)
	st.mu.Lock()
	units := make([]string, 0, len(st.units))
	for u := range st.units {
		units = append(units, u)
	}
	slices.Sort(units)
	blobs := make([]string, len(units))
	for i, u := range units {
		blobs[i] = st.units[u]
	}
	unread := slices.Clone(st.unread) // the walk's, not the linker's
	st.mu.Unlock()
	l := graph.NewLinker(root)
	frags := make([]*graph.Fragment, len(units))
	mounts := graph.NewMounts() // the route mounts and client wrappers the files make, as the service applies them
	for i, u := range units {
		f, err := decode(s.blobs, blobs[i])
		if err != nil {
			t.Fatal(err)
		}
		f.Unit = u
		frags[i] = f
		if len(f.Mounts) > 0 {
			mounts.Put(u, f.Mounts)
		}
	}
	for _, f := range frags {
		if err := l.Put(mounts.Apply(f)); err != nil {
			t.Fatal(err)
		}
	}
	return l.Compact().WithUnread(unread)
}

func codeFiles(t *testing.T, g *graph.Graph) []string {
	var out []string
	g.IDPrefix("file:", func(n graph.Node) bool {
		if strings.HasSuffix(n.File, ".go") || strings.HasSuffix(n.File, ".java") || strings.HasSuffix(n.File, ".ts") {
			out = append(out, n.File)
		}
		return true
	})
	return out
}

// compareAnswers asks got and want every kind of question about a sample of their nodes and
// files and fails on the first difference; it returns how many were asked.
func compareAnswers(t *testing.T, got, want *graph.Graph) int {
	t.Helper()
	asked := 0
	eq := func(what string, a, b any) {
		t.Helper()
		asked++
		if x, y := fmt.Sprintf("%v", a), fmt.Sprintf("%v", b); x != y {
			if len(x) > 400 {
				x = x[:400] + "…"
			}
			if len(y) > 400 {
				y = y[:400] + "…"
			}
			t.Fatalf("%s:\n got %s\nwant %s", what, x, y)
		}
	}
	// The snapshots, byte for byte (an overlaid graph is written merged into its base).
	eq("snapshot", snapshotDigest(t, got), snapshotDigest(t, want))
	gn, ge := got.Size()
	wn, we := want.Size()
	eq("size", [2]int{gn, ge}, [2]int{wn, we})
	eq("stale", got.Stale(), want.Stale())
	// A sample spread over the whole graph: some 250 declared symbols, 50 library symbols and
	// 100 files (JK_GRAPHSVC_EQUAL_SAMPLE scales it).
	scale := 1
	if v, err := strconv.Atoi(os.Getenv("JK_GRAPHSVC_EQUAL_SAMPLE")); err == nil && v > 0 {
		scale = v
	}
	stride := func(n int) int { return max(1, n/scale) }
	var syms, files []graph.Node
	i := 0
	want.Nodes(func(n graph.Node) bool {
		i++
		switch {
		case n.Type == graph.FileNode && i%stride(wn/100) == 0:
			files = append(files, n)
		case n.Type == graph.SymbolNode && n.Declared() && i%stride(wn/250) == 0:
			syms = append(syms, n)
		case n.Type == graph.SymbolNode && !n.Declared() && i%stride(wn/50) == 0:
			syms = append(syms, n) // a library symbol
		}
		return true
	})
	for k, n := range syms {
		id := n.ID
		gn, gok := got.Node(id)
		eq("Node "+id, [2]any{gn, gok}, [2]any{n, true})
		eq("Outgoing "+id, got.Outgoing(id), want.Outgoing(id))
		eq("Incoming "+id, got.Incoming(id), want.Incoming(id))
		eq("Members "+id, got.Members(id), want.Members(id))
		eq("Implementations "+id, got.Implementations(id), want.Implementations(id))
		eq("Reach "+id, got.Reach(id, graph.Both, 2), want.Reach(id, graph.Both, 2))
		q := n.Label()
		eq("Usages "+q, query.Usages(got, q), query.Usages(want, q))
		eq("Impact "+q, query.Impact(got, 3, q), query.Impact(want, 3, q))
		eq("Callers "+q, query.Callers(got, 2, q), query.Callers(want, 2, q))
		gr, gc := query.Resolve(got, q)
		wr, wc := query.Resolve(want, q)
		eq("Resolve "+q, [2]any{gr, gc}, [2]any{wr, wc})
		eq("Find "+n.Name, query.Find(got, n.Name), query.Find(want, n.Name))
		ga, gt := got.Find(n.Name, 0)
		wa, wt := want.Find(n.Name, 0)
		eq("Graph.Find "+n.Name, [2]any{ga, gt}, [2]any{wa, wt})
		if len(n.Name) > 2 {
			pa, pt := got.Prefix(n.Name[:2], 20)
			qa, qt := want.Prefix(n.Name[:2], 20)
			eq("Prefix "+n.Name[:2], [2]any{pa, pt}, [2]any{qa, qt})
		}
		if k+1 < len(syms) {
			to := syms[k+1].ID
			gp, gok := got.ShortestPath(id, to, graph.PathOptions{Undirected: true, MaxHops: 4})
			wp, wok := want.ShortestPath(id, to, graph.PathOptions{Undirected: true, MaxHops: 4})
			eq("ShortestPath "+id, [2]any{gp, gok}, [2]any{wp, wok})
		}
	}
	for _, f := range files {
		p := f.File
		eq("FileEdges "+p, got.FileEdges(p), want.FileEdges(p))
		eq("FileDecls "+p, got.FileDecls(p), want.FileDecls(p))
		eq("FileOutline "+p, query.FileOutline(got, p), query.FileOutline(want, p))
		eq("FileAnchors "+p, query.FileAnchors(got, p), query.FileAnchors(want, p))
	}
	for _, prefix := range []string{"file:", "env:", "local "} {
		var a, b []string
		got.IDPrefix(prefix, func(n graph.Node) bool { a = append(a, n.ID); return len(a) < 5000 })
		want.IDPrefix(prefix, func(n graph.Node) bool { b = append(b, n.ID); return len(b) < 5000 })
		eq("IDPrefix "+prefix, a, b)
	}
	if asked < 100 {
		t.Fatalf("only %d questions", asked)
	}
	return asked
}

// snapshotDigest is the sha256 of g's snapshot, written as the service writes one.
func snapshotDigest(t *testing.T, g *graph.Graph) string {
	p := filepath.Join(t.TempDir(), "snap.bin")
	if err := graph.WriteSnapshotFile(p, g); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	os.Remove(p)
	return fmt.Sprintf("%x", h.Sum(nil))
}

// copyTree copies src's regular files to dst, leaving out hidden directories and the build
// outputs a walk skips anyway.
// copyTree copies src's files to dst but for dot directories, target, node_modules and the
// directories leave names (relative, slash-separated).
func copyTree(t *testing.T, src, dst string, leave ...string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "target" || d.Name() == "node_modules" || slices.Contains(leave, filepath.ToSlash(rel))) {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = bytes.MinRead
}
