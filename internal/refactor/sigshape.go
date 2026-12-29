package refactor

import (
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// What implements a function with no override to say so, in a language whose types match by their
// members: a member of an object written for the type (the compiler's facts have it as a write of
// the type's own member, at the name the object spells) is changed as an override is; what only
// has the members the type asks for (a class that names no interface, an object kept in a variable
// first) may be passed as one with nothing to say it is, and is named for a look.

// memberAt is the declaration in file p that the write at sp names again: an object's own member. A
// name between quotes is written inside them.
func memberAt(g *graph.Graph, p string, sp graph.Span) (graph.Node, bool) {
	for _, n := range g.FileDecls(p) {
		if n.Span == sp || n.Span.Start.Line == sp.Start.Line && n.Span.End.Line == sp.End.Line &&
			n.Span.Start.Col == sp.Start.Col-1 && n.Span.End.Col == sp.End.Col+1 {
			return n, true
		}
	}
	return graph.Node{}, false
}

// writes are the uses of the declaration id that set it in an object, as the compiler bound them.
func writes(g *graph.Graph, id string) []graph.Edge {
	return slices.DeleteFunc(g.Occurrences(id), func(e graph.Edge) bool {
		return e.Rel != graph.RelWrite || e.Grade != graph.Bound || e.File == "" || !e.Span.Start.Known() || !exactFile(g, e.File)
	})
}

// setBy are the declarations that n, a member an object spells, sets by its name: those of the
// types the object is written for.
func setBy(g *graph.Graph, n graph.Node) []string {
	var out []string
	for _, e := range g.FileEdges(n.File) {
		if e.Rel != graph.RelWrite || e.Grade != graph.Bound || e.To == n.ID || slices.Contains(out, e.To) || e.Span.Start.Line != n.Span.Start.Line {
			continue
		}
		if m, ok := memberAt(g, n.File, e.Span); ok && m.ID == n.ID {
			out = append(out, e.To)
		}
	}
	return out
}

// implementations adds to t's family the members of objects written for n's type, and where n is
// one itself, the members it sets. outside are declarations outside the workspace that n sets.
// One whose function jk cannot edit there (a name, a call that makes it, an accessor), or that a
// type outside the workspace fixes, is no member of the family: its write is left for the plan to
// name (t.foreign says why for the latter).
func (t *sigTarget) implementations(g *graph.Graph, pc *planCache, n graph.Node, seen map[string]bool) (outside []string) {
	add := func(m graph.Node, literal bool) {
		if !seen[m.ID] {
			seen[m.ID] = true
			t.family = append(t.family, m)
			if literal {
				t.object(m.ID)
			}
		}
	}
	for _, to := range setBy(g, n) {
		t.object(n.ID)
		if m, ok := g.Node(to); ok && m.Declared() {
			add(m, false)
		} else if !slices.Contains(outside, to) {
			outside = append(outside, to)
		}
	}
	for _, e := range writes(g, n.ID) {
		m, ok := memberAt(g, e.File, e.Span)
		if !ok || seen[m.ID] || !pc.declaresList(e.File, m.Span) {
			continue
		}
		var theirs []string
		for _, to := range setBy(g, m) {
			if o, ok := g.Node(to); !ok || !o.Declared() {
				theirs = append(theirs, to)
			}
		}
		if len(theirs) > 0 {
			if t.foreign == nil {
				t.foreign = map[graph.Span]string{}
			}
			t.foreign[e.Span] = fmt.Sprintf("written for %s too, outside the workspace", query.OutsideLabels(theirs))
			continue
		}
		add(m, true)
	}
	return outside
}

func (t *sigTarget) object(id string) {
	if t.objects == nil {
		t.objects = map[string]bool{}
	}
	t.objects[id] = true
}

// declaresList reports whether a function with a parameter list jk edits is declared at sp in path.
func (pc *planCache) declaresList(path string, sp graph.Span) bool {
	src, err := pc.src(path)
	if err != nil {
		return false
	}
	off, ok := offsetOf(src, lineStarts(src), sp.Start)
	if !ok {
		return false
	}
	lists, _, err := pc.signatureSyntax(path, src, []int{off}, nil)
	return err == nil && len(lists) == 1 && lists[0].Found
}

// ownMember reports whether the use e is the name of a member of t's family that an object spells.
func (t *sigTarget) ownMember(g *graph.Graph, e graph.Edge) bool {
	if e.Rel != graph.RelWrite || len(t.objects) == 0 {
		return false
	}
	m, ok := memberAt(g, e.File, e.Span)
	return ok && t.objects[m.ID]
}

// keepsOld reports whether every old parameter keeps its place, so that what still takes the old
// ones is right: new ones may follow them.
func (t *sigTarget) keepsOld() bool {
	if len(t.items) < len(t.old.Items) {
		return false
	}
	for i, old := range t.old.Items {
		if it := t.items[i]; it.from != i || it.reshape || it.variadic != old.Variadic {
			return false
		}
	}
	return true
}

// alikes names what may be passed as the type of a member of the family, or take a value of its type,
// by the members alone ([query.Stands]), where an old parameter changes its place: nothing says
// whether it is, and a value of it would take the arguments in their new places as the old ones.
func (p *sigPlan) alikes(g *graph.Graph, pc *planCache) {
	for _, t := range p.targets {
		if t.keepsOld() {
			continue
		}
		seen := map[string]bool{}
		for _, n := range t.family {
			seen[n.ID] = true
		}
		for _, n := range t.family {
			for _, m := range query.Stands(g, n) {
				if seen[m.ID] {
					continue
				}
				seen[m.ID] = true
				if !p.fits(pc, t, m) {
					continue
				}
				owner := "the type"
				if o, ok := g.Node(n.Parent); ok {
					owner = o.Label()
				}
				p.notDone = append(p.notDone, sigSite{path: m.File, line: m.Span.Start.Line,
					why: fmt.Sprintf("may be passed as %s, or take one, by its members, and nothing says so", owner)})
			}
		}
	}
}

// fits reports whether the function at m may stand for t's by its parameters as written: it asks for
// no more than t's gives, and none of a plain type that t's is not of. One that is not read is
// taken to.
func (p *sigPlan) fits(pc *planCache, t *sigTarget, m graph.Node) bool {
	src, err := pc.src(m.File)
	if err != nil {
		return true
	}
	off, ok := offsetOf(src, lineStarts(src), m.Span.Start)
	if !ok {
		return true
	}
	lists, _, err := pc.signatureSyntax(m.File, src, []int{off}, nil)
	if err != nil || len(lists) != 1 || !lists[0].Found || len(t.old.Items) > 0 && t.old.Items[len(t.old.Items)-1].Variadic {
		return true
	}
	plain := func(s string) bool { return s == "string" || s == "number" || s == "boolean" }
	for i, it := range lists[0].Items {
		if i >= len(t.old.Items) {
			if !it.Optional && !it.Variadic {
				return false
			}
			continue
		}
		if a, b := string(src[it.Type.Start:it.Type.End]), t.o.types[i]; a != b && plain(a) && plain(b) {
			return false
		}
	}
	return true
}

// looseUses names the calls by name on a value whose type is not known ([graph.Graph.Unlisted]),
// which may be of the family's functions.
func (p *sigPlan) looseUses(g *graph.Graph) {
	for _, t := range p.targets {
		if t.keepsPlaces() {
			continue
		}
		seen := map[string]bool{}
		first, more := len(p.notDone), 0
		for _, n := range t.family {
			for _, e := range g.Unlisted(n) {
				at := fmt.Sprintf("%s:%d", e.File, e.Span.Start.Line)
				if seen[at] {
					continue
				}
				seen[at] = true
				if len(p.notDone)-first == looseShown {
					more++
					continue
				}
				why := "called by name on a value whose type is not known"
				switch {
				case e.Context == graph.UseBuilt:
					why = "used through a declaration a build wrote, for which source it was made from is not known"
				case e.StartsOnly():
					why = "used by a name made at run time"
				}
				p.notDone = append(p.notDone, sigSite{path: e.File, line: e.Span.Start.Line, why: why})
			}
		}
		if more > 0 {
			p.notDone[len(p.notDone)-1].why += fmt.Sprintf(" (%d more like it)", more)
		}
	}
}

// looseShown is the most uses looseUses names.
const looseShown = 20

// shorter is the new list of an implementation that declares fewer parameters than the function: the
// ones it declares, each at its new place, those before them it did not declare written under the
// function's name for them ("_subject"), and those after them left out as before.
func (p *sigPlan) shorter(t *sigTarget, l syntactic.ParamList, text func(syntactic.Param) string, raw func(syntactic.Range) string, d sigDecl) []string {
	last := -1
	for j, it := range t.items {
		if it.from >= 0 && it.from < len(l.Items) {
			last = j
		}
	}
	var texts []string
	for _, it := range t.items[:last+1] {
		switch {
		case it.from >= len(l.Items):
			name := p.unusedName(t, it.from, l, d)
			decl := name
			if typ := t.o.types[it.from]; typ != "" && !d.untyped(l) {
				decl = name + ": " + typ
			}
			texts = append(texts, decl)
		case it.from >= 0:
			texts = append(texts, p.declaredText(it, l, text, raw, d))
		default:
			texts = append(texts, d.spell(l, it))
		}
	}
	return texts
}

// declaredText is a kept parameter of a shorter list: as written there, or declared anew under the
// name it has there.
func (p *sigPlan) declaredText(it sigItem, l syntactic.ParamList, text func(syntactic.Param) string, raw func(syntactic.Range) string, d sigDecl) string {
	k := l.Items[it.from]
	if it.decl == "" || it.declared || d.untyped(l) || k.Name == "" {
		return text(k)
	}
	return renameFirst(it.decl, it.d.Name, k.Name)
}

// unusedName is a name for t's i-th old parameter in a function that did not declare it, free there.
func (p *sigPlan) unusedName(t *sigTarget, i int, l syntactic.ParamList, d sigDecl) string {
	name := t.names[i]
	if name == "" {
		name = fmt.Sprintf("arg%d", i+1)
	}
	name = "_" + strings.TrimLeft(name, "_")
	for {
		_, used, _ := syntactic.UndeclaredUse(d.path, d.src, d.off, name)
		if !used && !slices.ContainsFunc(l.Items, func(k syntactic.Param) bool { return k.Name == name }) {
			return name
		}
		name = "_" + name
	}
}

// sigDecl is a declaration whose list is written anew.
type sigDecl struct {
	path   string
	src    []byte
	off    int // its name's offset
	line   int
	object bool // a member of an object, whose type the object's gives
}

// untyped reports whether a parameter is written without its type there: in a language with none, and
// where an object's member leaves them to the type the object is written for.
func (d sigDecl) untyped(l syntactic.ParamList) bool {
	return syntactic.Untyped(d.path) ||
		d.object && !slices.ContainsFunc(l.Items, func(k syntactic.Param) bool { return k.Type != (syntactic.Range{}) })
}

// spell is the declaration of the new item it as d writes one.
func (d sigDecl) spell(l syntactic.ParamList, it sigItem) string {
	if !d.untyped(l) {
		return it.decl
	}
	if it.d.Name != "" {
		if it.d.Variadic {
			return "..." + it.d.Name
		}
		return it.d.Name
	}
	s, ok := strings.CutSuffix(strings.TrimSpace(it.decl), it.d.Type)
	if !ok || it.d.Type == "" {
		return it.decl
	}
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(s), ":"), "?")
}
