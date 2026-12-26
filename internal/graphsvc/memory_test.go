package graphsvc

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// loadedSet is n workspaces indexed by s and on disk, their roots in order.
func loadedSet(t *testing.T, s *Service, n int) []string {
	t.Helper()
	roots := make([]string, n)
	for i := range roots {
		roots[i] = t.TempDir()
		writeTree(t, roots[i], deltaTree(10+i))
		mustGraph(t, s, roots[i])
		waitOnDisk(t, s, roots[i])
	}
	return roots
}

func loadedNow(s *Service, root string) bool {
	st := wsOf(s, root)
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.isLoaded()
}

// fixedTallies makes every workspace's tally the MiB sizes says (by root), 0 for the others.
func fixedTallies(s *Service, sizes map[string]int64) {
	h := func(st *wsState) Tally { return Tally{Heap: sizes[st.root] << 20} }
	s.tallyHook.Store(&h)
}

// makeRoom unloads the least recently used others until the asked-about one fits the budget (or
// the count), never one that is busy, working, in use or not on disk; one that alone passes the
// budget still loads.
func TestMakeRoom(t *testing.T) {
	cases := []struct {
		name     string
		budget   int64 // MiB
		max      int
		sizes    []int64 // MiB of workspaces 0..n-1, used in that order (0 least recently); the last is asked about
		hold     string  // what keeps workspace 0 from being unloaded: busy, working, inUse, unwritten
		unloaded []int
		over     bool // the asked-about one does not fit alone
	}{
		{name: "fits: nothing unloaded", budget: 100, sizes: []int64{10, 10, 10, 10}},
		{name: "exactly the budget fits", budget: 40, sizes: []int64{10, 10, 10, 10}},
		{name: "over: the least recently used out", budget: 35, sizes: []int64{10, 10, 10, 10}, unloaded: []int{0}},
		{name: "over by more: as many as it takes, oldest first", budget: 25, sizes: []int64{10, 10, 10, 10}, unloaded: []int{0, 1}},
		{name: "a big old one out frees room for the rest", budget: 50, sizes: []int64{40, 10, 10, 10}, unloaded: []int{0}},
		{name: "alone over the budget: every other out, it loads", budget: 30, sizes: []int64{10, 10, 40}, unloaded: []int{0, 1}, over: true},
		{name: "busy is skipped", budget: 35, sizes: []int64{10, 10, 10, 10}, hold: "busy", unloaded: []int{1}},
		{name: "working is skipped", budget: 35, sizes: []int64{10, 10, 10, 10}, hold: "working", unloaded: []int{1}},
		{name: "in use is skipped", budget: 35, sizes: []int64{10, 10, 10, 10}, hold: "inUse", unloaded: []int{1}},
		{name: "not on disk is skipped", budget: 35, sizes: []int64{10, 10, 10, 10}, hold: "unwritten", unloaded: []int{1}},
		{name: "count: fewer than max others", max: 2, sizes: []int64{1, 1, 1, 1}, unloaded: []int{0, 1}},
		{name: "count and budget: the stricter", budget: 25, max: 3, sizes: []int64{10, 10, 10, 10}, unloaded: []int{0, 1}},
		{name: "no budget, no count: nothing", sizes: []int64{100, 100, 100, 100}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, LinkerIdle: -1, SweepEvery: -1, QuietDrop: -1}, &multiSource{})
			defer s.Close()
			roots := loadedSet(t, s, len(c.sizes))
			sizes := map[string]int64{}
			base := time.Now().Add(-time.Hour)
			for i, r := range roots {
				sizes[r] = c.sizes[i]
				st := wsOf(s, r)
				st.mu.Lock()
				st.touched = base.Add(time.Duration(i) * time.Minute)
				st.mu.Unlock()
			}
			fixedTallies(s, sizes)
			for _, r := range roots { // their last tallies, which a busy one is counted at
				st := wsOf(s, r)
				st.mu.Lock()
				st.measure()
				st.mu.Unlock()
			}
			s.cfg.MemoryBudget, s.cfg.MaxLoaded = c.budget<<20, c.max
			keep := wsOf(s, roots[len(roots)-1])
			first := wsOf(s, roots[0])
			first.mu.Lock()
			switch c.hold {
			case "working":
				first.working = true
			case "inUse":
				first.inUse++
			case "unwritten":
				first.gen++
			}
			busy := c.hold == "busy"
			if !busy {
				first.mu.Unlock()
			}
			s.makeRoom(keep)
			if busy {
				first.mu.Unlock()
			} else {
				first.mu.Lock()
				first.working, first.inUse = false, 0
				if c.hold == "unwritten" {
					first.gen--
				}
				first.mu.Unlock()
			}
			var got []int
			for i, r := range roots {
				if !loadedNow(s, r) {
					got = append(got, i)
				}
			}
			if !slices.Equal(got, c.unloaded) {
				t.Errorf("unloaded %v, want %v", got, c.unloaded)
			}
			if keep.overSaid.Load() != c.over {
				t.Errorf("said over the budget: %v, want %v", keep.overSaid.Load(), c.over)
			}
		})
	}
}

