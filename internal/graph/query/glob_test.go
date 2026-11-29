package query

import (
	"math/rand/v2"
	"testing"
)

// refGlob is the memoised rune matcher globMatch replaced.
func refGlob(glob, name string) bool {
	g, n := []rune(glob), []rune(name)
	memo := map[[2]int]bool{}
	var match func(i, j int) bool
	match = func(i, j int) bool {
		if v, ok := memo[[2]int{i, j}]; ok {
			return v
		}
		var ok bool
		switch {
		case i == len(g):
			ok = j == len(n)
		case g[i] == '*':
			ok = match(i+1, j) || j < len(n) && match(i, j+1)
		case j < len(n) && (g[i] == '?' || g[i] == n[j]):
			ok = match(i+1, j+1)
		}
		memo[[2]int{i, j}] = ok
		return ok
	}
	return match(0, 0)
}

func TestGlobMatchReference(t *testing.T) {
	fixed := [][2]string{{"*", ""}, {"*", "abc"}, {"a*", "abc"}, {"*c", "abc"}, {"a?c", "abc"}, {"a?c", "aéc"},
		{"*é*", "xéy"}, {"??", "é"}, {"?", "é"}, {"a*b*c", "aXbYbZc"}, {"a*b*c", "aXbYbZ"}, {"**", "x"}, {"*?", ""},
		{"mcp*tool", "mcptool"}, {"*tool", "mcptooltool"}, {"abc", "abc"}, {"abc", "abd"}}
	for _, c := range fixed {
		if got, want := globMatch(c[0], c[1]), refGlob(c[0], c[1]); got != want {
			t.Errorf("globMatch(%q, %q) = %v, want %v", c[0], c[1], got, want)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	alpha := []rune("ab*?é")
	nameAlpha := []rune("abé")
	gen := func(a []rune, n int) string {
		out := make([]rune, r.IntN(n))
		for i := range out {
			out[i] = a[r.IntN(len(a))]
		}
		return string(out)
	}
	for range 20000 {
		g, n := gen(alpha, 7), gen(nameAlpha, 8)
		if got, want := globMatch(g, n), refGlob(g, n); got != want {
			t.Fatalf("globMatch(%q, %q) = %v, want %v", g, n, got, want)
		}
	}
}
