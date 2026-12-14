package gograph

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// The passes follow the files' build constraints: a platform none of the files is for is not
// listed, cgo sources go where cgo is on, and tags are grouped by what each file needs.
func TestPlanPasses(t *testing.T) {
	other, otherArch := "windows", "amd64"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	plats := []string{"linux", "darwin", "windows", "freebsd", "solaris", "plan9"}
	plats = slices.DeleteFunc(plats, func(p string) bool { return p == runtime.GOOS })
	_ = otherArch
	tests := []struct {
		name    string
		files   map[string]string
		hostCgo bool
		base    []string            // the member's own tags
		host    map[string]string   // files the host pass read: on disk, not left for a pass
		want    map[string][]string // pass name -> files
		named   map[string][]string // a program's pass name -> the files it names
	}{
		{
			name:  "one platform holds files: it alone is listed",
			files: map[string]string{"a/x_" + other + ".go": "package a\n"},
			want:  map[string][]string{"GOOS=" + other: {"a/x_" + other + ".go"}},
		},
		{
			name:  "no constrained file: nothing",
			files: map[string]string{},
			want:  map[string][]string{},
		},
		{
			name: "a file every other platform builds goes to the first",
			files: map[string]string{
				"a/not_host.go": "//go:build !" + runtime.GOOS + "\n\npackage a\n",
			},
			want: map[string][]string{"GOOS=" + plats[0]: {"a/not_host.go"}},
		},
		{
			name: "the !cgo fallback of a cgo package, with cgo on here",
			files: map[string]string{
				"a/mock.go": "//go:build !cgo\n\npackage a\n",
			},
			hostCgo: true,
			want:    map[string][]string{"CGO_ENABLED=0": {"a/mock.go"}},
		},
		{
			name: "a cgo source of another platform: cgo on, from source",
			files: map[string]string{
				"a/w_" + other + ".go": "package a\n\n// #include <stdlib.h>\nimport \"C\"\n",
			},
			hostCgo: true,
			want:    map[string][]string{"GOOS=" + other + " cgo": {"a/w_" + other + ".go"}},
		},
		{
			name: "cgo sources here without a C compiler",
			files: map[string]string{
				"a/c.go": "package a\n\nimport \"C\"\n",
			},
			want: map[string][]string{"cgo": {"a/c.go"}},
		},
		{
			name: "tags: one group while the union builds every file, the fewest tags each",
			files: map[string]string{
				"a/vt.go":      "//go:build sqlite_vtable || vtable\n\npackage a\n",
				"a/vt_test.go": "//go:build sqlite_vtable || vtable\n\npackage a\n",
				"a/ua.go":      "//go:build sqlite_userauth\n\npackage a\n",
				"a/omit.go":    "//go:build libsqlite3 && !sqlite_serialize\n\npackage a\n",
			},
			want: map[string][]string{"-tags=libsqlite3,sqlite_userauth,sqlite_vtable": {"a/omit.go", "a/ua.go", "a/vt.go", "a/vt_test.go"}},
		},
		{
			name: "tags that exclude each other: two groups",
			files: map[string]string{
				"a/x.go": "//go:build integration && !slow\n\npackage a\n",
				"a/y.go": "//go:build slow\n\npackage a\n",
			},
			want: map[string][]string{"-tags=integration": {"a/x.go"}, "-tags=slow": {"a/y.go"}},
		},
		{
			name: "a tag and a platform not this one: a tags pass on the first platform that builds it",
			files: map[string]string{
				"a/bench.go": "//go:build bench && !" + runtime.GOOS + "\n\npackage a\n",
			},
			want: map[string][]string{"GOOS=" + plats[0] + " -tags=bench": {"a/bench.go"}},
		},
		{
			name: "a tagged file named for another platform, beside a tagged file built here: a group each",
			files: map[string]string{
				"a/it_" + other + "_test.go": "//go:build integration\n\npackage a\n",
				"a/it_test.go":               "//go:build integration\n\npackage a\n",
			},
			want: map[string][]string{
				"-tags=integration":                    {"a/it_test.go"},
				"GOOS=" + other + " -tags=integration": {"a/it_" + other + "_test.go"},
			},
		},
		{
			name: "a tag and a platform no pass lists: syntactic",
			files: map[string]string{
				"a/js.go": "//go:build bench && js\n\npackage a\n",
			},
			want: map[string][]string{},
		},
		{
			name: "a tagged cgo source with cgo on: from source",
			files: map[string]string{
				"a/vt.go": "//go:build sqlite_vtable\n\npackage a\n\nimport \"C\"\n",
			},
			hostCgo: true,
			want:    map[string][]string{"-tags=sqlite_vtable": {"a/vt.go"}},
		},
		{
			// The member builds with -tags=test: a file of another platform that needs it is
			// listed there with it, not as a tags group of its own.
			name: "the member's tags are every pass's",
			files: map[string]string{
				"a/t_" + other + ".go": "//go:build test\n\npackage a\n",
			},
			base: []string{"test"},
			want: map[string][]string{"GOOS=" + other: {"a/t_" + other + ".go"}},
		},
		{
			name: "a tag group adds to the member's tags",
			files: map[string]string{
				"a/it.go": "//go:build test && integration\n\npackage a\n",
			},
			base: []string{"test", "sqlite"},
			want: map[string][]string{"-tags=integration,sqlite,test": {"a/it.go"}},
		},
		{
			// Woodpecker's cmd/server: main.go is !generate && !man, man.go and the OpenAPI
			// generator each a main of their own. One group would build both mains.
			name: "tags that bring two mains into one package: two groups",
			host: map[string]string{
				"cmd/main.go": "//go:build !generate && !man\n\npackage main\n\nfunc main() {}\n",
				"cmd/app.go":  "package main\n\nfunc app() {}\n",
			},
			files: map[string]string{
				"cmd/man.go": "//go:build man\n\npackage main\n\nfunc main() { app() }\n",
				"cmd/gen.go": "//go:build generate\n\npackage main\n\nfunc main() { app() }\n",
			},
			want: map[string][]string{"-tags=generate": {"cmd/gen.go"}, "-tags=man": {"cmd/man.go"}},
		},
		{
			name: "tags of files in other directories: one group",
			host: map[string]string{
				"a/main.go": "//go:build !foo\n\npackage a\n\nfunc main() {}\n",
			},
			files: map[string]string{
				"a/foo.go": "//go:build foo\n\npackage a\n\nfunc main() {}\n",
				"b/bar.go": "//go:build bar\n\npackage b\n",
			},
			want: map[string][]string{"-tags=bar,foo": {"a/foo.go", "b/bar.go"}},
		},
		{
			// Woodpecker's cmd/cli: man.go (man) and docs.go (generate) each declare main beside
			// an unconstrained main.go: built only as files named to go run, with app.go.
			name: "a file that declares its package's main again: a program of named files",
			host: map[string]string{
				"cmd/main.go":     "package main\n\nfunc main() { app() }\n",
				"cmd/app.go":      "package main\n\nfunc app() {}\n",
				"cmd/app_test.go": "package main\n",
			},
			files: map[string]string{
				"cmd/man.go":  "//go:build man\n\npackage main\n\nfunc main() { app() }\n",
				"cmd/docs.go": "//go:build generate\n\npackage main\n\nfunc main() { app() }\n",
			},
			want: map[string][]string{"program cmd/docs.go": {"cmd/docs.go"}, "program cmd/man.go": {"cmd/man.go"}},
			named: map[string][]string{
				"program cmd/docs.go": {"cmd/app.go", "cmd/docs.go"},
				"program cmd/man.go":  {"cmd/app.go", "cmd/man.go"},
			},
		},
		{
			// A look-alike: a file the member's tags exclude stays excluded where no pass
			// drops them.
			name: "a file the member's tags exclude",
			files: map[string]string{
				"a/notest.go": "//go:build !test\n\npackage a\n",
			},
			base: []string{"test"},
			want: map[string][]string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			remaining := map[string]bool{}
			for p, body := range tc.files {
				if err := writeTo(root, p, body); err != nil {
					t.Fatal(err)
				}
				remaining[p] = true
			}
			for p, body := range tc.host {
				if err := writeTo(root, p, body); err != nil {
					t.Fatal(err)
				}
			}
			got := map[string][]string{}
			for _, s := range planPasses(root, remaining, plats, tc.hostCgo, tc.base) {
				var named []string
				for _, n := range s.named {
					r, _ := filepath.Rel(root, n)
					named = append(named, filepath.ToSlash(r))
				}
				if !slices.Equal(named, tc.named[s.name]) {
					t.Errorf("%s names %v, want %v", s.name, named, tc.named[s.name])
				}
				for _, b := range tc.base {
					if !slices.Contains(s.tags, b) {
						t.Errorf("%s: tags %v lack the member's %s", s.name, s.tags, b)
					}
				}
				var fs []string
				for f := range s.files {
					fs = append(fs, f)
				}
				slices.Sort(fs)
				got[s.name] = fs
				if s.cgo && s.goos != runtime.GOOS && !s.source {
					t.Errorf("%s: cgo for another platform must not run cgo", s.name)
				}
				if strings.HasPrefix(s.name, "-tags=") && s.cgo && !s.source {
					t.Errorf("%s: a tags pass with cgo lists export data (compiles C per group)", s.name)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("passes %v, want %v", got, tc.want)
			}
			for n, w := range tc.want {
				if !slices.Equal(got[n], w) {
					t.Errorf("pass %s: %v, want %v", n, got[n], w)
				}
			}
		})
	}
}

