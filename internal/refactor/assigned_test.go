package refactor

import (
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// assignedRules are lang's rules with the parameters and locals assigned to a field going with it.
var assignedRules = map[string]*protocol.RefactorRules{"lang": {
	Schemes:    []string{"lang"},
	Identifier: `[A-Za-z_][A-Za-z0-9_]*`,
	Companions: []protocol.RefactorCompanion{
		{Of: "field", Kind: "method", Name: "get{Name}"},
		{Of: "field", Kind: "method", Name: "set{Name}"},
		{Of: "field", Kind: "parameter", Name: "{name}", Assigned: `\s*=\s*`},
		{Of: "field", Kind: "variable", Name: "{name}", Assigned: `\s*=\s*`},
	},
}}

const acctSrc = `package p
class Acct {
  String owner;
  Acct(String owner, long limit) { this.owner = owner; }
  void setOwner(String owner) { this.owner = owner; }
  boolean ownedBy(String owner) { return this.owner.equals(owner); }
  void trim(String owner) { this.owner = owner.trim(); }
  void move(String owner) { String holder = ""; this.owner = owner; }
  void reset() { String owner = "x"; this.owner = owner; }
}
`

// acct is one exact file: a field written from same-named parameters and a local, whole or not,
// in methods whose scope is free of the new name or not.
func acct(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Acct.x", acctSrc, graph.Exact)
	const ty = "lang . . . p/Acct#"
	field := ty + "owner."
	line := func(n int) graph.Span {
		l := strings.Split(acctSrc, "\n")[n-1]
		return graph.SpanOn(n, 1, len(l)+1)
	}
	f.Decls = []graph.Decl{
		{Symbol: ty, Kind: graph.KindType, Name: "Acct", Span: span(acctSrc, 2, "Acct", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 10, Col: 2}}},
		{Symbol: field, Kind: graph.KindField, Name: "owner", Parent: ty, Span: span(acctSrc, 3, "owner", 0), Extent: line(3)},
	}
	methods := []struct {
		line int
		sym  string
		name string
		kind graph.DeclKind
	}{
		{4, ty + "`<init>`(String).", "Acct", graph.KindConstructor},
		{5, ty + "setOwner(String).", "setOwner", graph.KindMethod},
		{6, ty + "ownedBy(String).", "ownedBy", graph.KindMethod},
		{7, ty + "trim(String).", "trim", graph.KindMethod},
		{8, ty + "move(String).", "move", graph.KindMethod},
		{9, ty + "reset().", "reset", graph.KindMethod},
	}
	local := 0
	decl := func(from string, ln int, name string, kind graph.DeclKind, nth int) string {
		local++
		s := fmt.Sprintf("local %d", local)
		f.Decls = append(f.Decls, graph.Decl{Symbol: s, Kind: kind, Name: name, Parent: from, Span: span(acctSrc, ln, name, nth), Extent: span(acctSrc, ln, name, nth)})
		return s
	}
	for _, m := range methods {
		f.Decls = append(f.Decls, graph.Decl{Symbol: m.sym, Kind: m.kind, Name: m.name, Parent: ty, Span: span(acctSrc, m.line, m.name, 0), Extent: line(m.line)})
		var own string
		if m.line != 9 {
			own = decl(m.sym, m.line, "owner", graph.KindParameter, 0)
		}
		switch m.line {
		case 4, 5, 8:
			if m.line == 8 {
				decl(m.sym, m.line, "holder", graph.KindVariable, 0)
			}
			f.Refs = append(f.Refs, graph.Ref{From: m.sym, To: field, Rel: graph.RelWrite, Span: span(acctSrc, m.line, "owner", 1)},
				graph.Ref{From: m.sym, To: own, Rel: graph.RelRead, Span: span(acctSrc, m.line, "owner", 2)})
		case 6:
			f.Refs = append(f.Refs, graph.Ref{From: m.sym, To: field, Rel: graph.RelRead, Span: span(acctSrc, m.line, "owner", 1)},
				graph.Ref{From: m.sym, To: own, Rel: graph.RelRead, Span: span(acctSrc, m.line, "owner", 2)})
		case 7:
			f.Refs = append(f.Refs, graph.Ref{From: m.sym, To: field, Rel: graph.RelWrite, Span: span(acctSrc, m.line, "owner", 1)},
				graph.Ref{From: m.sym, To: own, Rel: graph.RelRead, Span: span(acctSrc, m.line, "owner", 2)})
		case 9:
			own = decl(m.sym, m.line, "owner", graph.KindVariable, 0)
			f.Refs = append(f.Refs, graph.Ref{From: m.sym, To: field, Rel: graph.RelWrite, Span: span(acctSrc, m.line, "owner", 1)},
				graph.Ref{From: m.sym, To: own, Rel: graph.RelRead, Span: span(acctSrc, m.line, "owner", 2)})
		}
	}
	return tr, tr.graph()
}

