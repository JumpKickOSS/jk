package graphsvc

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// startJob is s.JobStarted(dir), returned once its stop of running passes (asynchronous: a
// workspace's lock may be held) is done, so it cannot stop a pass started after it.
func startJob(t *testing.T, s *Service, dir string) {
	t.Helper()
	done := make(chan struct{})
	setHook := func(f func()) {
		s.busyMu.Lock()
		s.jobStopped = f
		s.busyMu.Unlock()
	}
	setHook(func() { close(done) })
	defer setHook(nil)
	s.JobStarted(dir)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("JobStarted's stop did not end")
	}
}

// The exact pass a background refresh starts yields to the workspace's builds: it waits for a job
// running there, a job that starts stops it (its member pending again) and it runs when the job
// ends; a pass a question asked for runs whatever jobs run.
func TestBackgroundPassYieldsToJobs(t *testing.T) {
	ctx := context.Background()
	newSvc := func(t *testing.T) (*Service, *fakeSource, string) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true}
		s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
		t.Cleanup(func() { s.Close() })
		mustActivate(t, s, root) // an agent's session started there: builds refresh its graph
		return s, src, root
	}
	pending := func(st *wsState) bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		for _, m := range st.members {
			if m.Pending {
				return true
			}
		}
		return false
	}
	waitIdle := func(t *testing.T, st *wsState) {
		t.Helper()
		st.mu.Lock()
		idle := st.idle
		st.mu.Unlock()
		select {
		case <-idle:
		case <-time.After(10 * time.Second):
			t.Fatal("the pass did not end")
		}
	}

	t.Run("a job runs: the pass waits for its end", func(t *testing.T) {
		s, src, root := newSvc(t)
		s.JobStarted(root)
		if _, ran, err := s.Background(ctx, root); err != nil || !ran {
			t.Fatalf("ran %v err %v", ran, err)
		}
		st := wsOf(s, root)
		// Background decides under the workspace's lock whether a pass starts: none did.
		st.mu.Lock()
		working := st.working
		st.mu.Unlock()
		if n := src.callCount(); n != 0 || working || !pending(st) {
			t.Fatalf("%d exact calls while a job runs (working %v, pending %v)", n, working, pending(st))
		}
		s.JobFinished(root, true)
		deadline := time.Now().Add(10 * time.Second)
		for pending(st) || src.callCount() == 0 {
			if time.Now().After(deadline) {
				t.Fatal("no pass after the job ended")
			}
			time.Sleep(10 * time.Millisecond)
		}
		waitIdle(t, st)
		if v, err := s.Answer(ctx, root); err != nil || v.Tier != "exact" {
			t.Fatalf("after the job: tier %q err %v", v.Tier, err)
		}
	})

	t.Run("a job starts: the running pass stops and runs again after it", func(t *testing.T) {
		s, src, root := newSvc(t)
		gate := make(chan struct{})
		src.set(func(f *fakeSource) { f.gate = gate })
		if _, _, err := s.Background(ctx, root); err != nil {
			t.Fatal(err)
		}
		st := wsOf(s, root)
		for src.callCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		s.JobStarted(root + "/sub") // a job in a directory of the workspace
		waitIdle(t, st)
		if !pending(st) {
			t.Fatal("the stopped pass's member is not pending")
		}
		close(gate)
		src.set(func(f *fakeSource) { f.gate = nil })
		s.JobFinished(root+"/sub", true)
		deadline := time.Now().Add(10 * time.Second)
		for pending(st) || src.callCount() < 2 {
			if time.Now().After(deadline) {
				t.Fatal("no pass after the job ended")
			}
			time.Sleep(10 * time.Millisecond)
		}
		waitIdle(t, st)
		if v, err := s.Answer(ctx, root); err != nil || v.Tier != "exact" {
			t.Fatalf("after the job: tier %q err %v", v.Tier, err)
		}
	})

	t.Run("a question's pass does not yield", func(t *testing.T) {
		s, src, root := newSvc(t)
		gate := make(chan struct{})
		src.set(func(f *fakeSource) { f.gate = gate })
		s.JobStarted(root)
		mustGraph(t, s, root) // a question: its pass starts though a job runs
		st := wsOf(s, root)
		for src.callCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		startJob(t, s, root)
		st.mu.Lock()
		working := st.working
		st.mu.Unlock()
		if !working {
			t.Fatal("a job stopped a question's pass")
		}
		close(gate)
		waitIdle(t, st)
		if src.callCount() != 1 || pending(st) {
			t.Errorf("%d calls, pending %v", src.callCount(), pending(st))
		}
		s.JobFinished(root, true)
		s.JobFinished(root, true)
	})
}

