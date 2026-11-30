package graphsvc

import (
	"context"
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
		s.JobFinished(root)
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
		s.JobFinished(root + "/sub")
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
		s.JobFinished(root)
		s.JobFinished(root)
	})
}
