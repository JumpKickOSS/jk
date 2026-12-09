package graph

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// richFragment is randomFragment with more of the model in it: exact-tier
// fragments (sometimes stale), local symbols, cross-file parents, refs and
// supertypes, prose-like unique names, file and module mentions, and anchors.
func richFragment(r *rand.Rand, unit string, tier Tier, seed int) *Fragment {
	names := []string{"A", "B", "C", "D", "E"}
	digest := fmt.Sprintf("sha256:%d", seed%3)
	f := &Fragment{Unit: unit, Tier: tier, Extractor: "rich", Version: "1",
		Files: []File{{Path: unit, Digest: digest, Kind: "code", Partial: r.IntN(9) == 0}}}
	// A place in a series and unfollowed parts, from the seed (the random stream stays as it was).
	if seed%5 == 1 {
		f.Files[0].Order = "dir\x00" + fmt.Sprint(seed%4)
	}
	if seed%7 == 2 {
		f.Files[0].Gaps = []Gap{{Line: 1 + seed%3, Text: "DO $$ …", Why: "a DO block"}}
	}
	typ := names[r.IntN(len(names))]
	pkg := strings.ToLower(typ) + fmt.Sprint(r.IntN(2))
	tsym := "lang . . . " + pkg + "/" + typ + "#"
	kind := KindType
	if r.IntN(4) == 0 {
		kind = KindInterface
	}
	f.Decls = append(f.Decls, Decl{Symbol: tsym, Kind: kind, Name: typ, Span: SpanOn(1, 1+r.IntN(2), 3), Signature: fmt.Sprint(seed % 2)})
	msym := strings.TrimSuffix(tsym, "#") + "#m()."
	if r.IntN(2) == 0 {
		f.Decls = append(f.Decls, Decl{Symbol: msym, Kind: KindMethod, Name: "m", Parent: tsym, Span: SpanOn(2, 1, 2)})
	}
	if r.IntN(3) == 0 { // a member of a type declared elsewhere
		other := names[r.IntN(len(names))]
		osym := "lang . . . " + strings.ToLower(other) + "0/" + other + "#"
		f.Decls = append(f.Decls, Decl{Symbol: osym + "x.", Kind: KindField, Name: "x", Parent: osym, Span: SpanOn(3, 1, 2)})
	}
	if r.IntN(2) == 0 { // locals
		f.Decls = append(f.Decls, Decl{Symbol: "local 1", Kind: KindVariable, Name: "v", Parent: tsym, Span: SpanOn(4, 1, 2)})
		f.Refs = append(f.Refs, Ref{From: tsym, To: "local 1", Rel: RelRead, Span: SpanOn(5, 1, 2)})
	}
	for i := 0; i < 6; i++ {
		other := names[r.IntN(len(names))]
		q := strings.ToLower(other) + fmt.Sprint(r.IntN(2)) + "." + other
		line := 10 + i
		from := tsym
		if r.IntN(4) == 0 {
			from = ""
		}
		if r.IntN(5) == 0 {
			from = "lang . . . " + strings.ToLower(other) + "0/" + other + "#" // maybe declared elsewhere
		}
		switch r.IntN(9) {
		case 0:
			f.Mentions = append(f.Mentions, Mention{From: from, Kind: MentionName, Text: other, Span: LineSpan(line), Unique: r.IntN(2) == 0})
		case 1:
			f.Mentions = append(f.Mentions, Mention{From: from, Kind: MentionQualified, Text: q, Rel: RelInherits, Span: LineSpan(line)})
		case 2:
			f.Mentions = append(f.Mentions, Mention{From: from, Kind: MentionMember, Text: q + "#m", Span: LineSpan(line)})
		case 3:
			f.Mentions = append(f.Mentions, Mention{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: other, Span: LineSpan(line)})
		case 4:
			f.Anchors = append(f.Anchors, AnchorFact{From: from, Kind: AnchorEnv, Name: other, Rel: RelDefines, Grade: Declared, Span: LineSpan(line)})
		case 5:
			f.Refs = append(f.Refs, Ref{From: from, To: "lang . . . " + q[:strings.Index(q, ".")] + "/" + other + "#", Rel: RelInherits, Span: SpanOn(line, 2, 3)})
		case 6:
			f.Mentions = append(f.Mentions, Mention{Kind: MentionFile, Text: fmt.Sprintf("f%d.x", r.IntN(10)), Span: LineSpan(line)})
		case 7:
			f.Mentions = append(f.Mentions, Mention{From: from, Kind: MentionName, Text: other, DeclKinds: []DeclKind{KindInterface}, Span: LineSpan(line)})
		default:
			f.Refs = append(f.Refs, Ref{From: from, To: "lang lib x 1 lib/" + other + "#", Rel: RelTypeRef, Span: SpanOn(line, 1, 2)})
		}
	}
	return f
}

