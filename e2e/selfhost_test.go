package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// TestSelfHostJavaTree builds the Java pack's own Java tree (packs/java/jvm, or the tree
// JK_E2E_SELFHOST names) through the real jk, jkd and the Java pack: a copy of the tree
// locked by this jk (`jk lock`, offline from private stores holding a copy of every package the
// tree's own lock names: the released jk that builds the pack wrote that one), `jk build -S` green
// over every member, then a no-op from the
// plan cache, a body edit in shared/host that recompiles that member alone, and an ABI edit there
// that recompiles its dependents.
//
// Opt-in, since it compiles about 6,000 files: JK_E2E_SELFHOST=1 (the default tree, this
// repository's packs/java/jvm) or JK_E2E_SELFHOST=<a Java tree>. Two modes:
//
//   - by default the correctness legs alone, as the merge gate runs it beside other work: walls
//     are logged (-v) and nothing is measured;
//   - JK_E2E_SELFHOST_PERF=1, the performance run (scripts/ci/selfhost-perf.sh, on a quiet
//     machine): also the settled no-op (3 s after the warm one) and, after the host idled out
//     (forced to 15 s), a no-op and a body edit (three times, its median taken); every step's wall and memory peaks recorded as
//     metrics for e2e/perfgate.
func TestSelfHostJavaTree(t *testing.T) {
	src := os.Getenv("JK_E2E_SELFHOST")
	if src == "" {
		t.Skip("set JK_E2E_SELFHOST=1 (or a Java tree) to build the pack's Java tree through jkd")
	}
	// JK_E2E_SELFHOST_GRAPH=1 is a measurement of its own (below), so a performance run.
	graphMode := os.Getenv("JK_E2E_SELFHOST_GRAPH") == "1"
	perf := os.Getenv("JK_E2E_SELFHOST_PERF") == "1" || graphMode
	src = selfHostTree(t, src)
	if _, err := os.Stat(filepath.Join(src, "jk-lock.toml")); err != nil {
		t.Skipf("%s holds no jk-lock.toml: %v", src, err)
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine; set JK_E2E_NETWORK=1 to let jkd fetch them:\n  %s",
				len(missing), strings.Join(missing, "\n  "))
		}
		return s
	})
	// In the performance run the host idles out after 15 s (not 10 minutes) so the steps after an
	// idle-out are measured (the plan cache after an idle-out is proven in the gate by
	// TestJavaPlanCacheAfterIdleOut):
	// they come last, after the warm edits, since in production the host (which, in the Java
	// pack's jk-java, is also the compiler) stays 10 minutes and an edit loop runs warm. After the
	// idle-out: a no-op (from the plan cache, no JVM) and a body edit, which starts the host again,
	// three times (afterIdleRuns).
	// JK_E2E_SELFHOST_KEEP_HOST=1 keeps the host (its 10 minutes) and leaves those steps out; the
	// correctness run always does.
	keepHost := !perf || os.Getenv("JK_E2E_SELFHOST_KEEP_HOST") == "1"
	if !keepHost {
		e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=15000")
	}
	if os.Getenv("JK_PLAN_CACHE") == "0" { // the same runs without the plan cache, to compare
		e.vars = append(e.vars, "JK_PLAN_CACHE=0")
	}
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	lockTree(t, e, tree)

	// JK_E2E_HOSTMEM_OUT=<dir>: the cold build's resident series of the tree goes there, and the
	// host runs with JK_E2E_HOSTMEM_JVM_ARGS (a GC log, say); with JK_E2E_HOSTMEM_SNAP=1 also with
	// Native Memory Tracking, and its snapshots at the cold build's peak, as it ends and 10 s later
	// go there too (hostmem_test.go).
	memOut := os.Getenv("JK_E2E_HOSTMEM_OUT")
	memSnap := memOut != "" && os.Getenv("JK_E2E_HOSTMEM_SNAP") == "1"
	if memOut != "" {
		args := os.Getenv("JK_E2E_HOSTMEM_JVM_ARGS")
		if memSnap {
			args = "-XX:NativeMemoryTracking=summary " + args
		}
		if strings.TrimSpace(args) != "" {
			e.vars = append(e.vars, "JK_PACK_HOST_JVM_ARGS="+strings.TrimSpace(args))
		}
	}
	var series io.Writer
	var stopPeak func() int64
	if memOut != "" {
		// jkd's log (its trims, the host's lines) beside the series, once the test is done.
		t.Cleanup(func() {
			if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
				_ = os.WriteFile(filepath.Join(memOut, "jkd.log"), b, 0o644)
			}
		})
		f, err := os.Create(filepath.Join(memOut, "selfhost-cold-series.tsv"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		series = f
		if memSnap {
			stopPeak = hostPeakWatch(t, e, memOut, "selfhost-cold")
		}
	}
	rss := sampleTreeTo(e.home, series)
	r := e.jk(tree, "-O", "jsonl", "build", "-S")
	if memOut != "" { // the cold build's events (each step's window) beside its resident series
		_ = os.WriteFile(filepath.Join(memOut, "selfhost-cold.jsonl"), []byte(r.stdout), 0o644)
	}
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	t.Logf("cold build (host and workers started, nothing cached): %v; %s", r.wall, rss.done())
	// record writes a step's metrics in the performance run; the correctness run's walls are in
	// its log lines alone, so no perf gate ever judges a run made beside other work.
	record := func(s *treeSampler, step string, wall time.Duration) {
		if perf {
			s.record(t, step, wall)
		}
	}
	record(rss, "selfhost.cold", r.wall)
	if memSnap {
		t.Logf("cold build: host peak %d MiB", stopPeak()>>20)
		if h := javaHostQuiet(e); h > 0 {
			hostSnapshot(t, memOut, "selfhost-cold-end", h)
			time.Sleep(10 * time.Second)
			hostSnapshot(t, memOut, "selfhost-cold-rest10", h)
		}
	}
	// The tree's java = 17 members' tests run on a JDK 17, which this home lacks: a build that
	// runs no test downloads none (JK-2A4BQ; it cost 6 s of the cold build).
	for _, line := range strings.Split(string(r.stdout), "\n") {
		if strings.Contains(line, "installing toolchain:jdk:") {
			t.Logf("cold build -S: %s", line)
			if strings.Contains(line, "-17.") {
				t.Errorf("jk build -S installed the tests' JDK 17, though it runs no test")
			}
		}
	}
	for _, want := range []string{
		"target/server/pack-host/jk-pack-host.jar",                             // [application] lib-dir
		"target/server/pack-host/lib/jk-core-*.jar",                            // a sibling in the lib dir
		"target/plugins/avro/classes/jk-plugin.toml",                           // a plugin manifest at the module root
		"target/shared/jk-api/classes/cc/jumpkick/model/jk-version.properties", // [resources] filtered
	} {
		m, _ := filepath.Glob(filepath.Join(tree, filepath.FromSlash(want)))
		if len(m) == 0 {
			t.Errorf("no %s after the build", want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(tree, "target/shared/jk-api/classes/cc/jumpkick/model/jk-version.properties")); err == nil && strings.Contains(string(b), "${") {
		t.Errorf("a filtered resource was copied unexpanded: %s", b)
	}
	// JK_E2E_SELFHOST_GRAPH=1: a graph question after the cold build, then the linker's idle drop,
	// so every later build's stale-anchor refresh starts from no linker in memory; each build's
	// figure then includes the 15 s after it, when that refresh runs.
	// The steps after the graph question are measured with a graph in jkd: their own metrics
	// (selfhost.graph.<step>), not the no-graph run's the perf job holds.
	step := func(name string) string {
		if graphMode {
			return "selfhost.graph." + name
		}
		return "selfhost." + name
	}
	afterBuild := func() {
		if graphMode {
			time.Sleep(15 * time.Second)
		}
	}
	var graphMem *jkdMemSampler // jkd's own process from the first question to the end (JK-GAK9C)
	graphRecorded := map[string]float64{}
	jkdPID := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	if graphMode {
		graphMem = sampleJkdMem(jkdPID)
		rss = sampleTree(e.home)
		r = e.jk(tree, "code", "usages", "Hashing")
		if r.code != 0 {
			t.Fatalf("code usages: %s", r)
		}
		t.Logf("first graph question: %v; %s", r.wall, rss.done())
		rss = sampleTree(e.home)
		time.Sleep(130 * time.Second)
		t.Logf("the linker's idle drop (130 s): %s", rss.done())
	}

	rss = sampleTree(e.home)
	r = e.jk(tree, "-O", "jsonl", "build", "-S")
	if r.code != 0 || outcomeOf(t, r.stdout)["noop"] == nil {
		var ran []string // the steps that ran: what made it no no-op
		for _, line := range strings.Split(r.stdout, "\n") {
			if strings.Contains(line, `"step-finished"`) && !strings.Contains(line, `"cached"`) && !strings.Contains(line, `"skipped"`) {
				ran = append(ran, line)
			}
		}
		t.Fatalf("second build is not a no-op; steps that ran:\n%s\n%s", strings.Join(ran, "\n"), tail(r.stdout, 20))
	}
	afterBuild()
	t.Logf("warm no-op: %v, plan %q; %s", r.wall, planLabel(t, r.stdout), rss.done())
	if !strings.Contains(planLabel(t, r.stdout), "from the plan cache") {
		// A toolchain fetched in the background since the cold build (the tests' JDK) must not
		// change the next job's planning inputs.
		t.Errorf("the warm no-op was planned again (%q), not answered from the plan cache", planLabel(t, r.stdout))
	}
	record(rss, step("noop"), r.wall)
	if perf {
		// The same no-op once the cold build's last writes are well past any racy window: the
		// steady state a developer's next build meets.
		time.Sleep(3 * time.Second)
		rss = sampleTree(e.home)
		r = e.jk(tree, "-O", "jsonl", "build", "-S")
		if r.code != 0 || outcomeOf(t, r.stdout)["noop"] == nil {
			t.Fatalf("the settled no-op is not a no-op:\n%s", tail(r.stdout, 20))
		}
		t.Logf("settled no-op (3 s later): %v, plan %q; %s", r.wall, planLabel(t, r.stdout), rss.done())
		record(rss, step("noop-settled"), r.wall)
	}

	hashing := filepath.Join(tree, "shared/host/src/main/java/cc/jumpkick/host/Hashing.java")
	b, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hashing, strings.Replace(string(b), "return ", "return  ", 1)) // a body edit
	rss = sampleTree(e.home)
	r = e.jk(tree, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("build after a body edit: %s", r)
	}
	afterBuild()
	t.Logf("body edit in shared/host: %v; %s", r.wall, rss.done())
	record(rss, step("body-edit"), r.wall)
	if compiled := compiledMembers(t, r.stdout); len(compiled) != 1 || compiled[0] != "shared/host" {
		t.Errorf("a body edit in shared/host compiled %v, want [shared/host] (every other compile reads it by interface)", compiled)
	}

	// An ABI edit: a new public method in shared/host, whose interface every member reads.
	i := strings.LastIndex(string(b), "}")
	write(t, hashing, string(b[:i])+"    public static int jkdSelfHostProbe() {\n        return 1;\n    }\n}\n")
	rss = sampleTree(e.home)
	r = e.jk(tree, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("build after an ABI edit: %s", r)
	}
	compiled := compiledMembers(t, r.stdout)
	afterBuild()
	t.Logf("ABI edit in shared/host (%d compiles): %v; %s", len(compiled), r.wall, rss.done())
	record(rss, step("abi-edit"), r.wall)
	if len(compiled) < 40 {
		t.Errorf("an ABI edit in shared/host recompiled %d members, want most of the tree", len(compiled))
	}
	// After the host idled out: the no-op planned from jkd's plan cache with no JVM started, then a
	// body edit that starts the host again.
	if perf && keepHost && os.Getenv("JK_E2E_SELFHOST_SETTLED") == "1" {
		// The host kept (its 10 minutes) and left idle 40 s, past its settle (it closes its idle
		// processor loaders 25 s after the build's trim): its resident set then, and a body edit
		// on the settled host.
		time.Sleep(40 * time.Second)
		if h := javaHostQuiet(e); h > 0 {
			t.Logf("host settled 40 s after the ABI edit: %d MiB resident, %d MiB of heap committed", hostRSS(h)>>20, heapCommitted(h)>>20)
			metric(t, step("host-settled"), float64(hostRSS(h)>>20), "MiB")
			if memSnap {
				hostSnapshot(t, memOut, "selfhost-settled-rest", h)
			}
		}
		cur := readFile(t, hashing)
		write(t, hashing, strings.Replace(cur, "return ", "return   ", 1))
		rss = sampleTree(e.home)
		r = e.jk(tree, "-O", "jsonl", "build", "-S")
		if r.code != 0 {
			t.Fatalf("build after a body edit on the settled host: %s", r)
		}
		t.Logf("body edit on the settled host: %v; %s", r.wall, rss.done())
		record(rss, step("body-edit-settled"), r.wall)
	}
	if !keepHost {
		selfHostNoopAfterIdle(t, e, tree, afterBuild)
		var walls []time.Duration
		var peaks []*treeSampler
		for i := range afterIdleRuns {
			if i > 0 {
				waitHostGone(t, e) // the build before this one started it
			}
			cur := readFile(t, hashing)
			write(t, hashing, strings.Replace(cur, "return ", "return   ", 1)) // two spaces more each time: a new edit
			rss = sampleTree(e.home)
			r = e.jk(tree, "-O", "jsonl", "build", "-S")
			if r.code != 0 {
				t.Fatalf("build after a body edit after the idle-out: %s", r)
			}
			afterBuild()
			t.Logf("body edit after the host idled out (%d of %d): %v; %s", i+1, afterIdleRuns, r.wall, rss.done())
			walls, peaks = append(walls, r.wall), append(peaks, rss)
			if compiled := compiledMembers(t, r.stdout); len(compiled) != 1 || compiled[0] != "shared/host" {
				t.Errorf("a body edit after the idle-out compiled %v, want [shared/host]", compiled)
			}
		}
		wall, peak := repeated(walls, peaks)
		t.Logf("body edit after the host idled out: median %v of %v", wall, walls)
		record(peak, step("body-edit-after-idle"), wall)
	}
	if os.Getenv("JK_E2E_SELFHOST_IDE") == "1" {
		// The IDE model of the tree, as the IntelliJ plugin asks for it (no sources: offline).
		for _, what := range []string{"first", "again"} {
			rss = sampleTree(e.home)
			r = e.jk(tree, "ide", "--print-model", "--no-sources")
			if r.code != 0 {
				t.Fatalf("jk ide --print-model: %s", r)
			}
			var m struct {
				Names   []string `json:"names"`
				LibJars []string `json:"libJars"`
			}
			if err := json.Unmarshal([]byte(r.stdout), &m); err != nil {
				t.Fatalf("jk ide --print-model printed no model: %v", err)
			}
			t.Logf("jk ide --print-model (%s): %v, %d modules, %d libraries, %d bytes; %s", what, r.wall, len(m.Names), len(m.LibJars), len(r.stdout), rss.done())
			if out := os.Getenv("JK_E2E_SELFHOST_IDE_OUT"); out != "" {
				_ = os.WriteFile(out, []byte(r.stdout), 0o644)
			}
		}
	}
	if graphMode {
		t.Logf("with the graph, from the first question: %s", graphMem.done(t, "selfhost.graph", graphRecorded))
		// The last build's refresh ran in its 15 s (afterBuild): the graph is loaded, its cold linker dropped.
		t.Logf("with the graph loaded, the last build: %s", jkdIdle(t, jkdPID, "selfhost.graph", time.Now(), 0, 10*time.Second, graphRecorded))
		graphMemGate(t, graphRecorded)
	}
	stopAndWait(t, e)
	if keep := os.Getenv("JK_E2E_SELFHOST_LOG"); keep != "" {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(keep, b, 0o644)
		}
	}
}

