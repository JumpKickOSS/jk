package graph

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// adoptSnapshot writes l's graph, maps it and makes it l's base, as the graph service does
// after each write; the snapshot is returned for a thawed linker's AssumeBase.
func adoptSnapshot(t *testing.T, l *Linker, dir, name string) *Graph {
	t.Helper()
	built := l.Graph()
	p := filepath.Join(dir, name+".snap")
	if err := WriteSnapshotFile(p, built); err != nil {
		t.Fatal(err)
	}
	snap, err := MapSnapshotFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !l.AdoptBase(snap, built) {
		t.Fatal("not adopted")
	}
	return snap
}

// A linker frozen (its tables and indices to a mapped file, its facts to another), and one
// thawed from those files, build graphs byte for byte an unfrozen twin's while fragments keep
// coming and going; freezing again over a frozen base works too.
func TestFreezeAndThaw(t *testing.T) {
	steps := 600
	if testing.Short() || raceEnabled {
		steps = 200 // five freezes over an overlay and five over a base
	}
	for _, spill := range []bool{false, true} {
		t.Run(fmt.Sprintf("spill=%v", spill), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			store := map[unitKey]*Fragment{}
			load := func(unit string, tier Tier) (*Fragment, error) {
				if f := store[unitKey{unit, tier}]; f != nil {
					return f, nil
				}
				return nil, fmt.Errorf("not in the store: %s", unit)
			}
			twin := NewLinker("k")
			l := NewLinker("k")
			l.SetLoader(load)
			if spill {
				l.tune.blobChunk = 100
				if err := l.SpillTo(dir); err != nil {
					t.Fatal(err)
				}
			}
			r := rand.New(rand.NewPCG(5, 8))
			frozen, thawed, overlaid := 0, 0, 0
			for step := 0; step < steps; step++ {
				unit := fmt.Sprintf("f%d.x", r.IntN(14))
				tier := Syntactic
				switch r.IntN(5) {
				case 0, 1:
					tier = Exact
				case 2:
					tier = Outline
				}
				if r.IntN(7) == 0 {
					twin.Remove(unit, tier)
					if err := l.RemoveUnit(unit, tier); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
				} else {
					f := richFragment(r, unit, tier, step)
					store[unitKey{unit, tier}] = f
					if err := twin.Put(f); err != nil {
						t.Fatal(err)
					}
					if err := l.Put(f); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
				}
				if step%3 == 0 {
					if got, want := snapshotBytes(t, l.Graph()), snapshotBytes(t, twin.Graph()); !slices.Equal(got, want) {
						t.Fatalf("step %d (frozen %d, thawed %d): the graphs differ", step, frozen, thawed)
					}
				}
				if g := l.Graph(); step%40 == 19 && g.ov != nil {
					// Frozen with files changed since its base: thawed, it takes the base with
					// those files over it.
					name := fmt.Sprintf("ov%d", step)
					if err := l.Freeze(dir, name); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					th, err := ThawLinker(dir, name, load)
					if err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					th.tune = l.tune
					if !th.AssumeBase(g) {
						t.Fatal("AssumeBase refused an overlaid graph")
					}
					l = th
					thawed++
					overlaid++
				}
				if step%40 == 39 {
					name := fmt.Sprintf("lk%d", step)
					snap := adoptSnapshot(t, l, dir, name)
					if err := l.Freeze(dir, name); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					frozen++
					if r.IntN(2) == 0 {
						th, err := ThawLinker(dir, name, load)
						if err != nil {
							t.Fatalf("step %d: %v", step, err)
						}
						th.tune = l.tune
						if !th.AssumeBase(snap) {
							t.Fatal("AssumeBase refused")
						}
						l = th
						thawed++
					}
				}
			}
			if got, want := snapshotBytes(t, l.Compact()), snapshotBytes(t, twin.Compact()); !slices.Equal(got, want) {
				t.Fatal("the compacted graphs differ")
			}
			if l.Err() != nil || frozen == 0 || thawed == 0 || overlaid == 0 {
				t.Fatalf("err %v, frozen %d, thawed %d (%d over an overlay)", l.Err(), frozen, thawed, overlaid)
			}
		})
	}
}

