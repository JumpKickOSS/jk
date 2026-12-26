// Package e2e drives the real jk binary as processes (the client, the daemon it spawns as `jk
// daemon run`, the go command's cache program `jk gocacheprog`) against real Go workspaces, each
// test with a private jk home, plain or -O jsonl output and no network.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol/validate"
)

// bin is where TestMain built the binaries ("" when go is missing).
var bin string

// binEnv, when set, names a directory already holding the binaries: a child test binary's of this
// package's own tests (the parent built them), or binaries cross-built for a machine with no Go
// (scripts/ci/remote-windows.sh). TestMain builds none and needs no go on PATH; a test that runs
// a Go build of its own needs one all the same.
const binEnv = "JK_E2E_BIN"

func TestMain(m *testing.M) {
	if path := os.Getenv(reaperEnv); path != "" {
		os.Exit(reaperMain(path))
	}
	// The slot pools (parallel) bound how many tests run at once; go test's own -parallel would
	// count the tests waiting for a slot as running, and a queue of JVM tests would hold back the
	// others. Unless -parallel was given, it is lifted.
	flag.Parse()
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "test.parallel" })
	if !given {
		_ = flag.Set("test.parallel", "1024")
	}
	os.Exit(func() int {
		prebuilt := os.Getenv(binEnv)
		if _, err := exec.LookPath("go"); err != nil && prebuilt == "" {
			fmt.Println("e2e: no go binary on PATH; every test skips")
			return m.Run()
		}
		// Every daemon a test causes is stopped, however this binary ends (reap_test.go).
		stop, err := startReaping()
		if err != nil {
			fmt.Println(err)
			return 1
		}
		defer stop()
		if prebuilt != "" {
			bin = prebuilt
			return runTests(m)
		}
		dir, err := os.MkdirTemp("", "jk-e2e-bin-")
		if err != nil {
			fmt.Println(err)
			return 1
		}
		reg.addDir(dir)
		defer os.RemoveAll(dir)
		if gb, err := childGo(goEnv("GOROOT"), dir); err != nil {
			fmt.Println(err)
			return 1
		} else if gb != "" {
			useChildGo(gb)
		}
		root, err := repoRoot()
		if err != nil {
			fmt.Println(err)
			return 1
		}
		cmd := exec.Command("go", "build", "-o", filepath.Join(dir, exe("jk")), "./cmd/jk")
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			fmt.Printf("e2e: building jk: %v\n%s", err, b)
			return 1
		}
		if productInputs.paths, err = listProductInputs(root); err != nil {
			fmt.Println("e2e:", err)
			return 1
		}
		// One Go build cache for every test's children (GOCACHE is not in jk's keys,
		// internal/gopack/goenv.go): a test builds what it builds, not the standard library from
		// nothing again (2 to 3 s of each Go test alone, about 7 at the suite's load). It is in the
		// binaries' directory, so whatever removes that removes it. A test that measures or needs
		// a cold cache takes its own (env.coldGoCache).
		goCache = filepath.Join(dir, "gocache")
		bin = dir
		return runTests(m)
	}())
}

// goCache is the Go build cache the tests' children share ("" in a child test binary, whose
// tests each get their own).
var goCache string

// runTests runs the tests, the serial phase timed from now (see parallel).
func runTests(m *testing.M) int {
	serialPhase.handOff()
	return m.Run()
}

func repoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Dir(wd), nil
}

// selfHostTree is the Java tree the self-host tests and benches build: src (JK_E2E_SELFHOST) when
// it names a directory, else, for "" or "1", this repository's packs/java/jvm (the Java the pack
// is built from).
func selfHostTree(t *testing.T, src string) string {
	t.Helper()
	if src != "" && src != "1" {
		return src
	}
	root, err := repoRoot()
	if err != nil {
		t.Skip(err)
	}
	return filepath.Join(root, "packs", "java", "jvm")
}

// lockTree runs this jk's `jk lock` over the copy of a Java tree at tree in e's private home and
// stores, or fails the test saying why: a tree the released jk locked is in that jk's form.
func lockTree(t testing.TB, e *env, tree string) {
	t.Helper()
	r := e.jk(tree, "lock")
	if r.code != 0 {
		t.Fatalf("jk lock of %s: %s", tree, r)
	}
	t.Logf("jk lock of the copy: %v", r.wall)
}

