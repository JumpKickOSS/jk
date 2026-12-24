package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// The Java pack through the real binaries: jkd loads packs/java (JK_PACKS), starts its JVM host
// on a Java member's first use, and builds with its workers. These tests skip when the pack is not
// assembled (packs/java/assemble.sh) or no JDK 25+ is found (JAVA_HOME, ~/.jdks). Dependencies
// resolve offline (unless JK_E2E_NETWORK=1) from a private jk store and Maven repository under the
// test's temporary directory, seeded by copying the fixtures' packages from the owner's
// (packs/java/javatest); a test skips, naming them, when some are not on this machine, unless
// JK_E2E_NETWORK=1 lets jkd fetch them (a clean machine, a fresh CI runner).

// javaEnv is newEnv with the Java pack wired in, or a skip.
func javaEnv(t *testing.T) *env {
	t.Helper()
	return javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
}

// javaPacks is the packs directory with an assembled Java pack and a JDK to run it, or a skip
// naming what is missing. A test that runs a JDK tool or the pack before javaEnv calls this first.
func javaPacks(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("starts JVMs")
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(root, "packs")
	if p := os.Getenv("JK_E2E_PACKS"); p != "" {
		packs = p // another layout of the packs (a measurement's launch variant)
	}
	if ok, problem := javatest.Assembled(filepath.Join(packs, "java")); !ok {
		if problem != "" {
			t.Fatal(problem)
		}
		t.Skip("the Java pack is not assembled (run packs/java/assemble.sh)")
	}
	if src := javatest.Source(filepath.Join(packs, "java")); src != "" {
		t.Logf("Java pack: %s", strings.ReplaceAll(src, "\n", "; "))
	}
	if jdkHome() == "" {
		t.Skip("no JDK 25 or later, a compiler with it (JAVA_HOME or ~/.jdks)")
	}
	return packs
}

// javaEnvWith is javaEnv with the private stores seed makes under a directory it is given.
func javaEnvWith(t *testing.T, seed func(dir string) javatest.Stores) *env {
	t.Helper()
	packs := javaPacks(t)
	parallel(t, jvmSlots) // before newEnv: this test holds a JVM slot, not a general one
	e := newEnv(t)
	e.vars = append(e.vars, "JK_PACKS="+packs)
	// The JDK the test found, whether the caller's environment names it or not: jkd's user home is
	// the test's, with no ~/.jdks, and a JAVA_HOME without a compiler is not the one found.
	e.vars = append(e.vars, "JAVA_HOME="+jdkHome())
	// A private jk store and Maven repository holding copies of the fixtures' packages: the
	// owner's are never handed to a child process (the harness checks every child's environment).
	stores := seed(t.TempDir())
	// Registered after the stores' directory, so it runs before that is removed: the pack's JVMs
	// hold the stores' jars open, and Windows removes no open file.
	t.Cleanup(e.stopDaemon)
	stores.Home = "" // the harness's private JK_HOME stays
	e.vars = stores.Env(e.vars)
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=1")
	}
	return e
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// jdkHome is a JDK 25+ the pack host can run on: JAVA_HOME's, else one under ~/.jdks. A runtime
// without a compiler is none (javatest.JDKMajor).
func jdkHome() string {
	ok := func(h string) bool { return javatest.JDKMajor(h) >= 25 }
	if h := os.Getenv("JAVA_HOME"); h != "" && ok(h) {
		return h
	}
	if u, err := os.UserHomeDir(); err == nil {
		hs, _ := filepath.Glob(filepath.Join(u, ".jdks", "*"))
		for _, h := range hs {
			if ok(h) {
				return h
			}
		}
	}
	return ""
}

// firstJavaBuild runs the first build and skips when offline resolution could not find the
// fixture's packages.
func firstJavaBuild(t *testing.T, e *env, dir string, args ...string) result {
	t.Helper()
	return firstJavaBuildEnv(t, e, dir, nil, args...)
}

