package graphapi

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

var files = map[string]string{
	"store/store.go": "package store\n\n// Store keeps blobs.\ntype Store struct{}\n\n// Put stores b.\nfunc (s *Store) Put(b []byte) error { return nil }\n\n// Open opens a store.\nfunc Open() *Store { return &Store{} }\n",
	"app/main.go":    "package main\n\nimport \"example.com/m/store\"\n\nfunc main() {\n\ts := store.Open()\n\t_ = s.Put(nil)\n}\n",
	".env":           "APP_PORT=8080\n",
	"run.sh":         "#!/bin/sh\nexec app --port \"$APP_PORT\"\n",
}

func testGraph(t *testing.T) *graph.Graph { return graphOf(t, files) }

func graphOf(t *testing.T, files map[string]string) *graph.Graph {
	t.Helper()
	var reg graph.Registry
	if err := envconfig.Register(&reg); err != nil {
		t.Fatal(err)
	}
	if err := syntactic.Register(&reg, syntactic.Options{GoModules: []syntactic.GoModule{{Root: ".", Path: "example.com/m"}}}); err != nil {
		t.Fatal(err)
	}
	l := graph.NewLinker("t")
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		for _, x := range reg.For(p) {
			f, err := x.Extract(p, []byte(files[p]))
			if err != nil {
				t.Fatal(err)
			}
			if err := l.Put(f); err != nil {
				t.Fatal(err)
			}
		}
	}
	return l.Compact()
}

func TestReader(t *testing.T) {
	g := testGraph(t)
	r := Reader{
		Graph: func(_ context.Context, dir string, _ map[string]string) (View, error) {
			if dir != wsRoot {
				return View{}, errors.New("not a workspace")
			}
			return View{Graph: g, Root: wsRoot, Note: "tier syntactic: …", Tier: protocol.GraphAnswerTier{Tier: "syntactic", Passes: []protocol.GraphPass{{Member: ".", Running: true}}}}, nil
		},
		Stale: func(_ context.Context, root, file string) string { return "STALE " + file },
	}
	ctx := context.Background()

	u, err := r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: wsRoot, Query: "Open"})
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Targets) == 0 || u.Targets[0].Label == "" || len(u.Sites) == 0 || u.Sites[0].File != "app/main.go" || u.Complete || u.Text == "" || u.Note == "" || u.Tier != "syntactic" || len(u.Passes) != 1 {
		t.Errorf("usages %+v", u)
	}
	if len(u.Sites) > 0 && (u.Sites[0].Grade == "" || u.Sites[0].Rel == "") {
		t.Errorf("site %+v", u.Sites[0])
	}

	a, err := r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: wsRoot, Query: "env:APP_PORT"})
	if err != nil || len(a.Sites) == 0 {
		t.Errorf("anchor usages %+v %v", a, err)
	}
	// A kind's listing names its anchors as targets, every edge as a site, and each use in its text.
	k, err := r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: wsRoot, Query: "env:*"})
	if err != nil || len(k.Targets) != 1 || k.Targets[0].ID != "env:APP_PORT" || len(k.Sites) != 2 || k.Note == "" ||
		!strings.Contains(k.Text, "env:APP_PORT  1 definition, 1 use  .env:1\n    run.sh:2") {
		t.Errorf("a kind's listing %+v %v", k, err)
	}
	fa, err := r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: wsRoot, Query: "file:" + filepath.Join(wsRoot, ".env")})
	if err != nil || !strings.HasPrefix(fa.Text, "STALE .env\n") || len(fa.Sites) == 0 || fa.Sites[0].File != "run.sh" {
		t.Errorf("file usages %+v %v", fa, err)
	}

	f, err := r.GraphFind(ctx, protocol.GraphFindParams{Dir: wsRoot, Pattern: "Put*"})
	if err != nil || len(f.Decls) != 1 || f.Decls[0].File != "store/store.go" {
		t.Errorf("find %+v %v", f, err)
	}

	o, err := r.GraphOutline(ctx, protocol.GraphOutlineParams{Dir: wsRoot, File: filepath.Join(wsRoot, "store", "store.go")})
	if err != nil || !o.Found || o.File != "store/store.go" || len(o.Rows) < 2 {
		t.Errorf("outline %+v %v", o, err)
	}
	if o, _ := r.GraphOutline(ctx, protocol.GraphOutlineParams{Dir: wsRoot, File: "nope.go"}); o.Found {
		t.Errorf("outline of a missing file %+v", o)
	}

	im, err := r.GraphImpact(ctx, protocol.GraphImpactParams{Dir: wsRoot, Query: []string{"Store.Put"}})
	if err != nil || len(im.Seeds) == 0 || im.Text == "" {
		t.Errorf("impact %+v %v", im, err)
	}

	// Each answer carries its completeness line, the one its text shows, for a client that prints
	// the figures and not the text (-O jsonl).
	for what, a := range map[string][2]string{"usages": {u.Completeness, u.Text}, "find": {f.Completeness, f.Text},
		"outline": {o.Completeness, o.Text}, "impact": {im.Completeness, im.Text}} {
		if !strings.HasPrefix(a[0], "Not complete: ") || !strings.Contains(a[1], a[0]) {
			t.Errorf("%s: completeness %q of\n%s", what, a[0], a[1])
		}
	}

	_, err = r.GraphFind(ctx, protocol.GraphFindParams{Dir: "/elsewhere", Pattern: "x"})
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != rpc.CodeRequestFailed {
		t.Errorf("outside a workspace: %v", err)
	}
	if _, err := (Reader{}).GraphStatus(ctx, protocol.GraphStatusParams{Dir: wsRoot}); !errors.As(err, &re) || re.Code != rpc.CodeUnsupported {
		t.Errorf("no status: %v", err)
	}
}