// env is one test's world: a jk home, a Go build cache, and the environment every process gets.
type env struct {
	t    *testing.T
	home string
	user string // the children's HOME, USERPROFILE and user.home
	vars []string
	// timeout bounds one jk run (10 minutes when zero).
	timeout time.Duration
	// stdin is the next runs' standard input (none when empty).
	stdin string
	// stdoutTo, when set, is the file the next runs' standard output goes to; the result keeps
	// its last MiB (a suite's million -O jsonl lines would otherwise be held by the test).
	stdoutTo string
	// attr, when set, is how every process of the env starts (Windows: with another token, as
	// the user's unelevated processes beside an elevated test).
	attr *syscall.SysProcAttr
	// online is a test that needs the network whole: a toolchain it downloads is no failure.
	online bool
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.max; over > b.max {
		b.buf = append([]byte(nil), b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	if len(b.buf) > b.max {
		return string(b.buf[len(b.buf)-b.max:])
	}
	return string(b.buf)
}

// privateUserEnv points every variable a tool derives a user directory from at user.
func privateUserEnv(t *testing.T, user string) []string {
	t.Helper()
	vars := []string{"HOME=" + user, "USERPROFILE=" + user,
		"JAVA_TOOL_OPTIONS=-Duser.home=" + user}
	for k, rel := range map[string]string{"XDG_CONFIG_HOME": ".config", "XDG_CACHE_HOME": ".cache",
		"XDG_DATA_HOME": ".local/share", "XDG_STATE_HOME": ".local/state",
		"APPDATA": "AppData/Roaming", "LOCALAPPDATA": "AppData/Local"} {
		vars = append(vars, k+"="+filepath.Join(user, filepath.FromSlash(rel)))
	}
	if err := os.MkdirAll(user, 0o700); err != nil {
		t.Fatal(err)
	}
	return vars
}

// goEnv is one `go env` value of the test process (the real one).
func goEnv(key string) string {
	out, err := exec.Command("go", "env", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func newEnv(t *testing.T) *env {
	t.Helper()
	if bin == "" {
		t.Skip("no go binary on PATH")
	}
	recordProductInputs()
	parallel(t, generalSlots)
	tmp := shortTempDir(t)
	// The test's t.TempDir (fixture copies, workspaces) is made now, so its removal is registered
	// before the daemon's stop and runs after it: Windows refuses to delete a directory or an
	// executable a live daemon or pack process still holds ("being used by another process",
	// "Access is denied"), and a test whose first t.TempDir came after newEnv failed in cleanup.
	_ = t.TempDir()
	e := &env{t: t, home: filepath.Join(tmp, "jkhome"), user: filepath.Join(tmp, "user")}
	gocache := goCache
	if gocache == "" {
		gocache = filepath.Join(tmp, "gocache")
	}
	// Registered before anything can start a daemon for it: whatever ends this test, the home's
	// daemon is stopped (in this cleanup, else at the end of TestMain, else by the reaper).
	reg.addHome(e.home)
	t.Cleanup(e.keepLogs) // after the checks below, which may fail the test
	t.Cleanup(e.noOutsideToolchain)
	t.Cleanup(e.reportSilentHost)
	t.Cleanup(e.stopDaemon)
	// The user's home is never a child's: whatever a tool derives from it (a Maven settings file,
	// a toolchain glob under ~, a config or cache directory) lands in the test's own. The JVM
	// takes user.home from the password database, not HOME, hence the JAVA_TOOL_OPTIONS.
	keep := map[string]bool{"PATH": true, "SYSTEMROOT": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		// Windows' own variables, which name no user's directory: where programs are installed
		// (an installer finds Git's ssh-keygen.exe there), how a program name becomes a file
		// (PATHEXT), the shell, the drive and the processor.
		"PROGRAMFILES": true, "PROGRAMFILES(X86)": true, "PROGRAMW6432": true, "PROGRAMDATA": true,
		"SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true, "OS": true,
		"PROCESSOR_ARCHITECTURE": true, "NUMBER_OF_PROCESSORS": true,
		"GOMODCACHE": true, "GOPATH": true, "GOROOT": true, "XDG_RUNTIME_DIR": true,
		// jkd's opt-in diagnostics (internal/daemoncmd/debug.go), for profiling a daemon a test spawns.
		"JKD_PPROF": true, "JKD_HEAP_PEAKS": true, "JKD_CPU_PROFILE": true, "JKD_GRAPH_PARSE_BYTES": true,
		// The Java pack's one-tools-process launch, to run the Java tests in that shape too.
		"JK_PACK_JAVA_ONE_TOOLS": true,
		// The Java graph facts off (every report empty), to measure what they cost.
		"JK_GRAPH_FACTS": true,
		// The Java pack's diagnostics: host method times, JVM flags for the compiler (JFR, GC logs).
		"JK_PACK_TIMINGS": true, "JK_PACK_JAVAC_JVM_ARGS": true, "JK_PACK_HOST_JVM_ARGS": true, "JK_PLAN_CACHE_DEBUG": true,
		// jk's and jkd's phase trace (internal/phases): where a cheap path's wall goes.
		"JK_PHASES": true,
		// Compiles run ahead of a cold resolve's end (pipeline.EarlyEnv=0 turns them off), to measure them.
		"JK_EARLY": true,
		// jkd's memory measurement settings (docs/design/leases.md).
		"JK_MEMORY_LEARN": true, "JK_MEMORY_BUDGET": true, "JK_LEASE_TRACE": true,
		// The Java pack's lint and Quarkus plugins forked in a worker JVM of their own (=0), to measure what running them in the pack host saves.
		"JK_PACK_PLUGINS_IN_HOST": true,
		// Where the pack fetches the plugin SDK and jk's own artifacts (jumpkick.build/repo by
		// default): a local stand-in before a release serves them (scripts/release/rehearse.sh).
		"JK_OFFICIAL_REPO_URL": true,
		// The Go pack's cache through jk's CAS (=1), off by default.
		"JK_GO_CACHEPROG": true}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if keep[k] || (runtime.GOOS == "windows" && keep[strings.ToUpper(k)]) { // Windows' names ignore case
			e.vars = append(e.vars, kv)
		}
	}
	// Nothing a test starts may name the owner's jk home, store or Maven repository: PATH entries
	// inside them are dropped (run checks every child's environment).
	e.vars = javatest.Stores{}.Env(e.vars)
	e.vars = append(e.vars, privateUserEnv(t, e.user)...)
	if !slices.ContainsFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "GOMODCACHE=") }) {
		// The module cache is read, never written (GOPROXY=off); it moved with HOME otherwise.
		if mc := goEnv("GOMODCACHE"); mc != "" {
			e.vars = append(e.vars, "GOMODCACHE="+mc)
		}
	}
	e.vars = append(e.vars,
		"JK_HOME="+e.home,
		// A jk built with the jke2e tag (the fixture site's releases) runs only with JK_HOME and
		// the user's home under this (internal/daemoncmd/hooks_jke2e.go).
		"JK_E2E_TMP="+tmp,

		"GOCACHE="+gocache,
		"GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=", "GONOSUMDB=", "GOSUMDB=off",
		"NO_COLOR=1",
		// jk agents and jk new wire every agent jk knows, not those this machine happens to have
		// on PATH (what they write differed between a workstation and CI).
		"JK_AGENTS=all",
		// A forge's own CLI (gh, glab) reads the user's real login from a keychain: never asked.
		"JK_FORGE_CLI=0",
	)
	return e
}

