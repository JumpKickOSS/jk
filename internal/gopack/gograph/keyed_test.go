package gograph

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
)

// TestFactsOfAnEditDuringAPassAreNotKept: a file written between a pass's hashing of it and its
// parsing of it, then put back, answers for the text that is there: facts of the other text are
// not kept under the key of this one.
func TestFactsOfAnEditDuringAPassAreNotKept(t *testing.T) {
	goBin := needGo(t)
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	plat := "disc/plat_" + other + ".go"
	for _, c := range []struct {
		name  string
		tree  map[string]string
		files []string
		edit  string
		pass  int32 // which of the call's passes is caught, from 1
		cgo   bool
	}{
		{name: "the host pass", files: []string{"disc/disc.go"}, edit: "disc/disc.go", pass: 1},
		{name: "another platform's", files: []string{"disc/disc.go", plat}, edit: plat, pass: 2},
		{name: "a nested module", tree: map[string]string{
			"nested/go.mod": "module example.com/nested\n\ngo 1.22\n",
			"nested/n/n.go": "package n\n\nfunc N() int { return 1 }\n",
			"nested/n/m.go": "package n\n\nfunc M() int { return N() }\n",
		}, files: []string{"nested/n/n.go", "nested/n/m.go"}, edit: "nested/n/n.go", pass: 1},
		{name: "a cgo source", tree: map[string]string{
			"c/c.go": "package c\n\n// int one(void) { return 1; }\nimport \"C\"\n\nfunc One() int { return int(C.one()) }\n",
		}, files: []string{"c/c.go"}, edit: "c/c.go", pass: 1, cgo: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, _ := memberTree(t)
			for p, body := range c.tree {
				if err := writeTo(root, p, body); err != nil {
					t.Fatal(err)
				}
			}
			member := func() *Member {
				return &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}}
			}
			m := member()
			ctx := context.Background()
			if c.cgo && !m.hostCgo(ctx) {
				t.Skip("no cgo here")
			}
			path := filepath.Join(root, filepath.FromSlash(c.edit))
			was, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var passes atomic.Int32
			m.keyed = func() {
				if passes.Add(1) == c.pass {
					appendTo(t, path, "\nfunc Edited() {}\n")
				}
			}
			if _, err := m.Extract(ctx, c.files); err != nil {
				t.Fatal(err)
			}
			if passes.Load() < c.pass {
				t.Fatalf("%d passes, wanted to catch number %d", passes.Load(), c.pass)
			}
			m.keyed = nil
			if err := os.WriteFile(path, was, 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := m.Extract(ctx, c.files)
			if err != nil {
				t.Fatal(err)
			}
			want, err := member().Extract(ctx, c.files)
			if err != nil {
				t.Fatal(err)
			}
			g, w := byFile(t, got.Fragments), byFile(t, want.Fragments)
			if !slices.Contains(keys2(w), c.edit) {
				t.Fatalf("%s is not read: %v", c.edit, keys2(w))
			}
			if !equalFacts(g, w) {
				t.Errorf("%s answers with the edit's facts", c.edit)
			}
		})
	}
}
