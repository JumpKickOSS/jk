package main

import (
	"context"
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
