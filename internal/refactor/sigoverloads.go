package refactor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// What a change of parameters needs where a language tells functions apart by their parameters
// (overloads): a symbol's id that names its parameter types changes with them, so the proof finds
// each function again at its declaration; the other declarations of its name in its type keep
// their uses (no call moved to or from them); a documentation link that names its parameter types
// is rewritten with them; and a use whose context fixes the parameters (a method reference) stops
// a change that moves them.

// overloads is the other declarations of n's name, of its kind, in the type n is declared in.
func overloads(g *graph.Graph, n graph.Node) []graph.Node {
	if n.Parent == "" {
		return nil
	}
	var out []graph.Node
	for _, m := range g.Members(n.Parent) {
		if m.ID != n.ID && m.Name == n.Name && m.Kind == n.Kind && m.Declared() {
			out = append(out, m)
		}
	}
	return out
}

// boundUses is, by file, how many uses of n the compiler bound, its declarations and overrides
// left out.
func boundUses(g *graph.Graph, n graph.Node) map[string]int {
	out := map[string]int{}
	ds := declSpans(g, n)
	for _, oc := range g.Occurrences(n.ID) {
		if oc.Grade != graph.Bound || oc.File == "" || !oc.Span.Start.Known() || oc.Rel == graph.RelOverrides || atUser(g, oc) || slices.ContainsFunc(ds, func(d graph.Edge) bool { return d.File == oc.File && d.Span == oc.Span }) {
			continue
		}
		out[oc.File]++
	}
	return out
}

// after is the family member n in the graph g after the change: n itself where its id stands,
// else the declaration of its name and kind in its type, in its file, that the graph before held
// no declaration of (its id now names the new parameters); where several are, the one at n's line
// as the edits above it moved it.
func (p *sigPlan) after(g *graph.Graph, n graph.Node) (graph.Node, bool) {
	if _, _, local := graph.ParseLocalNodeID(n.ID); local {
		// A local's id is its number in the file, which a parameter added above it moves on: the
		// one of its name and kind at its place among them.
		was, now := localsNamed(p.g, n), localsNamed(g, n)
		i := slices.IndexFunc(was, func(m graph.Node) bool { return m.ID == n.ID })
		if i < 0 || len(was) != len(now) {
			return graph.Node{}, false
		}
		return now[i], true
	}
	if now, ok := g.Node(n.ID); ok && now.Declared() {
		return now, true
	}
	var cands []graph.Node
	for _, m := range g.FileDecls(n.File) {
		if m.Name != n.Name || m.Kind != n.Kind || m.Parent != n.Parent {
			continue
		}
		if was, ok := p.g.Node(m.ID); ok && was.Declared() {
			continue // another declaration the change leaves
		}
		cands = append(cands, m)
	}
	if len(cands) == 1 {
		return cands[0], true
	}
	line := n.Span.Start.Line
	for _, e := range p.edits[n.File] {
		if e.Span.End.Line < n.Span.Start.Line || e.Span.End.Line == n.Span.Start.Line && e.Span.End.Col <= n.Span.Start.Col {
			line += strings.Count(e.New, "\n") - strings.Count(e.Old, "\n")
		}
	}
	for _, m := range cands {
		if m.Span.Start.Line == line {
			return m, true
		}
	}
	return graph.Node{}, false
}

// localsNamed are the locals of n's file with its name and kind, by place.
func localsNamed(g *graph.Graph, n graph.Node) []graph.Node {
	out := slices.DeleteFunc(g.FileDecls(n.File), func(m graph.Node) bool {
		_, _, local := graph.ParseLocalNodeID(m.ID)
		return !local || m.Name != n.Name || m.Kind != n.Kind
	})
	slices.SortFunc(out, func(a, b graph.Node) int {
		return cmp.Or(a.Span.Start.Line-b.Span.Start.Line, a.Span.Start.Col-b.Span.Start.Col)
	})
	return out
}

