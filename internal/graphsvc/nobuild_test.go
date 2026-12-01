package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph/query"
)

// rootsSource is reportSource's workspace with the member's source roots as its pack names them.
type rootsSource struct {
	reportSource
	roots []string
}

func (r *rootsSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := r.reportSource.Workspace(ctx, dir)
	w.Members[0].SourceRoots = r.roots
	return w, err
}

// A code file outside every source root its member's pack named (a fixture under a resources
// folder) is one no build compiles: it does not wait for exact facts, does not keep an answer
// from being complete, and is named as read by a parser only. Without roots it counts against
// the answer, as before. A later daemon not told the roots again keeps them.
func TestNoBuildFiles(t *testing.T) {
	const fixture = "package p;\nclass C {\n  void use() { new A().run(); }\n}\n"
	for _, tc := range []struct {
		name     string
		roots    []string
		complete bool
		noBuild  int
		never    int // files awaiting a compile (View.Uncompiled)
	}{
		{"no roots named", nil, false, 0, 1},
		{"src only", []string{"src"}, true, 1, 0},
		{"the fixture's folder too", []string{"src", "./res/"}, false, 0, 1},
		{"a root outside the workspace", []string{"src", "../../elsewhere"}, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			writeFile(t, root, "m/res/p/C.java", fixture)
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			src := &rootsSource{reportSource: reportSource{root: root, report: report, listed: true}, roots: tc.roots}
			s := newService(t, state, src, nil)
			ctx := context.Background()
			check := func(when string) {
				t.Helper()
				v, err := s.Graph(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				r := query.Usages(v.Graph, "A.run()")
				if r.Complete != tc.complete || r.Coverage.NoBuild != tc.noBuild {
					t.Errorf("%s: complete %v no-build %d, want %v %d (coverage %+v)\n%s", when, r.Complete, r.Coverage.NoBuild, tc.complete, tc.noBuild, r.Coverage, r.Text(0))
				}
				if n := len(v.Uncompiled["m"]); n != tc.never {
					t.Errorf("%s: %d files awaiting a compile, want %d: %v", when, n, tc.never, v.Uncompiled)
				}
				if tc.noBuild > 0 && !strings.Contains(r.Text(0), "1 file no build compiles") {
					t.Errorf("%s: the answer does not name the file no build compiles:\n%s", when, r.Text(0))
				}
				if v.Graph.NoBuild("m/src/A.java") || (tc.noBuild > 0) != v.Graph.NoBuild("m/res/p/C.java") {
					t.Errorf("%s: NoBuild(A) %v NoBuild(C) %v", when, v.Graph.NoBuild("m/src/A.java"), v.Graph.NoBuild("m/res/p/C.java"))
				}
			}
			check("first daemon")
			s.Close()
			src.roots = nil
			s = newService(t, state, src, nil)
			check("a later daemon not told the roots")
		})
	}
}

