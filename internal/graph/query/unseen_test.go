package query

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// What an answer over a declaration says of the uses no fact shows: nothing uses A.x here by name,
// and each case adds what may.
func TestUnseenUses(t *testing.T) {
	const a, b, i = "lang . . . o/A#", "lang . . . o/B#", "lang . . . o/I#"
	at := func(line int) graph.Span {
		return graph.Span{Start: graph.Pos{Line: line, Col: 1}, End: graph.Pos{Line: line, Col: 1}}
	}
	may := func(to, how string) graph.Ref {
		return graph.Ref{To: to, Rel: graph.RelMayUse, Span: at(30), Context: how}
	}
	holder := graph.Ref{From: b + "h.", To: a, Rel: graph.RelTypeRef, Span: graph.SpanOn(12, 1, 2)}
	inherits := graph.Ref{From: b, To: a, Rel: graph.RelInherits, Span: graph.SpanOn(11, 1, 2)}
	usedI := graph.Ref{To: i + "x.", Rel: graph.RelRead, Span: graph.SpanOn(31, 1, 2)}
	for _, c := range []struct {
		name string
		kind graph.DeclKind
		refs []graph.Ref
		want string // "" for a complete answer
	}{
		{"nothing", graph.KindField, nil, ""},
		{"a value given as any", graph.KindField, []graph.Ref{may(a, graph.MayReflect)}, "is given where any is taken (o/all.x:30)"},
		{"a method of one given as any", graph.KindMethod, []graph.Ref{may(a, graph.MayReflect)}, ""},
		{"a holder of it given as any", graph.KindField, []graph.Ref{holder, may(b, graph.MayReflect)}, "is given where any is taken"},
		{"a holder of it copied, which keeps it whole", graph.KindField, []graph.Ref{holder, may(b, graph.MayCopy)}, ""},
		{"a type that inherits it copied", graph.KindMethod, []graph.Ref{inherits, may(b, graph.MayCopy)}, "every member of its type is copied"},
		{"read by a key", graph.KindProperty, []graph.Ref{may(a, graph.MayKey)}, "read by a name made at run time"},
		{"its memory read", graph.KindField, []graph.Ref{may(a, graph.MayLayout)}, "the memory of a value of its type"},
		{"a mark on it", graph.KindField, []graph.Ref{may(a+"x.", graph.MayTag)}, "its declaration has a mark"},
		{"a function given to the linker", graph.KindMethod, []graph.Ref{may(a+"x.", graph.MayLink)}, "a directive gives it"},
		{"one a framework uses by its name", graph.KindMethod, []graph.Ref{{To: a + "x.", Rel: graph.RelMayUse, Span: at(2), Context: graph.MayName + "next"}}, "next uses it by its name, from where its file is (o/all.x:2)"},
		{"one a framework uses by its place", graph.KindMethod, []graph.Ref{{To: a + "x.", Rel: graph.RelMayUse, Span: at(2), Context: graph.MayPlace + "next"}}, "next uses it, from where its file is (o/all.x:2)"},
		{"what its type satisfies by it", graph.KindField, []graph.Ref{{From: a + "x.", To: i, Rel: graph.RelSatisfies, Span: at(3)}}, "through it its type satisfies o.I,"},
		{"an interface that asks for more", graph.KindProperty, []graph.Ref{usedI}, ""},
		{"some of an interface's members asked for", graph.KindProperty, []graph.Ref{usedI, may(i, graph.MayPart)}, "another type asks for"},
		{"set in place of a type's own", graph.KindProperty, []graph.Ref{{From: a, To: i + "x.", Rel: graph.RelWrite, Span: graph.SpanOn(2, 1, 2)}}, "it sets I.x, by which its value is read"},
		{"another place that sets a type's own", graph.KindProperty, []graph.Ref{{From: a, To: i + "x.", Rel: graph.RelWrite, Span: graph.SpanOn(3, 1, 2)}}, ""},
		{"a field at the place of a write", graph.KindField, []graph.Ref{{From: a, To: i + "x.", Rel: graph.RelWrite, Span: graph.SpanOn(2, 1, 2)}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := frag("o/all.x", graph.Exact, "code")
			f.Decls = []graph.Decl{
				{Symbol: a, Kind: graph.KindType, Name: "A", Span: graph.SpanOn(1, 1, 2)},
				{Symbol: a + "x.", Parent: a, Kind: c.kind, Name: "x", Span: graph.SpanOn(2, 1, 2)},
				{Symbol: b, Kind: graph.KindType, Name: "B", Span: graph.SpanOn(11, 1, 2)},
				{Symbol: b + "h.", Parent: b, Kind: graph.KindField, Name: "h", Span: graph.SpanOn(12, 1, 2)},
				{Symbol: i, Kind: graph.KindInterface, Name: "I", Span: graph.SpanOn(20, 1, 2)},
				{Symbol: i + "x.", Parent: i, Kind: graph.KindProperty, Subkind: typeMember, Name: "x", Span: graph.SpanOn(21, 1, 2)},
				{Symbol: i + "y.", Parent: i, Kind: graph.KindProperty, Subkind: typeMember, Name: "y", Span: graph.SpanOn(22, 1, 2)},
			}
			f.Refs = c.refs
			r := Usages(build(t, f), "A.x")
			text := r.Text(0)
			if len(r.Sites) != 0 || r.Complete != (c.want == "") || !strings.Contains(text, c.want) || strings.Contains(text, "Nothing uses it.") != r.Complete {
				t.Errorf("complete %v\n%s", r.Complete, text)
			}
			// With a use of its name the answer lists it, whole, and says the rest beside it.
			f.Refs = append(slices.Clone(c.refs), graph.Ref{To: a + "x.", Rel: graph.RelRead, Span: graph.SpanOn(40, 1, 2)})
			if r := Usages(build(t, f), "A.x"); len(r.Sites) != 1 || (len(r.unseen) > 0) != strings.Contains(r.Text(0), "Beside these: ") {
				t.Errorf("with a use: %s", r.Text(0))
			}
		})
	}
}

