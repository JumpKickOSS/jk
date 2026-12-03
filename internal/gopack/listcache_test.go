package gopack

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack/golist"
)

type countingRunner struct {
	n atomic.Int32
	r golist.Runner
}

func (c *countingRunner) Run(ctx context.Context, goBin, dir string, env []string, args ...string) ([]byte, error) {
	c.n.Add(1)
	return c.r.Run(ctx, goBin, dir, env, args...)
}

// The cache answers an unchanged tree without running go list, and runs it again after each kind
// of change that can move its answer.
func TestListCache(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	mod := filepath.Join(t.TempDir(), "m")
	copyTree(t, "testdata/planmod", mod)
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "gocache"))
	// A directory embed, in this copy only.
	if err := os.MkdirAll(filepath.Join(mod, "lib", "tmpl"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(mod, "lib", "tmpl", "a.tmpl"), []byte("a\n"), 0o644)
	os.WriteFile(filepath.Join(mod, "lib", "tmpl.go"), []byte("package lib\n\nimport \"embed\"\n\n//go:embed tmpl\nvar tmpl embed.FS\n"), 0o644)
	r := &countingRunner{r: golist.ExecRunner{}}
	var c listCache
	list := func() int {
		t.Helper()
		if _, err := c.list(context.Background(), r, goBin, mod, "env", golist.GoEnv(true), true); err != nil {
			t.Fatal(err)
		}
		return int(r.n.Load())
	}
	// later moves a path's times forward, each call past the one before: on a coarse clock
	// (Windows) two calls in one tick would otherwise set the same time and move nothing.
	base, bumps := time.Now(), 0
	later := func(p string) {
		t.Helper()
		bumps++
		ts := base.Add(time.Duration(bumps) * time.Second)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name   string
		change func()
		runs   int
	}{
		{"first", func() {}, 1},
		{"unchanged", func() {}, 1},
		// What go list reads of a Go file is its head (to the end of the imports) and its embed
		// lines: a touch or a body edit is answered from the cache, the head's changes are not.
		{"a source file touched", func() { later(filepath.Join(mod, "lib", "lib.go")) }, 1},
		{"a body edited", func() { appendTo(t, filepath.Join(mod, "lib", "lib.go"), "\nfunc bodyOnly() int { return 1 }\n") }, 1},
		{"an import added", func() {
			replaceIn(t, filepath.Join(mod, "lib", "lib.go"), "package lib\n", "package lib\n\nimport _ \"strings\"\n")
		}, 2},
		{"unchanged again", func() {}, 2},
		{"a build constraint added", func() {
			replaceIn(t, filepath.Join(mod, "lib", "lib.go"), "package lib\n", "//go:build !nosuchtag\n\npackage lib\n")
		}, 3},
		{"an embed line added", func() {
			appendTo(t, filepath.Join(mod, "lib", "tmpl.go"), "\n//go:embed tmpl/a.tmpl\nvar one string\n")
		}, 4},
		// What a suite leaves behind in its tree (helm's tests write under testdata and make
		// scratch files in package directories) moves directories, not what go list reads.
		{"a scratch file came and went", func() {
			os.WriteFile(filepath.Join(mod, "lib", "scratch.txt"), []byte("x"), 0o644)
			os.Remove(filepath.Join(mod, "lib", "scratch.txt"))
			later(filepath.Join(mod, "lib"))
		}, 4},
		{"a scratch directory without Go files", func() {
			os.MkdirAll(filepath.Join(mod, "lib", "out", "deep"), 0o755)
			os.WriteFile(filepath.Join(mod, "lib", "out", "deep", "chart.tgz"), []byte("x"), 0o644)
			later(filepath.Join(mod, "lib"))
		}, 4},
		// The first Go file in it moves that directory alone: no ancestor's time is bumped here.
		{"a Go file in it", func() {
			os.WriteFile(filepath.Join(mod, "lib", "out", "deep", "pkg.go"), []byte("package deep\n"), 0o644)
			later(filepath.Join(mod, "lib", "out", "deep"))
		}, 5},
		{"a package added", func() {
			os.MkdirAll(filepath.Join(mod, "internal", "extra"), 0o755)
			os.WriteFile(filepath.Join(mod, "internal", "extra", "extra.go"), []byte("package extra\n"), 0o644)
			later(filepath.Join(mod, "internal"))
		}, 6},
		{"go.mod touched", func() { later(filepath.Join(mod, "go.mod")) }, 7},
		// A new file under an embedded directory moves nothing go list named before (review C8).
		{"a file added under an embedded directory", func() {
			os.MkdirAll(filepath.Join(mod, "lib", "tmpl", "x"), 0o755)
			os.WriteFile(filepath.Join(mod, "lib", "tmpl", "x", "new.tmpl"), []byte("new\n"), 0o644)
		}, 8},
		{"a file added in a new directory under it", func() {
			ts := time.Now().Add(-time.Hour)
			os.MkdirAll(filepath.Join(mod, "lib", "tmpl", "x", "y"), 0o755)
			os.WriteFile(filepath.Join(mod, "lib", "tmpl", "x", "y", "deep.tmpl"), []byte("deep\n"), 0o644)
			os.Chtimes(filepath.Join(mod, "lib", "tmpl", "x"), ts, ts) // even with its parent's mtime put back
		}, 9},
	}
	for _, s := range steps {
		s.change()
		if got := list(); got != s.runs {
			t.Fatalf("%s: go list ran %d times in all, want %d", s.name, got, s.runs)
		}
	}
	// A plan without tests is answered from the answer with them (a superset), not listed again.
	if _, err := c.list(context.Background(), r, goBin, mod, "env", golist.GoEnv(true), false); err != nil {
		t.Fatal(err)
	}
	if got := int(r.n.Load()); got != 9 {
		t.Errorf("a list without tests after one with them ran go list (%d runs in all, want 9)", got)
	}
}

