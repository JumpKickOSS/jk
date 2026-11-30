package gograph

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestMemberOnTree times a cold Member.Extract of every .go file of a real tree, with the
// build cache TestMain made empty, and logs its passes and problems: the measure behind
// internal/gopack/BENCH.md's "Which passes run". Opt-in: JK_GOGRAPH_MEMBER=<module directory>
// (its module cache and proxy as the environment says); JK_GOGRAPH_GOCACHE=<dir> uses that build
// cache instead (a build's, to time the pass after it), JK_GOGRAPH_SOURCEDEPS=1 sets SourceDeps.
func TestMemberOnTree(t *testing.T) {
	root := os.Getenv("JK_GOGRAPH_MEMBER")
	if root == "" {
		t.Skip("JK_GOGRAPH_MEMBER names no tree")
	}
	goBin := needGo(t)
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if c := os.Getenv("JK_GOGRAPH_GOCACHE"); c != "" {
		t.Setenv("GOCACHE", c)
	}
	m := &Member{GoBin: goBin, Root: root, Dir: root, SourceDeps: os.Getenv("JK_GOGRAPH_SOURCEDEPS") == "1"}
	t0 := time.Now()
	res, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]bool{}
	for _, f := range res.Fragments {
		for _, fl := range f.Files {
			read[fl.Path] = true
		}
	}
	t.Logf("%d of %d .go files with exact facts, %d problems, wall %.1f s", len(read), len(files), len(res.Diagnostics), time.Since(t0).Seconds())
	for _, p := range m.LastPasses() {
		t.Logf("pass %s", p)
	}
	for i, d := range res.Diagnostics {
		if i == 5 {
			break
		}
		t.Logf("problem %s %+v", d.Message, d.Location)
	}
	var unread []string
	for _, f := range files {
		if !read[f] {
			unread = append(unread, f)
		}
	}
	if len(unread) > 8 {
		unread = append(unread[:8], "…")
	}
	t.Logf("without exact facts: %v", unread)
}
