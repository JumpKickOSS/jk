package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The budgeted walls of the default suite's small builds (e2e/perf-budgets.toml), measured where
// nothing else runs: JK_E2E_PERF=1 runs them, and runs every test of the package alone (parallel),
// so a wall is the build's and not the load of the tests beside it. scripts/ci/e2e.sh runs them so
// in a step of their own before the parallel suite (go test -run '^TestWall'); without
// JK_E2E_PERF they skip, and the suite's own tests (TestTinyBuild, TestJavaSingleModule) hold the
// same builds' behaviour.
//
// Measured inside the parallel suite on CI's four-CPU runners (load 28 to 32), jk's first build and
// go alone, 25 to 63 s each and 6 s apart, each got the share of the CPUs the tests beside it left:
// jk 36.7 s against go alone 24.3, then 52.2 against 50.2 on the same commit, 62.8 against 40.2 in
// another job. Taken back to back beside the suite on four CPUs of the workstation, the ratio spread
// from 0.79 to 1.50, and jk's first build with a second pass in it passed a third of the time; alone,
// 0.86 to 1.08, and the second pass failed every time (e2e/BENCH.md, branch tk-perf-budget).

// perfRun says whether this run measures the budgeted walls (JK_E2E_PERF=1).
var perfRun = os.Getenv("JK_E2E_PERF") == "1"

// wallTest skips t unless the run measures the walls.
func wallTest(t *testing.T) {
	t.Helper()
	if !perfRun {
		t.Skip("a budgeted wall: JK_E2E_PERF=1 measures it, with every test alone (scripts/ci/e2e.sh)")
	}
}

// The tiny Go module's first build from a cold Go build cache, and go alone doing the same work
// from a cold cache of its own, so the budget's ratio compares like with like; then the second
// build, a replay.
//
// Three rounds, the arms alternated (jk first in rounds 0 and 2, go alone first in round 1), each
// from a fresh env and cold caches. Each record names its round and its arm's place in it, and the
// gate judges the ratio by the median of the rounds' own ratios (e2e/perfgate), the second build
// by its value. With jk always first, CI's macOS and Windows runners failed the ratio at 1.93 and
// 2.42 where a quiet Mac measured 1.08-1.09 on the same commits: the first arm ran while the
// runner's boot load was still falling and before anything had read GOROOT's files, and the fresh
// jk binary's first exec (about 0.5 s on macOS) always landed in jk's arm (JK-4NQG7). So the
// binary is run once before either arm, and jkd is stopped after each jk arm, so an idle daemon
// never sits beside go alone. The first round still costs more on a runner just booted (macOS,
// load 35: jk 17.2 s, against 11.3 and 13.4 in the rounds after, most of it in the compiles and
// test link of a cold Go cache, not the plan); the median of the rounds leaves it out.
func TestWallGoTiny(t *testing.T) {
	wallTest(t)
	jk := filepath.Join(bin, exe("jk"))
	for round := range 3 {
		e := newEnv(t)
		e.coldGoCache() // from nothing, as on a fresh machine
		if round == 0 {
			// The fresh binary's first exec (the OS reading and checking it) is no arm's: --help
			// reads no file and dials no daemon.
			if r := e.run(t.TempDir(), nil, jk, "--help"); r.code != 0 {
				t.Fatalf("jk --help: %s", r)
			}
		}
		jkOrder := 0
		if round == 1 {
			jkOrder = 1
		}
		arms := []func(){func() { wallGoTinyJK(t, e, round, jkOrder) }, func() { wallGoTinyAlone(t, e, round, 1-jkOrder) }}
		if jkOrder == 1 {
			slices.Reverse(arms)
		}
		for _, arm := range arms {
			arm()
		}
	}
}

