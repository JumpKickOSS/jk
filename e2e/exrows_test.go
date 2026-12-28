package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The rows jk-examples' scenarios needed past the cutover (JK-N2DEW, JK-E3648, JK-TMS3R): build
// variants, a module's build-logic scripts and the lint checks, each through the real binaries.

// TestJavaVariants: [java.variants] with a mandatory dimension, as packaging/variants has it. A
// build without a selection fails naming the dimension; each value builds its own sources and
// dependencies from one lock (the union of the values'), and `jk run --variant` runs that one.
func TestJavaVariants(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "vcli"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[java.application]
main = "demo.Main"

[java.variants.flavor.demo]
extra-src = ["src-demo"]

[java.variants.flavor.prod]
extra-src = ["src-prod"]

[java.variants.flavor.prod.dependencies]
commons-lang3 = "3.21.0"
`)
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Main.java"), "package demo;\n\npublic final class Main {\n    public static void main(String[] args) {\n        System.out.println(\"flavor: \" + Backend.name());\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src-demo/demo/Backend.java"), "package demo;\n\nfinal class Backend {\n    static String name() {\n        return \"demo\";\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src-prod/demo/Backend.java"), "package demo;\n\nfinal class Backend {\n    static String name() {\n        return org.apache.commons.lang3.StringUtils.capitalize(\"prod\");\n    }\n}\n")

	r := firstJavaBuild(t, e, dir, "build", "-S")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "flavor") {
		t.Fatalf("a build without a selection of a dimension with no default: want a failure naming it, got %s", r)
	}
	for _, c := range []struct{ variant, says string }{{"flavor=demo", "flavor: demo"}, {"prod", "flavor: Prod"}} {
		if r := e.jk(dir, "build", "-S", "--variant", c.variant); r.code != 0 {
			t.Fatalf("jk build --variant %s: %s", c.variant, r)
		}
		r := e.jk(dir, "run", "--variant", c.variant)
		if r.code != 0 || !strings.Contains(r.stdout, c.says) {
			t.Errorf("jk run --variant %s: want %q, got %s", c.variant, c.says, r)
		}
	}
	// One lock holds both values' rows: the prod value's dependency is in it.
	if lock := read(t, filepath.Join(dir, "jk-lock.toml")); !strings.Contains(lock, "commons-lang3") {
		t.Errorf("the lock does not hold the prod value's dependency:\n%s", lock)
	}
}

// TestJavaVariantsInWorkspace: a member's variant dependencies reach the members that depend on
// it. lib's prod value brings commons-lang3, which its prod sources call; app depends on lib, so
// app's run (and compile) under --variant prod has commons-lang3 on its classpath, and under demo
// does not need it.
func TestJavaVariantsInWorkspace(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"duo\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n")
	writeAll(t, filepath.Join(dir, "lib/jk.toml"), `name = "lib"

[java.variants.flavor.demo]
extra-src = ["src-demo"]

[java.variants.flavor.prod]
extra-src = ["src-prod"]

[java.variants.flavor.prod.dependencies]
commons-lang3 = "3.21.0"
`)
	writeAll(t, filepath.Join(dir, "lib/src/main/java/lib/Api.java"), "package lib;\n\npublic final class Api {\n    public static String name() {\n        return Backend.name();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src-demo/lib/Backend.java"), "package lib;\n\nfinal class Backend {\n    static String name() {\n        return \"demo\";\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src-prod/lib/Backend.java"), "package lib;\n\nfinal class Backend {\n    static String name() {\n        return org.apache.commons.lang3.StringUtils.capitalize(\"prod\");\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "app/jk.toml"), "name = \"app\"\n\n[java.dependencies]\nlib.workspace = true\n\n[java.application]\nmain = \"app.Main\"\n")
	writeAll(t, filepath.Join(dir, "app/src/main/java/app/Main.java"), "package app;\n\npublic final class Main {\n    public static void main(String[] args) {\n        System.out.println(\"flavor: \" + lib.Api.name());\n    }\n}\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S", "--variant", "flavor=prod"); r.code != 0 {
		t.Fatalf("jk build --variant flavor=prod: %s", r)
	}
	for _, c := range []struct{ variant, says string }{{"flavor=prod", "flavor: Prod"}, {"demo", "flavor: demo"}} {
		r := e.jk(dir, "run", "-m", "app", "--variant", c.variant)
		if r.code != 0 || !strings.Contains(r.stdout, c.says) {
			t.Errorf("jk run -m app --variant %s: want %q, got %s", c.variant, c.says, r)
		}
	}
}

// buildLogicFetched skips t when a build failed because a script's runtime (Groovy's jars, the
// Kotlin scripting host) could not be fetched offline.
func buildLogicFetched(t *testing.T, r result) {
	t.Helper()
	if r.code != 0 && os.Getenv("JK_E2E_NETWORK") != "1" && (strings.Contains(r.stdout+r.stderr, "could not be fetched") || strings.Contains(r.stdout+r.stderr, "jk is offline and did not ask")) {
		t.Skipf("the build-logic runtime is not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
}

// TestJavaBuildLogic: a module's build-logic scripts, in one env: their stems run
// (buildLogicModule) and a plan follows the scripts (buildLogicModuleReplan).
func TestJavaBuildLogic(t *testing.T) {
	e := javaEnv(t)
	buildLogicModule(t, e)
	buildLogicModuleReplan(t, e) // last: it stops jkd
}

// TestJavaBuildLogicKotlin: a Kotlin script's stem runs, and a plan follows the script. It needs the Kotlin distribution, which
// no seed holds: skipped offline.
func TestJavaBuildLogicKotlin(t *testing.T) {
	e := javaEnv(t)
	buildLogicKts(t, e)
	buildLogicKtsReplan(t, e)
}

// TestJavaBuildLogicRoot: a workspace root's build-logic scripts, in one env: its stems run
// (buildLogicRoot) and a plan follows the scripts (buildLogicRootReplan).
func TestJavaBuildLogicRoot(t *testing.T) {
	e := javaEnv(t)
	buildLogicRoot(t, e)
	buildLogicRootReplan(t, e) // last: it stops jkd
}

// buildLogicModule: a module's .jk/scripts stems run as jk's engine runs them. A
// before-compile Groovy script generates a source the compile reads, an after-resources one a
// resource on the classpath (build-logic/line-count's), and the program reads both. The scripts
// are cached as actions: a no-op build runs neither, and a source edit runs the scripts again
// (they are keyed on what they could read).
func buildLogicModule(t *testing.T, e *env) {
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"logic\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \"demo.App\"\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/App.java"), `package demo;

public final class App {
    public static void main(String[] args) throws Exception {
        try (var in = App.class.getResourceAsStream("/line-count.txt")) {
            System.out.println(Generated.GREETING + " lines=" + new String(in.readAllBytes()).strip());
        }
    }
}
`)
	writeAll(t, filepath.Join(dir, ".jk/scripts/before-compile.groovy"), `def pkg = outDir.resolve('demo').toFile()
pkg.mkdirs()
new File(pkg, 'Generated.java').text = 'package demo;\nfinal class Generated {\n    static final String GREETING = "generated";\n}\n'
`)
	writeAll(t, filepath.Join(dir, ".jk/scripts/after-resources.groovy"), `import groovy.io.FileType
long total = 0
projectDir.resolve('src').toFile().eachFileRecurse(FileType.FILES) { f -> if (f.name.endsWith('.java')) f.eachLine { total++ } }
outDir.resolve('line-count.txt').toFile().text = "$total\n"
println "counted $total lines"
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	buildLogicFetched(t, r)
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if strings.Contains(r.stdout, "built without build logic") {
		t.Errorf("the module's scripts are still said not to run:\n%s", r.stdout)
	}
	st := stepStatuses(t, r.stdout)
	for _, s := range []string{". logic:java:logic:before-compile", ". logic:java:logic:after-resources"} {
		if st[s] != "succeeded" {
			t.Errorf("%s: %q, want succeeded (%v)", s, st[s], st)
		}
	}
	r = e.jk(dir, "run")
	if r.code != 0 || !strings.Contains(r.stdout, "generated lines=9") {
		t.Fatalf("jk run: want the generated constant and the counted lines, got %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("no-op build: %s", r)
	}
	for k, v := range stepStatuses(t, r.stdout) {
		if v == "succeeded" || v == "failed" {
			t.Errorf("a no-op build ran %s (%s)", k, v)
		}
	}
	app := filepath.Join(dir, "src/main/java/demo/App.java")
	write(t, app, read(t, app)+"// one more line\n")
	r = e.jk(dir, "-O", "jsonl", "build")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". logic:java:logic:after-resources"] != "succeeded" {
		t.Fatalf("a source edit: want the after-resources script run again, got %v\n%s", st, r)
	}
	if r := e.jk(dir, "run"); !strings.Contains(r.stdout, "generated lines=10") {
		t.Errorf("jk run after the edit: %s", r)
	}
	// A failing script fails the build, naming the script and the script's own line.
	writeAll(t, filepath.Join(dir, ".jk/scripts/after-resources.groovy"), "throw new IllegalStateException('no count today')\n")
	r = e.jk(dir, "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "after-resources.groovy") || !strings.Contains(r.stdout+r.stderr, "no count today") {
		t.Errorf("a failing script: want a failure naming it and its message, got %s", r)
	}
}