// firstJavaBuildEnv is firstJavaBuild with env over the environment's variables.
func firstJavaBuildEnv(t *testing.T, e *env, dir string, env []string, args ...string) result {
	t.Helper()
	r := e.run(dir, env, filepath.Join(bin, exe("jk")), args...)
	if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	return r
}

// daemonStatus asks the home's jkd for its status.
func (e *env) daemonStatus() protocol.StatusResult {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeProbe, Version: "e2e"})
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	var st protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", protocol.StatusParams{}, &st); err != nil {
		e.t.Fatal(err)
	}
	return st
}

func javaHost(st protocol.StatusResult) *protocol.PackHostState {
	for i := range st.Packs {
		if st.Packs[i].Pack == "java" {
			return &st.Packs[i]
		}
	}
	return nil
}

// A single-module Java project: green build, a second build all cache hits, a body-only edit that
// keeps the test compile cached, a compile error located and exiting 1, a failing test exiting 4
// and named in the results file, and every -O jsonl line valid against the schemas.
func TestJavaSingleModule(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")

	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	for _, f := range []string{"target/classes/com/example/Greeter.class", "target/test-classes/com/example/GreeterTest.class",
		"target/app-0.1.0-SNAPSHOT.jar", "target/jk-results.md", "jk-lock.toml"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}

	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	checkJSONL := func(step, out string) {
		t.Helper()
		for _, ev := range events(t, out) {
			delete(ev, "schema")
			delete(ev, "ts")
			b, _ := json.Marshal(ev)
			if err := v.ValidateJSON("client-events.schema.json#/$defs/JobEvent", b); err != nil {
				t.Errorf("%s: %s\n%v", step, b, err)
			}
		}
	}

	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	checkJSONL("second build", r.stdout)
	st := stepStatuses(t, r.stdout)
	for _, s := range []string{"java:compile", "java:compile-test", "java:test", "java:jar"} {
		if st[". app:"+s] != "cached" {
			t.Errorf("second build: %s is %q, want cached (%v)", s, st[". app:"+s], st)
		}
	}
	if o := outcomeOf(t, r.stdout); o["noop"] == nil {
		t.Errorf("second build: outcome %v, want a no-op", o)
	}
	t.Logf("second build %v", r.wall)

	main := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
	orig, _ := os.ReadFile(main)
	write(t, main, strings.Replace(string(orig), "capitalize(name)", "capitalize(name.trim())", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("body edit: %s", r)
	}
	checkJSONL("body edit", r.stdout)
	st = stepStatuses(t, r.stdout)
	want := map[string]string{". app:java:compile": "succeeded", ". app:java:compile-test": "cached", ". app:java:test": "succeeded", ". app:java:jar": "succeeded"}
	for k, w := range want {
		if st[k] != w {
			t.Errorf("body edit: %s is %q, want %q (%v)", k, st[k], w, st)
		}
	}
	t.Logf("body edit %v", r.wall)

	write(t, main, strings.Replace(string(orig), "StringUtils.capitalize(name)", "StringUtils.capitalize(nam)", 1))
	r = e.jk(dir, "build")
	if r.code != 1 {
		t.Fatalf("compile error: want exit 1: %s", r)
	}
	if !strings.Contains(r.stdout+r.stderr, "src/main/java/com/example/Greeter.java:7:") {
		t.Errorf("compile error not located at Greeter.java:7:\n%s", r)
	}
	rj := e.jk(dir, "-O", "jsonl", "build")
	checkJSONL("compile error", rj.stdout)
	located := false
	for _, ev := range events(t, rj.stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		loc, _ := d["location"].(map[string]any)
		if d["severity"] == "error" && loc != nil && loc["file"] == "src/main/java/com/example/Greeter.java" && loc["line"] == float64(7) {
			located = true
		}
	}
	if !located {
		t.Errorf("no error diagnostic at src/main/java/com/example/Greeter.java:7 in\n%s", rj.stdout)
	}
	if o := outcomeOf(t, rj.stdout); o["exitCode"] != float64(1) {
		t.Errorf("compile error outcome %v", o)
	}

	write(t, main, string(orig))
	testFile := filepath.Join(dir, "src/test/java/com/example/GreeterTest.java")
	tb, _ := os.ReadFile(testFile)
	write(t, testFile, strings.Replace(string(tb), `"Hello, !"`, `"Hello, nobody!"`, 1))
	r = e.jk(dir, "build")
	if r.code != 4 {
		t.Fatalf("failing test: want exit 4: %s", r)
	}
	res, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res), "greetsNobody") || !strings.Contains(string(res), "GreeterTest") {
		t.Errorf("target/jk-results.md does not name the failing test:\n%s", res)
	}
}

