package pipeline

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// Two daemons of one home serialise their jobs on one workspace through its lock file: two
// wsRuns on one path stand for them (the file lock belongs to the open file, so they exclude each
// other in one process too). The second waits, says so once, and runs when the first is done;
// a wait its context ends gives the workspace back; TryLock (clean, pin) is refused meanwhile.
func TestWorkspaceRunAcrossDaemons(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon", "workspaces", "w.lock")
	a, b := newWSRun(path), newWSRun(path)
	if err := a.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if b.TryLock() {
		t.Fatal("TryLock took the workspace another daemon's job holds")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*runLockPoll)
	defer cancel()
	if err := b.Lock(ctx, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a wait its context ended: %v", err)
	}
	if len(b.held) != 0 {
		t.Fatal("a wait its context ended kept the workspace")
	}

	var said atomic.Int32
	got := make(chan error, 1)
	go func() {
		got <- b.Lock(context.Background(), func(s string) {
			if s != otherDaemonsJob {
				t.Errorf("note %q", s)
			}
			said.Add(1)
		})
	}()
	time.Sleep(3 * runLockPoll)
	select {
	case err := <-got:
		t.Fatalf("took the workspace while another daemon's job held it: %v", err)
	default:
	}
	a.Unlock()
	if err := waitRecv(t, got, "taking of the workspace once the other daemon's job ended"); err != nil {
		t.Fatal(err)
	}
	if n := said.Load(); n != 1 {
		t.Errorf("said it waits %d times, want once", n)
	}
	if a.TryLock() {
		t.Fatal("TryLock took the workspace the other daemon's job now holds")
	}
	b.Unlock()
	if !a.TryLock() {
		t.Fatal("TryLock refused a free workspace")
	}
	a.Unlock()
}

// A job waiting behind another job of the same daemon says so once, ends with its context (Ctrl-C's
// job/cancel) while the other runs on, and leaves the workspace to the next (JK-715T7).
func TestAJobQueuedOnItsWorkspaceIsCancelled(t *testing.T) {
	r := newWSRun(filepath.Join(t.TempDir(), "w.lock"))
	if err := r.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	notes := make(chan string, 4)
	got := make(chan error, 1)
	go func() { got <- r.Lock(ctx, func(s string) { notes <- s }) }()
	if s := waitRecv(t, notes, "note of the waiting job"); s != thisDaemonsJob {
		t.Errorf("note %q", s)
	}
	cancel()
	if err := waitRecv(t, got, "end of the cancelled wait"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait: %v", err)
	}
	if len(notes) != 0 {
		t.Errorf("said it waits again: %q", <-notes)
	}
	if r.TryLock() {
		t.Fatal("the cancelled wait took the workspace from the running job")
	}
	next := make(chan error, 1)
	go func() { next <- r.Lock(context.Background(), func(s string) { notes <- s }) }()
	waitRecv(t, notes, "note of the next job")
	r.Unlock()
	if err := waitRecv(t, next, "the next job's turn"); err != nil {
		t.Fatal(err)
	}
	r.Unlock()
}

// Without a lock file (none could be made) a job is serialised in its process alone.
func TestWorkspaceRunWithoutLockFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"file": "x"})
	file := filepath.Join(dir, "file")
	r := newWSRun(filepath.Join(file, "under-a-file", "w.lock"))
	if err := r.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if r.TryLock() {
		t.Fatal("TryLock beside a running job")
	}
	r.Unlock()
	if !r.TryLock() {
		t.Fatal("TryLock refused")
	}
	r.Unlock()
}
