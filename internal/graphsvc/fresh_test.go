package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol/graphwire"
)

// writeIntReport is writeReport with B calling A.run(int), whose exact id (by signature) is not
// the syntactic tier's (by source order: run(+1)).
func writeIntReport(t *testing.T, path, a, b string) {
	t.Helper()
	var out strings.Builder
	for _, f := range []*graph.Fragment{
		{Unit: "src/A.java", Tier: graph.Exact, Extractor: "javac", Version: "1",
			Files: []graph.File{{Path: "src/A.java", Digest: graph.Digest([]byte(a)), Kind: "code"}},
			Decls: []graph.Decl{
				{Symbol: jA, Kind: graph.KindType, Name: "A", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jRun, Kind: graph.KindMethod, Name: "run", Parent: jA, Signature: "void run()", Span: graph.SpanOn(3, 8, 11)},
				{Symbol: jRunI, Kind: graph.KindMethod, Name: "run", Parent: jA, Signature: "void run(int n)", Span: graph.SpanOn(4, 8, 11)},
			}},
		{Unit: "src/B.java", Tier: graph.Exact, Extractor: "javac", Version: "1",
			Files: []graph.File{{Path: "src/B.java", Digest: graph.Digest([]byte(b)), Kind: "code"}},
			Decls: []graph.Decl{
				{Symbol: jB, Kind: graph.KindType, Name: "B", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jGo, Kind: graph.KindMethod, Name: "go", Parent: jB, Span: graph.SpanOn(3, 8, 10)},
			},
			Refs: []graph.Ref{{From: jGo, To: jRunI, Rel: graph.RelCall, Span: graph.SpanOn(3, 23, 26)}}},
	} {
		raw, err := graphwire.Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(raw)
		out.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// After a body edit of the file that declares a method, and before a build, the unchanged
// caller's compiler fact stays in the answer (bound), the edited file's own facts are syntactic,
// and the view lists the file as changed since its build: a build of its member would change the
// facts (FreshFor). Before any build the member is unbuilt; after the build, fresh.
func TestEditKeepsOtherFilesExactUses(t *testing.T) {
	const srcBI = "package p;\nclass B {\n  void go() { new A().run(1); }\n}\n"
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcBI)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	src := &reportSource{root: root, report: report, listed: true}
	s := newService(t, state, src, nil)
	ctx := context.Background()
	view := func() View {
		t.Helper()
		v, err := s.Graph(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := view(); !slices.Equal(v.Unbuilt, []string{"m"}) || v.FreshFor([]string{"m"}, nil) || !v.FreshFor([]string{"other"}, nil) {
		t.Errorf("before a build: unbuilt %v, fresh %v", v.Unbuilt, v.FreshFor([]string{"m"}, nil))
	}
	// Sources the compile gives no facts: a fixture, and a test source (as under -S).
	writeFile(t, root, "m/src/Fixture.java", "package p;\nclass Fixture {}\n")
	writeFile(t, root, "m/src/test/ATest.java", "package p;\nclass ATest {}\n")
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{"m/src/Fixture.java", "m/src/test/ATest.java", "m/src/A.java", "m/src/B.java"} {
		if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeIntReport(t, report, srcA, srcBI)
	v := view()
	// The fixture sits among the sources the compile read, older than its report: the compile
	// left it out, and no build compiles it (leftOut). The test source's tree no report covers.
	if !slices.Equal(v.Uncompiled["m"], []string{"m/src/test/ATest.java"}) || !v.Graph.NoBuild("m/src/Fixture.java") {
		t.Fatalf("uncompiled %v, NoBuild(Fixture) %v", v.Uncompiled, v.Graph.NoBuild("m/src/Fixture.java"))
	}
	// The test source may be one a build with the tests compiles: not fresh, unless a passing
	// compile of the tests left it without facts.
	if v.FreshFor(nil, nil) || !v.FreshFor(nil, func(p string) bool { return p == "m/src/test/ATest.java" }) {
		t.Errorf("fresh with an uncompiled test source %v, with it known as never compiled %v", v.FreshFor(nil, nil), v.FreshFor(nil, func(p string) bool { return p == "m/src/test/ATest.java" }))
	}
	if err := os.Remove(filepath.Join(root, "m/src/test/ATest.java")); err != nil {
		t.Fatal(err)
	}
	v = view()
	if len(v.Unbuilt) != 0 || len(v.Changed) != 0 || !v.FreshFor(nil, nil) {
		t.Errorf("after the build: unbuilt %v, changed %v, fresh %v", v.Unbuilt, v.Changed, v.FreshFor(nil, nil))
	}
	sites := func(v View) []string {
		var out []string
		for _, e := range query.Usages(v.Graph, "A.run(int)").Sites {
			out = append(out, e.File+" "+e.Grade.String())
		}
		return out
	}
	if got := sites(v); !slices.Equal(got, []string{"m/src/B.java bound"}) {
		t.Fatalf("built: %v", got)
	}

	// A body edit of A that moves its lines.
	writeFile(t, root, "m/src/A.java", "// a comment\n"+srcA)
	v = view()
	if !slices.Equal(v.Changed["m"], []string{"m/src/A.java"}) || v.FreshFor([]string{"m"}, nil) || v.Tier != "mixed" {
		t.Errorf("after the edit: changed %v, fresh %v, tier %s", v.Changed, v.FreshFor([]string{"m"}, nil), v.Tier)
	}
	if got := sites(v); !slices.Equal(got, []string{"m/src/B.java bound"}) {
		t.Errorf("after the edit, before a build: %v, want B's call kept as a compiler fact", got)
	}
	if n, ok := v.Graph.Node(jRunI); !ok || n.Span.Line() != 5 || n.Tier != graph.Syntactic {
		t.Errorf("A.run(int) after the edit: %+v %v, want its syntactic declaration on line 5", n, ok)
	}
}

// A member whose compile had no sources (tests alone, under skip-tests) writes an empty report:
// its test sources are never-compiled files, listed for the background compile, and its facts
// are not fresh until a build with the tests compiled covers them.
func TestEmptyReportMemberIsUncompiled(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/test/ATest.java", "package p;\nclass ATest { void t() { A.run(); } }\n")
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
	v, err := s.Graph(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.Uncompiled["m"], []string{"m/src/test/ATest.java"}) || v.FreshFor(nil, nil) {
		t.Errorf("uncompiled %v, fresh %v", v.Uncompiled, v.FreshFor(nil, nil))
	}
}

// An edit that lands just after a build, before the graph read that build's report: the report
// covers the file for the content the compile read, so the file is changed since its build (the
// fresh-facts step compiles it), not a source no build compiled, and the answer is not complete.
// Both with no earlier facts (the graph's first look at the member) and with older ones.
func TestEditBeforeReportReadIsChanged(t *testing.T) {
	const srcBI = "package p;\nclass B {\n  void go() { new A().run(1); }\n}\n"
	for _, earlier := range []bool{false, true} {
		t.Run(map[bool]string{false: "first", true: "rebuilt"}[earlier], func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcBI)
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
			ctx := context.Background()
			view := func() View {
				t.Helper()
				v, err := s.Graph(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			if earlier {
				writeIntReport(t, report, srcA, srcBI)
				if v := view(); len(v.Changed) != 0 || len(v.Unbuilt) != 0 {
					t.Fatalf("after the first build: changed %v, unbuilt %v", v.Changed, v.Unbuilt)
				}
				srcA2 := "// v2\n" + srcA
				writeFile(t, root, "m/src/A.java", srcA2)
				view()
				// The build of v2 writes its report; the edit to v3 lands before the graph reads it.
				writeIntReport(t, report, srcA2, srcBI)
			} else {
				writeIntReport(t, report, srcA, srcBI)
			}
			writeFile(t, root, "m/src/A.java", "// v3\n"+srcA)
			v := view()
			if !slices.Equal(v.Changed["m"], []string{"m/src/A.java"}) || len(v.Uncompiled["m"]) != 0 {
				t.Errorf("changed %v, uncompiled %v; want A.java changed since its build", v.Changed, v.Uncompiled)
			}
			if v.FreshFor([]string{"m"}, nil) || v.Tier == "exact" {
				t.Errorf("fresh %v, tier %s; want stale and not exact", v.FreshFor([]string{"m"}, nil), v.Tier)
			}
			if !earlier {
				return // A's exact declaration was never linked: B's call names nothing yet
			}
			// B's facts from the build stand (bound).
			var got []string
			for _, e := range query.Usages(v.Graph, "A.run(int)").Sites {
				got = append(got, e.File+" "+e.Grade.String())
			}
			if !slices.Equal(got, []string{"m/src/B.java bound"}) {
				t.Errorf("usages %v", got)
			}
		})
	}
}

// A first index asked through WithUncompiled names, once it has read the reports and before it
// publishes a graph, the built members with code files no report covers (m's test source), not
// a member no build reported (n: the view's Unplanned; twoMemberSource); no later refresh calls it.
func TestFirstIndexNamesUncompiledEarly(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	writeFile(t, root, "m/src/test/ATest.java", "package p;\nclass ATest { void t() { new A().run(); } }\n")
	writeFile(t, root, "n/src/N.java", "package q;\nclass N {}\n")
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	s := newService(t, t.TempDir(), &twoMemberSource{reportSource{root: root, report: report, listed: true}}, nil)
	var calls [][]string
	published := false
	ctx := WithUncompiled(context.Background(), func(r string, members []string) {
		if r != root {
			t.Errorf("root %q", r)
		}
		published = s.ws[root].graph != nil
		calls = append(calls, members)
	})
	v, err := s.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || !slices.Equal(calls[0], []string{"m"}) || published {
		t.Fatalf("calls %v (published before it: %v)", calls, published)
	}
	if !slices.Equal(v.Uncompiled["m"], []string{"m/src/test/ATest.java"}) || len(v.Unplanned["n"]) != 1 {
		t.Errorf("view: uncompiled %v unplanned %v", v.Uncompiled, v.Unplanned)
	}
	if _, err := s.Answer(ctx, root); err != nil || len(calls) != 1 {
		t.Errorf("a later refresh called it: %v %v", calls, err)
	}
}

// syntaxSource is reportSource with the syntactic extractors' options set.
type syntaxSource struct {
	reportSource
	syntax syntactic.Options
}

func (s *syntaxSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := s.reportSource.Workspace(ctx, dir)
	w.Syntax = &s.syntax
	return w, err
}

// A body edit whose parse stops early (the parse deadline is wall time, and a loaded machine
// cut it: CI's --no-fresh answer of Area.of had 0 sites, JK-FZT5Y): the unchanged caller's
// compiler fact stays in the answer, the target is still declared in the edited file, and the
// answer is not complete. Here every parse stops at once: a 1-byte memory budget, which stops it
// whatever the clock (a 1 µs deadline did not on Windows, whose monotonic clock moves in timer
// ticks, so the Mini PC's parse of a tiny file finished inside one, JK-JX8T4).
func TestPartialParseKeepsOtherFilesExactUses(t *testing.T) {
	const srcBI = "package p;\nclass B {\n  void go() { new A().run(1); }\n}\n"
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcBI)
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{"m/src/A.java", "m/src/B.java"} {
		if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeIntReport(t, report, srcA, srcBI)
	src := &syntaxSource{reportSource: reportSource{root: root, report: report, listed: true}, syntax: syntactic.Options{MemoryBudget: 1}}
	s := newService(t, state, src, nil)
	usages := func() (query.UsagesResult, View) {
		t.Helper()
		v, err := s.Answer(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		return query.Usages(v.Graph, "A.run(int)"), v
	}
	sites := func(u query.UsagesResult) []string {
		var out []string
		for _, e := range u.Sites {
			out = append(out, e.File+" "+e.Grade.String())
		}
		return out
	}
	if u, _ := usages(); !slices.Equal(sites(u), []string{"m/src/B.java bound"}) {
		t.Fatalf("built: %v", sites(u))
	}
	writeFile(t, root, "m/src/A.java", "// a comment\n"+srcA)
	u, v := usages()
	if !slices.Equal(sites(u), []string{"m/src/B.java bound"}) || len(u.Targets) != 1 || u.Targets[0].File != "m/src/A.java" {
		t.Errorf("after an edit whose parse stopped early: sites %v, targets %+v; want B's call kept as a compiler fact", sites(u), u.Targets)
	}
	if u.Complete || v.Tier == "exact" || u.Coverage.Partial == 0 {
		t.Errorf("complete %v, tier %s, partial files %d; want an answer that is not complete", u.Complete, v.Tier, u.Coverage.Partial)
	}
}

// A body edit that leaves a syntax error before run(int): error recovery swallows the members
// after it, or the tree stops short of the source (gotreesitter's Truncated). Either way run(int)'s
// declaration is in the text and not in the syntactic facts; the file is partial, so it keeps the
// declarations its last compile named, and the unchanged caller's compiler fact keeps its target
// (JK-FZT5Y: without it, 0 sites and no target, the answer CI gave).
func TestBrokenEditKeepsOtherFilesExactUses(t *testing.T) {
	const srcBI = "package p;\nclass B {\n  void go() { new A().run(1); }\n}\n"
	const head = "package p;\nclass A {\n  void run() {\n    while (i < s.length()) {\n"
	const tail = "    }\n  }\n  void run(int n) {}\n}\n"
	for _, tt := range []struct{ name, edit string }{
		{"members swallowed", head + "      throw new Ex, token, \"x\");\n" + tail},
		{"truncated", head + "      throw new ParseExceptiondex, token, \"expected #RGB or #RRGGBB\");\n" + tail},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcBI)
			old := time.Now().Add(-time.Hour)
			for _, p := range []string{"m/src/A.java", "m/src/B.java"} {
				if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
					t.Fatal(err)
				}
			}
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeIntReport(t, report, srcA, srcBI)
			s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
			usages := func() (query.UsagesResult, View) {
				t.Helper()
				v, err := s.Answer(context.Background(), root)
				if err != nil {
					t.Fatal(err)
				}
				return query.Usages(v.Graph, "A.run(int)"), v
			}
			sites := func(u query.UsagesResult) []string {
				var out []string
				for _, e := range u.Sites {
					out = append(out, e.File+" "+e.Grade.String())
				}
				return out
			}
			if u, _ := usages(); !slices.Equal(sites(u), []string{"m/src/B.java bound"}) {
				t.Fatalf("built: %v", sites(u))
			}
			writeFile(t, root, "m/src/A.java", tt.edit)
			u, v := usages()
			if !slices.Equal(sites(u), []string{"m/src/B.java bound"}) || len(u.Targets) != 1 || u.Targets[0].File != "m/src/A.java" {
				t.Errorf("after the edit: sites %v, targets %+v; want B's call kept as a compiler fact", sites(u), u.Targets)
			}
			if u.Complete || v.Tier == "exact" || u.Coverage.Partial == 0 {
				t.Errorf("complete %v, tier %s, partial files %d; want an answer that is not complete", u.Complete, v.Tier, u.Coverage.Partial)
			}
		})
	}
}

// A body edit after the linker that read the build's facts was dropped (a background refresh's
// cold linker once its state is on disk, an idle one, or a restart): the edit's refresh thaws the
// frozen linker or relinks it from the fragment cache, and the edited file's stale exact facts
// still name its declarations, so the unchanged caller's compiler fact keeps its target (run(int)
// is run(+1) to the syntactic tier: without the stale ids nothing declares what B calls).
func TestEditAfterLinkerDropKeepsOtherFilesExactUses(t *testing.T) {
	const srcBI = "package p;\nclass B {\n  void go() { new A().run(1); }\n}\n"
	for _, how := range []string{"thawed", "relinked", "restarted", "background"} {
		t.Run(how, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcBI)
			old := time.Now().Add(-time.Hour)
			for _, p := range []string{"m/src/A.java", "m/src/B.java"} {
				if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
					t.Fatal(err)
				}
			}
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeIntReport(t, report, srcA, srcBI)
			src := &reportSource{root: root, report: report, listed: true}
			cfg := Config{StateDir: state, IdleUnload: -1, SweepEvery: -1, QuietDrop: -1}
			if how == "background" {
				cfg.LinkerIdle = time.Nanosecond // the cold linker goes once its state is on disk
			}
			s := New(cfg, src)
			t.Cleanup(func() { s.Close() })
			ctx := context.Background()
			sites := func(v View) ([]string, int) {
				u := query.Usages(v.Graph, "A.run(int)")
				var out []string
				for _, e := range u.Sites {
					out = append(out, e.File+" "+e.Grade.String())
				}
				return out, len(u.Targets)
			}
			if how == "background" {
				// The refresh after a passing build, before any question (an agent's session made
				// the workspace active): its linker is cold.
				mustActivate(t, s, root)
				if _, ran, err := s.Background(ctx, root); err != nil || !ran {
					t.Fatalf("background: ran %v, err %v", ran, err)
				}
			} else if got, _ := sites(mustGraph(t, s, root)); !slices.Equal(got, []string{"m/src/B.java bound"}) {
				t.Fatalf("built: %v", got)
			}
			waitOnDisk(t, s, root)
			st := wsOf(s, root)
			switch how {
			case "thawed", "relinked":
				waitFrozen(t, st)
				if how == "relinked" {
					frozen, _ := filepath.Glob(filepath.Join(st.dir, "linker-*"))
					for _, f := range frozen {
						os.Remove(f)
					}
				}
				st.mu.Lock()
				st.dropLinker()
				st.mu.Unlock()
			case "restarted":
				waitFrozen(t, st)
				waitPersisted(t, s)
				s = New(cfg, src)
				t.Cleanup(func() { s.Close() })
			case "background":
				for range 500 {
					st.mu.Lock()
					gone := st.linker == nil
					st.mu.Unlock()
					if gone {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				st.mu.Lock()
				gone := st.linker == nil
				st.mu.Unlock()
				if !gone {
					t.Fatal("the background refresh's cold linker was never dropped")
				}
			}
			writeFile(t, root, "m/src/A.java", "// a comment\n"+srcA)
			v := mustGraph(t, s, root)
			if got, n := sites(v); !slices.Equal(got, []string{"m/src/B.java bound"}) || n != 1 {
				t.Errorf("after the edit: sites %v, %d targets; want B's call kept as a compiler fact", got, n)
			}
			if v.Tier != "mixed" {
				t.Errorf("tier %s, want mixed", v.Tier)
			}
		})
	}
}