// selfHostNoopAfterIdle waits for the pack host to idle out, then builds again: a no-op planned
// from jkd's plan cache with no JVM started.
func selfHostNoopAfterIdle(t *testing.T, e *env, tree string, afterBuild func()) {
	t.Helper()
	waitHostGone(t, e)
	rss := sampleTree(e.home)
	r := e.jk(tree, "-O", "jsonl", "build", "-S")
	if r.code != 0 || outcomeOf(t, r.stdout)["noop"] == nil {
		t.Fatalf("the no-op after the idle-out is not a no-op: %s", tail(r.stdout, 20))
	}
	afterBuild()
	t.Logf("no-op after the host idled out: %v, plan %q, host running %v; %s", r.wall, planLabel(t, r.stdout), javaHost(e.daemonStatus()) != nil, rss.done())
	if os.Getenv("JK_PLAN_CACHE") != "0" && (!strings.Contains(planLabel(t, r.stdout), "from the plan cache") || javaHost(e.daemonStatus()) != nil) {
		t.Errorf("the no-op after the idle-out was not planned from the cache without the host")
	}
}

// compiledMembers lists the members whose main compile ran (not a cache hit) in a -O jsonl run.
func compiledMembers(t *testing.T, stdout string) []string {
	t.Helper()
	var out []string
	for _, ev := range events(t, stdout) {
		if ev["type"] == "step-finished" && ev["status"] == "succeeded" && ev["step"] == "java:compile" {
			out = append(out, ev["member"].(string))
		}
	}
	return out
}

