package graphsvc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/graph"
)

// recallStats compares the syntactic tier's use sites of a set of symbols with the exact tier's.
type recallStats struct {
	symbols         int
	exact, syn, hit int                 // sites: exact, syntactic (in files the exact tier read), both
	synByGrade      map[graph.Grade]int // syntactic sites by grade
	hitByGrade      map[graph.Grade]int // ... of them also exact
	zero            int                 // symbols with exact uses and no syntactic one
}

func (r recallStats) recall() float64    { return ratio(r.hit, r.exact) }
func (r recallStats) precision() float64 { return ratio(r.hit, r.syn) }

func ratio(a, b int) float64 {
	if b == 0 {
		return 1
	}
	return float64(a) / float64(b)
}

func (r recallStats) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d symbols, %d exact sites, %d syntactic sites, %d in both: recall %.1f %%, precision %.1f %%; %d symbols found no use",
		r.symbols, r.exact, r.syn, r.hit, 100*r.recall(), 100*r.precision(), r.zero)
	for g := graph.Bound; g <= graph.Ambiguous; g++ {
		if r.synByGrade[g] > 0 {
			fmt.Fprintf(&b, "\n  %-9s %5d syntactic sites, %5d exact too (precision %.1f %%)", g, r.synByGrade[g], r.hitByGrade[g], 100*ratio(r.hitByGrade[g], r.synByGrade[g]))
		}
	}
	return b.String()
}

var useRels = []string{graph.RelCall, graph.RelReference}

func siteKey(e graph.Edge) string {
	return fmt.Sprintf("%s:%d:%d", e.File, e.Span.Start.Line, e.Span.Start.Col)
}

// compareTiers measures syntactic recall and precision over syms against the exact graph.
func compareTiers(exact, syn *graph.Graph, syms []string, exactFiles map[string]bool) recallStats {
	r := recallStats{synByGrade: map[graph.Grade]int{}, hitByGrade: map[graph.Grade]int{}}
	for _, id := range syms {
		want := map[string]bool{}
		for _, e := range exact.Incoming(id, useRels...) {
			if e.File != "" {
				want[siteKey(e)] = true
			}
		}
		if len(want) == 0 {
			continue
		}
		r.symbols++
		r.exact += len(want)
		seen := map[string]bool{}
		found := 0
		for _, e := range syn.Incoming(id, useRels...) {
			k := siteKey(e)
			if e.File == "" || !exactFiles[e.File] || seen[k] {
				continue
			}
			seen[k] = true
			r.syn++
			r.synByGrade[e.Grade]++
			if want[k] {
				r.hit++
				found++
				r.hitByGrade[e.Grade]++
			}
		}
		if found == 0 {
			r.zero++
		}
	}
	return r
}

// TestSyntacticRecallOnRepository compares the syntactic tier's uses of this repository's methods
// and functions with the exact tier's (go/types, host platform): every one declared in the
// module with at least one exact use, sites matched by file, line and column. It logs recall and
// precision per grade (internal/graphsvc/BENCH.md records them) and fails below a floor.
// JK_RECALL_DIR measures another tree (a copy, for stable numbers).
func TestSyntacticRecallOnRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: type-checks the repository")
	}
	if raceEnabled {
		t.Skip("-race: parses pass the syntactic tier's deadlines and stop early, so recall means nothing")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if d := os.Getenv("JK_RECALL_DIR"); d != "" {
		root = d
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skip("not in the repository")
	}
	ctx := context.Background()
	// The module's own packages on this platform, as go list ./... sees them: no fixture under
	// testdata, no other platform's pass.
	files := slices.DeleteFunc(trackedGo(t, root), func(p string) bool {
		return strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/testdata/")
	})
	x := &gograph.Member{Env: []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod"}, Root: root, Dir: root, Platforms: []string{}}
	res, err := x.Extract(ctx, files)
	if err != nil {
		t.Skipf("exact tier unavailable: %v", err)
	}
	l := graph.NewLinker(root)
	exactFiles := map[string]bool{}
	for _, f := range res.Fragments {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
		for _, file := range f.Files {
			exactFiles[file.Path] = true
		}
	}
	exact := l.Graph()

	s := New(Config{StateDir: t.TempDir()}, &dirSource{root: root})
	defer s.Close()
	v, err := s.Graph(ctx, root)
	if err != nil {
		t.Fatal(err)
	}

	var methods, funcs []string
	exact.Nodes(func(n graph.Node) bool {
		if n.Tier == graph.Exact && exactFiles[n.File] {
			switch n.Kind {
			case graph.KindMethod:
				methods = append(methods, n.ID)
			case graph.KindFunction:
				funcs = append(funcs, n.ID)
			}
		}
		return true
	})
	slices.Sort(methods)
	slices.Sort(funcs)
	m := compareTiers(exact, v.Graph, methods, exactFiles)
	f := compareTiers(exact, v.Graph, funcs, exactFiles)
	t.Logf("methods:   %s", m)
	t.Logf("functions: %s", f)
	putBytes := "go gomod jumpkick.build/jk . `jumpkick.build/jk/internal/cas`/Store#PutBytes()."
	pb := compareTiers(exact, v.Graph, []string{putBytes}, exactFiles)
	t.Logf("Store.PutBytes: %s", pb)
	// Floors well below what was measured (BENCH.md), so the test catches a regression of the
	// linker's narrowing, not a new file.
	if m.recall() < 0.85 || m.precision() < 0.7 {
		t.Errorf("method uses: recall %.2f precision %.2f, want at least 0.85 and 0.70", m.recall(), m.precision())
	}
	if p := ratio(m.hitByGrade[graph.Inferred], m.synByGrade[graph.Inferred]); p < 0.8 {
		t.Errorf("inferred method uses: precision %.2f, want at least 0.80", p)
	}
	if p := ratio(m.hitByGrade[graph.Declared], m.synByGrade[graph.Declared]); p < 0.99 {
		t.Errorf("declared method uses: precision %.2f, want at least 0.99", p)
	}
	if f.recall() < 0.95 {
		t.Errorf("function uses: recall %.2f, want at least 0.95", f.recall())
	}
	if pb.symbols == 1 && pb.recall() < 0.9 {
		t.Errorf("Store.PutBytes: recall %.2f, want at least 0.9", pb.recall())
	}
}
