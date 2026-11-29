//go:build linux

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// TestJavaFreshOnTree measures fresh facts on ask on jk's tree (JK-CK2D4): after build -S and the
// background test compile, usages of Hashing.sha256Hex; a body edit of Hashing.java that moves its
// lines; the same question with --no-fresh (the kept compiler facts) and fresh (the compile on
// ask), against the built answer's sites; the question with nothing stale; then the wide rename
// with fresh facts (no first build) and build -S after it. jkd's resident peak per step.
// Opt-in: JK_E2E_FRESHBENCH=1; run it under flock -o /var/tmp/jkd-selfhost.lock.
func TestJavaFreshOnTree(t *testing.T) {
	if os.Getenv("JK_E2E_FRESHBENCH") != "1" {
		t.Skip("measurement: set JK_E2E_FRESHBENCH=1")
	}
	src := rtSource(t)
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	rtGitInit(t, tree, e.vars)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	step := func(what string, f func() string) {
		t.Helper()
		s := newRTSampler(root, classify)
		load := strings.Fields(loadAvg())[0]
		start := time.Now()
		out := f()
		wall := time.Since(start)
		peak, cpu, _, classes := s.done()
		t.Logf("| %s | %.2f s | %.0f CPU-s | tree %d MiB | %s | load %s | %s |", what, wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, out)
	}
	type answer struct {
		sum   map[string]any
		sites []string // file:line grade
	}
	ask := func(extra ...string) answer {
		t.Helper()
		r := e.jk(tree, append([]string{"-O", "jsonl", "code", "usages", "Hashing.sha256Hex"}, extra...)...)
		a := answer{sum: summaryOf(t, r, "graph-usages")}
		for _, ev := range events(t, r.stdout) {
			if ev["type"] == "graph-site" {
				a.sites = append(a.sites, fmt.Sprintf("%v:%v %v", ev["file"], ev["line"], ev["grade"]))
			}
		}
		slices.Sort(a.sites)
		return a
	}
	describe := func(a answer) string {
		bound := 0
		for _, s := range a.sites {
			if strings.HasSuffix(s, " bound") {
				bound++
			}
		}
		note := fmt.Sprint(a.sum["note"])
		if i := strings.Index(note, "jkd compil"); i >= 0 {
			note = note[i:]
		} else if len(note) > 120 {
			note = note[:120]
		}
		return fmt.Sprintf("%d sites, %d bound, tier %v, complete %v; %s", len(a.sites), bound, a.sum["tier"], a.sum["complete"], note)
	}
	step("cold build -S", func() string {
		if r := e.jk(tree, "-O", "jsonl", "build", "-S"); r.code != 0 {
			t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
		}
		return ""
	})
	var built answer
	step("first question, then until the background test compile made it complete", func() string {
		for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
			built = ask()
			// jk's tree never says exact (sources no build compiles): wait for the test compile.
			if n := fmt.Sprint(built.sum["note"]); !strings.Contains(n, "compiling the tests") && !strings.Contains(n, "started compiling") {
				break
			}
		}
		return describe(built)
	})
	hashing := filepath.Join(tree, rtHashing)
	orig := readFile(t, hashing)
	edited := strings.Replace(orig, "public final class Hashing", "// a body edit that moves every line\npublic final class Hashing", 1)
	if edited == orig {
		edited = "// a body edit that moves every line\n" + orig
	}
	write(t, hashing, edited)
	shift := func(s string) string { // a site of the built answer as it reads after the edit
		f, rest, _ := strings.Cut(s, ":")
		if f != rtHashing {
			return s
		}
		var line int
		var grade string
		fmt.Sscanf(rest, "%d %s", &line, &grade)
		return fmt.Sprintf("%s:%d %s", f, line+1, grade)
	}
	var want []string
	for _, s := range built.sites {
		want = append(want, shift(s))
	}
	slices.Sort(want)
	diff := func(a answer) string {
		missing, extra := 0, 0
		for _, s := range want {
			if !slices.Contains(a.sites, s) {
				missing++
			}
		}
		for _, s := range a.sites {
			if !slices.Contains(want, s) {
				extra++
			}
		}
		return fmt.Sprintf("against the built answer: %d missing, %d extra", missing, extra)
	}
	step("body edit, usages --no-fresh", func() string { a := ask("--no-fresh"); return describe(a) + "; " + diff(a) })
	step("body edit, usages (fresh)", func() string { a := ask(); return describe(a) + "; " + diff(a) })
	step("usages, nothing stale", func() string { return describe(ask()) })
	step("usages --no-fresh, nothing stale", func() string { return describe(ask("--no-fresh")) })

	c := e.mcp(tree)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	step("rename Hashing.sha256Hex(Path) → sha256HexOf, facts fresh", func() string {
		out, isErr := c.tool("rename", map[string]any{"address": "Hashing.sha256Hex(Path)", "to": "sha256HexOf", "dir": tree, "check": false})
		if isErr {
			t.Logf("the rename's answer:\n%s", out)
		}
		last := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "Checked by") || strings.HasPrefix(l, "Nothing") {
				last = l
			}
		}
		return fmt.Sprintf("error %v; %s; %s", isErr, gitShortstat(t, tree, e.vars), last)
	})
	step("build -S after", func() string {
		r := e.jk(tree, "-O", "jsonl", "build", "-S")
		if r.code != 0 {
			t.Errorf("the tree does not build after the rename: %s", errorLines(r.stdout+r.stderr))
		}
		return fmt.Sprintf("exit %d", r.code)
	})
	stopAndWait(t, e)
	if out := os.Getenv("JK_E2E_FRESH_LOG"); out != "" {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(out, b, 0o644)
		}
	}
}
