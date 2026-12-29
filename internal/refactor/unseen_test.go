package refactor

import (
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// A delete refuses what the build after it would not say: constants whose values change, a
// declaration on the lines of another, and one that something no fact shows may use.
func TestDeleteRefusesWhatABuildPasses(t *testing.T) {
	const src = "const (\n  A = iota\n  B\n  C\n)\nvar X, Y int\ntype T struct {\n  f int `t`\n  g int\n}\nfunc link() {}\nvar alone int\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/a.x", src, graph.Exact)
	decl := func(id, name string, kind graph.DeclKind, parent string, line int, extent graph.Span) string {
		sym := "lang . . . p/" + id
		if parent != "" {
			parent = "lang . . . p/" + parent
		}
		if !extent.Known() {
			l := strings.Split(src, "\n")[line-1]
			extent = graph.Span{Start: graph.Pos{Line: line, Col: 1 + len(l) - len(strings.TrimLeft(l, " "))}, End: graph.Pos{Line: line, Col: len(l) + 1}}
		}
		f.Decls = append(f.Decls, graph.Decl{Symbol: sym, Parent: parent, Kind: kind, Name: name, Span: span(src, line, name, 0), Extent: extent})
		return sym
	}
	a, b, c := decl("A.", "A", graph.KindConstant, "", 2, graph.Span{}), decl("B.", "B", graph.KindConstant, "", 3, graph.Span{}), decl("C.", "C", graph.KindConstant, "", 4, graph.Span{})
	decl("X.", "X", graph.KindVariable, "", 6, graph.Span{})
	decl("Y.", "Y", graph.KindVariable, "", 6, graph.Span{})
	typ := decl("T#", "T", graph.KindType, "", 7, graph.Span{Start: graph.Pos{Line: 7, Col: 1}, End: graph.Pos{Line: 10, Col: 2}})
	tag := decl("T#f.", "f", graph.KindField, "T#", 8, graph.Span{})
	decl("T#g.", "g", graph.KindField, "T#", 9, graph.Span{})
	link := decl("link().", "link", graph.KindFunction, "", 11, graph.Span{})
	decl("alone.", "alone", graph.KindVariable, "", 12, graph.Span{})
	at := func(line int) graph.Span {
		p := graph.Pos{Line: line, Col: 3}
		return graph.Span{Start: p, End: p}
	}
	f.Refs = append(f.Refs,
		graph.Ref{From: b, To: a, Rel: graph.RelRead, Span: at(3), Context: graph.UseCounted},
		graph.Ref{From: c, To: b, Rel: graph.RelRead, Span: at(4), Context: graph.UseCounted},
		graph.Ref{To: tag, Rel: graph.RelMayUse, Span: at(8), Context: graph.MayTag},
		graph.Ref{To: typ, Rel: graph.RelMayUse, Span: at(12), Context: graph.MayReflect},
		graph.Ref{To: link, Rel: graph.RelMayUse, Span: at(11), Context: graph.MayLink})
	g := tr.graph()
	for _, tc := range []struct{ address, want string }{
		{"A", "the values of B and C would change"},
		{"B", "the value of C would change"},
		{"C", ""},
		{"X", "X shares its declaration with Y (p/a.x:6)"},
		{"T.f", "its declaration has a mark (a tag or a decorator, p/a.x:8)"},
		{"T.g", "a value of its type is given where any is taken (p/a.x:12)"},
		{"link", "a directive gives it to the linker"},
		{"alone", ""},
		{"T", ""}, // with its fields: nothing names it
	} {
		_, err := planDelete(g, tr.root, langRules, nil, tc.address, "", noneBuilt)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("delete %s: %v, want %q", tc.address, err, tc.want)
		}
	}
}

