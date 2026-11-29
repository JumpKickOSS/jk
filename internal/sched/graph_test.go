package sched

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func node(id string, deps ...string) *Node { return &Node{ID: id, Kind: "test:step", Deps: deps} }

func weighted(id string, w int64, deps ...string) *Node {
	n := node(id, deps...)
	n.Weight = w
	return n
}

func ids(ns []*Node) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	return out
}

func TestGraphValidation(t *testing.T) {
	tests := []struct {
		name  string
		nodes []*Node
		want  []string // substrings of the problems, in order; nil for a valid graph
	}{
		{name: "valid diamond", nodes: []*Node{node("a"), node("b", "a"), node("c", "a"), node("d", "b", "c")}},
		{name: "a repeated dependency is one edge", nodes: []*Node{node("a"), node("b", "a", "a")}},
		{name: "missing dependency", nodes: []*Node{node("a", "ghost")},
			want: []string{`"a" depends on "ghost", which is not in the graph`}},
		{name: "duplicate id", nodes: []*Node{node("a"), node("a")},
			want: []string{`"a" is declared twice`}},
		{name: "no id", nodes: []*Node{node("")}, want: []string{"node 0 has no id"}},
		{name: "nil node", nodes: []*Node{nil}, want: []string{"node 0 is nil"}},
		{name: "self dependency", nodes: []*Node{node("a", "a")}, want: []string{`"a" depends on itself`}},
		{name: "cycle named in order", nodes: []*Node{node("a", "c"), node("b", "a"), node("c", "b"), node("d")},
			want: []string{"dependency cycle: a -> c -> b -> a"}},
		{name: "two cycles", nodes: []*Node{node("a", "b"), node("b", "a"), node("c", "d"), node("d", "c")},
			want: []string{"a -> b -> a", "c -> d -> c"}},
		{name: "every structural problem at once", nodes: []*Node{node("a", "x"), node("a"), node("b", "y")},
			want: []string{`"a" is declared twice`, `"a" depends on "x"`, `"b" depends on "y"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := NewGraph(tt.nodes...)
			if tt.want == nil {
				if err != nil || g == nil {
					t.Fatalf("err %v", err)
				}
				return
			}
			var ge *GraphError
			if !errors.As(err, &ge) {
				t.Fatalf("err %v", err)
			}
			if len(ge.Problems) != len(tt.want) {
				t.Fatalf("problems %q", ge.Problems)
			}
			for i, w := range tt.want {
				if !strings.Contains(ge.Problems[i], w) {
					t.Errorf("problem %d %q lacks %q", i, ge.Problems[i], w)
				}
			}
			if !strings.HasPrefix(err.Error(), "invalid action graph") {
				t.Errorf("message %q", err)
			}
		})
	}
}

func TestLayers(t *testing.T) {
	tests := []struct {
		name  string
		nodes []*Node
		want  [][]string
	}{
		{"empty", nil, [][]string{}},
		{"independent", []*Node{node("b"), node("a")}, [][]string{{"b", "a"}}},
		{"diamond", []*Node{node("d", "b", "c"), node("c", "a"), node("b", "a"), node("a")},
			[][]string{{"a"}, {"c", "b"}, {"d"}}},
		{"a long and a short path", []*Node{node("a"), node("b", "a"), node("c", "b"), node("d", "a", "c")},
			[][]string{{"a"}, {"b"}, {"c"}, {"d"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := NewGraph(tt.nodes...)
			if err != nil {
				t.Fatal(err)
			}
			got := [][]string{}
			for _, l := range g.Layers() {
				got = append(got, ids(l))
			}
			if !slices.EqualFunc(got, tt.want, slices.Equal) {
				t.Fatalf("layers %q, want %q", got, tt.want)
			}
		})
	}
}

// The height of a node is the heaviest chain of work from it to the end: the spine scores highest.
func TestHeightsScoreTheSpine(t *testing.T) {
	g, err := NewGraph(
		weighted("io", 2), weighted("resolver", 3, "io"), weighted("engine", 5, "resolver"),
		weighted("cli", 4, "engine"), weighted("leaf", 1, "io"), node("unweighted"),
	)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"io": 14, "resolver": 12, "engine": 9, "cli": 4, "leaf": 1, "unweighted": 1}
	for id, h := range want {
		if got := g.Height(id); got != h {
			t.Errorf("Height(%s) = %d, want %d", id, got, h)
		}
	}
	if g.TotalWeight() != 16 || g.Len() != 6 || g.Node("cli").Weight != 4 || g.Node("nope") != nil {
		t.Error("graph accessors")
	}
	if got := ids(g.Dependents("io")); !slices.Equal(got, []string{"resolver", "leaf"}) {
		t.Errorf("dependents %q", got)
	}
}

func TestStageOrderIsOpen(t *testing.T) {
	o := DefaultStageOrder
	stages := []Stage{"zz-custom", StageTest, StagePublish, "aa-custom", StageResolve, StageCompile}
	slices.SortFunc(stages, o.Compare)
	want := []Stage{StageResolve, StageCompile, StageTest, StagePublish, "aa-custom", "zz-custom"}
	if !slices.Equal(stages, want) {
		t.Fatalf("order %q", stages)
	}
	if o.Rank("unknown") != len(o) {
		t.Error("an unknown stage must rank after the known ones")
	}
}
