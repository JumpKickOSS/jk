package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
		Reports:     []Report{fileReport("m:java:compile", filepath.Join(r.root, "m"))}, ReportKey: fileReportKey(r.report), OpenReport: openFileReport}, nil
}

const srcK = "package p\n\nfun go() = A().run()\n"

// appendKotlinFacts appends the exact facts of src/K.kt holding kt to the report, as the Java
// pack's compile does after javac's facts are in (LangFacts.append, an append in place).
func appendKotlinFacts(t *testing.T, report, kt string) {
	t.Helper()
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
	defer f.Close()
	if _, err := f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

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
		appendKotlinFacts(t, report, kt)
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

// The interleaving of TestJavaFreshFactsKotlin's failure on a loaded CI runner (JK-KYAHT): the
// build's report covers K.kt, K.kt is edited before the graph first reads that report, and the
// fresh compile then rewrites the report in two steps, javac's facts first (a whole file, moved
// into place) and the Kotlin facts appended after them. A question refreshing between the two
// read a report without K.kt: the file lost the only sign that a build reports it, so it was no
// longer changed since its build (and, older than the report, taken for one the compile left
// out), the fresh-facts step had nothing to wait on and the answer missed its use, and the rename
// after it found the facts fresh and planned without building. A report that covered the file
// once keeps it changed until a report gives it facts for its content.
func TestHalfWrittenReportKeepsEditedSourceChanged(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/K.kt", srcK)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA})
	appendKotlinFacts(t, report, srcK)
	// Edited before the graph reads the build's report (the test edits milliseconds after the
	// build); the compile that follows ran long after the edit (33 s on the runner).
	edited := srcK + "// edited\n"
	writeFile(t, root, "m/src/K.kt", edited)
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(root, "m/src/K.kt"), old, old); err != nil {
		t.Fatal(err)
	}
	s := newService(t, state, &langSource{root: root, report: report}, nil)
	ctx := context.Background()
	changed := func(when string) View {
		t.Helper()
		v, err := s.Graph(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.Changed["m"]) != 1 || v.Changed["m"][0] != "m/src/K.kt" || v.FreshFor(nil, nil) {
			t.Errorf("%s: the edited Kotlin file is not changed since its build: changed %v uncompiled %v fresh %v",
				when, v.Changed, v.Uncompiled, v.FreshFor(nil, nil))
		}
		return v
	}
	changed("before the fresh compile")
	// The fresh compile's javac step: the report holds the Java facts alone.
	writeReport(t, report, map[string]string{"src/A.java": srcA})
	changed("javac's facts in, the Kotlin facts not yet appended")
	// The Kotlin facts appended for the edited content: exact again, nothing changed.
	appendKotlinFacts(t, report, edited)
	v, err := s.Graph(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if r := query.Usages(v.Graph, "A.run()"); len(v.Changed) != 0 || !r.Complete || len(r.Rows) != 1 {
		t.Errorf("after the compile: changed %v complete %v rows %+v coverage %+v", v.Changed, r.Complete, r.Rows, r.Coverage)
	}
}