// coldGoCache gives this env's children a Go build cache of their own, empty: for a test that
// measures a first build (TestWallGoTiny's budgeted go.tiny.first-build.wall), or one whose proof
// needs the compiles a warm cache would answer (TestGoNothingCompilesAfterTheVerbReturns). Called
// right after newEnv, before anything starts a daemon (which keeps the environment it started
// with).
func (e *env) coldGoCache() {
	e.t.Helper()
	cold := "GOCACHE=" + filepath.Join(filepath.Dir(e.home), "gocache")
	for i, kv := range e.vars {
		if strings.HasPrefix(kv, "GOCACHE=") {
			e.vars[i] = cold
		}
	}
}

// sub is e for subtest t: the same home and daemon, its runs failing t (a subtest must not fail
// its parent from its own goroutine), and a copy of the environment, so what the subtest adds to
// its vars stays its own. The daemon outlives t, so before t's temp directory goes, t waits for
// what jkd writes there after a build returned (lateWritesDone), then removes it, waiting out on
// Windows a child jkd still runs in it (removeHeld).
func (e *env) sub(t *testing.T) *env {
	// t's temp directory is made now, so testing's removal of it is registered before these and
	// runs after them, finding nothing left.
	root := filepath.Dir(t.TempDir())
	t.Cleanup(func() {
		if err := removeHeld(t, root); err != nil {
			t.Errorf("removing the subtest's directory under its parent's daemon: %v", err)
		}
	})
	t.Cleanup(func() { lateWritesDone(t, root) })
	c := *e
	c.t = t
	c.vars = slices.Clone(e.vars)
	return &c
}

// lateWritesDone waits until every stale-anchor file a results file under root promises is
// written. A passing build in a graph-active workspace returns with its results file whole; the
// file says the check is running and names its anchors file, which jkd writes once the workspace
// has been quiet and the graph refreshed (internal/front anchors.go). A test whose directory
// outlives its daemon never sees it; one removed under a live daemon (a subtest's) raced it: the
// removal failed with the output directory not empty. The file not written within a minute
// fails t: the results promised it.
func lateWritesDone(t *testing.T, root string) {
	t.Helper()
	var promised []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "jk-results.md" {
			return nil
		}
		b, _ := os.ReadFile(p)
		if _, after, ok := strings.Cut(string(b), "## Stale anchors being checked\n"); ok {
			if m := anchorsPromise.FindStringSubmatch(after); m != nil {
				promised = append(promised, m[1])
			} else {
				t.Errorf("%s says the stale-anchor check is running and names no file:\n%s", p, b)
			}
		}
		return nil
	})
	for _, p := range promised {
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(p); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("%s, which the results promised, was not written within a minute", p)
				break
			}
		}
	}
}

// anchorsPromise finds the anchors file in a results file's "Stale anchors being checked" section.
var anchorsPromise = regexp.MustCompile("its result will be in `([^`]+)`")

// Tests run in parallel: each top-level test that makes an env (a private home, its own daemon)
// runs beside the others from its first newEnv or javaEnv call on, holding one slot of a pool
// until it ends. A test that starts JVMs takes a slot of the JVM pool instead (a pack host and a
// compile worker are about 1.5 GiB together, with room for a test's own JVMs), so the run's memory
// stays bounded on a shared machine. The pools are sized from the machine when the run starts
// (generalSlotsFor, jvmSlotsFor); JK_E2E_PARALLEL and JK_E2E_JAVA_PARALLEL override them.
// JK_E2E_SERIAL=1 runs every test alone, and so does JK_E2E_PERF=1 (it measures the budgeted
// walls: walls_test.go). A subtest is never made parallel here (a table's rows often share their
// parent's directory in order): its top-level test is. A test that set the process environment
// (t.Setenv) stays serial: Go refuses both.
var (
	generalSlots = make(chan struct{}, slotCount("JK_E2E_PARALLEL", generalSlotsFor(runtime.NumCPU())))
	jvmSlots     = make(chan struct{}, slotCount("JK_E2E_JAVA_PARALLEL", jvmSlotsFor(proc.ReadHostMemory().Available, runtime.NumCPU())))
	parallelized sync.Map // *testing.T already made parallel (or left serial)
)

