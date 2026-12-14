package graphsvc

import (
	"errors"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

// The project's ignore files decide as git does: each file relative to its directory, deeper
// files and later lines deciding, negations taking back what a rule above ignored but not inside
// an ignored directory, directory-only and anchored patterns, "dir/**" ignoring what is inside
// dir but not dir, CRLF lines, escapes.
func TestIgnoreRules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string // ignore files by directory ("." the root's; "info" .git/info/exclude)
		in    []string          // walked
		out   []string          // left out
	}{
		{"name at any depth", map[string]string{".": "dist\n"},
			[]string{"src/a.ts"}, []string{"dist/a.js", "web/dist/a.js", "web/dist"}},
		{"directory only", map[string]string{".": "build/\n"},
			[]string{"src/build", "build.go"} /* src/build is a file */, []string{"build/x.go", "a/build/x.go"}},
		{"anchored", map[string]string{".": "/out\nweb/gen\n"},
			[]string{"a/out/x.go", "a/web/gen/x.go"}, []string{"out/x.go", "web/gen/x.go"}},
		{"nested file relative to its directory", map[string]string{"web": "/dist\n*.map\n"},
			[]string{"dist/x.js", "web/src/dist/x.js", "x.map"}, []string{"web/dist/x.js", "web/src/a.js.map"}},
		{"negation", map[string]string{".": "*.js\n!keep.js\n"},
			[]string{"keep.js", "a/keep.js", "a/b.ts"}, []string{"a/b.js"}},
		{"negation in a deeper file", map[string]string{".": "*.gen.go\n", "api": "!*.gen.go\n"},
			[]string{"api/x.gen.go"}, []string{"x.gen.go", "db/x.gen.go"}},
		{"no negation inside an ignored directory", map[string]string{".": "gen/\n!gen/keep.go\n"},
			[]string{"src/a.go"}, []string{"gen/keep.go", "gen/a.go"}},
		{"dir/** keeps dir, so a negation takes a file back", map[string]string{".": "web/dist/**\n!web/dist/.gitkeep\n"},
			[]string{"web/dist/.gitkeep", "web/src/a.ts"}, []string{"web/dist/a.js", "web/dist/assets/b.js"}},
		{"dir/** with no negation empties dir", map[string]string{".": "web/dist/**\n"},
			nil, []string{"web/dist/a.js", "web/dist/assets/b.js"}},
		{"double star in the middle", map[string]string{".": "docs/**/draft.md\n"},
			[]string{"docs/final.md"}, []string{"docs/draft.md", "docs/a/b/draft.md"}},
		{"CRLF lines and blanks", map[string]string{".": "dist\r\n\r\n# note\r\n*.log  \r\n"},
			[]string{"a.go", "note"}, []string{"dist/x.js", "a.log"}},
		{"escapes", map[string]string{".": "\\#lit\n\\!bang\nsp\\ \n"},
			[]string{"lit", "bang"}, []string{"#lit", "!bang", "sp "}},
		{"class negated with !", map[string]string{".": "[!a]*.tmp\n"},
			[]string{"a1.tmp"}, []string{"b1.tmp"}},
		{"the repository's exclude file", map[string]string{"info": "local/\n"},
			[]string{"src/a.go"}, []string{"local/a.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{}
			for dir, text := range tc.files {
				switch dir {
				case "info":
					files[".git/info/exclude"] = text
				case ".":
					files[".gitignore"] = text
				default:
					files[dir+"/.gitignore"] = text
				}
			}
			for _, p := range append(slices.Clone(tc.in), tc.out...) {
				if p == "web/dist" {
					continue // directories: their contents decide
				}
				files[p] = "x\n"
			}
			writeTree(t, root, files)
			all, _, ign, err := walk(root, walkOpts{})
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range tc.in {
				if _, ok := all[p]; !ok && !strings.HasPrefix(path.Base(p), ".") {
					t.Errorf("%s: not walked", p)
				}
				if ign.ignored(p) {
					t.Errorf("%s: ignored", p)
				}
			}
			for _, p := range tc.out {
				if _, ok := all[p]; ok {
					t.Errorf("%s: walked", p)
				}
				if p != "web/dist" && !ign.ignored(p) {
					t.Errorf("%s: not ignored", p)
				}
			}
		})
	}
}

func BenchmarkIgnoresMatch(b *testing.B) {
	g := parseGitignore("target/\n.gradle/\nbuild/\n!**/src/main/**/build/\n!**/src/test/**/build/\n*.class\n*.jar\n*.war\nhs_err_pid*\n*.vsix\nclients/vscode/node_modules/\n.idea/\n*.iml\nout/\nbin/\n.DS_Store\n*.swp\n*~\n*.log\n.env\n")
	ig := ignores{".": g}
	p := "server/pack-host/src/main/java/cc/jumpkick/pack/host/PackHostMain.java"
	for b.Loop() {
		ig.match(p, false)
		ig.match("server/pack-host/src/main/java/cc/jumpkick/pack", true)
	}
}

// pipeOrdered applies every result in the order its work was emitted, whatever order the works
// finish in, and never holds more than the window.
func TestPipeOrdered(t *testing.T) {
	var got []int
	var inFlight, most atomic.Int64
	err := pipeOrdered(4, func(emit func(func() int)) error {
		for i := range 200 {
			emit(func() int {
				n := inFlight.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				time.Sleep(time.Duration((i*7919)%5) * 100 * time.Microsecond)
				inFlight.Add(-1)
				return i
			})
		}
		return errors.New("done")
	}, func(i int) { got = append(got, i) })
	if err == nil || err.Error() != "done" {
		t.Fatalf("err %v", err)
	}
	for i, v := range got {
		if v != i {
			t.Fatalf("result %d is %d", i, v)
		}
	}
	if len(got) != 200 || most.Load() > 5 {
		t.Fatalf("%d results, %d in flight at most", len(got), most.Load())
	}
}
