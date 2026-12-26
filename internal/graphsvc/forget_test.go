package graphsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// refusingBlobs is a store that takes nothing while refuse is set.
type refusingBlobs struct {
	blobStore
	refuse atomic.Bool
}

func (b *refusingBlobs) put(data []byte) (string, error) {
	if b.refuse.Load() {
		return "", errors.New("no space left on device")
	}
	return b.blobStore.put(data)
}

// The facts of a file whose fragments the store refused are in the linker alone: when it goes, the
// file is read again rather than missing from every later answer (JK-523NM).
func TestUnstoredFactsAreReadAgain(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	s := newService(t, t.TempDir(), &fakeSource{root: root}, nil)
	blobs := &refusingBlobs{blobStore: s.blobs}
	s.blobs = blobs
	blobs.refuse.Store(true)
	v := mustGraph(t, s, root)
	if _, ok := findDecl(t, v.Graph, "Hello"); !ok {
		t.Fatal("no Hello in the graph of the refresh that read it")
	}
	for _, refuse := range []bool{true, false} { // the disk still full, then not
		blobs.refuse.Store(refuse)
		for _, st := range s.states() {
			st.mu.Lock()
			st.linker, st.graph = nil, nil
			st.mu.Unlock()
		}
		writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Moon"+map[bool]string{true: "A", false: "B"}[refuse]+"() {}\n")
		v = mustGraph(t, s, root)
		for _, n := range []string{"Hello", "World"} {
			if _, ok := findDecl(t, v.Graph, n); !ok {
				t.Errorf("no %s after the linker was made again (the store refusing: %v)", n, refuse)
			}
		}
	}
}

// Expire and the questions of a workspace meet: a question that comes while its state goes starts
// on an empty one, and is answered whole (JK-JV6VV).
func TestQuestionsWhileItsGraphExpires(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	var forgot atomic.Int32
	day := time.Now()
	s := New(Config{StateDir: t.TempDir(), SweepEvery: -1, OnForget: func(r string) {
		if filepath.Base(r) == filepath.Base(root) {
			forgot.Add(1)
		}
	}, Now: func() time.Time { return day.Add(60 * 24 * time.Hour) }}, &fakeSource{root: root})
	t.Cleanup(func() { s.Close() })
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	ctx, stop := context.WithCancel(context.Background())
	var expiring, asking sync.WaitGroup
	expiring.Go(func() {
		for ctx.Err() == nil {
			old := day.Add(-24 * time.Hour)
			_ = os.Chtimes(filepath.Join(s.stateDirOf(root), activeFile), old, old)
			if _, err := s.Expire(ctx); err != nil && ctx.Err() == nil {
				t.Error(err)
				return
			}
		}
	})
	for range 4 {
		asking.Go(func() {
			for range 25 {
				v, err := s.Graph(context.Background(), root)
				if err != nil {
					t.Error(err)
					return
				}
				if nodes, _ := v.Graph.Find("Hello", 1); len(nodes) != 1 {
					t.Errorf("an answer without Hello: %v", nodes)
					return
				}
			}
		})
	}
	asking.Wait()
	stop()
	expiring.Wait()
	// Asked once more (an expiry may have come after the last question) and then no longer: the next
	// expiry takes it, and says so.
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	before := forgot.Load()
	old := day.Add(-24 * time.Hour)
	_ = os.Chtimes(filepath.Join(s.stateDirOf(root), activeFile), old, old)
	rep, err := s.Expire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.stateDirOf(root)); err == nil || rep.Unused != 1 || forgot.Load() != before+1 {
		t.Errorf("the last expiry: %+v, state there %v, told %d times more, want one graph gone and told once", rep, err == nil, forgot.Load()-before)
	}
	if n := len(s.states()); n != 0 {
		t.Errorf("%d workspaces in memory after it", n)
	}
}

