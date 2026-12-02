package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/packs/java/javatest"
)

// Tests of the seams between wave B's branches: the plan cache against the inputs the new verbs'
// plans read, and the verbs against each other's outputs.

// jk guard plans "no jk-guards.toml: no guard to run" when the file is absent. The plan cache must
// not keep that answer once the file appears: jk-guards.toml is one of the files a plan reads.
func TestJavaPlanCacheGuardRulesFile(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/main/java/com/example/Cache.java"), `package com.example;

import java.lang.ref.SoftReference;

public class Cache {
    private SoftReference<String> held = new SoftReference<>("x");

    public String get() {
        return held.get();
    }
}
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for i := range 2 {
		r := e.jk(dir, "-O", "jsonl", "guard")
		if r.code != 0 || !strings.Contains(r.stdout, `"code":"guard:none"`) {
			t.Fatalf("guard %d with no jk-guards.toml: %s", i+1, r)
		}
		t.Logf("guard %d with no rules: plan %q", i+1, planLabel(t, r.stdout))
	}
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.no-soft-reference]
kind       = "forbid"
signatures = ["java.lang.ref.SoftReference"]
instead    = "a bounded cache with an explicit eviction policy"
why        = "a SoftReference is cleared at the collector's discretion"
`)
	r := e.jk(dir, "-O", "jsonl", "guard")
	t.Logf("guard with rules: plan %q", planLabel(t, r.stdout))
	if strings.Contains(r.stdout, `"code":"guard:none"`) {
		t.Fatalf("jk guard after jk-guards.toml appeared still says there is none (a stale plan): %s", r)
	}
	if r.code == 0 || !strings.Contains(r.stdout, `"code":"guard:no-soft-reference"`) {
		t.Fatalf("jk guard after jk-guards.toml appeared: %s", r)
	}
}

// A plugin's [java.<plugin-id>] table and the tool rows the lock pins for it are plan inputs: an
// edit to either is planned again, never answered from the plan cache.
func TestJavaPlanCachePluginTableAndToolPins(t *testing.T) {
	e := pluginEnv(t, "antlr", antlrPackages)
	dir := fixture(t, "javaantlr")
	build := []string{"-O", "jsonl", "build"}
	if r := firstJavaBuild(t, e, dir, build...); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	// The first build wrote the lock, so the second is planned by the host; the third is a no-op.
	if r := e.jk(dir, build...); r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	r := e.jk(dir, build...)
	if r.code != 0 || !strings.Contains(planLabel(t, r.stdout), "from the plan cache") {
		t.Fatalf("a no-op of a plugin build is not planned from the cache (plan %q): %s", planLabel(t, r.stdout), r)
	}
	listener := func() bool {
		found := false
		_ = filepath.WalkDir(filepath.Join(dir, "target"), func(p string, d os.DirEntry, _ error) error {
			if d != nil && d.Name() == "CalcListener.java" {
				found = true
			}
			return nil
		})
		return found
	}
	if !listener() {
		t.Fatal("ANTLR's default (listener = true) generated no CalcListener.java")
	}

	// The plugin's table: listener = false.
	toml := filepath.Join(dir, "jk.toml")
	b, _ := os.ReadFile(toml)
	write(t, toml, strings.Replace(string(b), "visitor = true", "visitor = true\nlistener = false", 1))
	r = e.jk(dir, build...)
	if r.code != 0 {
		t.Fatalf("after listener = false: %s", r)
	}
	if l := planLabel(t, r.stdout); strings.Contains(l, "from the plan cache") {
		t.Errorf("an edit to [java.antlr] was planned from the cache: %q", l)
	}
	if st := stepStatuses(t, r.stdout); st[". calc:java:plugin:generate-antlr"] != "succeeded" {
		t.Errorf("an edit to [java.antlr] did not rerun the step: %v", st)
	}
	if listener() {
		t.Error("listener = false still left CalcListener.java in the generated sources")
	}

	// The lock's tool rows: with them gone the step's tools are not pinned, which the plan says.
	lock := filepath.Join(dir, "jk-lock.toml")
	lb, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lb), "[[tool]]") {
		t.Fatalf("the lock pins no tool:\n%s", lb)
	}
	var kept []string
	skip := false
	for _, line := range strings.Split(string(lb), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") || trimmed == "'''" {
			skip = trimmed == "[[tool]]"
		}
		if !skip {
			kept = append(kept, line)
		}
	}
	write(t, lock, strings.Join(kept, "\n"))
	r = e.jk(dir, build...)
	t.Logf("after the tool rows were dropped: exit %d, plan %q", r.code, planLabel(t, r.stdout))
	if l := planLabel(t, r.stdout); strings.Contains(l, "from the plan cache") {
		t.Errorf("a lock without the tool rows was planned from the cache: %q", l)
	}
	if r.code != 0 && !strings.Contains(r.stdout+r.stderr, "jk lock") {
		t.Errorf("a lock without the tool rows failed without saying to run jk lock: %s", r)
	}
	if r.code == 0 {
		after, _ := os.ReadFile(lock)
		if !strings.Contains(string(after), "tool") {
			t.Errorf("the build passed with the tool pins gone and wrote none back:\n%s", after)
		}
	}
}

// listFiles is every file below dir, relative and sorted, skipping skip's subtrees.
func listFiles(t *testing.T, dir string, skip ...string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() && slices.Contains(skip, filepath.ToSlash(rel)) {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(out)
	return out
}

// A plugin build against the verbs around a build (branch verbs) and the quality lanes (branch
// quality): jk clean leaves the sources, the lock and the guard baseline and nothing else of a
// build, guard and format; the next build restores the generated sources from the cache; a
// second home restores the same from the remote tier and runs nothing; jk guard and jk format do
// not judge or rewrite the generated sources (jk keeps them under target/ too, outside both).
func TestJavaPluginCleanRemoteGuardFormat(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	a := pluginEnv(t, "antlr", antlrPackages)
	a.vars = append(a.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1", "JK_CACHE_REMOTE_TOKEN=tok")
	dir := fixture(t, "javaantlr")
	// A text rule the generated parser would break (it extends ANTLR's Parser; Main does not).
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.no-generated-header]
kind    = "text"
pattern = "extends Parser"
files   = ["**/*.java"]
hit     = "public class CalcParser extends Parser {"
instead = "hand-written sources"
why     = "checks that the guard does not read generated code"
`)
	fresh := listFiles(t, dir)
	build := []string{"-O", "jsonl", "build"}
	if r := firstJavaBuild(t, a, dir, build...); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	gen := func() []string {
		var g []string
		for _, f := range listFiles(t, filepath.Join(dir, "target")) {
			if strings.HasSuffix(f, "CalcParser.java") {
				g = append(g, f)
			}
		}
		return g
	}
	if len(gen()) == 0 {
		t.Fatalf("no generated CalcParser.java under target: %v", listFiles(t, filepath.Join(dir, "target")))
	}
	r := a.jk(dir, "-O", "jsonl", "guard")
	if r.code != 0 || strings.Contains(r.stdout, `"code":"guard:no-generated-header"`) {
		t.Errorf("jk guard judged the generated sources: %s", r)
	}
	r = a.jk(dir, "-O", "jsonl", "format", "--check")
	t.Logf("format --check: exit %d", r.code)
	if strings.Contains(r.stdout, "CalcParser") || strings.Contains(r.stdout, "CalcLexer") {
		t.Errorf("jk format --check named the generated sources: %s", r)
	}

	// clean: what the build, the guard and the format made goes; the sources, the lock stay.
	if r := a.jk(dir, "clean"); r.code != 0 {
		t.Fatalf("clean: %s", r)
	}
	after := listFiles(t, dir)
	for _, f := range after {
		if !slices.Contains(fresh, f) && f != "jk-lock.toml" {
			t.Errorf("jk clean left %s behind", f)
		}
	}
	for _, f := range append(fresh, "jk-lock.toml") {
		if !slices.Contains(after, f) {
			t.Errorf("jk clean deleted %s", f)
		}
	}
	r = a.jk(dir, build...)
	if r.code != 0 {
		t.Fatalf("build after clean: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". calc:java:plugin:generate-antlr"] != "cached" {
		t.Errorf("after clean the plugin step is %q, want cached (restored): %v", st[". calc:java:plugin:generate-antlr"], st)
	}
	if len(gen()) == 0 {
		t.Error("after clean the generated sources were not restored")
	}

	// The remote tier: a second home builds from the first home's uploads.
	a.stopDaemon()
	deadline := time.Now().Add(30 * time.Second)
	for srv.Records() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	b := pluginEnv(t, "antlr", antlrPackages)
	b.vars = append(b.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
	r = firstJavaBuild(t, b, dir, build...)
	if r.code != 0 {
		t.Fatalf("build in the second home: %s", r)
	}
	for step, st := range stepStatuses(t, r.stdout) {
		if st == "succeeded" {
			t.Errorf("the second home ran %s, which the first had uploaded", step)
		}
	}
	if len(gen()) == 0 {
		t.Error("the remote hit did not restore the generated sources")
	}
	if r := b.jk(dir, "run"); r.code != 0 || !strings.Contains(r.stdout, "1 + 2 * 3 = 7") {
		t.Errorf("jk run from the remote's outputs: %s", r)
	}
}

// jk watch test with B3's tag selection on a plugin build: the first run honours -I (the untagged
// test would fail), a grammar edit triggers one rerun, which runs the plugin step and the compile
// again and still honours -I. jk selective resolve names the grammar's member.
func TestJavaWatchGrammarEditWithSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sends an interrupt signal")
	}
	e := pluginEnv(t, "antlr", antlrPackages)
	dir := fixture(t, "javaantlr")
	if err := os.MkdirAll(filepath.Join(dir, "src/test/java/calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/java/calc/TaggedTest.java"), `package calc;

import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

class TaggedTest {
    @Test
    @Tag("fast")
    void fast() {}

    @Test
    void untagged() {
        fail("an untagged test ran under -I fast");
    }
}
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "watch", "test", "-I", "fast", "--debounce-ms", "300")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var out, errs strings.Builder
	cmd.Stdout = &lockedWriter{mu: &mu, b: &out}
	cmd.Stderr = &lockedWriter{mu: &mu, b: &errs}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	text := func() (string, string) { mu.Lock(); defer mu.Unlock(); return out.String(), errs.String() }
	waitFor := func(what string, n int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Minute)
		for {
			_, se := text()
			if strings.Count(se, what) >= n {
				return
			}
			if time.Now().After(deadline) {
				so, _ := text()
				t.Fatalf("no %d× %q:\n%s\n%s", n, what, se, so)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	// runs splits the jsonl output into jobs: the job-finished outcome and the step statuses.
	runs := func() []map[string]string {
		so, _ := text()
		var jobs []map[string]string
		cur := map[string]string{}
		for _, ev := range events(t, so) {
			switch ev["type"] {
			case "step-finished":
				cur[fmt.Sprint(ev["step"])] = fmt.Sprint(ev["status"])
			case "job-finished":
				o, _ := ev["outcome"].(map[string]any)
				cur["outcome"] = fmt.Sprint(o["status"])
				jobs = append(jobs, cur)
				cur = map[string]string{}
			}
		}
		return jobs
	}
	waitFor("watching:", 1)
	if j := runs(); len(j) != 1 || j[0]["outcome"] != "succeeded" {
		so, se := text()
		t.Fatalf("the first watch run under -I fast: %v\n%s\n%s", j, se, so)
	}
	g := filepath.Join(dir, "src/main/antlr4/calc/parse/Calc.g4")
	write(t, g, strings.Replace(readFile(t, g), "('*'|'/')", "('*'|'/'|'%')", 1))
	waitFor("watching:", 2)
	_, se := text()
	if n := strings.Count(se, "changed: running test"); n != 1 {
		t.Fatalf("a grammar edit ran %d test runs:\n%s", n, se)
	}
	j := runs()
	if len(j) != 2 {
		t.Fatalf("%d runs after the grammar edit: %v", len(j), j)
	}
	if j[1]["outcome"] != "succeeded" || j[1]["calc:java:plugin:generate-antlr"] != "succeeded" || j[1]["calc:java:compile"] != "succeeded" {
		t.Errorf("the rerun after a grammar edit: %v", j[1])
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("jk watch did not stop on an interrupt")
	}

	// selective: the grammar is the member's file.
	r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--files", "src/main/antlr4/calc/parse/Calc.g4")
	t.Logf("selective resolve: %s", r.stdout)
	if r.code != 0 || !strings.Contains(r.stdout, `"calc"`) && !strings.Contains(r.stdout, `"."`) {
		t.Errorf("jk selective resolve of the grammar: %s", r)
	}
}

// javaLaunch is one java process seen under /proc: its argv and JAVA_TOOL_OPTIONS.
type javaLaunch struct {
	argv []string
	jto  string
}

// watchJavas records every java process of this user whose working directory or arguments name
// under, until stop is closed (Linux: /proc).
func watchJavas(under string, stop <-chan struct{}) <-chan []javaLaunch {
	done := make(chan []javaLaunch, 1)
	go func() {
		seen := map[string]bool{}
		var got []javaLaunch
		for {
			select {
			case <-stop:
				done <- got
				return
			default:
			}
			ents, _ := os.ReadDir("/proc")
			for _, d := range ents {
				pid := d.Name()
				if pid[0] < '0' || pid[0] > '9' {
					continue
				}
				exe, err := os.Readlink(filepath.Join("/proc", pid, "exe"))
				if err != nil || filepath.Base(exe) != "java" {
					continue
				}
				// A process caught between exec and its arguments being readable (or already
				// exiting) has no command line yet: look again on the next pass.
				cmd, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
				if len(cmd) == 0 {
					continue
				}
				// Seen by its command line too: a JVM's child caught between fork and exec is still
				// the parent's java with the parent's arguments, and keyed by pid alone the tool it
				// then became was never looked at (CI's loaded runner saw only the plugin fork).
				key := pid + "\x00" + string(cmd)
				if seen[key] {
					continue
				}
				seen[key] = true
				cwd, _ := os.Readlink(filepath.Join("/proc", pid, "cwd"))
				argv := strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
				if !strings.HasPrefix(cwd, under) && !strings.Contains(string(cmd), under) {
					continue
				}
				l := javaLaunch{argv: argv}
				envb, _ := os.ReadFile(filepath.Join("/proc", pid, "environ"))
				for _, kv := range strings.Split(string(envb), "\x00") {
					if v, ok := strings.CutPrefix(kv, "JAVA_TOOL_OPTIONS="); ok {
						l.jto = v
					}
				}
				got = append(got, l)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	return done
}

// Every JVM a plugin build starts (the plugin's worker fork and the tool it forks, here ANTLR's)
// takes the private user.home, never the password database's: a plugin under test must not read
// the account's ~/.m2/settings.xml or git config.
func TestJavaPluginForksTakeThePrivateHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	e := pluginEnv(t, "antlr", antlrPackages)
	dir := fixture(t, "javaantlr")
	stop := make(chan struct{})
	got := watchJavas(dir, stop)
	r := firstJavaBuild(t, e, dir, "build", "-S")
	close(stop)
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	launches := <-got
	want := "-Duser.home=" + e.user
	mains := map[string]bool{}
	for _, l := range launches {
		main := ""
		for i := 1; i < len(l.argv); i++ {
			a := l.argv[i]
			if a == "-cp" || a == "-classpath" {
				i++
				continue
			}
			if !strings.HasPrefix(a, "-") {
				main = a
				break
			}
		}
		mains[main] = true
		home := ""
		for _, a := range l.argv {
			if strings.HasPrefix(a, "-Duser.home=") {
				home = a
			}
		}
		if home == "" && strings.Contains(l.jto, want) {
			home = want
		}
		if home != want {
			t.Errorf("%s started with user.home %q (JAVA_TOOL_OPTIONS %q), not the private %s", main, home, l.jto, e.user)
		}
	}
	if !mains["cc.jumpkick.plugin.process.PluginMain"] || !mains["cc.jumpkick.antlr.AntlrMain"] {
		t.Errorf("the plugin fork or ANTLR's tool JVM was not seen: %v", mains)
	}
}

// The MCP surface over the merged branches on a Java workspace: tools/list (extended) holds the
// verbs' tools (explain, disk, affected_tests, doctor, machine), the lifecycle's (new, import:
// the Java pack serves project/new and project/import) and the refactorings that work; the build
// tool runs the quality lanes (guard, deny) and its verdict names their findings.
func TestMCPMergedToolsOnJava(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/main/java/com/example/Cache.java"), `package com.example;

import java.lang.ref.SoftReference;

public class Cache {
    private SoftReference<String> held = new SoftReference<>("x");

    public String get() {
        return held.get();
    }
}
`)
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.no-soft-reference]
kind       = "forbid"
signatures = ["java.lang.ref.SoftReference"]
instead    = "a bounded cache with an explicit eviction policy"
why        = "a SoftReference is cleared at the collector's discretion"
`)
	base := readFile(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), base+"\n[java.deny.licenses]\nallow = [\"MIT\"]\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	list := c.call("tools/list", map[string]any{"extended": true})
	names := map[string]bool{}
	tools, _ := list["tools"].([]any)
	for _, x := range tools {
		if m, ok := x.(map[string]any); ok {
			names[fmt.Sprint(m["name"])] = true
		}
	}
	for _, want := range []string{"build", "explain", "disk", "affected_tests", "doctor", "machine", "new", "import", "rename", "delete", "move", "pull_up", "publish"} {
		if !names[want] {
			t.Errorf("tools/list lacks %s: %v", want, names)
		}
	}
	for _, unlisted := range []string{"extract_interface"} {
		if names[unlisted] {
			t.Errorf("tools/list offers %s, which does not work yet", unlisted)
		}
	}
	if text, _ := c.tool("skill", map[string]any{"topic": "guards"}); !strings.Contains(text, "jk-guards.toml") {
		t.Errorf("skill(topic=guards) on a Java workspace: %s", text)
	}
	text, isErr := c.tool("build", map[string]any{"kind": "guard", "dir": dir})
	t.Logf("build(kind=guard): %v %s", isErr, text)
	// The verdict names the sites (jk's message carries the signature, not the rule's id).
	if !strings.Contains(text, "Cache.java:6") || !strings.Contains(text, "SoftReference") {
		t.Errorf("build(kind=guard) did not name the rule's sites: %s", text)
	}
	text, _ = c.tool("build", map[string]any{"kind": "deny", "dir": dir})
	t.Logf("build(kind=deny): %s", text)
	if !strings.Contains(text, "commons-lang3") {
		t.Errorf("build(kind=deny) did not name the licence violation: %s", text)
	}
}

