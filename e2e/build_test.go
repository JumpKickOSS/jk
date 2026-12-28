package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// A module with only go.mod (no jk.toml): build green, a second build served from the cache, an
// edit that re-runs only what it touches, a compile error with a located diagnostic.
func TestTinyBuild(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")

	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	for _, ev := range events(t, r.stdout) {
		// The go on PATH (the one running this test, or TestMain's copy of it when it lies in the
		// owner's jk home: childGo) satisfies the fixture's go line: a first build that installs a
		// Go of its own did not see it. On the hosted Windows runners it is reached through a
		// junction, which discovery skipped: 40 s of a 54 s first build.
		if s, _ := ev["text"].(string); ev["type"] == "note" && strings.HasPrefix(s, "installing toolchain:go") {
			t.Errorf("first build: %s, though the go on PATH satisfies go.mod", s)
		}
	}
	// A repository with a go.mod and no jk.toml gets nothing written into it: its outputs live
	// under jk's home.
	for _, f := range []string{"go/bin/" + runtime.GOOS + "-" + runtime.GOARCH + "/" + exe("tiny"), "jk-results.md"} {
		if _, err := os.Stat(e.out(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}

	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	// Nothing changed: the second build replays both steps without go, the tests too (the first
	// build's pass is kept though go ran them rather than answering them from its cache).
	for _, step := range []string{"go:build", "go:test"} {
		if st[". "+step] != "cached" {
			t.Errorf("second build: %s is %q, want cached (%v)", step, st[". "+step], st)
		}
	}

	// Touch calc: build (which links the binaries) and the tests run again.
	write(t, filepath.Join(dir, "calc", "calc.go"), "// Package calc is the e2e fixture's library.\npackage calc\n\n// Add returns a + b.\nfunc Add(a, b int) int { return b + a }\n\n// Mul returns a * b.\nfunc Mul(a, b int) int { return a * b }\n")
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build after an edit: %s", r)
	}
	st = stepStatuses(t, r.stdout)
	want := map[string]string{". go:build": "succeeded", ". go:test": "succeeded"}
	for k, v := range want {
		if st[k] != v {
			t.Errorf("after an edit: %s is %q, want %q (%v)", k, st[k], v, st)
		}
	}

	// A compile error: exit 1 and a diagnostic located in calc/calc.go.
	write(t, filepath.Join(dir, "calc", "calc.go"), "package calc\n\nfunc Add(a, b int) int { return a + undefinedThing }\n\nfunc Mul(a, b int) int { return a * b }\n")
	r = e.jk(dir, "build")
	if r.code != 1 {
		t.Fatalf("compile error: want exit 1: %s", r)
	}
	if !strings.Contains(r.stdout+r.stderr, "calc/calc.go:3:") || !strings.Contains(r.stdout+r.stderr, "undefinedThing") {
		t.Errorf("compile error not located:\n%s", r)
	}
	rj := e.jk(dir, "-O", "jsonl", "build")
	found := false
	for _, ev := range events(t, rj.stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		loc, _ := d["location"].(map[string]any)
		if loc != nil && loc["file"] == "calc/calc.go" && loc["line"] == float64(3) {
			found = true
		}
	}
	if !found {
		t.Errorf("no diagnostic at calc/calc.go:3 in\n%s", rj.stdout)
	}
	if o := outcomeOf(t, rj.stdout); o["exitCode"] != float64(1) {
		t.Errorf("outcome %v", o)
	}
}

// The tiny fixture's test verbs in one home, each subtest on a fresh copy of the fixture (its own
// workspace, journal and output tree).
func TestTinyTest(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"results", tinyTestResults},
		{"journal verbs", journalVerbs},
		{"selection and profile", testSelectionAndProfile},
		{"declared secret masked", declaredSecretIsMasked},
		{"job secrets stay out of tests", jobSecretsStayOutOfTests},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// Tests: per-test results, every -O jsonl line a job event the protocol's schemas accept, a
// failing test exits 4 and lands in target/jk-results.md.
func tinyTestResults(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	jsonlValidates(t, r.stdout)
	cases := map[string]string{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "test-case" {
			continue
		}
		res := ev["result"].(map[string]any)
		id := res["test"].(map[string]any)
		var c []string
		for _, x := range id["container"].([]any) {
			c = append(c, x.(string))
		}
		cases[strings.Join(c, "/")+" "+id["case"].(string)] = res["outcome"].(string)
	}
	want := map[string]string{"example.com/tiny/calc TestAdd": "passed", "example.com/tiny/calc/TestMul small": "passed",
		"example.com/tiny/calc/TestMul zero": "passed", "example.com/tiny/calc TestSlow": "skipped"}
	for k, v := range want {
		if cases[k] != v {
			t.Errorf("case %s: %q, want %q (all: %v)", k, cases[k], v, cases)
		}
	}

	// Again over the same tree: replayed by jk (no go process), the same cases reported.
	r2 := e.jk(dir, "-O", "jsonl", "test")
	if r2.code != 0 {
		t.Fatalf("second jk test: %s", r2)
	}
	if st := stepStatuses(t, r2.stdout); st[". go:test"] != "cached" {
		t.Errorf("second jk test: %q, want cached (%v)", st[". go:test"], st)
	}
	again := 0
	for _, ev := range events(t, r2.stdout) {
		if ev["type"] == "test-case" {
			again++
		}
	}
	if again != len(cases) {
		t.Errorf("replay reported %d cases, the run %d", again, len(cases))
	}
	// A variable of the job's environment is keyed: a test may read it.
	e.vars = append(e.vars, "TINY_SETTING=on")
	if st := stepStatuses(t, e.jk(dir, "-O", "jsonl", "test").stdout); st[". go:test"] != "succeeded" {
		t.Errorf("after an environment change: %q, want succeeded (%v)", st[". go:test"], st)
	}
	// So is a file a test could read that no package compiles.
	write(t, filepath.Join(dir, "notes.txt"), "read by nothing, keyed anyway\n")
	if st := stepStatuses(t, e.jk(dir, "-O", "jsonl", "test").stdout); st[". go:test"] != "succeeded" {
		t.Errorf("after a data file changed: %q, want succeeded (%v)", st[". go:test"], st)
	}

	// A function body edited: the tests run against the edit, though the suite's Go build cache
	// (shared by every test, warm) holds the package as it was.
	calc := filepath.Join(dir, "calc", "calc.go")
	orig, err := os.ReadFile(calc)
	if err != nil {
		t.Fatal(err)
	}
	write(t, calc, strings.Replace(string(orig), "return a + b", "return a - b", 1))
	if r := e.jk(dir, "-O", "jsonl", "test"); r.code != 4 || !strings.Contains(r.stdout, `"TestAdd"`) {
		t.Errorf("after Add's body changed: want exit 4 naming TestAdd: %s", r)
	}
	write(t, calc, string(orig))

	write(t, filepath.Join(dir, "calc", "fail_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken on purpose\") }\n")
	r = e.jk(dir, "test")
	if r.code != 4 {
		t.Fatalf("failing test: want exit 4: %s", r)
	}
	res, err := os.ReadFile(e.out(dir, "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res), "TestBroken") || !strings.Contains(string(res), "broken on purpose") {
		t.Errorf("results file does not name the failure:\n%s", res)
	}
}

// TestGoTestReplayAgreesWithGo: jk replays a passed Go test step without starting go while its
// key holds, from the second run on, and never where the go command would run the tests again.
// A variable a test reads, unset then
// set (a shell's own, such as COLUMNS, too), a symbolic link in the tree whose destination outside
// it changed (go checks the file through the link), and GOFLAGS=-count=1 (go then never caches)
// all run the tests again. A file outside the module that a test reads directly is checked by
// neither: the go command answers "(cached)" after it changed, and so does jk.
func TestGoTestReplayAgreesWithGo(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "replay")
	outside := t.TempDir()
	linked, direct := filepath.Join(outside, "linked.txt"), filepath.Join(outside, "direct.txt")
	// The files the tests read are written with a modification time in the past, each write
	// another one: the go command does not cache a run that read a file younger than 2 s.
	age := 0
	writeOld := func(path, text string) {
		t.Helper()
		write(t, path, text)
		age++
		old := time.Now().Add(-time.Duration(age) * time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	writeOld(linked, "ok\n")
	writeOld(direct, "ok\n")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linked, filepath.Join(dir, "data", "link.txt")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/replay\n\ngo 1.25\n")
	write(t, filepath.Join(dir, "replay_test.go"), `package replay

import (
	"os"
	"testing"
)

func TestEnv(t *testing.T) {
	if os.Getenv("REPLAY_PROBE") == "fail" {
		t.Fatal("REPLAY_PROBE=fail")
	}
}

func TestSessionVariable(t *testing.T) {
	if os.Getenv("COLUMNS") == "13" {
		t.Fatal("COLUMNS=13")
	}
}

func TestLinked(t *testing.T) {
	if b, err := os.ReadFile("data/link.txt"); err != nil || string(b) != "ok\n" {
		t.Fatalf("data/link.txt: %q %v", b, err)
	}
}

func TestOutside(t *testing.T) {
	if b, err := os.ReadFile(`+"`"+direct+"`"+`); err != nil || string(b) != "ok\n" {
		t.Fatalf("outside file: %q %v", b, err)
	}
}
`)
	step := func(extra ...string) (string, int) {
		t.Helper()
		r := e.run(dir, extra, filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
		return stepStatuses(t, r.stdout)[". go:test"], r.code
	}
	settle := func(why string, extra ...string) {
		t.Helper()
		for i := 0; i < 4; i++ {
			if st, code := step(extra...); code != 0 {
				t.Fatalf("%s: jk test exit %d", why, code)
			} else if st == "cached" {
				return
			}
		}
		t.Fatalf("%s: four passing runs and still not replayed", why)
	}
	if st, code := step(); code != 0 || st != "succeeded" {
		t.Fatalf("first jk test: %q exit %d", st, code)
	}
	// The first run passed and nothing changed: the second is a replay, without go, though go
	// ran the tests the first time rather than answering them from its cache.
	if st, code := step(); code != 0 || st != "cached" {
		t.Fatalf("second jk test: %q exit %d, want a replay", st, code)
	}

	// A variable the tests read, unset then set: go runs them again, so must jk.
	if st, code := step("REPLAY_PROBE=fail"); code != 4 {
		t.Errorf("REPLAY_PROBE set: %q exit %d, want the tests run and failing (exit 4)", st, code)
	}
	if st, code := step("COLUMNS=13"); code != 4 {
		t.Errorf("COLUMNS set: %q exit %d, want the tests run and failing (exit 4)", st, code)
	}
	settle("variables unset again")

	// A file the tests read through a symbolic link in the tree changed outside it.
	writeOld(linked, "changed\n")
	if st, code := step(); code != 4 {
		t.Errorf("linked file changed: %q exit %d, want the tests run and failing (exit 4)", st, code)
	}
	writeOld(linked, "ok\n")
	settle("linked file restored")

	// GOFLAGS=-count=1: go never answers from its cache, so jk never replays.
	for i := 0; i < 3; i++ {
		if st, code := step("GOFLAGS=-count=1"); code != 0 || st == "cached" {
			t.Fatalf("GOFLAGS=-count=1, run %d: %q exit %d, want go run every time", i+1, st, code)
		}
	}

	// A file outside the module read directly: what the go command answers after it changed, jk
	// answers. go's own check covers only the module root (cmd/go's computeTestInputsID).
	settle("before the outside file changes")
	goTest := func() string {
		t.Helper()
		g, err := exec.LookPath("go")
		if err != nil {
			t.Skip("no go on PATH")
		}
		r := e.run(dir, []string{"GOTELEMETRY=off"}, g, "test", "./...")
		return r.stdout + r.stderr
	}
	goTest()
	if out := goTest(); !strings.Contains(out, "(cached)") {
		t.Fatalf("go test twice over the same tree is not cached:\n%s", out)
	}
	writeOld(direct, "changed\n")
	goCached := strings.Contains(goTest(), "(cached)")
	st, code := step()
	if goCached && (st != "cached" || code != 0) {
		t.Errorf("outside file changed: go answers (cached), jk %q exit %d", st, code)
	}
	if !goCached && st == "cached" {
		t.Errorf("outside file changed: go runs the tests again, jk replayed them")
	}
	t.Logf("outside file changed: go answered cached=%v, jk %q exit %d", goCached, st, code)
}

// TestGoRerunRunsTheTests: jk test --rerun and -F run a Go member's tests, though nothing changed
// and go's own test cache holds their pass. The test appends a line to a file outside the module
// (which neither go's cache nor jk's key checks) each time it really runs.
func TestGoRerunRunsTheTests(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "rerun")
	runs := filepath.Join(t.TempDir(), "runs.txt")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/rerun\n\ngo 1.25\n")
	write(t, filepath.Join(dir, "rerun_test.go"), `package rerun

import (
	"os"
	"testing"
)

func TestRuns(t *testing.T) {
	f, err := os.OpenFile(`+"`"+runs+"`"+`, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("ran\n"); err != nil {
		t.Fatal(err)
	}
}
`)
	count := func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "ran\n")
	}
	want := 0
	for _, c := range []struct {
		args []string
		ran  bool
	}{
		{[]string{"test"}, true},
		{[]string{"test"}, false}, // replayed
		{[]string{"test", "--rerun"}, true},
		{[]string{"test", "-F"}, true},
		{[]string{"test", "--rerun", "-S", "example.com/rerun#TestRuns"}, true},
		{[]string{"test"}, false},
	} {
		if r := e.jk(dir, append([]string{"-O", "jsonl"}, c.args...)...); r.code != 0 {
			t.Fatalf("jk %v: %s", c.args, r)
		}
		if c.ran {
			want++
		}
		if got := count(); got != want {
			t.Fatalf("after jk %v: the test ran %d times, want %d", c.args, got, want)
		}
	}
}

// TestGoCoverage: jk test --coverage says what a Go member's tests cover and where go's profile
// is, on a run, on one replayed from the cache and with one test selected; the plain run's result
// is not taken for it, nor its result for the plain run's.
func TestGoCoverage(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/cov\n\ngo 1.25\n")
	write(t, filepath.Join(dir, "cov.go"), "package cov\n\nfunc A() int { return 1 }\n\nfunc B() int { return 2 }\n\nfunc C() int { return 3 }\n\nfunc D() int { return 4 }\n")
	write(t, filepath.Join(dir, "cov_test.go"), "package cov\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { A() }\n\nfunc TestB(t *testing.T) { B(); C() }\n")
	for _, c := range []struct {
		args            []string
		covered, missed float64 // 0, 0: no coverage in the answer
		cached          bool
	}{
		{args: []string{"test"}},
		{args: []string{"test", "--coverage"}, covered: 3, missed: 1},
		{args: []string{"test", "-T"}, covered: 3, missed: 1, cached: true},
		{args: []string{"test", "-T", "-S", "example.com/cov#TestA"}, covered: 1, missed: 3},
		{args: []string{"test"}, cached: true},
	} {
		r := e.jk(dir, append([]string{"-O", "jsonl"}, c.args...)...)
		if r.code != 0 || strings.Contains(r.stdout, "core:coverage") {
			t.Fatalf("jk %v: %s", c.args, r)
		}
		if got := stepStatuses(t, r.stdout)[". go:test"] == "cached"; got != c.cached {
			t.Errorf("jk %v: cached %v, want %v: %s", c.args, got, c.cached, r)
		}
		cov := findings(t, r.stdout)["coverage"]
		if c.covered+c.missed == 0 {
			if len(cov) != 0 {
				t.Errorf("jk %v: %v", c.args, cov)
			}
			continue
		}
		if len(cov) != 1 {
			t.Fatalf("jk %v: %d coverage findings: %s", c.args, len(cov), r)
		}
		covered, _ := cov[0]["covered"].(float64)
		missed, _ := cov[0]["missed"].(float64)
		if covered != c.covered || missed != c.missed {
			t.Errorf("jk %v: %v", c.args, cov[0])
		}
		if p, _ := cov[0]["report"].(string); p == "" || !strings.HasPrefix(read(t, p), "mode: ") {
			t.Errorf("jk %v: no profile at %q", c.args, p)
		}
	}
	// A person sees the answer in plain output.
	if r := e.jk(dir, "--no-ansi", "test", "-T"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "statements 75.0%") {
		t.Errorf("plain output: %s", r)
	}
}

// TestGoRedRerunHoldsTheKeyRed: a jk test --rerun or -F that goes red under the key a pass was
// kept under holds that key red: the next jk test runs the tests (past go's own test cache too,
// which may still hold the pass) rather than answering green, until a run of them passes, whose
// result is kept again. A plain run that goes red leaves go's cache to answer the packages that
// passed: go keeps no failure, so the failed package runs again anyway, and nothing in go's cache
// is older than that run. Package red fails while a file outside the module exists, which neither
// go's cache nor jk's key checks, or when its source says so; package ok always passes.
func TestGoRedRerunHoldsTheKeyRed(t *testing.T) {
	parallel(t, generalSlots)
	type step struct {
		args    []string
		rain    bool // the file outside the module exists
		wet     bool // red's source fails
		code    int
		red, ok bool // the package's test ran
	}
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{"plain", []step{
			{[]string{"test"}, false, false, 0, true, true},
			{[]string{"test"}, false, true, 4, true, false}, // ok from go's cache
			{[]string{"test"}, false, true, 4, true, false},
			{[]string{"test"}, false, false, 0, false, false}, // red's source as it passed: go's cache
			{[]string{"test"}, false, false, 0, false, false}, // replayed
		}},
		{"--rerun", nil},
		{"-F", nil},
		// A red selection run fresh holds the whole suite red and fresh: go's cache does not
		// answer the next plain run's packages.
		{"a red selection --rerun", []step{
			{[]string{"test"}, false, false, 0, true, true},
			{[]string{"test"}, false, false, 0, false, false},
			{[]string{"test", "-S", "./red/...", "--rerun"}, true, false, 4, true, false},
			{[]string{"test"}, true, false, 4, true, true},
			{[]string{"test"}, false, false, 0, true, true},
			{[]string{"test"}, false, false, 0, false, false},
		}},
		// After the whole suite went red running fresh, a selection runs fresh too: go's cache
		// does not answer it from its pass before.
		{"a selection after a red --rerun", []step{
			{[]string{"test"}, false, false, 0, true, true},
			{[]string{"test", "-S", "./red/..."}, false, false, 0, false, false}, // go's cache
			{[]string{"test", "--rerun"}, true, false, 4, true, true},
			{[]string{"test", "-S", "./red/..."}, true, false, 4, true, false},
		}},
	} {
		if c.steps == nil {
			c.steps = []step{
				{[]string{"test"}, false, false, 0, true, true},
				{[]string{"test"}, false, false, 0, false, false}, // replayed
				{[]string{"test", c.name}, true, false, 4, true, true},
				{[]string{"test"}, true, false, 4, true, true},  // the key is red: not replayed, and not go's "(cached)"
				{[]string{"test"}, true, false, 4, true, true},  // still red after a run that ran fresh
				{[]string{"test"}, false, false, 0, true, true}, // a run of them passes
				{[]string{"test"}, false, false, 0, false, false},
			}
		}
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			dir := filepath.Join(t.TempDir(), "red")
			runs := filepath.Join(t.TempDir(), "runs")
			rain := filepath.Join(t.TempDir(), "rain")
			for _, d := range []string{filepath.Join(dir, "red"), filepath.Join(dir, "ok"), runs} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write(t, filepath.Join(dir, "go.mod"), "module example.com/red\n\ngo 1.25\n")
			source := func(pkg, cond string) string {
				return `package ` + pkg + `

import (
	"os"
	"testing"
)

func TestDry(t *testing.T) {
	f, err := os.OpenFile(` + "`" + filepath.Join(runs, pkg) + "`" + `, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.WriteString("ran\n")
	if ` + cond + ` {
		t.Fatal("it rained")
	}
}
`
			}
			write(t, filepath.Join(dir, "ok", "ok_test.go"), source("ok", "false"))
			count := func(pkg string) int {
				b, _ := os.ReadFile(filepath.Join(runs, pkg))
				return strings.Count(string(b), "ran\n")
			}
			wantRed, wantOK := 0, 0
			for i, s := range c.steps {
				cond := "false"
				if s.wet {
					cond = "true"
				}
				src := filepath.Join(dir, "red", "red_test.go")
				if want := source("red", cond+` || func() bool { _, err := os.Stat(`+"`"+rain+"`"+`); return err == nil }()`); !fileHolds(src, want) {
					write(t, src, want)
				}
				if s.rain {
					write(t, rain, "")
				} else if err := os.Remove(rain); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				r := e.jk(dir, append([]string{"-O", "jsonl"}, s.args...)...)
				if r.code != s.code {
					t.Fatalf("step %d, jk %v (rain %v, wet %v): exit %d, want %d\n%s", i, s.args, s.rain, s.wet, r.code, s.code, r)
				}
				if s.red {
					wantRed++
				}
				if s.ok {
					wantOK++
				}
				if got := count("red"); got != wantRed {
					t.Fatalf("step %d, jk %v: package red's test ran %d times, want %d", i, s.args, got, wantRed)
				}
				if got := count("ok"); got != wantOK {
					t.Fatalf("step %d, jk %v: package ok's test ran %d times, want %d", i, s.args, got, wantOK)
				}
			}
		})
	}
}

