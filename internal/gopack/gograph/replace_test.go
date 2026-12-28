package gograph

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// A module that replaces one of another path is one set of symbols, those its source declares,
// whatever path each of its importers has for it, and found by any of them.
func TestReplacedByAnotherPath(t *testing.T) {
	goBin := needGo(t)
	other := "windows"
	if runtime.GOOS == other {
		other = "linux"
	}
	lib := map[string]string{
		"lib/go.mod":     "module example.com/lib/v2\n\ngo 1.22\n",
		"lib/lib.go":     "package lib\n\nimport \"example.com/lib/v2/sub\"\n\ntype T struct{ N sub.N }\n\nfunc (T) M() {}\n\nfunc F() T { return T{} }\n\ntype Namer interface{ Name() string }\n",
		"lib/sub/sub.go": "package sub\n\ntype N int\n",
		"lib/own.go":     "package lib\n\nvar _ = F\n",
	}
	const main = "package main\n\nimport \"example.com/old\"\n\ntype named struct{}\n\nfunc (named) Name() string { return \"\" }\n\nfunc main() { old := lib.F(); old.M(); _ = old.N; var _ lib.Namer = named{} }\n"
	req := func(mod, rest string) string { return "module " + mod + "\n\ngo 1.22\n" + rest }
	for _, tc := range []struct {
		name string
		work bool // go.work is read
		tree map[string]string
		uses []string // the files that use lib.F, by any path
		by   string   // a path it is asked by
	}{
		{"a nested module's replace", false, map[string]string{
			"lib/lib.go": strings.Replace(lib["lib/lib.go"], "import \"example.com/lib/v2/sub\"\n\ntype T struct{ N sub.N }", "type T struct{ N int }", 1),
			"use/go.mod": req("example.com/use", "\nrequire example.com/old v0.0.0\n\nreplace example.com/old => ../lib\n"),
			"use/u.go":   main,
		}, []string{"lib/own.go", "use/u.go"}, "example.com/old"},
		{"a replace of one version", false, map[string]string{
			"lib/lib.go": strings.Replace(lib["lib/lib.go"], "import \"example.com/lib/v2/sub\"\n\ntype T struct{ N sub.N }", "type T struct{ N int }", 1),
			"use/go.mod": req("example.com/use", "\nrequire example.com/old v1.2.0\n\nreplace example.com/old v1.2.0 => ../lib\n"),
			"use/u.go":   main,
		}, []string{"lib/own.go", "use/u.go"}, "example.com/old"},
		{"a go.work that uses both, imported by its own path too", true, map[string]string{
			"go.work":    "go 1.22\n\nuse (\n\t./lib\n\t./use\n\t./own\n)\n",
			"use/go.mod": req("example.com/use", "\nrequire example.com/old v0.0.0\n\nreplace example.com/old => ../lib\n"),
			"use/u.go":   main,
			"own/go.mod": req("example.com/own", ""),
			"own/o.go":   strings.Replace(main, "example.com/old", "example.com/lib/v2", 1),
		}, []string{"lib/own.go", "own/o.go", "use/u.go"}, "example.com/old"},
		{"a go.work's replace", true, map[string]string{
			"go.work":    "go 1.22\n\nuse (\n\t./use\n\t./lib\n)\n\nreplace example.com/old v1.0.0 => ./lib\n",
			"use/go.mod": req("example.com/use", "\nrequire example.com/old v1.0.0\n"),
			"use/u.go":   main,
		}, []string{"lib/own.go", "use/u.go"}, "example.com/old"},
		{"a module the go.work does not use", true, map[string]string{
			"go.work":    "go 1.22\n\nuse ./lib\n",
			"lib/lib.go": strings.Replace(lib["lib/lib.go"], "import \"example.com/lib/v2/sub\"\n\ntype T struct{ N sub.N }", "type T struct{ N int }", 1),
			"use/go.mod": req("example.com/use", "\nrequire example.com/old v0.0.0\n\nreplace example.com/old => ../lib\n"),
			"use/u.go":   main,
		}, []string{"lib/own.go", "use/u.go"}, "example.com/old"},
		{"a file of another platform", false, map[string]string{
			"lib/lib.go":             strings.Replace(lib["lib/lib.go"], "import \"example.com/lib/v2/sub\"\n\ntype T struct{ N sub.N }", "type T struct{ N int }", 1),
			"use/go.mod":             req("example.com/use", "\nrequire example.com/old v0.0.0\n\nreplace example.com/old => ../lib\n"),
			"use/u_" + other + ".go": main,
		}, []string{"lib/own.go", "use/u_" + other + ".go"}, "example.com/old"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tree := map[string]string{}
			for _, m := range []map[string]string{lib, tc.tree} {
				for p, src := range m {
					tree[p] = src
				}
			}
			var files []string
			for p, src := range tree {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, p), []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(p, ".go") {
					files = append(files, p)
				}
			}
			slices.Sort(files)
			env := []string{"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local", "GOSUMDB=off", "GOWORK=off"}
			if tc.work {
				env[len(env)-1] = "GOWORK="
			}
			l := graph.NewLinker("t")
			dirs := map[string][]string{}
			for _, f := range files {
				dir, _, _ := strings.Cut(f, "/")
				dirs[dir] = append(dirs[dir], f)
			}
			for dir, of := range dirs {
				m := &Member{GoBin: goBin, Env: env, Root: root, Dir: filepath.Join(root, dir), Platforms: []string{other}}
				if !tc.work || !strings.Contains(tree["go.work"], "./"+dir) {
					m.Dir = root // nested modules of one member
				}
				res, err := m.Extract(context.Background(), of)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range res.Diagnostics {
					t.Errorf("%s: %+v", dir, d)
				}
				for _, f := range res.Fragments {
					if err := l.Put(f); err != nil {
						t.Fatal(err)
					}
				}
			}
			g := l.Graph()
			for _, name := range []string{"example.com/lib/v2.F", tc.by + ".F"} {
				ns, _ := query.Resolve(g, name)
				if len(ns) != 1 || ns[0].ID != "go gomod example.com/lib/v2 . `example.com/lib/v2`/F()." || ns[0].File != "lib/lib.go" {
					t.Fatalf("%s is %+v", name, ns)
				}
				var in []string
				for _, e := range g.Occurrences(ns[0].ID) {
					if !slices.Contains(in, e.File) {
						in = append(in, e.File)
					}
				}
				slices.Sort(in)
				if !slices.Equal(in, tc.uses) {
					t.Errorf("%s is used in %v, want %v", name, in, tc.uses)
				}
			}
			g.Nodes(func(n graph.Node) bool {
				if _, name, ok := strings.Cut(n.ID, tc.by+"`/"); ok && name != "" {
					t.Errorf("a symbol of its own: %s", n.ID)
				}
				return true
			})
			// What a type satisfies through the path is of the one too (a file of another platform is
			// related to no interface of another module's).
			if strings.HasSuffix(tc.uses[1], "_"+other+".go") {
				return
			}
			if named, _ := query.Resolve(g, "example.com/use.named"); len(named) != 1 || !slices.ContainsFunc(g.Outgoing(named[0].ID, graph.RelImplements), func(e graph.Edge) bool {
				return e.To == "go gomod example.com/lib/v2 . `example.com/lib/v2`/Namer#"
			}) {
				t.Errorf("named %+v does not implement lib.Namer", named)
			}
		})
	}
}
