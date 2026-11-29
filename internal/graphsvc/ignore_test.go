package graphsvc

import (
	"errors"
	"path"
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
