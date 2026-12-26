package main

import (
	"context"
	"sync"
	"sync/atomic"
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

func (f *fakeWatcher) Changed() ([]string, error) {
	select {
	case c := <-f.ch:
		return c, nil
	default:
		return nil, nil
	}
}

// lateWatcher's first wait finds a change only once it was told to stop, as a poller in the middle
// of its scan does; busy fails the test when two waits overlap.
type lateWatcher struct {
	t     *testing.T
	busy  atomic.Bool
	waits atomic.Int32
}

func (l *lateWatcher) Wait(ctx context.Context) ([]string, error) {
	if !l.busy.CompareAndSwap(false, true) {
		l.t.Error("two goroutines wait on the watcher at once")
	}
	defer l.busy.Store(false)
	n := l.waits.Add(1)
	<-ctx.Done()
	if n == 1 {
		time.Sleep(20 * time.Millisecond)
		return []string{"late.go"}, nil
	}
	return nil, ctx.Err()
}

func (l *lateWatcher) Changed() ([]string, error) { return nil, nil }

// An edit the watcher finds as the run ends starts the next run.
func TestWatchLoopKeepsAnEditFoundAsARunEnds(t *testing.T) {
	w := &lateWatcher{t: t}
	stop := make(chan struct{})
	began := make(chan struct{}, 10)
	l := &watchLoop{w: w, debounce: time.Millisecond, verb: "build", stop: stop, note: func(string) {},
		run: func(context.Context) (int, bool) { began <- struct{}{}; return 0, false }}
	done := make(chan int)
	go func() { done <- l.loop(context.Background()) }()
	<-began
	select {
	case <-began:
	case <-time.After(5 * time.Second):
		t.Error("the edit was lost: no second run")
	}
	close(stop)
	<-done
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
