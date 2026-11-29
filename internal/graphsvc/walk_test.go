package graphsvc

import (
	"reflect"
	"testing"

	"jumpkick.build/jk/internal/graph"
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
