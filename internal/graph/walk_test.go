package graph

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// walkLines is a walk as text: each node with its hop and degree, each connection whole (read
// is the edges, when the walk read them).
func walkLines(w *Walk, read []Edge) []string {
	var out []string
	for _, n := range w.Nodes {
		out = append(out, fmt.Sprintf("node %s %+v hop %d degree %d", n.ID, n.Node, n.Hop, n.Degree))
	}
	for k, e := range w.Edges {
		edge := func() Edge {
			if read != nil {
				return read[k]
			}
			return w.Edge(k)
		}()
		out = append(out, fmt.Sprintf("edge %s %s %+v %v", w.Nodes[e.From].ID, w.Nodes[e.To].ID, edge, e.Grade))
	}
	return out
}

// walkRead is Walk by reading edges and nodes through Outgoing, Incoming and Node: what Walk
// must answer as, and the walk the query answer made before it. Its edges are in read.
func (g *Graph) walkRead(seeds []Node, opt WalkOptions) (*Walk, []Edge) {
	w := &Walk{g: g}
	var read []Edge
	at := map[string]int{}
	var frontier []string
	for _, s := range seeds {
		s.Doc = ""
		wn := WalkNode{Node: s}
		if _, dup := at[s.ID]; !dup {
			at[s.ID] = len(w.Nodes)
			frontier = append(frontier, s.ID)
		}
		wn.Degree = g.Degree(s.ID)
		w.Nodes = append(w.Nodes, wn)
	}
	type key struct {
		from, to, rel, file string
		line                int
	}
	drawn := map[key]bool{}
	for d := 1; d <= opt.Hops && len(frontier) > 0; d++ {
		var next []string
		// meet places the node with id in w.Nodes, reading it the first time.
		meet := func(id string) (int, bool) {
			if i, ok := at[id]; ok {
				return i, true
			}
			n, ok := g.Node(id)
			if !ok {
				return 0, false
			}
			n.Doc = ""
			wn := WalkNode{Node: n, Hop: -1}
			if n.Declared() {
				wn.Hop, wn.Degree = d, g.Degree(id)
				next = append(next, id)
			}
			at[id] = len(w.Nodes)
			w.Nodes = append(w.Nodes, wn)
			return at[id], true
		}
		visit := func(e Edge, fi, ti int) {
			k := key{e.From, e.To, e.Rel, e.File, e.Span.Line()}
			if drawn[k] {
				return
			}
			drawn[k] = true
			w.Edges = append(w.Edges, WalkEdge{From: fi, To: ti, Grade: e.Grade})
			read = append(read, e)
		}
		for _, id := range frontier {
			if d > 1 && opt.HubDegree > 0 && w.Nodes[at[id]].Degree >= opt.HubDegree {
				continue
			}
			for _, e := range g.Outgoing(id) {
				if opt.Skip != "" && e.Rel == opt.Skip {
					continue
				}
				if ti, ok := meet(e.To); ok {
					visit(e, at[id], ti)
				}
			}
			for _, e := range g.Incoming(id) {
				if opt.Skip != "" && e.Rel == opt.Skip {
					continue
				}
				if fi, ok := meet(e.From); ok {
					visit(e, fi, at[id])
				}
			}
		}
		frontier = next
	}
	return w, read
}

// sameWalks checks that got walks as want does from two of ids and from all of them at once,
// with and without a relation skipped and a hub degree (got's nodes read on a goroutine each),
// and that each walks as the walk that reads its edges and nodes (walkRead).
func sameWalks(t *testing.T, what string, got, want *Graph, ids []string) {
	t.Helper()
	var all []Node
	for _, id := range ids {
		if n, ok := want.Node(id); ok {
			all = append(all, n)
		}
	}
	seedSets := [][]Node{all}
	if len(all) > 0 {
		seedSets = append(seedSets, all[:1], all[len(all)/2:len(all)/2+1])
	}
	opts := []WalkOptions{{Hops: 3, Skip: RelContains, HubDegree: 3}, {Hops: 2, Skip: RelCall}}
	for _, seeds := range seedSets {
		for _, opt := range opts {
			w := walkLines(want.Walk(seeds, opt), nil)
			// got's nodes read on a goroutine each (a parallel caller set it for all of them).
			stretch := walkReadStretch
			if stretch != 1 {
				walkReadStretch = 1
			}
			gw := got.Walk(seeds, opt)
			if stretch != 1 {
				walkReadStretch = stretch
			}
			if g := walkLines(gw, nil); !slices.Equal(g, w) {
				t.Fatalf("%s: Walk(%d seeds, %+v):\n%s\nwant\n%s", what, len(seeds), opt, strings.Join(g, "\n"), strings.Join(w, "\n"))
			}
			for _, gr := range []*Graph{got, want} {
				if r := walkLines(gr.walkRead(seeds, opt)); !slices.Equal(r, w) {
					t.Fatalf("%s: a walk of the edges read, %+v:\n%s\nwant\n%s", what, opt, strings.Join(r, "\n"), strings.Join(w, "\n"))
				}
			}
		}
	}
}

