//go:build linux

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// TestLeasesBench measures a Java tree's cold build and whole test run on the Go jk, for the
// leases that learn (docs/design/leases.md): JK_E2E_LEASES names the tree (a commons-lang copy
// with the Java-only jk's manifests, say), JK_RTB_TEACH=1 runs both once first, unmeasured,
// then stops the daemon and drops the action cache, so the measured pair starts from what jkd
// remembered. JK_MEMORY_LEARN, JK_MEMORY_BUDGET and JK_LEASE_TRACE reach jkd; the figures go
// to JK_E2E_RTBENCH_OUT, with the journal's memory file and step history beside them.
func TestLeasesBench(t *testing.T) {
	src := os.Getenv("JK_E2E_LEASES")
	if src == "" {
		t.Skip("a measurement: set JK_E2E_LEASES to a Java tree")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, []string{}) })
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "JK_PACK_") || strings.HasPrefix(kv, "JK_MEMORY_") || strings.HasPrefix(kv, "JK_LEASE_") {
			e.vars = append(e.vars, kv)
		}
	}
	e.timeout = 2 * time.Hour
	tree := filepath.Join(t.TempDir(), "tree")
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	out := newRTOut(t, "leases")
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	build := []string{"-O", "jsonl", "build", "-S"}
	test := []string{"-O", "jsonl", "test", "--continue"}
	reset := func() {
		stopAndWait(t, e)
		// The action cache, the outputs and the compilers' incremental state: the measured
		// build is cold, with only the journal (what jkd remembered) kept.
		for _, d := range []string{filepath.Join(e.home, "cache", "actions"), e.out(tree)} {
			if err := os.RemoveAll(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	unlock := rtLock(t)
	defer unlock()
	if os.Getenv("JK_RTB_TEACH") == "1" {
		traceMark("start teach")
		if r := e.jk(tree, build...); r.code != 0 {
			t.Fatalf("teaching build: %s", r)
		}
		if r := e.jk(tree, test...); r.code != 0 && r.code != 4 {
			t.Fatalf("teaching test run: %s", r)
		}
		traceMark("end teach")
		reset()
		out.logf(t, "taught: a cold build and the test run ran first")
	}
	out.logf(t, "load before: %s; JK_MEMORY_LEARN=%q JK_MEMORY_BUDGET=%q", loadAvg(), os.Getenv("JK_MEMORY_LEARN"), os.Getenv("JK_MEMORY_BUDGET"))
	out.logf(t, "| command | wall | daemon tree CPU | client CPU | peak RSS, tree | processes at peak | by class: peak sum (count, largest) |")
	for _, c := range []struct {
		name string
		args []string
	}{{"cold build", build}, {"test run", test}} {
		s := newRTSampler(root, classify)
		c0 := childCPU()
		traceMark("start " + c.name)
		r := e.jk(tree, c.args...)
		traceMark("end " + c.name)
		peak, cpu, procs, classes := s.done()
		out.keep(strings.ReplaceAll(c.name, " ", "-")+".out", r.stdout+r.stderr)
		out.figures(t, rtFigures{name: c.name, wall: r.wall, clientCPU: childCPU() - c0, treeCPU: cpu, peak: peak, procs: procs, classes: classes})
		if r.code != 0 && !(c.name == "test run" && r.code == 4) {
			t.Fatalf("%s: %s", c.name, r)
		}
		out.logf(t, "%s: exit %d, %d memory retries, load after %s", c.name, r.code, strings.Count(r.stdout, `"core:memory-retry"`), loadAvg())
	}
	stopAndWait(t, e)
	ws, _ := filepath.Glob(filepath.Join(e.home, "journal", "workspaces", "*"))
	for _, w := range ws {
		for _, f := range []string{"memory.json", "step-history.jsonl"} {
			if b, err := os.ReadFile(filepath.Join(w, f)); err == nil {
				out.keep(filepath.Base(w)+"-"+f, string(b))
			}
		}
	}
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		out.keep("jkd.log", string(b))
	}
}