// Every template jk new offers, made in a private home, tested (jk test), built and run (jk run,
// a server stopped after a minute once it said it started), then guarded (jk guard: the starter
// guard pack it extends pinned in jkd's lock and its rules green), each one's outcome logged as a
// table. Opt-in (JK_E2E_TEMPLATES=1, with JK_E2E_NETWORK=1): the templates' tools and frameworks
// come from Maven Central, or with JK_E2E_TEMPLATES_SEED=all from copies of the real Maven
// repository and store (offline), or with JK_E2E_TEMPLATES_SEED=none from empty stores (a new
// user's first run). JK_E2E_TEMPLATES_ONLY=<id,…> narrows it.
func TestJavaNewEveryTemplate(t *testing.T) {
	if os.Getenv("JK_E2E_TEMPLATES") != "1" {
		t.Skip("JK_E2E_TEMPLATES=1 builds and tests every template")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		switch os.Getenv("JK_E2E_TEMPLATES_SEED") {
		case "none":
			// A new user's machine: empty stores, everything fetched (JK_E2E_NETWORK=1).
			s := javatest.Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
			for _, d := range []string{s.Home, s.Store, s.M2} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			return s
		case "all":
			// Central throttles (HTTP 429): every package of the real Maven repository and the
			// real store's records, copied (reflinked where the file system can), never linked.
			return seedAll(t, javatest.Seed(t, dir, nil))
		}
		return javatest.Seed(t, dir, nil)
	})
	// Offline, nothing may reach the network: every child's proxy is a server that records what
	// it is asked and answers nothing, so a request any process sends (jkd's fetch, a JVM's own
	// HTTP client) is caught here rather than lost to a 429 or a timeout.
	offline := os.Getenv("JK_E2E_NETWORK") != "1"
	var asked []string
	var askedMu sync.Mutex
	if offline {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			askedMu.Lock()
			asked = append(asked, r.Method+" "+r.Host+r.URL.Path)
			askedMu.Unlock()
			http.Error(w, "offline test: no network", http.StatusForbidden)
		}))
		defer proxy.Close()
		for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			e.vars = append(e.vars, k+"="+proxy.URL)
		}
		e.vars = append(e.vars, "NO_PROXY=", "no_proxy=")
	}
	top := t.TempDir()
	r := e.jk(top, "-O", "jsonl", "template", "list")
	if r.code != 0 {
		t.Fatalf("jk template list: %s", r)
	}
	var ids []string
	for _, ev := range events(t, r.stdout) {
		for _, key := range []string{"templates", "rows"} {
			rows, _ := ev[key].([]any)
			for _, x := range rows {
				if m, ok := x.(map[string]any); ok {
					if id := fmt.Sprint(m["id"]); id != "" && id != "<nil>" {
						ids = append(ids, id)
					}
				}
			}
		}
		if id, ok := ev["id"].(string); ok && ev["type"] == "template" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Fatalf("no templates listed: %s", r.stdout)
	}
	if only := os.Getenv("JK_E2E_TEMPLATES_ONLY"); only != "" {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(strings.Split(only, ","), id) })
	}
	var table, bad []string
	for _, id := range ids {
		name := "t-" + strings.NewReplacer("/", "-", ".", "-").Replace(id)
		askedMu.Lock()
		before := len(asked)
		askedMu.Unlock()
		row := func(what string) {
			askedMu.Lock()
			hosts := map[string]int{}
			for _, a := range asked[before:] {
				hosts[strings.Fields(a)[1]]++
			}
			askedMu.Unlock()
			if len(hosts) > 0 {
				what += fmt.Sprintf(" (requests: %v)", hosts)
			}
			table = append(table, fmt.Sprintf("| %s | %s |", id, what))
			if !strings.HasPrefix(what, "pass") {
				bad = append(bad, id+": "+what)
			}
		}
		if r := e.jk(top, "new", "-t", id, "-U", "com.acme", name); r.code != 0 {
			row("new failed: " + firstLine(r.stdout+r.stderr))
			continue
		}
		r := e.jk(filepath.Join(top, name), "-O", "jsonl", "test")
		if r.code != 0 {
			msg := ""
			for _, ev := range events(t, r.stdout) {
				if ev["type"] == "diagnostic" {
					d, _ := ev["diagnostic"].(map[string]any)
					if d["severity"] == "error" && msg == "" {
						msg = firstLine(fmt.Sprint(d["message"]))
					}
				}
			}
			if msg == "" {
				t.Logf("%s: jk test exit %d:\n%s", id, r.code, tail(r.stdout+r.stderr, 25))
			}
			row(fmt.Sprintf("test exit %d: %s", r.code, msg))
			continue
		}
		n := passedCases(t, r.stdout)
		if n == 0 {
			row(fmt.Sprintf("exit 0 but no test ran (%v): not a pass", r.wall.Round(time.Millisecond)))
			continue
		}
		testWall := r.wall
		// Then what a user types next: jk build (its outputs, the jars), and jk run where the
		// template has a program; a library has none, and says so.
		if r := e.jk(filepath.Join(top, name), "build"); r.code != 0 {
			row(fmt.Sprintf("test passed (%d cases); build exit %d: %s", n, r.code, firstLine(lastOutputLine(r.stderr+r.stdout))))
			continue
		}
		log := dayOneLog{dir: os.Getenv("JK_E2E_DAYONE_OUT"), id: name}
		run := dayOneRun(t, e, filepath.Join(top, name), &log)
		if strings.Contains(id, "library") && strings.Contains(run, "nothing to run") {
			run = "pass (a library: no program)"
		}
		if !strings.HasPrefix(run, "pass") {
			row(fmt.Sprintf("test passed (%d cases); run: %s", n, run))
			continue
		}
		// Then jk guard, the first thing a new user's agent runs: the starter guard pack the
		// template extends is pinned in jkd's lock ([[pack.java.guards]]) and its rules pass.
		noFormatFirstOffline(t, filepath.Join(top, name))
		guard := dayOneStep(t, e, filepath.Join(top, name), &log, "guard", "guard")
		if !strings.HasPrefix(guard, "pass") {
			row(fmt.Sprintf("test passed (%d cases); run %s; guard %s", n, strings.TrimPrefix(run, "pass "), guard))
			continue
		}
		rules, _ := os.ReadFile(filepath.Join(top, name, "jk-guards.toml"))
		lock, _ := os.ReadFile(filepath.Join(top, name, "jk-lock.toml"))
		if strings.Contains(string(rules), "cc.jumpkick.guards:") && !strings.Contains(string(lock), "[[pack.java.guards]]") {
			row("guard passed, but jk-lock.toml pins no guard pack ([[pack.java.guards]])")
			continue
		}
		row(fmt.Sprintf("pass (%d cases, %v); run %s; guard %s", n, testWall.Round(time.Millisecond), strings.TrimPrefix(run, "pass "), guard))
	}
	t.Logf("jk new -t <id>, then jk test, jk build and jk run, each template:\n| template | result |\n|---|---|\n%s", strings.Join(table, "\n"))
	// Every template jk new offers builds and passes its test; one that exits 0 having run no test
	// is a false green, and fails here as loudly as a broken one.
	for _, b := range bad {
		t.Errorf("template %s", b)
	}
	askedMu.Lock()
	defer askedMu.Unlock()
	if len(asked) > 0 {
		t.Errorf("offline, %d requests reached the network (the proxy):\n  %s", len(asked), strings.Join(asked, "\n  "))
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
