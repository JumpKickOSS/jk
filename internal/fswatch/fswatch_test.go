package fswatch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The poller sees an edit, a new file and a removal, and ignores the output tree, a writer's
// staging temp, a file jk wrote itself (Own), dot directories and the directories it was told to
// skip.
func TestPoller(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/a.go", "a")
	write(t, dir+"/gone.go", "g")
	w := NewPoller(dir, 5*time.Millisecond, "web")
	w.Own = func(p string) bool { return filepath.Base(p) == "jk-lock.toml" }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	write(t, dir+"/target/x.bin", "x")
	write(t, dir+"/jk-lock.toml", "x")
	write(t, dir+"/.put-w-1-a-1.tmp", "x")
	write(t, dir+"/.idea/w.xml", "x")
	write(t, dir+"/web/src/main.ts", "x")
	write(t, dir+"/b.go~", "x")
	write(t, dir+"/b.go", "b")
	if err := os.Remove(dir + "/gone.go"); err != nil {
		t.Fatal(err)
	}
	got, err := w.Wait(ctx)
	if err != nil || !slices.Equal(got, []string{"b.go", "gone.go"}) {
		t.Fatalf("%q %v", got, err)
	}
}

// An adaptive poller stays within its bounds.
func TestAdaptiveInterval(t *testing.T) {
	w := &Poller{}
	for _, tc := range []struct{ cost, want time.Duration }{
		{0, MinInterval}, {time.Millisecond, MinInterval}, {10 * time.Millisecond, 500 * time.Millisecond}, {time.Second, MaxInterval},
	} {
		w.cost = tc.cost
		if got := w.interval(); got != tc.want {
			t.Errorf("cost %s: %s, want %s", tc.cost, got, tc.want)
		}
	}
}

type chanWatcher chan []string

func (c chanWatcher) Wait(ctx context.Context) ([]string, error) {
	select {
	case v := <-c:
		return v, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Settle gathers a burst until it goes quiet, and a burst that never does at most.
func TestSettle(t *testing.T) {
	c := make(chanWatcher)
	go func() { c <- []string{"b"}; c <- []string{"a", "b"} }()
	got, err := Settle(context.Background(), c, []string{"c"}, 50*time.Millisecond, 0)
	if err != nil || !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("%q %v", got, err)
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case c <- []string{"x"}:
				time.Sleep(5 * time.Millisecond)
			case <-stop:
				return
			}
		}
	}()
	t0 := time.Now()
	if _, err := Settle(context.Background(), c, nil, 50*time.Millisecond, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("an endless burst settled after %s", d)
	}
	if got := Describe([]string{"a", "b", "c"}); got != "a and 2 more" {
		t.Fatal(got)
	}
}

// A file Own does not claim wakes the poller: a person's edit of the lock is a change.
func TestPollerOwnClaimsOnlyJksWrites(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/jk-lock.toml", "form = 1\n")
	w := NewPoller(dir, 5*time.Millisecond)
	mine := "form = 1\n# jk's\n"
	w.Own = func(p string) bool { b, _ := os.ReadFile(p); return string(b) == mine }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	write(t, dir+"/jk-lock.toml", mine)
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	if got, err := w.Wait(short); err == nil {
		t.Fatalf("jk's own write woke the poller: %v", got)
	}
	stop()
	write(t, dir+"/jk-lock.toml", "form = 1\n# a person's edit, longer\n")
	got, err := w.Wait(ctx)
	if err != nil || !slices.Equal(got, []string{"jk-lock.toml"}) {
		t.Fatalf("a person's edit: %v, %v", got, err)
	}
}
