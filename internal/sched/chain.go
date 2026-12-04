package sched

import "slices"

// chainHeights is each node's remaining chain, the order a job admits its ready nodes in: the
// node's own expected run plus the longest chain of dependents above it.
//
// With no price model, or one that knows none of the graph's nodes (a first build), it is the
// graph's own weighted heights, so a job without history is ordered exactly as by weights. Once the
// model knows some nodes it is in milliseconds: a known node costs what the model remembers; a
// node it does not know costs its weight times the milliseconds per weight unit the known nodes of
// its kind took (the median), else the known nodes of every kind. The figures steer order alone:
// nothing waits for, or is skipped by, what they say.
//
// costs are each node's own expected run in the heights' unit. estimated is false when the
// heights say nothing of time: no node is priced and none declares a weight, so they count nodes.
func chainHeights(g *Graph, price PriceModel) (heights, costs []int64, estimated bool) {
	weighted := slices.ContainsFunc(g.nodes, func(n *Node) bool { return n.Weight > 0 })
	costs = make([]int64, len(g.nodes))
	for i, n := range g.nodes {
		costs[i] = n.weight()
	}
	if price == nil {
		return g.heights, costs, weighted
	}
	known := make([]int64, len(g.nodes))
	perUnit := map[string][]float64{}
	var all []float64
	for i, n := range g.nodes {
		d, ok := price.Price(n)
		if !ok {
			continue
		}
		known[i] = max(1, d.Milliseconds())
		r := float64(known[i]) / float64(n.weight())
		perUnit[n.Kind] = append(perUnit[n.Kind], r)
		all = append(all, r)
	}
	if len(all) == 0 {
		return g.heights, costs, weighted
	}
	global := median(all)
	kindRate := make(map[string]float64, len(perUnit))
	for k, rs := range perUnit {
		kindRate[k] = median(rs)
	}
	for i, n := range g.nodes {
		if known[i] > 0 {
			costs[i] = known[i]
			continue
		}
		rate, ok := kindRate[n.Kind]
		if !ok {
			rate = global
		}
		costs[i] = max(1, int64(float64(n.weight())*rate))
	}
	return g.heightsBy(func(i int) int64 { return costs[i] }), costs, true
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	if len(s)%2 == 0 {
		return (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return s[len(s)/2]
}