// The count modes: no count keeps every graph; N keeps at most N (TestMaxLoaded); PerRequest
// keeps none between requests, and never unloads one a pass or another request still uses.
func TestCountModes(t *testing.T) {
	ctx := context.Background()
	t.Run("no count: every graph stays", func(t *testing.T) {
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &multiSource{})
		defer s.Close()
		roots := loadedSet(t, s, 4)
		for _, r := range roots {
			if !loadedNow(s, r) {
				t.Errorf("%s unloaded with no count and no budget", filepath.Base(r))
			}
		}
	})
	t.Run("per request: nothing stays between requests", func(t *testing.T) {
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MaxLoaded: PerRequest}, &multiSource{})
		defer s.Close()
		root := t.TempDir()
		writeTree(t, root, deltaTree(12))
		for i := range 3 {
			if _, err := s.Answer(ctx, root); err != nil {
				t.Fatal(err)
			}
			waitState(t, wsOf(s, root), "unloaded after the answer", func() bool { return !loadedNow(s, root) })
			if n := s.InMemory(); n != 0 {
				t.Fatalf("request %d: %d graphs in memory between requests", i, n)
			}
			writeFile(t, root, "f0.go", fmt.Sprintf("package m\n\nfunc Edit%d() {}\n", i))
		}
		if st := wsOf(s, root); st.loads < 2 {
			t.Errorf("loaded %d times over three requests, want each after the first from disk", st.loads)
		}
	})
	t.Run("per request: a pass in flight keeps it, then it goes", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		gate := make(chan struct{})
		src := &fakeSource{root: root, exact: true, gate: gate}
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MaxLoaded: PerRequest, AnswerWait: -1}, src)
		defer s.Close()
		if _, err := s.Answer(ctx, root); err != nil { // answered while the pass waits at the gate
			t.Fatal(err)
		}
		st := wsOf(s, root)
		st.mu.Lock()
		working, loaded := st.working, st.isLoaded()
		st.mu.Unlock()
		if !working || !loaded {
			t.Fatalf("after the answer with its pass running: working %v, loaded %v; want both", working, loaded)
		}
		// Another request ends meanwhile: still not torn down under the pass.
		if _, err := s.Graph(ctx, root); err != nil {
			t.Fatal(err)
		}
		if !loadedNow(s, root) {
			t.Fatal("unloaded under a running pass")
		}
		close(gate)
		waitState(t, st, "unloaded once the pass landed and was written", func() bool { return !loadedNow(s, root) })
		v, err := s.Answer(ctx, root)
		if err != nil || v.Tier != "exact" {
			t.Fatalf("after the reload: tier %q, err %v; want the pass's exact facts from disk", v.Tier, err)
		}
	})
	t.Run("per request: a request in flight keeps it", func(t *testing.T) {
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MaxLoaded: PerRequest}, &multiSource{})
		defer s.Close()
		root := t.TempDir()
		writeTree(t, root, deltaTree(12))
		mustGraph(t, s, root)
		waitState(t, wsOf(s, root), "unloaded", func() bool { return !loadedNow(s, root) })
		st, release, err := s.refresh(ctx, root, nil) // a request that has not returned
		if err != nil {
			t.Fatal(err)
		}
		mustGraph(t, s, root) // another one comes and goes
		waitOnDisk(t, s, root)
		if !loadedNow(s, root) {
			t.Fatal("unloaded while a request still used it")
		}
		release()
		if loadedNow(s, root) {
			t.Fatal("still loaded after the last request")
		}
		_ = st
	})
}