// A three-member workspace (lib <- service <- app) whose service uses Lombok in main and test
// sources: built in dependency order, Lombok run by both compiles, and an edit to lib that keeps
// its interface rebuilds only lib's compile.
func TestJavaWorkspace(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	t.Logf("first build %v", r.wall)
	order := map[string]int{}
	for i, ev := range events(t, r.stdout) {
		if ev["type"] == "step-finished" {
			order[fmt.Sprint(ev["member"], " ", ev["step"])] = i
		}
	}
	if !(order["lib java:compile"] < order["service java:compile"] && order["service java:compile"] < order["app java:compile"]) {
		t.Errorf("compiles out of dependency order: %v", order)
	}
	res, _ := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
	for _, c := range []string{"trio.lib.NamesTest", "trio.service.GreetingTest"} {
		if !strings.Contains(string(res), c) {
			t.Errorf("results file lacks %s:\n%s", c, res)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "target/service/test-classes/trio/service/GreetingTest$Pair.class")); err != nil {
		t.Errorf("the test compile did not run Lombok's processor: %v", err)
	}

	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	for k, s := range stepStatuses(t, r.stdout) {
		if s != "cached" {
			t.Errorf("second build: %s is %s", k, s)
		}
	}

	names := filepath.Join(dir, "lib/src/main/java/trio/lib/Names.java")
	b, _ := os.ReadFile(names)
	write(t, names, strings.Replace(string(b), "StringUtils.capitalize(s)", "StringUtils.capitalize(s.strip())", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("lib edit: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	want := map[string]string{"lib java:compile": "succeeded", "service java:compile": "cached",
		"app java:compile": "cached", "service java:compile-test": "cached",
		"lib java:test": "succeeded", "service java:test": "succeeded"}
	for k, w := range want {
		if st[k] != w {
			t.Errorf("lib body edit: %s is %q, want %q (%v)", k, st[k], w, st)
		}
	}
}

// One Java member and one Go member in one build: one plan, one DAG, one results file.
func TestMixedWorkspace(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "mixed")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	plans, jobs := 0, map[any]bool{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "plan" {
			plans++
		}
		if j, ok := ev["job"]; ok {
			jobs[j] = true
		}
	}
	if plans != 1 || len(jobs) != 1 {
		t.Errorf("%d plan events over %d jobs, want one of each", plans, len(jobs))
	}
	st := stepStatuses(t, r.stdout)
	if st["javalib java:test"] != "succeeded" {
		t.Errorf("Java tests: %v", st)
	}
	goTest := false
	for k, s := range st {
		if strings.HasPrefix(k, "gotool ") && strings.Contains(k, "go:test") && s == "succeeded" {
			goTest = true
		}
	}
	if !goTest {
		t.Errorf("no Go test step succeeded: %v", st)
	}
	res, _ := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
	for _, c := range []string{"mix.AdderTest", "example.com/gotool"} {
		if !strings.Contains(string(res), c) {
			t.Errorf("results file lacks %s:\n%s", c, res)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "gotool", "gotool")); err == nil {
		t.Error("the Go build wrote an executable into the member's directory")
	}
}

// With the Java pack loaded, a Go-only workspace builds without starting a JVM.
func TestGoOnlyStartsNoJVM(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "tiny")
	r := e.jk(dir, "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	st := e.daemonStatus()
	if h := javaHost(st); h != nil {
		t.Errorf("a Go-only build started the Java pack host: %+v", *h)
	}
	if runtime.GOOS == "linux" {
		pid := transport.ReadPID(transport.Paths(e.home))
		if kids := childCommands(pid); strings.Contains(kids, "java") {
			t.Errorf("jkd has a java child process: %s", kids)
		}
	}
}

// childCommands lists the command lines of a process's children (Linux /proc).
func childCommands(pid int) string {
	var out []string
	ents, _ := os.ReadDir("/proc")
	for _, d := range ents {
		n, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) > 1 && f[1] == strconv.Itoa(pid) {
			cmd, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(n), "cmdline"))
			out = append(out, strings.ReplaceAll(string(cmd), "\x00", " "))
		}
	}
	return strings.Join(out, "\n")
}