// needCgo skips without a C compiler (the go command then turns cgo off).
func needCgo(t *testing.T, goBin string) {
	t.Helper()
	out, err := exec.Command(goBin, "env", "CGO_ENABLED").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Skip("cgo is off here (no C compiler)")
	}
}

// cgoTree is a module shaped like go-sqlite3: a cgo source, a tagged cgo source whose type a
// tagged test uses, a !cgo fallback, and a cgo source for another platform.
func cgoTree(t *testing.T) (string, []string) {
	t.Helper()
	root := t.TempDir()
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	files := map[string]string{
		"go.mod": "module example.com/lite\n\ngo 1.22\n",
		"conn.go": "package lite\n\n/*\n#include <stdlib.h>\nstatic int twice(int x) { return 2 * x; }\n*/\nimport \"C\"\n\n" +
			"// Conn is a connection.\ntype Conn struct{ n C.int }\n\n// Exec runs.\nfunc (c *Conn) Exec(q string) int { return int(C.twice(c.n)) + helper(q) }\n\nfunc helper(q string) int { return len(q) }\n",
		"use.go":       "package lite\n\n// Run uses Exec.\nfunc Run() int { c := &Conn{}; return c.Exec(\"x\") }\n",
		"mock.go":      "//go:build !cgo\n\npackage lite\n\n// Conn is a stand-in.\ntype Conn struct{}\n\n// Exec does nothing.\nfunc (c *Conn) Exec(q string) int { return 0 }\n",
		"vtab.go":      "//go:build sqlite_vtable\n\npackage lite\n\n// #include <stdlib.h>\nimport \"C\"\n\n// VTab is a virtual table.\ntype VTab struct{ c *Conn }\n\n// Open uses Exec.\nfunc (v *VTab) Open() int { return v.c.Exec(\"vt\") }\n",
		"vtab_test.go": "//go:build sqlite_vtable\n\npackage lite\n\nimport \"testing\"\n\nfunc TestVTab(t *testing.T) { v := &VTab{c: &Conn{}}; _ = v.Open() }\n",
		"plat_" + other + ".go": "package lite\n\n// #include <stdlib.h>\nimport (\n\t\"C\"\n\t\"unsafe\"\n)\n\n// Plat uses Exec.\nfunc Plat() int { return (&Conn{}).Exec(\"p\") }\n\n" +
			"// Words reads C memory as go-sqlite3's unlock notify does: a C type in a constant, which an opaque C cannot size.\nfunc Words(p unsafe.Pointer) uint { return (*[1 << 20 / unsafe.Sizeof((*C.uint)(nil))]uint)(p)[0] }\n",
		// A fallback for Go versions before the toolchain's (sentry-go's !go1.23 files).
		"old.go": "//go:build !go1.21\n\npackage lite\n\n// Old is never built by this toolchain.\nfunc Old() {}\n",
		// The go command's convention for a file no build includes (go-sqlite3's upgrade tool).
		"tool.go": "//go:build !cgo && upgrade && ignore\n\npackage main\n\nfunc main() {}\n",
	}
	var rels []string
	for p, body := range files {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, ".go") {
			rels = append(rels, p)
		}
	}
	slices.Sort(rels)
	return root, rels
}

