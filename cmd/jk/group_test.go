package main

import (
	"testing"
	"time"
)

func TestGroupTotal(t *testing.T) {
	for _, c := range []struct {
		name           string
		n              int
		failed, notRun []string
		want           string
	}{
		{"all passed", 3, nil, nil, "ex · 3 workspaces · 1.5s"},
		{"one", 1, nil, nil, "ex · 1 workspace · 1.5s"},
		{"failed", 3, []string{"b", "c"}, nil, "ex · 3 workspaces, 2 failed: b, c · 1.5s"},
		{"interrupted", 3, []string{"a"}, []string{"c"}, "ex · 3 workspaces, 1 failed: a; not run: c · 1.5s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := groupTotal("ex", c.n, c.failed, c.notRun, 1500*time.Millisecond); got != c.want {
				t.Errorf("groupTotal = %q, want %q", got, c.want)
			}
		})
	}
}

func TestGroupSelectOption(t *testing.T) {
	for verb, want := range map[string]string{"build": "members", "clean": "members", "explain": "member"} {
		if got := groupSelectOption(verb); got != want {
			t.Errorf("groupSelectOption(%s) = %s, want %s", verb, got, want)
		}
	}
}
