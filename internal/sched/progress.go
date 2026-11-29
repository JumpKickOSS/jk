package sched

import (
	"sync"
	"time"
)

// PriceModel prices a node: how long it is expected to run when it does run. A model that has
// never seen a node may say so; Progress then prices it at its weight times a fallback unit.
type PriceModel interface {
	Price(n *Node) (time.Duration, bool)
}

// WeightPrice prices every node at its weight times Unit: the model with no history.
type WeightPrice struct{ Unit time.Duration }

// Price implements PriceModel.
func (w WeightPrice) Price(n *Node) (time.Duration, bool) {
	return time.Duration(n.weight()) * w.Unit, true
}

// Progress follows one job's events and reads them as a fraction of the work done, the stage the
// job is in, and an estimate of what is left. It is an EventSink; put it on the job with Tee.
//
// The fraction counts each node's weight once it ends (a cache hit or a skip counts whole, so a
// fully cached job ends at 1) and the reported share of a running node's weight. It never goes
// backwards.
type Progress struct {
	g     *Graph
	order StageOrder

	mu      sync.Mutex
	done    map[string]bool
	partial map[string]float64
	started map[string]time.Time
	doneW   float64
	peak    float64
	finish  bool
}

// NewProgress follows g under order (DefaultStageOrder when nil).
func NewProgress(g *Graph, order StageOrder) *Progress {
	if order == nil {
		order = DefaultStageOrder
	}
	return &Progress{g: g, order: order, done: map[string]bool{}, partial: map[string]float64{}, started: map[string]time.Time{}}
}

// Event implements EventSink.
func (p *Progress) Event(e Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e.Kind {
	case Started:
		p.started[e.Node.ID] = e.At
	case Progressed:
		if e.Total > 0 && !p.done[e.Node.ID] {
			f := min(1, max(0, float64(e.Done)/float64(e.Total)))
			p.partial[e.Node.ID] = max(p.partial[e.Node.ID], f)
		}
	case CacheHit, Finished, Failed, Cancelled, Skipped:
		if !p.done[e.Node.ID] {
			p.done[e.Node.ID] = true
			p.doneW += float64(e.Node.weight())
			delete(p.partial, e.Node.ID)
			delete(p.started, e.Node.ID)
		}
	case JobFinished:
		p.finish = true
	}
}

// Fraction is the share of the work done, from 0 to 1, never lower than it was.
func (p *Progress) Fraction() float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.finish {
		p.peak = 1
		return 1
	}
	total := float64(p.g.TotalWeight())
	if total <= 0 {
		return 0
	}
	cur := p.doneW
	for id, f := range p.partial {
		cur += f * float64(p.g.Node(id).weight())
	}
	p.peak = max(p.peak, min(1, cur/total))
	return p.peak
}

// Phase is the earliest stage that still has a node without an outcome; "" once every node has
// one.
func (p *Progress) Phase() Stage {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best Stage
	found := false
	for _, n := range p.g.nodes {
		if p.done[n.ID] {
			continue
		}
		if !found || p.order.Compare(n.Stage, best) < 0 {
			best, found = n.Stage, true
		}
	}
	return best
}

// Remaining estimates the time left at now: the larger of the longest priced chain through the
// nodes without an outcome and their total price spread over parallel slots. A running node is
// priced at what its price leaves after the time it has run, and at least a quarter of that time
// once it has run past its price. The bool is false when model prices nothing that is left.
func (p *Progress) Remaining(model PriceModel, parallel int, now time.Time) (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	parallel = max(1, parallel)
	g := p.g
	price := make([]time.Duration, len(g.nodes))
	var total time.Duration
	priced := false
	for i, n := range g.nodes {
		if p.done[n.ID] {
			continue
		}
		d, ok := model.Price(n)
		if !ok {
			continue
		}
		priced = true
		if at, run := p.started[n.ID]; run {
			ran := now.Sub(at)
			left := d - ran
			if f, ok := p.partial[n.ID]; ok && f > 0 {
				left = min(left, time.Duration(float64(d)*(1-f)))
			}
			d = max(left, ran/4, 0)
		}
		price[i] = d
		total += d
	}
	if !priced {
		return 0, false
	}
	chain := make([]time.Duration, len(g.nodes))
	var longest time.Duration
	order := g.topo()
	for k := len(order) - 1; k >= 0; k-- {
		i := order[k]
		var best time.Duration
		for _, d := range g.dependents[i] {
			best = max(best, chain[d])
		}
		chain[i] = price[i] + best
		longest = max(longest, chain[i])
	}
	return max(longest, total/time.Duration(parallel)), true
}
