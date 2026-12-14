package graphsvc

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A failed exact pass (a toolchain not found, a checker that died) is not the files' answer for
// good: with nothing changed, a question asks it again once a build passed in the workspace since
// the failure, or once failedRetry has gone by, and not before (JK-7Y9NK).
func TestFailedExactPassIsAskedAgain(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true}
	var offset atomic.Int64 // the clock is read by the service's background work too
	s := New(Config{StateDir: t.TempDir(), Now: func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }}, src)
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()
	settle := func() View {
		t.Helper()
		v, err := s.Settled(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	src.set(func(f *fakeSource) { f.fail = errors.New("toolchain k is not bound to an install") })
	if v := settle(); v.Exact || v.Failed["."] == "" {
		t.Fatalf("first pass: exact %v failed %v", v.Exact, v.Failed)
	} else if want := "tier syntactic: the type-checked pass failed (below), so edges are graded declared, inferred or ambiguous, never bound; " +
		"the exact pass of member . failed ("; !strings.HasPrefix(v.Note, want) || !strings.Contains(v.Note, "toolchain k is not bound to an install") {
		// Not "no type-checked pass has landed yet": nothing is on its way (JK-1X0FS).
		t.Fatalf("the note of a failed pass: %q", v.Note)
	}
	src.set(func(f *fakeSource) { f.fail = nil })
	calls := src.callCount()
	if v := settle(); v.Exact || src.callCount() != calls {
		t.Fatalf("a question straight after the failure ran the pass again (%d calls, was %d; exact %v)", src.callCount(), calls, v.Exact)
	}

	// A passing build since the failure: the next question asks again, and gets the facts.
	s.JobStarted(root)
	s.JobFinished(root, true)
	if v := settle(); !v.Exact || len(v.Failed) != 0 || src.callCount() != calls+1 {
		t.Fatalf("after a passing build: exact %v failed %v, %d calls (was %d)", v.Exact, v.Failed, src.callCount(), calls)
	}

	// A failure with no build after it is asked again once failedRetry has gone by.
	src.set(func(f *fakeSource) { f.fail = errors.New("the checker died") })
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w2\" }\n")
	if v := settle(); v.Failed["."] == "" {
		t.Fatalf("second failure not seen: %v", v.Failed)
	}
	src.set(func(f *fakeSource) { f.fail = nil })
	calls = src.callCount()
	offset.Store(int64(failedRetry + time.Second))
	if v := settle(); !v.Exact || len(v.Failed) != 0 || src.callCount() != calls+1 {
		t.Fatalf("after failedRetry: exact %v failed %v, %d calls (was %d)", v.Exact, v.Failed, src.callCount(), calls)
	}
}

func TestRetryFailed(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name           string
		failed, passed time.Time
		want           bool
	}{
		{"just failed, no build", now.Add(-time.Second), time.Time{}, false},
		{"just failed, a build before it", now.Add(-time.Second), now.Add(-time.Minute), false},
		{"a build passed since", now.Add(-time.Second), now.Add(-time.Millisecond), true},
		{"failed long ago", now.Add(-failedRetry), time.Time{}, true},
	} {
		if got := retryFailed(c.failed, c.passed, now); got != c.want {
			t.Errorf("%s: retryFailed = %v, want %v", c.name, got, c.want)
		}
	}
}
