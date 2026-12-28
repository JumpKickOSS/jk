package tui

import (
	"testing"

	"jumpkick.build/jk/protocol"
)

// A test with parameters is a container named with their types, whose dots are not its own.
func TestTestName(t *testing.T) {
	for _, c := range []struct {
		container []string
		cs, want  string
	}{
		{[]string{"com.example.LeakTest"}, "fails", "LeakTest.fails"},
		{[]string{"com.example.LeakTest", "p(java.lang.String)"}, `p "abc"`, `p(java.lang.String).p "abc"`},
		{[]string{"com.example.LeakTest.p(java.lang.String, int[])"}, "[1]", "p(java.lang.String, int[]).[1]"},
		{[]string{"example.com/app/pkg"}, "TestA", "pkg.TestA"},
		{nil, "alone", "alone"},
	} {
		if got := testName(&protocol.TestID{Container: c.container, Case: c.cs}); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.container, c.cs, got, c.want)
		}
	}
}
