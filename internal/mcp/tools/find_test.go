package tools

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// find by a supertype takes every type below it, and the members of those types when a kind or a
// name asks for them; an answer of none names the filter that has some.
func TestFindBySupertype(t *testing.T) {
	const pkg = "lang . . . p/"
	f := frag("p/P.x", graph.Exact, "code")
	line := 0
	decl := func(sym, parent string, kind graph.DeclKind) {
		line++
		name := strings.TrimRight(sym[strings.LastIndexAny(strings.TrimRight(sym, "#."), "/#")+1:], "#().")
		f.Decls = append(f.Decls, graph.Decl{Symbol: pkg + sym, Kind: kind, Name: name, Parent: parent, Span: graph.SpanOn(line, 1, 2)})
	}
	ref := func(from, to, rel string) {
		f.Refs = append(f.Refs, graph.Ref{From: pkg + from, To: pkg + to, Rel: rel, Span: graph.SpanOn(1, 1, 2)})
	}
	decl("Parser#", "", graph.KindInterface)
	decl("Parser#parse().", pkg+"Parser#", graph.KindMethod)
	decl("Strict#", "", graph.KindInterface) // an interface below Parser
	decl("Direct#", "", graph.KindType)
	decl("Direct#parse().", pkg+"Direct#", graph.KindMethod)
	decl("Direct#Inner#", pkg+"Direct#", graph.KindType)
	decl("Deep#", "", graph.KindType) // a class below Direct
	decl("Deep#parse().", pkg+"Deep#", graph.KindMethod)
	decl("Deep#reset().", pkg+"Deep#", graph.KindMethod)
	decl("Tight#", "", graph.KindType) // a class of Strict
	decl("Other#", "", graph.KindType)
	decl("Other#parse().", pkg+"Other#", graph.KindMethod)
	ref("Strict#", "Parser#", graph.RelInherits)
	ref("Direct#", "Parser#", graph.RelImplements)
	ref("Deep#", "Direct#", graph.RelInherits)
	ref("Tight#", "Strict#", graph.RelImplements)
	l := graph.NewLinker("find-test")
	if err := l.Put(f); err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	r.b.Graphs = fakeGraphs{GraphView{Graph: l.Graph(), Root: t.TempDir()}}
	c, _ := r.client(t, nil)
	c.Tool("project", map[string]any{"dir": r.dir})

	for _, tc := range []struct {
		name    string
		args    map[string]any
		want    []string
		instead string
	}{
		{"every implementer", map[string]any{"implements": "Parser"}, []string{"Deep", "Direct", "Tight"}, ""},
		{"an interface's subinterfaces", map[string]any{"extends": "Parser"}, []string{"Strict"}, ""},
		{"a class's subclasses", map[string]any{"extends": "Direct"}, []string{"Deep"}, ""},
		{"both filters", map[string]any{"extends": "Direct", "implements": "Parser"}, []string{"Deep"}, ""},
		{"their methods of a name", map[string]any{"implements": "Parser", "name": "parse", "kind": "method"}, []string{"Deep.parse()", "Direct.parse()"}, ""},
		{"the name alone", map[string]any{"implements": "Parser", "name": "parse"}, []string{"Deep.parse()", "Direct.parse()"}, ""},
		{"a type of the name", map[string]any{"implements": "Parser", "name": "D*"}, []string{"Deep", "Direct"}, ""},
		{"no nested type", map[string]any{"implements": "Parser", "kind": "type"}, []string{"Deep", "Direct", "Tight"}, ""},
		{"implements of a class", map[string]any{"implements": "Direct"}, nil, `extends has 1 where implements has none: find(extends="Direct")`},
		{"extends of a class of an interface", map[string]any{"extends": "Strict"}, nil, `implements has 1 where extends has none: find(implements="Strict")`},
		{"the methods too", map[string]any{"implements": "Direct", "name": "reset", "kind": "method"}, nil, `extends has 1 where implements has none: find(name="reset", extends="Direct", kind="method")`},
		{"none either way", map[string]any{"implements": "Other"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := c.Tool("find", tc.args)
			var got []string
			for _, l := range strings.Split(res.Text, "\n") {
				if parts := strings.Split(l, "  "); len(parts) == 3 && strings.HasPrefix(parts[2], "p/P.x") {
					got = append(got, parts[1])
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v:\n%s", got, tc.want, res.Text)
			}
			if tc.instead != "" && !strings.Contains(res.Text, tc.instead) || tc.instead == "" && strings.Contains(res.Text, "has none") {
				t.Errorf("the other filter, want %q:\n%s", tc.instead, res.Text)
			}
		})
	}
}