// wsRoot is an absolute workspace root on this OS (C:\w on Windows, where /w has no volume).
var wsRoot = func() string {
	if runtime.GOOS == "windows" {
		return `C:\w`
	}
	return "/w"
}()

// A file is judged against the workspace's real root by its own real path too: an asker whose
// directory is a link to the workspace (macOS's /var, Windows' 8.3 short names) still finds it.
func TestRelThroughAnotherSpelling(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	if err := os.MkdirAll(filepath.Join(root, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "calc", "calc.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	real := osfile.RealPath(root)
	if got := rel(real, filepath.Join(real, "calc", "calc.go")); got != "calc/calc.go" {
		t.Errorf("as written: %q", got)
	}
	if got := rel(real, filepath.Join(base, "elsewhere.go")); got != filepath.ToSlash(filepath.Join(base, "elsewhere.go")) {
		t.Errorf("outside: %q", got)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip("no links here:", err)
	}
	if got := rel(real, filepath.Join(link, "calc", "calc.go")); got != "calc/calc.go" {
		t.Errorf("through a link: %q", got)
	}
}

// A view's lead goes before an answer's text (jk code's answers), and nothing when there is none.
func TestViewLead(t *testing.T) {
	if got := (View{}).lead("Usages of X"); got != "Usages of X" {
		t.Errorf("no lead: %q", got)
	}
	if got := (View{Lead: "jkd is compiling member a"}).lead("Usages of X"); got != "jkd is compiling member a\nUsages of X" {
		t.Errorf("a lead: %q", got)
	}
}

// A type no code uses is not said unused when strings of the code name it (reflection): the answer
// lists them, by its qualified name or a tail of it and by its name alone when no other type has
// it. A comment, another type's qualified name and a longer name are none; a type code uses reads
// no strings.
func TestUsagesNamesStrings(t *testing.T) {
	files := map[string]string{
		"d/Named.java":  "package d;\npublic class Named {}\n",
		"d/Shared.java": "package d;\npublic class Shared {}\n",
		"e/Shared.java": "package e;\npublic class Shared {}\n",
		"d/Alone.java":  "package d;\npublic class Alone {}\n",
		"d/Outer.java":  "package d;\npublic class Outer { static class Inner {} }\n",
		"d/Used.java":   "package d;\npublic class Used {}\n",
		"d/Main.java": `package d;
class Main {
  Used used; // Alone, in a comment
  void t() throws Exception {
    Class.forName("d.Named"); Class.forName("x.Named");
    Class.forName("d.Shared"); say("a Shared");
    say("Named is made here, NamedToo is not");
    Class.forName("d.Outer$Inner"); say("d.Used");
  }
}
`,
	}
	root := t.TempDir()
	for p, text := range files {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := graphOf(t, files)
	r := Reader{Graph: func(context.Context, string, map[string]string) (View, error) { return View{Graph: g, Root: root}, nil }}
	for _, c := range []struct {
		query, text string
		at          []string
	}{
		{"d.Named", "No code uses it, but 2 strings name it (reflection, configuration or a message; nothing checks these):\n  d/Main.java:5,7", []string{"5:22", "7:10"}},
		{"d.Shared", "No code uses it, but 1 string names it (reflection, configuration or a message; nothing checks these):\n  d/Main.java:6", []string{"6:22"}},
		{"e.Shared", "Nothing uses it.", nil},
		{"d.Alone", "Nothing uses it.", nil},
		{"Outer.Inner", "\n  d/Main.java:8", []string{"8:28"}},
		{"d.Used", "1 site", nil},
	} {
		u, err := r.GraphUsages(context.Background(), protocol.GraphUsagesParams{Dir: root, Query: c.query})
		if err != nil {
			t.Fatal(err)
		}
		var at []string
		for _, s := range u.Strings {
			at = append(at, fmt.Sprintf("%d:%d", s.Line, s.Col))
			if s.File != "d/Main.java" || len(u.Targets) != 1 || s.Target != u.Targets[0].ID {
				t.Errorf("%s: %+v of %+v", c.query, s, u.Targets)
			}
		}
		if !slices.Equal(at, c.at) || !strings.Contains(u.Text, c.text) {
			t.Errorf("%s: strings at %v, want %v; text\n%s\nwants\n%s", c.query, at, c.at, u.Text, c.text)
		}
	}
}
