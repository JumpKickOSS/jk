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
func chainHeights(g *Graph, price PriceModel) []int64 {
	if price == nil {
		return g.heights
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
		return g.heights
	}
	global := median(all)
	kindRate := make(map[string]float64, len(perUnit))
	for k, rs := range perUnit {
		kindRate[k] = median(rs)
	}
	return g.heightsBy(func(i int) int64 {
		if known[i] > 0 {
			return known[i]
		}
		n := g.nodes[i]
		rate, ok := kindRate[n.Kind]
		if !ok {
			rate = global
		}
		return int64(float64(n.weight()) * rate)
	})
}

func median(xs []float64) float64 {
	s := slices.Clone(xs)
	slices.Sort(s)
	if len(s)%2 == 0 {
		return (s[len(s)/2-1] + s[len(s)/2]) / 2
	}
	return s[len(s)/2]
}
