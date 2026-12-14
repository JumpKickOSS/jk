package graphsvc

import (
	"context"
	"errors"
	"testing"
	"time"
)

// How long a question waits for the exact tier (JK-7Y9NK). Each case gives Answer an hour's
// bound and fails only when it took far longer than any load explains: what it proves is whether
// it waited for the pass, not a wall time.
func TestAnswerWait(t *testing.T) {
	const bound = time.Hour
	const quick = 30 * time.Second // far under the bound, far over any honest answer
	ctx := context.Background()
	open := func(t *testing.T, src *fakeSource) *Service {
		s := New(Config{StateDir: t.TempDir(), AnswerWait: bound}, src)
		t.Cleanup(func() { s.Close() })
		return s
	}
	answer := func(t *testing.T, s *Service, root string) (View, time.Duration) {
		t.Helper()
		start := time.Now()
		v, err := s.Answer(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return v, time.Since(start)
	}

	t.Run("no pass in flight: a warm graph pays nothing", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true}
		s := open(t, src)
		if _, err := s.Settled(ctx, root); err != nil {
			t.Fatal(err)
		}
		calls := src.callCount()
		// A held pass would block the answer for the hour, were one started.
		gate := make(chan struct{})
		defer close(gate)
		src.set(func(f *fakeSource) { f.gate = gate })
		v, wall := answer(t, s, root)
		if wall > quick || v.Tier != "exact" || src.callCount() != calls {
			t.Errorf("answer on a settled graph: %v, tier %q, %d calls (was %d)", wall, v.Tier, src.callCount(), calls)
		}
	})

	t.Run("a first pass with nothing to estimate from is waited for", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		gate := make(chan struct{})
		src := &fakeSource{root: root, exact: true, gate: gate}
		s := open(t, src)
		go func() { // the pass lands once the question waits for it
			for src.callCount() == 0 {
				time.Sleep(time.Millisecond)
			}
			close(gate)
		}()
		v, _ := answer(t, s, root)
		if v.Tier != "exact" || !v.Exact || len(v.Passes) != 0 {
			t.Errorf("the first answer is not the pass's: tier %q passes %+v note %q", v.Tier, v.Passes, v.Note)
		}
	})

	t.Run("the wait counts from when the question was asked", func(t *testing.T) {
		// A first index that took the whole bound (jk's own tree on a loaded 4-core runner: 5 to
		// 27 s) leaves no wait for a pass that only started once it ended.
		root := t.TempDir()
		writeTree(t, root, fixture)
		gate := make(chan struct{})
		defer close(gate)
		src := &fakeSource{root: root, exact: true, gate: gate}
		s := open(t, src)
		start := time.Now()
		v, err := s.Answer(WithAsked(ctx, start.Add(-bound)), root)
		wall := time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if wall > quick || len(v.Passes) != 1 || !v.Passes[0].First || v.Tier == "exact" {
			t.Errorf("answer past the question's deadline: %v, tier %q, passes %+v", wall, v.Tier, v.Passes)
		}
	})

	t.Run("a pass that fails answers at once with the reason", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true, fail: errors.New("toolchain k is not bound to an install")}
		s := open(t, src)
		v, wall := answer(t, s, root)
		if wall > quick || v.Failed["."] == "" {
			t.Errorf("answer on a failing pass: %v, failed %v, note %q", wall, v.Failed, v.Note)
		}
	})

	t.Run("a pass expected to take longer than the bound is not waited for", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true}
		s := open(t, src)
		if _, err := s.Settled(ctx, root); err != nil {
			t.Fatal(err)
		}
		st := wsOf(s, root)
		st.mu.Lock()
		st.members["."].LaterWall = 2 * bound
		st.passes["."] = 1
		st.mu.Unlock()
		gate := make(chan struct{})
		defer close(gate)
		src.set(func(f *fakeSource) { f.gate = gate })
		writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Slow() {}\n")
		v, wall := answer(t, s, root)
		if wall > quick || len(v.Passes) != 1 || v.AskAgain == 0 {
			t.Errorf("answer beside a slow pass: %v, passes %+v, note %q", wall, v.Passes, v.Note)
		}
	})
}
