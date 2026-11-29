//go:build linux

package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// TestGraphCreation measures how fast each system makes its code graph on jk's tree, the
// Java-only jk then jkd in one session, the same sequence on each (one copy of the tree per
// system, private homes):
//
//  1. a cold build -S, then two full rebuilds (-r) while no graph exists: a build's cost before
//     any graph;
//  2. the first graph question (usages of Hashing.sha256Hex, which tests use too), then the same
//     question again until its answer says it is complete: the graph made from a built tree, and
//     the time until the test sources answer exactly;
//  3. two more full rebuilds (-r) with the graph kept current, each followed by the question: the
//     graph's cost inside a build;
//  4. a one-file body edit, then the ABI edit (a public method added), each followed by the
//     question until it is complete again: the refresh.
//
// The old jk builds no graph until it is asked and refreshes it after every successful build; jkd
// emits its exact facts from every compile (JK_GRAPH_FACTS=0 turns that off: TestJavaFactsCost).
// Opt-in: JK_E2E_GRAPHCREATE=1 (JK_E2E_GRAPHCREATE_ONLY=old|jkd for one system); run it under
// flock -o /var/tmp/jkd-selfhost.lock. Rows go to the log (e2e/BENCH.md).
func TestGraphCreation(t *testing.T) {
	if os.Getenv("JK_E2E_GRAPHCREATE") != "1" {
		t.Skip("measurement: set JK_E2E_GRAPHCREATE=1")
	}
	src := rtSource(t)
	only := os.Getenv("JK_E2E_GRAPHCREATE_ONLY")
	var rows [][]string
	if only != "jkd" {
		rows = append(rows, graphCreateOld(t, src))
	}
	if only != "old" {
		rows = append(rows, graphCreateJkd(t, src))
	}
	t.Logf("| system | %s |", strings.Join(graphCreateSteps, " | "))
	t.Logf("|---|%s", strings.Repeat("---|", len(graphCreateSteps)))
	for _, r := range rows {
		t.Logf("| %s |", strings.Join(r, " | "))
	}
}

var graphCreateSteps = []string{
	"cold build", "rebuild, no graph (2)", "first question", "until complete",
	"rebuild with the graph (2)", "question after each", "body edit: until complete",
	"ABI edit: until complete", "tree peak; CPU", "load",
}

// graphSys is one system under the sequence: a build and a graph question.
type graphSys struct {
	name  string
	build func(args ...string) error
	ask   func(tool string, args map[string]any) string
	tree  string
}

