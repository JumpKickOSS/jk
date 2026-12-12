package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// casePack builds the toy pack in e2e/casepack and lays it down as packs/cases under packs: a
// pack named cases whose members are directories holding cases.json.
func casePack(t *testing.T, packs string) {
	t.Helper()
	packBin := filepath.Join(t.TempDir(), exe("case-pack"))
	build := exec.Command("go", "build", "-o", packBin, "./e2e/casepack")
	build.Dir = filepath.Dir(mustWd(t))
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the case pack: %v\n%s", err, b)
	}
	packDir := filepath.Join(packs, "cases")
	mkdir(t, packDir)
	copyFile(t, packBin, filepath.Join(packDir, exe("case-pack")), 0o755)
	write(t, filepath.Join(packDir, "pack.json"), `{"pack": "cases", "describe": "describe.json",
  "host": {"argv": ["${pack}/case-pack${exe}", "host"], "memory": {"defaultBytes": 67108864}}}`)
	desc, err := exec.Command(packBin, "--describe").Output()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(packDir, "describe.json"), string(desc))
}

// jkd's cost per test case (JK-DJ9N1): workers that report a million cases as fast as they can
// (the toy pack in e2e/casepack), through the real jk and jkd, half as worker events as each case
// finishes and half in a jk:jsonl report file jkd reads when the run ends (the Java pack's
// test driver reports so). jkd keeps counts and failures and streams the rest to disk: its
// resident set may grow by a few dozen bytes per case, not kilobytes (guava's 1.7 million cases
// took jkd to 10 GiB), and a case costs the run microseconds. Every consumer still sees the run:
// the client's live output names the failures, the results file counts every case, tests.jsonl
// holds every case, and the test history remembers each.
//
// JK_E2E_CASES sizes the run: by default 50,000 (the bound is per case, and holds at that size
// too), a million under -tags slow.
func TestManyTestCases(t *testing.T) {
	e := newEnv(t)
	tmp := t.TempDir()
	casePack(t, filepath.Join(tmp, "packs"))
	// jkd's idle pass (the heap returned to the system, which each -O jsonl leg waits for) half a
	// second after a job, not ten.
	e.vars = append(e.vars, "JK_PACKS="+filepath.Join(tmp, "packs"), "JKD_MAINTAIN_AFTER=500ms")
	t.Cleanup(func() {
		if t.Failed() {
			if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
				t.Logf("jkd's log, its end:\n%s", tail(string(b), 60))
			}
		}
	})

	n := 50_000 // under -short (checks.sh's -race run) the counts and consumers, not the bounds
	if slowTests {
		n = 1_000_000
	}
	if v, err := strconv.Atoi(os.Getenv("JK_E2E_CASES")); err == nil && v > 0 {
		n = v
	}
	const fail, skip = 3, 10 // per member
	ws := filepath.Join(tmp, "ws")
	members := []string{"streamed", "reported"}
	for _, m := range members {
		mkdir(t, filepath.Join(ws, m))
	}
	write(t, filepath.Join(ws, "jk.toml"), "[workspace]\nmembers = [\"streamed\", \"reported\"]\n")
	suite := func(cases int) {
		for _, m := range members {
			write(t, filepath.Join(ws, m, "cases.json"),
				fmt.Sprintf(`{"cases": %d, "classes": %d, "fail": %d, "skip": %d, "depth": 2, "report": %v}`,
					cases/2, max(1, cases/1000), fail, skip, m == "reported"))
		}
	}

	// Both members fail: --continue, or the first to fail cancels the other's execution mid-suite.
	// A small run first: the daemon, the pack host and the worker are up, and the one after
	// measures what the cases cost.
	suite(1000)
	if r := e.jk(ws, "test", "--continue"); r.code != 4 {
		t.Fatalf("warm-up run: want exit 4 (tests failed): %s", r)
	}
	base := daemonRSS(e.home)
	if base == 0 {
		t.Skip("no resident set for jkd on this platform")
	}

	suite(n)
	pid := transport.ReadPID(transport.Paths(e.home))
	jkdCPU, clientCPU := pidCPU(pid), childrenCPU()
	peak := sampleDaemon(e.home)
	r := e.jk(ws, "test", "--continue")
	top := peak.stop()
	jkdCPU, clientCPU = pidCPU(pid)-jkdCPU, childrenCPU()-clientCPU
	if r.code != 4 {
		t.Fatalf("want exit 4 (tests failed): %s", r)
	}
	growth := max(0, top-base)
	perCase := float64(growth) / float64(n)
	perCaseUs := float64(r.wall.Microseconds()) / float64(n)
	metric(t, "cases.jkd_peak_mib", float64(top)/(1<<20), "MiB")
	metric(t, "cases.jkd_growth_bytes_per_case", perCase, "B")
	metric(t, "cases.wall_us_per_case", perCaseUs, "us")
	metric(t, "cases.jkd_cpu_us_per_case", float64(jkdCPU.Microseconds())/float64(n), "us")
	metric(t, "cases.client_cpu_us_per_case", float64(clientCPU.Microseconds())/float64(n), "us")
	t.Logf("%d cases: jkd %s → peak %s (%.0f B per case), %v (%.1f µs per case); CPU jkd %v, client %v",
		n, mib(base), mib(top), perCase, r.wall.Round(time.Millisecond), perCaseUs, jkdCPU.Round(time.Millisecond), clientCPU.Round(time.Millisecond))

	// The live output names every failure, and the count of what ran.
	for i := 0; i < fail; i++ {
		if !strings.Contains(r.stdout+r.stderr, "expected:<") {
			t.Errorf("the client's output does not show the failures:\n%s", tail(r.stdout, 40))
			break
		}
	}
	// The results file counts every case; tests.jsonl holds every case; the history every test.
	md := readText(t, filepath.Join(ws, "target", "jk-results.md"))
	if want := fmt.Sprintf("%d", n/2*2); !strings.Contains(strings.ReplaceAll(md, ",", ""), want) {
		t.Errorf("jk-results.md does not count %d cases:\n%s", n, head(md, 40))
	}
	runDir := latestRunDir(t, e.home)
	cases, failed, skipped := countTestsJSONL(t, filepath.Join(runDir, "tests.jsonl"))
	if cases != n/2*2 || failed != 2*fail || skipped != 2*skip {
		t.Errorf("tests.jsonl: %d cases, %d failed, %d skipped; want %d, %d, %d", cases, failed, skipped, n/2*2, 2*fail, 2*skip)
	}
	hist := countLines(t, filepath.Join(filepath.Dir(filepath.Dir(runDir)), "test-history.jsonl"))
	if hist < n/2*2 {
		t.Errorf("test-history.jsonl: %d tests, want at least %d", hist, n)
	}

	// The bound: jkd's resident set grows by at most 24 MiB and 56 bytes per case (a million
	// cases: 77 MiB). What jkd keeps per case is about 21 bytes (the journal's 16-byte entry, its
	// 4-byte sort order, two bitsets), which the collector lets reach about twice that before it
	// runs: 57 to 68 bytes a case measured, on the workstation and CI's runners alike, the most
	// under load.
	// Not inside TestRepository's build of this repository (nestedEnv): that run shares the
	// runner with the suite that started it, which holds the bounds itself (on CI's 4-vCPU
	// slow-test runner the nested -O jsonl leg grew 35 MiB over its plain run, the outer one 27).
	bounds := !testing.Short() && !raceEnabled && os.Getenv(nestedEnv) == ""
	if limit := caseGrowthLimit(n); bounds && growth > limit {
		t.Errorf("jkd grew %s for %d cases (%.0f bytes per case), want at most %s", mib(growth), n, perCase, mib(limit))
	}
	// The wall per case is a metric, not a bound: the e2e suite runs its tests side by side, and a
	// million cases beside them measured 96 µs a case where alone they take 18 to 24.

	// -O jsonl: the client prints every case, more slowly than jkd reads a report; the run waits
	// for it rather than jkd holding what it has not sent (at most maxJobOutputBytes, 8 MiB, of
	// passed cases at once; jkd logs the most a job held). Measured against the same cases run
	// without it, each from a heap jkd has returned to the system (its idle pass, half a second
	// after a job): a base read before that pass is the last run's peak still mapped, after it
	// the heap the runtime keeps, so growth from "whatever the base was" passed or failed by
	// whether the runner was slow enough for the pass to land (CI's loaded runners: 46 and 54
	// MiB for 200,000 cases, against 0 when it had not).
	jn := n / 5
	suite(jn)
	leg := func(args ...string) (result, int64, int64, int64) {
		heapReturned(t, e.home)
		base := daemonRSS(e.home)
		peak := sampleDaemon(e.home)
		r := e.jk(ws, append(args, "test", "--continue")...)
		top := peak.stop()
		if r.code != 4 {
			t.Fatalf("%v: want exit 4 (tests failed): exit %d\n%s", args, r.code, tail(r.stderr, 20))
		}
		return r, top, max(0, top-base), lastHeldPeak(t, e.home)
	}
	_, _, plain, _ := leg()
	r, top, growth, held := leg("-O", "jsonl")
	if got := strings.Count(r.stdout, `"type":"test-case"`); got != jn/2*2 {
		t.Errorf("-O jsonl printed %d cases, want %d", got, jn/2*2)
	}
	metric(t, "cases.jsonl_jkd_peak_mib", float64(top)/(1<<20), "MiB")
	t.Logf("-O jsonl, %d cases: jkd peak %s, grew %s (%s without -O jsonl), held at most %s of cases, %v (%.1f µs per case)", jn, mib(top), mib(growth), mib(plain),
		mib(held), r.wall.Round(time.Millisecond), float64(r.wall.Microseconds())/float64(jn))
	// The cap itself, whatever the collector makes of it: one event over 8 MiB at most (an emitter
	// appends, then waits). A client that sent nothing for ten seconds would be let go and the cap
	// with it; that is a failure here too.
	if limit := int64(8<<20 + 64<<10); held > limit {
		t.Errorf("-O jsonl: jkd held %s of unsent cases at once, want at most %s", mib(held), mib(limit))
	}
	// The resident set, against what the run's cases weigh: the bytes the client received. Holding
	// them unsent would keep that many bytes live and up to twice that resident (the collector lets
	// the heap reach twice what is live); within the cap jkd keeps the 8 MiB held, a few MiB of
	// index, and the collector's headroom over them. Measured on four loaded CPUs: 8 to 15 MiB
	// over the plain run (22 to 24 before the stream stopped keeping a view of the log's array
	// across its writes, JK-4DV84), against 66 MiB received for these 200,000 cases; CI's loaded
	// 4-vCPU runners, whose collector runs late, read 44 before that change. The bound scales with
	// the run, the headroom does not: a fixed allowance over the plain run (40 MiB, then) was what a
	// runner at load 25 measured, not what jkd holds.
	// Only where the cases outweigh the cap twice over: a run whose cases all fit under the 8 MiB
	// jkd may hold says nothing about holding them (10,000 cases are 3.3 MiB, and a runner's
	// collector moved the resident set by more than that: 11.2 MiB against 7.3 plain).
	received := int64(len(r.stdout))
	if limit := plain + received; bounds && received > 2*(8<<20) && growth > limit {
		t.Errorf("-O jsonl: jkd grew %s for %d cases, %s without it; want at most %s (the plain run's growth and the %s of cases the client received)",
			mib(growth), jn, mib(plain), mib(limit), mib(int64(len(r.stdout))))
	}
}