// fileHolds reports whether the file at path holds exactly want.
func fileHolds(path, want string) bool {
	b, err := os.ReadFile(path)
	return err == nil && string(b) == want
}

// jsonlValidates checks a -O jsonl test run's lines against their published schemas (events does,
// for every run this suite reads) and that each kind of event a test run makes is there.
func jsonlValidates(t *testing.T, stdout string) {
	t.Helper()
	types := map[string]int{}
	for _, ev := range events(t, stdout) {
		types[ev["type"].(string)]++
	}
	for _, typ := range []string{"job-started", "plan", "member-started", "step-started", "step-finished", "test-case", "test-container", "progress", "member-finished", "job-finished"} {
		if types[typ] == 0 {
			t.Errorf("no %s event (%v)", typ, types)
		}
	}
}

// Ctrl-C while a test runs: jk cancels the job and exits 130 promptly.
func TestCancelMidBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no SIGINT to a child on Windows")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), "JK_E2E_SLOW=1")
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	started, readDone := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var lines strings.Builder
	text := func() string {
		mu.Lock()
		defer mu.Unlock()
		return lines.String()
	}
	go func() {
		defer close(readDone)
		buf := make([]byte, 64<<10)
		once := false
		for {
			n, err := out.Read(buf)
			mu.Lock()
			lines.Write(buf[:n])
			all := lines.String()
			mu.Unlock()
			if !once && strings.Contains(all, `"step":"go:test"`) && strings.Contains(all, `"type":"step-started"`) {
				once = true
				close(started)
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatalf("the test step never started:\n%s", text())
	}
	// The interrupt comes while the test binary runs (its sleeping TestSlow).
	if runtime.GOOS == "linux" {
		if testProcess(e) == 0 {
			_ = cmd.Process.Kill()
			t.Fatalf("no test process under jkd:\n%s", text())
		}
	} else {
		time.Sleep(500 * time.Millisecond) // no /proc to see it by
	}
	t0 := time.Now()
	_ = cmd.Process.Signal(syscall.SIGINT)
	<-readDone
	err = cmd.Wait()
	took := time.Since(t0)
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	}
	if code != 130 {
		t.Errorf("exit %d, want 130\n%s", code, text())
	}
	if took > 15*time.Second {
		t.Errorf("cancel took %v", took)
	}
	if !strings.Contains(text(), `"status":"cancelled"`) {
		t.Errorf("no cancelled status in\n%s", text())
	}
	t.Logf("cancelled in %v", took)
}