// Adding or removing a package is seen however it lands in the tree, with no help from the
// test: each change below touches only what an editor or git would, so only the directory a file
// is written in moves. A Go-less directory the answer did not name (docs, scripts, a suite's
// output) still gets its first Go file noticed.
func TestListCacheSeesPackagesComeAndGo(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "gocache"))
	write := func(t *testing.T, p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name   string
		setup  func(t *testing.T, mod string) // before the first list
		pre    func(t *testing.T, mod string) // after it: answered from the cache
		change func(t *testing.T, mod string)
		want   string // an import path the new answer names ("" for none)
		gone   string // one it no longer names
		runs   int    // go list runs in all (0: 2)
	}{
		{name: "a new directory with a Go file under a package", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "fresh", "fresh.go"), "package fresh\n")
		}, want: "example.com/plan/lib/fresh", gone: ""},
		{name: "the first Go file in a Go-less directory one level below a package", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "out", "one.go"), "package out\n")
		}, want: "example.com/plan/lib/out", gone: ""},
		{name: "the first Go file in a Go-less directory two levels below a package", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "out", "deep", "two.go"), "package deep\n")
		}, want: "example.com/plan/lib/out/deep", gone: ""},
		{name: "the first Go file in a new directory inside a Go-less one", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "out", "deep", "new", "n.go"), "package new\n")
		}, want: "example.com/plan/lib/out/deep/new", gone: ""},
		{name: "the first Go file in a Go-less directory at the module root", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "tools", "tool.go"), "package tools\n")
		}, want: "example.com/plan/tools", gone: ""},
		{name: "the first Go file two levels down a Go-less tree at the root", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "tools", "gen", "gen.go"), "package gen\n")
		}, want: "example.com/plan/tools/gen", gone: ""},
		{name: "only a test file in a Go-less directory", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "out", "only_test.go"), "package out\n")
		}, want: "example.com/plan/lib/out", gone: ""},
		{name: "a test file added to a package", change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "internal", "strs", "strs_test.go"), "package strs\n")
		}, want: "example.com/plan/internal/strs [example.com/plan/internal/strs.test]", gone: ""},
		{name: "the last Go file of a package removed", change: func(t *testing.T, mod string) {
			// cmd/app imports nothing local and nothing imports it.
			if err := os.Remove(filepath.Join(mod, "cmd", "app", "main.go")); err != nil {
				t.Fatal(err)
			}
		}, want: "", gone: "example.com/plan/cmd/app"},
		// What a suite leaves behind costs no go list, and stays watched.
		{name: "a new Go-less directory below a package, then a Go file in it", pre: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "scratch", "x", "out.txt"), "x\n")
		}, change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "scratch", "x", "x.go"), "package x\n")
		}, want: "example.com/plan/lib/scratch/x"},
		{name: "a Go-less directory removed, then a Go file where it was", pre: func(t *testing.T, mod string) {
			if err := os.RemoveAll(filepath.Join(mod, "lib", "out")); err != nil {
				t.Fatal(err)
			}
		}, change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "out", "again.go"), "package out\n")
		}, want: "example.com/plan/lib/out"},
		{name: "scratch files in a Go-less directory, then a Go file there", pre: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "tools", "gen", "tmp.txt"), "x\n")
			os.Remove(filepath.Join(mod, "tools", "gen", "tmp.txt"))
			write(t, filepath.Join(mod, "tools", "gen", "new.bin"), "x\n")
		}, change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "tools", "gen", "g.go"), "package gen\n")
		}, want: "example.com/plan/tools/gen"},
		{name: "a nested module's go.mod removed", setup: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "sub", "go.mod"), "module example.com/sub\n\ngo 1.25\n")
			write(t, filepath.Join(mod, "sub", "s.go"), "package sub\n")
		}, change: func(t *testing.T, mod string) {
			if err := os.Remove(filepath.Join(mod, "sub", "go.mod")); err != nil {
				t.Fatal(err)
			}
		}, want: "example.com/plan/sub"},
		// Directories ./... leaves out: a Go file there changes nothing go list answers.
		{name: "a Go file under testdata or an underscore directory", setup: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "testdata", "gen", "README"), "x\n")
			write(t, filepath.Join(mod, "_tools", "README"), "x\n")
		}, change: func(t *testing.T, mod string) {
			write(t, filepath.Join(mod, "lib", "testdata", "gen", "fixture.go"), "package gen\n")
			write(t, filepath.Join(mod, "_tools", "t.go"), "package tools\n")
		}, runs: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := filepath.Join(t.TempDir(), "m")
			copyTree(t, "testdata/planmod", mod)
			// Go-less directories that exist before the first list: below a package, one and two
			// levels down, and at the module root.
			write(t, filepath.Join(mod, "lib", "out", "notes.txt"), "x\n")
			write(t, filepath.Join(mod, "lib", "out", "deep", "chart.tgz"), "x\n")
			write(t, filepath.Join(mod, "tools", "run.sh"), "x\n")
			write(t, filepath.Join(mod, "tools", "gen", "README"), "x\n")
			if tc.setup != nil {
				tc.setup(t, mod)
			}
			r := &countingRunner{r: golist.ExecRunner{}}
			var c listCache
			list := func() []*golist.Package {
				t.Helper()
				pkgs, err := c.list(context.Background(), r, goBin, mod, "env", golist.GoEnv(true), true)
				if err != nil {
					t.Fatal(err)
				}
				return pkgs
			}
			names := func(pkgs []*golist.Package) map[string]bool {
				out := map[string]bool{}
				for _, pk := range pkgs {
					out[pk.ImportPath] = true
				}
				return out
			}
			before := names(list())
			if tc.want != "" && before[tc.want] {
				t.Fatalf("%s listed before the change", tc.want)
			}
			if tc.gone != "" && !before[tc.gone] {
				t.Fatalf("%s not listed before the change", tc.gone)
			}
			if tc.pre != nil {
				tc.pre(t, mod)
				list()
				if n := r.n.Load(); n != 1 {
					t.Fatalf("go list ran %d times after what a suite leaves behind, want 1", n)
				}
			}
			tc.change(t, mod)
			after := names(list())
			want := tc.runs
			if want == 0 {
				want = 2
			}
			if n := int(r.n.Load()); n != want {
				t.Errorf("go list ran %d times, want %d", n, want)
			}
			if tc.want != "" && !after[tc.want] {
				t.Errorf("%s not listed after the change", tc.want)
			}
			if tc.gone != "" && after[tc.gone] {
				t.Errorf("%s still listed after the change", tc.gone)
			}
		})
	}
}

