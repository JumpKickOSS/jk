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