// generalSlotsFor is the general pool for a machine of cpus: a quarter of them, 2 to 8.
func generalSlotsFor(cpus int) int { return min(8, max(2, cpus/4)) }

// jvmSlotGiB is the memory a test holding a JVM slot may take: its pack host and workers, the
// JVMs its tests start, and room for the general tests beside it.
const jvmSlotGiB = 3

// jvmSlotsFor is the JVM pool for a machine with available bytes of memory free (-1: the OS did
// not say) and cpus: a slot per 3 GiB, at most one per four-thirds of a CPU (a JVM test keeps
// about one busy, its compiles and the general tests the rest), 2 to 8.
func jvmSlotsFor(available int64, cpus int) int {
	n := 2
	if available > 0 {
		n = int(available / (jvmSlotGiB << 30))
	}
	return min(8, max(2, min(n, cpus*3/4)))
}

func slotCount(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil && n > 0 {
		return n
	}
	return def
}

// serialBudget is how much CPU a test may spend alone before it goes parallel. Go runs every
// top-level test up to its t.Parallel alone, one after another, and no parallel test resumes until
// all have paused or ended: work before newEnv (a release built, a child test binary waited for, a
// table whose rows make the envs) held back the whole package, 35 s of each run and 200 s under
// -race. The budget is CPU, this process's and its finished children's, not wall time: a few
// skipping tests took 4.3 s of wall inside TestRepository's build beside the gate's other suites,
// no test at fault, and a machine's load must not fail a test. A hosted Windows runner's slower
// cores spent 1.1 s on what the tests that skip before one do.
const serialBudget = 2 * time.Second

// serialPhase times the tests that run alone. Top-level tests run alone one after another, so
// the CPU spent since the last hand-off (the run's start, a test going parallel, a test that ran
// alone ending, the end of a parallel test: a -count run's next round starts after the last) is
// what the test now calling parallel has spent alone, with any test before it that never calls
// newEnv.
var serialPhase serialClock

type serialClock struct {
	sync.Mutex
	mark    time.Time
	markCPU time.Duration
	tops    map[string]bool // top-level tests whose own run called parallel, or alone
}

// clear records that the top-level test top called parallel or alone: its subtests' envs pass.
func (s *serialClock) clear(top string) {
	s.Lock()
	defer s.Unlock()
	if s.tops == nil {
		s.tops = map[string]bool{}
	}
	s.tops[top] = true
}

// cleared says whether the top-level test top called parallel or alone.
func (s *serialClock) cleared(top string) bool {
	s.Lock()
	defer s.Unlock()
	return s.tops[top]
}

// alone marks t, a top-level test that measures (a session series, a benchmark's arms), as
// running alone by design: its subtests make their envs one after another while every other test
// waits, since a figure taken beside other work measures the machine's load. Its subtests' envs
// then pass the guard in parallel, and what it spent is not charged to the test that goes
// parallel after it. A test that only wants to run beside the others calls parallel instead.
func alone(t *testing.T) {
	t.Helper()
	if strings.Contains(t.Name(), "/") {
		t.Fatalf("alone(t) marks a top-level test; %s is a subtest", t.Name())
	}
	parallelized.Store(t, true)
	serialPhase.clear(t.Name())
	t.Cleanup(func() { serialPhase.handOff() })
}

// handOff marks a hand-off now and returns the CPU (processCPU) and the wall time since the
// previous one.
func (s *serialClock) handOff() (cpu, wall time.Duration) {
	s.Lock()
	defer s.Unlock()
	now, c := time.Now(), processCPU()
	cpu, wall = c-s.markCPU, now.Sub(s.mark)
	s.mark, s.markCPU = now, c
	return cpu, wall
}