// stopAndWait stops the home's jkd and waits for its process to be gone, so nothing it still
// writes (the graph of a large tree) races the removal of the test's directories.
func stopAndWait(t *testing.T, e *env) {
	t.Helper()
	pid := transport.ReadPID(transport.Paths(e.home))
	e.stopDaemon()
	if pid <= 0 {
		return
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		p, err := os.FindProcess(pid)
		if err != nil || p.Signal(syscall.Signal(0)) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("jkd (pid %d) still running 60s after shutdown", pid)
}

// copyJavaTree copies jk's Java tree src for a run of its tests: the starter guard packs its tests
// read beside it (packs/java/guards) land beside the copy.
func copyJavaTree(t *testing.T, src, dst string) {
	t.Helper()
	copySource(t, src, dst)
	if guards := filepath.Join(filepath.Dir(src), "guards"); dirExists(guards) {
		copySource(t, guards, filepath.Join(filepath.Dir(dst), "guards"))
	}
}

// copySource copies a source tree, leaving out version control, build outputs and node modules.
func copySource(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "target" || d.Name() == "node_modules") && rel != "." {
			return filepath.SkipDir
		}
		// A linked worktree's .git is a file naming the real repository: copied, it made every
		// git command run in the copy (jk's own tests, a harness's git init) act on the source
		// checkout's branch and index.
		if !d.IsDir() && d.Name() == ".git" {
			return nil
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// gitInitCopy makes the copy a git repository of its own, as a checkout is: jk's tests run git in
// their checkout (after every class, some of them), and a copy without one makes them fail
// fast instead, or, with a worktree's .git file copied, run against the source repository.
func gitInitCopy(t *testing.T, tree string, vars []string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(tree, ".git")); err == nil {
		t.Fatal("the copy holds a .git: git in it would reach the source repository")
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=bench", "-c", "user.email=bench@localhost",
		"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "-m", "copy"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = tree, vars
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
		if args[0] == "init" {
			c := exec.Command("git", "rev-parse", "--show-toplevel", "--absolute-git-dir")
			c.Dir, c.Env = tree, vars
			b, err := c.Output()
			if want := tree + "\n" + filepath.Join(tree, ".git") + "\n"; err != nil || string(b) != want {
				t.Fatalf("git in the copy resolves to %q (%v), want its own repository", b, err)
			}
		}
	}
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// treeSampler reads the resident memory of jkd's process tree (jkd and everything it started) four
// times a second, from /proc; elsewhere it reads nothing. Each process is put in a class by its
// command line: jkd, the Java pack's host, its javac and junit workers, or other (test JVMs, go).
type treeSampler struct {
	stop    chan struct{}
	stopped chan struct{}
	// largest is the largest single process of each class, sum the largest sum of each class at
	// one instant, count the most processes of each class at one instant, tree the largest sum
	// of the whole tree at one instant.
	largest, sum map[string]int64
	count        map[string]int
	tree         int64
	// atPeak is each class's sum and count at the instant the tree peaked.
	atPeak      map[string]int64
	atPeakCount map[string]int
	// series, when set (JK_E2E_SELFHOST_TESTS_OUT), gets one line per sample: seconds since the
	// start, the tree's MiB, then each class's MiB and process count.
	series io.Writer
	start  time.Time
	home   string
	// leased is the most jkd's memory leases held at once (its line in the home's lease file).
	leased int64
}

func sampleTree(home string) *treeSampler { return sampleTreeTo(home, nil) }

// sampleTreeTo samples as sampleTree, and writes the time series to w when it is not nil.
func sampleTreeTo(home string, w io.Writer) *treeSampler {
	s := &treeSampler{stop: make(chan struct{}), stopped: make(chan struct{}),
		largest: map[string]int64{}, sum: map[string]int64{}, count: map[string]int{},
		series: w, start: time.Now(), home: home}
	if w != nil {
		fmt.Fprintf(w, "s\ttree\tjkd\thost\tjavac\tjunit\tother\tjunit#\tother#\tleased\n")
	}
	go func() {
		defer close(s.stopped)
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			if pid := transport.ReadPID(transport.Paths(home)); pid > 0 {
				s.read(pid)
			}
			select {
			case <-s.stop:
				return
			case <-tick.C:
			}
		}
	}()
	return s
}

func (s *treeSampler) read(root int) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	parent := map[int]int{}
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parentheses, so read after the last ')'.
		f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		if len(f) > 1 {
			parent[pid], _ = strconv.Atoi(f[1])
		}
	}
	inTree := func(pid int) bool {
		for i := 0; i < 64 && pid > 1; i++ {
			if pid == root {
				return true
			}
			pid = parent[pid]
		}
		return false
	}
	sum := map[string]int64{}
	count := map[string]int{}
	var tree int64
	for pid := range parent {
		if !inTree(pid) {
			continue
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
		if err != nil {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) < 2 {
			continue
		}
		pages, _ := strconv.ParseInt(f[1], 10, 64)
		rss := pages * int64(os.Getpagesize())
		class := "other"
		cmd, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		switch c := string(cmd); {
		case pid == root:
			class = "jkd"
		case strings.Contains(c, "cc.jumpkick.pack.PackHostMain"):
			class = "host"
		case strings.Contains(c, "PackWorkerMain\x00javac"):
			class = "javac"
		case strings.Contains(c, "PackWorkerMain\x00junit"):
			class = "junit"
		}
		sum[class] += rss
		count[class]++
		tree += rss
		s.largest[class] = max(s.largest[class], rss)
	}
	for k, v := range sum {
		s.sum[k] = max(s.sum[k], v)
		s.count[k] = max(s.count[k], count[k])
	}
	if tree > s.tree {
		s.tree, s.atPeak, s.atPeakCount = tree, sum, count
	}
	leased := leasedBytes(s.home, root)
	s.leased = max(s.leased, leased)
	if s.series != nil {
		m := func(b int64) int64 { return b >> 20 }
		fmt.Fprintf(s.series, "%.1f\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", time.Since(s.start).Seconds(), m(tree),
			m(sum["jkd"]), m(sum["host"]), m(sum["javac"]), m(sum["junit"]), m(sum["other"]), count["junit"], count["other"], m(leased))
	}
}

