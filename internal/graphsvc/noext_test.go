package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph/query"
)

// On a mixed repository every text file no extractor reads is counted in each answer's coverage
// and named by kind in its completeness line, without making an exact answer about code
// incomplete; binary files are not counted; a file removed or claimed leaves the count.
func TestUnextractedFilesAreCounted(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":          fixture["go.mod"],
		"a.go":            fixture["a.go"],
		"b.go":            fixture["b.go"],
		"deploy/run.sh":   "#!/bin/sh\nexec ./app --port \"$APP_PORT\"\n",
		"deploy/main.tf":  "resource \"x\" \"y\" {}\n",
		"api/shop.proto":  "syntax = \"proto3\";\n",
		"docs/guide.md":   "# Guide\n",
		"assets/logo.png": "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR",
		"Makefile":        "all:\n\tgo build ./...\n",
	})
	s := newService(t, state, &fakeSource{root: root, exact: true}, nil)
	ask := func() query.UsagesResult {
		t.Helper()
		v, err := s.Settled(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		return query.Usages(v.Graph, "World")
	}
	u := ask()
	// go.mod, main.tf, shop.proto, guide.md, Makefile: not the PNG, not run.sh (envconfig reads
	// shell scripts).
	if u.Coverage.Unextracted != 5 {
		t.Errorf("unextracted %d, want 5: %+v", u.Coverage.Unextracted, u.Coverage)
	}
	text := u.Text(0)
	if !strings.Contains(text, "5 files no graph extractor reads were not searched (1 .md, 1 .mod, 1 .proto, 1 .tf, …)") {
		t.Errorf("the answer does not say what was not searched:\n%s", text)
	}
	if !u.Complete || !strings.HasPrefix(strings.Split(text, "\n")[1], "Complete:") {
		t.Errorf("an exact answer about code is incomplete over files no extractor reads:\n%s", text)
	}
	if f := query.Find(mustGraph(t, s, root).Graph, "World*"); f.Coverage.Unextracted != 5 {
		t.Errorf("find counts %d unextracted files, want 5", f.Coverage.Unextracted)
	}
	if err := os.Remove(filepath.Join(root, "docs", "guide.md")); err != nil {
		t.Fatal(err)
	}
	if u := ask(); u.Coverage.Unextracted != 4 {
		t.Errorf("after a removal: %d, want 4", u.Coverage.Unextracted)
	}
}
