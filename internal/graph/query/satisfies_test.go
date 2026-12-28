package query

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// What an answer about a member says of what it implements: a workspace's interface nothing calls,
// one declared outside, whose calls no file shows, and the levels above.
func TestUsagesOfWhatSatisfies(t *testing.T) {
	const (
		box, boxM = "lang . . . p/Box#", "lang . . . p/Box#Marshal()."
		in, inM   = "lang . . . p/Marshaler#", "lang . . . p/Marshaler#Marshal()."
		top, topM = "lang . . . p/Top#", "lang . . . p/Top#Marshal()."
		outM      = "lang maven lib 1 enc/Encoder#Marshal()."
		user      = "lang . . . p/use()."
	)
	for _, c := range []struct {
		name     string
		refs     []graph.Ref
		complete bool
		want     []string
		not      []string
	}{
		{"nothing", nil, true, []string{"Nothing uses it."}, nil},
		{"an interface nothing calls", []graph.Ref{{From: boxM, To: inM, Rel: graph.RelOverrides, Span: graph.SpanOn(2, 3, 10)}}, true,
			[]string{"No use found, but it implements Marshaler.Marshal() p/all.x:4"}, []string{"Nothing uses it"}},
		{"one called two levels up", []graph.Ref{{From: boxM, To: inM, Rel: graph.RelOverrides, Span: graph.SpanOn(2, 3, 10)},
			{From: inM, To: topM, Rel: graph.RelOverrides, Span: graph.SpanOn(4, 3, 10)}, {From: user, To: topM, Rel: graph.RelCall, Span: graph.SpanOn(9, 3, 10)}}, true,
			[]string{"1 site in 1 file", "through Top.Marshal()", "p/all.x:9", "implements Marshaler.Marshal() p/all.x:4"}, []string{"o use found"}},
		{"an interface outside", []graph.Ref{{From: boxM, To: outM, Rel: graph.RelOverrides, Span: graph.SpanOn(2, 3, 10)}}, false,
			[]string{"Not complete: it implements or overrides enc.Encoder.Marshal(), declared outside the workspace", "No use found."}, []string{"Nothing uses it"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := frag("p/all.x", graph.Exact, "code")
			f.Decls = []graph.Decl{
				{Symbol: box, Kind: graph.KindType, Name: "Box", Span: graph.SpanOn(1, 6, 9)},
				{Symbol: boxM, Kind: graph.KindMethod, Name: "Marshal", Parent: box, Span: graph.SpanOn(2, 3, 10)},
				{Symbol: in, Kind: graph.KindInterface, Name: "Marshaler", Span: graph.SpanOn(3, 6, 15)},
				{Symbol: inM, Kind: graph.KindMethod, Name: "Marshal", Parent: in, Span: graph.SpanOn(4, 3, 10)},
				{Symbol: top, Kind: graph.KindInterface, Name: "Top", Span: graph.SpanOn(5, 6, 9)},
				{Symbol: topM, Kind: graph.KindMethod, Name: "Marshal", Parent: top, Span: graph.SpanOn(6, 3, 10)},
				{Symbol: user, Kind: graph.KindFunction, Name: "use", Span: graph.SpanOn(8, 6, 9)},
			}
			f.Refs = c.refs
			g := build(t, f)
			r := Usages(g, "Box.Marshal")
			text := r.Text(0)
			if r.Complete != c.complete {
				t.Errorf("complete %v\n%s", r.Complete, text)
			}
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("no %q in\n%s", w, text)
				}
			}
			for _, w := range c.not {
				if strings.Contains(text, w) {
					t.Errorf("%q in\n%s", w, text)
				}
			}
			if i := Callers(g, 0, "Box.Marshal"); i.Complete != c.complete {
				t.Errorf("callers complete %v\n%s", i.Complete, i.Text(0))
			}
			if n := len(Callers(g, 0, "Box.Marshal").Dependents); (n == 1) != strings.Contains(text, "p/all.x:9") {
				t.Errorf("%d callers", n)
			}
		})
	}
}

// An interface's method may have its interface's name: Render.Render is it, not a constructor.
func TestResolveAMemberNamedAsItsType(t *testing.T) {
	f := frag("p/r.x", graph.Exact, "code")
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . p/Render#", Kind: graph.KindInterface, Name: "Render", Span: graph.SpanOn(1, 6, 12)},
		{Symbol: "lang . . . p/Render#Render().", Kind: graph.KindMethod, Name: "Render", Parent: "lang . . . p/Render#", Span: graph.SpanOn(2, 3, 9)},
	}
	g := build(t, f)
	for _, q := range []string{"Render.Render", "Render.Render()", "p.Render.Render"} {
		nodes, _ := Resolve(g, q)
		if len(nodes) != 1 || nodes[0].ID != "lang . . . p/Render#Render()." {
			t.Errorf("%s is %v", q, nodes)
		}
	}
}