// record writes one step's metrics for the performance gate (after done): its wall, the tree's
// peak and jkd's own peak.
func (s *treeSampler) record(t *testing.T, step string, wall time.Duration) {
	t.Helper()
	metric(t, step+".wall", wall.Seconds(), "s")
	if s.tree > 0 {
		metric(t, step+".tree-peak", float64(s.tree>>20), "MiB")
		metric(t, step+".jkd-peak", float64(s.sum["jkd"]>>20), "MiB")
	}
}

// afterIdleRuns is how often the performance run times the body edit after an idle-out: its limit
// is tight, and one burst of other work on the machine during a single run failed good commits.
const afterIdleRuns = 3

// repeated is what a step run several times is judged by: the median of its walls, which one
// disturbed run does not move and a slowdown of the code (in every run) does, and the largest of
// its memory peaks, which other work on the machine does not raise.
func repeated(walls []time.Duration, runs []*treeSampler) (time.Duration, *treeSampler) {
	peak := &treeSampler{sum: map[string]int64{}}
	for _, r := range runs {
		peak.tree = max(peak.tree, r.tree)
		for class, b := range r.sum {
			peak.sum[class] = max(peak.sum[class], b)
		}
	}
	return median(walls), peak
}

func median(ds []time.Duration) time.Duration {
	s := slices.Sorted(slices.Values(ds))
	return s[len(s)/2].Round(time.Millisecond)
}