// TestWalk: a walk meets each connection once, lists a node that is no declaration without
// walking past it, stops at its hops, and goes through no hub past the seeds.
func TestWalk(t *testing.T) {
	const (
		a, b, c, d = "lang . . . p/A#", "lang . . . p/B#", "lang . . . p/C#", "lang . . . p/D#"
		hub        = "lang . . . p/Hub#"
		ext        = "lang . . . ext/X#"
	)
	file := func(p string, decls []Decl, refs ...Ref) *Fragment {
		return &Fragment{Unit: p, Tier: Exact, Extractor: "x", Version: "1", Files: []File{{Path: p, Digest: "sha256:" + p, Kind: "code"}},
			Decls: decls, Refs: refs}
	}
	decl := func(sym, name string, line int) Decl {
		return Decl{Symbol: sym, Kind: KindType, Name: name, Span: SpanOn(line, 1, 2)}
	}
	l := NewLinker("k")
	for _, f := range []*Fragment{
		file("p/A.x", []Decl{decl(a, "A", 1)},
			Ref{From: a, To: b, Rel: RelCall, Span: SpanOn(2, 1, 2)},
			Ref{From: a, To: b, Rel: RelCall, Span: SpanOn(2, 5, 6)}, // the same connection, another column
			Ref{From: a, To: hub, Rel: RelReference, Span: SpanOn(3, 1, 2)},
			Ref{From: a, To: ext, Rel: RelReference, Span: SpanOn(4, 1, 2)}),
		file("p/B.x", []Decl{decl(b, "B", 1)}, Ref{From: b, To: c, Rel: RelCall, Span: SpanOn(2, 1, 2)}),
		file("p/C.x", []Decl{decl(c, "C", 1)}, Ref{From: c, To: d, Rel: RelCall, Span: SpanOn(2, 1, 2)}),
		file("p/D.x", []Decl{decl(d, "D", 1)}),
		file("p/Hub.x", []Decl{decl(hub, "Hub", 1)},
			Ref{From: hub, To: c, Rel: RelReference, Span: SpanOn(2, 1, 2)}, Ref{From: hub, To: d, Rel: RelReference, Span: SpanOn(3, 1, 2)},
			Ref{From: hub, To: b, Rel: RelReference, Span: SpanOn(4, 1, 2)}, Ref{From: hub, To: a, Rel: RelReference, Span: SpanOn(5, 1, 2)}),
	} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	seed, _ := g.Node(a)
	summary := func(w *Walk) string {
		var parts []string
		for _, n := range w.Nodes {
			parts = append(parts, fmt.Sprintf("%s@%d", n.Name+strings.TrimPrefix(n.ID, "lang . . . "), n.Hop))
		}
		return fmt.Sprintf("%s; %d edges", strings.Join(parts, " "), len(w.Edges))
	}
	for _, tc := range []struct {
		opt  WalkOptions
		want string
	}{
		// X (no declaration), B and Hub at one hop, C and D at two; the call twice on line 2 once.
		{WalkOptions{Hops: 3, Skip: RelContains}, "Ap/A#@0 Xext/X#@-1 Bp/B#@1 Hubp/Hub#@1 Cp/C#@2 Dp/D#@2; 9 edges"},
		{WalkOptions{Hops: 1, Skip: RelContains}, "Ap/A#@0 Xext/X#@-1 Bp/B#@1 Hubp/Hub#@1; 4 edges"},
		// Hub (6 edges, its file's containment one) is listed and not walked past; B (5) is: D
		// comes through B and C, at three hops.
		{WalkOptions{Hops: 3, Skip: RelContains, HubDegree: 6}, "Ap/A#@0 Xext/X#@-1 Bp/B#@1 Hubp/Hub#@1 Cp/C#@2 Dp/D#@3; 8 edges"},
		// Containment followed: A's file is met too, and walked (a file is a node of its own).
		{WalkOptions{Hops: 1}, "Ap/A#@0 Xext/X#@-1 Bp/B#@1 Hubp/Hub#@1 A.xfile:p/A.x@1; 5 edges"},
	} {
		if got := summary(g.Walk([]Node{seed}, tc.opt)); got != tc.want {
			t.Errorf("Walk(%+v) = %s, want %s", tc.opt, got, tc.want)
		}
	}
	sameWalks(t, "plain", g, g, []string{a, b, hub, ext})
}
