package refactor

import (
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// An address of an edit names one declaration, or the overloads of one: declarations of one name and
// kind in one scope (query.Scope). A bare name may name others besides, in another type, file or
// package, which have nothing to do with it: the edit is refused then, with an address for each that
// names it alone.

// maxAddresses is how many of an ambiguous address's declarations a refusal lists.
const maxAddresses = 12

// chooser reads the addresses of one verb.
type chooser struct {
	g      *graph.Graph
	nobody string                // the start of a refusal: "Nothing was edited"
	keep   func(graph.Node) bool // the declarations the verb is about; nil for all
	each   bool                  // the verb takes one overload, not all of them
}

// sets are the declarations address names, each with its overloads. A type and its constructors
// answer to the type's name: the type is what is named. A name written in full is the one it is of,
// though it ends another's too (src/a.f, and lib/src/a.f).
func (c chooser) sets(address string) (sets [][]graph.Node, closest []graph.Node) {
	nodes, closest := query.Resolve(c.g, address)
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool {
		return !n.Declared() || n.Type != graph.SymbolNode || c.keep != nil && !c.keep(n)
	})
	if slices.ContainsFunc(nodes, func(n graph.Node) bool { return isTypeKind(n.Kind) }) {
		nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !isTypeKind(n.Kind) })
	}
	type of struct{ scope, name, kind string }
	at := map[of]int{}
	for _, n := range nodes {
		k := of{query.Scope(n), n.Name, string(n.Kind)}
		if c.each || isTypeKind(n.Kind) {
			k = of{scope: n.ID}
		}
		i, ok := at[k]
		if !ok {
			i = len(sets)
			at[k] = i
			sets = append(sets, nil)
		}
		sets[i] = append(sets[i], n)
	}
	if name, _, _ := strings.Cut(address, "("); len(sets) > 1 && strings.Contains(name, ".") {
		whole := slices.DeleteFunc(slices.Clone(sets), func(s []graph.Node) bool {
			sym, err := graph.ParseSymbol(s[0].ID)
			return err != nil || sym.Qualified() != name
		})
		if len(whole) > 0 {
			sets = whole
		}
	}
	return sets, closest
}

// one is the declaration address names with its overloads, or the refusal: none has the name, or
// several that have nothing to do with each other do. what is what the verb looked for.
func (c chooser) one(address, what string) ([]graph.Node, error) {
	sets, closest := c.sets(address)
	switch len(sets) {
	case 0:
		msg := fmt.Sprintf("%s: no %s in this workspace is %s.", c.nobody, what, address)
		if len(closest) > 0 {
			msg += " Close: " + labels(closest) + "."
		}
		return nil, refuse("%s", msg)
	case 1:
		return sets[0], nil
	}
	lines := []string{fmt.Sprintf("%s: %s names more than one declaration. Give one by its own name:", c.nobody, address)}
	listed := 0
	for _, s := range sets {
		if listed >= maxAddresses {
			lines = append(lines, "  and more")
			break
		}
		as := []string{c.address(s)}
		if as[0] == "" { // overloads of two files, each named after its own
			as = nil
			for _, n := range s {
				a := c.address([]graph.Node{n})
				if a == "" {
					a = n.ID
				}
				as = append(as, a)
			}
		}
		for i, a := range as {
			lines = append(lines, fmt.Sprintf("  %s  %s:%d", a, s[i].File, s[i].Span.Start.Line))
			listed++
		}
	}
	return nil, refuse("%s", strings.Join(lines, "\n"))
}

// address is the shortest address that c reads as set and nothing else, qualified by its owner at
// least: the id of one declaration that no name tells from another (a field and a method of one
// name), "" for several that no address names together.
func (c chooser) address(set []graph.Node) string {
	as := addressesOf(set)
	if len(set) == 1 {
		as = append(as, set[0].ID)
	}
	for _, a := range as {
		if got, _ := c.sets(a); len(got) == 1 && slices.EqualFunc(got[0], set, func(a, b graph.Node) bool { return a.ID == b.ID }) {
			return a
		}
	}
	return ""
}

// addressesOf are the names of set's first declaration, from Owner.name to the whole of it, each
// alone and as a call.
func addressesOf(set []graph.Node) []string {
	sym, err := graph.ParseSymbol(set[0].ID)
	if err != nil || len(sym.Descriptors) == 0 {
		return nil
	}
	last := sym.Descriptors[len(sym.Descriptors)-1]
	call := ""
	if last.Kind == graph.Method {
		call = "(" + last.Disambiguator + ")"
	}
	whole := sym.Qualified()
	// Where a name may start: the whole, and after each descriptor or part of a path.
	starts := []int{0}
	at := 0
	for _, d := range sym.Descriptors {
		if d.Kind == graph.Parameter || d.Kind == graph.TypeParameter {
			continue
		}
		if at > 0 {
			starts = append(starts, at)
		}
		if d.Kind == graph.Namespace {
			for i := range len(d.Name) {
				if d.Name[i] == '/' {
					starts = append(starts, at+i+1)
				}
			}
		}
		at += len(d.Name) + 1
	}
	if len(starts) > 1 {
		starts = starts[:len(starts)-1] // the name alone is what was not enough
	}
	var out []string
	for _, i := range slices.Backward(starts) {
		out = append(out, whole[i:])
		if call != "" {
			out = append(out, whole[i:]+call)
		}
	}
	return out
}
