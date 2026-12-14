package e2e

import (
	"crypto/md5"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// An unmodified Gradle build through the real jk and jkd (the gradle pack, docs/design/
// native-builds.md): a build with a settings script and no jk.toml builds and tests with its own
// Gradle wrapper on the JDK its scripts ask for, offline. The wrapper downloads nothing: the
// machine's Gradle stands in the private Gradle home as the distribution the wrapper pins, and the
// dependency cache is copied from a seed that packs/gradle/test-seed.sh makes (JK_E2E_GRADLE_SEED,
// which also holds the wrapper's files). The JDK kind is the Java pack's, so these tests skip
// without an assembled Java pack, as the Java tests do.

// gradleEnv is newEnv with the packs directory (the Java pack's JDK kind), a JDK, a private
// Gradle home holding the seed's dependency cache and the machine's Gradle as the wrapper's
// distribution, and Gradle's daemons stopped when the test ends; or a skip naming what is missing.
// It returns the env and the seed.
func gradleEnv(t *testing.T) (*env, string) {
	t.Helper()
	seed := os.Getenv("JK_E2E_GRADLE_SEED")
	if seed == "" {
		t.Skip("no Gradle seed: JK_E2E_GRADLE_SEED (packs/gradle/test-seed.sh)")
	}
	home := gradleHome()
	if home == "" {
		t.Skip("no Gradle (JK_E2E_GRADLE_HOME, GRADLE_HOME, gradle on PATH or SDKMAN's current)")
	}
	url, err := wrapperURL(filepath.Join(seed, "wrapper", "gradle", "wrapper", "gradle-wrapper.properties"))
	if err != nil {
		t.Fatalf("the seed's wrapper: %v", err)
	}
	dist := strings.TrimSuffix(url[strings.LastIndex(url, "/")+1:], ".zip") // gradle-9.7.1-bin
	version := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(dist, "gradle-"), "-bin"), "-all")
	if !fileExists(filepath.Join(home, "lib", "gradle-launcher-"+version+".jar")) {
		t.Skipf("the seed's wrapper pins Gradle %s, and %s is another (seed again with that Gradle)", version, home)
	}
	packs := javaPacks(t)
	parallel(t, jvmSlots)
	e := newEnv(t)
	userHome := filepath.Join(e.user, ".gradle")
	e.vars = append(e.vars, "JK_PACKS="+packs, "JAVA_HOME="+jdkHome(), "GRADLE_USER_HOME="+userHome)
	copyTree(t, filepath.Join(seed, "modules-2"), filepath.Join(userHome, "caches", "modules-2"))
	// The wrapper's distribution, unpacked where the wrapper looks for it: wrapper/dists/<name>/
	// <the URL's MD5 in base 36>/, with the marker the wrapper leaves after unpacking.
	sum := md5.Sum([]byte(url))
	distDir := filepath.Join(userHome, "wrapper", "dists", dist, new(big.Int).SetBytes(sum[:]).Text(36))
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(distDir, "gradle-"+version)); err != nil {
		t.Skipf("the wrapper's distribution cannot be linked to %s: %v", home, err)
	}
	writeAll(t, filepath.Join(distDir, dist+".zip.ok"), "")
	// A daemon a failed cleanup leaves behind stops by itself.
	writeAll(t, filepath.Join(userHome, "gradle.properties"), "org.gradle.daemon.idletimeout=120000\n")
	t.Cleanup(func() {
		cmd := exec.Command(filepath.Join(home, "bin", exe("gradle")), "--stop")
		cmd.Env = append(slices.Clone(e.vars), "JAVA_HOME="+jdkHome())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Logf("gradle --stop: %v\n%s", err, out)
		}
	})
	return e, seed
}

// wrapperURL is the distributionUrl of a gradle-wrapper.properties, unescaped.
func wrapperURL(props string) (string, error) {
	b, err := os.ReadFile(props)
	if err != nil {
		return "", err
	}
	m := regexp.MustCompile(`(?m)^distributionUrl=(.+?)\s*$`).FindStringSubmatch(string(b))
	if m == nil {
		return "", fmt.Errorf("%s names no distributionUrl", props)
	}
	return strings.ReplaceAll(m[1], `\:`, ":"), nil
}

