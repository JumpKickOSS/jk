package sched

import (
	"fmt"
	"slices"
	"strings"
)

// Needs is what a node holds while it runs.
type Needs struct {
	// Slots is how many run slots it takes; 0 means 1. More than the scheduler has runs alone.
	Slots int
	// Memory is the bytes it is expected to hold. More than the scheduler has runs alone.
	Memory int64
	// Locks are named mutexes it holds exclusively, across every job of the scheduler.
	Locks []string
}

// Node is one action.
type Node struct {
	ID string
	// Kind is an open namespaced string, such as "java:compile".
	Kind  string
	Stage Stage
	Deps  []string
	Needs Needs
	// Weight is its share of progress and its default price: rough time units. 0 means 1.
	Weight int64
	// Data is the runner's own payload; the scheduler never reads it.
	Data any
}

func (n *Node) weight() int64 { return max(1, n.Weight) }

// Graph is a validated set of nodes.
type Graph struct {
	nodes      []*Node
	index      map[string]int
	deps       [][]int
	dependents [][]int
	heights    []int64
}

// GraphError lists every problem a graph has.
type GraphError struct {
	Problems []string
}

func (e *GraphError) Error() string {
	if len(e.Problems) == 1 {
		return "invalid action graph: " + e.Problems[0]
	}
	return "invalid action graph:\n  - " + strings.Join(e.Problems, "\n  - ")
}

// NewGraph validates nodes and returns their graph. The nodes are kept, not copied; do not change
// them afterwards.
func NewGraph(nodes ...*Node) (*Graph, error) {
	g := &Graph{nodes: nodes, index: make(map[string]int, len(nodes))}
	var problems []string
	for i, n := range nodes {
		switch {
		case n == nil:
			problems = append(problems, fmt.Sprintf("node %d is nil", i))
			continue
		case n.ID == "":
			problems = append(problems, fmt.Sprintf("node %d has no id", i))
			continue
		}
		if _, dup := g.index[n.ID]; dup {
			problems = append(problems, fmt.Sprintf("%q is declared twice", n.ID))
			continue
		}
		g.index[n.ID] = i
	}
	g.deps = make([][]int, len(nodes))
	g.dependents = make([][]int, len(nodes))
	for i, n := range nodes {
		if n == nil || g.index[n.ID] != i {
			continue
		}
		seen := map[string]bool{}
		for _, d := range n.Deps {
			if seen[d] {
				continue
			}
			seen[d] = true
			j, ok := g.index[d]
			switch {
			case d == n.ID:
				problems = append(problems, fmt.Sprintf("%q depends on itself", n.ID))
			case !ok:
				problems = append(problems, fmt.Sprintf("%q depends on %q, which is not in the graph", n.ID, d))
			default:
				g.deps[i] = append(g.deps[i], j)
				g.dependents[j] = append(g.dependents[j], i)
			}
		}
	}
	if len(problems) == 0 {
		problems = append(problems, g.cycles()...)
	}
	if len(problems) > 0 {
		return nil, &GraphError{Problems: problems}
	}
	g.heights = g.computeHeights()
	return g, nil
}

// cycles reports each dependency cycle once, as "a -> b -> c -> a", in declaration order.
func (g *Graph) cycles() []string {
	const (
		white = iota
		grey
		black
	)
	color := make([]int, len(g.nodes))
	var stack []int
	var out []string
	var visit func(int)
	visit = func(i int) {
		color[i] = grey
		stack = append(stack, i)
		for _, j := range g.deps[i] {
			switch color[j] {
			case white:
				visit(j)
			case grey:
				at := slices.Index(stack, j)
				var ids []string
				for _, k := range stack[at:] {
					ids = append(ids, g.nodes[k].ID)
				}
				ids = append(ids, g.nodes[j].ID)
				out = append(out, "dependency cycle: "+strings.Join(ids, " -> "))
			}
		}
		stack = stack[:len(stack)-1]
		color[i] = black
	}
	for i := range g.nodes {
		if color[i] == white {
			visit(i)
		}
	}
	return out
}

// computeHeights is each node's weight plus the heaviest chain of dependents above it: how much
// work, at least, is left once it starts.
func (g *Graph) computeHeights() []int64 {
	return g.heightsBy(func(i int) int64 { return g.nodes[i].weight() })
}

// heightsBy is computeHeights with each node costing cost(i) instead of its weight.
func (g *Graph) heightsBy(cost func(i int) int64) []int64 {
	h := make([]int64, len(g.nodes))
	order := g.topo()
	for k := len(order) - 1; k >= 0; k-- {
		i := order[k]
		var best int64
		for _, d := range g.dependents[i] {
			best = max(best, h[d])
		}
		h[i] = max(1, cost(i)) + best
	}
	return h
}

// topo is a dependency-first order, declaration order among equals.
func (g *Graph) topo() []int {
	pending := make([]int, len(g.nodes))
	var ready []int
	for i := range g.nodes {
		pending[i] = len(g.deps[i])
		if pending[i] == 0 {
			ready = append(ready, i)
		}
	}
	out := make([]int, 0, len(g.nodes))
	for len(ready) > 0 {
		slices.Sort(ready)
		i := ready[0]
		ready = ready[1:]
		out = append(out, i)
		for _, d := range g.dependents[i] {
			if pending[d]--; pending[d] == 0 {
				ready = append(ready, d)
			}
		}
	}
	return out
}

// Len is the number of nodes.
func (g *Graph) Len() int { return len(g.nodes) }

// Nodes are the nodes in declaration order.
func (g *Graph) Nodes() []*Node { return slices.Clone(g.nodes) }

// Node is the node with id, or nil.
func (g *Graph) Node(id string) *Node {
	if i, ok := g.index[id]; ok {
		return g.nodes[i]
	}
	return nil
}

// Dependents are the nodes that depend directly on id, in declaration order.
func (g *Graph) Dependents(id string) []*Node {
	i, ok := g.index[id]
	if !ok {
		return nil
	}
	out := make([]*Node, len(g.dependents[i]))
	for k, d := range g.dependents[i] {
		out[k] = g.nodes[d]
	}
	return out
}

// Height is id's weight plus the heaviest chain of dependents above it.
func (g *Graph) Height(id string) int64 {
	if i, ok := g.index[id]; ok {
		return g.heights[i]
	}
	return 0
}

// TotalWeight is the sum of every node's weight.
func (g *Graph) TotalWeight() int64 {
	var s int64
	for _, n := range g.nodes {
		s += n.weight()
	}
	return s
}

// Layers groups the nodes by depth: layer 0 has no dependencies, layer k depends on layer k-1 at
// most. Declaration order inside a layer.
func (g *Graph) Layers() [][]*Node {
	depth := make([]int, len(g.nodes))
	deepest := -1
	for _, i := range g.topo() {
		for _, d := range g.deps[i] {
			depth[i] = max(depth[i], depth[d]+1)
		}
		deepest = max(deepest, depth[i])
	}
	layers := make([][]*Node, deepest+1)
	for i, n := range g.nodes {
		layers[depth[i]] = append(layers[depth[i]], n)
	}
	return layers
}