// A field that embeds a type has its name: it is renamed with it, wherever it is reached by, and
// not by itself.
func TestRenameTypeTakesItsEmbeddedFields(t *testing.T) {
	const src = "type Base struct {}\ntype E struct { Base }\nfunc f(e E) { e.Base }\ntype Other struct { Base int }\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/a.x", src, graph.Exact)
	id := func(s string) string { return "lang . . . p/" + s }
	f.Decls = append(f.Decls,
		graph.Decl{Symbol: id("Base#"), Kind: graph.KindType, Name: "Base", Span: span(src, 1, "Base", 0)},
		graph.Decl{Symbol: id("E#"), Kind: graph.KindType, Name: "E", Span: span(src, 2, "E", 0)},
		graph.Decl{Symbol: id("E#Base."), Parent: id("E#"), Kind: graph.KindField, Subkind: "embedded", Name: "Base", Span: span(src, 2, "Base", 0)},
		graph.Decl{Symbol: id("f()."), Kind: graph.KindFunction, Name: "f", Span: span(src, 3, "f", 0)},
		graph.Decl{Symbol: id("Other#"), Kind: graph.KindType, Name: "Other", Span: span(src, 4, "Other", 0)},
		graph.Decl{Symbol: id("Other#Base."), Parent: id("Other#"), Kind: graph.KindField, Name: "Base", Span: span(src, 4, "Base", 0)})
	f.Refs = append(f.Refs,
		graph.Ref{From: id("E#"), To: id("Base#"), Rel: graph.RelTypeRef, Span: span(src, 2, "Base", 0)},
		graph.Ref{From: id("f()."), To: id("E#Base."), Rel: graph.RelRead, Span: span(src, 3, "Base", 0)})
	g := tr.graph()
	p, err := planRename(g, tr.root, langRules, nil, "Base", "Core", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	var lines []int
	for _, e := range p.Edits["p/a.x"] {
		lines = append(lines, e.Span.Start.Line)
	}
	if len(p.Renames) != 2 || p.Renames[1].New != id("E#Core.") || len(lines) != 3 {
		t.Errorf("renames %+v, edits at lines %v", p.Renames, lines)
	}
	if _, err := planRename(g, tr.root, langRules, nil, "E.Base", "Core", noneBuilt, callform.MCP); err == nil || !strings.Contains(err.Error(), "is an embedded field, named after its type") {
		t.Errorf("an embedded field by itself: %v", err)
	}
}

// A type that implements an interface of its own name without saying so keeps its name.
func TestRenameLeavesANamesakeThatImplementsIt(t *testing.T) {
	const src = "interface File\ntype File\nvar x File\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/a.x", src, graph.Exact)
	const face, impl = "lang . . . p/File#", "lang . . . p/mem/File#"
	f.Decls = append(f.Decls, graph.Decl{Symbol: face, Kind: graph.KindInterface, Name: "File", Span: span(src, 1, "File", 0)},
		graph.Decl{Symbol: impl, Kind: graph.KindType, Name: "File", Span: span(src, 2, "File", 0)})
	f.Refs = append(f.Refs, graph.Ref{From: impl, To: face, Rel: graph.RelImplements, Span: span(src, 2, "File", 0)},
		graph.Ref{To: face, Rel: graph.RelTypeRef, Span: span(src, 3, "File", 0)})
	p, err := planRename(tr.graph(), tr.root, langRules, nil, "p.File", "Doc", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := editLines(p); len(got) != 2 || strings.Contains(strings.Join(got, " "), "a.x:2") {
		t.Errorf("edits %q", got)
	}
}

// What a proof says of the projects its build did not cover.
func TestApart(t *testing.T) {
	rules := map[string]*protocol.RefactorRules{"x": {Projects: []string{"own.mod"}}}
	for _, tc := range []struct {
		name    string
		tiers   map[string]graph.Tier
		touched []string
		want    []string
	}{
		{"none reached", map[string]graph.Tier{"a.x": graph.Exact, "sub/b.x": graph.Exact}, []string{"a.x"}, nil},
		{"one edited and read", map[string]graph.Tier{"a.x": graph.Exact, "sub/in/b.x": graph.Exact}, []string{"a.x", "sub/in/b.x"}, []string{"the build does not cover sub (a project of its own)"}},
		{"one that may use it, not read", map[string]graph.Tier{"a.x": graph.Exact, "sub/b.x": graph.Syntactic}, []string{"a.x"}, []string{"Not proven in sub", "did not read sub/b.x whole"}},
		{"one not read that does not name it", map[string]graph.Tier{"a.x": graph.Exact, "sub/other.x": graph.Syntactic}, []string{"a.x"}, nil},
		{"one edited, not read", map[string]graph.Tier{"a.x": graph.Exact, "sub/other.x": graph.Syntactic}, []string{"sub/other.x"}, []string{"Not proven in sub"}},
		{"another language's file", map[string]graph.Tier{"a.x": graph.Exact, "sub/b.y": graph.Syntactic}, []string{"a.x"}, nil},
		{"a directory of the member's own", map[string]graph.Tier{"a.x": graph.Exact, "dir/b.x": graph.Syntactic}, []string{"a.x"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			writeFiles(t, tr.root, map[string]string{"sub/own.mod": ""})
			for p, tier := range tc.tiers {
				body := "Name\n"
				if strings.Contains(p, "other") {
					body = "nothing\n"
				}
				tr.file(p, body, tier)
			}
			v := graphsvc.View{Root: tr.root, Members: []graphsvc.Member{{Dir: ".", Packs: []string{"x"}}}, Refactor: rules}
			got, err := apartOf(v, tr.graph(), tc.touched, []string{"Name"})
			if err != nil || (got == "") != (len(tc.want) == 0) {
				t.Fatalf("%q %v, want %q", got, err, tc.want)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q lacks %q", got, w)
				}
			}
		})
	}
}

