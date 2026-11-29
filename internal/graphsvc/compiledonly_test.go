package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// langSource is a member with a Java file and a source of a language no syntactic tier reads
// (Workspace.Unextracted), whose compile reports exact facts for both.
type langSource struct{ root, report string }

func (r *langSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	return Workspace{Root: r.root, Members: []Member{{Dir: "m", Packs: []string{"java"}}},
		Unextracted: map[string]protocol.UnextractedSources{"java": {Suffixes: []string{".kt"}, Schemes: []string{"java"}}},
		Reports:     []Report{{Action: "m:java:compile", Member: "m", Dir: filepath.Join(r.root, "m"), Pack: "java", Path: r.report}}}, nil
}

const srcK = "package p\n\nfun go() = A().run()\n"

// A compiled source of a language with no syntactic tier takes the exact facts its compile
// reports, and an answer resting on it is complete; edited and not built again, it is unread.
func TestUnextractedSourceTakesReportedFacts(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/K.kt", srcK)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeLangReport := func(kt string) {
		t.Helper()
		writeReport(t, report, map[string]string{"src/A.java": srcA})
		k := &graph.Fragment{Unit: "src/K.kt", Tier: graph.Exact, Extractor: "jvm-classes", Version: "1",
			Files: []graph.File{{Path: "src/K.kt", Digest: graph.Digest([]byte(kt)), Kind: "code"}},
			Decls: []graph.Decl{{Symbol: "java . . . p/KKt#go().", Kind: graph.KindMethod, Name: "go", Span: graph.SpanOn(3, 5, 7)}},
			Refs:  []graph.Ref{{From: "java . . . p/KKt#go().", To: jRun, Rel: graph.RelCall, Span: graph.SpanOn(3, 16, 19)}}}
		raw, err := graphwire.Encode(k)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(report, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(raw, '\n'))
		f.Close()
	}
	writeLangReport(srcK)
	s := newService(t, state, &langSource{root: root, report: report}, nil)
	ctx := context.Background()
	usages := func() query.UsagesResult {
		t.Helper()
		v, err := s.Graph(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return query.Usages(v.Graph, "A.run()")
	}
	r := usages()
	if !r.Complete || len(r.Rows) != 1 || r.Rows[0].File != "m/src/K.kt" {
		t.Fatalf("usages of A.run from the reported Kotlin facts: complete %v rows %+v coverage %+v", r.Complete, r.Rows, r.Coverage)
	}
	// Edited, not built: no facts for its content, so unread; and changed since its member's
	// build, so the fresh-facts step (front's freshener) compiles it as it would a Java file.
	writeFile(t, root, "m/src/K.kt", srcK+"// edited\n")
	if r := usages(); r.Complete || r.Coverage.Unread != 1 {
		t.Errorf("an edited, unbuilt source still counts: complete %v coverage %+v", r.Complete, r.Coverage)
	}
	if v, err := s.Graph(ctx, root); err != nil || len(v.Changed["m"]) != 1 || v.Changed["m"][0] != "m/src/K.kt" || v.Exact {
		t.Errorf("the edited Kotlin file is not changed for the fresh-facts step: changed %v exact %v (%v)", v.Changed, v.Exact, err)
	}
	// Built again: exact again.
	writeLangReport(srcK + "// edited\n")
	if r := usages(); !r.Complete || len(r.Rows) != 1 {
		t.Errorf("after the rebuild: complete %v rows %+v coverage %+v", r.Complete, r.Rows, r.Coverage)
	}
}
