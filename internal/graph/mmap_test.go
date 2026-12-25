package graph

import (
	"hash/crc32"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A mapped snapshot is unmapped once no graph over it is reachable: what a caller took from it
// must not point into the mapping.
func TestMappedSnapshotStringsOutliveTheGraph(t *testing.T) {
	l := NewLinker("k")
	for _, f := range []*Fragment{
		{Unit: "a.x", Tier: Syntactic, Extractor: "x", Version: "1", Files: []File{{Path: "a.x", Digest: "sha256:1", Kind: "code"}},
			Decls: []Decl{{Symbol: "lang . . . p/Alpha#", Kind: KindType, Name: "Alpha", Span: SpanOn(1, 1, 6), Doc: strings.Repeat("d", 64)}},
			Refs:  []Ref{{From: "lang . . . p/Alpha#", To: "lang . . . p/Beta#", Rel: RelCall, Span: SpanOn(2, 1, 5), Context: "ctx"}}},
	} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "snap.bin")
	if err := WriteSnapshotFile(p, l.Graph()); err != nil {
		t.Fatal(err)
	}
	var nodes []Node
	var edges []Edge
	var stale []StaleUnit
	func() {
		g, err := MapSnapshotFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && g.mapped == nil {
			t.Fatal("not mapped")
		}
		g.Nodes(func(n Node) bool { nodes = append(nodes, n); return true })
		g.Edges(func(e Edge) bool { edges = append(edges, e); return true })
		stale = g.Stale()
		for id := range g.WithUnread([]UnreadFile{{Path: "u"}}).Reach("lang . . . p/Alpha#", Out, 2) {
			nodes = append(nodes, Node{ID: id})
		}
	}()
	for range 3 {
		runtime.GC() // runs the cleanup that unmaps the file
	}
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(n.ID + n.Name + string(n.Kind) + n.Doc + n.File + n.Parent)
	}
	for _, e := range edges {
		b.WriteString(e.From + e.To + e.Rel + e.File + e.Context)
	}
	_ = stale
	if !strings.Contains(b.String(), "lang . . . p/Beta#") || !strings.Contains(b.String(), strings.Repeat("d", 64)) {
		t.Fatalf("lost strings: %q", b.String())
	}
}

// A paced checksum (a mapped file's load, read dropBytes at a time with its pages let go between)
// is the plain one, at every size around the step. The pacer only ever drops a file's mapping:
// on the heap, letting pages go would zero them.
func TestPacedChecksum(t *testing.T) {
	b := make([]byte, 2*dropBytes+3)
	for i := range b {
		b[i] = byte(i * 7)
	}
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	data, release, err := mapFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if release != nil {
		defer release()
	}
	for _, n := range []int{0, 1, dropBytes - 1, dropBytes, dropBytes + 1, len(b)} {
		p := &pacer{data: data}
		if release == nil {
			p = nil // read into memory (no mapping): nothing to let go
		}
		if got, want := p.checksum(data[:n]), crc32.Checksum(b[:n], castagnoli()); got != want {
			t.Errorf("%d bytes: paced %08x, plain %08x", n, got, want)
		}
	}
}