// What a framework uses by its name keeps the name, its parameters and its place in the file; what it
// uses by the file's place may have another name.
func TestWhatAFrameworkUses(t *testing.T) {
	const src = "fun GET(a)\nfun Page(a)\nfun own(a)\nval config\nport 1\nval colours\nred 2\n"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/route.x", src, graph.Exact)
	id := func(s string) string { return "lang . . . p/" + s + "()." }
	for i, n := range []string{"GET", "Page", "own"} {
		l := strings.Split(src, "\n")[i]
		f.Decls = append(f.Decls, graph.Decl{Symbol: id(n), Kind: graph.KindFunction, Name: n, Span: span(src, i+1, n, 0),
			Extent: graph.Span{Start: graph.Pos{Line: i + 1, Col: 1}, End: graph.Pos{Line: i + 1, Col: len(l) + 1}}})
	}
	for _, m := range [][3]string{{"4", "config", "port"}, {"6", "colours", "red"}} {
		line, _ := strconv.Atoi(m[0])
		p := "lang . . . p/" + m[1] + "."
		f.Decls = append(f.Decls, graph.Decl{Symbol: p, Kind: graph.KindConstant, Name: m[1], Span: span(src, line, m[1], 0)},
			graph.Decl{Symbol: p + m[2] + ".", Parent: p, Kind: graph.KindProperty, Name: m[2], Span: span(src, line+1, m[2], 0)})
	}
	at := graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 1, Col: 1}}
	for _, r := range [][2]string{{"config", graph.MayName}, {"config", graph.MayMembers}, {"colours", graph.MayName}} {
		f.Refs = append(f.Refs, graph.Ref{To: "lang . . . p/" + r[0] + ".", Rel: graph.RelMayUse, Span: at, Context: r[1] + "next"})
	}
	f.Refs = append(f.Refs, graph.Ref{To: id("GET"), Rel: graph.RelMayUse, Span: at, Context: graph.MayName + "next"},
		graph.Ref{To: id("Page"), Rel: graph.RelMayUse, Span: at, Context: graph.MayPlace + "next"})
	g := tr.graph()
	for _, c := range []struct{ address, del, rename, sig string }{
		{"GET", "next uses it by its name", "next uses p.GET() by its name", "next uses GET from where"},
		{"Page", "next uses it, from where", "", "next uses Page from where"},
		{"own", "", "", ""},
	} {
		check := func(verb, want string, err error) {
			t.Helper()
			if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
				t.Errorf("%s %s: %v, want %q", verb, c.address, err, want)
			}
		}
		_, err := planDelete(g, tr.root, langRules, nil, c.address, "", noneBuilt)
		check("delete", c.del, err)
		p, err := planRename(g, tr.root, langRules, nil, c.address, "other", noneBuilt, callform.MCP)
		if err == nil && len(p.unseen) > 0 {
			t.Errorf("rename %s: %q may still use it, which its new name does not keep from it", c.address, p.unseen)
		}
		check("rename", c.rename, err)
		_, err = resolveTarget(g, nil, tr.root, c.address, map[string]bool{}, false, nil, callform.MCP)
		check("signature", c.sig, err)
	}
	// The members of a value it reads keep their names; those of one it hands to other code do not.
	if _, err := planRename(g, tr.root, langRules, nil, "config.port", "door", noneBuilt, callform.MCP); err == nil || !strings.Contains(err.Error(), "by its name") {
		t.Errorf("rename config.port: %v", err)
	}
	if p, err := planRename(g, tr.root, langRules, nil, "colours.red", "crimson", noneBuilt, callform.MCP); err != nil || len(p.unseen) > 0 {
		t.Errorf("rename colours.red: %v", err)
	}
}