// cgo sources reach the exact tier, at their own lines, without the C names cgo declares as
// facts; the tagged cgo source and its test type-check (go-sqlite3: 49 errors before, its tagged
// tests checked with cgo off); and every file of the module is read.
func TestMemberCgo(t *testing.T) {
	goBin := needGo(t)
	needCgo(t, goBin)
	root, files := cgoTree(t)
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}}
	res, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %s %+v", d.Message, d.Location)
	}
	got := byFile(t, res.Fragments)
	for _, f := range files {
		if got[f] == nil {
			t.Errorf("%s: no exact facts (passes %v)", f, m.LastPasses())
		}
	}
	var conn *graph.Fragment
	for _, f := range res.Fragments {
		for _, part := range f.SplitByFile() {
			if part.Files[0].Path == "conn.go" {
				conn = part
			}
		}
	}
	if conn == nil {
		t.Fatal("no fragment for conn.go")
	}
	foundExec := false
	for _, d := range conn.Decls {
		if strings.HasSuffix(d.Symbol, "Conn#Exec().") {
			foundExec = true
			if d.Span.Start.Line != 13 || d.Span.Start.Col != 16 {
				t.Errorf("Exec declared at %d:%d, want 13:16 (the source's position)", d.Span.Start.Line, d.Span.Start.Col)
			}
		}
	}
	if !foundExec {
		t.Error("conn.go lacks Conn.Exec")
	}
	sawHelper := false
	for _, r := range conn.Refs {
		if strings.Contains(r.To, "_C") {
			t.Errorf("a C name became a fact: %s", r.To)
		}
		if strings.HasSuffix(r.To, "/helper().") && r.Rel == graph.RelCall {
			sawHelper = true
			if r.Span.Start.Line != 13 {
				t.Errorf("helper called at line %d, want 13", r.Span.Start.Line)
			}
		}
	}
	if !sawHelper {
		t.Error("conn.go's call of helper is missing")
	}
	if d := conn.Files[0].Digest; d != graph.Digest(mustRead(t, root, "conn.go")) {
		t.Error("conn.go's digest is not the source's")
	}
	names := []string{}
	for _, p := range m.LastPasses() {
		names = append(names, p.Pass)
	}
	slices.Sort(names)
	want := []string{"-tags=sqlite_vtable", "CGO_ENABLED=0", "GOOS=" + other + " cgo", "host"}
	if !slices.Equal(names, want) {
		t.Errorf("passes %v, want %v", names, want)
	}
}

