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
)

// TestBenchCodeGraph measures the code graph through the real binaries on a copy of this
// repository, each arm with a fresh jk home and an empty GOCACHE: the first question on a
// never-indexed tree, the exact pass on a cold Go cache and right after a jk build, query
// latency, an edit, a restart, and the daemon's resident set through all of it. It runs only with
// JK_E2E_BENCH=1 (about 4 minutes: it waits out the idle linker drop); e2e/BENCH.md records it.
func TestBenchCodeGraph(t *testing.T) {
	if os.Getenv("JK_E2E_BENCH") != "1" || os.Getenv(nestedEnv) != "" {
		t.Skip("set JK_E2E_BENCH=1")
	}
	const q = "Store.PutBytes"
	mib := func(b int64) string { return fmt.Sprintf("%d MiB", b>>20) }
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		t.Logf("load average at start: %s", strings.TrimSpace(string(b)))
	}

	t.Run("cold", func(t *testing.T) {
		e := newEnv(t)
		dir := copyRepo(t)
		r := e.jk(dir, "code", "status") // starts the daemon; indexes nothing
		if r.code != 0 {
			t.Fatal(r)
		}
		time.Sleep(time.Second)
		t.Logf("RSS idle (daemon started, nothing indexed): %s", mib(daemonRSS(e.home)))

		s := sampleRSS(e.home)
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum := summaryOf(t, r, "graph-usages")
		t.Logf("first usages, never-indexed tree: %v, %d uses, tier %v, complete %v", r.wall.Round(time.Millisecond), sitesOf(t, r.stdout, ""), sum["tier"], sum["complete"])
		t.Logf("  note: %v", sum["note"])
		landed := waitExact(t, e, dir, 5*time.Minute)
		t.Logf("exact pass landed %v after that answer (cold GOCACHE, the jk home's GOCACHEPROG cache empty)", landed.Round(time.Millisecond))
		t.Logf("RSS peak during indexing and the first exact pass: %s", mib(s.Peak()))
		time.Sleep(3 * time.Second)
		t.Logf("RSS settled (3 s after the pass): %s", mib(daemonRSS(e.home)))

		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum = summaryOf(t, r, "graph-usages")
		t.Logf("same question after the pass: %v, %d uses, tier %v, complete %v", r.wall.Round(time.Millisecond), sitesOf(t, r.stdout, ""), sum["tier"], sum["complete"])
		t.Logf("query latency (client wall, median of 7): usages %v, find %v, impact %v",
			medianWall(t, e, dir, "code", "usages", q), medianWall(t, e, dir, "code", "find", "Put*"), medianWall(t, e, dir, "code", "impact", q, "--hops", "2"))

		for i, body := range []string{"func E2EBench1(s *Store) { _, _ = s.PutBytes(nil) }\n", "func E2EBench2(s *Store) { _, _ = s.PutBytes(nil) }\n"} {
			write(t, filepath.Join(dir, "internal", "cas", "e2e_bench.go"), "package cas\n\n"+body)
			r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
			sum = summaryOf(t, r, "graph-usages")
			t0 := time.Now()
			waitExact(t, e, dir, time.Minute)
			t.Logf("one-file edit %d -> next answer: %v, tier %v, %d uses; exact %v later", i+1, r.wall.Round(time.Millisecond), sum["tier"], sitesOf(t, r.stdout, ""), time.Since(t0).Round(time.Millisecond))
		}
		// A leaf edit: a function appended to a main package nothing imports.
		leaf := filepath.Join(dir, "cmd", "jk-gocacheprog", "main.go")
		src, err := os.ReadFile(leaf)
		if err != nil {
			t.Fatal(err)
		}
		write(t, leaf, string(src)+"\nfunc e2eBenchLeaf(s string) string { return s }\n")
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum = summaryOf(t, r, "graph-usages")
		t0 := time.Now()
		waitExact(t, e, dir, time.Minute)
		t.Logf("leaf edit (a main package) -> next answer: %v, tier %v; exact %v later", r.wall.Round(time.Millisecond), sum["tier"], time.Since(t0).Round(time.Millisecond))
		passLog(t, e.home)

		e.stopDaemon()
		r = e.jk(dir, "code", "status")
		t.Logf("restart: jk code status (daemon start, table + snapshot load): %v", r.wall.Round(time.Millisecond))
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum = summaryOf(t, r, "graph-usages")
		t.Logf("restart: first usages: %v, tier %v, %d uses", r.wall.Round(time.Millisecond), sum["tier"], sitesOf(t, r.stdout, ""))
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		t.Logf("restart: second usages: %v", r.wall.Round(time.Millisecond))
		t.Logf("RSS after the restart and two questions: %s", mib(daemonRSS(e.home)))
		write(t, filepath.Join(dir, "internal", "cas", "e2e_bench.go"), "package cas\n\nfunc E2EBench3(s *Store) { _, _ = s.PutBytes(nil) }\n")
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		t0 = time.Now()
		waitExact(t, e, dir, time.Minute)
		t.Logf("restart: first edit (linker rebuilt from cached fragments) -> answer %v, tier %v; exact %v later", r.wall.Round(time.Millisecond), summaryOf(t, r, "graph-usages")["tier"], time.Since(t0).Round(time.Millisecond))
		time.Sleep(3 * time.Second)
		t.Logf("RSS with the linker (after an edit and its pass): %s", mib(daemonRSS(e.home)))
		time.Sleep(2*time.Minute + 45*time.Second)
		t.Logf("RSS after the idle linker drop (2 min without a question): %s", mib(daemonRSS(e.home)))
		passLog(t, e.home)
	})

	t.Run("after-build", func(t *testing.T) {
		e := newEnv(t)
		e.vars = append(e.vars, nestedEnv+"=1")
		dir := copyRepo(t)
		r := e.jk(dir, "build")
		if r.code != 0 {
			t.Fatalf("jk build: %s", r)
		}
		t.Logf("jk build (cold): %v", r.wall.Round(time.Millisecond))
		s := sampleRSS(e.home)
		r = e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum := summaryOf(t, r, "graph-usages")
		t.Logf("first usages right after jk build: %v, %d uses, tier %v", r.wall.Round(time.Millisecond), sitesOf(t, r.stdout, ""), sum["tier"])
		landed := waitExact(t, e, dir, 5*time.Minute)
		t.Logf("exact pass landed %v after that answer (export data from the build's GOCACHEPROG cache)", landed.Round(time.Millisecond))
		t.Logf("RSS peak: %s", mib(s.Peak()))
		passLog(t, e.home)
	})
}

// medianWall runs jk with args 7 times and returns the median client wall.
func medianWall(t *testing.T, e *env, dir string, args ...string) time.Duration {
	t.Helper()
	var walls []time.Duration
	for range 7 {
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		walls = append(walls, r.wall)
	}
	slices.Sort(walls)
	return walls[len(walls)/2].Round(100 * time.Microsecond)
}

// passLog copies the daemon log's graph lines (index and exact pass timings) to the test log.
func passLog(t *testing.T, home string) {
	b, err := os.ReadFile(transport.Paths(home).Log)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, `"graph: `) || strings.Contains(line, "soft memory limit") {
			t.Logf("  log: %s", line)
		}
	}
}
