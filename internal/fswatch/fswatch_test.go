package fswatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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
// staging temp, a file jk wrote itself (Own) and dot directories.
func TestPoller(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/a.go", "a")
	write(t, dir+"/gone.go", "g")
	w := NewPoller(dir, 5*time.Millisecond)
	w.Own = func(p string) bool { return filepath.Base(p) == "jk-lock.toml" }
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	write(t, dir+"/target/x.bin", "x")
	write(t, dir+"/jk-lock.toml", "x")
	write(t, dir+"/.put-w-1-a-1.tmp", "x")
	write(t, dir+"/.idea/w.xml", "x")
	write(t, dir+"/web/node_modules/x/main.ts", "x")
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

func (c chanWatcher) Changed() ([]string, error) {
	select {
	case v := <-c:
		return v, nil
	default:
		return nil, nil
	}
}

// Settle gathers a burst until it goes quiet, and a burst that never does at most.
func TestSettle(t *testing.T) {
	c := make(chanWatcher)
	go func() { c <- []string{"b"}; c <- []string{"a", "b"} }()
	time.Sleep(10 * time.Millisecond) // the burst is under way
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

// A burst of writes settles once with every file, whatever the poll interval: with one longer than
// the debounce, each look came too late and every burst counted as quiet.
func TestSettleGathersABurst(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/first.go", "x")
	w := NewPoller(dir, time.Hour)
	var want []string
	done := make(chan struct{})
	for i := range 20 {
		want = append(want, "f"+strconv.Itoa(100+i)+".go")
	}
	write(t, dir+"/"+want[0], "x")
	go func() {
		defer close(done)
		for _, f := range want[1:] {
			time.Sleep(10 * time.Millisecond)
			_ = os.WriteFile(dir+"/"+f, []byte("x"), 0o644)
		}
	}()
	first, err := w.Changed()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Settle(context.Background(), w, first, 400*time.Millisecond, 0)
	<-done
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("settled with %d of %d files (%v): %q", len(got), len(want), err, got)
	}
}

// brokenWatcher fails to look.
type brokenWatcher struct{ err error }

func (b brokenWatcher) Wait(context.Context) ([]string, error) { return nil, b.err }
func (b brokenWatcher) Changed() ([]string, error)             { return nil, b.err }

// A watcher that fails has not found the tree quiet.
func TestSettleSaysAWatchersError(t *testing.T) {
	broken := errors.New("the volume went away")
	if got, err := Settle(context.Background(), brokenWatcher{broken}, []string{"a"}, time.Millisecond, 0); !errors.Is(err, broken) {
		t.Fatalf("settled with %q, %v", got, err)
	}
}

// An output directory's name is skipped under the root and in a project's directory only: deeper it
// is a source directory like another.
func TestSourceDirectoriesNamedAsOutputs(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"app/project.x", "app/src/a.src", "lib/lib.proj"} {
		write(t, filepath.Join(dir, f), "x")
	}
	w := NewPoller(dir, time.Hour, "project.x", "*.proj")
	for _, f := range []string{"target/o", "build/o", "app/build/o", "app/dist/o", "lib/out/o", "app/src/node_modules/m/o"} {
		write(t, filepath.Join(dir, f), "x")
	}
	if got, err := w.Changed(); err != nil || len(got) > 0 {
		t.Fatalf("outputs woke the poller: %q, %v", got, err)
	}
	var want []string
	for _, d := range OutputDirs {
		want = append(want, "app/src/com/acme/"+d+"/Foo.src")
	}
	want = append(want, "internal/release/dist/x.src")
	for _, f := range want {
		write(t, filepath.Join(dir, f), "x")
	}
	slices.Sort(want)
	if got, err := w.Changed(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

// A change found as the wait's context ends is returned, not dropped with the baseline moved past it.
func TestWaitKeepsAChangeFoundAsItEnds(t *testing.T) {
	dir := t.TempDir()
	w := NewPoller(dir, time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	w.Own = func(string) bool { cancel(); return false } // the cancel comes during the scan
	write(t, dir+"/a.go", "a")
	if got, err := w.Wait(ctx); err != nil || !slices.Equal(got, []string{"a.go"}) {
		t.Fatalf("%q, %v", got, err)
	}
}
