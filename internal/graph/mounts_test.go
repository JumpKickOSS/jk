package graph

import (
	"fmt"
	"slices"
	"testing"
)

// The mount table puts each scoped route at the paths its chain of mounts serves it at.
func TestMountsApply(t *testing.T) {
	route := func(name, scope string) AnchorFact {
		return AnchorFact{Kind: AnchorRoute, Name: name, Rel: RelDefines, Grade: Declared, Scope: scope}
	}
	tests := []struct {
		name   string
		mounts map[string][]MountFact
		route  AnchorFact
		want   []string
	}{
		{"not mounted", nil, route("GET /users", "users"), []string{"GET /users declared"}},
		{"no scope", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/api"}}}, route("GET /users", ""), []string{"GET /users declared"}},
		{"one mount", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/api/"}}}, route("GET /users/{}", "users"),
			[]string{"GET /api/users/{} declared"}},
		{"the router's root", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/users"}}}, route("GET /", "users"),
			[]string{"GET /users declared"}},
		{"a chain", map[string][]MountFact{"a": {{Scope: "users", Prefix: "users", Under: "api"}}, "b": {{Scope: "api", Prefix: "/v1"}}},
			route("POST /", "users"), []string{"POST /v1/users declared"}},
		{"a chain to a router nothing mounts", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/users", Under: "api"}}},
			route("GET /x", "users"), []string{"GET /users/x declared"}},
		{"two mounts", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/a"}}, "b": {{Scope: "users", Prefix: "/b"}}},
			route("GET /x", "users"), []string{"GET /a/x declared", "GET /b/x declared"}},
		{"a computed prefix", map[string][]MountFact{"a": {{Scope: "users", Unknown: true}}, "b": {{Scope: "users", Prefix: "/b"}}},
			route("GET /x", "users"), []string{"GET /b/x declared", "GET /x inferred"}},
		{"a computed prefix up the chain", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/u", Under: "api"}}, "b": {{Scope: "api", Unknown: true}}},
			route("GET /x", "users"), []string{"GET /x inferred"}},
		{"a fallback, overridden", map[string][]MountFact{"a": {{Scope: "m", Prefix: "", Under: "app", Fallback: true}}, "b": {{Scope: "m", Prefix: "/admin", Under: "app"}},
			"c": {{Scope: "app", Prefix: "/api"}}}, route("GET /x", "m"), []string{"GET /api/admin/x declared"}},
		{"a fallback alone", map[string][]MountFact{"a": {{Scope: "m", Prefix: "", Under: "app", Fallback: true}}, "c": {{Scope: "app", Prefix: "/api"}}},
			route("GET /x", "m"), []string{"GET /api/x declared"}},
		{"a cycle", map[string][]MountFact{"a": {{Scope: "x", Prefix: "/a", Under: "y"}}, "b": {{Scope: "y", Prefix: "/b", Under: "x"}}},
			route("GET /r", "x"), []string{"GET /r inferred"}},
		{"the same mount twice", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/a"}, {Scope: "users", Prefix: "/a"}}, "b": {{Scope: "users", Prefix: "/a/"}}},
			route("GET /x", "users"), []string{"GET /a/x declared"}},
		{"the root of a router at the root", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/"}}}, route("GET /", "users"),
			[]string{"GET / declared"}},
		{"another kind", map[string][]MountFact{"a": {{Scope: "users", Prefix: "/api"}}},
			AnchorFact{Kind: AnchorEnv, Name: "X", Rel: RelUses, Grade: Declared, Scope: "users"}, []string{"X declared"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMounts()
			for u, ms := range tt.mounts {
				m.Put(u, ms)
			}
			f := &Fragment{Unit: "r.ts", Files: []File{{Path: "r.ts"}}, Anchors: []AnchorFact{tt.route}}
			var got []string
			for _, a := range m.Apply(f).Anchors {
				got = append(got, a.Name+" "+a.Grade.String())
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if len(f.Anchors) != 1 || f.Anchors[0] != tt.route {
				t.Errorf("Apply changed its argument: %+v", f.Anchors)
			}
		})
	}
}

// Put and Remove name the keys whose prefixes may change: those a unit's mounts name, before and
// after, and the keys mounted under them.
func TestMountsAffected(t *testing.T) {
	m := NewMounts()
	if got := m.Put("b", []MountFact{{Scope: "users", Prefix: "/u", Under: "api"}}); !slices.Equal(got, []string{"users"}) {
		t.Errorf("first mount: %q", got)
	}
	if got := m.Put("a", []MountFact{{Scope: "api", Prefix: "/v1"}}); !slices.Equal(got, []string{"api", "users"}) {
		t.Errorf("the mount above it: %q", got)
	}
	if got := m.Put("a", []MountFact{{Scope: "api", Prefix: "/v1", Span: LineSpan(9)}}); got != nil {
		t.Errorf("the same mount elsewhere in the file: %q", got)
	}
	if got := m.Put("a", []MountFact{{Scope: "admin", Prefix: "/x"}}); !slices.Equal(got, []string{"admin", "api", "users"}) {
		t.Errorf("a mount replaced: %q", got)
	}
	if got := m.Remove("b"); !slices.Equal(got, []string{"users"}) {
		t.Errorf("removed: %q", got)
	}
	if got := fmt.Sprint(len(m.byScope), len(m.byUnit)); got != "1 1" {
		t.Errorf("left: %s", got)
	}
}

// Apply rewrites the mounted routes of a fragment and leaves its other anchors as they are, in
// their order.
func TestMountsApplyKeepsTheOthers(t *testing.T) {
	m := NewMounts()
	m.Put("a", []MountFact{{Scope: "users", Prefix: "/api"}})
	f := &Fragment{Unit: "r.ts", Files: []File{{Path: "r.ts"}}, Anchors: []AnchorFact{
		{Kind: AnchorRoute, Name: "GET /a", Grade: Declared},
		{Kind: AnchorRoute, Name: "GET /b", Grade: Declared, Scope: "users"},
		{Kind: AnchorRoute, Name: "GET /c", Grade: Declared},
		{Kind: AnchorRoute, Name: "GET /d", Grade: Declared, Scope: "users"},
	}}
	var got []string
	for _, a := range m.Apply(f).Anchors {
		got = append(got, a.Name)
	}
	if want := []string{"GET /a", "GET /api/b", "GET /c", "GET /api/d"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A request passed to a client wrapper another file defines is put under the wrapper's prefix,
// through the wrappers it is handed on to, with the method the wrapper fixes (else the caller's);
// one no wrapper resolves, or a wrapper whose prefix is computed past its start, links nothing.
// A route's mount is not a client's, nor the other way round.
func TestMountsApplyClients(t *testing.T) {
	req := func(text, scope string) RequestFact { return RequestFact{Text: text, Scope: scope} }
	tests := []struct {
		name    string
		mounts  map[string][]MountFact
		request RequestFact
		want    []string
	}{
		{"no wrapper", nil, req("* /orders", "ts:src/http#HttpClient.get#0"), nil},
		{"a router's mount is no wrapper", map[string][]MountFact{"a": {{Scope: "k#0", Prefix: "/api"}}}, req("* /orders", "k#0"), nil},
		{"a wrapper fixing its method", map[string][]MountFact{"a": {{Scope: "k#0", Prefix: "/api", Method: "GET", Client: true}}},
			req("* /orders/{}", "k#0"), []string{"GET /api/orders/{}"}},
		{"the caller's method", map[string][]MountFact{"a": {{Scope: "k#1", Client: true}}}, req("POST /orders", "k#1"), []string{"POST /orders"}},
		{"a chain", map[string][]MountFact{"a": {{Scope: "get#0", Method: "GET", Under: "request#1", Client: true}},
			"b": {{Scope: "request#1", Prefix: "/api", Client: true}}}, req("* /orders", "get#0"), []string{"GET /api/orders"}},
		{"a chain whose end fixes the method", map[string][]MountFact{"a": {{Scope: "items#0", Prefix: "/items", Under: "get#0", Client: true}},
			"b": {{Scope: "get#0", Prefix: "/api", Method: "GET", Client: true}}}, req("* /x", "items#0"), []string{"GET /api/items/x"}},
		{"a chain to no wrapper", map[string][]MountFact{"a": {{Scope: "get#0", Method: "GET", Under: "request#1", Client: true}}},
			req("* /orders", "get#0"), nil},
		{"a computed prefix", map[string][]MountFact{"a": {{Scope: "k#0", Unknown: true, Client: true}}}, req("GET /orders", "k#0"), nil},
		{"two wrappers of one key", map[string][]MountFact{"a": {{Scope: "k#0", Prefix: "/v1", Client: true}}, "b": {{Scope: "k#0", Prefix: "/v2", Method: "PUT", Client: true}}},
			req("* /x", "k#0"), []string{"* /v1/x", "PUT /v2/x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMounts()
			for unit, ms := range tt.mounts {
				m.Put(unit, ms)
			}
			f := m.Apply(&Fragment{Unit: "u", Requests: []RequestFact{tt.request}})
			if len(f.Requests) != 0 {
				t.Errorf("requests are left: %+v", f.Requests)
			}
			var got []string
			for _, x := range f.Mentions {
				if x.Kind != MentionAnchor || x.AnchorKind != AnchorRoute || x.Rel != RelUses {
					t.Errorf("not a route request: %+v", x)
				}
				got = append(got, x.Text)
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	// A wrapper's change names the keys of the requests it resolves, and of its callers' chains.
	m := NewMounts()
	m.Put("http.ts", []MountFact{{Scope: "request#1", Prefix: "/api", Client: true}})
	m.Put("api.ts", []MountFact{{Scope: "get#0", Under: "request#1", Method: "GET", Client: true}})
	if got := m.Put("http.ts", []MountFact{{Scope: "request#1", Prefix: "/v2", Client: true}}); !slices.Equal(got, []string{"get#0", "request#1"}) {
		t.Errorf("Put = %v, want get#0 and request#1", got)
	}
}

// A linker given a request through a client wrapper that no mount table resolved links nothing.
func TestLinkerDropsUnresolvedClientRequests(t *testing.T) {
	l := NewLinker("t")
	for _, f := range []*Fragment{
		{Unit: "server.go", Tier: Syntactic, Extractor: "x", Version: "1", Files: []File{{Path: "server.go", Digest: "a", Kind: "code"}},
			Anchors: []AnchorFact{{Kind: AnchorRoute, Name: "GET /orders", Rel: RelDefines, Grade: Declared, Span: SpanOn(1, 1, 2)}}},
		{Unit: "client.ts", Tier: Syntactic, Extractor: "x", Version: "1", Files: []File{{Path: "client.ts", Digest: "b", Kind: "code"}},
			Requests: []RequestFact{{Text: "* /orders", Scope: "k#0", Span: SpanOn(1, 1, 2)}}},
	} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	if occ := l.Graph().Occurrences("route:GET /orders"); len(occ) != 1 {
		t.Errorf("occurrences %v, want only the definition", occ)
	}
}