// A function the runtime calls has no use in the code, and none is missing.
func TestUsagesOfWhatTheRuntimeCalls(t *testing.T) {
	const id = "lang . . . o/main()."
	f := frag("o/all.x", graph.Exact, "code")
	f.Decls = []graph.Decl{{Symbol: id, Kind: graph.KindFunction, Name: "main", Span: graph.SpanOn(1, 1, 5)}}
	f.Refs = []graph.Ref{{To: id, Rel: graph.RelMayUse, Span: graph.SpanOn(1, 1, 1), Context: graph.MayEnter}}
	if r := Usages(build(t, f), "main"); !r.Complete || !strings.Contains(r.Text(0), "No code uses it: the runtime or a test runner calls it.") {
		t.Errorf("complete %v\n%s", r.Complete, r.Text(0))
	}
}

// A member of a type written in a function's body asks for the members its signature lists.
func TestUsagesThroughATypeInABody(t *testing.T) {
	const a = "lang . . . o/A#"
	for sig, complete := range map[string]bool{"{ x }": false, "{ x, y }": true, "{ }": false} {
		f := frag("o/all.x", graph.Exact, "code")
		f.Decls = []graph.Decl{
			{Symbol: a, Kind: graph.KindType, Name: "A", Span: graph.SpanOn(1, 1, 2)},
			{Symbol: a + "x.", Parent: a, Kind: graph.KindProperty, Name: "x", Span: graph.SpanOn(2, 1, 2)},
			{Symbol: "local 1", Kind: graph.KindProperty, Subkind: typeMember, Name: "x", Signature: sig, Span: graph.SpanOn(9, 1, 2)},
		}
		f.Refs = []graph.Ref{{To: "local 1", Rel: graph.RelRead, Span: graph.SpanOn(10, 1, 2)}, {To: a, Rel: graph.RelTypeRef, Span: graph.SpanOn(12, 1, 2)}}
		if r := Usages(build(t, f), "A.x"); r.Complete != complete {
			t.Errorf("%s: complete %v\n%s", sig, r.Complete, r.Text(0))
		}
	}
}

// A package answers to the path an import writes, which its declaration does not hold.
func TestAModuleByItsPath(t *testing.T) {
	const lib, app = "lang gomod ex.com/shop . `ex.com/shop/lib/v2`/", "lang gomod ex.com/shop . `ex.com/shop/app`/"
	f := frag("o/all.x", graph.Exact, "code")
	f.Decls = []graph.Decl{{Symbol: lib, Kind: graph.KindModule, Subkind: "package", Name: "lib", Span: graph.SpanOn(1, 1, 4)},
		{Symbol: app, Kind: graph.KindModule, Subkind: "package", Name: "main", Span: graph.SpanOn(9, 1, 5)}}
	f.Refs = []graph.Ref{{From: app, To: lib, Rel: graph.RelImport, Span: graph.SpanOn(10, 1, 5)}}
	g := build(t, f)
	for q, want := range map[string]string{"ex.com/shop/lib/v2": lib, "ex.com/shop/app": app, "ex.com/shop/lib": "", "shop/app": ""} {
		nodes, _ := Resolve(g, q)
		if got := len(nodes) == 1 && nodes[0].ID == want; got != (want != "") {
			t.Errorf("Resolve(%q) = %v, want %q", q, nodes, want)
		}
	}
	if r := Usages(g, "ex.com/shop/lib/v2"); len(r.Sites) != 1 {
		t.Errorf("usages by the path: %s", r.Text(0))
	}
}
