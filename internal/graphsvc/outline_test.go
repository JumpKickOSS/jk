package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// outlineX is an outline-tier extractor for *.out files: one declaration per line.
var outlineX = graph.ExtractorFunc{ExtractorName: "test-outline", ExtractorVersion: "1", ExtractorTier: graph.Outline}

func init() {
	outlineX.Func = func(p string, src []byte) (*graph.Fragment, error) {
		b := graph.NewBuilder(outlineX, p, src, "test")
		for i, line := range strings.Split(strings.TrimSpace(string(src)), "\n") {
			name := strings.TrimSpace(line)
			sym := graph.Symbol{Scheme: "outline", Descriptors: []graph.Descriptor{{Kind: graph.Namespace, Name: p}, {Kind: graph.Type, Name: name}}}
			b.Decl(graph.Decl{Symbol: sym.String(), Kind: graph.KindModule, Name: name, Span: graph.SpanOn(i+1, 1, len(name)+1)})
		}
		return b.Build(), nil
	}
}

// A file only an outline extractor reads is a file of tier outline, and its declarations are
// outline facts: an answer over it says "tier outline"; its facts are replaced when it changes
// and dropped when it goes, in this process and in the next one, which reads them back.
func TestOutlineFilesInTheService(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":     fixture["go.mod"],
		"a.go":       fixture["a.go"],
		"b.go":       fixture["b.go"],
		"deploy.out": "Alpha\nBravo\n",
	})
	ctx := context.Background()
	start := func() *Service {
		s := newService(t, state, &fakeSource{root: root, exact: true}, nil)
		s.register = func(r *graph.Registry) error { return r.Register(outlineX, graph.Rule{Glob: "*.out"}) }
		return s
	}
	s := start()
	v, err := s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if fileTier(t, v.Graph, "deploy.out") != graph.Outline {
		t.Fatalf("deploy.out: tier %v", fileTier(t, v.Graph, "deploy.out"))
	}
	if n, ok := findDecl(t, v.Graph, "Bravo"); !ok || n.Tier != graph.Outline {
		t.Fatalf("Bravo %+v", n)
	}
	o := query.FileOutline(v.Graph, "deploy.out")
	if a := v.For(o.Coverage); a.Tier != "outline" || !strings.HasPrefix(a.Note, "tier outline: declarations and structure with line ranges") {
		t.Errorf("an outline answer in an exact workspace: tier %q note %q", a.Tier, a.Note)
	}
	if a := v.For(query.Find(v.Graph, "Hello").Coverage); a.Tier != "exact" {
		t.Errorf("a find over code: tier %q", a.Tier)
	}
	f := query.Find(v.Graph, "*o")
	if a := v.For(f.Coverage); a.Tier != "mixed" || !strings.HasPrefix(a.Note, "tier mixed: 1 of 3 files this answer rests on have only outline facts") {
		t.Errorf("a find over code and an outline file: tier %q note %q (coverage %+v)", a.Tier, a.Note, f.Coverage)
	}
	if st := mustStatus(t, s, root); st.OutlineFiles != 1 {
		t.Errorf("status: %d outline files, want 1", st.OutlineFiles)
	}
	s.Close()

	s = start()
	v = mustGraph(t, s, root)
	if n, ok := findDecl(t, v.Graph, "Bravo"); !ok || n.Tier != graph.Outline {
		t.Fatalf("read back: Bravo %+v", n)
	}
	writeFile(t, root, "deploy.out", "Alpha\nCharlie\n")
	v = mustGraph(t, s, root)
	if _, ok := findDecl(t, v.Graph, "Bravo"); ok {
		t.Error("Bravo outlived the edit that removed it")
	}
	if _, ok := findDecl(t, v.Graph, "Charlie"); !ok {
		t.Error("no Charlie after the edit")
	}
	if err := os.Remove(filepath.Join(root, "deploy.out")); err != nil {
		t.Fatal(err)
	}
	v = mustGraph(t, s, root)
	if _, ok := findDecl(t, v.Graph, "Alpha"); ok {
		t.Error("Alpha outlived its file")
	}
}
