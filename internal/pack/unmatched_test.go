package pack

import (
	"slices"
	"testing"
)

// A container stays unmatched only while every plan/actions call lists it: a call that cannot
// tell (lists none) keeps every container a member of its pack might hold.
func TestUnmatchedTestsFold(t *testing.T) {
	for _, c := range []struct {
		name  string
		calls [][]string
		want  []string
	}{
		{"one call", [][]string{{"a", "b"}}, []string{"a", "b"}},
		{"every call lists it", [][]string{{"a", "b"}, {"b", "a"}}, []string{"a", "b"}},
		{"one call found it", [][]string{{"a", "b"}, {"b"}}, []string{"b"}},
		{"a call that cannot tell", [][]string{{"a"}, nil, {"a"}}, []string{}},
		{"the first call cannot tell", [][]string{nil, {"a"}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for i, call := range c.calls {
				got = unmatchedTests(got, call, i == 0)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("unmatched %v, want %v", got, c.want)
			}
		})
	}
}
