package graphsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

func readTable(t *testing.T, s *Service, root string) table {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.stateDirOf(root), "table.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tb table
	if err := json.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	return tb
}

// waitMerged waits for root's state to be on disk with no merge pending: the table names no
// delta, or names one too small to merge.
func waitWritten(t *testing.T, s *Service, root string) {
	t.Helper()
	waitOnDisk(t, s, root)
	st := wsOf(s, root)
	waitState(t, st, "the snapshot and delta writes' end", func() bool { return st.inFlight.Load() == 0 })
}

func deltaTree(n int) map[string]string {
	files := map[string]string{}
	for i := range n {
		files[fmt.Sprintf("p%d/f%04d.go", i%7, i)] = fmt.Sprintf("package p%d\n\n// F%d calls the next.\nfunc F%d() {\n\tF%d()\n\tG()\n}\n", i%7, i, i, i+1)
	}
	return files
}

// A one-file edit persists as a delta of the files changed since the base snapshot (kilobytes),
// never a new snapshot; a restart reads the snapshot with the delta over it and answers as a
// fresh index of the same tree does; once the delta grows past a fraction of its base it is
// merged into a new snapshot on disk.
func TestDeltaPersistence(t *testing.T) {
	oldMin := mergeMin
	mergeMin = 64
	t.Cleanup(func() { mergeMin = oldMin })
	root, state := t.TempDir(), t.TempDir()
	const n = 150
	writeTree(t, root, deltaTree(n))
	src := &fakeSource{root: root}
	fresh := func() *Service { return newService(t, t.TempDir(), &fakeSource{root: root}, nil) }

	s1 := newService(t, state, src, nil)
	mustGraph(t, s1, root)
	waitWritten(t, s1, root)
	t0 := readTable(t, s1, root)
	if t0.Delta != "" || t0.Snapshot == "" {
		t.Fatalf("first index: table %q / %q", t0.Snapshot, t0.Delta)
	}
	snapPath := filepath.Join(s1.stateDirOf(root), t0.Snapshot)
	snap0, err := os.Stat(snapPath)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, root, "p3/f0003.go", "package p3\n\nfunc F3() {\n\tH()\n}\n\nfunc H() {}\n")
	v := mustGraph(t, s1, root)
	waitWritten(t, s1, root)
	t1 := readTable(t, s1, root)
	if t1.Snapshot != t0.Snapshot || t1.Delta == "" {
		t.Fatalf("after an edit: table %q / %q, want %q with a delta", t1.Snapshot, t1.Delta, t0.Snapshot)
	}
	if info, err := os.Stat(snapPath); err != nil || !info.ModTime().Equal(snap0.ModTime()) || info.Size() != snap0.Size() {
		t.Fatalf("the snapshot was rewritten for a one-file edit")
	}
	d, err := os.Stat(filepath.Join(s1.stateDirOf(root), t1.Delta))
	if err != nil {
		t.Fatal(err)
	}
	if d.Size() > 8<<10 || d.Size()*20 > snap0.Size() {
		t.Errorf("a one-file edit wrote a %d-byte delta (snapshot %d bytes)", d.Size(), snap0.Size())
	}
	want := mustGraph(t, fresh(), root).Graph
	st := wsOf(s1, root)
	st.mu.Lock()
	g := st.graph
	st.mu.Unlock()
	if files, _ := g.Overlay(); files != 1 {
		t.Errorf("the graph after the delta's write lays %d files over its base, want 1", files)
	}
	if !sameContents(v.Graph, want) || !sameContents(g, want) {
		t.Fatal("the graph with its delta differs from a fresh index")
	}
	waitPersisted(t, s1)

	// Restart: the snapshot with the delta over it, nothing parsed; then another edit, on the
	// linker thawed with that delta (the delta holds both files).
	s2 := newService(t, state, src, nil)
	v2 := mustGraph(t, s2, root)
	if files, _ := v2.Graph.Overlay(); files != 1 || !sameContents(v2.Graph, want) {
		t.Fatalf("reloaded: %d files over the base; same as fresh %v", files, sameContents(v2.Graph, want))
	}
	if st := mustStatus(t, s2, root); st.Extracted != 0 {
		t.Errorf("the reload parsed %d files", st.Extracted)
	}
	writeFile(t, root, "p4/f0004.go", "package p4\n\nfunc F4() {}\n")
	v2 = mustGraph(t, s2, root)
	waitWritten(t, s2, root)
	if files, _ := v2.Graph.Overlay(); files != 2 {
		t.Errorf("the second edit's overlay has %d files, want 2", files)
	}
	if !sameContents(v2.Graph, mustGraph(t, fresh(), root).Graph) {
		t.Fatal("after a second edit on the reloaded delta: differs from a fresh index")
	}
	if tb := readTable(t, s2, root); tb.Snapshot != t0.Snapshot || tb.Delta == "" {
		t.Errorf("the second edit's table: %q / %q", tb.Snapshot, tb.Delta)
	}

	// A wide change: the delta is merged into a new snapshot, off the answer's path.
	for i := 0; i < n; i += 3 {
		writeFile(t, root, fmt.Sprintf("p%d/f%04d.go", i%7, i), fmt.Sprintf("package p%d\n\nfunc F%d() {\n\tK()\n}\n", i%7, i))
	}
	v2 = mustGraph(t, s2, root)
	waitWritten(t, s2, root)
	st2 := wsOf(s2, root)
	st2.pmu.Lock()
	merges := st2.merges
	st2.pmu.Unlock()
	tb := readTable(t, s2, root)
	if merges != 1 || tb.Delta != "" || tb.Snapshot == t0.Snapshot {
		t.Fatalf("a wide change: %d merges, table %q / %q", merges, tb.Snapshot, tb.Delta)
	}
	if left, _ := filepath.Glob(filepath.Join(s2.stateDirOf(root), "delta-*.bin")); len(left) != 0 {
		t.Errorf("deltas left after the merge: %v", left)
	}
	st2.mu.Lock()
	g = st2.graph
	st2.mu.Unlock()
	if files, _ := g.Overlay(); files != 0 {
		t.Errorf("after the merge the graph still lays %d files over its base", files)
	}
	want = mustGraph(t, fresh(), root).Graph
	if !sameContents(v2.Graph, want) || !sameContents(g, want) {
		t.Fatal("after the merge: differs from a fresh index")
	}
	waitPersisted(t, s2)
}