// heapReturned waits, up to half a minute, until the home's jkd has returned its free heap to the
// system since its last job finished: its idle pass after a job (internal/daemoncmd returnFreed,
// JKD_MAINTAIN_AFTER after it). The pass may have run before this is called (a slow runner spends
// longer than the pass's quiet reading the last run's files), so the log is read for one after the
// last "job finished" line, not for one after the call.
func heapReturned(t *testing.T, home string) {
	t.Helper()
	returned := func() bool {
		b, _ := os.ReadFile(transport.Paths(home).Log)
		s := string(b)
		job := strings.LastIndex(s, `"msg":"job finished"`)
		return strings.LastIndex(s, `"msg":"idle: heap returned to the system"`) > job
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if returned() {
			return
		}
	}
	t.Logf("jkd did not return its heap within 30s of its last job")
}

// lastHeldPeak is the heldPeakBytes of the last "job finished" line in a home's jkd log: the most
// bytes of passed cases and output lines that job held at once.
func lastHeldPeak(t *testing.T, home string) int64 {
	t.Helper()
	b, err := os.ReadFile(transport.Paths(home).Log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var l struct {
			Msg  string `json:"msg"`
			Held *int64 `json:"heldPeakBytes"`
		}
		if json.Unmarshal([]byte(lines[i]), &l) == nil && l.Msg == "job finished" && l.Held != nil {
			return *l.Held
		}
	}
	t.Fatalf("no \"job finished\" line with heldPeakBytes in jkd's log")
	return 0
}

