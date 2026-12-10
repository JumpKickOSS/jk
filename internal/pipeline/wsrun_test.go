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
	a, b := &wsRun{path: path}, &wsRun{path: path}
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
	if !b.mu.TryLock() {
		t.Fatal("a wait its context ended kept the workspace's mutex")
	}
	b.mu.Unlock()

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
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never took the workspace once the other daemon's job ended")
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

// Without a lock file (none could be made) a job runs under the mutex alone.
func TestWorkspaceRunWithoutLockFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"file": "x"})
	file := filepath.Join(dir, "file")
	r := &wsRun{path: filepath.Join(file, "under-a-file", "w.lock")}
	if err := r.Lock(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if r.TryLock() {
		t.Fatal("TryLock beside a held mutex")
	}
	r.Unlock()
	if !r.TryLock() {
		t.Fatal("TryLock refused")
	}
	r.Unlock()
}