type linkMode struct {
	name   string
	tune   linkerTuning
	loader bool
	wait   bool // wait for background compactions at random points
	adopt  bool // write, map and adopt the graph as the base at random points
	spill  bool // facts in a file (SpillTo), written in small pieces, collected often
	// delta: as the graph service runs it (MergedByOwner): every graph written, an overlay as a
	// delta file over the base snapshot, mapped and adopted; the base merged on disk at random
	// points; restarts rebuild the linker and assume the base with its delta.
	delta bool
}

// spillTuning writes facts to the file every 256 bytes and collects them past 4 KiB.
func spillTuning(t linkerTuning) linkerTuning {
	t.blobChunk, t.collectMin = 256, 4096
	return t
}

// The overlay graph after every change answers every query exactly as a
// graph built from scratch over the same fragments: with the default
// thresholds (mostly overlays), with thresholds that rebuild the base at once
// almost every time, with background compactions adopted mid-way, and with
// the linker reading fragments back through a loader instead of keeping them.
func sortedUnitKeys(m map[unitKey]*Fragment) []unitKey {
	keys := make([]unitKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b unitKey) int { return strings.Compare(a.String(), b.String()) })
	return keys
}

func TestOverlayMatchesScratch(t *testing.T) {
	modes := []linkMode{
		{name: "overlay", tune: defaultTuning},
		{name: "sync-compact", tune: linkerTuning{overlayRatio: 1, syncRatio: 1, minOverlay: 3}},
		{name: "background", tune: linkerTuning{overlayRatio: 50, syncRatio: 1 << 20, minOverlay: 1, background: true}, wait: true},
		{name: "loader", tune: defaultTuning, loader: true},
		{name: "adopt", tune: linkerTuning{overlayRatio: 50, syncRatio: 1 << 20, minOverlay: 1, background: true}, wait: true, adopt: true},
		{name: "spill", tune: spillTuning(defaultTuning), spill: true},
		{name: "heap-collect-adopt", tune: spillTuning(linkerTuning{overlayRatio: 50, syncRatio: 1 << 20, minOverlay: 1, background: true}), wait: true, adopt: true},
		{name: "spill-loader", tune: spillTuning(defaultTuning), loader: true, spill: true},
		{name: "spill-adopt", tune: spillTuning(linkerTuning{overlayRatio: 50, syncRatio: 1 << 20, minOverlay: 1, background: true}),
			wait: true, adopt: true, spill: true},
		{name: "delta", tune: defaultTuning, delta: true},
		{name: "delta-spill-loader", tune: spillTuning(defaultTuning), delta: true, spill: true, loader: true},
		// Overlays past an eighth of a base of a few edges: built as new bases on disk.
		{name: "delta-disk", tune: linkerTuning{overlayRatio: 32, syncRatio: 4, minOverlay: 1, background: true, blobChunk: 1 << 20, collectMin: 32 << 20, diskBatch: 9}, delta: true},
	}
	// The full run takes 500 steps and compares every 2nd; the gate (-short, -race) 40 steps,
	// comparing every 4th: each mode is a different path to the same graph, and the race detector
	// watches the background compactions in the first steps as well as in the last.
	steps, every := 500, 2
	if testing.Short() || raceEnabled {
		steps, every = 40, 4
	}
	// The modes run in parallel; sameWalks reads got's nodes on a goroutine each.
	stretch := walkReadStretch
	walkReadStretch = 1
	t.Cleanup(func() { walkReadStretch = stretch })
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(7, uint64(len(mode.name))))
			l := NewLinker("k")
			l.tune = mode.tune
			spillDir := t.TempDir()
			if mode.spill {
				if err := l.SpillTo(spillDir); err != nil {
					t.Fatal(err)
				}
			}
			store := map[unitKey]*Fragment{} // the content-addressed cache
			loads := 0
			if mode.loader {
				l.SetLoader(func(unit string, tier Tier) (*Fragment, error) {
					loads++
					f := store[unitKey{unit, tier}]
					if f == nil {
						return nil, fmt.Errorf("not in the store: %s", unit)
					}
					return f, nil
				})
			}
			live := map[unitKey]*Fragment{}
			fresh0 := NewLinker("k").Graph()
			merges, deltas, diskBuilds := 0, 0, 0
			if mode.delta {
				l.MergedByOwner(true)
			}
			if mode.tune.diskBatch > 0 {
				l.BuildOnDisk(t.TempDir())
			}
			var published *Graph // the delta mode's last graph as written and read back
			for step := 0; step < steps; step++ {
				unit := fmt.Sprintf("f%d.x", r.IntN(10))
				tier := Syntactic
				if r.IntN(3) == 0 {
					tier = Exact
				}
				k := unitKey{unit, tier}
				if r.IntN(6) == 0 {
					if err := l.RemoveUnit(unit, tier); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					delete(live, k)
				} else {
					f := richFragment(r, unit, tier, step)
					if err := l.Put(f); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					live[k] = f
					store[k] = f
				}
				if mode.wait && r.IntN(4) == 0 {
					l.WaitCompaction()
				}
				if mode.adopt && r.IntN(3) == 0 {
					built := l.Graph()
					p := filepath.Join(t.TempDir(), "snap.bin")
					if err := WriteSnapshotFile(p, built); err != nil {
						t.Fatal(err)
					}
					snap, err := MapSnapshotFile(p)
					if err != nil {
						t.Fatal(err)
					}
					if !l.AdoptBase(snap, built) {
						t.Fatalf("step %d: the linker did not adopt its own graph", step)
					}
					if l.AdoptBase(snap, fresh0) {
						t.Fatalf("step %d: the linker adopted another linker's graph", step)
					}
					if r.IntN(3) == 0 {
						// A restart: a linker rebuilt from the cache takes the snapshot as its base.
						rebuilt := NewLinker("k")
						rebuilt.tune = l.tune
						if mode.spill {
							if err := rebuilt.SpillTo(spillDir); err != nil {
								t.Fatal(err)
							}
						}
						for _, k := range sortedUnitKeys(live) {
							if err := rebuilt.Put(live[k]); err != nil {
								t.Fatal(err)
							}
						}
						if !rebuilt.AssumeBase(snap) {
							t.Fatalf("step %d: AssumeBase refused a snapshot", step)
						}
						l = rebuilt
					}
				}
				if mode.delta {
					before := l.diskBuilds
					built := l.Graph()
					diskBuilds += l.diskBuilds - before
					if err := l.Err(); err != nil {
						t.Fatalf("step %d: %v", step, err)
					}
					dir := t.TempDir()
					if _, has := built.BaseSum(); built.ov != nil && has && r.IntN(5) != 0 {
						p := filepath.Join(dir, "delta.bin")
						if err := WriteDeltaFile(p, built); err != nil {
							t.Fatal(err)
						}
						d, err := MapDeltaFile(p, built.ov.base)
						if err != nil {
							t.Fatal(err)
						}
						if !l.AdoptDelta(d, built) {
							t.Fatalf("step %d: the linker did not adopt its delta", step)
						}
						published = d.StandIn(built)
						deltas++
					} else {
						p := filepath.Join(dir, "snap.bin")
						if err := WriteSnapshotFile(p, built); err != nil {
							t.Fatal(err)
						}
						snap, err := MapSnapshotFile(p)
						if err != nil {
							t.Fatal(err)
						}
						if !l.AdoptBase(snap, built) {
							t.Fatalf("step %d: the linker did not adopt its own graph", step)
						}
						published = snap.StandIn(built)
					}
					if r.IntN(4) == 0 {
						rebuilt := NewLinker("k")
						rebuilt.tune = l.tune // the disk build's directory too
						if mode.spill {
							if err := rebuilt.SpillTo(t.TempDir()); err != nil {
								t.Fatal(err)
							}
						}
						if mode.loader {
							rebuilt.SetLoader(l.load)
						}
						for _, k := range sortedUnitKeys(live) {
							if err := rebuilt.Put(live[k]); err != nil {
								t.Fatal(err)
							}
						}
						if !rebuilt.AssumeBase(published) {
							t.Fatalf("step %d: AssumeBase refused a graph with a delta", step)
						}
						l = rebuilt
					}
				}
				if step%every != 0 {
					continue
				}
				if published != nil {
					fresh := NewLinker("k")
					for _, k := range sortedUnitKeys(live) {
						if err := fresh.Put(live[k]); err != nil {
							t.Fatal(err)
						}
					}
					sameGraph(t, fmt.Sprintf("%s step %d (as written)", mode.name, step), published, fresh.Compact())
				}
				inc := l.Graph()
				if err := l.Err(); err != nil {
					t.Fatalf("step %d: %v", step, err)
				}
				if inc.ov != nil {
					var merged, want bytes.Buffer
					if err := writeMerged(&merged, inc); err != nil {
						t.Fatalf("step %d: merged write: %v", step, err)
					}
					if err := WriteSnapshot(&want, inc); err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(merged.Bytes(), want.Bytes()) {
						t.Fatalf("step %d: the merged snapshot (%d bytes) differs from the materialised one (%d bytes)", step, merged.Len(), want.Len())
					}
					merges++
				}
				fresh := NewLinker("k")
				keys := make([]unitKey, 0, len(live))
				for k := range live {
					keys = append(keys, k)
				}
				slices.SortFunc(keys, func(a, b unitKey) int { return strings.Compare(a.String(), b.String()) })
				r2 := rand.New(rand.NewPCG(uint64(step), 9))
				r2.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
				for _, k := range keys {
					if err := fresh.Put(live[k]); err != nil {
						t.Fatal(err)
					}
				}
				sameGraph(t, fmt.Sprintf("%s step %d", mode.name, step), inc, fresh.Compact())
			}
			if mode.name == "overlay" && merges == 0 {
				t.Error("no overlaid graph to write merged")
			}
			if mode.delta {
				if deltas == 0 {
					t.Error("no delta written")
				}
				if mode.tune.diskBatch > 0 && (l.DiskErr() != nil || diskBuilds < 3) {
					t.Errorf("disk builds: %d (want several), last error %v", diskBuilds, l.DiskErr())
				}
				if _, now := l.Compactions(); now > 0 {
					t.Errorf("%d bases built in the heap for an overlay", now)
				}
			}
			if mode.spill && (!l.Spilled() || l.Err() != nil) {
				t.Fatalf("spilled %v, err %v", l.Spilled(), l.Err())
			}
			if mode.loader && loads == 0 {
				t.Error("the loader was never used")
			}
			if mode.loader {
				for _, u := range l.units {
					if u.frag != nil {
						t.Fatal("a fragment was kept although a loader is set")
					}
				}
			}
		})
	}
}