// The table is the commit point: a delta it does not name (a write cut short) is never read,
// and a damaged delta it names is not trusted: the graph is linked again from the cached
// fragments, and answers as before.
func TestDeltaTornOrDamaged(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, deltaTree(50))
	src := &fakeSource{root: root}
	s1 := newService(t, state, src, nil)
	mustGraph(t, s1, root)
	waitWritten(t, s1, root)
	writeFile(t, root, "p3/f0003.go", "package p3\n\nfunc F3() {}\n")
	want := mustGraph(t, s1, root).Graph
	waitWritten(t, s1, root)
	tb := readTable(t, s1, root)
	if tb.Delta == "" {
		t.Fatal("no delta")
	}
	dir := s1.stateDirOf(root)
	waitPersisted(t, s1)
	// A later generation's delta that never got its table.
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("delta-%d.bin", tb.Gen+1)), []byte("JKGD torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := newService(t, state, src, nil)
	if v := mustGraph(t, s2, root); !sameContents(v.Graph, want) {
		t.Fatal("an unnamed delta changed the graph")
	}
	waitPersisted(t, s2)
	// The named delta damaged.
	p := filepath.Join(dir, tb.Delta)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 0xff
	// Replaced, not written in place: the services before map it (Windows refuses a write to a
	// mapped file, and on Unix the write would reach their pages).
	if err := os.WriteFile(p+".damaged", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".damaged", p); err != nil {
		t.Fatal(err)
	}
	s3 := newService(t, state, src, nil)
	v := mustGraph(t, s3, root)
	if !sameContents(v.Graph, want) {
		t.Fatal("a damaged delta changed the answers")
	}
	if st := mustStatus(t, s3, root); st.Extracted != 0 {
		t.Errorf("relinking after a damaged delta parsed %d files (the fragments are cached)", st.Extracted)
	}
	_ = strings.TrimSpace
	_ = context.Background
}