// A question asked as a passing build or test ends waits for the exact pass over what it compiled
// (Config.BuildWait), with no earlier pass to estimate from, and says it waited; after a failed
// job, or with no job, it answers within AnswerWait as before (JK-T2J6X: helm's first answer after
// jk test was syntactic, exact ~5 s later).
func TestAnswerAfterABuildWaitsForThePass(t *testing.T) {
	ctx := context.Background()
	for _, tt := range []struct {
		name   string
		job    bool
		passed bool
		exact  bool
	}{
		{"after a passing job", true, true, true},
		{"after a failed job", true, false, false},
		{"with no job", false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, fixture)
			gate := make(chan struct{})
			src := &fakeSource{root: root, exact: true, gate: gate}
			s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1, AnswerWait: 40 * time.Millisecond, BuildWait: 10 * time.Second}, src)
			t.Cleanup(func() { s.Close() })
			if tt.job {
				s.JobStarted(root)
				s.JobFinished(root, tt.passed)
			}
			// The tree indexed first (its pass then waits on the gate), so the question's own refresh
			// is a walk: on CI's Windows runner the first index outlasted the 300 ms below, the pass
			// landed before the question started waiting, and both cases failed.
			mustGraph(t, s, root)
			// The pass lands when the gate opens, after the question started waiting on it.
			release := time.AfterFunc(300*time.Millisecond, func() { close(gate) })
			defer release.Stop()
			start := time.Now()
			v, err := s.Answer(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			wall := time.Since(start)
			if (v.Tier == "exact") != tt.exact {
				t.Fatalf("tier %q after %v, want exact %v: %s", v.Tier, wall, tt.exact, v.Note)
			}
			if said := strings.Contains(v.Note, "waited ") && strings.Contains(v.Note, "for the type-checked pass over what the last build compiled"); said != tt.exact {
				t.Errorf("note %q", v.Note)
			}
			if !tt.exact && wall > 2*time.Second {
				t.Errorf("waited %v with no passing build", wall)
			}
			if tt.exact {
				// Once that pass landed, a later edit's pass is waited for only within AnswerWait.
				if _, err := s.Settled(ctx, root); err != nil {
					t.Fatal(err)
				}
				gate2 := make(chan struct{})
				defer close(gate2)
				src.set(func(f *fakeSource) { f.gate = gate2 })
				writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Later() {}\n")
				start = time.Now()
				v, err = s.Answer(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				if wall := time.Since(start); wall > 2*time.Second || v.Tier == "exact" {
					t.Errorf("after the build's pass landed, an edit's pass was waited for %v (tier %q)", wall, v.Tier)
				}
			}
		})
	}
}

