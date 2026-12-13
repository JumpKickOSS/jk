package graph

import (
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// summariesOf renders every file summary of g, in id order.
func summariesOf(g *Graph) []string {
	var out []string
	g.FileSummaries(func(f FileSummary) bool {
		out = append(out, fmt.Sprintf("%s %s %d %v D%q R%q O%q U%q", f.Path, f.Kind, f.Tier, f.Partial,
			f.Names[DeclScheme], f.Names[RefScheme], f.Names[OwnPackage], f.Names[UsedPackage]))
		return true
	})
	return out
}

// summariesFromEdges is what summariesOf should say, read from every file's edges.
func summariesFromEdges(g *Graph) []string {
	var out []string
	g.IDPrefix("file:", func(n Node) bool {
		var names [4][]string
		add := func(k SummaryKind, s string) {
			if !slices.Contains(names[k], s) {
				names[k] = append(names[k], s)
			}
		}
		for _, e := range g.FileEdges(n.File) {
			if TypeOf(e.To) != SymbolNode {
				continue
			}
			sc, _, ok := strings.Cut(e.To, " ")
			if !ok {
				continue
			}
			pkg := PackageOf(e.To)
			if e.Rel == RelContains {
				add(DeclScheme, sc)
				if pkg != "" {
					add(OwnPackage, pkg)
				}
				continue
			}
			if sc != "local" {
				add(RefScheme, sc)
			}
			if pkg != "" && e.Grade.Grounded() {
				add(UsedPackage, pkg)
			}
		}
		out = append(out, fmt.Sprintf("%s %s %d %v D%q R%q O%q U%q", n.File, n.Kind, n.Tier, n.Partial,
			names[DeclScheme], names[RefScheme], names[OwnPackage], names[UsedPackage]))
		return true
	})
	return out
}

// sameSummaries checks got's file summaries against want's, and want's against its edges.
func sameSummaries(t *testing.T, what string, got, want *Graph) {
	t.Helper()
	w := summariesOf(want)
	if e := summariesFromEdges(want); !slices.Equal(w, e) {
		t.Fatalf("%s: the file summaries are not what the edges name:\n%s\nedges:\n%s", what, strings.Join(w, "\n"), strings.Join(e, "\n"))
	}
	if g := summariesOf(got); !slices.Equal(g, w) {
		t.Fatalf("%s: file summaries differ:\n%s\nwant:\n%s", what, strings.Join(g, "\n"), strings.Join(w, "\n"))
	}
}

// pkgFragment is a file declaring a type of one of several packages and schemes, referring to
// others, to locals and to a symbol of no named package.
func pkgFragment(r *rand.Rand, unit string, seed int) *Fragment {
	schemes := []string{"java maven g:a%d 1.0 p%d/T%d#", "go gomod example.com/m%d v1 p%d/T%d#", "kt maven g:k%d 1.0 q%d/K%d#"}
	sym := func() string {
		return fmt.Sprintf(schemes[r.IntN(len(schemes))], r.IntN(3), r.IntN(4), r.IntN(5))
	}
	f := &Fragment{Unit: unit, Tier: Syntactic, Extractor: "pkg", Version: "1",
		Files: []File{{Path: unit, Digest: fmt.Sprintf("sha256:%d", seed), Kind: []string{"code", "code", "config"}[r.IntN(3)]}}}
	own := sym()
	f.Decls = append(f.Decls, Decl{Symbol: own, Kind: KindType, Name: "T", Span: SpanOn(1, 1, 2)})
	if r.IntN(2) == 0 {
		f.Decls = append(f.Decls, Decl{Symbol: "local 1", Kind: KindVariable, Name: "v", Parent: own, Span: SpanOn(2, 1, 2)})
		f.Refs = append(f.Refs, Ref{From: own, To: "local 1", Rel: RelRead, Span: SpanOn(3, 1, 2)})
	}
	for i := range 1 + r.IntN(6) {
		to := sym()
		if r.IntN(6) == 0 {
			to = "java maven . . Unresolved#"
		}
		f.Refs = append(f.Refs, Ref{From: own, To: to, Rel: []string{RelInherits, RelRead, RelCall, RelImport}[r.IntN(4)], Span: SpanOn(10+i, 1, 2)})
	}
	return f
}

// A graph's file summaries are what its files' edges name, however it was built or written: in
// the heap, on disk from segments, an overlay over either, a delta mapped over its base, and the
// overlay merged into a new base as it is written.
func TestFileSummariesFollowEdges(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 17))
	const files = 40
	live := map[string]*Fragment{}
	for f := range files {
		u := fmt.Sprintf("src/f%02d.x", f)
		live[u] = pkgFragment(r, u, f)
	}
	put := func(l *Linker) {
		units := make([]string, 0, len(live))
		for u := range live {
			units = append(units, u)
		}
		slices.Sort(units)
		for _, u := range units {
			if err := l.Put(live[u]); err != nil {
				t.Fatal(err)
			}
		}
	}
	heapL := NewLinker("k")
	put(heapL)
	want := heapL.Compact()
	if len(want.sumNode) == 0 {
		t.Fatal("no file summarised")
	}
	sameSummaries(t, "heap", want, want)
	for _, batch := range []int{1, 5, 1 << 20} {
		dir := t.TempDir()
		l := NewLinker("k")
		l.BuildOnDisk(dir)
		l.tune.diskBatch = batch
		put(l)
		base := l.Graph()
		if base.SnapshotFile() == "" {
			t.Fatalf("batch %d: not built on disk: %v", batch, l.DiskErr())
		}
		heapL := NewLinker("k")
		put(heapL)
		sameSummaries(t, fmt.Sprintf("disk batch %d", batch), base, heapL.Compact())

		// Edits: changed, new and removed files over the mapped base.
		for step := range 4 {
			for range 3 {
				u := fmt.Sprintf("src/f%02d.x", r.IntN(files+6))
				if r.IntN(5) == 0 {
					delete(live, u)
					l.Remove(u, Syntactic)
				} else {
					live[u] = pkgFragment(r, u, 100+step)
					if err := l.Put(live[u]); err != nil {
						t.Fatal(err)
					}
				}
			}
			g := l.Graph()
			fresh := NewLinker("k")
			put(fresh)
			want := fresh.Compact()
			what := fmt.Sprintf("batch %d step %d", batch, step)
			sameSummaries(t, what+" overlay", g, want)
			if g.ov == nil {
				continue
			}
			dp := filepath.Join(dir, fmt.Sprintf("delta-%d", step))
			if err := WriteDeltaFile(dp, g); err != nil {
				t.Fatal(err)
			}
			b, _ := g.Base()
			d, err := MapDeltaFile(dp, b)
			if err != nil {
				t.Fatal(err)
			}
			sameSummaries(t, what+" delta", d, want)
			mp := filepath.Join(dir, fmt.Sprintf("merged-%d", step))
			if err := WriteSnapshotFile(mp, g); err != nil {
				t.Fatal(err)
			}
			m, err := MapSnapshotFile(mp)
			if err != nil {
				t.Fatal(err)
			}
			sameSummaries(t, what+" merged", m, want)
		}
	}
}