// wallGoTinyJK is the jk arm of a TestWallGoTiny round: the first build, in round 0 the second,
// then jkd stopped.
func wallGoTinyJK(t *testing.T, e *env, round, order int) {
	dir := fixture(t, "tiny")
	// The first build traces its phases (internal/phases; the jkd it starts inherits the file).
	trace := filepath.Join(t.TempDir(), "phases.txt")
	jk := filepath.Join(bin, exe("jk"))
	began := startArm(round, order)
	r := e.run(dir, []string{"JK_PHASES=" + trace}, jk, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("round %d, first build: %s", round, r)
	}
	first := r.wall
	metricAt(t, "go.tiny.first-build.wall", first.Seconds(), "s", began)

	// Where the first build's wall went, for a runner where it is slow: the job's own duration
	// (the rest is the client and jkd starting), its plan and each step, its notes, and the
	// plan's parts from jkd's trace (the toolchain bound, go env, go list).
	where := []string{"wall " + first.Round(time.Millisecond).String()}
	for _, ev := range events(t, r.stdout) {
		switch ev["type"] {
		case "note":
			where = append(where, fmt.Sprintf("note %q", ev["text"]))
		case "phase":
			where = append(where, fmt.Sprintf("%v %v", ev["phase"], ev["label"]))
		case "step-finished":
			where = append(where, fmt.Sprintf("%v %v ms", ev["step"], ev["durationMs"]))
		case "job-finished":
			if o, ok := ev["outcome"].(map[string]any); ok {
				where = append(where, fmt.Sprintf("job %v ms", o["durationMs"]))
			}
		}
	}
	if b, err := os.ReadFile(trace); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			// "jkd <pid> <start µs> <duration µs> <phase> k=v ...": the plan's parts.
			f := strings.Fields(line)
			if len(f) >= 5 && f[0] == "jkd" && slices.Contains([]string{"bind", "go.env", "go.list", "plan"}, f[4]) {
				us, _ := strconv.ParseInt(f[3], 10, 64)
				where = append(where, fmt.Sprintf("%s %d ms %s", f[4], us/1000, strings.Join(f[5:], " ")))
			}
		}
	}
	t.Logf("round %d, first build: %s", round, strings.Join(where, "; "))

	if round == 0 {
		// The same environment as the first (JK_PHASES too: the test step keys every variable).
		began := armStart{load: oneMinuteLoad()} // a max row: no other arm to pair with
		r = e.run(dir, []string{"JK_PHASES=" + trace}, jk, "-O", "jsonl", "build")
		if r.code != 0 {
			t.Fatalf("second build: %s", r)
		}
		metricAt(t, "go.tiny.second-build.wall", r.wall.Seconds(), "s", began)
	}
	e.stopDaemon()
}

// wallGoTinyAlone is the go-alone arm of a TestWallGoTiny round: the first build's work from a
// cold build cache of its own: go install, which links every main package as jk's go:build step
// does (go build ./... links none), then go test. What jk's first build is made of: CI's Windows
// runner took 44 to 66 s for jk's against 16 to 19 s for go alone (Linux 11 against 12, macOS 13),
// 40 s of it in the plan: discovery did not see the go on PATH through the tool cache's junction,
// and jk downloaded and installed a Go 1.25 of its own (the note TestTinyBuild's first build
// refuses).
func wallGoTinyAlone(t *testing.T, e *env, round, order int) {
	ref := fixture(t, "tiny")
	tmp := t.TempDir()
	cold := []string{"GOCACHE=" + filepath.Join(tmp, "gocache"), "GOBIN=" + filepath.Join(tmp, "bin")}
	began := startArm(round, order)
	var alone time.Duration
	var parts []string
	for _, args := range [][]string{{"install", "./..."}, {"test", "./..."}} {
		r := e.run(ref, cold, "go", args...)
		if r.code != 0 {
			t.Fatalf("go %v: %s", args, r)
		}
		alone += r.wall
		parts = append(parts, fmt.Sprintf("go %s %v", args[0], r.wall.Round(time.Millisecond)))
	}
	metricAt(t, "go.tiny.first-build.go-alone.wall", alone.Seconds(), "s", began)
	t.Logf("go alone: %s", strings.Join(parts, "; "))
}

// A single-module Java project's first build in a fresh home: the pack host and its compiler
// started, the fixture resolved from the seeded stores, compiled, tested and packaged.
func TestWallJavaSingleModule(t *testing.T) {
	wallTest(t)
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	metric(t, "java.single-module.first-build.wall", r.wall.Seconds(), "s")
}
