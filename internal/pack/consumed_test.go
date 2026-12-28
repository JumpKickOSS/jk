package pack

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// keepConsumed keeps the wanted members' actions and what they consume, through a dependency or
// an input; a dependency's tests and its packaging no kept action reads go. What is made on demand is
// kept for its consumers alone, a member of another pack that depends on its own among them.
func TestKeepConsumed(t *testing.T) {
	act := func(id, member string, deps []string, inputs ...string) *PlannedAction {
		a := &PlannedAction{Action: protocol.Action{ID: id, Member: member, Deps: deps}}
		for _, in := range inputs {
			a.Inputs = append(a.Inputs, protocol.Input{Action: in})
		}
		return a
	}
	plan := func() map[string]*PlannedAction {
		as := []*PlannedAction{
			act("lib:compile", "lib", nil),
			act("lib:compile-fixtures", "lib", nil, "lib:compile"),
			act("lib:compile-test", "lib", nil, "lib:compile", "lib:compile-fixtures"),
			act("lib:jar", "lib", []string{"lib:compile"}),
			act("core:compile", "core", nil, "lib:compile"),
			act("core:compile-test", "core", nil, "core:compile"),
			act("app:compile", "app", nil, "core:compile"),
			act("app:compile-test", "app", nil, "app:compile", "lib:compile-fixtures"),
			act("app:jar", "app", []string{"app:compile"}),
			act("other:compile", "other", nil),
			act("site:build", "site", nil),
			act("site:test", "site", []string{"site:build"}),
			act("docs:build", "docs", nil, "theme:build"),
			act("theme:build", "theme", nil),
			act("kit:build", "kit", nil),
			act("page:build", "page", nil),
			act("server:compile", "server", nil),
		}
		for _, a := range as {
			a.OnDemand = strings.HasSuffix(a.ID, ":build")
		}
		m := map[string]*PlannedAction{}
		for _, a := range as {
			m[a.ID] = a
		}
		return m
	}
	members := map[string]PlannedMember{
		"server": {Member: Member{Pack: "a"}, Read: protocol.MemberReadResult{DependsOn: []string{"page"}}},
		"site":   {Member: Member{Pack: "b"}, Read: protocol.MemberReadResult{DependsOn: []string{"docs"}}}, // its own pack names what it needs of docs
		"other":  {Member: Member{Pack: "a", Uses: []string{"kit"}}},
		"page":   {Member: Member{Pack: "b"}}, "docs": {Member: Member{Pack: "b"}}, "kit": {Member: Member{Pack: "a"}},
	}
	cases := []struct {
		name string
		want []string
		kept []string
	}{
		{"one member: its actions, the compiles and fixtures it reads", []string{"app"},
			[]string{"app:compile", "app:compile-test", "app:jar", "core:compile", "lib:compile", "lib:compile-fixtures"}},
		{"a dependency wanted too keeps its own tests", []string{"app", "lib"},
			[]string{"app:compile", "app:compile-test", "app:jar", "core:compile", "lib:compile", "lib:compile-fixtures", "lib:compile-test", "lib:jar"}},
		{"a member nothing else reads, and what its manifest uses", []string{"other"}, []string{"kit:build", "other:compile"}},
		{"an unknown member keeps nothing", []string{"nope"}, nil},
		{"on demand, for a dependency", []string{"site"}, []string{"site:build", "site:test"}},
		{"on demand, and nothing demands it", []string{"docs"}, nil},
		{"on demand, for a member of another pack that depends on its member", []string{"server"}, []string{"page:build", "server:compile"}},
		{"everything wanted: all but what nothing demands", nil, []string{"app:compile", "app:compile-test", "app:jar", "core:compile", "core:compile-test", "kit:build",
			"lib:compile", "lib:compile-fixtures", "lib:compile-test", "lib:jar", "other:compile", "page:build", "server:compile", "site:build", "site:test"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			as := plan()
			keepConsumed(as, c.want, func(m string) []string { return onOthers(members, m) })
			got := slices.Sorted(maps.Keys(as))
			if !slices.Equal(got, c.kept) {
				t.Errorf("kept %v, want %v", got, c.kept)
			}
		})
	}
}