// A graph's TTL starts again at every use: a question (Answer, Graph, Settled), a refresh after a
// build that updated the graph, an exact pass that landed. A refresh that changed nothing and a
// status are not uses.
func TestTTLResets(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		use   func(t *testing.T, s *Service, root string, src *fakeSource)
		reset bool
		plain bool // no exact tier: no pass lands after the use and starts the TTL again itself
	}{
		{"Answer", func(t *testing.T, s *Service, root string, _ *fakeSource) {
			if _, err := s.Answer(ctx, root); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"Graph", func(t *testing.T, s *Service, root string, _ *fakeSource) { mustGraph(t, s, root) }, true, false},
		{"Settled", func(t *testing.T, s *Service, root string, _ *fakeSource) {
			if _, err := s.Settled(ctx, root); err != nil {
				t.Fatal(err)
			}
		}, true, false},
		{"Background that updated the graph", func(t *testing.T, s *Service, root string, _ *fakeSource) {
			writeFile(t, root, "b.go", "package m\n\nfunc Sun() {}\n")
			if _, ran, err := s.Background(ctx, root); err != nil || !ran {
				t.Fatalf("ran %v, err %v", ran, err)
			}
		}, true, true},
		{"Background that changed nothing", func(t *testing.T, s *Service, root string, _ *fakeSource) {
			if _, ran, err := s.Background(ctx, root); err != nil || !ran {
				t.Fatalf("ran %v, err %v", ran, err)
			}
		}, false, true},
		{"an exact pass that landed", func(t *testing.T, s *Service, root string, _ *fakeSource) {
			st := wsOf(s, root)
			st.mu.Lock()
			for _, m := range st.members {
				m.Pending = true
			}
			st.kick()
			idle := st.idle
			st.mu.Unlock()
			<-idle
		}, true, false},
		{"Status", func(t *testing.T, s *Service, root string, _ *fakeSource) { mustStatus(t, s, root) }, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, fixture)
			src := &fakeSource{root: root, exact: !c.plain}
			s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
			defer s.Close()
			if _, err := s.Settled(ctx, root); err != nil {
				t.Fatal(err)
			}
			waitOnDisk(t, s, root)
			st := wsOf(s, root)
			old := time.Now().Add(-time.Hour)
			st.mu.Lock()
			st.touched = old
			st.mu.Unlock()
			c.use(t, s, root, src)
			waitOnDisk(t, s, root)
			st.mu.Lock()
			reset := st.touched.After(old)
			st.mu.Unlock()
			if reset != c.reset {
				t.Errorf("TTL started again: %v, want %v", reset, c.reset)
			}
			// The janitor's rule: unused for the TTL since then, unloaded; else kept.
			s.unloadIdle(time.Now(), 30*time.Minute)
			if loadedNow(s, root) != c.reset {
				t.Errorf("after a TTL of 30 min: loaded %v, want %v", loadedNow(s, root), c.reset)
			}
		})
	}
}

