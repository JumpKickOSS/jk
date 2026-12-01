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
	later := func(p string) {
		t.Helper()
		ts := time.Now().Add(time.Duration(r.n.Load()+1) * time.Second)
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
		{"a Go file in it", func() {
			os.WriteFile(filepath.Join(mod, "lib", "out", "deep", "pkg.go"), []byte("package deep\n"), 0o644)
			later(filepath.Join(mod, "lib", "out", "deep"))
			later(filepath.Join(mod, "lib"))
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
