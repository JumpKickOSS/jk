package refactor

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// spelled is tr with every old in its files, names and ids written now, each span where the edits
// leave it.
func (tr *tree) spelled(t *testing.T, bodies map[string]string, old, now string) *tree {
	out := &tree{t: t, root: t.TempDir()}
	for _, f := range tr.frags {
		p := f.Files[0].Path
		body := bodies[p]
		lines := strings.Split(body, "\n")
		at := func(s graph.Span) graph.Span {
			move := func(c graph.Pos) graph.Pos {
				if c.Known() {
					c.Col += strings.Count(lines[c.Line-1][:min(c.Col-1, len(lines[c.Line-1]))], old) * (len(now) - len(old))
				}
				return c
			}
			return graph.Span{Start: move(s.Start), End: move(s.End)}
		}
		name := func(s string) string { return strings.ReplaceAll(s, old, now) }
		n := out.file(name(p), name(body), f.Tier)
		for _, d := range f.Decls {
			d.Symbol, d.Parent, d.Name, d.Span, d.Extent = name(d.Symbol), name(d.Parent), name(d.Name), at(d.Span), at(d.Extent)
			n.Decls = append(n.Decls, d)
		}
		for _, r := range f.Refs {
			r.From, r.To, r.Span = name(r.From), name(r.To), at(r.Span)
			n.Refs = append(n.Refs, r)
		}
	}
	return out
}

// A type another implements is renamed: an override of its member is that member's before the edits
// as after them, no use of it. A use of the member that the edits lost is still one lost.
func TestRenameImplementedTypeCounts(t *testing.T) {
	bodies := map[string]string{"p/Shape.x": shapeSrc, "p/Sq.x": sqSrc, "p/Use.x": useSrc}
	for _, c := range []struct {
		name string
		lose func(r graph.Ref) bool
		ok   bool
	}{
		{"every use kept", func(graph.Ref) bool { return false }, true},
		{"a call of its member lost", func(r graph.Ref) bool { return r.From == sUseRun && strings.HasSuffix(r.To, "Form#area().") }, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, g := shapes(t)
			p, err := planRename(g, tr.root, langRules, nil, "Shape", "Form", noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			after := tr.spelled(t, bodies, "Shape", "Form")
			for _, f := range after.frags {
				f.Refs = slices.DeleteFunc(f.Refs, c.lose)
			}
			ok, why := p.prove(after.graph(), p.Edits, nil)
			if ok != c.ok || !c.ok && !strings.Contains(why, "area") {
				t.Errorf("proven %v (%s), want %v", ok, why, c.ok)
			}
		})
	}
}
