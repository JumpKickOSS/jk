package graphsvc

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/internal/graph/extract/templates"
	"jumpkick.build/jk/protocol"
)

// A pack's unextracted sources (graph.unextracted) in its own members are unread, each naming
// the schemes it can use; a file an extractor reads, another pack's member, and other suffixes
// are not, nor a file of the suffix outside the pack's roots.
func TestUnextractedSourcesAreUnread(t *testing.T) {
	w := Workspace{
		Members: []Member{{Dir: "app", Packs: []string{"p"}}, {Dir: "other", Packs: []string{"q"}}},
		Unextracted: map[string]protocol.UnextractedSources{
			"p": {Suffixes: []string{".kt", ".scala"}, Schemes: []string{"lang"}, Roots: []string{"src"}},
		},
	}
	all := map[string]entry{
		"app/src/A.kt":      {},
		"app/src/B.scala":   {},
		"app/src/C.java":    {},
		"app/src/D.txt":     {},
		"app/src/E.kt":      {},
		"other/F.kt":        {},
		"app/fixtures/G.kt": {},
	}
	got := unextractedOf(w, all, func(p string) bool { return p == "app/src/C.java" || p == "app/src/E.kt" })
	want := []graph.UnreadFile{
		{Path: "app/src/A.kt", Reason: reasonUnextracted, Schemes: []string{"lang"}},
		{Path: "app/src/B.scala", Reason: reasonUnextracted, Schemes: []string{"lang"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unextracted\n%+v\nwant\n%+v", got, want)
	}
	if got := unextractedOf(Workspace{Members: w.Members}, all, func(string) bool { return false }); got != nil {
		t.Errorf("no pack declares any: %+v", got)
	}
}

// Files with code of a pack's language that no extractor reads are found by what they hold: not
// prose, not a data format, and not again while their stat stands.
func TestEmbeddedCode(t *testing.T) {
	root := t.TempDir()
	all := map[string]entry{}
	for p, text := range map[string]string{
		"a.weave": "import { x } from './m'\nx()\n", "page.html": "<script>import { x } from './m'</script>", "README.md": "Write\n\n```\nimport { x } from './m'\n```\n",
		"data.json": `{"x": "import { x } from './m'"}`, "notes.txt": "import { x } from './m'", "m.lang": "x", "prose.weave": "x", "other.loom": "import { x } from './m'",
	} {
		if err := os.WriteFile(filepath.Join(root, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		all[p] = entry{size: int64(len(text))}
	}
	st := &wsState{root: root, sniffed: map[string]sniffed{}, embedders: embeddersOf(Workspace{Embedded: map[string]protocol.EmbeddedSources{
		"p": {Words: []string{"import"}, Pattern: `import .* from`, Except: []string{".loom"}, Schemes: []string{"lang"}}}})}
	reg := &graph.Registry{}
	if err := errors.Join(templates.Register(reg), outline.Register(reg)); err != nil {
		t.Fatal(err)
	}
	find := func() []graph.Place {
		noExtractorOf(root, all, reg.For, map[string]bool{"m.lang": true}, st.embedders, st.sniffed)
		return graph.NewLinker("w").Graph().WithElsewhere(st.embedding()).NamedElsewhere("m.lang")
	}
	want := []graph.Place{{File: "a.weave", Line: 1}, {File: "page.html", Line: 1}}
	if got := find(); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := st.embedding().Names("other", []string{"x"}); got != nil {
		t.Errorf("of a scheme it cannot use: %v", got)
	}
	if got := st.embedding().Names("lang", []string{"x"}); len(got) != 3 {
		t.Errorf("names %v", got)
	}
}

// A project below the top of its git checkout leaves out what the ignore files above it name.
func TestWalkReadsTheIgnoreFilesAbove(t *testing.T) {
	top := t.TempDir()
	for p, body := range map[string]string{".git/HEAD": "", ".gitignore": "dist/\n", "web/.gitignore": "*.gen.ts\n",
		"web/src/a.ts": "a", "web/src/b.gen.ts": "b", "web/dist/a.js": "a", "web/pkg/dist/c.js": "c"} {
		writeFile(t, top, p, body)
	}
	all, _, _, err := walk(filepath.Join(top, "web"), walkOpts{})
	if got, want := slices.Sorted(maps.Keys(all)), []string{".gitignore", "src/a.ts"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("walked %q (%v), want %q", got, err, want)
	}
}