// daemonSampler keeps the largest resident set of a home's jkd, sampled every 50 ms.
type daemonSampler struct {
	stopc chan struct{}
	once  sync.Once
	done  chan int64
}

func sampleDaemon(home string) *daemonSampler {
	s := &daemonSampler{stopc: make(chan struct{}), done: make(chan int64, 1)}
	go func() {
		var peak int64
		tk := time.NewTicker(50 * time.Millisecond)
		defer tk.Stop()
		for {
			peak = max(peak, daemonRSS(home))
			select {
			case <-s.stopc:
				s.done <- max(peak, daemonRSS(home))
				return
			case <-tk.C:
			}
		}
	}()
	return s
}

func (s *daemonSampler) stop() int64 {
	s.once.Do(func() { close(s.stopc) })
	return <-s.done
}

// latestRunDir is the newest run directory of the only workspace in a home's journal.
func latestRunDir(t *testing.T, home string) string {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(home, "journal", "workspaces", "*", "runs", "*"))
	best, bestN := "", int64(-1)
	for _, d := range dirs {
		if n, err := strconv.ParseInt(filepath.Base(d), 10, 64); err == nil && n > bestN {
			best, bestN = d, n
		}
	}
	if best == "" {
		t.Fatalf("no run directory under %s", home)
	}
	return best
}

