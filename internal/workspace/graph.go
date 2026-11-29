package workspace

import (
	"fmt"
	"slices"
	"strings"
)

// Graph is the dependency graph between members: an edge a → b means a needs b first. Its order
// is a function of the nodes' declared order, never of map iteration.
type Graph struct {
	nodes []string
	index map[string]int
	deps  [][]int // by node index, sorted by declared order
}

// CycleError is a dependency loop, named member by member.
type CycleError struct {
	Path []string // first == last
}

func (e *CycleError) Error() string { return "dependency cycle: " + strings.Join(e.Path, " → ") }

// NewGraph builds the graph over nodes (in declared order) with edges from → its prerequisites.
// An edge to a node not in nodes, or a cycle, is an error.
func NewGraph(nodes []string, edges map[string][]string) (*Graph, error) {
	g := &Graph{nodes: slices.Clone(nodes), index: map[string]int{}, deps: make([][]int, len(nodes))}
	for i, n := range nodes {
		if _, dup := g.index[n]; dup {
			return nil, fmt.Errorf("member %s is listed twice", n)
		}
		g.index[n] = i
	}
	for _, from := range nodes {
		fi := g.index[from]
		for _, to := range edges[from] {
			ti, ok := g.index[to]
			if !ok {
				return nil, fmt.Errorf("%s depends on %s, which is not a member", from, to)
			}
			if !slices.Contains(g.deps[fi], ti) {
				g.deps[fi] = append(g.deps[fi], ti)
			}
		}
		slices.Sort(g.deps[fi])
	}
	for from := range edges {
		if _, ok := g.index[from]; !ok {
			return nil, fmt.Errorf("%s has dependencies but is not a member", from)
		}
	}
	if c := g.cycle(); c != nil {
		return nil, c
	}
	return g, nil
}

// cycle finds a loop, starting from the first node in declared order that is on one.
func (g *Graph) cycle() *CycleError {
	const (
		white = iota
		grey
		black
	)
	color := make([]int, len(g.nodes))
	var stack []int
	var found []int
	var visit func(int) bool
	visit = func(n int) bool {
		color[n] = grey
		stack = append(stack, n)
		for _, d := range g.deps[n] {
			switch color[d] {
			case grey:
				i := slices.Index(stack, d)
				found = append(slices.Clone(stack[i:]), d)
				return true
			case white:
				if visit(d) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}
	for n := range g.nodes {
		if color[n] == white && visit(n) {
			names := make([]string, len(found))
			for i, f := range found {
				names[i] = g.nodes[f]
			}
			return &CycleError{Path: names}
		}
	}
	return nil
}

// Nodes is every node in declared order.
func (g *Graph) Nodes() []string { return slices.Clone(g.nodes) }

// Deps is a node's direct prerequisites in declared order.
func (g *Graph) Deps(n string) []string {
	i, ok := g.index[n]
	if !ok {
		return nil
	}
	out := make([]string, len(g.deps[i]))
	for j, d := range g.deps[i] {
		out[j] = g.nodes[d]
	}
	return out
}

// Order is every node in declared order, each preceded by those of its prerequisites not yet
// placed (depth first, in declared order).
func (g *Graph) Order() []string { return g.order(nil) }

// Closure is the selected nodes and everything they need, prerequisites first. Unknown names are
// ignored.
func (g *Graph) Closure(selected []string) []string {
	want := make([]bool, len(g.nodes))
	var queue []int
	for _, s := range selected {
		if i, ok := g.index[s]; ok && !want[i] {
			want[i] = true
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, d := range g.deps[n] {
			if !want[d] {
				want[d] = true
				queue = append(queue, d)
			}
		}
	}
	return g.order(want)
}

// Dependents is the nodes that need any of the selected ones, directly or not, excluding them.
func (g *Graph) Dependents(selected []string) []string {
	hit := make([]bool, len(g.nodes))
	for _, s := range selected {
		if i, ok := g.index[s]; ok {
			hit[i] = true
		}
	}
	changed := true
	for changed {
		changed = false
		for n := range g.nodes {
			if hit[n] {
				continue
			}
			for _, d := range g.deps[n] {
				if hit[d] {
					hit[n] = true
					changed = true
					break
				}
			}
		}
	}
	var out []string
	for n, h := range hit {
		if h && !slices.Contains(selected, g.nodes[n]) {
			out = append(out, g.nodes[n])
		}
	}
	return out
}

// order is a stable topological order of the wanted nodes (all when want is nil), as Order
// describes.
func (g *Graph) order(want []bool) []string {
	placed := make([]bool, len(g.nodes))
	var out []string
	var place func(int)
	place = func(n int) {
		if placed[n] {
			return
		}
		placed[n] = true
		for _, d := range g.deps[n] {
			place(d)
		}
		out = append(out, g.nodes[n])
	}
	for n := range g.nodes {
		if want == nil || want[n] {
			place(n)
		}
	}
	return out
}
