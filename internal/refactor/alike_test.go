package refactor

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// A member of a value that may be passed as the renamed member's type: a literal's no type names is
// a candidate by name, which the build and the tests decide; another declared type's is left, and
// the answer does not say it is no use.
func TestRenameMemberAlikeByShape(t *testing.T) {
	const (
		opts, optsStrict = "lang . . . o/Options#", "lang . . . o/Options#strict."
		other, otherS    = "lang . . . o/Other#", "lang . . . o/Other#strict."
	)
	const lib = "type Options { strict? }\ntype Other { strict }\n"
	const use = "o = { 'strict': 1 }\nf(o)\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("o/lib.x", lib, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: opts, Kind: graph.KindType, Name: "Options", Span: span(lib, 1, "Options", 0)},
		{Symbol: optsStrict, Kind: graph.KindProperty, Subkind: "optional-property", Name: "strict", Parent: opts, Span: span(lib, 1, "strict", 0)},
		{Symbol: other, Kind: graph.KindType, Name: "Other", Span: span(lib, 2, "Other", 0)},
		{Symbol: otherS, Kind: graph.KindProperty, Name: "strict", Parent: other, Span: span(lib, 2, "strict", 0)},
	}
	f = tr.file("o/use.x", use, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "local 1", Kind: graph.KindProperty, Subkind: "literal-property", Name: "strict", Signature: "{ strict }", Span: span(use, 1, "'strict'", 0)},
	}
	f.Refs = []graph.Ref{{To: opts, Rel: graph.RelTypeRef, Span: span(use, 2, "o", 0)}}
	g := tr.graph()
	p, err := planRename(g, tr.root, langRules, nil, "Options.strict", "exact", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := editLines(p), []string{"o/lib.x:1:16-22 strict>exact"}; !slices.Equal(got, want) {
		t.Errorf("edits %q, want %q", got, want)
	}
	if len(p.Candidates) != 1 || p.Candidates[0].Path != "o/use.x" || p.Candidates[0].Span != graph.SpanOn(1, 8, 14) || p.Candidates[0].Grade != graph.Inferred {
		t.Errorf("candidates %+v", p.Candidates)
	}
	if done := renameDone(g, p, nil, nil, "", nil); !strings.HasPrefix(done, "Left to check by hand: Other.strict (o/lib.x:2)") {
		t.Errorf("done: %s", done)
	}
	if line, _ := p.leftoverLine(g, tr.root, p.Candidates, nil); !strings.Contains(line, "none proven a use of") || !strings.Contains(line, "o/lib.x:2 (another declaration, Other.strict"+unjudged) {
		t.Errorf("left: %s", line)
	}
}

// An interface of a package read apart, whose methods the type has though nothing relates them:
// deleting one is refused, and a rename says what it leaves.
func TestAnotherPackagesInterface(t *testing.T) {
	const box, shutter = "go mod lib . l/Box#", "go mod app . a/shutter#"
	const lib, app = "type Box\nfunc Shut\n", "type shutter\nfunc Shut\nx.Shut()\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("l/l.x", lib, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: box, Kind: graph.KindType, Name: "Box", Span: span(lib, 1, "Box", 0)},
		{Symbol: box + "Shut().", Kind: graph.KindMethod, Name: "Shut", Parent: box, Span: span(lib, 2, "Shut", 0), Extent: span(lib, 2, "func Shut", 0)},
	}
	f = tr.file("a/a.x", app, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: shutter, Kind: graph.KindInterface, Name: "shutter", Span: span(app, 1, "shutter", 0)},
		{Symbol: shutter + "Shut().", Kind: graph.KindMethod, Subkind: "interface-method", Name: "Shut", Parent: shutter, Span: span(app, 2, "Shut", 0)},
	}
	f.Refs = []graph.Ref{{To: shutter + "Shut().", Rel: graph.RelCall, Span: span(app, 3, "Shut", 0)}}
	g := tr.graph()
	if _, err := planDelete(g, tr.root, langRules, nil, "Box.Shut", "", noneBuilt); err == nil || !strings.Contains(err.Error(), "every member shutter.Shut()'s type asks for") {
		t.Errorf("delete: %v", err)
	}
	p, err := planRename(g, tr.root, langRules, nil, "Box.Shut", "Fini", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if line, _ := p.leftoverLine(g, tr.root, p.Candidates, nil); !strings.Contains(line, "a/a.x:2,3 (another declaration, shutter.Shut()"+unjudged) {
		t.Errorf("left: %s", line)
	}
}
