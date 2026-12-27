package query

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// Which members of the same name a value passed as Options may hold with nothing that says so, and
// that no usages answer over one calls itself complete.
func TestAlike(t *testing.T) {
	const opts, strict = "lang . . . o/Options#", "lang . . . o/Options#strict."
	prop := func(id, parent, name, subkind, sig string, line int) graph.Decl {
		return graph.Decl{Symbol: id, Kind: graph.KindProperty, Subkind: subkind, Name: name, Parent: parent, Signature: sig, Span: graph.SpanOn(line, 3, 3+len(name))}
	}
	literal := func(subkind, sig string) []graph.Decl {
		return []graph.Decl{prop("local 1", "", "strict", subkind, sig, 20)}
	}
	other := func(member, kind string, more ...graph.Decl) []graph.Decl {
		return append([]graph.Decl{{Symbol: "lang . . . o/Other#", Kind: graph.KindType, Name: "Other", Span: graph.SpanOn(10, 1, 6)},
			prop("lang . . . o/Other#"+member+".", "lang . . . o/Other#", member, kind, "", 11)}, more...)
	}
	level := prop("lang . . . o/Other#level.", "lang . . . o/Other#", "level", "", "", 12)
	for _, c := range []struct {
		name     string
		optional bool
		more     []graph.Decl
		want     []string
	}{
		{"nothing of the name", true, nil, nil},
		{"a literal with the required members", true, literal(literalMember, "{ level, strict }"), []string{"local 1"}},
		{"a literal without one", true, literal(literalMember, "{ strict }"), nil},
		{"a literal that spreads another value", true, literal(openLiteral, "{ strict }"), []string{"local 1"}},
		{"a literal where the member is required", false, literal(literalMember, "{ level, strict }"), []string{"local 1"}},
		{"a literal a type names", true, literal("", "{ level, strict }"), nil},
		{"another type with the required members", true, other("strict", "", level), []string{"lang . . . o/Other#strict."}},
		{"another type without one", true, other("strict", ""), nil},
		{"another type, which the checker refuses once the required member is gone", false, other("strict", "", level), nil},
		{"another name", true, other("lax", "", level), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := frag("o/all.x", graph.Exact, "code")
			kind := ""
			if c.optional {
				kind = "optional-property"
			}
			f.Decls = append([]graph.Decl{
				{Symbol: opts, Kind: graph.KindType, Name: "Options", Span: graph.SpanOn(1, 1, 8)},
				prop("lang . . . o/Options#level.", opts, "level", "", "", 2),
				prop(strict, opts, "strict", kind, "", 3),
			}, c.more...)
			f.Refs = []graph.Ref{{To: strict, Rel: graph.RelRead, Span: graph.SpanOn(30, 1, 7)}}
			g := build(t, f)
			n, ok := g.Node(strict)
			if !ok {
				t.Fatal("no Options.strict")
			}
			var got []string
			for _, a := range Alike(g, n) {
				id := a.ID
				if strings.HasPrefix(id, "local 1") {
					id = "local 1"
				}
				got = append(got, id)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("alike %q, want %q", got, c.want)
			}
			r := Usages(g, "Options.strict")
			if r.Complete != (len(c.want) == 0) {
				t.Errorf("complete %v\n%s", r.Complete, r.Text(0))
			}
			if len(c.want) > 0 && !strings.Contains(r.Text(0), "1 member of the same name on a value that may be passed as its type, which no check binds to it: o/all.x:") {
				t.Errorf("the answer does not list it:\n%s", r.Text(0))
			}
		})
	}
}
