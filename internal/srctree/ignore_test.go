package srctree

import (
	"os"
	"path"
	"path/filepath"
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
			if got, want := g[0].segs.Match(parts), refMatch(ref, parts); got != want {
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

// The rules that decide about a directory are its git checkout's, from the top down, whether or
// not it exists; outside a checkout, the project's.
func TestIgnoresAt(t *testing.T) {
	for _, c := range []struct {
		name, at string
		files    map[string]string
		want     bool
	}{
		{"by name", "app/web/dist", map[string]string{".git/HEAD": "", ".gitignore": "dist/\n"}, true},
		{"what is inside, a file taken back", "app/web/dist", map[string]string{".git/HEAD": "", "app/.gitignore": "web/dist/*\n!web/dist/.gitkeep\n"}, true},
		{"its own ignore file", "app/web/dist", map[string]string{".git/HEAD": "", "app/web/dist/.gitignore": "*\n!.gitignore\n"}, true},
		{"the exclude file", "app/web/dist", map[string]string{".git/HEAD": "", ".git/info/exclude": "/app/web/dist\n"}, true},
		{"some files", "app/web/dist", map[string]string{".git/HEAD": "", ".gitignore": "*.map\n"}, false},
		{"committed", "app/web/dist", map[string]string{".git/HEAD": ""}, false},
		{"above the checkout", "app/web/dist", map[string]string{".gitignore": "dist/\n", "app/.git/HEAD": ""}, false},
		{"in no checkout", "app/web/dist", map[string]string{".gitignore": "x\n", "app/.gitignore": "dist/\n"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir := tree(t, c.files)
			ign, rel := IgnoresAt(filepath.Join(dir, "app"), filepath.Join(dir, filepath.FromSlash(c.at)))
			if got := ign.Holds(rel); got != c.want {
				t.Errorf("Holds(%q) = %v, want %v", rel, got, c.want)
			}
		})
	}
}

// A project below the top of a git checkout has the rules of the ignore files above it, each from its
// own directory, and its own decide after them.
func TestAbove(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // the ignored of the paths below
	}{
		{"by name", map[string]string{".git/HEAD": "", ".gitignore": "dist/\n"}, "dist/a.js sub/dist/b.js"},
		{"by path from the top", map[string]string{".git/HEAD": "", ".gitignore": "/app/web/dist\n/dist\nweb/dist\n"}, "dist/a.js"},
		{"by path from between", map[string]string{".git/HEAD": "", "app/.gitignore": "/web/dist/\n"}, "dist/a.js"},
		{"across directories", map[string]string{".git/HEAD": "", ".gitignore": "app/**/*.log\n"}, "x.log"},
		{"the exclude file", map[string]string{".git/HEAD": "", ".git/info/exclude": "x.log\n"}, "x.log"},
		{"a file taken back between", map[string]string{".git/HEAD": "", ".gitignore": "*.log\ndist/\n", "app/.gitignore": "!x.log\n"}, "dist/a.js sub/dist/b.js"},
		{"the project takes it back", map[string]string{".git/HEAD": "", ".gitignore": "*.log\n", "app/web/.gitignore": "!x.log\n"}, ""},
		{"above the checkout", map[string]string{".gitignore": "dist/\n", "app/.git/HEAD": ""}, ""},
		{"the project is the checkout", map[string]string{".gitignore": "dist/\n", "app/web/.git/HEAD": ""}, ""},
		{"in no checkout", map[string]string{".gitignore": "dist/\n"}, ""},
		{"the project itself is ignored", map[string]string{".git/HEAD": "", ".gitignore": "/app/\n*.log\n"}, ""},
		{"all is ignored", map[string]string{".git/HEAD": "", ".gitignore": "*\n"}, ""},
		{"all in it is ignored", map[string]string{".git/HEAD": "", ".gitignore": "app/web/**\n"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, dir := tree(t, c.files)
			root := filepath.Join(dir, "app", "web")
			paths := []string{"dist/a.js", "sub/dist/b.js", "x.log", "src/main.ts"}
			for _, p := range paths {
				write(t, filepath.Join(root, filepath.FromSlash(p)), "x\n")
			}
			ign := Above(root)
			if b, err := os.ReadFile(filepath.Join(root, IgnoreFile)); err == nil {
				ign.Add(".", string(b))
			}
			tr, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			defer tr.Close()
			var got []string
			for _, p := range paths {
				if ign.Ignored(p) {
					got = append(got, p)
				}
				if _, err := tr.Text(p); (err != nil) != ign.Ignored(p) {
					t.Errorf("the tree serves %s: %v, ignored %v", p, err, ign.Ignored(p))
				}
			}
			if strings.Join(got, " ") != c.want {
				t.Errorf("ignored %q, want %q", got, c.want)
			}
		})
	}
}
