package graph

import "testing"

// A compiled rule decides as the rule does.
func TestRuleCompiledMatchesRule(t *testing.T) {
	rules := []Rule{{Glob: "*.java"}, {Glob: "*.YML", Fold: true}, {Glob: "Dockerfile"}, {Glob: "dockerfile", Fold: true},
		{Glob: ".github/workflows/*.yml"}, {Glob: "*.[ch]"}, {Glob: "jk.toml", Match: func(p string) bool { return p != "x/jk.toml" }},
		{Glob: "*"}, {Glob: "Make*"}, {Match: func(p string) bool { return len(p) > 3 }}}
	paths := []string{"A.java", "a/B.java", "a/b.JAVA", "x.yml", "x.Yml", "a/X.YML", "Dockerfile", "a/DOCKERFILE", "dockerfile",
		".github/workflows/ci.yml", "a/.github/workflows/ci.yml", "c.h", "c.c", "c.cc", "jk.toml", "x/jk.toml", "y/jk.toml",
		"Makefile", "", "a/", ".java", "java", "ſ.yml"}
	for _, r := range rules {
		m := r.compiled()
		for _, p := range paths {
			if got, want := m(p), r.matches(p); got != want {
				t.Errorf("rule %+v, path %q: compiled %v, rule %v", r.Glob, p, got, want)
			}
		}
	}
}
