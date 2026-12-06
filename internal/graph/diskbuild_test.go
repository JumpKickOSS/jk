package graph

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A base built on disk, in segments merged k ways, is byte for byte the snapshot of the base
// built in the heap from the same fragments, whatever the batch size, and answers every query
// as it does.
func TestDiskBuildMatchesHeap(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 3))
	live := map[unitKey]*Fragment{}
	steps := 240
	if testing.Short() {
		steps = 90
	}
	built := 0
	for step := range steps {
		unit := fmt.Sprintf("f%d.x", r.IntN(14))
		tier := Syntactic
		if r.IntN(3) == 0 {
			tier = Exact
		}
		k := unitKey{unit, tier}
		if r.IntN(7) == 0 {
			delete(live, k)
		} else {
			live[k] = richFragment(r, unit, tier, step)
		}
		if step%6 != 5 {
			continue
		}
		heapL := NewLinker("k")
		for _, k := range sortedUnitKeys(live) {
			if err := heapL.Put(live[k]); err != nil {
				t.Fatal(err)
			}
		}
		want := heapL.Compact()
		var wantBytes bytes.Buffer
		if err := WriteSnapshot(&wantBytes, want); err != nil {
			t.Fatal(err)
		}
		for _, batch := range []int{1, 7, 40, 1 << 20} {
			dir := t.TempDir()
			l := NewLinker("k")
			l.BuildOnDisk(dir)
			l.tune.diskBatch = batch
			for _, k := range sortedUnitKeys(live) {
				if err := l.Put(live[k]); err != nil {
					t.Fatal(err)
				}
			}
			g := l.Graph()
			if err := l.DiskErr(); err != nil {
				t.Fatalf("step %d batch %d: built in the heap: %v", step, batch, err)
			}
			f := g.SnapshotFile()
			if f == "" {
				t.Fatalf("step %d batch %d: no snapshot file", step, batch)
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(b, wantBytes.Bytes()) {
				t.Fatalf("step %d batch %d: the snapshot built on disk (%d bytes) differs from the heap's (%d bytes)", step, batch, len(b), wantBytes.Len())
			}
			sameGraph(t, fmt.Sprintf("step %d batch %d", step, batch), g, want)
			if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
				t.Fatalf("segments left: %v", left)
			}
			built++
			// Later changes lay over it as over any base.
			l.Put(richFragment(r, "f0.x", Syntactic, step+1000))
			if g2 := l.Graph(); g2.ov == nil {
				t.Fatalf("step %d: a change after the disk build did not overlay it", step)
			}
		}
	}
	if built == 0 {
		t.Fatal("nothing built")
	}
}

// The union reads each node's in-edges and file edges from its segments' own lists one after
// another when the segments hold ascending ranges of files (as a disk build cuts them), and
// otherwise reads each edge's site and sorts: both write what the heap build writes.
func TestUnionOrderedAndNot(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 9))
	live := map[unitKey]*Fragment{}
	for step := range 60 {
		unit := fmt.Sprintf("f%d.x", r.IntN(14))
		tier := Syntactic
		if r.IntN(3) == 0 {
			tier = Exact
		}
		live[unitKey{unit, tier}] = richFragment(r, unit, tier, step)
	}
	heapL, l := NewLinker("k"), NewLinker("k")
	for _, k := range sortedUnitKeys(live) {
		if err := heapL.Put(live[k]); err != nil {
			t.Fatal(err)
		}
		if err := l.Put(live[k]); err != nil {
			t.Fatal(err)
		}
	}
	var want bytes.Buffer
	if err := WriteSnapshot(&want, heapL.Compact()); err != nil {
		t.Fatal(err)
	}
	l.resolve()
	view := l.strs.view()
	var paths []uint32
	for p := range l.files {
		paths = append(paths, p)
	}
	slices.SortFunc(paths, func(a, b uint32) int { return strings.Compare(view.at(a), view.at(b)) })
	var stale []StaleUnit
	for _, fs := range sortedFileStates(l) {
		for _, u := range fs.stale {
			stale = append(stale, StaleUnit{Unit: u, Path: view.at(fs.path)})
		}
	}
	var segs []*Graph
	for i := 0; i < len(paths); i += 4 {
		var b bytes.Buffer
		if err := WriteSnapshot(&b, l.segment(nil, paths[i:min(i+4, len(paths))], nil, false)); err != nil {
			t.Fatal(err)
		}
		g, err := ReadSnapshot(b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		segs = append(segs, g)
	}
	if len(segs) < 3 {
		t.Fatalf("%d segments", len(segs))
	}
	for _, order := range []string{"ascending", "descending"} {
		if order == "descending" {
			slices.Reverse(segs)
		}
		var got bytes.Buffer
		if err := writeUnion(&got, "k", segs, stale, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want.Bytes()) {
			t.Fatalf("segments in %s order: the union (%d bytes) differs from the heap build (%d bytes)", order, got.Len(), want.Len())
		}
	}
}