// At most Config.MaxLoaded graphs are in memory: a question about another workspace unloads the
// least recently asked about first, and it comes back from disk, answering as before.
func TestMaxLoaded(t *testing.T) {
	state := t.TempDir()
	roots := make([]string, 3)
	for i := range roots {
		roots[i] = t.TempDir()
		writeTree(t, roots[i], deltaTree(20+i))
	}
	src := &multiSource{}
	s := New(Config{StateDir: state, MaxLoaded: 2, IdleUnload: -1, LinkerIdle: -1}, src)
	t.Cleanup(func() { s.Close() })
	sizes := map[string]int{}
	for _, r := range roots {
		n, _ := mustGraph(t, s, r).Graph.Size()
		sizes[r] = n
		waitWritten(t, s, r)
	}
	isLoaded := func(r string) bool {
		st := wsOf(s, r)
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.loaded && st.graph != nil
	}
	if isLoaded(roots[0]) || !isLoaded(roots[1]) || !isLoaded(roots[2]) {
		t.Fatalf("after three workspaces with room for two: loaded %v %v %v, want the first unloaded", isLoaded(roots[0]), isLoaded(roots[1]), isLoaded(roots[2]))
	}
	before := mustStatus(t, s, roots[0]).Extracted
	if n, _ := mustGraph(t, s, roots[0]).Graph.Size(); n != sizes[roots[0]] {
		t.Fatalf("reloaded with %d nodes, want %d", n, sizes[roots[0]])
	}
	if !isLoaded(roots[0]) || isLoaded(roots[1]) || !isLoaded(roots[2]) {
		t.Fatalf("asking the first again: loaded %v %v %v, want the second (least recent) unloaded", isLoaded(roots[0]), isLoaded(roots[1]), isLoaded(roots[2]))
	}
	if st := mustStatus(t, s, roots[0]); st.Extracted != before {
		t.Errorf("the reload parsed %d files", st.Extracted-before)
	}
	if DefaultIdleUnload > 2*time.Minute {
		t.Errorf("idle unload after %v", DefaultIdleUnload)
	}
}

// multiSource is a Source whose workspace is the directory asked about.
type multiSource struct{}

func (multiSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	return (&fakeSource{root: dir}).Workspace(ctx, dir)
}

// Each graph's contents is warmed once (query.Warm): the first index's graph in memory, not again
// when its snapshot is written and mapped in its place (the second pass read the whole file:
// 100–129 MiB of pages at once on jk's Java tree); an edit's delta once; a wide change merged
// into a new base once, not again on the merged file.
func TestOneWarmPerContents(t *testing.T) {
	oldMin := mergeMin
	mergeMin = 64
	t.Cleanup(func() { mergeMin = oldMin })
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, deltaTree(600))
	s := newService(t, state, &fakeSource{root: root}, nil)
	st := func() *wsState { return wsOf(s, root) }
	settle := func() { t.Helper(); waitWritten(t, s, root) } // the write, its adoption and their warm-ups
	mustGraph(t, s, root)
	settle()
	if tb := readTable(t, s, root); tb.Snapshot == "" || tb.Delta != "" {
		t.Fatalf("first index: table %q / %q", tb.Snapshot, tb.Delta)
	}
	if n := st().warms.Load(); n != 1 {
		t.Errorf("the first index and its snapshot: %d warm-ups, want 1", n)
	}

	writeFile(t, root, "p3/f0003.go", "package p3\n\nfunc F3() {\n\tH()\n}\n\nfunc H() {}\n")
	mustGraph(t, s, root)
	settle()
	if n := st().warms.Load(); n != 2 {
		t.Errorf("after a one-file edit (a delta): %d warm-ups, want 2", n)
	}

	for i := 0; i < 600; i += 3 {
		writeFile(t, root, fmt.Sprintf("p%d/f%04d.go", i%7, i), fmt.Sprintf("package p%d\n\nfunc F%d() {\n\tK()\n}\n", i%7, i))
	}
	mustGraph(t, s, root)
	settle()
	st().pmu.Lock()
	merges := st().merges
	st().pmu.Unlock()
	if merges != 1 {
		t.Fatalf("a wide change: %d merges, want 1", merges)
	}
	if n := st().warms.Load(); n != 3 {
		t.Errorf("after a wide change merged into a new base: %d warm-ups, want 3", n)
	}
	waitPersisted(t, s)
}

