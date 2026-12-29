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
	// typeMember is a member an interface, or a type written by its members, asks for.
	typeMember = "type-member"
	// packageMember is a method an interface asks for whose extractor tells which types of its own
	// package and those it depends on have it: one of a package read apart, or before a method was
	// written there, it may not have told.
	packageMember = "interface-method"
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
	var nodes []graph.Node
	if optional {
		nodes, _ = g.Find(t.Name, 0)
	} else {
		for _, id := range namesakes(g, t.Name).literals {
			if n, ok := g.Node(id); ok {
				nodes = append(nodes, n)
			}
		}
	}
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

// shapes are the used members of other types that t's owner may be passed as, where types match by
// their members and it names none of them: a use of one may run or read t, and no edge says so.
func shapes(g *graph.Graph, t graph.Node) []graph.Node {
	if t.Type != graph.SymbolNode || !t.Declared() || isLocal(t.ID) || t.Kind != graph.KindProperty && t.Kind != graph.KindMethod {
		return nil
	}
	scheme, _, _ := strings.Cut(t.ID, " ")
	var has map[string]bool
	var out []graph.Node
	for _, a := range namesakes(g, t.Name).asked {
		n, ok := g.Node(a.id)
		if !ok {
			continue
		}
		local, part := isLocal(n.ID), a.part
		if n.ID == t.ID || !local && (n.Parent == t.Parent || n.Parent == "") || !local && !ofScheme(n, scheme) {
			continue
		}
		if !part && n.Subkind != typeMember && !strings.HasPrefix(n.Subkind, optionalPrefix) && (n.Subkind != packageMember || t.Subkind == packageMember || samePackage(n.ID, t.ID)) {
			continue
		}
		if has == nil {
			has = membersOf(g, t.Parent)
		}
		if !part && t.Subkind != openLiteral && slices.ContainsFunc(requires(g, n), func(m string) bool { return !has[m] }) {
			continue
		}
		// Last, what reads more than n's own edges: a local's language, all of its file's.
		if related(g, n.ID, t.ID) || local && !speaks(g, n, scheme) {
			continue
		}
		if slices.ContainsFunc(g.Occurrences(n.ID), func(e graph.Edge) bool {
			return e.Rel != graph.RelOverrides && e.Rel != graph.RelImplements && e.Rel != graph.RelContains && e.Rel != graph.RelDefines
		}) {
			out = append(out, n)
		}
	}
	return out
}

// Stands is the members named as t is that a value may bring to where t's type is asked for, or t's to
// where theirs is, with no edge to t: Alike's, the used members of other types that t's owner may be
// passed as, and those of a class that names no type of t's and has every member it requires.
func Stands(g *graph.Graph, t graph.Node) []graph.Node {
	out := append(Alike(g, t), shapes(g, t)...)
	if t.Subkind != typeMember || t.Parent == "" {
		return out
	}
	scheme, _, _ := strings.Cut(t.ID, " ")
	var required []string
	for _, id := range namesakes(g, t.Name).classes {
		n, ok := g.Node(id)
		if !ok || !ofScheme(n, scheme) || n.Parent == t.Parent || related(g, n.ID, t.ID) {
			continue
		}
		if required == nil {
			required = requires(g, t)
		}
		has := membersOf(g, n.Parent)
		if !slices.ContainsFunc(required, func(m string) bool { return !has[m] }) {
			out = append(out, n)
		}
	}
	return out
}

// askedMember is a member something may ask a value for though it names no type of it: part says
// something asks for some of its type's members alone ([asksPart]).
type askedMember struct {
	id   string
	part bool
}

// sameName are the declarations of one name that [Alike] and [shapes] look among: the literals'
// members no type names, the others that something may ask for, and a class's own.
type sameName struct {
	literals []string
	asked    []askedMember
	classes  []string // those a class declares
}

