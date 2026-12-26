package pack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
)

// walked is a tree of n small files in path order, as a walk finds one.
func walked(n int) []treeFile {
	r := rand.New(rand.NewSource(1))
	files := make([]treeFile, n)
	for i := range files {
		files[i] = treeFile{rel: fmt.Sprintf("pkg-%04d/lib/m%06d.js", i/20, i), size: 100 + int64(r.ExpFloat64()*6000)}
	}
	return files
}

// Bundles hold every file once and in order, none past its bounds, a large file alone; and a
// package put into the middle of a tree changes the bundles around it and no others.
func TestCutBundles(t *testing.T) {
	files := walked(20000)
	files[777].size, files[778].size, files[19999].size = aloneMin, 90<<20, aloneMin
	named := func(files []treeFile) map[string]bool {
		out := map[string]bool{}
		start := 0
		for _, end := range cutBundles(files) {
			var size int64
			var id strings.Builder
			for _, f := range files[start:end] {
				size += f.size
				fmt.Fprintf(&id, "%s %d\n", f.rel, f.size)
				if f.size >= aloneMin && end-start != 1 {
					t.Errorf("%s (%d bytes) shares a bundle", f.rel, f.size)
				}
			}
			if end <= start || end-start > bundleFiles || (size > bundleMax && end-start != 1) {
				t.Fatalf("a bundle of %d files and %d bytes", end-start, size)
			}
			out[id.String()] = true
			start = end
		}
		if start != len(files) {
			t.Fatalf("the bundles end at file %d of %d", start, len(files))
		}
		return out
	}
	before := named(files)
	if len(before) < 20 || len(before) > 400 {
		t.Errorf("%d bundles of 20,000 files", len(before))
	}
	more := slices.Clone(files[:10000])
	for i := range 50 {
		more = append(more, treeFile{rel: fmt.Sprintf("pkg-0499/zz/n%02d.js", i), size: 3000})
	}
	moved := 0
	for id := range named(append(more, files[10000:]...)) {
		if !before[id] {
			moved++
		}
	}
	if moved == 0 || moved > 8 {
		t.Errorf("a package more changed %d of %d bundles", moved, len(before))
	}
	if cutBundles(nil) != nil {
		t.Error("a tree of no files has a bundle")
	}
}

// An index reads back as it was written, and one no jk wrote is refused.
func TestParseIndex(t *testing.T) {
	files := walked(3000)
	files[5].exec, files[9].rel = true, "a name with spaces/x y.js"
	files[2000].size = 3 << 20
	ends := cutBundles(files)
	got, err := parseIndex(indexText(files, ends))
	if err != nil || len(got) != len(ends) {
		t.Fatalf("%d bundles, want %d: %v", len(got), len(ends), err)
	}
	var back []treeFile
	for _, b := range got {
		back = append(back, b.files...)
	}
	if !slices.Equal(back, files) {
		t.Error("the files read back are not those written")
	}
	if b, err := parseIndex(nil); err != nil || len(b) != 0 {
		t.Errorf("an empty tree's index: %v %v", b, err)
	}
	for _, text := range []string{
		"1 3\n3 - ../x\n",
		"1 3\n3 - /etc/x\n",
		"1 3\n3 - C:/x\n",
		"1 3\n3 - a\\b\n",
		"1 3\n3 ? a\n",
		"1 3\n3 a\n",
		"1 3\n-3 - a\n",
		"1 4\n3 - a\n",
		"2 6\n3 - a\n",
		"0 0\n",
		"1 3\n3 - a",
		"9999999999999999999 3\n3 - a\n",
		"2 6\n3 - a\n3 - A\n",
		"1 3\n3 - a\n1 3\n3 - a/b\n",
		fmt.Sprintf("2 %d\n1 - a\n%d - b\n", bundleMax+1, bundleMax),
	} {
		if _, err := parseIndex([]byte(text)); !errors.Is(err, errBadIndex) {
			t.Errorf("%q read: %v", text, err)
		}
	}
}

// A save that is cancelled, or whose daemon is killed before the record is written, leaves blobs and
// no record: the next build misses, and once the tool has run the tree is stored whole.
func TestMarkedSaveCutShort(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	want := snapshot(t, filepath.Join(first, "node_modules"))
	pa := r.install(first, nil)
	outs := map[string]OutputInfo{"modules": {Path: pa.outputPath(pa.Outputs[0]), Kind: "dir"}}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := collect(cancelled, pa, outs, nil, keeping{cache: r.cache}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled save ended with %v", err)
	}
	if _, err := collect(context.Background(), pa, outs, nil, keeping{cache: r.cache}); err != nil { // its blobs put, killed here
		t.Fatal(err)
	}
	if n, err := r.cas.Usage(); err != nil || n.Blobs == 0 {
		t.Fatalf("the killed save put nothing: %+v %v", n, err)
	}
	if r.check(r.install(r.checkout("second"), nil)) {
		t.Fatal("a save that wrote no record hit")
	}
	r.store(r.install(first, nil))
	third := r.checkout("third")
	if !r.check(r.install(third, nil)) {
		t.Fatal("missed")
	}
	sameSnapshot(t, "restored", snapshot(t, filepath.Join(third, "node_modules")), want)
}