// A merge's write, on its thread at the lowest priority, holds no lock the next edit or a
// question needs: while it runs the state reads as on disk (onDisk, under every question's
// st.mu), the next edit's delta is written and committed, and the merge, overtaken, commits
// nothing and leaves no file behind. Held across the write, the persist lock made questions
// wait on a thread a busy machine starves (a 3,000-file tree's merge held it 280 to 380 ms at a
// load of 46 on 24 CPUs).
func TestMergeWriteHoldsNoLock(t *testing.T) {
	oldMin := mergeMin
	mergeMin = 64
	t.Cleanup(func() { mergeMin = oldMin })
	entered, release := make(chan string, 1), make(chan struct{})
	oldWrite := writeMerge
	writeMerge = func(path string, g *graph.Graph) error {
		entered <- path
		<-release
		return oldWrite(path, g)
	}
	t.Cleanup(func() { writeMerge = oldWrite })
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, deltaTree(300))
	s := newService(t, state, &fakeSource{root: root}, nil)
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	base := readTable(t, s, root).Snapshot

	for i := 0; i < 300; i += 3 {
		writeFile(t, root, fmt.Sprintf("p%d/f%04d.go", i%7, i), fmt.Sprintf("package p%d\n\nfunc F%d() {\n\tK()\n}\n", i%7, i))
	}
	mustGraph(t, s, root)
	var merging string
	select {
	case merging = <-entered:
	case <-time.After(hungAfter):
		close(release)
		t.Fatalf("no merge after a wide change in %v: hung%s", hungAfter, loadNote())
	}
	st := wsOf(s, root)
	onDisk := make(chan bool, 1)
	go func() { onDisk <- st.onDisk() }()
	select {
	case ok := <-onDisk:
		if !ok {
			t.Error("the delta the merge started from is not on disk")
		}
	case <-time.After(hungAfter):
		close(release)
		t.Fatalf("onDisk waited %v on the merge's write%s", hungAfter, loadNote())
	}

	// The next edit is persisted while the merge's write is held.
	writeFile(t, root, "p3/f0003.go", "package p3\n\nfunc F3() {\n\tH()\n}\n\nfunc H() {}\n")
	mustGraph(t, s, root)
	waitOnDisk(t, s, root)
	tb := readTable(t, s, root)
	if tb.Delta == "" || tb.Snapshot != base {
		t.Errorf("the edit beside the merge: table %q / %q, want a delta over %q", tb.Snapshot, tb.Delta, base)
	}

	// The edit's generation, still over the old base, merges for itself once the held write
	// lets go; the overtaken one commits nothing and leaves nothing.
	close(release)
	waitWritten(t, s, root)
	tb = readTable(t, s, root)
	if _, err := os.Stat(merging); !os.IsNotExist(err) || filepath.Base(tb.Snapshot) == filepath.Base(merging) {
		t.Errorf("the overtaken merge's %s: left (%v), table %q / %q", filepath.Base(merging), err, tb.Snapshot, tb.Delta)
	}
	want := mustGraph(t, newService(t, t.TempDir(), &fakeSource{root: root}, nil), root).Graph
	if got := mustGraph(t, s, root).Graph; !sameContents(got, want) {
		t.Error("after the merges: differs from a fresh index")
	}
	waitPersisted(t, s)
}
