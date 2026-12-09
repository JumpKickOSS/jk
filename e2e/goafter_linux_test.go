package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// After a Go project's `jk test` returns, jkd compiles nothing the verb did not ask for (ticket
// JK-6NK8C). The graph refresh a passing build starts in the background (the anchors' compare,
// the first question's facts) read every module in the member's tree: on sentry-go it compiled
// the dependency trees of 17 nested modules no jk build compiles, 91 s of CPU after the prompt
// came back. A background pass now reads what the builds compiled (the members' own modules);
// a nested module waits for a question, which then reads it.
//
// The fixture: a member with a test, and a nested module whose package imports a slow-to-compile
// one. For ten seconds after `jk test` returns, and until the go toolchain processes jkd started
// are gone (two minutes at most), no go compile of the slow package may run under jkd; then a
// question (jk code status --refresh) gets the exact tier, the nested module read.
func TestGoNothingCompilesAfterTheVerbReturns(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	// A cache of its own: in the suite's shared one, a run before this one (-count, a question
	// that read the nested module) leaves heavy compiled, and a background pass that wrongly
	// compiles it again is answered from the cache and starts no compile: this would pass with
	// the bug back.
	e.coldGoCache()
	dir := filepath.Join(t.TempDir(), "after")
	write := func(rel, text string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/after\n\ngo 1.25\n")
	write("calc/calc.go", "package calc\n\n// Add adds.\nfunc Add(a, b int) int { return a + b }\n")
	write("calc/calc_test.go", "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")
	write("sub/go.mod", "module example.com/sub\n\ngo 1.25\n")
	var heavy strings.Builder
	heavy.WriteString("// Package heavy takes the compiler a few seconds.\npackage heavy\n\n")
	for i := range 4000 {
		fmt.Fprintf(&heavy, "func F%d(x int) int {\n\tswitch x %% 7 {\n\tcase 0:\n\t\treturn x*%d + 1\n\tcase 1:\n\t\treturn x - %d\n\tcase 2:\n\t\treturn x ^ %d\n\t}\n\treturn x\n}\n\n", i, i, i, i)
	}
	write("sub/heavy/heavy.go", heavy.String())
	write("sub/use/use.go", "package use\n\nimport \"example.com/sub/heavy\"\n\n// G calls into heavy.\nfunc G(x int) int { return heavy.F1(x) }\n")

	r := e.jk(dir, "test")
	returned := time.Now()
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	st := e.jk(dir, "-O", "jsonl", "status")
	m := regexp.MustCompile(`"pid":(\d+)`).FindStringSubmatch(st.stdout)
	if m == nil {
		t.Fatalf("no daemon pid in jk status: %s", st)
	}
	jkd, _ := strconv.Atoi(m[1])
	toolchain := map[string]bool{"go": true, "compile": true, "cgo": true, "asm": true, "link": true, "vet": true}
	// Watched for at least ten seconds, and on until the toolchain processes jkd started are
	// gone: the background pass of the member's own module (go list, its type check) may still
	// run at ten seconds on a loaded runner, which is the designed behaviour; what may never run
	// is a compile of the nested module's package. Two minutes bound the watch.
	var left []string
	for {
		left = left[:0]
		for _, p := range descendants(jkd) {
			if !toolchain[p.comm] {
				continue
			}
			cmd, _ := os.ReadFile("/proc/" + strconv.Itoa(p.pid) + "/cmdline")
			line := strings.ReplaceAll(string(cmd), "\x00", " ")
			if p.comm == "compile" && strings.Contains(line, " -p example.com/sub/heavy ") {
				t.Fatalf("%s after jk test returned, jkd compiles the nested module's package: %d %.200s", time.Since(returned).Round(time.Millisecond), p.pid, line)
			}
			left = append(left, fmt.Sprintf("%d %s %.160s", p.pid, p.comm, line))
		}
		if since := time.Since(returned); since >= 10*time.Second && len(left) == 0 || since > 2*time.Minute {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(left) > 0 {
		t.Errorf("%s after jk test returned, jkd still runs go toolchain processes:\n%s", time.Since(returned).Round(time.Second), strings.Join(left, "\n"))
	} else if since := time.Since(returned); since > 11*time.Second {
		t.Logf("jkd's go toolchain processes were gone %s after jk test returned", since.Round(100*time.Millisecond))
	}
	// A question reads the nested module: its pass ran only now.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		q := e.jk(dir, "code", "status", "--refresh")
		if q.code == 0 && strings.Contains(q.stdout, "Tier      exact") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a question did not get the exact tier within two minutes: %s", q)
		}
		time.Sleep(time.Second)
	}
}