// A file its pack answers with an exact fragment that holds no fact (the Go pack's statement that
// no build compiles it: a _ directory, testdata, a file only the ignore tag builds) is one no build
// compiles: its sites are shown, read by a parser only, and do not keep the answer from being
// complete (go-sqlite3: 20 of 24 sites of SQLiteConn.Exec, all under _example/, graded ambiguous).
func TestNoFactsFileIsNoBuild(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/m\n")
	writeFile(t, root, "a.go", "package m\n\nfunc Target() {}\n")
	// The fake exact tier declares one function per "func Name(" line: none here, so its fragment
	// holds the file and no fact.
	writeFile(t, root, "_example/use.go", "package main\n\nimport \"example.com/m\"\n\nvar _ = m.Target()\n")
	src := &fakeSource{root: root, exact: true, typed: true}
	s := newService(t, state, src, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Graph.NoBuild("_example/use.go") || v.Graph.NoBuild("a.go") {
		t.Fatalf("NoBuild(_example/use.go) %v NoBuild(a.go) %v", v.Graph.NoBuild("_example/use.go"), v.Graph.NoBuild("a.go"))
	}
	r := query.Usages(v.Graph, "Target")
	if !r.Complete || r.Coverage.NoBuild != 1 || len(r.Sites) == 0 {
		t.Errorf("complete %v coverage %+v sites %d\n%s", r.Complete, r.Coverage, len(r.Sites), r.Text(0))
	}
	// An edit that gives the file facts makes it one a build compiles again.
	writeFile(t, root, "_example/use.go", "package main\n\nfunc main() { m.Target() }\n")
	if v, err = s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	if v.Graph.NoBuild("_example/use.go") {
		t.Error("a file with exact facts is still one no build compiles")
	}
}

// A code file outside every member of a workspace its packs planned (a module an import left out:
// assertj's Groovy and Kotlin tests, which a Maven profile adds only on JDKs before 24) is one no
// build of the workspace compiles: named as read by a parser only, not against the answer's
// completeness, never awaiting a compile. Before any pack named roots it still counts against it.
func TestOutsideEveryMemberIsNoBuild(t *testing.T) {
	const outside = "package p;\nclass D {\n  void use() { new A().run(); }\n}\n"
	for _, tc := range []struct {
		name     string
		roots    []string
		complete bool
		noBuild  int
	}{
		{"planned", []string{"src"}, true, 1},
		{"no roots named", nil, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			writeFile(t, root, "left-out/src/p/D.java", outside)
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			src := &rootsSource{reportSource: reportSource{root: root, report: report, listed: true}, roots: tc.roots}
			s := newService(t, state, src, nil)
			v, err := s.Graph(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			r := query.Usages(v.Graph, "A.run()")
			if r.Complete != tc.complete || r.Coverage.NoBuild != tc.noBuild || v.Graph.NoBuild("left-out/src/p/D.java") != (tc.noBuild > 0) {
				t.Errorf("complete %v no-build %d (NoBuild(D) %v), want %v %d (coverage %+v)\n%s", r.Complete, r.Coverage.NoBuild,
					v.Graph.NoBuild("left-out/src/p/D.java"), tc.complete, tc.noBuild, r.Coverage, r.Text(0))
			}
			if tc.noBuild > 0 && !strings.Contains(r.Text(0), "outside every member") {
				t.Errorf("the answer does not say the file is outside every member:\n%s", r.Text(0))
			}
			if len(v.Uncompiled) > 0 {
				t.Errorf("files awaiting a compile: %v", v.Uncompiled)
			}
		})
	}
}

// A code file a passing compile read the directory of and left out (guava's module-info.java,
// which its POM excludes from the default compile, under the same root as the sources that have
// facts) is one no build compiles: not stale for good, not awaiting a compile, not against the
// answer. A file under a tree no report covers (tests a build without them skipped) still awaits
// a compile, and so does one written after the report (an edit since the build).
func TestLeftOutByTheCompileIsNoBuild(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	writeFile(t, root, "m/src/module-info.java", "module m { requires java.base; }\n")
	writeFile(t, root, "m/test/T.java", "package p;\nclass T {\n  void t() { new A().run(); }\n}\n")
	writeFile(t, root, "m/src/C.java", "package p;\nclass C {\n  void c() { new A().run(); }\n}\n")
	old := time.Now().Add(-time.Minute)
	for _, p := range []string{"m/src/A.java", "m/src/B.java", "m/src/module-info.java", "m/test/T.java"} {
		if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Minute) // C.java changed after the build wrote its report
	if err := os.Chtimes(filepath.Join(root, "m/src/C.java"), later, later); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	src := &reportSource{root: root, report: report, listed: true}
	s := newService(t, state, src, nil)
	v, err := s.Graph(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"m/src/module-info.java": true, "m/test/T.java": false, "m/src/C.java": false, "m/src/A.java": false} {
		if got := v.Graph.NoBuild(p); got != want {
			t.Errorf("NoBuild(%s) %v, want %v", p, got, want)
		}
	}
	if slices.Contains(v.Uncompiled["m"], "m/src/module-info.java") || !slices.Contains(v.Uncompiled["m"], "m/test/T.java") {
		t.Errorf("awaiting a compile: %v", v.Uncompiled)
	}
}

// A package a passing compile left out whole (a manifest's exclude glob over a directory: no file
// of it compiled, so no report covers its directory) is one no build compiles when its pack named
// the source root it sits under and a report covers files under that root; a test root no report
// covers still awaits a compile. Without roots the directory rule alone holds, as before.
func TestLeftOutPackageUnderACompiledRoot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		roots []string
		want  bool
	}{
		{"roots named", []string{"src", "test"}, true},
		{"no roots named", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			writeFile(t, root, "m/src/gwt/G.java", "package p.gwt;\nclass G {\n  void g() { new p.A().run(); }\n}\n")
			writeFile(t, root, "m/test/T.java", "package p;\nclass T {\n  void t() { new A().run(); }\n}\n")
			old := time.Now().Add(-time.Minute)
			for _, p := range []string{"m/src/A.java", "m/src/B.java", "m/src/gwt/G.java", "m/test/T.java"} {
				if err := os.Chtimes(filepath.Join(root, p), old, old); err != nil {
					t.Fatal(err)
				}
			}
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			src := &rootsSource{reportSource: reportSource{root: root, report: report, listed: true}, roots: tc.roots}
			s := newService(t, state, src, nil)
			v, err := s.Graph(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			if got := v.Graph.NoBuild("m/src/gwt/G.java"); got != tc.want {
				t.Errorf("NoBuild(m/src/gwt/G.java) %v, want %v", got, tc.want)
			}
			if v.Graph.NoBuild("m/test/T.java") || !slices.Contains(v.Uncompiled["m"], "m/test/T.java") {
				t.Errorf("the test tree no report covers is not awaiting a compile: NoBuild %v, awaiting %v", v.Graph.NoBuild("m/test/T.java"), v.Uncompiled)
			}
		})
	}
}