// A background pass (no question asked) reads what the builds compiled: the pack's partial
// answer to a Background call (the Go pack's nested modules no build compiles) leaves the rest to
// the next question, which runs it; nothing runs in between (JK-6NK8C: sentry-go's nested
// modules compiled for 91 s of CPU after jk test had returned).
func TestBackgroundPassLeavesTheColdRestToAQuestion(t *testing.T) {
	for _, typed := range []bool{true, false} {
		t.Run(map[bool]string{true: "typed", false: "wire"}[typed], func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			writeTree(t, root, fixture)
			src := &fakeSource{root: root, exact: true, typed: typed, cold: []string{"b.go"}}
			state := t.TempDir()
			s := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
			t.Cleanup(func() { s.Close() })
			mustActivate(t, s, root)
			v, ran, err := s.Background(ctx, root)
			if err != nil || !ran {
				t.Fatalf("ran %v err %v", ran, err)
			}
			st := wsOf(s, root)
			deadline := time.Now().Add(10 * time.Second)
			for {
				st.mu.Lock()
				working, deferred := st.working, st.members["."].Deferred
				st.mu.Unlock()
				if !working && deferred {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the background pass did not defer its rest (working %v, deferred %v)", working, deferred)
				}
				time.Sleep(5 * time.Millisecond)
			}
			// The pass ended (not working): no call is in flight.
			src.mu.Lock()
			calls := slices.Clone(src.calls)
			src.mu.Unlock()
			for _, c := range calls {
				if !c.Background {
					t.Errorf("a background pass's call without Background: %+v", c)
				}
			}
			if len(calls) != 2 || !calls[0].Quick || calls[1].Quick {
				t.Errorf("%d calls before a question (want the quick one, then the full one)", len(calls))
			}
			st.mu.Lock()
			v = st.view()
			st.mu.Unlock()
			if fileTier(t, v.Graph, "a.go") != graph.Exact || fileTier(t, v.Graph, "b.go") != graph.Syntactic {
				t.Errorf("after the background pass: a.go %v, b.go %v", fileTier(t, v.Graph, "a.go"), fileTier(t, v.Graph, "b.go"))
			}
			if v.Tier != "mixed" || len(v.Passes) != 1 || !v.Passes[0].Deferred || !strings.Contains(v.Note, "waits for a question") {
				t.Errorf("after the background pass: tier %q passes %+v note %q", v.Tier, v.Passes, v.Note)
			}
			// A new daemon reads the deferral from the table: no exact tier claimed for the rest.
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
			t.Cleanup(func() { s.Close() })
			if stat, err := s.Status(ctx, root); err != nil || len(stat.Members) != 1 || !stat.Members[0].Pending || !stat.Members[0].Pass.Deferred {
				t.Errorf("a new daemon's status after the deferral: %+v err %v", stat.Members, err)
			}
			v, err = s.Settled(ctx, root) // a question
			if err != nil {
				t.Fatal(err)
			}
			if v.Tier != "exact" || fileTier(t, v.Graph, "b.go") != graph.Exact {
				t.Errorf("after the question: tier %q, b.go %v", v.Tier, fileTier(t, v.Graph, "b.go"))
			}
			src.mu.Lock()
			last := src.calls[len(src.calls)-1]
			src.mu.Unlock()
			if last.Background {
				t.Errorf("the question's pass asked as a background one: %+v", last)
			}
		})
	}
}

// Work lists the exact passes running or queued, for daemon/status: a background pass says it is
// one; a pass waiting for a job is queued; nothing is listed once they landed.
func TestWorkListsThePasses(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeTree(t, root, fixture)
	gate := make(chan struct{})
	src := &fakeSource{root: root, exact: true, gate: gate}
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
	t.Cleanup(func() { s.Close() })
	mustActivate(t, s, root)
	startJob(t, s, root)
	if _, _, err := s.Background(ctx, root); err != nil {
		t.Fatal(err)
	}
	// Work never waits for a workspace's lock: while something holds it (the stop of running
	// passes, a pass taking its files) it answers "refreshing", so the test reads again.
	work := func() []Work {
		w := s.Work()
		for i := 0; i < 2000 && len(w) == 1 && w[0].Refreshing; i++ {
			time.Sleep(5 * time.Millisecond)
			w = s.Work()
		}
		return w
	}
	if w := work(); len(w) != 1 || w[0].Running || !w[0].Background || w[0].Member != "." {
		t.Errorf("while a job runs: %+v, want the member's background pass queued", w)
	}
	s.JobFinished(root, true)
	for src.callCount() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	w := work()
	if len(w) != 1 || !w[0].Running || !w[0].Background || w[0].Started.IsZero() {
		t.Errorf("while it runs: %+v", w)
	}
	close(gate)
	if _, err := s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	if w := work(); len(w) != 0 {
		t.Errorf("after the passes landed: %+v", w)
	}
}
