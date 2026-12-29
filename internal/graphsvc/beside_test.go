package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// A member whose exact facts were read from a file the graph does not walk is read again when that
// file changes, goes or comes, once each time, and when it was written while the pass ran.
func TestBesideFiles(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	const built, awaited = "gen/built.d", "gen/later.d"
	writeFile(t, root, built, "1")
	src := &fakeSource{root: root, exact: true, beside: []string{built, awaited}}
	s := newService(t, state, src, nil)
	settle := func(s *Service, src *fakeSource, what string, want int) {
		t.Helper()
		if _, err := s.Settled(context.Background(), root); err != nil {
			t.Fatal(err)
		}
		if n := src.callCount(); n != want {
			t.Fatalf("%s: %d passes, want %d", what, n, want)
		}
	}
	settle(s, src, "at first", 1)
	settle(s, src, "nothing changed", 1)
	writeFile(t, root, built, "changed")
	settle(s, src, "it changed", 2)
	settle(s, src, "after that", 2)
	writeFile(t, root, awaited, "here")
	settle(s, src, "one that was not there came", 3)
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(built))); err != nil {
		t.Fatal(err)
	}
	settle(s, src, "it went", 4)
	settle(s, src, "after that", 4)

	// Written while the pass that read it ran.
	gate := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	writeFile(t, root, awaited, "again")
	mustGraph(t, s, root)
	src.waitCalls(t, "the fifth pass", func(c []protocol.ExtractParams) bool { return len(c) >= 5 })
	time.Sleep(20 * time.Millisecond) // past the grain of a file's time
	writeFile(t, root, awaited, "a third time")
	src.set(func(f *fakeSource) { f.gate = nil })
	close(gate)
	src.waitCalls(t, "pass for what changed during the fifth, unasked", func(c []protocol.ExtractParams) bool { return len(c) >= 6 })
	settle(s, src, "it changed during the pass", 6)
	settle(s, src, "after that", 6)
	waitPersisted(t, s)

	// A restart knows what the facts it kept were read from.
	src2 := &fakeSource{root: root, exact: true, beside: []string{built, awaited}}
	s2 := newService(t, state, src2, nil)
	settle(s2, src2, "after a restart", 0)
	writeFile(t, root, awaited, "after the restart")
	settle(s2, src2, "it changed after a restart", 1)
}