// Where types match by their members, a class's member may be used through a type it never names:
// one whose every member it has.
func TestUsagesThroughAShape(t *testing.T) {
	const pt, loose = "lang . . . p/Pt#", "lang . . . p/Loose#"
	for _, c := range []struct {
		name       string
		sub, other string // Pt.px's subkind, and its other member
		used       bool
		complete   bool
	}{
		{"one it may be passed as", typeMember, "py", true, false},
		{"one that asks for more", typeMember, "pz", true, true},
		{"one nothing uses", typeMember, "py", false, true},
		{"a language whose types match by name", "", "py", true, true},
		{"an interface of its own package, whose relations are told", packageMember, "py", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := frag("p/all.x", graph.Exact, "code")
			prop := func(owner, name, sub string, line int) graph.Decl {
				return graph.Decl{Symbol: owner + name + ".", Kind: graph.KindProperty, Subkind: sub, Name: name, Parent: owner, Span: graph.SpanOn(line, 3, 5)}
			}
			f.Decls = []graph.Decl{
				{Symbol: pt, Kind: graph.KindInterface, Name: "Pt", Span: graph.SpanOn(1, 6, 8)},
				prop(pt, "px", c.sub, 2), prop(pt, c.other, c.sub, 3),
				{Symbol: loose, Kind: graph.KindType, Name: "Loose", Span: graph.SpanOn(4, 6, 11)},
				prop(loose, "px", "", 5), prop(loose, "py", "", 6),
			}
			if c.used {
				f.Refs = []graph.Ref{{To: pt + "px.", Rel: graph.RelRead, Span: graph.SpanOn(9, 3, 5)}}
			}
			r := Usages(build(t, f), "Loose.px")
			text := r.Text(0)
			if r.Complete != c.complete || strings.Contains(text, "may be a use of it: Pt.px p/all.x:2") == c.complete || strings.Contains(text, "Nothing uses it") != c.complete {
				t.Errorf("complete %v\n%s", r.Complete, text)
			}
		})
	}
}

// An interface written in place is a symbol for its uses, and no declaration an outline or a search
// lists.
func TestInterfaceWrittenInPlaceIsNotListed(t *testing.T) {
	const shut = "lang . . . p/Shut()."
	f := frag("p/s.x", graph.Exact, "code")
	add := func(id, parent, name, sub string, kind graph.DeclKind, line int) {
		f.Decls = append(f.Decls, graph.Decl{Symbol: id, Parent: parent, Name: name, Subkind: sub, Kind: kind, Span: graph.SpanOn(line, 3, 3+len(name))})
	}
	add(shut, "", "Shut", "", graph.KindFunction, 1)
	add(shut+"interface#", shut, "interface", literalInterface, graph.KindInterface, 2)
	add(shut+"interface#Close().", shut+"interface#", "Close", packageMember, graph.KindMethod, 3)
	add(shut+"closer#", shut, "closer", "interface", graph.KindInterface, 4)
	add(shut+"closer#Close().", shut+"closer#", "Close", packageMember, graph.KindMethod, 5)
	g := build(t, f)
	if r := FileOutline(g, "p/s.x"); len(r.Rows) != 1 || r.Rows[0].Node.ID != shut {
		t.Errorf("outline %+v", r.Rows)
	}
	if r := Find(g, "interface"); len(r.Decls) != 0 {
		t.Errorf("found %+v", r.Decls)
	}
	if r := Usages(g, shut+"interface#Close()."); len(r.Targets) != 1 {
		t.Errorf("targets %+v", r.Targets)
	}
}

// The interfaces of a package read apart, whose extractor may not have told who satisfies them: a
// method used through one doubts the answer about one of a type with every method it asks for, an
// embedded type's among them.
func TestUsagesThroughAnotherPackagesInterface(t *testing.T) {
	const box, base, closer = "lang mod lib . l/Box#", "lang mod lib . l/base#", "lang mod app . a/closer#"
	for _, c := range []struct {
		name, asks string // the interface's other method
		related    bool
		complete   bool
	}{
		{"every method", "Sync", false, false},
		{"one it lacks", "Flush", false, true},
		{"told", "Sync", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, a := frag("l/l.x", graph.Exact, "code"), frag("a/a.x", graph.Exact, "code")
			f.Decls = []graph.Decl{
				{Symbol: box, Kind: graph.KindType, Name: "Box", Span: graph.SpanOn(1, 6, 9)},
				{Symbol: box + "Close().", Kind: graph.KindMethod, Name: "Close", Parent: box, Span: graph.SpanOn(2, 3, 8)},
				{Symbol: base, Kind: graph.KindType, Name: "base", Span: graph.SpanOn(3, 6, 10)},
				{Symbol: base + "Sync().", Kind: graph.KindMethod, Name: "Sync", Parent: base, Span: graph.SpanOn(4, 3, 7)},
			}
			f.Refs = []graph.Ref{{From: box, To: base, Rel: "embeds", Span: graph.SpanOn(1, 15, 19)}}
			a.Decls = []graph.Decl{
				{Symbol: closer, Kind: graph.KindInterface, Name: "closer", Span: graph.SpanOn(1, 6, 12)},
				{Symbol: closer + "Close().", Kind: graph.KindMethod, Subkind: packageMember, Name: "Close", Parent: closer, Span: graph.SpanOn(2, 3, 8)},
				{Symbol: closer + c.asks + "().", Kind: graph.KindMethod, Subkind: packageMember, Name: c.asks, Parent: closer, Span: graph.SpanOn(3, 3, 8)},
			}
			a.Refs = []graph.Ref{{To: closer + "Close().", Rel: graph.RelCall, Span: graph.SpanOn(9, 3, 8)}}
			if c.related {
				a.Refs = append(a.Refs, graph.Ref{From: box + "Close().", To: closer + "Close().", Rel: graph.RelOverrides, Span: graph.SpanOn(1, 6, 12)})
			}
			r := Usages(build(t, f, a), "Box.Close")
			text := r.Text(0)
			if r.Complete != c.complete || strings.Contains(text, "may be a use of it: closer.Close() a/a.x:2") == c.complete {
				t.Errorf("complete %v\n%s", r.Complete, text)
			}
		})
	}
}