// parallel makes t a parallel test holding a slot of pool, once per test; later calls (a second
// env, javaEnv's newEnv) do nothing. A top-level test that ran alone for more than serialBudget
// before it, or that stays serial and runs for longer, fails, and so does a subtest's call whose
// top-level test runs alone: the work must move after newEnv, or the top-level test must call
// parallel (or newEnv) itself.
func parallel(t *testing.T, pool chan struct{}) {
	t.Helper()
	if _, done := parallelized.LoadOrStore(t, true); done {
		return
	}
	if os.Getenv("JK_E2E_SERIAL") == "1" || perfRun {
		return
	}
	if top, _, sub := strings.Cut(t.Name(), "/"); sub {
		if !serialPhase.cleared(top) {
			t.Errorf("%s runs alone, holding back every other test, while its subtests make envs: call parallel(t, pool) (or newEnv, javaEnv) at its top, or alone(t) if it measures", top)
		}
		return
	}
	alone, aloneWall := serialPhase.handOff()
	serialPhase.clear(t.Name())
	if alone > serialBudget {
		t.Errorf("work before newEnv runs alone (%v of CPU in %v here, or in a test before this one that never calls newEnv), holding back every other test: call newEnv (or javaEnv, parallel) first",
			alone.Round(time.Millisecond), aloneWall.Round(time.Millisecond))
	}
	if !tryParallel(t) {
		start, startWall := processCPU()-alone, time.Now().Add(-aloneWall)
		t.Cleanup(func() {
			if d := processCPU() - start; d > serialBudget {
				t.Errorf("ran alone for %v of CPU in %v, holding back every other test: it set the process environment (t.Setenv, t.Chdir); give its children the variable through the env's vars instead",
					d.Round(time.Millisecond), time.Since(startWall).Round(time.Millisecond))
			}
			serialPhase.handOff()
		})
		return
	}
	queued := time.Now()
	pool <- struct{}{}
	slotted := time.Now()
	waited := slotted.Sub(queued)
	if waited >= 100*time.Millisecond {
		t.Logf("waited %v for a slot", waited.Round(10*time.Millisecond))
	}
	t.Cleanup(func() { // registered first, so it runs after the env's own cleanups
		// go test's figure for a parallel test counts its wait for a slot, which late in a busy
		// suite is most of it: a test that ran 47 s was once filed as taking 18 minutes. Its own
		// wall is said beside it.
		if waited >= 100*time.Millisecond {
			t.Logf("ran %v after its slot (go test's figure adds the %v it waited)",
				time.Since(slotted).Round(10*time.Millisecond), waited.Round(10*time.Millisecond))
		}
		<-pool
		serialPhase.handOff()
	})
}

// tryParallel is t.Parallel, false when Go refuses it (the test called t.Setenv or t.Chdir:
// Parallel panics before it changes anything).
func tryParallel(t *testing.T) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	t.Parallel()
	return true
}

// metricsEnv names a file the performance gate reads (e2e/perfgate): each metric call appends one
// JSON line to it. Unset, metrics go only to the log.
const metricsEnv = "JK_E2E_METRICS"

var metricsMu sync.Mutex

// metric records one measurement: name (dotted, stable: e2e/perf-budgets.toml names it), its
// value in unit, the test, and the machine's one-minute load average now (a measurement on a
// loaded machine is no evidence; the gate shows the load beside it). A wall whose arm starts long
// before it is recorded takes the load at its start instead (metricAt).
func metric(t *testing.T, name string, value float64, unit string) {
	t.Helper()
	metricAt(t, name, value, unit, armStart{load: oneMinuteLoad()})
}

// armStart is when a measured arm began: the load then (oneMinuteLoad: nil where the OS gives none,
// recorded as absent and shown by the gate as unknown, never as 0), and for one of a ratio's two
// arms measured together in rounds, the round and the arm's place in it (0 first): the gate
// judges such a ratio by the rounds' own ratios (e2e/perfgate).
type armStart struct {
	load    *float64
	inRound bool
	round   int
	order   int
}

// startArm is the start of an arm of a ratio's round, now.
func startArm(round, order int) armStart {
	return armStart{load: oneMinuteLoad(), inRound: true, round: round, order: order}
}