// done stops the sampler and says its peaks, in MiB.
func (s *treeSampler) done() string {
	close(s.stop)
	<-s.stopped
	if s.tree == 0 {
		return "peak RSS not read"
	}
	mib := func(b int64) int64 { return b >> 20 }
	var parts []string
	for _, k := range []string{"jkd", "host", "javac", "junit", "other"} {
		if s.count[k] == 0 {
			continue
		}
		p := fmt.Sprintf("%s %d MiB", k, mib(s.sum[k]))
		if s.count[k] > 1 {
			p = fmt.Sprintf("%s %d MiB in up to %d (largest %d MiB)", k, mib(s.sum[k]), s.count[k], mib(s.largest[k]))
		}
		parts = append(parts, p)
	}
	var at []string
	for _, k := range []string{"jkd", "host", "javac", "junit", "other"} {
		if s.atPeakCount[k] > 0 {
			at = append(at, fmt.Sprintf("%s %d MiB/%d", k, mib(s.atPeak[k]), s.atPeakCount[k]))
		}
	}
	return fmt.Sprintf("peak RSS: tree %d MiB (then: %s); %s; leased at most %d MiB", mib(s.tree), strings.Join(at, ", "), strings.Join(parts, ", "), mib(s.leased))
}

// leasedBytes is what jkd (pid) holds in memory leases, from its line in the home's lease file
// ("<pid> ... <bytes> ..."); 0 when it has none.
func leasedBytes(home string, pid int) int64 {
	b, err := os.ReadFile(filepath.Join(transport.Paths(home).Dir, proc.HostLeaseFile))
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) >= 5 && f[0] == strconv.Itoa(pid) {
			n, _ := strconv.ParseInt(f[4], 10, 64)
			return n
		}
	}
	return 0
}