// Heavy work takes turns under the budget: alone it starts at once; beside running work it starts
// when the tallies and every expected burst fit; else it waits, a question's work first, then in
// order of arrival, the head never overtaken; a wait given up leaves the queue. A refresh whose own
// workspace has a pass running never waits, since the pass may wait for the lock it holds: it goes
// past the budget and past the queue, and so does one that waited before that pass started. One
// beside another workspace's work waits.
func TestHeavyTurns(t *testing.T) {
	type step struct {
		op     string // "start <name> <MiB> [asked]", "end <name>", "cancel <name>"; <ws>:pass is ws's exact pass
		admits []string
	}
	cases := []struct {
		name   string
		budget int64 // MiB; 0: none
		steps  []step
	}{
		{"alone, even over the budget", 100, []step{{"start a 500", []string{"a"}}}},
		{"no budget: never waits", 0, []step{{"start a 500", []string{"a"}}, {"start b 500", []string{"b"}}}},
		{"fits beside the running", 100, []step{{"start a 40", []string{"a"}}, {"start b 60", []string{"b"}}}},
		{"over: waits for the end", 100, []step{{"start a 60", []string{"a"}}, {"start b 60", nil}, {"end a", []string{"b"}}}},
		{"a question first", 100, []step{{"start a 60", []string{"a"}}, {"start b 60", nil}, {"start c 60 asked", nil}, {"end a", []string{"c"}},
			{"end c", []string{"b"}}}},
		{"in order of arrival, the head not overtaken", 100, []step{{"start a 60", []string{"a"}}, {"start b 60", nil}, {"start c 10", nil},
			{"end a", []string{"b", "c"}}}},
		{"a wait given up leaves the queue", 100, []step{{"start a 60", []string{"a"}}, {"start b 60", nil}, {"start c 60", nil},
			{"cancel b", nil}, {"end a", []string{"c"}}}},
		{"beside its own pass", 100, []step{{"start a:pass 60", []string{"a:pass"}}, {"start b 60", nil}, {"start a 60", []string{"a"}},
			{"end a", nil}, {"end a:pass", []string{"b"}}}},
		{"its own pass starts while it waits", 100, []step{{"start b:pass 60", []string{"b:pass"}}, {"start a:pass 60", nil}, {"start c 60", nil}, {"start a 60", nil},
			{"end b:pass", []string{"a", "a:pass"}}, {"end a:pass", nil}, {"end a", []string{"c"}}}},
		{"beside another's pass", 100, []step{{"start b:pass 60", []string{"b:pass"}}, {"start a 60", nil}, {"end b:pass", []string{"a"}}}},
		{"a pass beside its own refresh waits", 100, []step{{"start a 60", []string{"a"}}, {"start a:pass 60", nil}, {"end a", []string{"a:pass"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MemoryBudget: c.budget << 20}, &multiSource{})
			defer s.Close()
			type work struct {
				st      *wsState
				kind    string
				started chan func()
				cancel  context.CancelFunc
				end     func()
			}
			works := map[string]*work{}
			states := map[string]*wsState{}
			// The gate admits under its lock as work arrives, ends or leaves, so what it holds
			// is the answer at once; a ticket admitted is waited for on its goroutine (hungAfter).
			// With no budget there is no gate: every turn returns at once, admitted.
			gated := func(st *wsState, kind string) (queued, running bool) {
				if c.budget == 0 {
					return false, true
				}
				s.heavy.mu.Lock()
				defer s.heavy.mu.Unlock()
				is := func(k *heavyTicket) bool { return k.st == st && k.kind == kind }
				return slices.ContainsFunc(s.heavy.queue, is), slices.ContainsFunc(s.heavy.running, is)
			}
			waitGate := func(what string, cond func() bool) {
				t.Helper()
				for deadline := time.Now().Add(hungAfter); !cond(); time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("%s: not after %v, hung%s", what, hungAfter, loadNote())
					}
				}
			}
			admitted := func() []string {
				var out []string
				for name, w := range works {
					if w.end != nil {
						continue
					}
					if _, running := gated(w.st, w.kind); !running {
						continue
					}
					select {
					case end := <-w.started:
						w.end = end
						out = append(out, name)
					case <-time.After(hungAfter):
						t.Fatalf("%s admitted, its turn not returned after %v: hung%s", name, hungAfter, loadNote())
					}
				}
				slices.Sort(out)
				return out
			}
			for _, sp := range c.steps {
				f := strings.Fields(sp.op)
				switch f[0] {
				case "start":
					var mib int64
					fmt.Sscan(f[2], &mib)
					ws, pass, _ := strings.Cut(f[1], ":")
					kind := heavyRefresh
					if pass != "" {
						kind = heavyExact + "."
					}
					st := states[ws]
					if st == nil {
						st = newState(s, "/w/"+ws)
						states[ws] = st
					}
					s.heavy.mu.Lock()
					if s.heavy.bursts == nil {
						s.heavy.bursts = map[burstKey]int64{}
					}
					s.heavy.bursts[burstKey{st, kind}] = mib << 20
					s.heavy.mu.Unlock()
					ctx, cancel := context.WithCancel(context.Background())
					w := &work{st: st, kind: kind, started: make(chan func(), 1), cancel: cancel}
					works[f[1]] = w
					asked := len(f) > 3 && f[3] == "asked"
					go func() {
						end, _, err := s.turn(ctx, st, kind, 0, asked)
						if err == nil {
							w.started <- end
						}
					}()
					// Arrival order: the next one starts once this one is in the gate.
					waitGate(sp.op, func() bool { q, r := gated(st, kind); return q || r })
				case "end":
					works[f[1]].end()
				case "cancel":
					w := works[f[1]]
					w.cancel()
					waitGate(sp.op, func() bool { q, r := gated(w.st, w.kind); return !q && !r })
				}
				if got := admitted(); !slices.Equal(got, sp.admits) {
					t.Fatalf("after %q: started %v, want %v", sp.op, got, sp.admits)
				}
			}
		})
	}
}