func countTestsJSONL(t *testing.T, path string) (cases, failed, skipped int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var l struct {
			Kind   string `json:"kind"`
			Result struct {
				Outcome string `json:"outcome"`
			} `json:"result"`
		}
		if err := dec.Decode(&l); err != nil {
			break
		}
		if l.Kind != "case" {
			continue
		}
		cases++
		switch l.Result.Outcome {
		case "failed":
			failed++
		case "skipped":
			skipped++
		}
	}
	return cases, failed, skipped
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func mib(b int64) string { return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20)) }

func head(s string, n int) string {
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "")
}

// jkd's cost per case through the Java pack (JK-DJ9N1), and the pack's test driver's: a generated
// JUnit suite of 100,000 cases in three classes, one failing, each case named at length with a
// character outside Latin-1 as commons-lang's 85,502 are (tens of MB of results), run by the real
// pack's test driver, which spools each case to disk rather than holding it (held, commons-lang's
// ran the driver out of heap) and reports them in a jk:jsonl file jkd reads as the run ends
// (guava's 1.7 million took jkd to 10 GiB). jkd's resident set may grow by a few dozen bytes per
// case; the client shows the failure, and the run's record holds every case. The driver's heap,
// sized from what jkd offers, holds 100,000 cases easily: that the spool holds none is the pack
// host's CaseSpoolTest.
//
// JK_E2E_JAVA_CASES sizes the suite (default 100,000).
func TestJavaManyCasesCostJkdLittle(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javamanycases")
	n := 100_000
	if v, err := strconv.Atoi(os.Getenv("JK_E2E_JAVA_CASES")); err == nil && v > 0 {
		n = v
	}
	for c := 0; c < 3; c++ {
		writeAll(t, filepath.Join(dir, fmt.Sprintf("src/test/java/many/Parity%dTest.java", c)), fmt.Sprintf(`package many;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.stream.IntStream;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

class Parity%[1]dTest {
    static final String PADDING = "against its remainder by two, one case of a hundred thousand, named at"
            + " length as a parameterized suite's cases often are, so that the results the driver collects"
            + " for the suite add up to tens of megabytes";

    static IntStream numbers() throws IOException {
        try (InputStream in = Parity%[1]dTest.class.getResourceAsStream("/count.txt")) {
            return IntStream.range(0, Integer.parseInt(new String(in.readAllBytes(), StandardCharsets.UTF_8).trim()));
        }
    }

    @ParameterizedTest(name = "{index} parity of {0} \u2192 " + PADDING)
    @MethodSource("numbers")
    void evenEveryOther(int n) {
        assertEquals((n %% 2 == 0) != (n == %[2]d), Parity.even(n));
    }
}
`, c, map[bool]int{true: 4321, false: -1}[c == 1]))
	}
	// Each class runs as many cases as count.txt says. A run of three each first: the pack, the
	// test driver and the graph of the sources are warm, and what the cases cost jkd is measured
	// from there.
	count := filepath.Join(dir, "src/test/resources/count.txt")
	mkdir(t, filepath.Dir(count))
	write(t, count, "3\n")
	if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 {
		t.Fatalf("jk test, three cases a class: %s", r)
	}
	waitDaemonQuiet(t, e, 2*time.Minute) // the graph's pass after a build, before the baseline
	write(t, count, fmt.Sprintf("%d\n", n/3))
	pid := transport.ReadPID(transport.Paths(e.home))
	base, cpu := daemonRSS(e.home), pidCPU(pid)
	if base == 0 {
		t.Skip("no resident set for jkd on this platform")
	}
	peak := sampleDaemon(e.home)
	r := e.jk(dir, "test")
	top := peak.stop()
	cpu = pidCPU(pid) - cpu
	if r.code != 4 || !strings.Contains(r.stdout+r.stderr, "4322 parity of 4321") || strings.Contains(r.stdout+r.stderr, "OutOfMemoryError") {
		t.Fatalf("jk test: want exit 4 and the failure named: %s", r)
	}
	growth := max(0, top-base)
	perCase := float64(growth) / float64(n/3*3)
	metric(t, "javacases.jkd_peak_mib", float64(top)/(1<<20), "MiB")
	metric(t, "javacases.jkd_growth_bytes_per_case", perCase, "B")
	metric(t, "javacases.wall_s", r.wall.Seconds(), "s")
	t.Logf("%d JUnit cases: jkd %s → peak %s (%.0f B per case), jk test %v, jkd CPU %v",
		n/3*3, mib(base), mib(top), perCase, r.wall.Round(time.Millisecond), cpu.Round(time.Millisecond))
	runDir := latestRunDir(t, e.home)
	if cases, failed, _ := countTestsJSONL(t, filepath.Join(runDir, "tests.jsonl")); cases != n/3*3 || failed != 1 {
		t.Errorf("tests.jsonl: %d cases, %d failed; want %d, 1", cases, failed, n/3*3)
	}
	if limit := caseGrowthLimit(n); growth > limit {
		t.Errorf("jkd grew %s for %d cases (%.0f bytes per case), want at most %s", mib(growth), n, perCase, mib(limit))
	}
}

