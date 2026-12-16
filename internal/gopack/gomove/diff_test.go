package gomove

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// applyHunks is a with each hunk's lines of a replaced by its lines of b.
func applyHunks(a, b []string, hs []hunk) []string {
	var out []string
	at := 0
	for _, h := range hs {
		out = append(out, a[at:h.a0]...)
		out = append(out, b[h.b0:h.b1]...)
		at = h.a1
	}
	return append(out, a[at:]...)
}

// The hunks turn the old lines into the new, in order and without overlap, each a real change,
// for fixed cases and random ones.
func TestDiffLines(t *testing.T) {
	cases := []struct{ a, b string }{
		{"", ""}, {"a", "a"}, {"a", "b"}, {"", "a b"}, {"a b", ""},
		{"a b c", "a x c"}, {"a b c d e", "a c e"}, {"a c e", "a b c d e"},
		{"x a b c", "a b c y"}, {"a b a b a", "b a b"},
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		gen := func() string {
			var w []string
			for range r.IntN(12) {
				w = append(w, string(rune('a'+r.IntN(4))))
			}
			return strings.Join(w, " ")
		}
		cases = append(cases, struct{ a, b string }{gen(), gen()})
	}
	for _, c := range cases {
		a, b := strings.Fields(c.a), strings.Fields(c.b)
		hs := diffLines(a, b)
		if got := applyHunks(a, b, hs); strings.Join(got, " ") != strings.Join(b, " ") {
			t.Fatalf("%q → %q: hunks %v give %q", c.a, c.b, hs, got)
		}
		last := -1
		for _, h := range hs {
			if h.a0 < last || h.a1 < h.a0 || h.b1 < h.b0 || h.a1 == h.a0 && h.b1 == h.b0 {
				t.Fatalf("%q → %q: bad hunks %v", c.a, c.b, hs)
			}
			last = h.a1
		}
	}
}
