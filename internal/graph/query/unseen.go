package query

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// howUsed says how a bound use that does not write the name uses it, by the edge's context.
var howUsed = map[string]string{
	graph.UsePositional: "set by its place",
	graph.UseConverted:  "a value converted to or from its type",
	graph.UsePromoted:   "a member reached through it",
	graph.UseCounted:    "a value counted from its place",
	graph.UseRepeated:   "a value that repeats its expression",
}

// Unwritten is how use e uses what it does without writing its name ([graph.UsePositional] and its
// like), "" for one that writes it.
func Unwritten(e graph.Edge) string {
	if howUsed[e.Context] == "" {
		return ""
	}
	return e.Context
}

// Counted are the constants whose values change once n is gone: those that count from its place or
// repeat its expression.
func Counted(g *graph.Graph, n graph.Node) []graph.Node {
	var out []graph.Node
	seen := map[string]bool{n.ID: true}
	for todo := []string{n.ID}; len(todo) > 0; todo = todo[1:] {
		for _, e := range g.Incoming(todo[0]) {
			if e.Context != graph.UseCounted && e.Context != graph.UseRepeated || seen[e.From] {
				continue
			}
			seen[e.From] = true
			todo = append(todo, e.From)
			if d, ok := g.Node(e.From); ok {
				out = append(out, d)
			}
		}
	}
	slices.SortFunc(out, func(a, b graph.Node) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Span.Start.Line, b.Span.Start.Line), cmp.Compare(a.Span.Start.Col, b.Span.Start.Col))
	})
	return out
}

// Unseen are the ways n may be used that no use in the graph shows, each a clause about it: what
// it makes its type satisfy, what reads its type's fields or its declaration at run time, and what
// calls it from outside the code. They matter where nothing uses n: a use found already says that
// it is not free to go.
func Unseen(g *graph.Graph, n graph.Node) []string {
	out := UnseenByName(g, n)
	if by, named, at := conventional(g, n); by != "" && !named {
		out = append(out, by+" uses it, from where its file is ("+at+")")
	}
	return out
}

// UnseenByName is [Unseen] without the uses that hold under another name of n.
func UnseenByName(g *graph.Graph, n graph.Node) []string {
	if n.Type != graph.SymbolNode || !n.Declared() {
		return nil
	}
	var out []string
	var satisfies []string
	for _, e := range g.Outgoing(n.ID, graph.RelSatisfies) {
		if to, ok := g.Node(e.To); ok && !slices.Contains(satisfies, OutsideLabel(to.ID)) {
			satisfies = append(satisfies, OutsideLabel(to.ID))
		}
	}
	if len(satisfies) > 0 {
		slices.Sort(satisfies)
		out = append(out, "through it its type satisfies "+someOf(satisfies)+", which code may ask of a value at run time")
	}
	for _, e := range g.Incoming(n.ID, graph.RelMayUse) {
		at := fmt.Sprintf("%s:%d", e.File, e.Span.Line())
		switch e.Context {
		case graph.MayTag:
			out = append(out, "its declaration has a mark (a tag or a decorator, "+at+") that code reading it at run time goes by")
		case graph.MayReflect: // a member's own, of a literal no type names: a type's is its members'
			if !typeKind(n.Kind) {
				out = append(out, givenAny(at))
			}
		case graph.MayKey, graph.MayCopy:
			if !typeKind(n.Kind) {
				out = append(out, byWhole(e.Context, at))
			}
		case graph.MayAsm:
			out = append(out, "an assembly file of its package names it ("+at+")")
		case graph.MayStandIn:
			out = append(out, StandInClause(at))
		case graph.MayLink:
			out = append(out, "a directive gives it to the linker or to another language ("+at+")")
		}
	}
	if by, named, at := conventional(g, n); named {
		out = append(out, by+" uses it by its name, from where its file is ("+at+")")
	}
	if sets := Sets(g, n); len(sets) > 0 {
		out = append(out, "it sets "+DeclaredLabels(g, sets)+", by which its value is read")
	}
	owner := n.Parent
	if owner == "" { // a module's: read off the module as off a value
		if s, err := graph.ParseSymbol(n.ID); err == nil && len(s.Descriptors) == 1+namespaces(s) {
			s.Descriptors = s.Descriptors[:len(s.Descriptors)-1]
			owner = s.String()
		}
	}
	if owner != "" {
		out = append(out, wholeUses(g, owner, n.Kind == graph.KindField || n.Kind == graph.KindProperty)...)
	}
	return out
}