// waitDaemonQuiet waits until jkd runs no job and no graph work (a pass or a refresh running;
// a queued pass is not work) on three status reads in a row 200 ms apart (the refresh after a
// build starts once the workspace has been quiet for 150 ms), at most limit, after which it says
// so and goes on: what follows is a measurement, and a wait that never settles is in its log.
func waitDaemonQuiet(t *testing.T, e *env, limit time.Duration) {
	t.Helper()
	start := time.Now()
	for quiet := 0; quiet < 3; time.Sleep(200 * time.Millisecond) {
		st := e.daemonStatus()
		busy := len(st.Jobs) > 0
		for _, b := range st.Background {
			busy = busy || b.State == "running"
		}
		if !busy {
			quiet++
			continue
		}
		quiet = 0
		if time.Since(start) > limit {
			t.Logf("jkd still busy %v after the build: %d jobs, background %+v", limit, len(st.Jobs), st.Background)
			return
		}
	}
	t.Logf("jkd quiet %v after the build", time.Since(start).Round(100*time.Millisecond))
}

// caseGrowthLimit is how much jkd's resident set may grow for a run of n cases: 24 MiB of
// buffers and collector headroom, and 56 bytes a case (it keeps about 21, which the collector
// lets reach twice that before it runs). The fixed part is what a job costs whatever its cases:
// at 50,000 cases it is most of the limit, and a Windows runner grew 19.1 MiB where 16 MiB and
// the cases allowed 18.7. A jkd that keeps every case whole grows 48 MiB at 50,000.
func caseGrowthLimit(n int) int64 { return 24<<20 + 56*int64(n) }