// buildLogicRoot: a workspace root's stems run as jk's engine runs them (JK-XZR95).
// after-build runs once per build, after every member, with projectDir the root, and is cached
// like any script; guard runs under jk test -g only; a root stem in a member is refused.
func buildLogicRoot(t *testing.T, e *env) {
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n")
	for _, m := range []string{"lib", "app"} {
		writeAll(t, filepath.Join(dir, m, "jk.toml"), "name = \""+m+"\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
		writeAll(t, filepath.Join(dir, m, "src/main/java/"+m+"/A.java"), "package "+m+";\n\npublic final class A {}\n")
	}
	writeAll(t, filepath.Join(dir, "app/jk.toml"), "name = \"app\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nlib = { workspace = true }\n")
	writeAll(t, filepath.Join(dir, ".jk/scripts/after-build.groovy"), `println "after-build at ${projectDir.fileName}: lib ${projectDir.resolve('lib/jk.toml').toFile().exists()}"
`)
	writeAll(t, filepath.Join(dir, ".jk/scripts/guard.groovy"), "println 'guard stem ran'\n")
	step := "app java:logic:root:"
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	buildLogicFetched(t, r)
	st := stepStatuses(t, r.stdout)
	if r.code != 0 || st[step+"after-build"] != "succeeded" || !strings.Contains(r.stdout, "after-build at "+filepath.Base(dir)+": lib true") {
		t.Fatalf("jk build: want the root's after-build run (%v)\n%s", st, r)
	}
	if _, ran := st[step+"guard"]; ran || strings.Contains(r.stdout, "guard stem ran") {
		t.Errorf("jk build ran the guard stem: %v", st)
	}
	if strings.Contains(r.stdout, "built without build logic") {
		t.Errorf("the root's scripts are still said not to run:\n%s", r.stdout)
	}
	if r = e.jk(dir, "-O", "jsonl", "build"); r.code != 0 || stepStatuses(t, r.stdout)[step+"after-build"] == "succeeded" {
		t.Errorf("a no-op build ran after-build again: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-g")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[step+"guard"] != "succeeded" || !strings.Contains(r.stdout, "guard stem ran") {
		t.Fatalf("jk test -g: want the guard stem run (%v)\n%s", st, r)
	}
	// A new script alone replans (JK-BXJW1): a root stem in a member is refused at once.
	writeAll(t, filepath.Join(dir, "lib/.jk/scripts/after-build.groovy"), "println 'no'\n")
	if r = e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is not a valid stem for a module") {
		t.Errorf("a root stem in a member: want it refused, got %s", r)
	}
}

// buildLogicKts: a Kotlin script stem (.jk/scripts/before-compile.kts) runs as jk's
// engine runs it, in jk's shared Kotlin script host, with the bindings projectDir and outDir: the
// source it writes is compiled and the program prints it.
func buildLogicKts(t *testing.T, e *env) {
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"logickts\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \"demo.App\"\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/App.java"), "package demo;\n\npublic final class App {\n    public static void main(String[] args) {\n        System.out.println(Generated.GREETING);\n    }\n}\n")
	writeAll(t, filepath.Join(dir, ".jk/scripts/before-compile.kts"), `val pkg = outDir.resolve("demo").toFile()
pkg.mkdirs()
java.io.File(pkg, "Generated.java").writeText("package demo;\nfinal class Generated {\n    static final String GREETING = \"from kts in " + projectDir.fileName + "\";\n}\n")
println("generated")
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	buildLogicFetched(t, r)
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". logickts:java:logic:before-compile"] != "succeeded" {
		t.Errorf("the .kts script: %v", st)
	}
	if r := e.jk(dir, "run"); r.code != 0 || !strings.Contains(r.stdout, "from kts in "+filepath.Base(dir)) {
		t.Fatalf("jk run: want the source the .kts script generated, got %s", r)
	}
}

// TestJavaLintBesideTests: jk test plans no lint step; jk test -g, which runs the guard lanes after
// the tests, runs them, and its check steps hold one lock, so their tools run one at a time beside
// the test JVMs, off the job's critical path: commons-io's test after a body edit held its three
// lint JVMs (1.1-1.3 GiB) beside the test JVMs and the host, 1,878 MiB against Maven's 1,438
// (e2e/BENCH.md, "Branch `test-heap`").
func TestJavaLintBesideTests(t *testing.T) {
	e := pluginEnv(t, "lint", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"linted\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+
		"[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n\n[java.lint]\ncheckstyle = \"checkstyle.xml\"\npmd = [\"category/java/bestpractices.xml\"]\n")
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), `<?xml version="1.0"?>
<!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN" "https://checkstyle.org/dtds/configuration_1_3.dtd">
<module name="Checker">
  <property name="severity" value="warning"/>
  <module name="TreeWalker">
    <module name="ConstantName"/>
  </module>
</module>
`)
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Lib.java"), "package demo;\n\npublic final class Lib {\n    public static int one() {\n        return 1;\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/demo/LibTest.java"), "package demo;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\n"+
		"class LibTest {\n    @Test\n    void one() throws Exception {\n        Thread.sleep(3000);\n        assertEquals(1, Lib.one());\n    }\n}\n")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	for step := range stepStatuses(t, r.stdout) {
		if strings.Contains(step, ":java:plugin:lint-") {
			t.Errorf("jk test planned %s: lint runs under jk guard and jk test -g", step)
		}
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-g")
	if r.code != 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("Checkstyle or PMD is not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("jk test -g: %s", r)
	}
	// Each lint step's window, from its step-started to its step-finished event.
	type window struct{ from, to float64 }
	win := map[string]*window{}
	for _, ev := range events(t, r.stdout) {
		step, _ := ev["step"].(string)
		ts, _ := ev["ts"].(float64)
		if !strings.Contains(step, ":java:plugin:lint-") {
			continue
		}
		w := win[step]
		if w == nil {
			w = &window{}
			win[step] = w
		}
		switch ev["type"] {
		case "step-started":
			w.from = ts
		case "step-finished":
			if ev["status"] != "succeeded" {
				t.Fatalf("%s %v: %s", step, ev["status"], r)
			}
			w.to = ts
		}
	}
	cs, pmd := win["linted:java:plugin:lint-checkstyle"], win["linted:java:plugin:lint-pmd"]
	if cs == nil || pmd == nil || cs.from == 0 || cs.to == 0 || pmd.from == 0 || pmd.to == 0 {
		t.Fatalf("want both lint steps run by jk test -g, got %v\n%s", win, r)
	}
	if cs.from < pmd.to && pmd.from < cs.to {
		t.Errorf("the lint tools ran at once beside the tests: checkstyle %.0f-%.0f, pmd %.0f-%.0f", cs.from, cs.to, pmd.from, pmd.to)
	}
}

// TestJavaLint: [java.lint] runs Checkstyle as a check after the compile (jk's lint plugin through
// the bridge) under jk guard, not jk build. A finding below fail-on is a warning at its file and
// line, replayed from the cache on the next guard; one at fail-on fails jk guard and not jk build.
// run-on = "build" puts the step back in the build, under the same key (a cache hit). Checkstyle is
// fetched as the lock pins it, so offline this needs Checkstyle's closure in the local stores.
func TestJavaLint(t *testing.T) {
	e := pluginEnv(t, "lint", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"linted\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.lint]\ncheckstyle = \"checkstyle.xml\"\n")
	rules := func(severity string) string {
		return `<?xml version="1.0"?>
<!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN" "https://checkstyle.org/dtds/configuration_1_3.dtd">
<module name="Checker">
  <property name="severity" value="` + severity + `"/>
  <module name="TreeWalker">
    <module name="ConstantName"/>
  </module>
</module>
`
	}
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), rules("warning"))
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Lib.java"), "package demo;\n\npublic final class Lib {\n    public static final int notAConstantName = 1;\n}\n")
	const lint = ". linted:java:plugin:lint-checkstyle"
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[lint] != "" {
		t.Fatalf("jk build: want it green with no lint step (%v)\n%s", st, r)
	}
	procs := watchCmdlines([]string{filepath.Dir(e.home)})
	r = e.jk(dir, "-O", "jsonl", "guard")
	seen := procs()
	if r.code != 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("Checkstyle is not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("a warning below fail-on fails jk guard: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[lint] != "succeeded" {
		t.Fatalf("jk guard did not run the lint step: %v\n%s", st, r)
	}
	// One process per lint step, Checkstyle's: the lint plugin runs in the pack host, not in a
	// worker JVM of its own beside the tool (three of them held 166 MiB on commons-io).
	if slices.ContainsFunc(seen, func(c string) bool { return strings.Contains(c, "com.puppycrawl.tools.checkstyle.Main") }) {
		for _, c := range seen {
			if strings.Contains(c, "cc.jumpkick.plugin.process.PluginMain") {
				t.Errorf("a plugin worker JVM ran beside Checkstyle: %.300s", c)
			}
		}
	} else if runtime.GOOS == "linux" {
		t.Errorf("Checkstyle's JVM was never seen running (processes: %d)", len(seen))
	}
	// What the lint step's processes held is remembered for its lease, as a test run's JVMs are.
	if mem, _ := filepath.Glob(filepath.Join(e.home, "journal", "workspaces", "*", "memory.json")); len(mem) == 1 {
		b, _ := os.ReadFile(mem[0])
		var keys map[string][]struct {
			Peak int64 `json:"peak"`
		}
		_ = json.Unmarshal(b, &keys)
		found := false
		for k, samples := range keys {
			found = found || (strings.Contains(k, "/children/") && strings.Contains(k, "lint-checkstyle") && len(samples) > 0 && samples[0].Peak > 0)
		}
		if !found {
			t.Errorf("no remembered peak for the lint step's processes in %s:\n%.2000s", mem[0], b)
		}
	} else {
		t.Errorf("want one memory.json under %s, got %v", e.home, mem)
	}
	warned := func(out string) bool {
		for _, ev := range events(t, out) {
			if ev["type"] != "diagnostic" {
				continue
			}
			if d, _ := ev["diagnostic"].(map[string]any); d != nil && strings.Contains(fmt.Sprint(d["message"]), "notAConstantName") {
				loc, _ := d["location"].(map[string]any)
				return d["severity"] == "warning" && loc != nil && strings.HasSuffix(fmt.Sprint(loc["file"]), "Lib.java") && fmt.Sprint(loc["line"]) == "4"
			}
		}
		return false
	}
	if !warned(r.stdout) {
		t.Errorf("no warning at Lib.java:4 for the constant's name:\n%s", r.stdout)
	}
	r = e.jk(dir, "-O", "jsonl", "guard")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[lint] != "cached" {
		t.Errorf("a second identical jk guard: want the lint step replayed, got %v", st)
	}
	if !warned(r.stdout) {
		t.Errorf("the cached lint step did not replay its warning:\n%s", r.stdout)
	}
	// run-on = "build": the step is back in the build, and the table without the key keys it.
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	writeAll(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "[java.lint]\n", "[java.lint]\nrun-on = \"build\"\n", 1))
	r = e.jk(dir, "-O", "jsonl", "build", "-S")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[lint] != "cached" || !warned(r.stdout) {
		t.Errorf("run-on = \"build\": want jk build to replay the guard's lint step, got %v\n%s", st, r)
	}
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), rules("error"))
	r = e.jk(dir, "build", "-S")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "notAConstantName") {
		t.Errorf("run-on = \"build\", an error-severity finding: want a failed build naming it, got %s", r)
	}
	// Without the key, the same finding fails jk guard and not jk build.
	writeAll(t, filepath.Join(dir, "jk.toml"), manifest)
	if r = e.jk(dir, "build", "-S"); r.code != 0 {
		t.Errorf("an error-severity finding failed jk build without run-on: %s", r)
	}
	r = e.jk(dir, "guard")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "notAConstantName") {
		t.Errorf("an error-severity finding: want a failed jk guard naming it, got %s", r)
	}
}

// watchCmdlines samples, every 100 ms until the returned func is called, the command lines of the
// processes whose environment or command line names one of markers (Linux; none elsewhere), and
// that func returns every distinct one seen.
func watchCmdlines(markers []string) func() []string {
	var mu sync.Mutex
	seen := map[string]bool{}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			for _, pid := range markedPIDs(markers) {
				if c := procCmdline(pid); c != "" {
					mu.Lock()
					seen[c] = true
					mu.Unlock()
				}
			}
			select {
			case <-stop:
				return
			case <-tk.C:
			}
		}
	}()
	return func() []string {
		close(stop)
		<-done
		mu.Lock()
		defer mu.Unlock()
		out := make([]string, 0, len(seen))
		for c := range seen {
			out = append(out, c)
		}
		slices.Sort(out)
		return out
	}
}
