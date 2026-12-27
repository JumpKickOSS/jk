package bundle

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// walked is a tree of n small files in path order, as a walk finds one.
func walked(n int) []File {
	r := rand.New(rand.NewSource(1))
	files := make([]File, n)
	for i := range files {
		files[i] = File{Rel: fmt.Sprintf("pkg-%04d/lib/m%06d.js", i/20, i), Size: 100 + int64(r.ExpFloat64()*6000)}
	}
	return files
}

// Bundles hold every file once and in order, none past its bounds, a large file alone; and a
// package put into the middle of a tree changes the bundles around it and no others.
func TestCutBundles(t *testing.T) {
	files := walked(20000)
	files[777].Size, files[778].Size, files[19999].Size = Alone, 90<<20, Alone
	named := func(files []File) map[string]bool {
		out := map[string]bool{}
		start := 0
		for _, end := range Cut(files) {
			var size int64
			var id strings.Builder
			for _, f := range files[start:end] {
				size += f.Size
				fmt.Fprintf(&id, "%s %d\n", f.Rel, f.Size)
				if f.Size >= Alone && end-start != 1 {
					t.Errorf("%s (%d bytes) shares a bundle", f.Rel, f.Size)
				}
			}
			if end <= start || end-start > MaxFiles || (size > Max && end-start != 1) {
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
		more = append(more, File{Rel: fmt.Sprintf("pkg-0499/zz/n%02d.js", i), Size: 3000})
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
	if Cut(nil) != nil {
		t.Error("a tree of no files has a bundle")
	}
}

// An index reads back as it was written, and one no jk wrote is refused.
func TestParseIndex(t *testing.T) {
	files := walked(3000)
	files[5].Exec, files[9].Rel = true, "a name with spaces/x y.js"
	files[2000].Size = 3 << 20
	ends := Cut(files)
	got, err := Parse(Index(files, ends))
	if err != nil || len(got) != len(ends) {
		t.Fatalf("%d bundles, want %d: %v", len(got), len(ends), err)
	}
	var back []File
	for _, b := range got {
		back = append(back, b.Files...)
	}
	if !slices.Equal(back, files) {
		t.Error("the files read back are not those written")
	}
	if b, err := Parse(nil); err != nil || len(b) != 0 {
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
		fmt.Sprintf("2 %d\n1 - a\n%d - b\n", Max+1, Max),
	} {
		if _, err := Parse([]byte(text)); !errors.Is(err, ErrBadIndex) {
			t.Errorf("%q read: %v", text, err)
		}
	}
}
