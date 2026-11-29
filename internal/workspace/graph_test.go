package workspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestGraph(t *testing.T) {
	cases := []struct {
		name    string
		nodes   []string
		edges   map[string][]string
		order   []string
		wantErr string
	}{
		{"declared order when free", []string{"a", "b", "c"}, nil, []string{"a", "b", "c"}, ""},
		{"prerequisites first", []string{"app", "lib", "util"}, map[string][]string{"app": {"util", "lib"}, "lib": {"util"}}, []string{"util", "lib", "app"}, ""},
		{"a cycle names its members in order", []string{"a", "b", "c"}, map[string][]string{"a": {"b"}, "b": {"c"}, "c": {"a"}}, nil, "dependency cycle: a → b → c → a"},
		{"a self loop", []string{"a"}, map[string][]string{"a": {"a"}}, nil, "dependency cycle: a → a"},
		{"an unknown node", []string{"a"}, map[string][]string{"a": {"z"}}, nil, "a depends on z, which is not a member"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g, err := NewGraph(c.nodes, c.edges)
			if c.wantErr != "" {
				if err == nil || err.Error() != c.wantErr {
					t.Fatalf("got %v, want %s", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(c.order) > 0 && !reflect.DeepEqual(g.Order(), c.order) {
				t.Fatalf("order %v", g.Order())
			}
		})
	}
	g, _ := NewGraph([]string{"app", "lib", "util", "other"}, map[string][]string{"app": {"util", "lib"}, "lib": {"util"}})
	if got := strings.Join(g.Order(), " "); got != "util lib app other" {
		t.Fatalf("order %s", got)
	}
	if got := g.Closure([]string{"lib"}); !reflect.DeepEqual(got, []string{"util", "lib"}) {
		t.Fatalf("closure %v", got)
	}
	if got := g.Deps("app"); !reflect.DeepEqual(got, []string{"lib", "util"}) {
		t.Fatalf("deps in declared order %v", got)
	}
	if got := g.Dependents([]string{"util"}); !reflect.DeepEqual(got, []string{"app", "lib"}) {
		t.Fatalf("dependents %v", got)
	}
}