// restingRSS is the resident size of the home's jkd now, in MiB (Linux; 0 elsewhere).
func restingRSS(home string) int64 {
	pid := transport.ReadPID(transport.Paths(home))
	if pid <= 0 {
		return 0
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize()) >> 20
}

// seriesFile opens the time series of run name in JK_E2E_SELFHOST_TESTS_OUT, or nil.
func seriesFile(t *testing.T, name string) io.Writer {
	keep := os.Getenv("JK_E2E_SELFHOST_TESTS_OUT")
	if keep == "" {
		return nil
	}
	_ = os.MkdirAll(keep, 0o755)
	f, err := os.Create(filepath.Join(keep, "rss-"+name+".tsv"))
	if err != nil {
		t.Log(err)
		return nil
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// TestSelfHostJavaTests runs jk's own default test suite member by member through jkd, on a
// rewritten copy of jk's Java tree, and logs a table: member, tests, passed, failed, skipped, the
// wall, and the first failures. Opt-in, since the whole tree's suites take a long time:
// JK_E2E_SELFHOST_TESTS=all (every member the workspace lists, one jk test -m each), whole (one
// jk test of the whole tree, every member's tests at once: the memory figure) or a
// comma-separated list of members; JK_E2E_SELFHOST names the tree as for TestSelfHostJavaTree;
// JK_E2E_SELFHOST_TESTS_OUT=<dir> keeps each member's output there. It fails when a member fails,
// after every member has run.
func TestSelfHostJavaTests(t *testing.T) {
	which := os.Getenv("JK_E2E_SELFHOST_TESTS")
	if which == "" {
		t.Skip("set JK_E2E_SELFHOST_TESTS=all (or members) to run jk's own tests through jkd")
	}
	src := os.Getenv("JK_E2E_SELFHOST")
	src = selfHostTree(t, src)
	if _, err := os.Stat(filepath.Join(src, "jk-lock.toml")); err != nil {
		t.Skipf("%s holds no jk-lock.toml: %v", src, err)
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine; set JK_E2E_NETWORK=1", len(missing))
		}
		return s
	})
	// JK_E2E_SELFHOST_TESTS_HOSTIDLE=<ms>: the pack host idles out that soon, so a later run that
	// needs no planner shows it (the runs are 20 s apart).
	if ms := os.Getenv("JK_E2E_SELFHOST_TESTS_HOSTIDLE"); ms != "" {
		e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS="+ms)
	}
	tree := filepath.Join(t.TempDir(), "jk")
	copyJavaTree(t, src, tree)
	lockTree(t, e, tree)
	gitInitCopy(t, tree, e.vars)
	members := strings.Split(which, ",")
	if which == "all" || which == "whole" {
		members = workspaceMembers(t, tree)
	}
	rss := sampleTree(e.home)
	if r := e.jk(tree, "-O", "jsonl", "build", "-S"); r.code != 0 {
		if keep := os.Getenv("JK_E2E_SELFHOST_TESTS_OUT"); keep != "" {
			_ = os.MkdirAll(keep, 0o755)
			_ = os.WriteFile(filepath.Join(keep, "build.jsonl"), []byte(r.stdout+r.stderr), 0o644)
		}
		t.Fatalf("build: %s", tail(r.String(), 40))
	}
	e.timeout = time.Hour // jk's engine suite alone runs for many minutes
	t.Logf("build -S: %s", rss.done())
	var table []string
	failedMembers := 0
	if which == "whole" {
		e.timeout = 2 * time.Hour
		rss = sampleTreeTo(e.home, seriesFile(t, "1"))
		r := e.jk(tree, "-O", "jsonl", "test")
		t.Logf("jk test of the whole tree: exit %d after %v; %s", r.code, r.wall.Round(time.Second), rss.done())
		logResting(t, e.home)
		saveHeap(t, e.home, "1")
		if keep := os.Getenv("JK_E2E_SELFHOST_TESTS_OUT"); keep != "" {
			_ = os.MkdirAll(keep, 0o755)
			_ = os.WriteFile(filepath.Join(keep, "whole.jsonl"), []byte(r.stdout+r.stderr), 0o644)
		}
		for _, m := range members {
			c := countCases(t, r.stdout, m)
			if c.failed > 0 {
				failedMembers++
			}
			table = append(table, fmt.Sprintf("| %s | %d | %d | %d | %d | | %s |", m, c.total, c.passed, c.failed, c.skipped, c.firstFailures))
			for _, st := range c.stacks {
				t.Log(st)
			}
		}
		if r.code != 0 && failedMembers == 0 {
			t.Logf("exit %d: %s", r.code, firstProblem(r))
		}
		// Again, twice: a suite the first run stored replays from the second (its result is kept
		// under the key what it read gives); the third shows what still runs.
		runs := 3 // JK_E2E_SELFHOST_TESTS_RUNS: fewer, to measure the first run alone
		if n, err := strconv.Atoi(os.Getenv("JK_E2E_SELFHOST_TESTS_RUNS")); err == nil && n > 0 {
			runs = n
		}
		for i := 2; i <= runs; i++ {
			rss = sampleTreeTo(e.home, seriesFile(t, strconv.Itoa(i)))
			r := e.jk(tree, "-O", "jsonl", "test")
			ran, cached := 0, 0
			for k, s := range stepStatuses(t, r.stdout) {
				if strings.HasSuffix(k, " java:test") {
					if s == "cached" {
						cached++
					} else {
						ran++
					}
				}
			}
			t.Logf("jk test of the whole tree, run %d: exit %d after %v; %d suites ran, %d replayed; plan %q, host running %v; %s",
				i, r.code, r.wall.Round(time.Second), ran, cached, planLabel(t, r.stdout), javaHost(e.daemonStatus()) != nil, rss.done())
			logResting(t, e.home)
			saveHeap(t, e.home, strconv.Itoa(i))
		}
		members = nil
	}
	for _, m := range members {
		rss = sampleTree(e.home)
		r := e.jk(tree, "-O", "jsonl", "test", "-m", m)
		mem := rss.done()
		if keep := os.Getenv("JK_E2E_SELFHOST_TESTS_OUT"); keep != "" {
			_ = os.MkdirAll(keep, 0o755)
			_ = os.WriteFile(filepath.Join(keep, strings.ReplaceAll(m, "/", "_")+".jsonl"), []byte(r.stdout+r.stderr), 0o644)
		}
		c := countCases(t, r.stdout, m)
		why := c.firstFailures
		if r.code != 0 && c.failed == 0 {
			why = "exit " + strconv.Itoa(r.code) + ": " + firstProblem(r)
		}
		if r.code != 0 {
			failedMembers++
		}
		row := fmt.Sprintf("| %s | %d | %d | %d | %d | %v | %s |", m, c.total, c.passed, c.failed, c.skipped, r.wall.Round(time.Second), why)
		t.Log(row + " " + mem)
		for _, st := range c.stacks {
			t.Log(st)
		}
		table = append(table, row)
	}
	t.Logf("\n| member | tests | passed | failed | skipped | wall | why |\n|---|---|---|---|---|---|---|\n%s", strings.Join(table, "\n"))
	stopAndWait(t, e)
	if keep := os.Getenv("JK_E2E_SELFHOST_TESTS_OUT"); keep != "" {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(filepath.Join(keep, "jkd.log"), b, 0o644)
		}
	}
	if failedMembers > 0 {
		t.Errorf("%d of %d members failed", failedMembers, len(table))
	}
}

