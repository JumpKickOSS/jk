package refactor

import (
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// A rename in a language whose uses spell the name builds only the members whose files spell
// the old or the new name (or a companion's), plus the declaration's; without the rule, every
// member.
func TestScopeForSpelledNames(t *testing.T) {
	tr, _ := shapes(t)
	// Members beside p: one that spells nothing involved, one that spells a companion, one that
	// spells only the new name, one only the owner's.
	tr.file("q/Other.x", "package q\nclass Other { int n; }\n", graph.Exact)
	tr.file("r/Acc.x", "package r\nclass Acc { int f(p.Sq s) { return s.GETSIDE(); } }\n", graph.Exact)
	tr.file("s/New.x", "package s\nclass New { int edge; }\n", graph.Exact)
	tr.file("t/Lam.x", "package t\nclass Lam { p.Shape s = () -> 1; }\n", graph.Exact)
	g := tr.graph()
	spell := map[string]*protocol.RefactorRules{"lang": func() *protocol.RefactorRules {
		r := *langRules["lang"]
		r.UsesSpellName = true
		return &r
	}()}
	ms := []graphsvc.Member{{Dir: "p"}, {Dir: "q"}, {Dir: "r"}, {Dir: "s"}, {Dir: "t"}}
	v := graphsvc.View{Graph: g, Root: tr.root, Members: ms, Refactor: spell}

	sc := scopeFor(v, "Sq.side", "edge")
	if want := []string{"p", "r", "s"}; !slices.Equal(sc.members, want) {
		t.Errorf("rename Sq.side to edge: members %v, want %v (names %v)", sc.members, want, sc.names)
	}
	if !slices.Contains(sc.names, "getEdge") || !slices.Contains(sc.names, "setSide") {
		t.Errorf("names %v: want the companions of both names", sc.names)
	}
	// Without the rule, and for an unknown address: every member (nil).
	v.Refactor = langRules
	if sc := scopeFor(v, "Sq.side", "edge"); sc.members != nil {
		t.Errorf("without usesSpellName: %v, want every member", sc.members)
	}
	v.Refactor = spell
	if sc := scopeFor(v, "Nope.x", "y"); sc.members != nil {
		t.Errorf("unknown address: %v", sc.members)
	}
	// Every member spells it: every member (nil), not a list of all.
	if sc := scopeFor(graphsvc.View{Graph: g, Root: tr.root, Members: ms[:1], Refactor: spell}, "Sq.side", "edge"); sc.members != nil {
		t.Errorf("one member: %v, want nil", sc.members)
	}
	if got := (buildScope{members: []string{"p", "r"}, names: []string{"side", "edge"}}).describe(); got != " (of the 2 members whose files spell `side` or `edge`)" {
		t.Errorf("describe: %q", got)
	}
	// A member that uses what the renamed type holds is built too.
	in := buildScope{members: []string{"p", "r"}, names: []string{"side"}}
	if got := in.with([]string{"r"}, 4); got.describe() != in.describe() {
		t.Errorf("with one it has: %q", got.describe())
	}
	if got := in.with([]string{"q"}, 4); !slices.Equal(got.members, []string{"p", "q", "r"}) || got.describe() != " (of the 3 members whose files spell `side` or use what it holds)" {
		t.Errorf("with another: %v %q", got.members, got.describe())
	}
	if got := in.with([]string{"q"}, 3); got.members != nil {
		t.Errorf("with every member: %v, want nil", got.members)
	}
	if got := (buildScope{}).with([]string{"q"}, 9); got.members != nil {
		t.Errorf("every member and one: %v, want nil", got.members)
	}
}
