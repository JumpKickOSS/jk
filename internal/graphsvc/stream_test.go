package graphsvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// stream hands results over in job order and never holds more than the window of results read
// and not yet applied; a cancelled stream stops early with ctx's error.
func TestStream(t *testing.T) {
	root := t.TempDir()
	const n = 500
	jobs := make([]job, n)
	for i := range jobs {
		p := fmt.Sprintf("f%03d.txt", i)
		writeFile(t, root, p, "x")
		jobs[i] = job{path: p}
	}
	st := &wsState{svc: &Service{}, root: root, reg: &graph.Registry{}}

	t.Run("order and window", func(t *testing.T) {
		var got []string
		err := st.stream(context.Background(), jobs, func(r result) {
			if r.gone {
				t.Errorf("%s: gone", r.path)
			}
			got = append(got, r.path)
			if len(got)%50 == 0 {
				time.Sleep(time.Millisecond) // a slow apply: readers must wait, not run ahead
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != n {
			t.Fatalf("%d results, want %d", len(got), n)
		}
		for i, p := range got {
			if p != jobs[i].path {
				t.Fatalf("result %d is %s, want %s", i, p, jobs[i].path)
			}
		}
	})

	t.Run("bounded", func(t *testing.T) {
		for _, window := range []int{1, 3, 16} {
			var held, peak atomic.Int64
			ints := make([]int, 300)
			for i := range ints {
				ints[i] = i
			}
			var got []int
			err := streamOrdered(context.Background(), ints, window, func(i int) int {
				if h := held.Add(1); h > peak.Load() {
					peak.Store(h) // racy max, good enough: only ever under-reports
				}
				if i%7 == 0 {
					time.Sleep(50 * time.Microsecond) // out-of-order completion
				}
				return i
			}, func(i int) {
				held.Add(-1)
				got = append(got, i)
			})
			if err != nil {
				t.Fatal(err)
			}
			for i, v := range got {
				if v != i {
					t.Fatalf("window %d: result %d is %d", window, i, v)
				}
			}
			if p := peak.Load(); p > int64(window) {
				t.Errorf("window %d: %d results held at once", window, p)
			}
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		applied := 0
		err := st.stream(ctx, jobs, func(r result) {
			if applied++; applied == 10 {
				cancel()
			}
		})
		if err == nil {
			t.Fatal("no error from a cancelled stream")
		}
		if applied >= n {
			t.Errorf("applied all %d results after the cancel", applied)
		}
	})
}

// A refresh cancelled part way keeps what it applied and the next refresh publishes it: the graph
// then has every edit and OnRefresh hears of every changed file exactly once.
func TestCancelledRefreshIsPublishedLater(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	const n = 400
	write := func(round int) {
		for i := range n {
			writeFile(t, root, fmt.Sprintf("p%03d.go", i), fmt.Sprintf("package m\n\nfunc R%dF%d() {}\n", round, i))
		}
	}
	write(0)
	var mu sync.Mutex
	told := map[string]int{}
	hook := func(_ string, before, _ *graph.Graph, changed []string) {
		if before == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, p := range changed {
			told[p]++
		}
	}
	s := New(Config{StateDir: state, OnRefresh: hook, IdleUnload: -1, SweepEvery: -1}, &fakeSource{root: root})
	defer s.Close()
	mustGraph(t, s, root)
	// Back-date the files so a rewrite within the racy window is still seen by its stat.
	old := time.Now().Add(-time.Hour)
	for round := 1; round <= 4; round++ {
		write(round)
		for i := range n {
			stamp := old.Add(time.Duration(round*n+i) * time.Second)
			if err := os.Chtimes(filepath.Join(root, fmt.Sprintf("p%03d.go", i)), stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Duration(round-1)*time.Millisecond, cancel)
		_, err := s.Graph(ctx, root)
		cancel()
		v := mustGraph(t, s, root)
		t.Logf("round %d: cancelled refresh err=%v", round, err)
		for _, i := range []int{0, n / 2, n - 1} {
			if _, ok := findDecl(t, v.Graph, fmt.Sprintf("R%dF%d", round, i)); !ok {
				t.Errorf("round %d: R%dF%d missing after the refresh that followed a cancelled one", round, round, i)
			}
			if _, ok := findDecl(t, v.Graph, fmt.Sprintf("R%dF%d", round-1, i)); ok {
				t.Errorf("round %d: R%dF%d still declared", round, round-1, i)
			}
		}
		mu.Lock()
		for i := range n {
			if p := fmt.Sprintf("p%03d.go", i); told[p] != round {
				t.Errorf("round %d: %s told %d times, want %d", round, p, told[p], round)
				break
			}
		}
		mu.Unlock()
	}
}

// Background refreshes a graph-active workspace and skips any other; it never counts as a question,
// and starts no exact pass on a large cold workspace (a small one gets its pass).
func TestBackground(t *testing.T) {
	ctx := context.Background()
	t.Run("small, cold: indexed, the exact pass started", func(t *testing.T) {
		// The refresh after a passing build: the first question should find the exact facts of
		// what was built, not start their pass (go-sqlite3 answered 0 of 213 sites verified).
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true}
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
		defer s.Close()
		mustActivate(t, s, root) // graph-active, never asked about yet
		v, ran, err := s.Background(ctx, root)
		if err != nil || !ran {
			t.Fatalf("ran %v, err %v", ran, err)
		}
		if _, ok := findDecl(t, v.Graph, "Hello"); !ok {
			t.Error("no Hello after a background index")
		}
		st := wsOf(s, root)
		st.mu.Lock()
		idle, used := st.idle, st.used
		st.mu.Unlock()
		if !used.IsZero() {
			t.Error("a background refresh counted as a question")
		}
		<-idle // the pass the background refresh started
		if n := src.callCount(); n != 1 {
			t.Errorf("%d exact calls from a background refresh, want 1", n)
		}
		v, err = s.Answer(ctx, root)
		if err != nil || v.Tier != "exact" {
			t.Fatalf("the first question after it: tier %q, err %v", v.Tier, err)
		}
		if n := src.callCount(); n != 1 {
			t.Errorf("%d exact calls after the question, want 1", n)
		}
	})
	t.Run("large, cold: no exact pass until asked", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true}
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
		defer s.Close()
		mustGraph(t, s, root) // indexed, its first pass run
		if _, err := s.Settled(ctx, root); err != nil {
			t.Fatal(err)
		}
		waitOnDisk(t, s, root)
		st := wsOf(s, root)
		waitFrozen(t, st)
		st.mu.Lock()
		st.dropLinker()
		st.used = time.Time{}
		st.mu.Unlock()
		s.passFiles = 2
		writeFile(t, root, "b.go", "package m\n\nfunc Sun() {}\n")
		if _, ran, err := s.Background(ctx, root); err != nil || !ran {
			t.Fatalf("ran %v, err %v", ran, err)
		}
		st.mu.Lock()
		working := st.working
		st.mu.Unlock()
		if working || src.callCount() != 1 {
			t.Errorf("a background refresh of a large cold workspace started a pass (%d calls)", src.callCount())
		}
	})
	t.Run("large: skipped until indexed, then refreshed by thawing", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &fakeSource{root: root})
		s.passFiles = 2
		defer s.Close()
		if _, ran, err := s.Background(ctx, root); err != nil || ran {
			t.Fatalf("ran %v, err %v", ran, err)
		}
		if s.Indexed(root) {
			t.Error("a skipped background refresh indexed the workspace")
		}
		// Asked about: the linker is in memory, so the next background refresh runs.
		mustGraph(t, s, root)
		writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n")
		v, ran, err := s.Background(ctx, root)
		if err != nil || !ran {
			t.Fatalf("warm: ran %v, err %v", ran, err)
		}
		if _, ok := findDecl(t, v.Graph, "Moon"); !ok {
			t.Error("no Moon after a warm background refresh")
		}
		// Linker dropped (idle), frozen first: a large workspace with a graph is refreshed all
		// the same, its linker thawed, not relinked from the cache.
		waitOnDisk(t, s, root)
		st := wsOf(s, root)
		waitFrozen(t, st)
		st.mu.Lock()
		st.dropLinker()
		st.used = time.Time{}
		st.mu.Unlock()
		writeFile(t, root, "b.go", "package m\n\nfunc Sun() {}\n")
		v, ran, err = s.Background(ctx, root)
		if err != nil || !ran {
			t.Fatalf("cold: ran %v, err %v", ran, err)
		}
		if _, ok := findDecl(t, v.Graph, "Sun"); !ok {
			t.Error("no Sun after a cold background refresh")
		}
		if _, ok := findDecl(t, v.Graph, "Moon"); ok {
			t.Error("Moon survived its edit")
		}
		st.mu.Lock()
		thaws := st.thaws
		st.mu.Unlock()
		if thaws != 1 {
			t.Errorf("%d linkers thawed, want 1", thaws)
		}
	})
	t.Run("small, cold: relinked, the linker dropped again", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &fakeSource{root: root})
		defer s.Close()
		mustGraph(t, s, root)
		waitOnDisk(t, s, root)
		st := wsOf(s, root)
		st.mu.Lock()
		st.linker, st.used = nil, time.Time{} // dropped as idle, nobody asked since
		st.mu.Unlock()
		writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n")
		v, ran, err := s.Background(ctx, root)
		if err != nil || !ran {
			t.Fatalf("ran %v, err %v", ran, err)
		}
		if _, ok := findDecl(t, v.Graph, "Moon"); !ok {
			t.Error("no Moon after a cold background refresh")
		}
		waitOnDisk(t, s, root)
		deadline := time.Now().Add(5 * time.Second)
		for {
			st.mu.Lock()
			kept := st.linker != nil
			st.mu.Unlock()
			if !kept {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the linker a background refresh built stayed in memory")
			}
			time.Sleep(10 * time.Millisecond)
		}
		// Asked about: the linker built for the question stays.
		writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n\nfunc Star() {}\n")
		mustGraph(t, s, root)
		writeFile(t, root, "b.go", "package m\n\nfunc Star() {}\n")
		if _, ran, err := s.Background(ctx, root); err != nil || !ran {
			t.Fatalf("warm: ran %v, err %v", ran, err)
		}
		// On disk and no pass working: the last chance to drop it (dropColdLinker after the write
		// and at the pass's end) has passed.
		waitOnDisk(t, s, root)
		st.mu.Lock()
		kept := st.linker != nil
		st.mu.Unlock()
		if !kept {
			t.Error("a background refresh dropped the linker of a workspace being asked about")
		}
	})
}