// sameGraph compares every query of two graphs.
func sameGraph(t *testing.T, what string, got, want *Graph) {
	t.Helper()
	if a, b := allNodes(got), allNodes(want); !slices.Equal(a, b) {
		t.Fatalf("%s: nodes differ:\n%s\nwant:\n%s", what, strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
	if a, b := allEdges(got), allEdges(want); !slices.Equal(a, b) {
		t.Fatalf("%s: edges differ:\n%s\nwant:\n%s", what, strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
	gn, ge := got.Size()
	wn, we := want.Size()
	if gn != wn || ge != we {
		t.Fatalf("%s: size %d/%d, want %d/%d", what, gn, ge, wn, we)
	}
	if !slices.Equal(got.Stale(), want.Stale()) {
		t.Fatalf("%s: stale %v, want %v", what, got.Stale(), want.Stale())
	}
	sameSummaries(t, what, got, want)
	var ids []string
	names := map[string]bool{}
	var files []string
	want.Nodes(func(n Node) bool {
		ids = append(ids, n.ID)
		names[n.Name] = true
		if n.Type == FileNode {
			files = append(files, n.File)
		}
		return true
	})
	ids = append(ids, "lang . . . zz/Gone#", FileID("f99.x"))
	for _, id := range ids {
		gnode, gok := got.Node(id)
		wnode, wok := want.Node(id)
		if gok != wok || !same(gnode, wnode) {
			t.Fatalf("%s: Node(%s) = %+v %v, want %+v %v", what, id, gnode, gok, wnode, wok)
		}
		if !same(got.Outgoing(id), want.Outgoing(id)) {
			t.Fatalf("%s: Outgoing(%s):\n%v\nwant\n%v", what, id, got.Outgoing(id), want.Outgoing(id))
		}
		if !same(got.Incoming(id), want.Incoming(id)) {
			t.Fatalf("%s: Incoming(%s):\n%v\nwant\n%v", what, id, got.Incoming(id), want.Incoming(id))
		}
		if !same(got.Reach(id, Both, 3), want.Reach(id, Both, 3)) {
			t.Fatalf("%s: Reach(%s) differs", what, id)
		}
		if !same(got.Members(id), want.Members(id)) {
			t.Fatalf("%s: Members(%s) differs", what, id)
		}
	}
	sameWalks(t, what, got, want, ids)
	for i := 0; i+1 < len(ids); i += 3 {
		gp, gok := got.ShortestPath(ids[i], ids[i+1], PathOptions{Undirected: true})
		wp, wok := want.ShortestPath(ids[i], ids[i+1], PathOptions{Undirected: true})
		if gok != wok || !same(gp, wp) {
			t.Fatalf("%s: ShortestPath(%s, %s) = %v, want %v", what, ids[i], ids[i+1], gp, wp)
		}
	}
	for n := range names {
		for _, q := range []string{n, strings.ToUpper(n), n[:min(1, len(n))]} {
			ga, gt := got.Find(q, 0)
			wa, wt := want.Find(q, 0)
			if gt != wt || !same(ga, wa) {
				t.Fatalf("%s: Find(%q) = %d %v, want %d %v", what, q, gt, ga, wt, wa)
			}
			ga, gt = got.Prefix(q, 2)
			wa, wt = want.Prefix(q, 2)
			if gt != wt || !same(ga, wa) {
				t.Fatalf("%s: Prefix(%q) = %d %v, want %d %v", what, q, gt, ga, wt, wa)
			}
		}
	}
	for _, prefix := range []string{"file:", "env:", "lang ", "local ", "zz"} {
		var a, b []string
		got.IDPrefix(prefix, func(n Node) bool { a = append(a, n.ID); return true })
		want.IDPrefix(prefix, func(n Node) bool { b = append(b, n.ID); return true })
		if !slices.Equal(a, b) {
			t.Fatalf("%s: IDPrefix(%q) = %v, want %v", what, prefix, a, b)
		}
	}
	files = append(files, "f99.x")
	for _, p := range files {
		if !same(got.FileEdges(p), want.FileEdges(p)) {
			t.Fatalf("%s: FileEdges(%s):\n%v\nwant\n%v", what, p, got.FileEdges(p), want.FileEdges(p))
		}
	}
	var a, b bytes.Buffer
	if err := WriteSnapshot(&a, got); err != nil {
		t.Fatal(err)
	}
	if err := WriteSnapshot(&b, want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("%s: snapshots differ", what)
	}
}

// Local symbols are file-scoped nodes: equal ids in two files are two nodes,
// they never answer a name lookup, and a reference to one stays in its file.
func TestLinkerLocalSymbols(t *testing.T) {
	mk := func(p string) *Fragment {
		return &Fragment{Unit: p, Tier: Syntactic, Extractor: "s", Version: "1", Files: file(p),
			Decls: []Decl{
				{Symbol: "lang . . . p/F().", Kind: KindFunction, Name: "F", Span: SpanOn(1, 1, 2)},
				{Symbol: "local 0", Kind: KindVariable, Name: "count", Parent: "lang . . . p/F().", Span: SpanOn(2, 5, 10)},
			},
			Refs:     []Ref{{From: "lang . . . p/F().", To: "local 0", Rel: RelWrite, Span: SpanOn(3, 1, 6)}},
			Mentions: []Mention{{From: "lang . . . p/F().", Kind: MentionName, Text: "count", Span: SpanOn(4, 1, 6)}},
		}
	}
	g := link(t, mk("a.x"), mk("b.x"))
	la, lb := LocalNodeID("a.x", "0"), LocalNodeID("b.x", "0")
	na, ok := g.Node(la)
	if !ok || na.Name != "count" || na.File != "a.x" || na.Label() != "count" {
		t.Fatalf("local node in a.x: %+v %v", na, ok)
	}
	if !g.Has(lb) || g.Has("local 0") {
		t.Error("local nodes are not per file")
	}
	if in := g.Incoming(la, RelWrite); len(in) != 1 || in[0].File != "a.x" {
		t.Errorf("writes of a.x's local: %v", in)
	}
	for _, e := range g.FileEdges("b.x") {
		if e.To == la {
			t.Errorf("b.x reaches a.x's local: %v", e)
		}
	}
	for _, e := range g.Occurrences(la) {
		if e.Rel == RelReference {
			t.Errorf("a name mention resolved to a local: %v", e)
		}
	}
	if p, id, ok := ParseLocalNodeID(LocalNodeID("dir with space/x.go", "12")); !ok || p != "dir with space/x.go" || id != "12" {
		t.Errorf("ParseLocalNodeID: %q %q %v", p, id, ok)
	}
}

// A read-back failure leaves Put without effect.
func TestLinkerLoaderFailure(t *testing.T) {
	l := NewLinker("")
	l.SetLoader(func(string, Tier) (*Fragment, error) { return nil, fmt.Errorf("evicted") })
	if err := l.Put(cartFragment()); err != nil {
		t.Fatal(err)
	}
	// A second unit covering the file, then a third: merging needs the first
	// two back, the syntactic one is rebuilt from the file's facts, the exact
	// one must be read back and cannot be.
	ex := cartExact()
	if err := l.Put(ex); err != nil {
		t.Fatalf("the syntactic facts are rebuilt, no read needed: %v", err)
	}
	other := cartFragment()
	other.Unit = "other"
	before := allEdges(l.Graph())
	if err := l.Put(other); err == nil {
		t.Fatal("a merge that needed an evicted fragment succeeded")
	}
	if after := allEdges(l.Graph()); !slices.Equal(before, after) {
		t.Error("a failed Put changed the graph")
	}
}

// same is reflect.DeepEqual with a nil and an empty slice or map equal.
func same(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Kind() == vb.Kind() && (va.Kind() == reflect.Slice || va.Kind() == reflect.Map) && va.Len() == 0 && vb.Len() == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}