// A question's bulk refresh waits for its turn while another workspace's heavy work holds the
// budget: Work lists it as waiting, Memory marks it, and the view says how long it waited.
func TestRefreshWaitsForItsTurn(t *testing.T) {
	ctx := context.Background()
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MemoryBudget: 64 << 20}, &multiSource{})
	defer s.Close()
	busy := newState(s, "/elsewhere")
	s.heavy.mu.Lock()
	s.heavy.bursts = map[burstKey]int64{{busy, heavyRefresh}: 60 << 20}
	s.heavy.mu.Unlock()
	end, _, err := s.turn(ctx, busy, heavyRefresh, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeTree(t, root, deltaTree(bulkRead+10)) // a first index of more than bulkRead files
	type res struct {
		v   View
		err error
	}
	done := make(chan res, 1)
	go func() {
		v, err := s.Answer(ctx, root)
		done <- res{v, err}
	}()
	deadline := time.Now().Add(hungAfter)
	for {
		ws := s.Work()
		if i := slices.IndexFunc(ws, func(w Work) bool { return w.Root == filepath.Clean(root) }); i >= 0 && ws[i].Waiting && ws[i].Refreshing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the refresh is not listed as waiting after %v%s: %+v", hungAfter, loadNote(), s.Work())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if m := s.Memory(); !slices.ContainsFunc(m.Graphs, func(g GraphMemory) bool { return g.Root == filepath.Clean(root) && g.Waiting }) {
		t.Errorf("Memory does not mark it waiting: %+v", m)
	}
	time.Sleep(150 * time.Millisecond)
	end()
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.v.MemoryWait < 150*time.Millisecond {
		t.Errorf("the view says it waited %v, want at least 150ms", r.v.MemoryWait)
	}
	// Alone, it never waits.
	writeFile(t, root, "f0.go", "package m\n\nfunc Again() {}\n")
	for i := range bulkRead {
		writeFile(t, root, fmt.Sprintf("f%d.go", i), fmt.Sprintf("package m\n\nfunc Again%d() {}\n", i))
	}
	v, err := s.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if v.MemoryWait != 0 {
		t.Errorf("alone, the bulk refresh waited %v", v.MemoryWait)
	}
}

