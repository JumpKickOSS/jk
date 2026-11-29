package graphsvc

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol/graphwire"
)

// reportSource is a Java workspace with one member whose compile writes a fact report.
type reportSource struct {
	root   string
	report string
	listed bool // Workspace lists the report (a plan declared it)
}

func (r *reportSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w := Workspace{Root: r.root, Members: []Member{{Dir: "m", Packs: []string{"java"}}}}
	if r.listed {
		w.Reports = []Report{{Action: "m:java:compile", Member: "m", Dir: filepath.Join(r.root, "m"), Pack: "java", Path: r.report}}
	}
	return w, nil
}

const (
	jA    = "java . . . p/A#"
	jRun  = "java . . . p/A#run()."
	jRunI = "java . . . p/A#run(int)."
	jB    = "java . . . p/B#"
	jGo   = "java . . . p/B#go()."
)

const (
	srcA = "package p;\nclass A {\n  void run() {}\n  void run(int n) {}\n}\n"
	srcB = "package p;\nclass B {\n  void go() { new A().run(); }\n}\n"
)

// writeReport writes the member's report: one exact fragment per file, paths relative to the
// member, digests of the given contents.
func writeReport(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var b strings.Builder
	for _, p := range []string{"src/A.java", "src/B.java"} {
		body, ok := files[p]
		if !ok {
			continue
		}
		f := &graph.Fragment{Unit: p, Tier: graph.Exact, Extractor: "javac", Version: "1",
			Files: []graph.File{{Path: p, Digest: graph.Digest([]byte(body)), Kind: "code"}}}
		switch p {
		case "src/A.java":
			f.Decls = []graph.Decl{
				{Symbol: jA, Kind: graph.KindType, Name: "A", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jRun, Kind: graph.KindMethod, Name: "run", Parent: jA, Span: graph.SpanOn(3, 8, 11)},
				{Symbol: jRunI, Kind: graph.KindMethod, Name: "run", Parent: jA, Span: graph.SpanOn(4, 8, 11)},
			}
		case "src/B.java":
			f.Decls = []graph.Decl{
				{Symbol: jB, Kind: graph.KindType, Name: "B", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jGo, Kind: graph.KindMethod, Name: "go", Parent: jB, Span: graph.SpanOn(3, 8, 10)},
			}
			f.Refs = []graph.Ref{{From: jGo, To: jRun, Rel: graph.RelCall, Span: graph.SpanOn(3, 23, 26)}}
		}
		raw, err := graphwire.Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Exact facts from a build's report: the files they cover answer exactly and are not parsed; an
// edit not yet built answers from its syntactic parse and says so; the next report makes it exact
// again; a report that is gone (a failed compile) leaves the facts that still fit; a later daemon
// keeps them without being told of the report again.
func TestReportFacts(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	src := &reportSource{root: root, report: report, listed: true}
	s := newService(t, state, src, nil)
	ctx := context.Background()

	usages := func(q string) query.UsagesResult {
		t.Helper()
		v, err := s.Graph(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return query.Usages(v.Graph, q)
	}
	r := usages("A.run()")
	if !r.Complete || len(r.Rows) != 1 || r.Rows[0].Holder.ID != jGo {
		t.Fatalf("usages of A.run from the report: complete %v rows %+v", r.Complete, r.Rows)
	}
	if r := usages("A.run(int)"); len(r.Targets) != 1 || len(r.Rows) != 0 || !r.Complete {
		t.Errorf("the other overload: targets %d rows %d complete %v", len(r.Targets), len(r.Rows), r.Complete)
	}
	st, _ := s.Status(ctx, root)
	if st.Extracted != 0 {
		t.Errorf("%d files parsed; the report's facts cover both", st.Extracted)
	}
	v, _ := s.Graph(ctx, root)
	if v.Tier != "exact" || !v.Exact {
		t.Errorf("view: tier %s exact %v note %q", v.Tier, v.Exact, v.Note)
	}

	// An edit not built yet: B is parsed, its answer syntactic, and the view says why.
	edited := srcB + "// edited\n"
	writeFile(t, root, "m/src/B.java", edited)
	if r := usages("A.run()"); r.Complete {
		t.Errorf("an edited, unbuilt file still counts as exact: %+v", r.Coverage)
	}
	v, _ = s.Graph(ctx, root)
	if v.Tier != "mixed" || !strings.Contains(v.Note, "since its last build") || !strings.Contains(v.Note, "m/src/B.java") {
		t.Errorf("view after the edit: tier %s note %q", v.Tier, v.Note)
	}
	if st, _ := s.Status(ctx, root); st.Extracted != 1 {
		t.Errorf("%d files parsed after the edit, want 1 (B)", st.Extracted)
	}

	// The next build's report: exact again.
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": edited})
	if r := usages("A.run()"); !r.Complete || len(r.Rows) != 1 {
		t.Errorf("after the rebuild: complete %v rows %+v", r.Complete, r.Rows)
	}

	// A failed compile removes the report: the facts that fit stay.
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	if r := usages("A.run()"); !r.Complete {
		t.Errorf("a removed report dropped facts that still fit: %+v", r.Coverage)
	}
	s.Close()

	// A later daemon: the facts persist, and the report it was not told of again is still read.
	// A report that no longer covers A (never parsed: its facts were exact): A is parsed now.
	writeReport(t, report, map[string]string{"src/B.java": edited})
	src.listed = false
	s = newService(t, state, src, nil)
	r = usages("A.run()")
	if r.Complete || len(r.Targets) == 0 {
		t.Errorf("a report that no longer covers A left A's facts, or A is gone: complete %v targets %d", r.Complete, len(r.Targets))
	}
	if st, _ := s.Status(ctx, root); st.Extracted != 1 {
		t.Errorf("%d files parsed by the later daemon, want 1 (A, whose facts went)", st.Extracted)
	}
}

// streamLines hashes and hands over lines longer than its buffer, holds back surrounding white
// space, skips empty lines, and materialises only the lines asked for.
func TestStreamLines(t *testing.T) {
	long := `{"unit":"x","symbols":[` + strings.Repeat(`"a",`, 100_000) + `"b"]}`
	body := "  first \r\n\n" + long + "\nlast"
	p := filepath.Join(t.TempDir(), "r.jsonl")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	err := streamLines(p, func(i int) bool { return i != 0 }, func(i int, head []byte, sum [32]byte, full []byte) error {
		want := []string{"first", long, "last"}[i]
		if sha256.Sum256([]byte(want)) != sum {
			t.Errorf("line %d: digest of another text", i)
		}
		if i == 0 && full != nil || i > 0 && string(full) != want {
			t.Errorf("line %d: whole %d bytes", i, len(full))
		}
		if len(head) > headMax || !strings.HasPrefix(want, string(head)) {
			t.Errorf("line %d: head %q", i, head[:min(len(head), 20)])
		}
		got = append(got, string(head[:min(len(head), 5)]))
		return nil
	})
	if err != nil || strings.Join(got, "|") != `first|{"uni|last` {
		t.Errorf("lines %q, err %v", got, err)
	}
}
