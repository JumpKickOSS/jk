package pack

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/protocol"
)

// nodeModulesTree writes a pnpm-shaped node_modules under dir: pkgs packages in
// .pnpm/<name>@1.0.0/node_modules/<name> with about ten small files each (package.json, index.js,
// lib/*.js, README.md, a few bytes to tens of kilobytes), a top-level link per package, two
// dependency links per package and a .bin link per tenth. It returns the files and links written.
func nodeModulesTree(t testing.TB, dir string, pkgs int) (files, links int, bytes int64) {
	t.Helper()
	r := rand.New(rand.NewSource(1))
	nm := filepath.Join(dir, "node_modules")
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	body := strings.Repeat("module.exports = function (a, b) { return a + b }\n", 1024)
	name := func(i int) string { return fmt.Sprintf("pkg-%05d", i) }
	for i := 0; i < pkgs; i++ {
		root := filepath.Join(nm, ".pnpm", name(i)+"@1.0.0", "node_modules", name(i))
		must(os.MkdirAll(filepath.Join(root, "lib"), 0o755))
		write := func(rel string, n int) {
			n = min(n, len(body))
			must(os.WriteFile(filepath.Join(root, rel), []byte(fmt.Sprintf("// %s %s\n%s", name(i), rel, body[:n])), 0o644))
			files++
			bytes += int64(n)
		}
		write("package.json", 200+r.Intn(800))
		write("README.md", 500+r.Intn(4000))
		write("index.js", 100+r.Intn(2000))
		for j := 0; j < 7; j++ {
			write(fmt.Sprintf("lib/m%d.js", j), int(r.ExpFloat64()*3000)+50)
		}
		must(os.Symlink(filepath.Join(".pnpm", name(i)+"@1.0.0", "node_modules", name(i)), filepath.Join(nm, name(i))))
		links++
		for _, d := range []int{(i + 1) % pkgs, (i + 7) % pkgs} {
			must(os.Symlink(filepath.Join("..", "..", name(d)+"@1.0.0", "node_modules", name(d)),
				filepath.Join(nm, ".pnpm", name(i)+"@1.0.0", "node_modules", name(d))))
			links++
		}
		if i%10 == 0 {
			must(os.MkdirAll(filepath.Join(nm, ".bin"), 0o755))
			must(os.Symlink(filepath.Join("..", name(i), "index.js"), filepath.Join(nm, ".bin", name(i))))
			links++
		}
	}
	return files, links, bytes
}