// A sibling that is an annotation processor runs inside its dependents' compiles (the pack finds it
// on their classpath), so a body edit to it must recompile them: its interface for them is its
// content, not its ABI. The dependent's classes then hold what the edited processor generates.
func TestJavaProcessorSiblingKeyedByContent(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaproc")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	stamp := filepath.Join(dir, "target/app/classes/generated/Stamp.class")
	if b, err := os.ReadFile(stamp); err != nil || !strings.Contains(string(b), "stamp-v1") {
		t.Fatalf("the processor did not run in app's compile: %v", err)
	}
	src := filepath.Join(dir, "gen/src/main/java/gen/StampProcessor.java")
	b, _ := os.ReadFile(src)
	write(t, src, strings.Replace(string(b), `"stamp-v1"`, `"stamp-v2"`, 1)) // a body edit
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("after the processor's body edit: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if st["gen java:compile"] != "succeeded" || st["app java:compile"] != "succeeded" {
		t.Errorf("a body edit to the processor ran %v, want gen's and app's compiles", st)
	}
	if b, err := os.ReadFile(stamp); err != nil || !strings.Contains(string(b), "stamp-v2") {
		t.Errorf("app's classes hold the old processor's output after its edit (%v)", err)
	}
}

// A processor found on the test classpath runs with its own dependencies: javac, with no processor
// path named, loads processors from the whole classpath, so app's test compile hands it fmt (gen's
// helper) beside gen. Handing javac only the entries that register a processor fails it with
// NoClassDefFoundError, as JMH's generator did on commons-lang (its helpers are in jmh-core).
func TestJavaTestProcessorWithItsOwnDependencies(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaprocdeps")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, "NoClassDefFoundError") {
		t.Errorf("the processor did not find its helper: %s", r)
	}
	gen, _ := filepath.Glob(filepath.Join(dir, "target/app/test-classes/generated/TestStamp.class"))
	if len(gen) == 0 {
		t.Errorf("app's test classes hold no generated.TestStamp")
	}
}

// jk run on a Java workspace: the member with a main class that nothing depends on is the program
// (gen has a main too, and app depends on it); it starts on the member's JDK with its runtime
// classpath (here a sibling's jar and the classes the sibling's annotation processor generated),
// the user's arguments appended.
func TestJavaRun(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaproc")
	r := firstJavaBuild(t, e, dir, "run", "--", "a", "b c")
	if r.code != 0 || !strings.Contains(r.stdout, "stamp stamp-v1 a b c") {
		t.Fatalf("jk run: %s", r)
	}
	r = e.jk(dir, "run", "-m", "app")
	if r.code != 0 || strings.TrimSpace(lastLine(r.stdout)) != "stamp stamp-v1" {
		t.Errorf("jk run -m app: %s", r)
	}
}