// gradleHome is a Gradle installation on this machine, or "".
func gradleHome() string {
	ok := func(h string) bool { return h != "" && fileExists(filepath.Join(h, "bin", exe("gradle"))) }
	for _, h := range []string{os.Getenv("JK_E2E_GRADLE_HOME"), os.Getenv("GRADLE_HOME")} {
		if ok(h) {
			return h
		}
	}
	if p, err := exec.LookPath("gradle"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if h := filepath.Dir(filepath.Dir(p)); ok(h) {
			return h
		}
	}
	if u, err := os.UserHomeDir(); err == nil {
		if h := filepath.Join(u, ".sdkman", "candidates", "gradle", "current"); ok(h) {
			if r, err := filepath.EvalSymlinks(h); err == nil {
				return r
			}
			return h
		}
	}
	return ""
}

// gradleFixture is a copy of the Gradle fixture with the seed's wrapper in it.
func gradleFixture(t *testing.T, seed string) string {
	t.Helper()
	dir := fixture(t, "gradlebuild")
	copyTree(t, filepath.Join(seed, "wrapper"), dir)
	if err := os.Chmod(filepath.Join(dir, "gradlew"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// replayedCases is casesIn, sorted, with " replayed" after a case whose result is an earlier run's.
func replayedCases(t *testing.T, out string) []string {
	t.Helper()
	var got []string
	for _, ev := range events(t, out) {
		if ev["type"] != "test-case" {
			continue
		}
		res := jobj(ev["result"])
		id := jobj(res["test"])
		var parts []string
		for _, c := range jlist(id["container"]) {
			parts = append(parts, fmt.Sprint(c))
		}
		line := strings.Join(append(parts, fmt.Sprint(id["case"]), fmt.Sprint(res["outcome"])), " ")
		if jnum(res["replayedFrom"]) > 0 {
			line += " replayed"
		}
		got = append(got, line)
	}
	slices.Sort(got)
	return got
}

// outputHas says whether a -O jsonl run's output records hold line.
func outputHas(t *testing.T, out, line string) bool {
	t.Helper()
	for _, ev := range events(t, out) {
		if ev["type"] == "output" && strings.TrimRight(fmt.Sprint(ev["line"]), "\r") == line {
			return true
		}
	}
	return false
}

// gradleProjectFiles is every file of dir outside Gradle's own directories (each project's build,
// the build's .gradle), relative.
func gradleProjectFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "build" || d.Name() == ".gradle") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// TestGradleBuild: build through the wrapper, the output contract in the three modes (each run
// doing Gradle's work, pinned by a golden, with the -O jsonl records of a fourth asserted field
// by field), a no-op that runs nothing, jk test after jk build the same pass, a deleted build
// directory, the tests' results in the journal's channels, selected tests, a failing test and a
// compile error each shown in Gradle's and the compiler's words, and nothing written into the
// project but Gradle's own directories.
func TestGradleBuild(t *testing.T) {
	e, seed := gradleEnv(t)
	dir := gradleFixture(t, seed)
	before := gradleProjectFiles(t, dir)
	results := e.out(dir, "jk-results.md")
	greeter := filepath.Join(dir, "core", "src", "main", "java", "com", "acme", "core", "Greeter.java")
	main := filepath.Join(dir, "app", "src", "main", "java", "com", "acme", "app", "Main.java")
	g := newGolden(t, e, "gradle-build", "DIR="+dir)
	g.extra = []string{"JK_FORGE_CLI=0"}

	// A person's three modes, each run doing Gradle's work (an edit before the second and third).
	for i, mode := range []outMode{modeANSI, modePlain, modeQuiet} {
		if i > 0 {
			appendTo(t, main, fmt.Sprintf("// edit %d\n", i))
		}
		if r := g.run(dir, []outMode{mode}, "build", "--offline"); r.code != 0 {
			t.Fatalf("jk build (%s): %s", mode.name, r)
		}
	}
	for _, jar := range []string{"core/build/libs/core.jar", "app/build/libs/app.jar"} {
		if !fileExists(filepath.Join(dir, filepath.FromSlash(jar))) {
			t.Errorf("the build left no %s", jar)
		}
	}
	// The third run's edit is a comment in app: Gradle compiles it to the same classes and keeps
	// both test tasks up to date, so its results are the kept reports', none run again, and the
	// report says so.
	details := e.jk(dir, "results", "-d")
	for _, task := range []string{":core:test", ":app:test"} {
		if !outputHas(t, details.stdout, "> Task "+task+" UP-TO-DATE") {
			t.Errorf("the third build's Gradle ran %s again:\n%s", task, details.stdout)
		}
	}
	md := read(t, results)
	for _, want := range []string{"3 passed (3 total, 3 passed earlier under the same inputs, not re-run)", "| core | 0 | 0 | 2 | 2 |", "| app | 0 | 0 | 1 | 1 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("jk-results.md lacks %s:\n%s", want, md)
		}
	}

	// The agents' channel: a one-module edit runs Gradle again; its records by field.
	appendTo(t, greeter, "// changed\n")
	r, recs := jsonlRecords(t, e, dir, 0, "build", "--offline")
	if st := stepStatuses(t, r.stdout); st[". gradle:build"] != "succeeded" {
		t.Errorf("the build after an edit to core did not run Gradle: %v", st)
	}
	started, finished := oneRecord(t, recs, "job-started"), oneRecord(t, recs, "job-finished")
	if started["verb"] != "build" || started["dir"] != dir {
		t.Errorf("job-started: %v", started)
	}
	if o := jobj(finished["outcome"]); o["status"] != "succeeded" || jnum(o["exitCode"]) != 0 || !strings.HasSuffix(fmt.Sprint(o["resultsPath"]), "jk-results.md") {
		t.Errorf("job-finished: %v", finished)
	}
	for _, m := range jlist(oneRecord(t, recs, "plan")["members"]) {
		if jobj(m)["member"] != "." || jobj(m)["name"] != "greeter" || fmt.Sprint(jobj(m)["packs"]) != "[gradle]" {
			t.Errorf("the plan's member: %v", m)
		}
		steps := jlist(jobj(m)["steps"])
		if len(steps) != 1 {
			t.Fatalf("the plan's steps: %v", steps)
		}
		if st := jobj(steps[0]); st["step"] != "gradle:build" || st["kind"] != "gradle:test" || st["stage"] != "test" || st["label"] != "gradle build" {
			t.Errorf("the plan's step: %v", st)
		}
	}
	var tool, gradleLog bool
	for _, rec := range recs {
		switch rec["type"] {
		case "diagnostic":
			d := jobj(rec["diagnostic"])
			if d["code"] == "gradle:tool" && d["severity"] == "info" && strings.Contains(fmt.Sprint(d["message"]), "greeter: gradle build with the Gradle wrapper ("+filepath.Join(dir, "gradlew")+") on jdk:") {
				tool = true
			}
		case "output":
			if strings.Contains(fmt.Sprint(rec["line"]), "BUILD SUCCESSFUL") {
				gradleLog = true
			}
		}
	}
	if !tool || !gradleLog {
		t.Errorf("-O jsonl lacks the tool's info diagnostic (%v) or Gradle's own log (%v):\n%s", tool, gradleLog, r.stdout)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(got, []string{"core com.acme.core.GreeterTest greetsByName passed",
		"core com.acme.core.GreeterTest greetsTheWorld passed", "app com.acme.app.MainTest printsTheGreeting passed"}) {
		t.Errorf("test cases %v", got)
	}

	// A no-op: nothing runs, the tests' results replay; jk test after jk build is the same pass.
	r = e.jk(dir, "build", "--offline", "-O", "jsonl")
	if r.code != 0 || stepStatuses(t, r.stdout)[". gradle:build"] != "cached" {
		t.Errorf("the no-op's gradle build step is not cached:\n%s", r)
	}
	if n := casesIn(t, r.stdout); len(n) != 3 {
		t.Errorf("the no-op replays %d test cases, want 3: %v", len(n), n)
	}
	if r := e.jk(dir, "test", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". gradle:build"] != "cached" {
		t.Errorf("jk test after jk build ran again:\n%s", r)
	}
	// A comment edit in core: Gradle compiles core to the same classes and keeps every test task
	// up to date, as it does alone; jk keeps the reports Gradle kept, so the run reports every
	// project's results, replayed from when Gradle wrote them, in every channel.
	appendTo(t, greeter, "// a comment\n")
	r = e.jk(dir, "test", "--offline", "-O", "jsonl")
	if r.code != 0 || stepStatuses(t, r.stdout)[". gradle:build"] != "succeeded" {
		t.Errorf("the test after a comment edit in core did not run Gradle:\n%s", r)
	}
	for _, task := range []string{":core:test", ":app:test"} {
		if !outputHas(t, r.stdout, "> Task "+task+" UP-TO-DATE") {
			t.Errorf("after a comment edit Gradle ran %s again:\n%s", task, r.stdout)
		}
	}
	if got := replayedCases(t, r.stdout); !slices.Equal(got, []string{"app com.acme.app.MainTest printsTheGreeting passed replayed",
		"core com.acme.core.GreeterTest greetsByName passed replayed", "core com.acme.core.GreeterTest greetsTheWorld passed replayed"}) {
		t.Errorf("after a comment edit the run reports %v", got)
	}
	if md := read(t, results); !strings.Contains(md, "**OK** · test") || !strings.Contains(md, "3 passed (3 total, 3 passed earlier under the same inputs, not re-run)") {
		t.Errorf("jk-results.md after a comment edit:\n%s", md)
	}
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("history", map[string]any{"limit": 1}); isErr || !strings.Contains(text, `"kind":"test"`) ||
		!strings.Contains(text, `"success":true`) || !strings.Contains(text, `"passed":3`) {
		t.Errorf("MCP history after a comment edit: %s", text)
	}
	// An edit to app alone: Gradle runs app's tests and keeps core's up to date; every project's
	// results are reported, core's replayed.
	write(t, main, strings.Replace(read(t, main), "    private Main() {}", "    private Main() {}\n    static int edits() { return 1; }", 1))
	r = e.jk(dir, "build", "--offline", "-O", "jsonl")
	if r.code != 0 || stepStatuses(t, r.stdout)[". gradle:build"] != "succeeded" {
		t.Errorf("the build after an edit to app did not run Gradle:\n%s", r)
	}
	if got := replayedCases(t, r.stdout); !slices.Equal(got, []string{"app com.acme.app.MainTest printsTheGreeting passed",
		"core com.acme.core.GreeterTest greetsByName passed replayed", "core com.acme.core.GreeterTest greetsTheWorld passed replayed"}) {
		t.Errorf("after an edit to app alone the run reports %v", got)
	}
	// A deleted build directory runs Gradle again (it is kept by digest).
	if err := os.RemoveAll(filepath.Join(dir, "app", "build")); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". gradle:build"] != "succeeded" {
		t.Errorf("the build after app/build was deleted did not run Gradle:\n%s", r)
	}
	if !fileExists(filepath.Join(dir, "app", "build", "libs", "app.jar")) {
		t.Errorf("the build after app/build was deleted left no jar")
	}

	// One selected test: Gradle runs it alone, in its project, and only it is reported.
	r = e.jk(dir, "test", "--offline", "-O", "jsonl", "-S", "com.acme.core.GreeterTest#greetsByName")
	if r.code != 0 {
		t.Fatalf("jk test -S: %s", r)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(got, []string{"core com.acme.core.GreeterTest greetsByName passed"}) {
		t.Errorf("jk test -S GreeterTest#greetsByName reported %v", got)
	}
	// A project directory: its tests alone.
	r = e.jk(dir, "test", "--offline", "-O", "jsonl", "-S", "app")
	if r.code != 0 {
		t.Fatalf("jk test -S app: %s", r)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(got, []string{"app com.acme.app.MainTest printsTheGreeting passed"}) {
		t.Errorf("jk test -S app reported %v", got)
	}

	// A failing test: jk's failure block with JUnit's message, located at the test's line.
	test := filepath.Join(dir, "core", "src", "test", "java", "com", "acme", "core", "GreeterTest.java")
	good := read(t, test)
	write(t, test, strings.Replace(good, `"Hello, Ada!"`, `"Hello, Bob!"`, 1))
	g.run(dir, []outMode{modePlain}, "test", "--offline")
	_, recs = jsonlRecords(t, e, dir, 4, "test", "--offline")
	failed := 0
	for _, c := range recordsOf(recs, "test-case") {
		res := jobj(c["result"])
		if res["outcome"] != "failed" {
			continue
		}
		failed++
		loc := jobj(res["location"])
		if jobj(res["test"])["case"] != "greetsByName" || !strings.Contains(fmt.Sprint(res["message"]), "expected: <Hello, Bob!> but was: <Hello, Ada!>") ||
			loc["file"] != filepath.Join("core", "src", "test", "java", "com", "acme", "core", "GreeterTest.java") || jnum(loc["line"]) != 10 {
			t.Errorf("the failed case: %v", res)
		}
	}
	if failed != 1 {
		t.Errorf("%d failed cases, want 1", failed)
	}
	// A compile error under the failing test: Gradle runs no test task, and the failing report the
	// last run left is never read as this run's, in any channel, nor left behind.
	broken := filepath.Join(dir, "core", "src", "main", "java", "com", "acme", "core", "Broken.java")
	writeAll(t, broken, "package com.acme.core;\n\nclass Broken { int x = ; }\n")
	r = e.jk(dir, "test", "--offline", "-O", "jsonl")
	if r.code == 0 {
		t.Fatalf("a test with a compile error passed: %s", r)
	}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "test-case" || ev["type"] == "test-container" {
			t.Errorf("a compile error reports an earlier run's result: %v", ev)
		}
	}
	if md := read(t, results); strings.Contains(md, "greetsByName") || strings.Contains(md, "Tests:") {
		t.Errorf("jk-results.md after a compile error names tests:\n%s", md)
	}
	if text, isErr := c.tool("diagnostics", map[string]any{}); isErr || !strings.Contains(text, "illegal start of expression") || strings.Contains(text, "greetsByName") {
		t.Errorf("MCP diagnostics after a compile error: %s", text)
	}
	if ms, _ := filepath.Glob(filepath.Join(dir, "core", "build", "test-results", "test", "TEST-*.xml")); len(ms) > 0 {
		t.Errorf("an earlier run's reports are left after a compile error: %v", ms)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	write(t, test, good)

	// A compile error, located where javac locates it, once, for a person and for agents.
	writeAll(t, broken, "package com.acme.core;\n\nclass Broken { int x = ; }\n")
	g.run(dir, humanModes, "build", "--offline")
	_, recs = jsonlRecords(t, e, dir, 1, "build", "--offline")
	errs := 0
	for _, rec := range recordsOf(recs, "diagnostic") {
		d := jobj(rec["diagnostic"])
		if d["severity"] != "error" {
			continue
		}
		errs++
		if loc := jobj(d["location"]); loc["file"] != filepath.Join("core", "src", "main", "java", "com", "acme", "core", "Broken.java") || jnum(loc["line"]) != 3 ||
			d["code"] != "gradle:compile" || !strings.Contains(fmt.Sprint(d["message"]), "illegal start of expression") {
			t.Errorf("the compile error: %v", d)
		}
	}
	if errs != 1 {
		t.Errorf("%d error diagnostics, want the compile error once", errs)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	g.check()

	if after := gradleProjectFiles(t, dir); !slices.Equal(before, after) {
		t.Errorf("jk wrote into the project outside Gradle's directories:\nbefore %v\nafter  %v", before, after)
	}
}

// TestGradleRefusals: what jk refuses to start on a Gradle build, each in a person's two modes
// with its remedy whole (a golden) and as one error record in -O jsonl: a build that could publish
// a build scan, an Android build, and build files of Gradle and Maven side by side with both
// wrappers or neither; and the wrapper rule's other side, a Maven wrapper beside both tools' files
// choosing Maven. No Gradle runs.
func TestGradleRefusals(t *testing.T) {
	packs := javaPacks(t)
	parallel(t, jvmSlots)
	e := newEnv(t)
	e.vars = append(e.vars, "JK_PACKS="+packs, "JAVA_HOME="+jdkHome())
	root := t.TempDir()
	tree := func(name string, files map[string]string) string {
		d := filepath.Join(root, name)
		copyTree(t, filepath.Join("testdata", "gradlebuild"), d)
		for rel, text := range files {
			writeAll(t, filepath.Join(d, filepath.FromSlash(rel)), text)
		}
		return d
	}
	settings := read(t, filepath.Join("testdata", "gradlebuild", "settings.gradle"))
	scan := tree("scan", map[string]string{"settings.gradle": "plugins {\n    id 'com.gradle.develocity' version '4.0.2'\n}\n" + settings})
	android := tree("android", map[string]string{"app/build.gradle": "plugins {\n    id 'com.android.application'\n}\n"})
	pom := "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>both</artifactId><version>1</version></project>\n"
	neither := tree("neither", map[string]string{"pom.xml": pom})
	both := tree("both", map[string]string{"pom.xml": pom, "gradlew": "", "mvnw": ""})
	g := newGolden(t, e, "gradle-refusals", "ROOT="+root)
	g.extra = []string{"JK_FORGE_CLI=0"}
	for _, c := range []struct {
		dir  string
		want []string
	}{
		{scan, []string{"settings.gradle applies com.gradle.develocity, which can publish a build scan of this build to a server", "Set JK_GRADLE_BUILD_SCAN=1 to let the build publish as it is configured, or build with Gradle itself"}},
		{android, []string{"an Android build (app/build.gradle applies com.android.application) is refused", "build it with Gradle or Android Studio"}},
		{neither, []string{"no wrapper of any", "pom.xml (maven)", "settings.gradle (gradle)", `add a jk.toml with pack = "gradle" (or "maven") to choose the one that builds it, or add that tool's wrapper`}},
		{both, []string{"each with its wrapper", "pom.xml (maven)", "settings.gradle (gradle)", "wrappers gradlew, mvnw", `add a jk.toml with pack = "gradle" (or "maven") to choose the one that builds it`}},
	} {
		r := g.run(c.dir, humanModes, "build", "--offline")
		if r.code == 0 {
			t.Errorf("jk build in %s passed: %s", filepath.Base(c.dir), r)
		}
		_, recs := jsonlRecords(t, e, c.dir, r.code, "build", "--offline")
		var msgs []string
		for _, rec := range recs {
			if rec["type"] == "error" || (rec["type"] == "diagnostic" && jobj(rec["diagnostic"])["severity"] == "error") {
				msgs = append(msgs, fmt.Sprint(rec["message"], jobj(rec["diagnostic"])["message"]))
			}
		}
		all := strings.Join(msgs, "\n")
		for _, w := range c.want {
			if !strings.Contains(all, w) {
				t.Errorf("%s: -O jsonl's error lacks %q:\n%s", filepath.Base(c.dir), w, all)
			}
		}
	}
	g.check()

	// With the Maven wrapper alone beside both tools' files, the Maven pack takes the build.
	mvn := tree("mvnw", map[string]string{"pom.xml": pom, "mvnw": "#!/bin/sh\nexit 3\n"})
	_ = os.Chmod(filepath.Join(mvn, "mvnw"), 0o755)
	r := e.jk(mvn, "build", "--offline", "-O", "jsonl")
	planned := ""
	for _, rec := range events(t, r.stdout) {
		if rec["type"] == "plan" {
			for _, m := range jlist(rec["members"]) {
				planned = fmt.Sprint(jobj(m)["packs"])
			}
		}
	}
	if planned != "[maven]" {
		t.Errorf("with mvnw alone the member's packs are %q, want [maven]:\n%s", planned, r)
	}
}