// TestBenchBigTree measures how a node_modules-shaped tree is best kept (e2e/BENCH.md, "Big
// trees"): a blob per file, one packed archive, or its digest only. JK_BENCH_TREE=<packages>
// (3000 gives ~30,000 files and ~9,300 links).
func TestBenchBigTree(t *testing.T) {
	n := 0
	fmt.Sscan(os.Getenv("JK_BENCH_TREE"), &n)
	if n <= 0 {
		t.Skip("JK_BENCH_TREE=<packages> runs it")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	t0 := time.Now()
	files, links, bytes := nodeModulesTree(t, src, n)
	t.Logf("tree: %d files, %d links, %.1f MiB of file bytes, written in %v", files, links, float64(bytes)/(1<<20), time.Since(t0).Round(time.Millisecond))
	tree := filepath.Join(src, "node_modules")
	time.Sleep(fstamp.DefaultRacyWindow + 100*time.Millisecond) // an install some time ago: no stamp is racy
	open := func(name string) *action.Cache {
		st, err := cas.Open(filepath.Join(tmp, name, "cas"))
		if err != nil {
			t.Fatal(err)
		}
		c, err := action.New(filepath.Join(tmp, name, "ac"), st)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	timed := func(what string, f func()) time.Duration {
		t0 := time.Now()
		f()
		d := time.Since(t0)
		t.Logf("%-44s %8.0f ms", what, float64(d.Microseconds())/1000)
		return d
	}
	spec := func(k byte) action.Spec {
		sp, err := action.NewKey("bench:tree").Task("tree").Producer("v1").Value("n", string('a'+k)).Build()
		if err != nil {
			t.Fatal(err)
		}
		return sp
	}
	du := func(dir string) string {
		var n int64
		var c int
		filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
				c++
			}
			return nil
		})
		return fmt.Sprintf("%d blobs, %.1f MiB", c, float64(n)/(1<<20))
	}

	// digest only: what store "digest" costs on a no-op (warm: the stamp memo) and cold.
	filesum.Reset()
	var d0 string
	timed("digest: walk and hash, cold", func() { d0, _, _, _ = digestTree(tree) })
	timed("digest: walk, memo warm (a no-op's check)", func() {
		if d, _, _, _ := digestTree(tree); d != d0 {
			t.Fatal("digest moved")
		}
	})

	// The real path: an action whose output is the workspace's node_modules, stored the way its
	// store mode says, then restored into an empty place.
	for i, mode := range []string{protocol.StoreFiles, protocol.StorePacked} {
		c := open(mode)
		m := New(Config{WorkspaceRoot: src, OutputRoot: filepath.Join(tmp, "out"), Cache: c, Logf: t.Logf})
		shutDownAtEnd(t, func() *Manager { return m })
		x := m.Executor(&Plan{}, RunOptions{})
		o := protocol.OutputDecl{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseWorkspace, Store: mode}
		pa := &PlannedAction{Action: protocol.Action{ID: "install", Outputs: []protocol.OutputDecl{o}}, Root: src, Dir: src, OutDir: filepath.Join(tmp, "out")}
		outs := map[string]OutputInfo{"modules": {Path: tree, Kind: "dir"}}
		st, err := collect(context.Background(), pa, outs, nil, keeping{})
		if err != nil {
			t.Fatal(err)
		}
		if outs["modules"].Content != d0 {
			t.Fatal("collect digested otherwise")
		}
		label := mode
		if mode == protocol.StoreFiles {
			label = "files+links"
		}
		timed(label+": store, cold CAS", func() {
			if err := x.store(ctx, pa, spec(byte(2*i)), outs, st); err != nil {
				t.Fatal(err)
			}
		})
		timed(label+": store again, blobs present", func() {
			if err := x.store(ctx, pa, spec(byte(2*i+1)), outs, st); err != nil {
				t.Fatal(err)
			}
		})
		t.Logf("%s: CAS %s", label, du(filepath.Join(tmp, mode, "cas")))
		r, ok := c.Restorable(ctx, spec(byte(2*i)).Key, action.Want{})
		if !ok {
			t.Fatal("no record")
		}
		// restore into a fresh place: another checkout of the same workspace
		other := filepath.Join(tmp, "other-"+mode)
		if err := os.MkdirAll(other, 0o755); err != nil {
			t.Fatal(err)
		}
		pa2 := *pa
		pa2.Root, pa2.Dir = other, other
		outs2 := map[string]OutputInfo{"modules": {Path: filepath.Join(other, "node_modules"), Kind: "dir", Content: d0}}
		timed(label+": restore into an empty tree", func() {
			restored, ok, err := x.restore(ctx, &pa2, r, outs2)
			if err != nil || !ok || !restored {
				t.Fatal(restored, ok, err)
			}
		})
		if d, _, _, _ := digestTree(filepath.Join(other, "node_modules")); d != d0 {
			t.Fatal(label + ": the restored tree digests differently")
		}
		timed(label+": a hit on a current tree (no restore)", func() {
			restored, ok, err := x.restore(ctx, &pa2, r, outs2)
			if err != nil || !ok || restored {
				t.Fatal(restored, ok, err)
			}
		})
		if i == 0 {
			timed("remove a restored tree (what a stale restore costs first)", func() { _ = os.RemoveAll(filepath.Join(other, "node_modules")) })
		}
	}
}
