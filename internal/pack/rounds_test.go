package pack

import (
	"maps"
	"reflect"
	"slices"
	"testing"
)

// planRounds plans a pack's members in one call unless they interleave with another pack's, and
// then names the ones that come later.
func TestPlanRounds(t *testing.T) {
	cases := []struct {
		name   string
		byPack map[string][]string
		deps   map[string][]string
		want   []planCall
		left   []string
	}{
		{
			name:   "one pack",
			byPack: map[string][]string{"a": {"x", "y"}},
			deps:   map[string][]string{"y": {"x"}},
			want:   []planCall{{pack: "a", members: []string{"x", "y"}}},
		},
		{
			// hotel-reservations: rest (java) depends on frontend (node); contract, core and service
			// need nothing of node's. Java waits so its five members are planned together.
			name:   "a member reaching another pack waits with its pack",
			byPack: map[string][]string{"java": {".", "contract", "core", "rest", "service"}, "node": {"frontend"}},
			deps:   map[string][]string{"rest": {"contract", "service", "frontend"}, "service": {"contract", "core"}},
			want: []planCall{
				{pack: "node", members: []string{"frontend"}},
				{pack: "java", members: []string{".", "contract", "core", "rest", "service"}},
			},
		},
		{
			name:   "interleaved packs split, naming who comes later",
			byPack: map[string][]string{"a": {"a1", "a2"}, "b": {"b1"}},
			deps:   map[string][]string{"b1": {"a1"}, "a2": {"b1"}},
			want: []planCall{
				{pack: "a", members: []string{"a1"}, later: []string{"a2"}},
				{pack: "b", members: []string{"b1"}},
				{pack: "a", members: []string{"a2"}},
			},
		},
		{
			name:   "independent packs, one call each",
			byPack: map[string][]string{"a": {"a1"}, "b": {"b1", "b2"}},
			want:   []planCall{{pack: "a", members: []string{"a1"}}, {pack: "b", members: []string{"b1", "b2"}}},
		},
		{
			name:   "a cycle across packs is left",
			byPack: map[string][]string{"a": {"a1", "a3"}, "b": {"b1"}},
			deps:   map[string][]string{"a1": {"b1"}, "b1": {"a1"}},
			want:   []planCall{{pack: "a", members: []string{"a3"}, later: []string{"a1"}}},
			left:   []string{"a1", "b1"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			calls, left := planRounds(slices.Sorted(maps.Keys(c.byPack)), c.byPack, c.deps)
			if !reflect.DeepEqual(calls, c.want) || !reflect.DeepEqual(left, c.left) {
				t.Fatalf("calls %+v left %v, want %+v left %v", calls, left, c.want, c.left)
			}
		})
	}
}