// A request that resolved its workspace before an expiry took it is turned away from the deleted
// state and gets a new one: the old one would write files the expiry has deleted.
func TestAnExpiredStateIsNotUsed(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	s := New(Config{StateDir: t.TempDir(), SweepEvery: -1, Now: func() time.Time { return time.Now().Add(60 * 24 * time.Hour) }}, &fakeSource{root: root})
	t.Cleanup(func() { s.Close() })
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	old := wsOf(s, root)
	at := time.Now()
	if err := os.Chtimes(filepath.Join(s.stateDirOf(root), activeFile), at, at); err != nil {
		t.Fatal(err)
	}
	if rep, err := s.Expire(context.Background()); err != nil || rep.Unused != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, ok := s.use(old); ok {
		t.Error("the deleted state is used")
	}
	_, st, release, err := s.hold(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if st == old {
		t.Error("a question after the expiry got the deleted state")
	}
}

// An activation's mark that names no root (it is being written, or was cut short) is no sign that
// the root is gone: the graph loaded from that directory is judged by its age, under its own lock.
func TestAMarkWithoutItsRootIsNotAGoneRoot(t *testing.T) {
	for _, table := range []bool{true, false} {
		t.Run(fmt.Sprintf("table %v", table), func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, fixture)
			s := New(Config{StateDir: t.TempDir(), SweepEvery: -1}, &fakeSource{root: root})
			t.Cleanup(func() { s.Close() })
			mustGraph(t, s, root)
			waitWritten(t, s, root)
			dir := s.stateDirOf(root)
			if err := os.WriteFile(filepath.Join(dir, activeFile), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if !table {
				if err := os.Remove(filepath.Join(dir, "table.json")); err != nil {
					t.Fatal(err)
				}
			}
			rep, err := s.Expire(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dir); err != nil || rep.Gone+rep.Unused != 0 {
				t.Errorf("an expiry took a graph in use: %+v, %v", rep, err)
			}
		})
	}
}

// The status figure and the sweep wait for no workspace: with one's lock held (a slow refresh), the
// count returns (G19) and says that workspace is in memory.
func TestInMemoryWaitsForNone(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	s := newService(t, t.TempDir(), &fakeSource{root: root}, nil)
	mustGraph(t, s, root)
	st := s.states()[0]
	st.mu.Lock()
	defer st.mu.Unlock()
	got := make(chan int, 1)
	go func() { got <- s.InMemory() }()
	select {
	case n := <-got:
		if n != 1 {
			t.Errorf("%d in memory, want 1", n)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("InMemory waits for a workspace's lock")
	}
}

// Sweep deletes an old entry nothing names, and spares one a workspace took up from the cache, or
// a parse helper is still storing, since the live set was read (JK-MB59G).
func TestSweepSparesWhatIsTakenUp(t *testing.T) {
	for _, c := range []struct {
		name  string
		use   func(s *Service, key, blob string)
		blobs int // deleted
	}{
		{"nothing uses it", func(*Service, string, string) {}, 1},
		{"taken up from the cache", func(s *Service, key, _ string) {
			if _, _, ok := s.cached(key); !ok {
				t.Error("the cache lost it")
			}
		}, 0},
		{"being stored", func(s *Service, _, blob string) {
			s.pendMu.Lock()
			s.pending = map[string]pendingBlob{blob: {}}
			s.pendMu.Unlock()
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeTree(t, root, map[string]string{"go.mod": "module m\n\ngo 1.27\n", "a.go": "package m\n"})
			s := New(Config{StateDir: state, SweepEvery: -1, SweepGrace: time.Hour}, &fakeSource{root: root})
			t.Cleanup(func() { s.Close() })
			key, blob := testKey(7), ""
			mustGraph(t, s, root)
			waitWritten(t, s, root)
			for _, st := range s.states() { // a real fragment, so that the cache can read it
				st.mu.Lock()
				blob = st.files["a.go"].Syn[0].Blob
				st.mu.Unlock()
			}
			if err := s.keys.put(key, blob); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(root, "a.go")); err != nil { // no table names it now
				t.Fatal(err)
			}
			mustGraph(t, s, root)
			waitWritten(t, s, root)
			d := s.blobs.(dirBlobs)
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(d.path(blob), old, old); err != nil {
				t.Fatal(err)
			}
			c.use(s, key, blob)
			rep, err := s.Sweep(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if rep.Blobs != c.blobs || d.has(blob) != (c.blobs == 0) {
				t.Errorf("swept %+v, the blob there %v; want %d deleted", rep, d.has(blob), c.blobs)
			}
		})
	}
}