// TestPlanFieldTakesAssignedLocals: a field's rename takes the parameters and locals of its name
// whose whole value is assigned to it (a constructor's, a setter's, a local's), and names those
// it leaves: one only read beside it, one whose value is not whole (owner.trim()), one whose scope
// declares the new name already.
func TestPlanFieldTakesAssignedLocals(t *testing.T) {
	tests := []struct {
		name   string
		rules  map[string]*protocol.RefactorRules
		taken  []string
		left   []string
		edits  int
		answer []string
	}{
		{name: "with the rule", rules: assignedRules,
			taken: []string{"owner>holder parameter Acct(String) assigned to it", "owner>holder parameter Acct.setOwner(String) assigned to it", "owner>holder variable Acct.reset() assigned to it"},
			left: []string{"owner in Acct.ownedBy(String) (not assigned to the field)", "owner in Acct.trim(String) (not assigned to the field)",
				"owner in Acct.move(String) (holder is declared there already)"},
			// the field, its 6 uses, the setter, and 3 locals with a use each
			edits: 1 + 6 + 1 + 3*2,
			answer: []string{"With it: Acct.setOwner(String) → setHolder (accessor), " +
				"owner → holder (parameters of Acct(String) and Acct.setOwner(String), assigned to it), owner → holder (local of Acct.reset(), assigned to it).",
				"Left as they are: owner in Acct.ownedBy(String) (not assigned to the field), owner in Acct.trim(String) (not assigned to the field), " +
					"owner in Acct.move(String) (holder is declared there already)."}},
		{name: "without it", rules: langRules, edits: 1 + 6 + 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := acct(t)
			p, err := planRename(g, tr.root, tc.rules, nil, "Acct.owner", "holder", noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			var taken, left []string
			for _, r := range p.Renames {
				if r.In != "" {
					taken = append(taken, r.Name+">"+r.To+" "+string(r.Kind)+" "+r.In+" "+r.Why)
				}
			}
			for _, l := range p.Left {
				left = append(left, l.Name+" in "+l.In+" ("+l.Why+")")
			}
			if !slices.Equal(taken, tc.taken) {
				t.Errorf("taken %q, want %q", taken, tc.taken)
			}
			if !slices.Equal(left, tc.left) {
				t.Errorf("left %q, want %q", left, tc.left)
			}
			if n := len(p.Edits["p/Acct.x"]); n != tc.edits {
				t.Errorf("edits: %d, want %d:\n%s", n, tc.edits, strings.Join(editLines(p), "\n"))
			}
			lines := strings.Join(p.summaryLines(nil), "\n")
			for _, a := range tc.answer {
				if !strings.Contains(lines, a) {
					t.Errorf("answer lacks %q:\n%s", a, lines)
				}
			}
		})
	}
}

const tagSrc = `package p
record Tag(String label) {
  Tag { label = label.trim(); }
}
`