func graphCreateRun(t *testing.T, s graphSys, sample func() func() string) []string {
	t.Helper()
	load := loadAvg()
	stop := sample()
	timed := func(what string, f func() error) time.Duration {
		t.Helper()
		t0 := time.Now()
		if err := f(); err != nil {
			t.Fatalf("%s %s: %v", s.name, what, err)
		}
		d := time.Since(t0)
		t.Logf("%s: %s %v (load %s)", s.name, what, d.Round(time.Millisecond), loadAvg())
		return d
	}
	q := map[string]any{"address": "Hashing.sha256Hex"}
	complete := func(text string) bool {
		l := strings.ToLower(text)
		return strings.Contains(l, "complete") && !strings.Contains(l, "not complete") && !strings.Contains(l, "incomplete")
	}
	// untilComplete asks address until an answer says it is complete (3 min at most); the wall
	// from the first ask, and whether it got there.
	untilComplete := func(what string, args map[string]any) string {
		t.Helper()
		t0 := time.Now()
		var text, head string
		for i := 0; time.Since(t0) < 3*time.Minute; i++ {
			text = s.ask("usages", args)
			if h := usagesHead(text); h != head {
				head = h
				t.Logf("%s: %s at %v: %s", s.name, what, time.Since(t0).Round(time.Millisecond), h)
			}
			if complete(text) {
				t.Logf("%s: %s complete after %v, %d asks: %s", s.name, what, time.Since(t0).Round(time.Millisecond), i+1, firstLines(text, 2))
				return fmt.Sprintf("%.1f s", time.Since(t0).Seconds())
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Logf("%s: %s not complete after 3 min: %s", s.name, what, firstLines(text, 3))
		return "not complete in 3 min"
	}
	secs := func(d ...time.Duration) string {
		var p []string
		for _, x := range d {
			p = append(p, fmt.Sprintf("%.1f", x.Seconds()))
		}
		return strings.Join(p, " / ") + " s"
	}
	cold := timed("cold build -S", func() error { return s.build("build", "-S") })
	r1 := timed("rebuild -r, no graph", func() error { return s.build("build", "-S", "-r") })
	r2 := timed("rebuild -r, no graph", func() error { return s.build("build", "-S", "-r") })
	var first time.Duration
	var firstText string
	first = timed("first question", func() error { firstText = s.ask("usages", q); return nil })
	t.Logf("%s: first answer: %s", s.name, firstLines(firstText, 2))
	exact := untilComplete("Hashing.sha256Hex", q)
	var after []time.Duration
	g1 := timed("rebuild -r, with the graph", func() error { return s.build("build", "-S", "-r") })
	after = append(after, timed("question after", func() error { s.ask("usages", q); return nil }))
	g2 := timed("rebuild -r, with the graph", func() error { return s.build("build", "-S", "-r") })
	after = append(after, timed("question after", func() error { s.ask("usages", q); return nil }))

	hashing := filepath.Join(s.tree, "shared/host/src/main/java/cc/jumpkick/host/Hashing.java")
	orig := readFile(t, hashing)
	write(t, hashing, strings.Replace(orig, "return ", "return  ", 1))
	body := untilComplete("after the body edit", q)
	write(t, hashing, orig[:strings.LastIndex(orig, "}")]+"    public static int graphBenchProbe() {\n        return 1;\n    }\n}\n")
	abi := untilComplete("after the ABI edit", map[string]any{"address": "Hashing.graphBenchProbe"})
	write(t, hashing, orig)
	mem := stop()
	return []string{s.name, secs(cold), secs(r1, r2), secs(first), exact, secs(g1, g2), secs(after...), body, abi, mem, load}
}

func graphCreateOld(t *testing.T, src string) []string {
	o := newOldJk(t, src)
	var c *mcpClient
	s := graphSys{name: "Java-only jk", tree: o.tree,
		build: func(args ...string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			b, err := o.jk(ctx, append([]string{"-x", "-u"}, args...)...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%v\n%s", err, tail(string(b), 20))
			}
			return nil
		},
		ask: func(tool string, args map[string]any) string {
			if c == nil {
				c = startMCP(t, o.jk(context.Background(), "mcp"))
				c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
					"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
				c.notify("notifications/initialized")
			}
			text, _ := c.tool(tool, args)
			return text
		}}
	row := graphCreateRun(t, s, func() func() string {
		smp := newRTSampler(o.root, func(pid, root int, argv []string) string {
			if pid == root {
				return "engine"
			}
			return javaMain(argv)
		})
		return func() string {
			peak, cpu, _, _ := smp.done()
			return fmt.Sprintf("%d MiB; %.0f s", peak>>20, cpu.Seconds())
		}
	})
	o.stop()
	return row
}

func graphCreateJkd(t *testing.T, src string) []string {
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
	var c *mcpClient
	s := graphSys{name: "jkd", tree: tree,
		build: func(args ...string) error {
			if r := e.jk(tree, args...); r.code != 0 {
				return fmt.Errorf("exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
			}
			return nil
		},
		ask: func(tool string, args map[string]any) string {
			if c == nil {
				c = e.mcp(tree)
				c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
					"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
				c.notify("notifications/initialized")
			}
			text, _ := c.tool(tool, args)
			return text
		}}
	row := graphCreateRun(t, s, func() func() string {
		smp := newRTSampler(func() int { return transport.ReadPID(transport.Paths(e.home)) }, func(pid, root int, argv []string) string {
			if pid == root {
				return "jkd"
			}
			return javaMain(argv)
		})
		return func() string {
			peak, cpu, _, _ := smp.done()
			return fmt.Sprintf("%d MiB; %.0f s", peak>>20, cpu.Seconds())
		}
	})
	stopAndWait(t, e)
	return row
}

// usagesHead is an answer's "Usages of …" line and the completeness line after it.
func usagesHead(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "Usages of") || strings.HasPrefix(l, "Complete") || strings.HasPrefix(l, "Not complete") {
			if len(l) > 200 {
				l = l[:200]
			}
			out = append(out, l)
		}
	}
	return strings.Join(out, " / ")
}