// The mapped file written from a graph stands in for it with what was computed from its contents:
// a scan already run over the built graph (query.Warm) is not run again over the file's pages.
// Two first calls for one key compute it once.
func TestStandInSharesMemo(t *testing.T) {
	l := NewLinker("k")
	if err := l.Put(&Fragment{Unit: "a.x", Tier: Syntactic, Extractor: "x", Version: "1", Files: []File{{Path: "a.x", Digest: "sha256:1", Kind: "code"}},
		Decls: []Decl{{Symbol: "lang . . . p/Alpha#", Kind: KindType, Name: "Alpha", Span: SpanOn(1, 1, 6)}}}); err != nil {
		t.Fatal(err)
	}
	built := l.Graph()
	var computes atomic.Int32
	start, release := make(chan struct{}), make(chan struct{})
	compute := func() any {
		computes.Add(1)
		close(start)
		<-release
		return "v"
	}
	got := make(chan any, 2)
	go func() { got <- built.Memo("k", compute) }()
	<-start
	go func() { got <- built.Memo("k", func() any { computes.Add(1); return "w" }) }()
	time.Sleep(10 * time.Millisecond) // the second call waits for the first
	close(release)
	if a, b := <-got, <-got; a != "v" || b != "v" {
		t.Fatalf("concurrent first calls: %v, %v", a, b)
	}

	p := filepath.Join(t.TempDir(), "snap.bin")
	if err := WriteSnapshotFile(p, built); err != nil {
		t.Fatal(err)
	}
	snap, err := MapSnapshotFile(p)
	if err != nil {
		t.Fatal(err)
	}
	stand := snap.StandIn(built)
	if v := stand.Memo("k", func() any { computes.Add(1); return "x" }); v != "v" || computes.Load() != 1 {
		t.Fatalf("the stand-in computed again: %v, %d computes", v, computes.Load())
	}
	if v := snap.Memo("k", func() any { computes.Add(1); return "y" }); v != "y" {
		t.Fatalf("the snapshot alone (no stand-in) has its own memo: got %v", v)
	}

	// A compute that panics leaves the key to the next call.
	func() {
		defer func() { _ = recover() }()
		built.Memo("p", func() any { panic("boom") })
	}()
	if v := built.Memo("p", func() any { return "again" }); v != "again" {
		t.Fatalf("after a panic: %v", v)
	}
}

// tinyNeighbours holds small pointer-free values allocated right after each mapped file.
var tinyNeighbours []*byte

// liveMappings is how many of the mappings starting at the given addresses are live.
func liveMappings(at map[*byte]bool) int {
	maps.mu.Lock()
	defer maps.mu.Unlock()
	n := 0
	for p := range at {
		if _, ok := maps.live[p]; ok {
			n++
		}
	}
	return n
}

// A mapped file is unmapped once nothing over it is reachable, whatever else the process still
// holds: small values allocated beside each (the runtime puts those of a few bytes without a
// pointer into one slot, whose cleanups wait for all of them) keep none of them mapped.
func TestUnreachableFilesAreUnmappedBesideLiveValues(t *testing.T) {
	const files = 16
	dir := t.TempDir()
	l := NewLinker("k")
	feed(t, 30, l)
	base := adoptSnapshot(t, l, dir, "a")
	if err := l.Freeze(dir, "a"); err != nil {
		t.Fatal(err)
	}
	if err := l.Put(richFragment(rand.New(rand.NewPCG(5, 5)), "f1.x", Syntactic, 2000)); err != nil {
		t.Fatal(err)
	}
	over := l.Graph()
	if over.ov == nil {
		t.Fatal("no overlay to write as a delta")
	}
	delta := filepath.Join(dir, "d.delta")
	if err := WriteDeltaFile(delta, over); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		open func() (any, []byte, error)
	}{
		{"snapshot", func() (any, []byte, error) {
			g, err := MapSnapshotFile(filepath.Join(dir, "a.snap"))
			if err != nil {
				return nil, nil, err
			}
			return g, g.backing, nil
		}},
		{"delta", func() (any, []byte, error) {
			g, err := MapDeltaFile(delta, base)
			if err != nil {
				return nil, nil, err
			}
			return g, g.ov.seg.mapped.data, nil
		}},
		{"frozen linker", func() (any, []byte, error) {
			fz, err := mapFrozen(filepath.Join(dir, "a.frozen"))
			if err != nil {
				return nil, nil, err
			}
			return fz, fz.file.data, nil
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { tinyNeighbours = nil })
			at := map[*byte]bool{}
			func() {
				held := make([]any, files) // all open at once: no address is used twice
				for i := range held {
					v, data, err := tt.open()
					if err != nil {
						t.Fatal(err)
					}
					held[i] = v
					at[&data[0]] = true
					for range 16 {
						tinyNeighbours = append(tinyNeighbours, new(byte))
					}
				}
				if n := liveMappings(at); n != files {
					t.Fatalf("%d of %d open files are mapped", n, files)
				}
				runtime.KeepAlive(held)
			}()
			deadline := time.Now().Add(hungAfter)
			for {
				runtime.GC()
				n := liveMappings(at)
				if n == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("%d of %d unreachable files are still mapped after %v of collections%s", n, files, hungAfter, loadNote())
				}
				time.Sleep(5 * time.Millisecond)
			}
			runtime.KeepAlive(tinyNeighbours)
		})
	}
	runtime.KeepAlive(base)
}