// metricAt is metric for work that began at s.
func metricAt(t *testing.T, name string, value float64, unit string, s armStart) {
	t.Helper()
	shown := "unknown"
	if s.load != nil {
		shown = strconv.FormatFloat(*s.load, 'f', 1, 64)
	}
	if s.inRound {
		shown += fmt.Sprintf(", round %d, arm %d", s.round, s.order)
	}
	t.Logf("metric %s = %.3f %s (load %s)", name, value, unit, shown)
	path := os.Getenv(metricsEnv)
	if path == "" {
		return
	}
	rec := map[string]any{"metric": name, "value": value, "unit": unit, "test": t.Name(),
		"os": runtime.GOOS, "arch": runtime.GOARCH}
	if s.load != nil {
		rec["load"] = *s.load
	}
	if s.inRound {
		rec["round"], rec["order"] = s.round, s.order
	}
	line, _ := json.Marshal(rec)
	metricsMu.Lock()
	defer metricsMu.Unlock()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Errorf("%s: %v", metricsEnv, err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// oneMinuteLoad is the machine's one-minute load average, nil where the OS gives none cheaply: Linux
// reads /proc/loadavg, macOS asks sysctl (a few milliseconds); Windows keeps no load average, and
// its processors' load percentage (loadNow) takes PowerShell about a second, too long to sample
// at the start of a timed arm. The benchmarks' loadAvg (runtimehosts_bench_test.go, Linux only) is
// another thing: /proc/loadavg's whole line, for a log.
func oneMinuteLoad() *float64 {
	var text string
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/loadavg")
		if err != nil {
			return nil
		}
		text = string(b)
	case "darwin":
		out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output() // "{ 1.23 1.10 1.05 }"
		if err != nil {
			return nil
		}
		text = strings.Trim(strings.TrimSpace(string(out)), "{} ")
	default:
		return nil
	}
	f := strings.Fields(text)
	if len(f) == 0 {
		return nil
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return nil
	}
	return &v
}

// loadNow is the host's load as its OS says it: the 1-minute load average (Linux, macOS) or the
// processors' current load percentage (Windows).
func loadNow() string {
	switch runtime.GOOS {
	case "linux":
		if b, err := os.ReadFile("/proc/loadavg"); err == nil {
			return strings.Join(strings.Fields(string(b))[:3], " ")
		}
	case "darwin":
		if out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output(); err == nil {
			return strings.Trim(strings.TrimSpace(string(out)), "{} ")
		}
	case "windows":
		if out, err := exec.Command("powershell", "-NoProfile", "-Command",
			"(Get-CimInstance Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average").Output(); err == nil {
			return "cpu " + strings.TrimSpace(string(out)) + "%"
		}
	}
	return "unknown"
}

// slowTest skips t unless the suite was built with -tags slow. A slow test is one that takes
// minutes on its own (it builds and tests this whole repository, or graphs it, or ships a release
// with the Java pack in it): the default run stays a few minutes, and CI runs the slow ones too
// (go test -tags slow ./e2e), so nothing loses coverage.
func slowTest(t *testing.T) {
	t.Helper()
	if !slowTests {
		t.Skip("slow: go test -tags slow ./e2e runs it")
	}
}

// shortTempDir is a fresh directory directly under the temp root, removed after the test: the
// homes the children get live there, and t.TempDir's name (the test's, two levels deep) pushed
// the Unix sockets a jk suite binds under its sandbox past the 102 bytes the JDK allows, where
// jk's own ~/.jk keeps them short.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	reg.addDir(dir)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func exe(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

// result is one jk run.
type result struct {
	code           int
	stdout, stderr string
	wall           time.Duration
}

func (r result) String() string {
	return fmt.Sprintf("exit %d after %v\n--- stdout\n%s--- stderr\n%s", r.code, r.wall.Round(time.Millisecond), r.stdout, r.stderr)
}

// jk runs jk in dir with args.
func (e *env) jk(dir string, args ...string) result {
	e.t.Helper()
	return e.run(dir, nil, filepath.Join(bin, exe("jk")), args...)
}

// command is name with args as a child of this test: in dir, with the test's environment and
// extra, checked (checkEnv: JK_HOME and HOME the test's own, nothing naming the owner's). Every
// process a test starts by hand goes through it.
func (e *env) command(ctx context.Context, dir string, extra []string, name string, args ...string) *exec.Cmd {
	e.t.Helper()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), extra...)
	if err := e.checkEnv(cmd.Env); err != nil {
		e.t.Fatalf("%s %v: %v", name, args, err)
	}
	return cmd
}

func (e *env) run(dir string, extra []string, name string, args ...string) result {
	e.t.Helper()
	limit := e.timeout
	if limit == 0 {
		limit = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if abs, err := filepath.Abs(dir); err == nil && dir != "" {
		// As a shell (and os/exec with its own environment) gives it: jk's working directory is
		// spelled as the test spelled dir, through any link on the way, not by its real path.
		cmd.Env = append(cmd.Env, "PWD="+abs)
	}
	cmd.Env = append(cmd.Env, extra...)
	cmd.SysProcAttr = e.attr
	if err := e.checkEnv(cmd.Env); err != nil {
		e.t.Fatalf("%s %v: %v", name, args, err)
	}
	if stopping.Load() {
		e.t.Fatalf("%s %v: the test binary is stopping its daemons", name, args)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	var tail *tailBuffer
	if e.stdoutTo != "" {
		f, err := os.Create(e.stdoutTo)
		if err != nil {
			e.t.Fatal(err)
		}
		defer f.Close()
		tail = &tailBuffer{max: 1 << 20}
		cmd.Stdout = io.MultiWriter(f, tail)
	}
	if e.stdin != "" {
		cmd.Stdin = strings.NewReader(e.stdin)
	}
	t0 := time.Now()
	unlock := dieWithTest(cmd)
	err := cmd.Run()
	unlock()
	reg.noteDaemon(e.home)
	r := result{stdout: out.String(), stderr: errb.String(), wall: time.Since(t0)}
	if tail != nil {
		r.stdout = tail.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatalf("%s %v: %v", name, args, err)
	}
	return r
}

// checkEnv refuses a child environment that names the owner's jk home, store or Maven
// repository, or whose JK_HOME is not this test's private home.
func (e *env) checkEnv(vars []string) error {
	if err := javatest.Check(vars); err != nil {
		return err
	}
	if err := checkUserHome(vars, e.user); err != nil {
		return err
	}
	home := ""
	for _, kv := range vars {
		if v, ok := strings.CutPrefix(kv, "JK_HOME="); ok {
			home = v
		}
	}
	if home != e.home {
		return fmt.Errorf("a child process would get JK_HOME=%q, not the test's %s", home, e.home)
	}
	return nil
}

// checkUserHome refuses a child environment whose HOME, USERPROFILE or user.home is not user, or
// that names the real user's home anywhere a tool would derive a directory from.
func checkUserHome(vars []string, user string) error {
	real, _ := os.UserHomeDir()
	got := map[string]string{}
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			k = strings.ToUpper(k)
		}
		got[k] = v // the last one wins, as in exec
	}
	for _, k := range []string{"HOME", "USERPROFILE"} {
		if got[k] != user {
			return fmt.Errorf("a child process would get %s=%q, not the test's %s", k, got[k], user)
		}
	}
	if !strings.Contains(got["JAVA_TOOL_OPTIONS"], "-Duser.home="+user) {
		return fmt.Errorf("a child JVM would take user.home from the password database (JAVA_TOOL_OPTIONS=%q)", got["JAVA_TOOL_OPTIONS"])
	}
	// The suite's scratch roots may themselves lie under the real home (a CI runner's temporary
	// directory, /home/runner/work/_temp): only what is left once they are taken out counts. They
	// are TMPDIR (the test's user directory) and GOTMPDIR, else TMPDIR (every t.TempDir); a root
	// that is the real home itself, or not inside it, is not taken out.
	var scratch []string
	for _, root := range []string{os.TempDir(), os.Getenv("GOTMPDIR")} {
		if root == "" {
			continue
		}
		if root = filepath.Clean(root); real != "" && root != filepath.Clean(real) && javatest.Mentions(root, real) {
			scratch = append(scratch, root)
		}
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "MAVEN_OPTS", "GRADLE_USER_HOME", "M2_HOME"} {
		v := strings.ReplaceAll(got[k], user, "")
		for _, root := range scratch {
			v = strings.ReplaceAll(v, root, "")
		}
		if v != "" && real != "" && javatest.Mentions(v, real) {
			return fmt.Errorf("a child process would get %s=%q in the real home", k, v)
		}
	}
	return nil
}