// `jk -O jsonl test | head`: the reader of stdout goes away while a test runs. jk neither dies of
// the broken pipe nor cancels the job: the build runs to its end, jk exits with its status, and
// the results file reports the failure.
func TestBrokenStdoutLetsTheBuildFinish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a broken pipe is a write error there, not a signal")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	// The failing test runs until this test, having closed jk's stdout, tells it to go on (the
	// file named by JK_E2E_GO_ON appears), so jk has events to write into the broken pipe.
	goOn := filepath.Join(t.TempDir(), "go-on")
	write(t, filepath.Join(dir, "calc", "fail_test.go"), `package calc

import (
	"os"
	"testing"
	"time"
)

func TestBroken(t *testing.T) {
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(os.Getenv("JK_E2E_GO_ON")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never told to go on")
		}
	}
	t.Fatal("broken on purpose")
}
`)
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), "JK_E2E_GO_ON="+goOn)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	seen := make(chan string, 1)
	go func() {
		var all strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := out.Read(buf)
			all.Write(buf[:n])
			if strings.Contains(all.String(), `"step":"go:test"`) && strings.Contains(all.String(), `"type":"step-started"`) || err != nil {
				out.Close() // the reader goes away, as head does
				seen <- all.String()
				return
			}
		}
	}()
	var text string
	select {
	case text = <-seen:
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		t.Fatal("the test step never started")
	}
	write(t, goOn, "")
	err = cmd.Wait()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = exitCode(ee)
	}
	if code != 4 {
		t.Errorf("exit %d, want the build's 4 (read before closing:\n%s)", code, text)
	}
	res, err := os.ReadFile(e.out(dir, "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res), "broken on purpose") || strings.Contains(string(res), "CANCELLED") {
		t.Errorf("results file does not report the finished build:\n%s", res)
	}
}

