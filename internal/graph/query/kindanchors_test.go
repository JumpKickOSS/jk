package query

import (
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func TestKindGlob(t *testing.T) {
	for _, tc := range []struct {
		address, kind, glob string
		ok                  bool
	}{
		{"route:*", "route", "*", true},
		{" env:SHOP_* ", "env", "SHOP_*", true},
		{"route:GET /api/?", "route", "GET /api/?", true},
		{"env:TOKEN", "", "", false},  // one anchor, not a listing
		{"file:*.go", "", "", false},  // not an anchor kind
		{"Shop.*", "", "", false},     // a declaration's glob
		{"nonsense:*", "", "", false}, // a kind ParseAnchor does not take
		{"route", "", "", false},
	} {
		kind, glob, ok := KindGlob(tc.address)
		if kind != tc.kind || glob != tc.glob || ok != tc.ok {
			t.Errorf("KindGlob(%q) = %q, %q, %v; want %q, %q, %v", tc.address, kind, glob, ok, tc.kind, tc.glob, tc.ok)
		}
	}
}

// routes is a server file defining n routes and, per route, uses client files each requesting
// it, a client's request held by a declaration (Client.call()).
func routes(n, uses int) []*graph.Fragment {
	srv := frag("srv/main.x", graph.Syntactic, "code")
	var out []*graph.Fragment
	for i := range n {
		route := fmt.Sprintf("GET /r%02d", i)
		srv.Anchors = append(srv.Anchors, graph.AnchorFact{Kind: graph.AnchorRoute, Name: route, Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(i + 1)})
		for j := range uses {
			p := fmt.Sprintf("web/c%02d_%02d.x", i, j)
			f := frag(p, graph.Syntactic, "code")
			sym := "lang . . . " + strings.TrimSuffix(p, ".x") + "/Client#call()."
			f.Decls = []graph.Decl{{Symbol: sym, Kind: graph.KindMethod, Name: "call", Span: graph.SpanOn(2, 3, 7)}}
			f.Anchors = []graph.AnchorFact{{From: sym, Kind: graph.AnchorRoute, Name: route, Rel: graph.RelUses, Grade: graph.Inferred, Span: graph.LineSpan(4)}}
			out = append(out, f)
		}
	}
	return append(out, srv)
}

func TestAnchorsOfKind(t *testing.T) {
	for _, tc := range []struct {
		name        string
		frags       []*graph.Fragment
		kind, glob  string
		want        string // the whole text, when set
		contains    []string
		notContains []string
		anchors     int
		edges       int
	}{
		{name: "a use held by a declaration, and a definition file", frags: fixture(false), kind: "env", glob: "*", anchors: 1, edges: 2,
			want: `1 env anchor matching *, each with where it is used:
A use marked (inferred) was matched by text and nothing checked it.
  env:TOKEN  1 definition, 1 use  app.env:1
    Cart.checkout()  a/Cart.x:7 (inferred)`},
		{name: "case ignored, by key", frags: fixture(false), kind: "env", glob: "tok*", anchors: 1, edges: 2,
			contains: []string{"env:TOKEN  1 definition, 1 use  app.env:1"}},
		{name: "nothing matches", frags: fixture(false), kind: "route", glob: "*", want: "0 route anchors matching *."},
		{name: "an anchor past its own cap says how many more", frags: routes(1, 7), kind: "route", glob: "*", anchors: 1, edges: 8,
			contains:    []string{"route:GET /r00  1 definition, 7 uses  srv/main.x:1", "    Client.call()  web/c00_00.x:4 (inferred)", "    Client.call()  web/c00_04.x:4 (inferred)", "    2 more: usages(address=route:GET /r00)"},
			notContains: []string{"web/c00_05.x", "not shown"}},
		{name: "the listing's cap says how many places in how many anchors it left out", frags: routes(12, 4), kind: "route", glob: "*", anchors: 12, edges: 60,
			// 40 rows: ten anchors' four each; the last two anchors' eight rows are counted.
			contains:    []string{"route:GET /r09  1 definition, 4 uses  srv/main.x:10", "web/c09_03.x:4", "route:GET /r11  1 definition, 4 uses  srv/main.x:12", "8 places in 2 anchors not shown (at most 40 in a listing): usages(address=<anchor>) names them."},
			notContains: []string{"web/c10_00.x", "web/c11_00.x"}},
		{name: "the cap falls inside an anchor", frags: routes(9, 5), kind: "route", glob: "*", anchors: 9, edges: 54,
			contains: []string{"web/c07_04.x", "route:GET /r08  1 definition, 5 uses", "5 places in 1 anchor not shown"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := AnchorsOfKind(build(t, tc.frags...), tc.kind, tc.glob)
			text := r.Text(0)
			if tc.want != "" && text != tc.want {
				t.Errorf("text:\n%s\nwant:\n%s", text, tc.want)
			}
			for _, s := range tc.contains {
				if !strings.Contains(text, s) {
					t.Errorf("text lacks %q:\n%s", s, text)
				}
			}
			for _, s := range tc.notContains {
				if strings.Contains(text, s) {
					t.Errorf("text has %q:\n%s", s, text)
				}
			}
			if len(r.Anchors) != tc.anchors || len(r.Edges) != tc.edges {
				t.Errorf("%d anchors, %d edges; want %d, %d", len(r.Anchors), len(r.Edges), tc.anchors, tc.edges)
			}
		})
	}
}

// Under a small budget the listing is cut and says so.
func TestAnchorsOfKindBudget(t *testing.T) {
	text := AnchorsOfKind(build(t, routes(12, 4)...), "route", "*").Text(60)
	if !strings.HasPrefix(text, "[!] TRUNCATED: showing") || !strings.Contains(text, "Narrow the glob.") {
		t.Errorf("a cut listing must say so:\n%s", text)
	}
}

// find and usages agree on a kind's address: find lists the anchors usages lists ("route:*",
// by key or display name, case ignored), an anchor's id finds that anchor, and a plain glob still
// matches anchors by display name only.
func TestFindAnchorsAsUsagesLists(t *testing.T) {
	g := build(t, routes(3, 1)...)
	for _, tc := range []struct {
		pattern string
		want    int
	}{
		{"route:*", 3},
		{"route:get /r0?", 3},
		{"route:GET /r01", 1},
		{"route:*r02", 1},
		{"env:*", 0},
		{"GET /r0*", 3},
		{"route:nothing*", 0},
	} {
		f := Find(g, tc.pattern)
		k, glob, isKind := KindGlob(tc.pattern)
		if len(f.Anchors) != tc.want {
			t.Errorf("find %q: %d anchors, want %d", tc.pattern, len(f.Anchors), tc.want)
		}
		if isKind {
			if u := AnchorsOfKind(g, k, glob); len(u.Anchors) != len(f.Anchors) {
				t.Errorf("find %q: %d anchors, usages lists %d", tc.pattern, len(f.Anchors), len(u.Anchors))
			}
		}
	}
}
