package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/packs/java/javatest"
)

// planLabel is the plan phase's finished label of a -O jsonl run.
func planLabel(t *testing.T, out string) string {
	t.Helper()
	for _, ev := range events(t, out) {
		if ev["type"] == "phase" && ev["phase"] == "plan" && ev["status"] == "finished" {
			return fmt.Sprint(ev["label"])
		}
	}
	return ""
}

// planCacheLog is what jkd's log says of its plan cache (JK_PLAN_CACHE_DEBUG=1): why the answers
// of the last few plans were not reused or not kept.
func planCacheLog(e *env) string {
	b, _ := os.ReadFile(filepath.Join(e.home, "daemon", "jkd.log"))
	var lines []string
	for l := range strings.Lines(string(b)) {
		if strings.HasPrefix(l, "plan cache: ") || strings.Contains(l, "from the plan cache differs") {
			lines = append(lines, "  "+strings.TrimRight(l, "\n"))
		}
	}
	if len(lines) == 0 {
		return "  (nothing)"
	}
	return strings.Join(lines[max(0, len(lines)-30):], "\n")
}

// waitHostGone waits for the Java pack host to idle out.
func waitHostGone(t *testing.T, e *env) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	pid := 0
	for {
		h := javaHost(e.daemonStatus())
		if h == nil {
			break
		}
		pid = h.PID
		if time.Now().After(deadline) {
			t.Fatal("the Java host did not idle out")
		}
		time.Sleep(200 * time.Millisecond)
	}
	// It is out of jkd's books at once; its process takes a moment to exit.
	for pid > 0 && proc.OwnerOf(pid).Alive() {
		if time.Now().After(deadline) {
			t.Fatalf("the Java host (pid %d) did not exit", pid)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// After the Java host idled out, a no-op and a source-only edit are planned from jkd's plan cache
// and start no host; a manifest edit and a new source file are planned by the host again, and the
// new file is built.
func TestJavaPlanCacheAfterIdleOut(t *testing.T) {
	e := javaEnv(t)
	// JK_PLAN_CACHE_DEBUG: jkd's log says why each answer was not reused or not kept, for a failure.
	e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=1500", "JK_PLAN_CACHE_DEBUG=1")
	// The client's JAVA_HOME names a JDK only that variable finds, beside the one jk discovers (CI's
	// runner: setup-java's JDK and /usr/lib/jvm's): a host started for the job runs on it, however
	// the job starts it. (Linked files: not on Windows.)
	if runtime.GOOS != "windows" {
		clientJDK(t, e)
	}
	dir := fixture(t, "javatrio")
	build := []string{"-O", "jsonl", "build", "-S"}
	if r := firstJavaBuild(t, e, dir, build...); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if r := e.jk(dir, build...); r.code != 0 { // the lock was written by the first: now frozen
		t.Fatalf("second build: %s", r)
	}
	step := func(what string, wantCached bool, check func(r result)) {
		t.Helper()
		waitHostGone(t, e)
		start := time.Now()
		r := e.jk(dir, build...)
		if r.code != 0 {
			t.Fatalf("%s: %s", what, r)
		}
		label := planLabel(t, r.stdout)
		cached := strings.Contains(label, "from the plan cache")
		host := javaHost(e.daemonStatus())
		t.Logf("%s: %v, plan %q, host running %v", what, time.Since(start).Round(time.Millisecond), label, host != nil)
		if cached != wantCached {
			t.Fatalf("%s: plan %q, want from the cache: %v; jkd's plan cache said:\n%s", what, label, wantCached, planCacheLog(e))
		}
		// A cached plan needs no host to plan: with nothing to run (every step cached) no JVM
		// starts. A step that compiles may start it: the Java pack's host is its compiler too
		// (jk-java, servedBy "host").
		ran := false
		for _, s := range stepStatuses(t, r.stdout) {
			ran = ran || s != "cached"
		}
		if wantCached && host != nil && !ran {
			t.Fatalf("%s: a plan from the cache started the host (pid %d)", what, host.PID)
		}
		if check != nil {
			check(r)
		}
	}
	step("no-op after the idle-out", true, func(r result) {
		for k, s := range stepStatuses(t, r.stdout) {
			if s != "cached" {
				t.Errorf("no-op: %s is %s", k, s)
			}
		}
	})
	names := filepath.Join(dir, "lib/src/main/java/trio/lib/Names.java")
	b, _ := os.ReadFile(names)
	write(t, names, strings.Replace(string(b), "StringUtils.capitalize(s)", "StringUtils.capitalize(s.trim())", 1))
	step("body edit", true, func(r result) {
		if s := stepStatuses(t, r.stdout)["lib java:compile"]; s != "succeeded" {
			t.Errorf("body edit: lib compile %s", s)
		}
	})
	man := filepath.Join(dir, "lib/jk.toml")
	m, _ := os.ReadFile(man)
	write(t, man, string(m)+"\n# a comment the parsed tables do not show\n")
	step("manifest edit", false, nil)
	write(t, filepath.Join(dir, "lib/src/main/java/trio/lib/Extra.java"), "package trio.lib;\n\npublic final class Extra {\n    private Extra() {}\n}\n")
	step("new source file", false, func(r result) {
		if s := stepStatuses(t, r.stdout)["lib java:compile"]; s != "succeeded" {
			t.Errorf("new file: lib compile %s", s)
		}
		if _, err := os.Stat(filepath.Join(dir, "target/lib/classes/trio/lib/Extra.class")); err != nil {
			t.Errorf("the new class was not built: %v", err)
		}
	})
	step("no-op again", true, nil)
	// With tests the plan holds test actions, whose keys the pack reads from state it cannot name:
	// it is planned by the host each time, and stays correct.
	waitHostGone(t, e)
	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build with tests: %s", r)
	}
	if l := planLabel(t, r.stdout); strings.Contains(l, "from the plan cache") {
		t.Fatalf("a plan with test actions came from the cache: %q", l)
	}
}

// Two Java workspaces built one after the other share the daemon's javac worker (each keeps a
// pack host of its own: the Java host is told its workspace once, at describe). Logged: the
// process tree's peak and what is resident after the second build. JK_POOLS_PER_WORKSPACE=1
// measures the old way, a worker pool per workspace.
func TestTwoJavaWorkspacesShareWorkers(t *testing.T) {
	e := javaEnv(t)
	perWS := os.Getenv("JK_POOLS_PER_WORKSPACE") == "1"
	if perWS {
		e.vars = append(e.vars, "JK_POOLS_PER_WORKSPACE=1")
	}
	one, two := fixture(t, "javatrio"), filepath.Join(t.TempDir(), "javatrio2")
	copyTree(t, filepath.Join("testdata", "javatrio"), two)
	// Different sources, so the second workspace compiles rather than hits the first's cache.
	names := filepath.Join(two, "lib/src/main/java/trio/lib/Names.java")
	b, _ := os.ReadFile(names)
	write(t, names, strings.Replace(string(b), "StringUtils.capitalize(s)", "StringUtils.capitalize(s.trim())", 1))
	rss := sampleTree(e.home)
	for i, dir := range []string{one, two} {
		r := firstJavaBuild(t, e, dir, "build", "-S")
		if r.code != 0 {
			t.Fatalf("workspace %d: %s", i+1, r)
		}
	}
	peak := rss.done()
	rss = sampleTree(e.home)
	time.Sleep(time.Second)
	settled := rss.done()
	st := e.daemonStatus()
	t.Logf("two workspaces (pools per workspace: %v): peak %s; resident after %s; packs %d, workers idle %d busy %d",
		perWS, peak, settled, len(st.Packs), st.Workers.Idle, st.Workers.Busy)
	if want := 1; !perWS && st.Workers.Idle+st.Workers.Busy != want {
		t.Errorf("workers after two workspaces: %d, want %d shared", st.Workers.Idle+st.Workers.Busy, want)
	}
}

// The plan cache against what a member ships and against a rename's second build: an install or
// a publish (they write outside the build, and read the Maven local repository, the publish
// settings and the signing key) is planned by the host every time and leaves the build's cached
// plan as it was; a build after it is served that plan, which holds the sources jar (as jk's
// build) and no install or publish. A rename that moves a
// type to a new file is planned again, and one that changes a method's name only is served the
// same plan, whose compile reads the edited sources: neither is proven against a stale plan.
func TestJavaPlanCacheShipAndRename(t *testing.T) {
	var stores javatest.Stores
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		stores = javatest.Seed(t, dir, nil)
		return stores
	})
	dir := fixture(t, "javaapp")
	toml, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), string(toml)+`
[java.publish]
url = "https://example.invalid/app"

[[java.publish.licenses]]
name = "Apache-2.0"

[publish]
sign = false
`)
	build := []string{"-O", "jsonl", "build", "-S"}
	if r := firstJavaBuild(t, e, dir, build...); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if r := e.jk(dir, build...); r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	plan := func(what string, wantCached bool, args ...string) result {
		t.Helper()
		r := e.jk(dir, args...)
		label := planLabel(t, r.stdout)
		t.Logf("%s: exit %d, plan %q", what, r.code, label)
		if label == "" {
			t.Fatalf("%s: no plan phase: %s", what, r)
		}
		if cached := strings.Contains(label, "from the plan cache"); cached != wantCached {
			t.Fatalf("%s: plan %q, want from the cache: %v", what, label, wantCached)
		}
		return r
	}
	shipping := func(what string, r result) {
		t.Helper()
		for k := range stepStatuses(t, r.stdout) {
			if strings.Contains(k, "java:install") || strings.Contains(k, "java:publish") {
				t.Errorf("%s ran %s", what, k)
			}
		}
		// A library's sources jar comes with every build, as jk's.
		if _, ok := stepStatuses(t, r.stdout)[". app:java:sources"]; !ok {
			t.Errorf("%s planned no sources jar: %v", what, stepStatuses(t, r.stdout))
		}
	}
	shipping("no-op", plan("no-op", true, build...))
	for i := range 2 {
		r := plan(fmt.Sprintf("install %d", i+1), false, "-O", "jsonl", "install", "-S")
		if r.code != 0 {
			t.Fatalf("install: %s", r)
		}
		if st := stepStatuses(t, r.stdout); st[". app:java:install"] != "succeeded" {
			t.Fatalf("install %d: %v", i+1, st)
		}
	}
	if _, err := os.Stat(filepath.Join(stores.M2, "com", "example", "app", "0.1.0-SNAPSHOT", "app-0.1.0-SNAPSHOT.pom")); err != nil {
		t.Fatalf("install wrote nothing to the private Maven repository: %v", err)
	}
	r := plan("publish dry run", false, "-O", "jsonl", "publish", "-S", "--dry-run", "-R", "https://example.invalid/maven/")
	if r.code != 0 {
		t.Fatalf("publish --dry-run: %s", r)
	}
	shipping("a build after install and publish", plan("a build after install and publish", true, build...))

	// A rename's second build, after the edits: a type moved to a new file is planned again.
	src := filepath.Join(dir, "src/main/java/com/example")
	b, _ := os.ReadFile(filepath.Join(src, "Greeter.java"))
	if err := os.Remove(filepath.Join(src, "Greeter.java")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "Welcomer.java"), strings.ReplaceAll(string(b), "Greeter", "Welcomer"))
	test := filepath.Join(dir, "src/test/java/com/example/GreeterTest.java")
	tb, _ := os.ReadFile(test)
	write(t, test, strings.ReplaceAll(string(tb), "new Greeter()", "new Welcomer()"))
	r = plan("a type renamed", false, build...)
	if r.code != 0 {
		t.Fatalf("after the type rename: %s", r)
	}
	classes := func() string {
		var names []string
		_ = filepath.WalkDir(filepath.Join(dir, "target"), func(p string, d os.DirEntry, _ error) error {
			if d != nil && !d.IsDir() && strings.HasSuffix(p, ".class") && !strings.Contains(p, ".state") {
				names = append(names, filepath.Base(p))
			}
			return nil
		})
		return strings.Join(names, " ")
	}
	if c := classes(); !strings.Contains(c, "Welcomer.class") || strings.Contains(c, " Greeter.class") || strings.HasPrefix(c, "Greeter.class") {
		t.Errorf("after the type rename the classes are %s", c)
	}
	// A method renamed in place: the same plan, and its compile reads the edited file.
	wb, _ := os.ReadFile(filepath.Join(src, "Welcomer.java"))
	write(t, filepath.Join(src, "Welcomer.java"), strings.Replace(string(wb), "public String greet(", "public String welcome(", 1))
	write(t, test, strings.ReplaceAll(strings.ReplaceAll(string(tb), "new Greeter()", "new Welcomer()"), ".greet(", ".welcome("))
	r = plan("a method renamed", true, build...)
	if r.code != 0 {
		t.Fatalf("after the method rename: %s", r)
	}
	if s := stepStatuses(t, r.stdout)[". app:java:compile"]; s != "succeeded" {
		t.Errorf("after the method rename the compile is %q, want succeeded", s)
	}
	// The tests compile against the renamed method (a stale plan would compile the old file list).
	if r := e.jk(dir, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("build with tests after the renames: %s", r)
	}
}