// exitCode is a finished process's status as the shell reports it: 128+n when signal n ended it.
func exitCode(ee *exec.ExitError) int {
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}

// A workspace with a jk.toml at the root and two Go members, one using the other.
func TestTwoMemberWorkspace(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "duo")
	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("%s", r)
	}
	members := map[string]bool{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "member-finished" {
			members[ev["member"].(string)] = ev["status"] == "succeeded"
		}
	}
	if !members["lib"] || !members["app"] {
		t.Errorf("members %v\n%s", members, r)
	}
	r = e.jk(dir, "build", "-m", "app")
	if r.code != 0 {
		t.Fatalf("build -m app: %s", r)
	}
	r = e.jk(filepath.Join(dir, "lib"), "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build in lib: %s", r)
	}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "member-started" && ev["member"] != "lib" {
			t.Errorf("a build in lib started %v", ev["member"])
		}
	}

	// The daemon that ran them answers status with the pipeline's figures, and project/info from
	// the workspace.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeConnect, Version: "0.0.0-dev"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var st protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", protocol.StatusParams{}, &st); err != nil {
		t.Fatal(err)
	}
	if st.Memory.BudgetBytes <= 0 || st.Workers == nil || len(st.Packs) == 0 || st.Packs[0].Pack != "go" {
		t.Errorf("status %+v", st)
	}
	var info protocol.ProjectInfo
	if err := conn.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: filepath.Join(dir, "app")}, &info); err != nil {
		t.Fatal(err)
	}
	// The daemon names a workspace by its real path (macOS's temporary directory is under /var).
	real, _ := filepath.EvalSymlinks(dir)
	if info.Name != "duo" || info.WorkspaceRoot != real || len(info.Members) != 2 || len(info.Packs["go"]) == 0 {
		t.Errorf("project/info %+v", info)
	}
}
