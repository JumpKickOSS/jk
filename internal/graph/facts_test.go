package graph

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// feed puts the same random fragments, and removes some, in every linker given.
func feed(t *testing.T, steps int, ls ...*Linker) {
	t.Helper()
	r := rand.New(rand.NewPCG(11, 3))
	for step := 0; step < steps; step++ {
		unit := fmt.Sprintf("f%d.x", r.IntN(12))
		tier := Syntactic
		if r.IntN(3) == 0 {
			tier = Exact
		}
		remove := r.IntN(7) == 0
		f := richFragment(r, unit, tier, step)
		for _, l := range ls {
			if remove {
				l.Remove(unit, tier)
			} else if err := l.Put(f); err != nil {
				t.Fatal(err)
			}
		}
		if step%5 == 0 {
			for _, l := range ls {
				l.Graph()
			}
		}
	}
}

func snapshotBytes(t *testing.T, g *Graph) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := WriteSnapshot(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A spilled linker, written in pieces of every size and collected often, builds graphs byte for
// byte the heap linker's, overlaid and compacted.
func TestSpilledLinkerMatchesHeap(t *testing.T) {
	steps := 400
	if raceEnabled {
		steps = 150
	}
	for _, chunk := range []int{1, 64, 4096, 1 << 20} {
		t.Run(fmt.Sprint(chunk), func(t *testing.T) {
			t.Parallel()
			heap := NewLinker("k")
			spilled := NewLinker("k")
			spilled.tune.blobChunk, spilled.tune.collectMin = chunk, 1024
			if err := spilled.SpillTo(t.TempDir()); err != nil {
				t.Fatal(err)
			}
			feed(t, steps, heap, spilled)
			if !slices.Equal(snapshotBytes(t, heap.Graph()), snapshotBytes(t, spilled.Graph())) {
				t.Fatal("overlaid graphs differ")
			}
			if !slices.Equal(snapshotBytes(t, heap.Compact()), snapshotBytes(t, spilled.Compact())) {
				t.Fatal("compacted graphs differ")
			}
			if !spilled.Spilled() || spilled.Err() != nil || heap.Spilled() {
				t.Fatalf("spilled %v %v, err %v", spilled.Spilled(), heap.Spilled(), spilled.Err())
			}
			if live := liveBytes(spilled.files, spilled.blobs); spilled.blobs.size > 3*live+1024+uint64(chunk) {
				t.Errorf("garbage not collected: %d bytes for %d live", spilled.blobs.size, live)
			}
		})
	}
}

// The file a spilled linker writes is gone from its directory (Unix: at once; elsewhere when
// the linker is collected), and a linker whose file cannot be written keeps the facts in
// memory: its graphs stay right.
func TestSpillFile(t *testing.T) {
	dir := t.TempDir()
	heap := NewLinker("k")
	spilled := NewLinker("k")
	spilled.tune.blobChunk = 128
	if err := spilled.SpillTo(dir); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 && filepath.Separator == '/' {
		t.Errorf("the spill file is in the directory: %v", ents)
	}
	feed(t, 50, heap, spilled)
	spilled.blobs.failWrites = true
	feed(t, 200, heap, spilled)
	if !slices.Equal(snapshotBytes(t, heap.Compact()), snapshotBytes(t, spilled.Compact())) {
		t.Fatal("the graphs differ once the file could not be written")
	}
	if len(spilled.blobs.lost) == 0 {
		t.Fatal("no write failed")
	}
}

func TestFactsCodecRoundTrip(t *testing.T) {
	ff := &fileFacts{
		text: []string{"a", "", "sig ü"},
		decls: []cdecl{{sym: 1, name: 2, kind: 3, sub: 4, vis: 5, parent: 6, sig: 3, doc: 1, fold: 9, leaf: 10,
			qual: 1<<56 - 1, span: pspan{10, 2, 12, 4}, extent: pspan{9, 0, 30, 1}, tier: Exact, local: true}},
		refs: []cref{{from: 1, to: 1 << 31, rel: 3, ctx: 4, span: pspan{3, 1, 3, 9}, grade: Ambiguous, tier: Exact},
			{span: pspan{0, 0, 0, 0}}},
		mentions: []cmention{{key: 1<<56 - 3, from: 1, text: 2, rel: 3, ctx: 4, scheme: 5, dis: 6, anchor: 7, kinds: 8,
			suffixes: 9, leaf: 10, span: pspan{1, 1, 1, 1}, kind: mAnchor, tier: Exact, unique: true, literal: true}},
		anchors:  []canchor{{from: 1, kind: 2, name: 3, rel: 4, id: 5, label: 6, span: pspan{7, 0, 8, 0}, grade: Declared, tier: Syntactic}},
		fromDeps: []uint64{3, 1 << 60, 1<<63 + 5},
	}
	got, err := decodeFacts(encodeFacts(ff, nil))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint(ff) {
		t.Fatalf("facts:\n%v\nwant\n%v", got, ff)
	}
	res := &fileRes{edges: []cedge{{from: 0, to: 9, rel: 2, ctx: 1, span: pspan{5, 5, 4, 1}, grade: Bound}},
		deps: []uint64{1, 2, 1 << 62}, supers: [][2]uint32{{1, 2}}}
	gotRes, err := decodeRes(encodeRes(res, nil))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(gotRes) != fmt.Sprint(res) {
		t.Fatalf("res:\n%v\nwant\n%v", gotRes, res)
	}
	enc := encodeFacts(ff, nil)
	for i := range enc {
		if _, err := decodeFacts(enc[:i]); err == nil {
			t.Fatalf("a blob cut at %d of %d decoded", i, len(enc))
		}
	}
}