// TestPlanFieldTakesTheLocalItsNameDeclares: a record's compact constructor's parameter is
// declared by the component's own name; the rename edits that name, so the parameter's uses go
// with it, though it is not assigned to the field.
func TestPlanFieldTakesTheLocalItsNameDeclares(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Tag.x", tagSrc, graph.Exact)
	const ty, ctor = "lang . . . p/Tag#", "lang . . . p/Tag#`<init>`(String)."
	f.Decls = []graph.Decl{
		{Symbol: ty, Subkind: "record", Kind: graph.KindType, Name: "Tag", Span: span(tagSrc, 2, "Tag", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 4, Col: 2}}},
		{Symbol: ty + "label.", Kind: graph.KindField, Name: "label", Parent: ty, Span: span(tagSrc, 2, "label", 0)},
		{Symbol: ctor, Kind: graph.KindConstructor, Name: "Tag", Parent: ty, Span: span(tagSrc, 3, "Tag", 0), Extent: graph.SpanOn(3, 3, 32)},
		{Symbol: "local 1", Kind: graph.KindParameter, Name: "label", Parent: ctor, Span: span(tagSrc, 2, "label", 0)},
	}
	f.Refs = []graph.Ref{
		{From: ctor, To: "local 1", Rel: graph.RelWrite, Span: span(tagSrc, 3, "label", 0)},
		{From: ctor, To: "local 1", Rel: graph.RelRead, Span: span(tagSrc, 3, "label", 1)},
	}
	p, err := planRename(tr.graph(), tr.root, assignedRules, nil, "Tag.label", "name", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"p/Tag.x:2:19-24 label>name", "p/Tag.x:3:17-22 label>name", "p/Tag.x:3:9-14 label>name"}; !slices.Equal(editLines(p), want) {
		t.Errorf("edits %q, want %q", editLines(p), want)
	}
	if lines := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(lines, "label → name (parameter of Tag(String), declared by it)") || len(p.Left) > 0 {
		t.Errorf("answer:\n%s", lines)
	}
}

const stmtSrc = `package p
class Stmt {
  String render(Acct a) {
    String owner = a.owner;
    String other = a.owner;
    return owner + other;
  }
}
`

// TestPlanFieldNamesNamesakesElsewhere: a local outside the field's type named as the field, on a
// line the rename edits (read from the field), is left as it is and said so: agents grepped for
// the old name after the rename to find it. One of another name is not named.
func TestPlanFieldNamesNamesakesElsewhere(t *testing.T) {
	tr, _ := acct(t)
	const field = "lang . . . p/Acct#owner."
	s := tr.file("p/Stmt.x", stmtSrc, graph.Exact)
	const st, render = "lang . . . p/Stmt#", "lang . . . p/Stmt#render(Acct)."
	s.Decls = []graph.Decl{
		{Symbol: st, Kind: graph.KindType, Name: "Stmt", Span: span(stmtSrc, 2, "Stmt", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 8, Col: 2}}},
		{Symbol: render, Kind: graph.KindMethod, Name: "render", Parent: st, Span: span(stmtSrc, 3, "render", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 3}, End: graph.Pos{Line: 7, Col: 4}}},
		{Symbol: "local 1", Kind: graph.KindVariable, Name: "owner", Parent: render, Span: span(stmtSrc, 4, "owner", 0)},
		{Symbol: "local 2", Kind: graph.KindVariable, Name: "other", Parent: render, Span: span(stmtSrc, 5, "other", 0)},
	}
	s.Refs = []graph.Ref{
		{From: render, To: field, Rel: graph.RelRead, Span: span(stmtSrc, 4, "owner", 1)},
		{From: render, To: field, Rel: graph.RelRead, Span: span(stmtSrc, 5, "owner", 0)},
	}
	p, err := planRename(tr.graph(), tr.root, assignedRules, nil, "Acct.owner", "holder", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Edits["p/Stmt.x"]); n != 2 {
		t.Fatalf("Stmt's edits: %d, want 2:\n%s", n, strings.Join(editLines(p), "\n"))
	}
	lines := strings.Join(p.summaryLines(nil), "\n")
	if !strings.Contains(lines, ", owner in Stmt.render(Acct) (named like it, outside Acct).") || strings.Contains(lines, "other in") {
		t.Errorf("answer does not name the local left, alone:\n%s", lines)
	}
}
