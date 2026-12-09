//go:build unix

package graph_test

import (
	"fmt"
	"math/rand/v2"
	"runtime/debug"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// The code-file index of a base mapped from disk (what the first usages question asks for, and a
// service warms on every new graph) reads the file summaries the base was written with, never
// the files' edges: with the edge sections unreadable it is still computed. Reading every file's
// edges held 29 MiB of a 450,000-edge base's pages at once (query's
// TestCodeFilesReadNoEdgesOfAMappedBase measures that outside -short).
func TestCodeFilesReadNoEdgesOfAMappedBase(t *testing.T) {
	const files, decls, refs = 40, 5, 150
	sym := func(i int) string { return fmt.Sprintf("lang . . . p%d/T%d#m%d().", i%7, i/decls, i%decls) }
	r := rand.New(rand.NewPCG(7, 1))
	l := graph.NewLinker("k")
	l.BuildOnDisk(t.TempDir())
	for f := range files {
		p := fmt.Sprintf("src/p%d/F%d.x", f%7, f)
		fr := &graph.Fragment{Unit: p, Tier: graph.Syntactic, Extractor: "t", Version: "1",
			Files: []graph.File{{Path: p, Digest: "sha256:0", Kind: query.FileKindCode}}}
		for d := range decls {
			fr.Decls = append(fr.Decls, graph.Decl{Symbol: sym(f*decls + d), Kind: graph.KindMethod, Name: fmt.Sprint("m", d), Span: graph.SpanOn(1+d, 1, 2)})
		}
		for i := range refs {
			fr.Refs = append(fr.Refs, graph.Ref{From: sym(f * decls), To: sym(r.IntN(files * decls)), Rel: graph.RelCall, Span: graph.SpanOn(100+i, 1, 2)})
		}
		if err := l.Put(fr); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	if g.SnapshotFile() == "" {
		t.Fatalf("not built on disk: %v", l.DiskErr())
	}
	restore := graph.ProtectEdges(t, g)
	defer restore()
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	read := func(f func()) (fault any) {
		defer func() { fault = recover() }()
		f()
		return nil
	}
	// The protection holds: a file's edges cannot be read.
	if read(func() { g.FileEdges("src/p0/F0.x") }) == nil {
		t.Fatal("a file's edges were read with the edge sections protected")
	}
	computed := false
	if fault := read(func() { computed = query.Warm(g) }); fault != nil {
		t.Fatalf("the code-file index read the base's edge sections: %v", fault)
	}
	if !computed {
		t.Fatal("the index was not computed")
	}
}