// stopDaemon asks the home's jkd (if any) to stop now and waits for the process to exit: it
// releases its PID file first (a successor may start) and goes on writing under the home while
// it stops its hosts, which would race the test's cleanup. One that does not stop is killed.
func (e *env) stopDaemon() {
	reg.noteDaemon(e.home)
	reapHome(e.home, reg.daemonsOf(e.home), e.t.Logf)
}

// reportSilentHost prints, for a test that failed, what a pack host wrote to jkd's log when a call
// of it went silent: the home, and the log with it, is gone once the test ends.
func (e *env) reportSilentHost() {
	if !e.t.Failed() {
		return
	}
	b, err := os.ReadFile(transport.Paths(e.home).Log)
	if err != nil {
		return
	}
	if said := silentHost(string(b)); said != "" {
		e.t.Logf("jkd's log, from where a pack host went silent:\n%s", said)
	}
}

// logsDir is where a failed test's logs are kept: $JK_E2E_KEEP_LOGS, else on a CI runner a directory
// its jobs keep as an artifact (.github/actions/failed-logs); "" elsewhere.
func logsDir() string {
	if d := os.Getenv("JK_E2E_KEEP_LOGS"); d != "" {
		return d
	}
	if d := os.Getenv("RUNNER_TEMP"); d != "" && os.Getenv("CI") != "" {
		return filepath.Join(d, "jk-failed-logs")
	}
	return ""
}

// keptLogBytes is how much of a log's end keepLogsOf keeps.
const keptLogBytes = 4 << 20

// keepLogs keeps, for a test that failed, the logs in its home, which is gone once the test ends:
// jkd's, which holds what its pack hosts and workers wrote (a stack trace among it), and a JVM's
// own account of a crash.
func (e *env) keepLogs() {
	if !e.t.Failed() || logsDir() == "" {
		return
	}
	to := filepath.Join(logsDir(), strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>| `, r) {
			return '_'
		}
		return r
	}, e.t.Name()))
	if err := keepLogsOf(e.home, to); err != nil {
		e.t.Logf("keeping the logs of %s: %v", e.home, err)
	}
}

// keepLogsOf copies the end of every log under home to the directory to, by its path in home.
func keepLogsOf(home, to string) error {
	return filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() || !strings.HasSuffix(p, ".log") {
			return nil // a file that went meanwhile is no reason to lose the others
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if fi, err := f.Stat(); err == nil && fi.Size() > keptLogBytes {
			if _, err := f.Seek(-keptLogBytes, io.SeekEnd); err != nil {
				return err
			}
		}
		b, err := io.ReadAll(io.LimitReader(f, keptLogBytes))
		if err != nil || len(b) == 0 {
			return err
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return err
		}
		at := filepath.Join(to, rel)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		return os.WriteFile(at, b, 0o644)
	})
}

// noOutsideToolchain fails a test that downloaded a toolchain from another machine without
// JK_E2E_NETWORK=1: it passes for as long as that machine answers, and costs a download a run.
func (e *env) noOutsideToolchain() {
	if e.online || os.Getenv("JK_E2E_NETWORK") == "1" {
		return
	}
	for _, m := range downloadedToolchains(e.home) {
		e.t.Errorf("the test downloaded a toolchain, %s, and JK_E2E_NETWORK is not 1: give it one that is here (storeJDK), or gate it", m)
	}
}

// downloadedToolchains are the addresses on other machines that home's installed toolchains came from.
func downloadedToolchains(home string) []string {
	markers, _ := filepath.Glob(filepath.Join(home, "toolchains", "*", "*", ".jk-toolchain.json"))
	var out []string
	for _, p := range markers {
		var m toolchain.Marker
		b, err := os.ReadFile(p)
		if err != nil || json.Unmarshal(b, &m) != nil || m.URL == "" {
			continue
		}
		u, err := url.Parse(m.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		if h := u.Hostname(); h != "localhost" && !net.ParseIP(h).IsLoopback() {
			out = append(out, m.URL)
		}
	}
	return out
}

// storeJDK puts the JDK the test runs on (jdkHome) in the home's toolchain store, as an install of
// it is there: for a test that turns discovery off, which would download one for the pack host.
func (e *env) storeJDK() {
	e.t.Helper()
	home := jdkHome()
	b, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil {
		e.t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^JAVA_VERSION="([^"]+)"`).FindSubmatch(b)
	if m == nil {
		e.t.Fatalf("%s/release names no JAVA_VERSION", home)
	}
	mark := toolchain.Marker{Kind: "jdk", Identity: "temurin-" + string(m[1]), Vendor: "temurin", Version: string(m[1]),
		Platform: toolchain.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}, HomeSubdir: "home", InstalledMs: time.Now().UnixMilli()}
	dir := filepath.Join(e.home, "toolchains", mark.Kind, mark.Identity)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	link := os.Symlink
	if runtime.GOOS == "windows" {
		link = osfile.MakeJunction // needs no privilege, as a symbolic link there does
	}
	if err := link(home, filepath.Join(dir, mark.HomeSubdir)); err != nil {
		e.t.Fatal(err)
	}
	if b, err = json.Marshal(mark); err != nil {
		e.t.Fatal(err)
	}
	writeFile(e.t, filepath.Join(dir, ".jk-toolchain.json"), string(b))
}

