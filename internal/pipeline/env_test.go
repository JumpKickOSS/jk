package pipeline

import (
	"slices"
	"testing"
)

func TestJobEnv(t *testing.T) {
	cases := []struct {
		name     string
		sent     map[string]string
		fallback []string
		lookup   string
		want     string
		set      bool
	}{
		{"the client's value", map[string]string{"GOFLAGS": "-tags=foo"}, []string{"GOFLAGS=-tags=bar"}, "GOFLAGS", "-tags=foo", true},
		{"unset by the client though jkd has it", map[string]string{"PATH": "/bin"}, []string{"GOFLAGS=-tags=bar"}, "GOFLAGS", "", false},
		{"no environment sent: jkd's minimal one", nil, []string{"PATH=/bin", "HOME=/h"}, "HOME", "/h", true},
		{"set and empty", map[string]string{"GOFLAGS": ""}, nil, "GOFLAGS", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newJobEnv(c.sent, c.fallback)
			v, ok := e.lookup(c.lookup)
			if v != c.want || ok != c.set {
				t.Fatalf("lookup(%s) = %q, %v; want %q, %v", c.lookup, v, ok, c.want, c.set)
			}
			for _, kv := range e.environ() {
				if k, val, _ := cut(kv); k == c.lookup && (!c.set || val != c.want) {
					t.Fatalf("environ has %q where lookup says %q, %v", kv, v, ok)
				}
			}
			if !slices.IsSorted(e.environ()) {
				t.Fatal("environ not sorted")
			}
		})
	}
}

func cut(kv string) (string, string, bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return kv, "", false
}
