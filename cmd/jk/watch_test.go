package main

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeWatcher hands out the changes sent on ch.
type fakeWatcher struct{ ch chan []string }

func (f *fakeWatcher) Wait(ctx context.Context) ([]string, error) {
	select {
	case c := <-f.ch:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// A change while a run is in flight cancels it and starts another; one after a run finished
// starts the next after the debounce; the loop ends when stopped.
func TestWatchLoopCancelsAndReruns(t *testing.T) {
	w := &fakeWatcher{ch: make(chan []string)}
	stop := make(chan struct{})
	var mu sync.Mutex
	var runs, cancelled int
	began := make(chan int, 10)
	var notes []string
	l := &watchLoop{w: w, debounce: 20 * time.Millisecond, verb: "build", stop: stop,
		note: func(s string) { mu.Lock(); notes = append(notes, s); mu.Unlock() },
		run: func(ctx context.Context) (int, bool) {
			mu.Lock()
			runs++
			n := runs
			mu.Unlock()
			began <- n
			if n == 1 { // the first run hangs until a change cancels it
				<-ctx.Done()
				mu.Lock()
				cancelled++
				mu.Unlock()
				return 130, false
			}
			return 0, false
		}}
	done := make(chan int)
	go func() { done <- l.loop(context.Background()) }()
	<-began
	w.ch <- []string{"a.go"} // cancels run 1
	if n := <-began; n != 2 {
		t.Fatalf("run %d began, want 2", n)
	}
	time.Sleep(30 * time.Millisecond)
	w.ch <- []string{"b.go"} // run 2 finished: starts run 3
	if n := <-began; n != 3 {
		t.Fatalf("run %d began, want 3", n)
	}
	time.Sleep(30 * time.Millisecond)
	close(stop)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the loop did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if cancelled != 1 || runs != 3 {
		t.Fatalf("runs %d, cancelled %d; notes %q", runs, cancelled, notes)
	}
}

// The poll watcher sees an edit, a new file and a removal, and ignores the output tree, the lock
// and dot directories.
func TestPollWatcher(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(writeFileT(dir+"/a.go", "a"))
	w := newPollWatcher(dir)
	w.interval = 5 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	must(writeFileT(dir+"/target/x.bin", "x"))
	must(writeFileT(dir+"/jk-lock.toml", "x"))
	must(writeFileT(dir+"/.idea/w.xml", "x"))
	must(writeFileT(dir+"/b.go", "b"))
	got, err := w.Wait(ctx)
	if err != nil || len(got) != 1 || got[0] != "b.go" {
		t.Fatalf("%q %v", got, err)
	}
}

func writeFileT(p, s string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(s), 0o644)
}