// silentHostLines bounds silentHost: the threads of a host, with room for what is logged between.
const silentHostLines = 2000

// silentHost is what jkd's log says from the first line a pack host says a call's silence with, at
// most silentHostLines of it, each record as its message; empty when none did.
func silentHost(log string) string {
	lines := strings.Split(strings.TrimRight(log, "\n"), "\n")
	at := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, " has sent jkd nothing for ") })
	if at < 0 {
		return ""
	}
	said := lines[at:min(len(lines), at+silentHostLines)]
	for i, l := range said {
		var record struct{ Msg string }
		if json.Unmarshal([]byte(l), &record) == nil {
			said[i] = record.Msg
		}
	}
	return strings.Join(said, "\n")
}

// copyTree copies a directory tree.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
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

func fixture(t *testing.T, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), name)
	copyTree(t, filepath.Join("testdata", name), dst)
	return dst
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

var lineValidator = sync.OnceValues(validate.New)

// validatedPerType is how many lines of one type events validates in one output: a replayed suite
// prints tens of thousands of the same.
const validatedPerType = 100

// events reads -O jsonl output: one object per line, as the client prints them. Each line is one
// the published schema of its type accepts (validate.Line).
func events(t *testing.T, out string) []map[string]any {
	t.Helper()
	v, err := lineValidator()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	var evs []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not JSON: %s", line)
		}
		if typ, ok := m["type"].(string); ok && m["schema"] != nil {
			if seen[typ]++; seen[typ] <= validatedPerType {
				if err := v.Line([]byte(line)); err != nil {
					t.Errorf("a line no published schema accepts: %s\n%v", line, err)
				}
			}
		}
		evs = append(evs, m)
	}
	return evs
}

// stepStatuses maps "member step" to the step-finished status of a -O jsonl run.
func stepStatuses(t *testing.T, out string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, e := range events(t, out) {
		if e["type"] == "step-finished" {
			got[fmt.Sprint(e["member"], " ", e["step"])] = fmt.Sprint(e["status"])
		}
	}
	return got
}

func outcomeOf(t *testing.T, out string) map[string]any {
	t.Helper()
	for _, e := range events(t, out) {
		if e["type"] == "job-finished" {
			o, _ := e["outcome"].(map[string]any)
			return o
		}
	}
	t.Fatalf("no job-finished in\n%s", out)
	return nil
}

// out is the output tree of the workspace rooted at root, as jkd lays it out for this env's home:
// <root>/target with a jk.toml, else under the home (a repository with only native files). It is
// named by its real path, as jk names it (a hosted Windows runner's TEMP is an 8.3 short name).
func (e *env) out(root string, rel ...string) string {
	return filepath.Join(append([]string{workspace.OutputDir(osfile.RealPath(e.home), osfile.RealPath(root))}, rel...)...)
}

// The pools follow the machine: the general one its CPUs, the JVM one its free memory, bounded by
// its CPUs.
func TestPoolSizes(t *testing.T) {
	const gib = int64(1) << 30
	for _, c := range []struct {
		name          string
		cpus          int
		available     int64
		general, jvms int
	}{
		{"workstation, 24 threads, 24 GiB free", 24, 24 * gib, 6, 8},
		{"workstation, others holding memory", 24, 13 * gib, 6, 4},
		{"CI runner, 4 vCPUs, 13 GiB free", 4, 13 * gib, 2, 3},
		{"2 vCPUs", 2, 6 * gib, 2, 2},
		{"short of memory", 16, 4 * gib, 4, 2},
		{"memory unknown", 8, -1, 2, 2},
		{"large machine", 128, 512 * gib, 8, 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			if g, j := generalSlotsFor(c.cpus), jvmSlotsFor(c.available, c.cpus); g != c.general || j != c.jvms {
				t.Errorf("%d CPUs, %d GiB free: %d general and %d JVM slots, want %d and %d", c.cpus, c.available/gib, g, j, c.general, c.jvms)
			}
		})
	}
}