func mustRead(t *testing.T, root, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A module shaped as Woodpecker CI's commands: a server whose man.go and OpenAPI generator are
// mains of their own behind man and generate (main.go is !generate && !man), a CLI whose man.go
// and docs.go declare main beside an unconstrained main.go (built only as files named to go run,
// with app.go), and a tools.go behind //go:build tools alone in its directory (the go command's
// "build constraints exclude all Go files" there is no problem: the tags pass reads it). Every
// file is read exactly with no problem, and a program's call of its package's function is of the
// package's symbol.
func TestMemberPrograms(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	files := map[string]string{
		"go.mod":               "module example.com/ci\n\ngo 1.22\n",
		"server/main.go":       "//go:build !generate && !man\n\npackage main\n\nfunc main() { app() }\n",
		"server/app.go":        "package main\n\nfunc app() int { return 1 }\n",
		"server/man.go":        "//go:build man\n\npackage main\n\nfunc main() { app() }\n",
		"server/gen.go":        "//go:build generate\n\npackage main\n\nfunc main() { app() }\n",
		"cli/main.go":          "package main\n\nfunc main() { newApp() }\n",
		"cli/app.go":           "package main\n\nfunc newApp() int { return 2 }\n",
		"cli/man.go":           "//go:build man\n\npackage main\n\nfunc main() { newApp() }\n",
		"cli/docs.go":          "//go:build generate\n\npackage main\n\nfunc main() { _ = newApp() + 1 }\n",
		"tools/tools.go":       "//go:build tools\n\npackage tools\n\nimport _ \"fmt\"\n",
		"cli/app_test.go":      "package main\n\nimport \"testing\"\n\nfunc TestApp(t *testing.T) { newApp() }\n",
		"server/app_test.go":   "package main\n\nimport \"testing\"\n\nfunc TestApp(t *testing.T) { app() }\n",
		"server/gen_helper.go": "//go:build generate\n\npackage main\n\nfunc genHelper() {}\n",
	}
	var rels []string
	for p, body := range files {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, ".go") {
			rels = append(rels, p)
		}
	}
	slices.Sort(rels)
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{}}
	res, err := m.Extract(context.Background(), rels)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %s %+v", d.Message, d.Location)
	}
	got := byFile(t, res.Fragments)
	for _, f := range rels {
		if got[f] == nil {
			t.Errorf("%s: no exact facts (passes %v)", f, m.LastPasses())
		}
	}
	// Of the module's package, as the host pass names it ("std" would be the go command's
	// command-line-arguments, of no module).
	const ci = "go gomod example.com/ci . `example.com/ci/"
	calls := map[string]string{"cli/man.go": ci + "cli`/newApp().", "cli/docs.go": ci + "cli`/newApp().",
		"server/man.go": ci + "server`/app().", "server/gen.go": ci + "server`/app()."}
	for _, f := range res.Fragments {
		for _, part := range f.SplitByFile() {
			want, ok := calls[part.Files[0].Path]
			if !ok {
				continue
			}
			if part.Files[0].Partial {
				t.Errorf("%s: partial", part.Files[0].Path)
			}
			if !slices.ContainsFunc(part.Refs, func(r graph.Ref) bool { return r.To == want }) {
				t.Errorf("%s: no use of %s in %v", part.Files[0].Path, want, part.Refs)
			}
			delete(calls, part.Files[0].Path)
		}
	}
	for f := range calls {
		t.Errorf("%s: no fragment", f)
	}
}
