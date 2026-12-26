package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A workspace whose root is gone is let go of once it has been for goneFor and no job has it; one
// that came back, one a job has, and jkd's own stay.
func TestForgetGone(t *testing.T) {
	base := t.TempDir()
	p, err := New(Config{Home: filepath.Join(base, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	open := func(name string) *wsEntry {
		t.Helper()
		root := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "jk.toml"), []byte("name = \""+name+"\"\nversion = \"0.1.0\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		e, _, err := p.workspace(filepath.Join(root, "sub"))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	stays, back, busy, goes := open("stays"), open("back"), open("busy"), open("goes")
	if _, err := p.machineEntry(); err != nil {
		t.Fatal(err)
	}
	held := func(e *wsEntry) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.workspaces[e.root] == e
	}
	for _, e := range []*wsEntry{back, busy, goes} {
		if err := os.RemoveAll(e.root); err != nil {
			t.Fatal(err)
		}
	}
	if !busy.run.TryLock() {
		t.Fatal("busy")
	}
	now := time.Now()
	p.forgetGone(now)
	for _, e := range []*wsEntry{stays, back, busy, goes} {
		if !held(e) {
			t.Errorf("%s was forgotten at once", e.root)
		}
	}
	p.mu.Lock()
	if n := len(p.dirRoots); n != 1 {
		t.Errorf("%d job directories held, want the one there: %v", n, p.dirRoots)
	}
	p.mu.Unlock()
	if err := os.MkdirAll(back.root, 0o755); err != nil {
		t.Fatal(err)
	}
	p.forgetGone(now.Add(goneFor))
	if !held(stays) || !held(back) || !held(busy) || held(goes) {
		t.Errorf("held: stays %v, back %v, busy %v, goes %v", held(stays), held(back), held(busy), held(goes))
	}
	busy.run.Unlock()
	p.forgetGone(now.Add(goneFor))
	if held(busy) {
		t.Error("a workspace whose job ended is still held")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.workspaces[p.machineRoot()] == nil {
		t.Error("jkd's own entry was forgotten")
	}
}

func TestKeyLocks(t *testing.T) {
	var l keyLocks
	var wg sync.WaitGroup
	var in, most atomic.Int32
	for range 50 {
		wg.Go(func() {
			defer l.lock("a")()
			most.Store(max(most.Load(), in.Add(1)))
			time.Sleep(time.Millisecond)
			in.Add(-1)
		})
	}
	other := l.lock("b") // does not wait for a's
	wg.Wait()
	if most.Load() != 1 {
		t.Errorf("%d had one key's lock at once", most.Load())
	}
	if len(l.held) != 1 {
		t.Errorf("%d locks are kept, want the one held", len(l.held))
	}
	other()
	if len(l.held) != 0 {
		t.Error("a lock nobody has is kept")
	}
}
