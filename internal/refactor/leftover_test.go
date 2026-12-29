package refactor

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// After a field's rename, the answer names every place the files the graph reads still write the
// old name, its first letter in either case, with why each was left: another declaration (a local,
// by the function it is in; another type's member, by its name), an anchor of the same name (a
// column), or text no reader binds to the renamed one (a template's text and message key). Only
// whole words count, the lines of the candidates listed apart are skipped, and past leftoverShown
// groups the rest are counted. The smoke fixture's rename on the agent bench, in small: every
// agent grepped for the old name after an answer that named only the local (r82).
func TestRenameLeftovers(t *testing.T) {
	const (
		acct = "lang . . . a#Account#holder."
		line = "lang . . . s#Statement#line()."
		ward = "lang . . . w#Ward#owner."
	)
	stmt := "class Statement {\n  String line(Account account) {\n    String owner = account.getHolder();\n    return owner + owner.trim();\n  }\n}\n"
	schema := "CREATE TABLE accounts (\n  owner VARCHAR(80) NOT NULL,\n  owners INT\n);\n"
	tmpl := "<p th:text=\"${account.holder}\">owner</p>\n<p th:text=\"#{owner.label}\">Owner</p>\n<p>ownership</p>\n"
	wardSrc := "class Ward { String owner; }\n"
	build := func(t *testing.T, extra int) (*graph.Graph, string) {
		tr := &tree{t: t, root: t.TempDir()}
		f := tr.file("s/Statement.x", stmt, graph.Exact)
		f.Decls = []graph.Decl{
			{Symbol: line, Kind: graph.KindMethod, Name: "line", Span: span(stmt, 2, "line", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 3}, End: graph.Pos{Line: 5, Col: 4}}},
			{Symbol: "local 1", Kind: graph.KindVariable, Name: "owner", Parent: line, Span: span(stmt, 3, "owner", 0)},
		}
		f.Refs = []graph.Ref{
			{From: line, To: "local 1", Rel: graph.RelRead, Span: span(stmt, 4, "owner", 0)},
			{From: line, To: "local 1", Rel: graph.RelRead, Span: span(stmt, 4, "owner", 1)},
			{From: line, To: acct, Rel: graph.RelRead, Span: span(stmt, 3, "getHolder", 0)},
		}
		s := tr.file("db/schema.sql", schema, graph.Exact)
		s.Anchors = []graph.AnchorFact{{Kind: graph.AnchorColumn, Name: "accounts.owner", Rel: graph.RelDefines, Grade: graph.Declared, Span: span(schema, 2, "owner", 0)}}
		tr.outlined("templates/statement.html", tmpl)
		w := tr.file("w/Ward.x", wardSrc, graph.Exact)
		w.Decls = []graph.Decl{{Symbol: ward, Kind: graph.KindField, Name: "owner", Span: span(wardSrc, 1, "owner", 0)}}
		for i := range extra {
			tr.outlined(fmt.Sprintf("notes/n%02d.md", i), "the owner signs\n")
		}
		return tr.graph(), tr.root
	}
	renamed := map[string]bool{"lang . . . a#Account#owner.": true, acct: true}
	for _, tc := range []struct {
		name  string
		extra int
		skip  map[pathLine]bool
		want  string
	}{
		{"every place, with why", 0, nil,
			"Still spelled owner (8 places, first letter in either case), none a use of Account.owner: " +
				"db/schema.sql:2 (anchor column:accounts.owner); " +
				"s/Statement.x:3,4 (another declaration, a local of s.Statement.line()); " +
				"templates/statement.html:1,2 (text, not proven a use of it); " +
				"w/Ward.x:1 (another declaration, w.Ward.owner)."},
		{"a candidate's line is listed apart", 0, map[pathLine]bool{{"templates/statement.html", 2}: true},
			"Still spelled owner (6 places, first letter in either case), none a use of Account.owner: " +
				"db/schema.sql:2 (anchor column:accounts.owner); " +
				"s/Statement.x:3,4 (another declaration, a local of s.Statement.line()); " +
				"templates/statement.html:1 (text, not proven a use of it); " +
				"w/Ward.x:1 (another declaration, w.Ward.owner)."},
		{"past the groups shown, counted", 9, nil,
			"; and 9 more in 5 files."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, root := build(t, tc.extra)
			got := leftoverLine("Account.owner", leftovers(g, root, []string{"owner"}, renamed, nil, tc.skip))
			if !strings.Contains(got, tc.want) {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
			if tc.extra > 0 && !strings.HasPrefix(got, fmt.Sprintf("Still spelled owner (%d places", 8+tc.extra)) {
				t.Errorf("the count is not every place: %s", got)
			}
		})
	}
	if got := leftoverLine("Account.owner", nil); got != "" {
		t.Errorf("none left: %q", got)
	}
}

// Of the places left, those in a file that puts something in a module's place by its language's rules
// may be the renamed one's, unless the compiler read the file.
func TestLeftoversInMocks(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("m/a.x", "mock('m', { owner: 1 })\n", graph.Exact)
	tr.outlined("m/b.x", "mock('m', { owner: 1 })\n")
	tr.outlined("m/c.x", "other({ owner: 1 })\n")
	tr.outlined("fakes/d.x", "owner = 1\n")
	g := tr.graph()
	ls := leftovers(g, tr.root, []string{"owner"}, nil, nil, nil)
	rules := map[string]*protocol.RefactorRules{"lang": {StandIns: `^fakes/|mock\(`}, "none": nil}
	mocks := mocksAmong(g, tr.root, ls, rules)
	if want := []string{"fakes/d.x:1", "m/b.x:1"}; !slices.Equal(mocks, want) {
		t.Errorf("%q, want %q", mocks, want)
	}
	if done := renameDone(g, &Plan{Renames: []Rename{{Name: "owner"}}}, nil, nil, "", mocks); !strings.HasPrefix(done, "Left to check by hand: what stands in for its module at fakes/d.x:1, m/b.x:1 (a mock)") {
		t.Errorf("done: %s", done)
	}
}
