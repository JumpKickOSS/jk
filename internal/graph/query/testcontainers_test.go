package query

import (
	"slices"
	"testing"
)

// A test source is named as a selection takes it: by its top-level types when every declaration
// is inside one, else by its directory relative to its member. A helper type beside top-level
// test functions does not name it.
func TestTestContainers(t *testing.T) {
	for _, c := range []struct {
		name            string
		decls           []string
		memberDir, file string
		want            []string
	}{
		{"one type and its methods", []string{"lang . . . p/SqTest#", "lang . . . p/SqTest#grows()."}, ".", "p/test/SqTest.x",
			[]string{"p.SqTest"}},
		{"two top-level types, sorted", []string{"lang . . . p/B#", "lang . . . p/A#", "lang . . . p/A#x."}, ".", "p/AB.x",
			[]string{"p.A", "p.B"}},
		{"a nested namespace qualifies the type", []string{"lang . . . org/acme/FooTest#"}, ".", "src/FooTest.x",
			[]string{"org.acme.FooTest"}},
		{"a helper type beside a test function: the directory",
			[]string{"lang . . . q/TestGet().", "lang . . . q/fixture#", "lang . . . q/fixture#get()."}, ".", "q/q_test.x",
			[]string{"./q"}},
		{"a test function alone, in a member of its own", []string{"lang . . . q/TestGet()."}, "q", "q/q_test.x",
			[]string{"./."}},
		{"a subdirectory of a member", []string{"lang . . . q/sub/TestGet()."}, "q", "q/sub/s_test.x",
			[]string{"./sub"}},
		{"no declarations the graph holds: the directory", nil, ".", "a/b_test.x",
			[]string{"./a"}},
		{"locals and unparsable ids are ignored", []string{"local 3", "not a symbol", "lang . . . p/T#"}, ".", "p/T.x",
			[]string{"p.T"}},
		{"a file at the root of the root member", []string{"lang . . . TestRoot()."}, ".", "root_test.x",
			[]string{"./."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := TestContainers(c.decls, c.memberDir, c.file); !slices.Equal(got, c.want) {
				t.Errorf("TestContainers(%v, %q, %q) = %v, want %v", c.decls, c.memberDir, c.file, got, c.want)
			}
		})
	}
}