// A bulk refresh of a workspace whose exact pass runs, the two over the budget together, does not
// wait for its turn: it holds the workspace's lock, which the pass takes to take in its fragments
// while its own turn runs. Both end, and the workspace answers. (Each waited for the other for
// good, with every question about the workspace.)
func TestBulkRefreshBesideItsOwnPass(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeTree(t, root, deltaTree(bulkRead+10))
	gate := make(chan struct{})
	src := &fakeSource{root: root, exact: true, typed: true, gate: gate}
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, MemoryBudget: 64 << 20, AnswerWait: time.Millisecond}, src)
	defer s.Close() // ends a refresh that waits for its turn
	if _, err := s.Answer(ctx, root); err != nil {
		t.Fatal(err)
	}
	src.waitCalls(t, "the exact pass", func(calls []protocol.ExtractParams) bool { return len(calls) > 0 }) // the pass runs, its turn (defaultExactBurst) all of the budget
	for i := range bulkRead {
		writeFile(t, root, fmt.Sprintf("p%d/f%04d.go", i%7, i), fmt.Sprintf("package p%d\n\nfunc Again%d() {}\n", i%7, i))
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Answer(ctx, root)
		done <- err
	}()
	end := func(what string) {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(quick):
			t.Fatalf("%s has not ended after %v%s: %+v", what, quick, loadNote(), s.Work())
		}
	}
	// The pass goes on once the refresh holds the workspace's lock and waits; one that does not
	// wait has ended.
	st := wsOf(s, root)
	for deadline := time.Now().Add(quick); len(done) == 0 && !s.heavy.waiting(st) && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	close(gate)
	end("the refresh")
	go func() {
		_, err := s.Settled(ctx, root)
		done <- err
	}()
	end("the pass")
}

// The tally follows what a workspace holds: something while loaded, nothing once unloaded, and
// the reload is expected at what it held.
func TestTallyFollowsTheGraph(t *testing.T) {
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &multiSource{})
	defer s.Close()
	roots := loadedSet(t, s, 1)
	st := wsOf(s, roots[0])
	st.mu.Lock()
	held := st.measure()
	st.mu.Unlock()
	if held.Heap <= 0 {
		t.Fatalf("a loaded graph tallies %+v", held)
	}
	// What it holds moves on its own (the written snapshot mapped in place of the heap graph,
	// its pages let go): each check compares figures taken together.
	m := s.Memory()
	if len(m.Graphs) != 1 || m.Held <= 0 || m.Held != m.Graphs[0].Tally.Bytes() || m.Graphs[0].Loads != 0 {
		t.Errorf("Memory: %+v, want the one graph's tally, never loaded from disk", m)
	}
	st.mu.Lock()
	before := st.measure()
	st.unload("test")
	st.mu.Unlock()
	if st.held().Bytes() != 0 || st.lastTally.Load() != before.Bytes() {
		t.Errorf("after the unload: held %+v, last %d; want 0 and %d", st.held(), st.lastTally.Load(), before.Bytes())
	}
	if m := s.Memory(); len(m.Graphs) != 0 || m.Held != 0 {
		t.Errorf("Memory after the unload: %+v", m)
	}
	mustGraph(t, s, roots[0])
	if st.loads != 1 {
		t.Errorf("loads %d after one reload", st.loads)
	}
}

// Memory reports a workspace whose lock a refresh or pass holds by what it last knew: its tally,
// when it was last used and how often it was loaded, not as never used.
func TestMemoryOfABusyWorkspace(t *testing.T) {
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, &multiSource{})
	defer s.Close()
	roots := loadedSet(t, s, 1)
	st := wsOf(s, roots[0])
	for _, busy := range []bool{false, true} {
		st.mu.Lock()
		st.measure()
		st.loads = 3
		st.loadCount.Store(3)
		st.touch()
		used := st.touched
		if !busy {
			st.mu.Unlock()
		}
		m := s.Memory()
		if busy {
			st.mu.Unlock()
		}
		if len(m.Graphs) != 1 {
			t.Fatalf("busy %v: %d graphs reported", busy, len(m.Graphs))
		}
		if g := m.Graphs[0]; g.Bytes() <= 0 || !g.Used.Equal(used) || g.Loads != 3 {
			t.Errorf("busy %v: %+v, want its tally, used at %v, loaded 3 times", busy, g, used)
		}
	}
}
