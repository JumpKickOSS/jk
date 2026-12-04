package sched

import (
	"context"
	"slices"
	"testing"
	"time"
)

// runOrder runs g on one slot with instant nodes and returns the order they ran in.
func runOrder(t *testing.T, g *Graph, price PriceModel) []string {
	t.Helper()
	run := newGates()
	run.instant = true
	r, _ := New(Config{Slots: 1, Clock: newFakeClock()}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Price: price})
	if !r.Success {
		t.Fatal(statuses(r))
	}
	return run.order()
}

// A chain of three quick steps is taller by weight than one slow step; once their runs are
// remembered, the slow step's chain is the longer and it is admitted first.
func TestRememberedRunsAdmitTheLongestChainFirst(t *testing.T) {
	mk := func() *Graph {
		return mustGraph(t, node("a"), node("b", "a"), node("c", "b"), node("slow"))
	}
	if got := runOrder(t, mk(), nil); !slices.Equal(got, []string{"a", "b", "c", "slow"}) {
		t.Fatalf("by weight: %q", got)
	}
	price := fixedPrice{"a": time.Second, "b": time.Second, "c": time.Second, "slow": 30 * time.Second}
	if got := runOrder(t, mk(), price); !slices.Equal(got, []string{"slow", "a", "b", "c"}) {
		t.Fatalf("by remembered runs: %q", got)
	}
}

// A first build (a model that knows no node) is ordered exactly as by weights.
func TestNoHistoryOrdersAsTheWeightsDo(t *testing.T) {
	mk := func() *Graph {
		return mustGraph(t,
			weighted("leaf-a", 1), weighted("leaf-b", 1),
			weighted("io", 2), weighted("engine", 5, "io"), weighted("cli", 4, "engine"),
		)
	}
	want := runOrder(t, mk(), nil)
	if got := runOrder(t, mk(), fixedPrice{}); !slices.Equal(got, want) {
		t.Fatalf("no history %q, by weights %q", got, want)
	}
	if hs := chainHeights(mk(), fixedPrice{}); !slices.Equal(hs, mk().heights) {
		t.Fatalf("heights %v", hs)
	}
}

// A step never run is priced at its weight times what a weight unit of its kind took: a test step
// of three units, beside one of one unit remembered at 10 s, outranks a compile remembered at 20 s.
func TestAnUnknownStepIsPricedByItsKindsRememberedRate(t *testing.T) {
	g := mustGraph(t,
		&Node{ID: "compile", Kind: "x:compile", Weight: 1},
		&Node{ID: "small-test", Kind: "x:test", Weight: 1},
		&Node{ID: "big-test", Kind: "x:test", Weight: 3},
		&Node{ID: "other", Kind: "x:lint", Weight: 2},
	)
	price := fixedPrice{"compile": 20 * time.Second, "small-test": 10 * time.Second}
	hs := chainHeights(g, price)
	want := []int64{20_000, 10_000, 30_000, 30_000} // other: no kind known, the median rate (15 s a unit, of 10 and 20)
	if !slices.Equal(hs, want) {
		t.Fatalf("heights %v, want %v", hs, want)
	}
	if got := runOrder(t, g, price); !slices.Equal(got, []string{"big-test", "other", "compile", "small-test"}) {
		t.Fatalf("order %q", got)
	}
}

// Off the chain is never starved: on two slots, the long chain holds one and the short steps take
// the other as they become ready, before the chain ends.
func TestOffChainStepsRunBesideTheChain(t *testing.T) {
	g := mustGraph(t, node("c1"), node("c2", "c1"), node("c3", "c2"), node("leaf1"), node("leaf2"))
	price := fixedPrice{"c1": 10 * time.Second, "c2": 10 * time.Second, "c3": 10 * time.Second, "leaf1": time.Second, "leaf2": time.Second}
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 2}), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, Price: price})
	rec.await(Started, "c1")
	rec.await(Started, "leaf1")
	run.finish("leaf1", nil)
	rec.await(Started, "leaf2")
	run.finish("leaf2", nil)
	for _, id := range []string{"c1", "c2", "c3"} {
		rec.await(Started, id)
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
	if got := rec.startedOrder(); !slices.Equal(got, []string{"c1", "leaf1", "leaf2", "c2", "c3"}) {
		t.Fatalf("started %q", got)
	}
}
