package e2e

import (
	"context"
	"encoding/json"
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
	"jumpkick.build/jk/protocol/validate"
)

// A module with only go.mod (no jk.toml): build green, a second build served from the cache, an
// edit that re-runs only what it touches, a compile error with a located diagnostic.
func TestTinyBuild(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")

	r := e.jk(dir, "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	metric(t, "go.tiny.first-build.wall", r.wall.Seconds(), "s")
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
	for _, step := range []string{"go:build"} {
		if st[". "+step] != "cached" {
			t.Errorf("second build: %s is %q, want cached (%v)", step, st[". "+step], st)
		}
	}
	// The passed test step replays too: nothing changed, no go process.
	if st[". go:test"] != "cached" {
		t.Errorf("second build: tests %q, want cached (%v)", st[". go:test"], st)
	}
	metric(t, "go.tiny.second-build.wall", r.wall.Seconds(), "s")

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

// Tests: per-test results, a failing test exits 4 and lands in target/jk-results.md.
func TestTinyTest(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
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

// Every -O jsonl line is a job event the protocol's schemas accept (with the client's schema and
// ts fields taken off).
func TestJSONLValidates(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("%s", r)
	}
	types := map[string]int{}
	for _, ev := range events(t, r.stdout) {
		delete(ev, "schema")
		delete(ev, "ts")
		b, _ := json.Marshal(ev)
		if err := v.ValidateJSON("client-events.schema.json#/$defs/JobEvent", b); err != nil {
			t.Errorf("%s\n%v", b, err)
		}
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
	time.Sleep(500 * time.Millisecond)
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
	write(t, filepath.Join(dir, "calc", "fail_test.go"), "package calc\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n"+
		"func TestBroken(t *testing.T) {\n\ttime.Sleep(2 * time.Second)\n\tt.Fatal(\"broken on purpose\")\n}\n")
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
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
	if info.Name != "duo" || info.WorkspaceRoot != dir || len(info.Members) != 2 || len(info.Packs["go"]) == 0 {
		t.Errorf("project/info %+v", info)
	}
}
