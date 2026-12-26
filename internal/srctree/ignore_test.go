package srctree

import (
	"path"
	"strings"
	"testing"
)

// refMatch is the plain recursive matcher the compiled rules replace: every part through
// path.Match, ** trying every split.
func refMatch(pat, p []string) bool {
	if len(pat) == 0 {
		return len(p) == 0
	}
	if pat[0] == "**" {
		if len(pat) == 1 {
			return len(p) > 0 // at the end, one or more
		}
		return refMatch(pat[1:], p) || len(p) > 0 && refMatch(pat, p[1:])
	}
	if len(p) == 0 {
		return false
	}
	if ok, _ := path.Match(pat[0], p[0]); !ok {
		return false
	}
	return refMatch(pat[1:], p[1:])
}

func refRule(line string) []string {
	anchored := strings.Contains(strings.TrimRight(line, "/"), "/")
	segs := strings.Split(strings.TrimPrefix(strings.TrimRight(line, "/"), "/"), "/")
	if !anchored {
		segs = append([]string{"**"}, segs...)
	}
	return segs
}

// The compiled segments decide exactly as path.Match on every part did.
func TestIgnoreSegsMatchReference(t *testing.T) {
	rules := []string{"target", "build/", "*.class", "*~", "hs_err_pid*", "**/src/main/**/build/",
		"docs/**/draft.md", "/out", "a/*/c", "a/**", "**/x", "*", "?.md", "[ab].txt", "foo*bar",
		"a/**/**/b", "clients/vscode/node_modules/", "**", "x/**/y/**/z", `\#lit`}
	paths := []string{"target", "a/target", "build", "x/build/y", "src/main/build", "m/src/main/java/build",
		"Foo.class", "a/b/Foo.class", "f~", "hs_err_pid12.log", "docs/draft.md", "docs/a/b/draft.md",
		"out", "a/out", "a/b/c", "a/b/b/c", "a", "a/x", "x", "x/y", "a.md", "ab.md", "b.txt", "c.txt",
		"foobar", "fooXbar", "a/b", "a/q/r/b", "clients/vscode/node_modules", "x/q/y/r/z", "x/y/z", "#lit"}
	for _, line := range rules {
		g := parseGitignore(line)
		if len(g) != 1 {
			t.Fatalf("%q: %d rules", line, len(g))
		}
		ref := refRule(strings.TrimPrefix(line, `\`))
		for _, p := range paths {
			parts := strings.Split(p, "/")
			if got, want := segsMatch(g[0].segs, parts), refMatch(ref, parts); got != want {
				t.Errorf("rule %q, path %q: %v, want %v", line, p, got, want)
			}
		}
	}
}

func TestGitignore(t *testing.T) {
	g := parseGitignore("# comment\n\n/build\ngen/\n*.log\n!keep.log\ndocs/**/draft.md\n")
	tests := []struct {
		rel  string
		dir  bool
		want bool
	}{
		{"build", true, true},
		{"sub/build", true, false}, // anchored
		{"gen", true, true},
		{"x/gen", true, true},
		{"gen", false, false}, // dir-only pattern, a file named gen
		{"a.log", false, true},
		{"deep/b.log", false, true},
		{"keep.log", false, false}, // negated
		{"docs/a/b/draft.md", false, true},
		{"docs/draft.md", false, true},
		{"src/main.go", false, false},
	}
	for _, tt := range tests {
		if got := g.match(tt.rel, tt.dir); got != tt.want {
			t.Errorf("match(%q, dir=%v) = %v, want %v", tt.rel, tt.dir, got, tt.want)
		}
	}
}

func BenchmarkIgnoresMatch(b *testing.B) {
	ig := Ignores{}
	ig.Add(".", "target/\n.gradle/\nbuild/\n!**/src/main/**/build/\n!**/src/test/**/build/\n*.class\n*.jar\n*.war\nhs_err_pid*\n*.vsix\nclients/vscode/node_modules/\n.idea/\n*.iml\nout/\nbin/\n.DS_Store\n*.swp\n*~\n*.log\n.env\n")
	p := "server/pack-host/src/main/java/cc/jumpkick/pack/host/PackHostMain.java"
	for b.Loop() {
		ig.Match(p, false)
		ig.Match("server/pack-host/src/main/java/cc/jumpkick/pack", true)
	}
}