// StandIns are the places ("file:line") that put something in the place of the module of one of ids
// whose members the facts could not follow ([graph.MayStandIn]): it may still go by an old name.
func StandIns(g *graph.Graph, ids []string) []string {
	var out []string
	for _, id := range ids {
		for _, e := range g.Incoming(id, graph.RelMayUse) {
			if at := fmt.Sprintf("%s:%d", e.File, e.Span.Line()); e.Context == graph.MayStandIn && !slices.Contains(out, at) {
				out = append(out, at)
			}
		}
	}
	slices.Sort(out)
	return out
}

// StandInClause says of a declaration what a place of [StandIns] may hold.
func StandInClause(at string) string {
	return "a value put in its module's place (a mock, " + at + "), which jk cannot follow, may have a member of its name"
}

// InAssembly is the place ("file:line") of n's declaration when an assembly file of its package
// names it, "" else.
func InAssembly(g *graph.Graph, n graph.Node) string {
	for _, e := range g.Incoming(n.ID, graph.RelMayUse) {
		if e.Context == graph.MayAsm {
			return fmt.Sprintf("%s:%d", e.File, e.Span.Line())
		}
	}
	return ""
}

// Sets are the ids of the properties that n, a property of a value written in place, sets by its
// name: those of the type the value is read as. Such a declaration has no name of its own.
func Sets(g *graph.Graph, n graph.Node) []string {
	if n.Kind != graph.KindProperty || n.Subkind == typeMember {
		return nil
	}
	var out []string
	for _, e := range g.FileEdges(n.File) {
		if e.Rel != graph.RelWrite || e.Grade != graph.Bound || e.Span != n.Span || e.To == n.ID {
			continue
		}
		if to, ok := g.Node(e.To); ok && to.Name == n.Name && (to.Kind == graph.KindProperty || !to.Declared()) && !slices.Contains(out, to.ID) {
			out = append(out, to.ID)
		}
	}
	slices.Sort(out)
	return out
}

// namespaces is how many of s's first descriptors are namespaces.
func namespaces(s graph.Symbol) int {
	i := slices.IndexFunc(s.Descriptors, func(d graph.Descriptor) bool { return d.Kind != graph.Namespace })
	if i < 0 {
		return len(s.Descriptors)
	}
	return i
}

// entered reports whether the runtime or a test runner calls n ([graph.MayEnter]), as it does
// whatever the code says: no use is missing for it.
func entered(g *graph.Graph, n graph.Node) bool {
	return slices.ContainsFunc(g.Incoming(n.ID, graph.RelMayUse), func(e graph.Edge) bool { return e.Context == graph.MayEnter })
}

// ByName is the framework or the tool that uses n by its name, from where its file is
// ([graph.MayName]), "" for none: under another name it would not find it.
func ByName(g *graph.Graph, n graph.Node) string {
	by, named, _ := conventional(g, n)
	if !named {
		return ""
	}
	return by
}

// CalledBy is the framework or the tool that uses n, by its name or by its file's place, "" for none.
func CalledBy(g *graph.Graph, n graph.Node) string {
	by, _, _ := conventional(g, n)
	return by
}