// logResting logs jkd's resident size right after a run and again 20 s later, when the daemon
// is idle (what it returned to the system once the job settled).
func logResting(t *testing.T, home string) {
	now := restingRSS(home)
	time.Sleep(20 * time.Second)
	t.Logf("jkd resident after the run: %d MiB, 20 s later %d MiB", now, restingRSS(home))
}

// saveHeap keeps jkd's live heap after a run (a GC first) as heap-<name>.pb.gz in
// JK_E2E_SELFHOST_TESTS_OUT, when the daemon serves pprof (JKD_PPROF): what it retains between runs.
func saveHeap(t *testing.T, home, name string) {
	addr, keep := os.Getenv("JKD_PPROF"), os.Getenv("JK_E2E_SELFHOST_TESTS_OUT")
	if addr == "" || keep == "" {
		return
	}
	b, err := pprofGet(context.Background(), home, addr, "/debug/pprof/heap?gc=1")
	if err == nil {
		_ = os.MkdirAll(keep, 0o755)
		err = os.WriteFile(filepath.Join(keep, "heap-"+name+".pb.gz"), b, 0o644)
	}
	if err != nil {
		t.Logf("heap profile: %v", err)
	}
}

// workspaceMembers lists the members a rewritten workspace's root jk.toml names.
func workspaceMembers(t *testing.T, root string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "members") && strings.Contains(l, "[") {
			in = true
			continue
		}
		if !in {
			continue
		}
		if strings.HasPrefix(l, "]") {
			break
		}
		if q, _, ok := strings.Cut(strings.TrimPrefix(l, `"`), `"`); ok && strings.HasPrefix(l, `"`) {
			out = append(out, q)
		}
	}
	if len(out) == 0 {
		t.Fatal("the workspace lists no members")
	}
	return out
}

