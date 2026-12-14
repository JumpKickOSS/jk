package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph/query"
)

// On a mixed repository every text file the graph does not read (no extractor reads its kind,
// or it is over the size bound) is counted in each answer's coverage and named by why in its
// completeness line, without making an exact answer about code incomplete; binary files are not
// counted; a file removed or claimed leaves the count; the outline, anchors and read of such a
// file say it was not read instead of answering as if it were empty.
func TestUnsearchedFilesAreCounted(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":          fixture["go.mod"],
		"a.go":            fixture["a.go"],
		"b.go":            fixture["b.go"],
		"deploy/run.sh":   "#!/bin/sh\nexec ./app --port \"$APP_PORT\"\n",
		"deploy/main.tf":  "resource \"x\" \"y\" {}\n",
		"api/shop.proto":  "syntax = \"proto3\";\n",
		"docs/guide.md":   "# Guide\n",
		"docs/notes.txt":  "plain text\n",
		"assets/logo.png": "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR",
		"Makefile":        "all:\n\tgo build ./...\n",
		"data/big.json":   "[" + strings.Repeat("1,", MaxFileBytes/2) + "1]",
		"data/big.bin":    "\x00" + strings.Repeat("x", MaxFileBytes),
		// Over the size bound, of a kind only file-format extractors read: unsearched, not
		// unread, so the answers about code stay complete.
		"deploy/big.yml": strings.Repeat("key: value\n", MaxFileBytes/10),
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
	// go.mod and notes.txt (no extractor), big.json and big.yml (over the size bound), and
	// run.sh, main.tf, shop.proto, guide.md and the Makefile (only the outline tier reads them):
	// not the PNG or big.bin (binary).
	if u.Coverage.Unsearched != 9 || u.Coverage.Unread != 0 {
		t.Errorf("unsearched %d, want 9: %+v", u.Coverage.Unsearched, u.Coverage)
	}
	text := u.Text(0)
	// The answer ends with what it searched and what it did not.
	if !strings.HasSuffix(text, "\nSearched: 2 files that could use it (2 .go). Not searched: 1 .md, 1 .proto, 1 .sh, 1 .tf, … (read at the outline tier only, which records no references); docs/notes.txt, go.mod (no graph extractor reads its kind); data/big.json, deploy/big.yml (over the size bound).") {
		t.Errorf("the answer does not say what was not searched:\n%s", text)
	}
	if !u.Complete || !strings.HasPrefix(strings.Split(text, "\n")[1], "Complete:") {
		t.Errorf("an exact answer about code is incomplete over files no extractor reads:\n%s", text)
	}
	g := mustGraph(t, s, root).Graph
	// A question about declarations searched run.sh; one about uses did not.
	if f := query.Find(g, "World*"); f.Coverage.Unsearched != 4 || !f.Complete {
		t.Errorf("find counts %d unsearched files, want 4 (complete %v)", f.Coverage.Unsearched, f.Complete)
	}
	if im := query.Impact(g, 0, "World"); im.Coverage.Unsearched != 9 {
		t.Errorf("impact counts %d unsearched files, want 9", im.Coverage.Unsearched)
	}
	if a := query.FileAnchors(g, "deploy/run.sh"); a.Coverage.Unsearched != 4 {
		t.Errorf("the anchors of run.sh count %d unsearched files, want 4:\n%s", a.Coverage.Unsearched, a.Text(0))
	}
	// A Markdown file is read at the outline tier, and its outline says so.
	if o := query.FileOutline(g, "docs/guide.md"); o.Coverage.Outline != 1 || !strings.Contains(o.Text(0), "1 of 1 files has only outline facts") || !strings.Contains(o.Text(0), "# Guide  docs/guide.md:1") {
		t.Errorf("outline of docs/guide.md: complete %v coverage %+v\n%s", o.Complete, o.Coverage, o.Text(0))
	}
	for _, p := range []string{"docs/notes.txt", "data/big.json", "deploy/big.yml"} {
		o := query.FileOutline(g, p)
		if o.Complete || o.Coverage.Unsearched != 1 || !strings.HasPrefix(o.Text(0), "Not complete: "+p+" was not read by the graph (") {
			t.Errorf("outline of %s: complete %v coverage %+v\n%s", p, o.Complete, o.Coverage, o.Text(0))
		}
		if a := query.FileAnchors(g, p); a.Coverage.Unsearched != 1 || !strings.Contains(a.Text(0), "so its anchors are unknown") {
			t.Errorf("anchors of %s: coverage %+v\n%s", p, a.Coverage, a.Text(0))
		}
	}
	if o := query.FileOutline(g, "no/such/file.md"); o.Text(0) != "No file no/such/file.md in the graph." {
		t.Errorf("a file that is not there: %s", o.Text(0))
	}
	for _, p := range []string{"notes.txt", "guide.md"} {
		if err := os.Remove(filepath.Join(root, "docs", p)); err != nil {
			t.Fatal(err)
		}
	}
	if u := ask(); u.Coverage.Unsearched != 7 {
		t.Errorf("after two removals: %d, want 7", u.Coverage.Unsearched)
	}
}
