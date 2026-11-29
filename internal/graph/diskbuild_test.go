package graph

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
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