// A workspace member's suite that reads a data file: the first build finds the read and stores its
// result under the key the read gives, the second and third replay, and an edit to the file runs it
// again.
// The record of what the suite read is the same file for the pack's planner, which reads the
// workspace's manifests, and its test worker, which reads none.
func TestJavaWorkspaceTestReadsCache(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	data := filepath.Join(dir, "lib/src/test/data/name.txt")
	if err := os.MkdirAll(filepath.Dir(data), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, data, "ada\n")
	write(t, filepath.Join(dir, "lib/src/test/java/trio/lib/DataTest.java"), `package trio.lib;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class DataTest {
    @Test
    void titlesTheDataFile() throws Exception {
        assertEquals("Ada", Names.title(Files.readString(Path.of("src/test/data/name.txt")).strip()));
    }
}
`)
	want := []string{"succeeded", "cached", "cached"}
	for i, w := range want {
		var r result
		if i == 0 {
			r = firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
		} else {
			r = e.jk(dir, "-O", "jsonl", "test")
		}
		if r.code != 0 {
			t.Fatalf("build %d: %s", i+1, r)
		}
		if got := stepStatuses(t, r.stdout)["lib java:test"]; got != w {
			t.Errorf("build %d: lib java:test %s, want %s", i+1, got, w)
		}
	}
	write(t, data, "bob\n")
	r := e.jk(dir, "-O", "jsonl", "test")
	if got := stepStatuses(t, r.stdout)["lib java:test"]; got != "failed" {
		t.Errorf("after the data file's edit: lib java:test %s, want failed", got)
	}
}

// A test JVM runs in jk's fixed locale (C.UTF-8 on Linux), whatever the caller's: jk's test
// environment sets it, so a path with a non-ASCII name encodes. The harness's environment has no
// LANG at all.
func TestJavaTestsRunInJksLocale(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fixed locale checked here is Linux's")
	}
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/LocaleTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class LocaleTest {
    @Test
    void runsInJksLocale() {
        assertEquals("C.UTF-8", System.getenv("LC_ALL"));
        assertEquals("UTF-8", System.getProperty("sun.jnu.encoding"));
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Errorf("tests in jk's locale: %s", tail(r.stdout, 15))
	}
}