// A linker with no base does not freeze, and a file that is not a frozen linker does not thaw.
func TestFreezeRefusals(t *testing.T) {
	dir := t.TempDir()
	l := NewLinker("k")
	feed(t, 20, l)
	if err := NewLinker("k").Freeze(dir, "none"); err == nil {
		t.Fatal("froze a linker with no base")
	}
	adoptSnapshot(t, l, dir, "a")
	if err := l.Freeze(dir, "a"); err != nil {
		t.Fatal(err)
	}
	if err := WriteSnapshotFile(filepath.Join(dir, "b.frozen"), l.Graph()); err != nil {
		t.Fatal(err)
	}
	if _, err := ThawLinker(dir, "b", nil); err == nil {
		t.Fatal("a snapshot thawed as a linker")
	}
}

// A graph a frozen linker returned keeps working once the linker is gone and its file unmapped:
// the strings it laid over its base are copies, not views of the mapping.
func TestFrozenStringsOutliveLinker(t *testing.T) {
	dir := t.TempDir()
	l := NewLinker("k")
	feed(t, 60, l)
	adoptSnapshot(t, l, dir, "a")
	if err := l.Freeze(dir, "a"); err != nil {
		t.Fatal(err)
	}
	unmapped := make(chan struct{})
	runtime.AddCleanup(l.frozen.file, func(ch chan struct{}) { close(ch) }, unmapped)
	r := rand.New(rand.NewPCG(3, 3))
	for i := range 6 {
		if err := l.Put(richFragment(r, fmt.Sprintf("f%d.x", i), Syntactic, 1000+i)); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	if g.ov == nil {
		t.Fatal("no overlay")
	}
	l = nil
	for range 50 {
		runtime.GC()
		select {
		case <-unmapped:
			var sum int
			g.Nodes(func(n Node) bool {
				sum += len(n.ID) + len(n.Name) + len(n.Kind) + len(n.Doc) + len(n.File)
				return true
			})
			g.Edges(func(e Edge) bool {
				sum += len(e.From) + len(e.To) + len(e.Rel) + len(e.Context) + len(e.File)
				return true
			})
			for _, s := range g.Stale() {
				sum += len(s.Unit) + len(s.Path)
			}
			if sum == 0 {
				t.Fatal("an empty graph")
			}
			return
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	t.Skip("the collector did not unmap the file")
}

// A frozen file refused for a broken table is unmapped once: what is mapped at its address after
// that stays mapped.
func TestRefusedFrozenFileIsReleasedOnce(t *testing.T) {
	dir := t.TempDir()
	l := NewLinker("k")
	feed(t, 20, l)
	adoptSnapshot(t, l, dir, "a")
	if err := l.Freeze(dir, "a"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "a.frozen"))
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint64(b[24+16*secStrSlots:], 0) // no string slots
	p := filepath.Join(dir, "broken.frozen")                // the linker maps its own: Windows lets no one write that
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 8 {
		if _, err := mapFrozen(p); err == nil || !strings.Contains(err.Error(), "a broken string table") {
			t.Fatalf("a file without string slots: %v", err)
		}
		data, release, err := mapFile(p) // as a rule at the address the refused one had
		if err != nil {
			t.Fatal(err)
		}
		if release == nil {
			t.Fatal("not mapped")
		}
		at := map[*byte]bool{&data[0]: true}
		for range 5 {
			runtime.GC()
			time.Sleep(time.Millisecond)
		}
		if liveMappings(at) != 1 {
			t.Fatal("the refused file's second release took the file mapped after it")
		}
		release()
	}
}