// caseCounts are one member's test cases in a -O jsonl run.
type caseCounts struct {
	total, passed, failed, skipped int
	firstFailures                  string
	// stacks are the first failures' messages and stack heads, for the log.
	stacks []string
}

// countCases counts member's own cases (jk test -m runs, or replays, its prerequisites' too).
func countCases(t *testing.T, stdout, member string) caseCounts {
	t.Helper()
	var c caseCounts
	var names []string
	for _, ev := range events(t, stdout) {
		if ev["type"] != "test-case" || ev["member"] != member {
			continue
		}
		res, _ := ev["result"].(map[string]any)
		if res == nil {
			res = ev
		}
		c.total++
		switch res["outcome"] {
		case "passed":
			c.passed++
		case "skipped":
			c.skipped++
		default:
			c.failed++
			if len(names) < 3 {
				id, _ := res["test"].(map[string]any)
				msg, _ := res["message"].(string)
				names = append(names, fmt.Sprintf("%v %v: %s", id["container"], id["case"], firstLineOf(msg, 100)))
				st, _ := res["stack"].(string)
				lines := strings.Split(st, "\n")
				if len(lines) > 12 {
					lines = lines[:12]
				}
				c.stacks = append(c.stacks, fmt.Sprintf("%v %v: %s\n%s", id["container"], id["case"], msg, strings.Join(lines, "\n")))
			}
		}
	}
	c.firstFailures = strings.Join(names, "; ")
	return c
}

// firstProblem is the first error diagnostic of a failed run, else its last lines.
func firstProblem(r result) string {
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.Contains(l, `"severity":"error"`) {
			return firstLineOf(l, 300)
		}
	}
	return firstLineOf(tail(r.stdout+r.stderr, 3), 300)
}

func firstLineOf(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// pprofGet fetches path from the pprof server JKD_PPROF names on the daemon of home, with that
// daemon's HTTP token (pprof answers nothing without it).
func pprofGet(ctx context.Context, home, addr, path string) ([]byte, error) {
	tok, err := os.ReadFile(transport.Paths(home).HTTPToken)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pprof %s: %s", path, resp.Status)
	}
	return io.ReadAll(resp.Body)
}