// conventional is who uses n from where its file is, whether by its name, and where that is said.
func conventional(g *graph.Graph, n graph.Node) (by string, named bool, at string) {
	for _, e := range g.Incoming(n.ID, graph.RelMayUse) {
		if by, ok := strings.CutPrefix(e.Context, graph.MayName); ok {
			return by, true, fmt.Sprintf("%s:%d", e.File, e.Span.Line())
		}
		if by, ok := strings.CutPrefix(e.Context, graph.MayPlace); ok {
			return by, false, fmt.Sprintf("%s:%d", e.File, e.Span.Line())
		}
	}
	// The members of a value it uses it reads by their names.
	if n.Kind == graph.KindProperty || n.Kind == graph.KindMethod {
		if p, ok := g.Node(n.Parent); ok && (p.Kind == graph.KindConstant || p.Kind == graph.KindVariable) {
			by, _, at := conventional(g, p)
			return by, by != "", at
		}
	}
	return "", false, ""
}

func typeKind(k graph.DeclKind) bool {
	return k == graph.KindType || k == graph.KindInterface || k == graph.KindEnum || k == graph.KindModule
}

func givenAny(at string) string {
	return "a value of its type is given where any is taken (" + at + "), and its fields may be read there at run time (encoding, printing)"
}

func byWhole(how, at string) string {
	if how == graph.MayCopy {
		return "every member of its type is copied to another value (" + at + ")"
	}
	return "a member of its type is read by a name made at run time (" + at + ")"
}

// maxHolders bounds the types [wholeUses] looks through.
const maxHolders = 500

// wholeUses are the ways a member of owner may be used through a use of the whole of a value: of
// owner's or of a type that inherits from it, and, where the value's own members are read in turn
// (given as any, its memory read), of a type with a field that holds one. data says the member is a
// value's data, which alone such a reader sees.
func wholeUses(g *graph.Graph, owner string, data bool) []string {
	var out []string
	said := map[string]bool{}
	say := func(how, clause string) {
		if !said[how] {
			said[how] = true
			out = append(out, clause)
		}
	}
	held := map[string]bool{} // by type: whether it is reached as one that holds owner's
	held[owner] = false
	for todo := []string{owner}; len(todo) > 0 && len(held) < maxHolders; todo = todo[1:] {
		id := todo[0]
		for _, e := range g.Incoming(id, graph.RelMayUse, graph.RelTypeRef, graph.RelImplements, graph.RelInherits) {
			next := ""
			at := fmt.Sprintf("%s:%d", e.File, e.Span.Line())
			switch {
			case e.Rel == graph.RelMayUse:
				switch e.Context {
				case graph.MayReflect:
					if data {
						say(e.Context, givenAny(at))
					}
				case graph.MayLayout:
					if data {
						say(e.Context, "the memory of a value of its type is read as such ("+at+"), which every field of it lays out")
					}
				case graph.MayKey, graph.MayCopy:
					if !held[id] {
						say(e.Context, byWhole(e.Context, at))
					}
				}
			case e.Rel == graph.RelTypeRef:
				if f, ok := g.Node(e.From); ok && data && (f.Kind == graph.KindField || f.Kind == graph.KindProperty) {
					next = f.Parent
				}
			default:
				next = e.From
			}
			if next == "" {
				continue
			}
			if _, ok := held[next]; !ok {
				held[next] = held[id] || e.Rel == graph.RelTypeRef
				todo = append(todo, next)
			}
		}
	}
	return out
}

// unseenOf is [Unseen] over an answer's targets, each clause once.
func unseenOf(g *graph.Graph, ns []graph.Node) []string {
	var out []string
	for _, n := range ns {
		for _, s := range Unseen(g, n) {
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// how is the way a row's uses use the target when none writes its name, "" else.
func (u Usage) how() string {
	if len(u.hows) == 0 {
		return ""
	}
	var out []string
	for _, h := range u.hows {
		if howUsed[h] == "" {
			return ""
		}
		out = append(out, howUsed[h])
	}
	return " (" + strings.Join(out, "; ") + ")"
}