// namesakes is what g holds under name, read once a graph: a rename asks it for every member it takes
// with the first, and thousands may have one name (a generated package's methods).
func namesakes(g *graph.Graph, name string) sameName {
	return g.Memo("query: members named "+name, func() any {
		var out sameName
		nodes, _ := g.Find(name, 0)
		for _, n := range nodes {
			if n.Name != name {
				continue
			}
			if IsLiteralMember(n) {
				out.literals = append(out.literals, strings.Clone(n.ID))
				continue
			}
			if o, ok := g.Node(n.Parent); ok && o.Kind == graph.KindType && n.Subkind != typeMember {
				out.classes = append(out.classes, strings.Clone(n.ID))
			}
			part := asksPart(g, n)
			if part || n.Subkind == typeMember || n.Subkind == packageMember || strings.HasPrefix(n.Subkind, optionalPrefix) {
				out.asked = append(out.asked, askedMember{strings.Clone(n.ID), part})
			}
		}
		return out
	}).(sameName)
}

// requires are the members a value of the type n is a member of must have: a type written in a body
// has them in its members' signatures, for no parent holds them.
func requires(g *graph.Graph, n graph.Node) []string {
	if isLocal(n.ID) {
		return written(n.Signature)
	}
	var out []string
	for _, m := range g.Members(n.Parent) {
		if (m.Kind == graph.KindProperty || m.Kind == graph.KindMethod) && !strings.HasPrefix(m.Subkind, optionalPrefix) {
			out = append(out, m.Name)
		}
	}
	return out
}

// written are the names in a signature that lists the members beside one: "{ a, b }".
func written(sig string) []string {
	text, ok := strings.CutPrefix(sig, "{ ")
	if !ok {
		return nil
	}
	return strings.FieldsFunc(strings.TrimSuffix(text, "}"), func(r rune) bool { return r == ',' || r == ' ' })
}

// asksPart reports whether something asks for some of the members of n's type, or of one that
// inherits it, alone ([graph.MayPart]).
func asksPart(g *graph.Graph, n graph.Node) bool {
	part := func(id string) bool {
		return slices.ContainsFunc(g.Incoming(id, graph.RelMayUse), func(e graph.Edge) bool { return e.Context == graph.MayPart })
	}
	if part(n.ID) || n.Parent == "" {
		return part(n.ID)
	}
	return part(n.Parent) || slices.ContainsFunc(g.Incoming(n.Parent, graph.RelImplements, graph.RelInherits), func(e graph.Edge) bool { return part(e.From) })
}

// Unjudged is shapes without those a compiler refuses once t is gone or named anew: what is left
// fails when the program runs, or says nothing.
func Unjudged(g *graph.Graph, t graph.Node) []graph.Node {
	return slices.DeleteFunc(shapes(g, t), func(n graph.Node) bool { return n.Subkind == typeMember && !asksPart(g, n) })
}

// membersOf are the names of the members a type declares and those it inherits.
func membersOf(g *graph.Graph, typ string) map[string]bool {
	out := map[string]bool{}
	seen := map[string]bool{typ: true}
	for todo := []string{typ}; len(todo) > 0; todo = todo[1:] {
		for _, m := range g.Members(todo[0]) {
			out[m.Name] = true
		}
		for _, e := range slices.Concat(g.Supertypes(todo[0]), g.Outgoing(todo[0], "embeds")) {
			if !seen[e.To] {
				seen[e.To] = true
				todo = append(todo, e.To)
			}
		}
	}
	return out
}

// samePackage reports whether two symbols are of one package of one package manager.
func samePackage(a, b string) bool {
	x, errA := graph.ParseSymbol(a)
	y, errB := graph.ParseSymbol(b)
	return errA == nil && errB == nil && x.Manager == y.Manager && x.Package == y.Package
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
	if strings.HasPrefix(n.Signature, "{ ") && isLocal(n.ID) {
		names = written(n.Signature)
	} else if n.Parent != "" {
		for _, m := range g.Members(n.Parent) {
			names = append(names, m.Name)
		}
	} else {
		return true
	}
	return !slices.ContainsFunc(required, func(r string) bool { return !slices.Contains(names, r) })
}
