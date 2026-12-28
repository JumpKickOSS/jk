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
			out = append(out, "its declaration has a tag ("+at+") that code reading types at run time goes by")
		case graph.MayLink:
			out = append(out, "a directive gives it to the linker or to another language ("+at+")")
		case graph.MayEnter:
			out = append(out, "the runtime or a test runner calls it")
		}
	}
	if n.Kind == graph.KindField && n.Parent != "" {
		switch at, how := fieldsRead(g, n.Parent); how {
		case graph.MayReflect:
			out = append(out, "a value of its type is given where any is taken ("+at+"), and its fields may be read there at run time (encoding, printing)")
		case graph.MayLayout:
			out = append(out, "the memory of a value of its type is read as such ("+at+"), which every field of it lays out")
		}
	}
	return out
}

// maxHolders bounds the types [fieldsRead] looks through.
const maxHolders = 500

// fieldsRead is a place where the fields of a value of typ, or of a type with a field that holds
// one, may be read without a name, and how ([graph.MayReflect], [graph.MayLayout]); "" for none.
func fieldsRead(g *graph.Graph, typ string) (at, how string) {
	seen := map[string]bool{typ: true}
	for todo := []string{typ}; len(todo) > 0 && len(seen) < maxHolders; todo = todo[1:] {
		for _, e := range g.Incoming(todo[0], graph.RelMayUse, graph.RelTypeRef) {
			if e.Rel == graph.RelMayUse {
				if e.Context == graph.MayReflect || e.Context == graph.MayLayout {
					return fmt.Sprintf("%s:%d", e.File, e.Span.Line()), e.Context
				}
				continue
			}
			if f, ok := g.Node(e.From); ok && f.Kind == graph.KindField && f.Parent != "" && !seen[f.Parent] {
				seen[f.Parent] = true
				todo = append(todo, f.Parent)
			}
		}
	}
	return "", ""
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
