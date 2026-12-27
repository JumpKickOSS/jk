package query

import (
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Subkinds of the members of a language whose types match by their members, not by name.
const (
	// optionalPrefix starts those of a member a value of its type may lack.
	optionalPrefix = "optional-"
	// literalMember is a member written in an object literal for which the checker found no type
	// that names it, and openLiteral one of a literal that holds more than the names it spells.
	literalMember = "literal-property"
	openLiteral   = "open-literal-property"
)

// IsLiteralMember reports whether n is a member of an object literal no type names.
func IsLiteralMember(n graph.Node) bool {
	return n.Subkind == literalMember || n.Subkind == openLiteral
}

// Alike is the members named as t is that a value passed as t's type may hold with no edge to t: in
// a language whose types match by their members, a literal kept in a variable first, or a value of
// another type, is taken where t's type is asked for when it has every member that one requires,
// and nothing says that its member is t's. After a rename of t such a value still holds the old
// name: the checker refuses it where t is required, and says nothing where t is optional. So
// literals are listed for every t, members of other declared types only for an optional one.
func Alike(g *graph.Graph, t graph.Node) []graph.Node {
	if t.Type != graph.SymbolNode || !t.Declared() || IsLiteralMember(t) || isLocal(t.ID) ||
		t.Kind != graph.KindProperty && t.Kind != graph.KindMethod {
		return nil
	}
	owner, ok := g.Node(t.Parent)
	if !ok || owner.Type != graph.SymbolNode {
		return nil
	}
	optional := strings.HasPrefix(t.Subkind, optionalPrefix)
	scheme, _, _ := strings.Cut(t.ID, " ")
	var required []string
	read := false
	nodes, _ := g.Find(t.Name, 0)
	var out []graph.Node
	for _, n := range nodes {
		literal := IsLiteralMember(n)
		if n.Name != t.Name || n.ID == t.ID || n.Parent == t.Parent && !literal || !literal && (!optional || !ofScheme(n, scheme) || n.Kind != t.Kind) ||
			literal && !speaks(g, n, scheme) || related(g, n.ID, t.ID) {
			continue
		}
		if !read {
			read = true
			for _, m := range g.Members(owner.ID) {
				if (m.Kind == graph.KindProperty || m.Kind == graph.KindMethod) && !strings.HasPrefix(m.Subkind, optionalPrefix) {
					required = append(required, m.Name)
				}
			}
		}
		if n.Subkind == openLiteral || holds(g, n, required) {
			out = append(out, n)
		}
	}
	return out
}

func ofScheme(n graph.Node, scheme string) bool { return strings.HasPrefix(n.ID, scheme+" ") }

// speaks reports whether literal member n is of scheme's language: a local's id does not say, the
// symbols its file names do.
func speaks(g *graph.Graph, n graph.Node, scheme string) bool {
	if !isLocal(n.ID) {
		return ofScheme(n, scheme)
	}
	return slices.ContainsFunc(g.FileEdges(n.File), func(e graph.Edge) bool { return strings.HasPrefix(e.To, scheme+" ") })
}

// related reports whether one of two members overrides the other: a rename takes both.
func related(g *graph.Graph, a, b string) bool {
	to := func(from, to string) bool {
		return slices.ContainsFunc(g.Outgoing(from, graph.RelOverrides), func(e graph.Edge) bool { return e.To == to })
	}
	return to(a, b) || to(b, a)
}

// holds reports whether the value n is a member of has every member of required; one whose other
// members the graph does not say is taken to.
func holds(g *graph.Graph, n graph.Node, required []string) bool {
	var names []string
	if text, ok := strings.CutPrefix(n.Signature, "{ "); ok && isLocal(n.ID) {
		names = strings.Split(strings.TrimSuffix(text, " }"), ", ")
	} else if n.Parent != "" {
		for _, m := range g.Members(n.Parent) {
			names = append(names, m.Name)
		}
	} else {
		return true
	}
	return !slices.ContainsFunc(required, func(r string) bool { return !slices.Contains(names, r) })
}
