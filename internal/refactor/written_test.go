package refactor

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// The files a write leaves on disk are what a refactoring's new_sha covers: an edited file, a
// moved one under its new path; none once undone.
func TestWrittenFiles(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	for p, text := range map[string]string{"a/Old.x": "class Old {}\n", "b/Use.x": "Old o;\n"} {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := func(line, col, end int) graph.Span {
		return graph.Span{Start: graph.Pos{Line: line, Col: col}, End: graph.Pos{Line: line, Col: end}}
	}
	edits := map[string][]Edit{
		"a/Old.x": {{Path: "a/Old.x", Span: at(1, 7, 10), Old: "Old", New: "New"}},
		"b/Use.x": {{Path: "b/Use.x", Span: at(1, 1, 4), Old: "Old", New: "New"}},
	}
	cs, err := changesOf(root, edits, []Move{{From: "a/Old.x", To: "a/New.x"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := writer{}.write(root, state, cs)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.written(); !slices.Equal(got, []string{"a/New.x", "b/Use.x"}) {
		t.Errorf("written %v", got)
	}
	if r := u.undo(); !r.whole() {
		t.Fatal(r.said())
	}
	if got := u.written(); got != nil {
		t.Errorf("undone, written %v", got)
	}
}
