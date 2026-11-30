package graphsvc

import (
	"context"
	"strings"
	"testing"
	"time"
)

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
		time.Sleep(50 * time.Millisecond)
		if n := src.callCount(); n != 0 || !pending(st) {
			t.Fatalf("%d exact calls while a job runs (pending %v)", n, pending(st))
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
		s.JobStarted(root)
		time.Sleep(50 * time.Millisecond)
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
