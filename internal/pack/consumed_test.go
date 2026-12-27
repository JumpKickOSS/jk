package pack

import (
	"maps"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// keepConsumed keeps the wanted members' actions and what they consume, through a dependency or
// an input; a dependency's tests and its packaging no kept action reads go.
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
		}
		m := map[string]*PlannedAction{}
		for _, a := range as {
			m[a.ID] = a
		}
		return m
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
		{"a member nothing else reads", []string{"other"}, []string{"other:compile"}},
		{"an unknown member keeps nothing", []string{"nope"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			as := plan()
			keepConsumed(as, c.want)
			got := slices.Sorted(maps.Keys(as))
			if !slices.Equal(got, c.kept) {
				t.Errorf("kept %v, want %v", got, c.kept)
			}
		})
	}
}