// A test JVM gets the caller's environment, and its result is keyed on what the suite read of it
// (C3's rule for tests): [test] env's ${VAR} expands from the client's environment, a variable the
// manifest never names reaches the test as the client has it, and changing either re-runs the
// suite instead of replaying it. [env] scope narrows what the test JVM sees of the rest.
func TestJavaTestsGetTheCallersEnvironment(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	write(t, manifest, string(b)+"\n[test]\nenv = [{ GREETING = \"hello ${E2E_NAME}\" }]\n\n[env]\nscope = [\"E2E_*\"]\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/EnvTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

import org.junit.jupiter.api.Test;

class EnvTest {
    @Test
    void seesTheCallersEnvironment() {
        assertEquals("hello ada", System.getenv("GREETING"));
        assertEquals("x", System.getenv("E2E_OTHER"));
        assertNull(System.getenv("OUT_OF_SCOPE"));
    }
}
`)
	jk := filepath.Join(bin, exe("jk"))
	caller := []string{"E2E_NAME=ada", "E2E_OTHER=x", "OUT_OF_SCOPE=1"}
	steps := []struct {
		env  []string
		want string
	}{
		{caller, "succeeded"},
		{caller, "cached"}, // the first run is kept under the key its reads give
		{caller, "cached"},
		{[]string{"E2E_NAME=bob", "E2E_OTHER=x", "OUT_OF_SCOPE=1"}, "failed"},
		{[]string{"E2E_NAME=ada", "E2E_OTHER=y", "OUT_OF_SCOPE=1"}, "failed"},
		// The newest run went red: the green the first environment had is not the answer until a
		// run passes again.
		{[]string{"E2E_NAME=ada", "E2E_OTHER=x", "OUT_OF_SCOPE=2"}, "succeeded"},
		{[]string{"E2E_NAME=ada", "E2E_OTHER=x", "OUT_OF_SCOPE=3"}, "cached"}, // out of scope: not seen, not keyed
	}
	for i, s := range steps {
		r := e.run(dir, s.env, jk, "-O", "jsonl", "test")
		if i == 0 && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		st := stepStatuses(t, r.stdout)
		if got := st[". app:java:test"]; got != s.want {
			t.Errorf("run %d with %v: java:test %q, want %s (%v)\n%s", i+1, s.env, got, s.want, st, tail(r.String(), 12))
		}
	}
}

// A shell's jk test and an agent's build() over jk mcp, nothing changed between them, replay each
// other's Java test result (JK-9M74R): the two callers' environments differ, as an agent's shell
// and the jk mcp its client started do (PWD, variables one of them sets), but only in variables
// the tests never read, and a result is keyed on what the tests read of the environment. A
// variable they do read differing still runs them again.
func TestJavaShellAndAgentReplayEachOther(t *testing.T) {
	e := javaEnv(t)
	// project is the fixture with a test that reads E2E_NAME; mark keeps one project's test
	// classes from the other's, whose results they would replay.
	project := func(mark string) string {
		d := fixture(t, "javaapp")
		write(t, filepath.Join(d, "src/test/java/com/example/EnvTest.java"), strings.Replace(envReadingTest, "MARK", mark, 1))
		return d
	}
	jk := filepath.Join(bin, exe("jk"))
	var dir string
	shell := func(what, want string, extra ...string) {
		t.Helper()
		r := e.run(dir, append([]string{"E2E_NAME=ada"}, extra...), jk, "-O", "jsonl", "test")
		if what == "first shell run" && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != want {
			t.Errorf("%s: java:test %q, want %s\n%s", what, got, want, tail(r.String(), 12))
		}
	}
	agent := func(what string, wantReplayed bool, extra ...string) {
		t.Helper()
		c := e.agentMCP(t, dir, extra...)
		before := len(e.runRecords(t, dir))
		text, isErr := c.tool("build", map[string]any{"kind": "test"})
		recs := e.runRecords(t, dir)
		if len(recs) <= before || recs[len(recs)-1].Tests == nil {
			t.Fatalf("%s: no test run recorded: %q\n%s", what, text, c.stderrText())
		}
		last := recs[len(recs)-1].Tests
		if replayed := last.Replayed == last.Total && last.Total > 0; replayed != wantReplayed || (wantReplayed && isErr) {
			t.Errorf("%s: %d tests, %d replayed (want all replayed: %v): %q", what, last.Total, last.Replayed, wantReplayed, text)
		}
	}
	// The shell first, then the agent, then the shell again.
	dir = project("shell first")
	shell("first shell run", "succeeded", "E2E_SHELL_ONLY=1")
	shell("the shell again", "cached", "E2E_SHELL_ONLY=1")
	agent("the agent's build(), other unread variables", true, "E2E_NAME=ada", "E2E_AGENT_ONLY=1")
	shell("the shell after the agent", "cached", "E2E_SHELL_ONLY=2")
	agent("the agent with the variable the test reads changed", false, "E2E_NAME=bob")

	// The agent first, then the shell.
	dir = project("agent first")
	agent("the agent's first build()", false, "E2E_NAME=ada", "E2E_AGENT_ONLY=1")
	shell("the shell after the agent's first", "cached", "E2E_SHELL_ONLY=1")
}

const envReadingTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class EnvTest {
    static final String PROJECT = "MARK";

    @Test
    void readsOneVariable() {
        assertEquals("ada", System.getenv("E2E_NAME"));
    }
}
`
