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
			contains:    []string{"route:GET /r00  1 definition, 7 uses  srv/main.x:1", "    Client.call()  web/c00_00.x:4 (inferred)", "    Client.call()  web/c00_04.x:4 (inferred)", "    2 more: usages(address=\"route:GET /r00\")"},
			notContains: []string{"web/c00_05.x", "not shown"}},
		{name: "the listing's cap says how many places in how many anchors it left out", frags: routes(12, 4), kind: "route", glob: "*", anchors: 12, edges: 60,
			// 40 rows: ten anchors' four each; the last two anchors' eight rows are counted.
			contains:    []string{"route:GET /r09  1 definition, 4 uses  srv/main.x:10", "web/c09_03.x:4", "route:GET /r11  1 definition, 4 uses  srv/main.x:12", "8 places in 2 anchors not shown (at most 40 in a listing): usages(address=\"<anchor>\") names them."},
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

// Past its budget a listing is grouped, not cut: the anchors the sources define by their keys'
// leading segments (a route's path), each group with its counts and the address that lists it
// whole, a group of one by its id; the anchors only tests define by directory; and the budget
// that shows every one. Every anchor is in some group's count.
func TestAnchorsOfKindGrouped(t *testing.T) {
	srv := frag("srv/api.x", graph.Syntactic, "code")
	add := func(f *graph.Fragment, r string) {
		f.Anchors = append(f.Anchors, graph.AnchorFact{Kind: graph.AnchorRoute, Name: r, Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(len(f.Anchors) + 1)})
	}
	for i := range 30 {
		add(srv, fmt.Sprintf("GET /api/repos/{repo}/r%02d", i))
	}
	for i := range 12 {
		add(srv, fmt.Sprintf("POST /api/users/u%02d", i))
	}
	add(srv, "GET /healthz")
	add(srv, "GET /api/forges")
	add(srv, "POST /api/forges")
	mock := frag("srv/fixtures/mock.x", graph.Syntactic, "code")
	for i := range 5 {
		add(mock, fmt.Sprintf("GET /v4/projects/%d", i))
	}
	g := build(t, srv, mock)
	r := AnchorsOfKind(g, "route", "*")
	if len(r.Anchors) != 50 {
		t.Fatalf("%d anchors, want 50", len(r.Anchors))
	}
	text := r.Text(400)
	for _, s := range []string{
		"50 route anchors matching *: with their uses they take ~",
		"so they are grouped by path; each group's question lists it whole:",
		"  /api/repos/{}  30 routes, 0 uses (30 with none): usages(address=\"route:/api/repos/{}*\")",
		"  /api/users  12 routes, 0 uses (12 with none): usages(address=\"route:/api/users*\")",
		"  /api/forges  2 routes, 0 uses (2 with none): usages(address=\"route:/api/forges\")",
		"  route:GET /healthz  0 uses\n",
		"Defined only in tests or files that are no code: 5 routes, by directory: srv/fixtures 5.",
		"Every one of the 50 route anchors: raise the token budget to ",
	} {
		if !strings.Contains(text, s) {
			t.Errorf("grouped listing lacks %q:\n%s", s, text)
		}
	}
	if strings.Contains(text, "TRUNCATED") || strings.Contains(text, "r07") {
		t.Errorf("a grouped listing names no anchor of a group and is not cut:\n%s", text)
	}
	// The address a group gives lists that group whole.
	if got := AnchorsOfKind(g, "route", "/api/repos/{}*"); len(got.Anchors) != 30 {
		t.Errorf("route:/api/repos/{}* lists %d routes, want 30", len(got.Anchors))
	}
	if got, ok := Listing(g, "route:/api/forges"); !ok || len(got.Anchors) != 2 {
		t.Errorf("route:/api/forges lists %d routes, want 2", len(got.Anchors))
	}
	// Within its budget a listing is whole, the routes the sources define first.
	if whole := r.Text(20000); strings.Contains(whole, "grouped") || strings.Index(whole, "/v4/projects") < strings.Index(whole, "/healthz") {
		t.Errorf("a listing within its budget is whole, sources first:\n%s", whole)
	}
}

// A route's glob that starts at its path matches every method of it.
func TestRouteGlobByPath(t *testing.T) {
	g := build(t, shop()...)
	for glob, want := range map[string]int{"/api/orders*": 3, "/api/orders": 2, "/API/ORDERS/*": 1, "GET /api/*": 3, "/nothing*": 0} {
		if got := AnchorsOfKind(g, "route", glob); len(got.Anchors) != want {
			t.Errorf("route:%s lists %d routes, want %d", glob, len(got.Anchors), want)
		}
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

// shop is a server defining four routes, a client and a test requesting some, and a README's
// example: a use in a source is listed before one in a test, and one in a file that is no code
// last; a route nothing requests says what was searched.
func shop() []*graph.Fragment {
	srv := frag("srv/api.x", graph.Syntactic, "code")
	for i, r := range []string{"GET /api/orders", "POST /api/orders", "GET /api/orders/{id}", "GET /api/unused"} {
		srv.Anchors = append(srv.Anchors, graph.AnchorFact{Kind: graph.AnchorRoute, Name: r, Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(i + 1)})
	}
	use := func(p, kind string, reqs ...string) *graph.Fragment {
		f := frag(p, graph.Syntactic, kind)
		for i, r := range reqs {
			f.Mentions = append(f.Mentions, graph.Mention{Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute, Text: r, Span: graph.LineSpan(i + 3)})
		}
		return f
	}
	return []*graph.Fragment{srv,
		use("README.md", "document", "GET /api/orders"),
		use("web/test/orders.test.x", "code", "GET /api/orders", "POST /api/orders"),
		use("web/src/orders.x", "code", "GET /api/orders", "POST /api/orders", "GET /api/orders/7")}
}

func TestRouteListing(t *testing.T) {
	g := build(t, shop()...)
	for _, tc := range []struct {
		address string
		ok      bool
		want    string
	}{
		{"route:*", true, `4 route anchors matching *, each with where it is used:
A use marked (inferred) was matched by text and nothing checked it.
  route:GET /api/orders  1 definition, 3 uses  srv/api.x:1
    web/src/orders.x:3 (inferred)
    web/test/orders.test.x:3 (inferred)
    README.md:3 (inferred)
  route:GET /api/orders/{}  1 definition, 1 use  srv/api.x:3
    web/src/orders.x:5 (inferred)
  route:GET /api/unused  1 definition, 0 uses  srv/api.x:4
  route:POST /api/orders  1 definition, 2 uses  srv/api.x:2
    web/src/orders.x:4 (inferred)
    web/test/orders.test.x:4 (inferred)
0 uses: no use found in the 4 files the graph read (3 code).`},
		// A path alone is a request of any method; a concrete segment fits a variable.
		{"route:/api/orders", true, `No route is named /api/orders; a request of it reaches 2 routes, each with where it is used:
A use marked (inferred) was matched by text and nothing checked it.
  route:GET /api/orders  1 definition, 3 uses  srv/api.x:1
    web/src/orders.x:3 (inferred)
    web/test/orders.test.x:3 (inferred)
    README.md:3 (inferred)
  route:POST /api/orders  1 definition, 2 uses  srv/api.x:2
    web/src/orders.x:4 (inferred)
    web/test/orders.test.x:4 (inferred)`},
		{"route:GET /api/orders/7", true, `No route is named GET /api/orders/7; a request of it reaches 1 route, each with where it is used:
A use marked (inferred) was matched by text and nothing checked it.
  route:GET /api/orders/{}  1 definition, 1 use  srv/api.x:3
    web/src/orders.x:5 (inferred)`},
		{"route:GET /api/orders", false, ""}, // a route: its own usages answer
		{"route:DELETE /api/orders", false, ""},
		{"route:/nothing", false, ""},
		{"env:TOKEN", false, ""},
	} {
		r, ok := Listing(g, tc.address)
		if ok != tc.ok {
			t.Errorf("Listing(%q) ok = %v", tc.address, ok)
			continue
		}
		if got := r.Text(0); ok && got != tc.want {
			t.Errorf("Listing(%q):\n%s\nwant:\n%s", tc.address, got, tc.want)
		}
	}
	got := Usages(g, "route:GET /api/unused").Text(0)
	if !strings.Contains(got, "Nothing uses it: no use found in the 4 files the graph read (3 code).") {
		t.Errorf("an anchor nothing uses:\n%s", got)
	}
	got = Usages(g, "route:GET /api/orders").Text(0)
	if !strings.Contains(got, "used:\n  web/src/orders.x:3 (inferred)\n  web/test/orders.test.x:3 (inferred)\n  README.md:3 (inferred)\n") {
		t.Errorf("an anchor's uses, sources first:\n%s", got)
	}
}