// A cancelled restore leaves nothing, so nothing the next build could take for a whole tree.
func TestMarkedRestoreCancelled(t *testing.T) {
	r := newMarkedRig(t)
	first := r.checkout("first")
	npmTree(t, first)
	r.store(r.install(first, nil))
	pa := r.install(r.checkout("second"), nil)
	x := r.m.Executor(&Plan{}, RunOptions{})
	rec, ok := r.cache.Restorable(context.Background(), mustKey(t, r, pa), action.Want{})
	if !ok {
		t.Fatal("no record")
	}
	outs := map[string]OutputInfo{"modules": {Path: pa.outputPath(pa.Outputs[0]), Kind: "dir", Content: rec.Derived["content:modules"], Marker: rec.Derived["marker:modules"]}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if restored, _, _ := x.restore(ctx, pa, rec, outs); restored {
		t.Error("a cancelled restore says it restored")
	}
	if _, err := os.Lstat(outs["modules"].Path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a cancelled restore left node_modules (%v)", err)
	}
}

// A tree the cache has no room for is digested and not stored: no blob of it is put.
func TestMarkedTreeNotAdmitted(t *testing.T) {
	asked := int64(0)
	r := newMarkedRig(t, action.WithAdmit(func(n int64) bool { asked += n; return false }))
	dir := r.checkout("first")
	npmTree(t, dir)
	pa := r.install(dir, nil)
	outs := map[string]OutputInfo{"modules": {Path: pa.outputPath(pa.Outputs[0]), Kind: "dir"}}
	st, err := collect(context.Background(), pa, outs, nil, keeping{cache: r.cache})
	if err != nil || !errors.Is(st.refused, action.ErrNotAdmitted) || outs["modules"].Content == "" {
		t.Fatalf("refused %v, digest %q, %v", st.refused, outs["modules"].Content, err)
	}
	if n, err := r.cas.Usage(); err != nil || n.Blobs != 0 || asked < aloneMin {
		t.Errorf("%d blobs put, %d bytes asked for: %v", n.Blobs, asked, err)
	}
}

// A cache that cannot take the tree (a full disk) does not fail the run that made it: its digest is
// the same as when kept, and nothing is stored.
func TestMarkedTreeNotKept(t *testing.T) {
	r := newMarkedRig(t)
	dir := r.checkout("first")
	npmTree(t, dir)
	pa := r.install(dir, nil)
	content := func(into keeping) (string, error) {
		outs := map[string]OutputInfo{"modules": {Path: pa.outputPath(pa.Outputs[0]), Kind: "dir"}}
		st, err := collect(context.Background(), pa, outs, nil, into)
		if err != nil {
			t.Fatal(err)
		}
		return outs["modules"].Content, st.refused
	}
	want, _ := content(keeping{})
	var some cas.Digest
	shards := filepath.Dir(filepath.Dir(filepath.Dir(r.cas.Path(some))))
	if err := os.RemoveAll(shards); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, shards, "no directory", 0o644)
	if got, refused := content(keeping{cache: r.cache}); got != want || !errors.Is(refused, errNotKept) {
		t.Errorf("digest %s, want %s; refused: %v", got, want, refused)
	}
}

// Two locks' trees share the bundles of what they have in common, and an executable comes back one.
func TestMarkedTreesShareBundles(t *testing.T) {
	r := newMarkedRig(t)
	body := strings.Repeat("module.exports = 1\n", 400)
	tree := func(dir string, changed int) {
		for i := range 1200 {
			text := fmt.Sprintf("// %d\n%s", i, body[:200+i*37%7000])
			if i/20 == changed {
				text += "// another version\n"
			}
			writeTestFile(t, filepath.Join(dir, "node_modules", fmt.Sprintf("p%03d", i/20), fmt.Sprintf("m%04d.js", i)), text, map[bool]os.FileMode{true: 0o755, false: 0o644}[i%97 == 0])
		}
		writeTestFile(t, filepath.Join(dir, "node_modules", ".package-lock.json"), fmt.Sprint(changed), 0o644)
	}
	store := func(name string, changed int) (map[cas.Digest]int64, map[string]string) {
		dir := r.checkout(name)
		tree(dir, changed)
		writeTestFile(t, filepath.Join(dir, "package-lock.json"), fmt.Sprint(changed), 0o644)
		r.store(r.install(dir, nil))
		rec, ok := r.cache.Restorable(context.Background(), mustKey(t, r, r.install(dir, nil)), action.Want{})
		if !ok {
			t.Fatal("no record")
		}
		return rec.Blobs(), snapshot(t, filepath.Join(dir, "node_modules"))
	}
	a, _ := store("a", -1)
	b, want := store("b", 30)
	fresh := 0
	for d := range b {
		if _, ok := a[d]; !ok {
			fresh++
		}
	}
	// The changed package's bundle, the marker's and the index.
	if fresh == 0 || fresh > 5 || len(b) < 6 {
		t.Errorf("%d of %d blobs are new for one package of sixty", fresh, len(b))
	}
	again := r.checkout("again")
	writeTestFile(t, filepath.Join(again, "package-lock.json"), "30", 0o644)
	if !r.check(r.install(again, nil)) {
		t.Fatal("missed")
	}
	got := snapshot(t, filepath.Join(again, "node_modules"))
	sameSnapshot(t, "restored", got, want)
	if runtime.GOOS != "windows" && !strings.HasSuffix(got["p000/m0000.js"], " exec") {
		t.Errorf("an executable came back as %q", got["p000/m0000.js"])
	}
}