// memberLabel names a member of a family: by its place, where it is a local with no address.
func (p *sigPlan) memberLabel(n graph.Node) string {
	if _, _, local := graph.ParseLocalNodeID(n.ID); local {
		return fmt.Sprintf("%s at %s:%d", n.Name, n.File, n.Span.Start.Line)
	}
	return label(n.ID)
}

// keepsPlaces reports whether the new list keeps every old parameter at its place and adds none:
// it retypes or renames only, what a use whose context fixes the parameters may still compile
// with.
func (t *sigTarget) keepsPlaces() bool {
	if len(t.items) != len(t.old.Items) {
		return false
	}
	for i, it := range t.items {
		if it.from != i || it.reshape || it.hasArg && !it.declared || it.variadic != t.old.Items[i].Variadic {
			return false
		}
	}
	return true
}

// docTypes is the new list as the documentation link c (its types' texts read by text) names it:
// a kept parameter as the link names it, a declared one by its type as the language's links write
// it. nil when a type is not known.
func (p *sigPlan) docTypes(t *sigTarget, c syntactic.Call, text func(syntactic.Range) string, path string) []string {
	out := []string{}
	for _, it := range t.items {
		if it.from >= 0 && (it.decl == "" || it.declared) {
			if len(c.Args) == len(t.old.Items) {
				out = append(out, text(c.Args[it.from].Range))
				continue
			}
			dt := syntactic.DocType(path, t.o.types[it.from], t.old.Items[it.from].Variadic)
			if dt == "" {
				return nil
			}
			out = append(out, dt)
			continue
		}
		dt := syntactic.DocType(path, it.d.Type, it.d.Variadic)
		if dt == "" {
			return nil
		}
		out = append(out, dt)
	}
	return out
}

// fixedRefusal refuses a change that moves the parameters of a function some use fixes them of
// (a method reference: its functional interface), with where, and the call that lists every use.
func (p *sigPlan) fixedRefusal() error {
	fs := newFiles(p.root)
	var lines []string
	for _, s := range firstNSites(p.fixed, 6) {
		l, _ := fs.line(s.path, s.line)
		lines = append(lines, fmt.Sprintf("  %s:%d  %s", s.path, s.line, strings.TrimSpace(clip(strings.TrimSpace(l), 100))))
	}
	if len(p.fixed) > 6 {
		lines = append(lines, fmt.Sprintf("  … and %d more", len(p.fixed)-6))
	}
	return refuse("Nothing was edited: %d use%s of %s cannot follow a change of its parameters: %s. Only a change that keeps each parameter in its place (a new type or name) can keep %s; write %s as a call (a lambda that calls %s), then ask again.\n%s\nTry: %s",
		len(p.fixed), plural(len(p.fixed)), p.address, p.fixed[0].why,
		map[bool]string{true: "it", false: "them"}[len(p.fixed) == 1], map[bool]string{true: "it", false: "each"}[len(p.fixed) == 1], p.address,
		strings.Join(lines, "\n"), p.form.Usages(p.targets[0].address))
}

func firstNSites(s []sigSite, n int) []sigSite {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// unnamedLines is what a refused change adds where a declaration it changed may be implemented
// without being named (a lambda of an interface's one abstract method): those keep the old
// parameters, and the call that lists the uses of its type, where they are.
func (p *sigPlan) unnamedLines() string {
	if len(p.unnamed) == 0 {
		return ""
	}
	u := p.unnamed[0]
	owner := ""
	for _, f := range p.family {
		if f.File == u.path && f.Span.Start.Line == u.line {
			if o, found := p.g.Node(f.Parent); found {
				owner, _ = shortAddress(p.g, o)
			}
		}
	}
	out := fmt.Sprintf("\nMaybe why: %s:%d: %s; those keep the old parameters, and no fact names them. Change each by hand, or give it a method that takes the new ones.", u.path, u.line, u.why)
	if owner != "" {
		out += "\nTry: " + p.form.Usages(owner)
	}
	return out
}