// lowGC lowers GOGC while any use runs, to the lowest asked for, and restores it after the last.
func TestLowGC(t *testing.T) {
	prev := debug.SetGCPercent(100)
	defer debug.SetGCPercent(prev)
	get := func() int { v := debug.SetGCPercent(-1); debug.SetGCPercent(v); return v }
	a := lowGC(50)
	if g := get(); g != 50 {
		t.Fatalf("GOGC %d, want 50", g)
	}
	b := lowGC(25)
	if g := get(); g != 25 {
		t.Fatalf("nested: GOGC %d, want 25", g)
	}
	c := lowGC(50)
	if g := get(); g != 25 {
		t.Fatalf("a higher nested use raised GOGC to %d", g)
	}
	c()
	b()
	a()
	if g := get(); g != 100 {
		t.Fatalf("GOGC %d after the last use, want 100", g)
	}
}

// waitFrozen waits for the workspace's linker to be frozen (after its snapshot is written).
func waitFrozen(t *testing.T, st *wsState) {
	t.Helper()
	for range 500 {
		st.mu.Lock()
		frozen := false
		if st.linker != nil {
			frozen, _ = st.linker.Frozen()
		}
		st.mu.Unlock()
		if frozen {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the linker was never frozen")
}

// lowMemory lowers the soft limit while any use runs, keeps the lowest asked for, never raises
// one already lower, and restores the setting after the last.
func TestLowMemory(t *testing.T) {
	old := debug.SetMemoryLimit(1 << 30)
	defer debug.SetMemoryLimit(old)
	cur := func() int64 { return debug.SetMemoryLimit(-1) }
	a := lowMemory(512 << 20)
	if cur() != 512<<20 {
		t.Fatalf("limit %d", cur())
	}
	b := lowMemory(256 << 20)
	c := lowMemory(400 << 20)
	if cur() != 256<<20 {
		t.Fatalf("nested: limit %d", cur())
	}
	c()
	b()
	if cur() != 256<<20 {
		t.Fatalf("limit %d while the first still runs", cur())
	}
	a()
	if cur() != 1<<30 {
		t.Fatalf("not restored: %d", cur())
	}
	debug.SetMemoryLimit(100 << 20)
	lowMemory(512 << 20)()
	if cur() != 100<<20 {
		t.Fatalf("a lower limit was raised: %d", cur())
	}
	lowMemory(0)()
}

// A freeze lets the linker's heap tables go: a collection follows at once, not freeDelay after
// the last write (the heap goal the tables set let jkd's anon reach 241 MiB meanwhile on jk's
// Java tree).
func TestFreezeCollectsAtOnce(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &fakeSource{root: root})
	defer s.Close()
	var collected atomic.Int32
	s.freeMu.Lock()
	s.collect = func() { collected.Add(1) }
	s.freeMu.Unlock()
	mustGraph(t, s, root)
	waitFrozen(t, wsOf(s, root))
	frozen := time.Now()
	for collected.Load() == 0 && time.Since(frozen) < freeDelay/2 {
		time.Sleep(5 * time.Millisecond)
	}
	if collected.Load() == 0 {
		t.Fatalf("no collection within %v of the freeze", freeDelay/2)
	}
}