// A write in the clock tick its directory was stamped in can leave the stamp as it was (Windows'
// times move in steps of up to 16 ms): a stamp that was racy when taken does not vouch for the
// directory, so what go list reads of it is checked again. Simulated here by handing the entry
// the stamps taken after the write, as such a file system would have left them.
func TestListCacheChecksRacyStamps(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "gocache"))
	for _, racy := range []bool{true, false} {
		mod := filepath.Join(t.TempDir(), "m")
		copyTree(t, "testdata/planmod", mod)
		if err := os.MkdirAll(filepath.Join(mod, "lib", "out"), 0o755); err != nil {
			t.Fatal(err)
		}
		r := &countingRunner{r: golist.ExecRunner{}}
		var c listCache
		list := func() {
			t.Helper()
			if _, err := c.list(context.Background(), r, goBin, mod, "env", golist.GoEnv(true), true); err != nil {
				t.Fatal(err)
			}
		}
		list()
		if err := os.WriteFile(filepath.Join(mod, "lib", "out", "out.go"), []byte("package out\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for k, e := range c.entries {
			e.stamps, _ = pathStamps(e.paths, time.Now())
			e.stamp = stampOf(e.paths, e.stamps)
			e.racy = make([]bool, len(e.paths))
			for i, p := range e.paths {
				e.racy[i] = racy && p == filepath.Join(mod, "lib", "out")
			}
			c.entries[k] = e
		}
		list()
		want := 1
		if racy {
			want = 2
		}
		if n := int(r.n.Load()); n != want {
			t.Errorf("racy %v: go list ran %d times, want %d", racy, n, want)
		}
	}
}

func appendTo(t *testing.T, p, text string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, text...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func replaceIn(t *testing.T, p, old, new string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s does not hold %q", p, old)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}
