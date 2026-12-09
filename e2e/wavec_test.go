package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The graph against a member with Kotlin beside Java (wave C: the graph's tiers are Java's and
// the pack compiles Kotlin): a Java method used only from Kotlin. Its usages answer may not claim
// to be complete while the Kotlin file that calls it was read by no extractor, and a rename of it
// may not leave the member uncompilable: either the Kotlin call follows, or nothing is changed and
// the answer says why.
func TestJavaGraphAcrossLanguages(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langmixed")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	r := e.jk(dir, "code", "usages", "JavaUtil.round2", "-v")
	t.Logf("jk code usages JavaUtil.round2 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	out := r.stdout + r.stderr
	// Kotlin's exact facts (branch jvmfacts) name the use; before them the answer had to say it
	// was not complete (Shapes.kt unread), never complete with no use.
	if !strings.Contains(out, "Shapes.kt:5") || !strings.Contains(out, "Complete:") {
		t.Errorf("usages of a method only Kotlin calls do not name Shapes.kt:5 exactly:\n%s", out)
	}
	// A safe delete of it must not go through: Kotlin still calls it.
	r = e.jk(dir, "code", "delete", "JavaUtil.round2")
	t.Logf("jk code delete JavaUtil.round2 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if j, _ := os.ReadFile(filepath.Join(dir, "src/main/java/com/example/JavaUtil.java")); r.code == 0 || !strings.Contains(string(j), "round2(") {
		t.Errorf("a safe delete of a method Kotlin calls went through (exit %d)", r.code)
	}
	shapes := filepath.Join(dir, "src/main/kotlin/com/example/Shapes.kt")
	r = e.jk(dir, "code", "rename", "JavaUtil.round2", "round4")
	t.Logf("jk code rename JavaUtil.round2 round4 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	b, _ := os.ReadFile(shapes)
	j, _ := os.ReadFile(filepath.Join(dir, "src/main/java/com/example/JavaUtil.java"))
	renamed := strings.Contains(string(j), "round4(")
	if renamed && !strings.Contains(string(b), "JavaUtil.round4(") {
		t.Errorf("the rename changed JavaUtil.java but not its Kotlin caller:\n%s", b)
	}
	if renamed && r.code != 0 {
		t.Errorf("the rename failed (exit %d) yet left JavaUtil.java changed", r.code)
	}
	if b := e.jk(dir, "build"); b.code != 0 {
		t.Errorf("the member does not build after the rename (exit %d):\n%s", b.code, tail(b.stdout+b.stderr, 20))
	}
}

// Wave C's plan inputs against jkd's plan cache: each change is followed by an answer that sees
// it, never one a kept plan made before it.
//   - The first Kotlin file in a Java-only member: a kept plan has no Kotlin compile, and would
//     leave the file unbuilt with the build green.
//   - The IDE model after a manifest edit it reads: the main class.
//
// Not plan inputs, so not here: [release] (the client reads it each run, cmd/jk/release.go), the
// quarantine file (read by jkd as each job starts, internal/pipeline/quarantine.go; its release
// failing the next run is TestJavaQuarantine), and logins (a job's asker is new each job,
// internal/pipeline/credsask.go, keyed by the job's environment).
func TestJavaPlanCacheWaveCInputs(t *testing.T) {
	e := langEnv(t)
	kotlinFile := func(dir string) {
		t.Helper()
		mkdirs(t, filepath.Join(dir, "src/main/kotlin/com/example"))
		write(t, filepath.Join(dir, "src/main/kotlin/com/example/Twice.kt"), "package com.example\n\nfun twice(x: Int): Int = x * 2\n")
	}

	// The IDE model after a manifest edit it reads (the application's main class). Its languages
	// would not do: a member that declares [java] is Java to jk's model whatever its sources hold
	// (Languages.resolve), in the Java-only jk too.
	ide := fixture(t, "javaapp")
	if r := e.jk(ide, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	mains := func() string {
		t.Helper()
		r := e.jk(ide, "ide", "--print-model")
		i := strings.Index(r.stdout, `"mainClasses":`)
		if r.code != 0 || i < 0 {
			t.Fatalf("jk ide --print-model: %s", r)
		}
		return r.stdout[i:][:min(60, len(r.stdout)-i)]
	}
	for i := range 2 {
		if m := mains(); strings.Contains(m, "Greeter") {
			t.Fatalf("model %d names a main class before one is declared: %s", i+1, m)
		}
	}
	itoml := filepath.Join(ide, "jk.toml")
	write(t, itoml, readFile(t, itoml)+"\n[java.application]\nmain = \"com.example.Greeter\"\n")
	if m := mains(); !strings.Contains(m, "com.example.Greeter") {
		t.Errorf("the IDE model after [java.application] main was declared: %s (a kept read)", m)
	}

	// The build: the Kotlin version the seeded stores hold is named before any plan is kept, so
	// the only change after that is the file.
	dir := fixture(t, "javaapp")
	toml := filepath.Join(dir, "jk.toml")
	write(t, toml, strings.Replace(readFile(t, toml), "version = 25\n", "version = 25\nkotlin = \"2.4.21\"\n", 1))
	for i := range 2 {
		if r := e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != 0 {
			t.Fatalf("build %d: %s", i+1, tail(r.stdout+r.stderr, 30))
		}
	}
	kotlinFile(dir)
	r := e.jk(dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("build after a Kotlin file appeared: %s", tail(r.stdout+r.stderr, 30))
	}
	ran := false
	for step, st := range stepStatuses(t, r.stdout) {
		if strings.HasSuffix(step, "java:compile-kotlin") && st == "succeeded" {
			ran = true
		}
	}
	if !ran {
		t.Errorf("the first Kotlin file was not compiled (a kept plan): %v", stepStatuses(t, r.stdout))
	}
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// Every verb wave C added or reached, run --offline in a member with Java and Kotlin, behind a
// proxy that records what it is asked and answers nothing: an offline run sends nothing,
// whatever its outcome (a verb that needs the network fails and says so). Each verb's exit and
// first line are logged as a table.
func TestJavaOfflineEveryVerb(t *testing.T) {
	e := langEnv(t)
	asked := recordingProxy(t, e)
	dir := fixture(t, "langmixed")
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		if strings.Contains(r.stdout+r.stderr, "Forbidden") && len(*asked) > 0 {
			// The proxy answers nothing, so the first build must come from the seeded stores
			// alone: the Kotlin and Groovy closures copied from this machine's Maven repository
			// and jk store (langEnv). A machine without them (a clean one) cannot run this test.
			t.Skipf("the first build needs packages this machine does not hold (it asked the network for %d, first %s)", len(*asked), (*asked)[0])
		}
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	*asked = nil // the seeded first build is not under test
	gradle := t.TempDir()
	writeAll(t, filepath.Join(gradle, "gradle/wrapper/gradle-wrapper.properties"),
		"distributionUrl=https\\://services.gradle.org/distributions/gradle-9.2.1-bin.zip\n")
	writeAll(t, filepath.Join(gradle, "settings.gradle.kts"), "rootProject.name = \"g\"\n")
	writeAll(t, filepath.Join(gradle, "build.gradle.kts"), "plugins { java }\n")
	top := t.TempDir()
	verbs := []struct {
		dir  string
		args []string
	}{
		{dir, []string{"build"}}, {dir, []string{"test"}}, {dir, []string{"run"}},
		{dir, []string{"format", "--check"}}, {dir, []string{"guard"}}, {dir, []string{"audit"}}, {dir, []string{"deny"}},
		{dir, []string{"lock"}}, {dir, []string{"outdated"}}, {dir, []string{"update"}}, {dir, []string{"tree"}},
		{dir, []string{"ide", "--print-model"}}, {dir, []string{"ide"}}, {dir, []string{"sync", "-s"}},
		{dir, []string{"export", "maven"}}, {dir, []string{"docs"}}, {dir, []string{"assemble", "--fat"}},
		{dir, []string{"image"}}, {dir, []string{"verify"}}, {dir, []string{"install"}},
		{dir, []string{"flaky"}}, {dir, []string{"test", "--quarantined"}},
		{dir, []string{"code", "usages", "JavaUtil.round2"}},
		{top, []string{"new", "-t", "java/app", "-U", "com.acme", "offapp"}},
		{top, []string{"new", "-t", "kotlin/app", "-U", "com.acme", "offkt"}},
		{gradle, []string{"import"}},
	}
	var table, sent []string
	for _, v := range verbs {
		*asked = nil
		r := e.jk(v.dir, append([]string{"--offline"}, v.args...)...)
		line := firstLine(r.stdout + r.stderr)
		table = append(table, fmt.Sprintf("| %s | %d | %d | %s |", strings.Join(v.args, " "), r.code, len(*asked), line))
		for _, a := range *asked {
			sent = append(sent, strings.Join(v.args, " ")+": "+a)
		}
	}
	t.Logf("jk --offline <verb>:\n| verb | exit | requests | first line |\n|---|---|---|---|\n%s", strings.Join(table, "\n"))
	if len(sent) > 0 {
		t.Errorf("offline, %d requests reached the network (the proxy):\n  %s", len(sent), strings.Join(sent, "\n  "))
	}
}

// recordingProxy points every child of e at a proxy that records each request and refuses it,
// and returns the record (the test may reset it).
func recordingProxy(t *testing.T, e *env) *[]string {
	t.Helper()
	var mu sync.Mutex
	asked := &[]string{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*asked = append(*asked, r.Method+" "+r.Host+r.URL.Path)
		mu.Unlock()
		http.Error(w, "offline test: no network", http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		e.vars = append(e.vars, k+"="+proxy.URL)
	}
	e.vars = append(e.vars, "NO_PROXY=", "no_proxy=")
	return asked
}
