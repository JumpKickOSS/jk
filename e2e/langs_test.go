package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// The JVM languages beside Java (Kotlin, Scala, Groovy) through the real jk and jkd: a member with
// their sources either builds and runs its tests, or fails naming what is not built. It never exits
// 0 with no test run (the false green the templates showed after wave B).

// langEnv is javaEnv with private stores holding copies of the whole real Maven repository and the
// store's central records (reflinked where the file system can, never linked): the compilers'
// closures are hundreds of packages, which the fixture seed does not list. Offline unless
// JK_E2E_NETWORK=1.
//
// without names Maven directories (com/facebook/ktfmt) the private copies lack, whatever this
// machine's stores hold.
func langEnv(t *testing.T, without ...string) *env {
	t.Helper()
	return javaEnvWith(t, func(dir string) javatest.Stores {
		s := javatest.Seed(t, dir, nil)
		real := javatest.RealPaths()
		for _, c := range [][2]string{{real.M2, s.M2}, {filepath.Join(real.Store, "repos", "central"), filepath.Join(s.Store, "repos", "central")}} {
			if _, err := os.Stat(c[0]); err != nil {
				continue
			}
			if err := os.MkdirAll(c[1], 0o755); err != nil {
				t.Fatal(err)
			}
			seedTree(t, c[0], c[1])
			for _, d := range without {
				if err := os.RemoveAll(filepath.Join(c[1], filepath.FromSlash(d))); err != nil {
					t.Fatal(err)
				}
			}
		}
		return s
	})
}

// seedTree copies the tree from into to (made), reflinked where the file system can: GNU cp on
// Linux, BSD cp's clones on macOS, and Go's copy elsewhere (Windows: Git's GNU tools may be first on
// PATH there, or none at all).
func seedTree(t *testing.T, from, to string) {
	t.Helper()
	switch runtime.GOOS {
	case "linux":
		if out, err := exec.Command("cp", "-a", "--reflink=auto", from+"/.", to+"/").CombinedOutput(); err != nil {
			t.Fatalf("seeding %s: %v %s", to, err, out)
		}
	case "darwin":
		if out, err := exec.Command("cp", "-c", "-R", from+"/.", to+"/").CombinedOutput(); err != nil {
			t.Fatalf("seeding %s: %v %s", to, err, out)
		}
	default:
		copyTree(t, from, to)
	}
}

// errorsOf are the messages of a run's error diagnostics.
func errorsOf(t *testing.T, stdout string) []string {
	t.Helper()
	var out []string
	for _, ev := range events(t, stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		if d["severity"] == "error" {
			out = append(out, fmt.Sprint(d["message"]))
		}
	}
	return out
}

// TestJavaOtherLanguagesNeverFalseGreen: jk test on a Kotlin, a Scala and a Groovy member, each
// with a main source and a test. Each run must pass with its test case run, or exit non-zero with
// an error naming the language as not built.
func TestJavaOtherLanguagesNeverFalseGreen(t *testing.T) {
	e := langEnv(t)
	for _, c := range []struct{ fixture, language string }{
		{"langkotlin", "Kotlin"},
		{"langscala", "Scala"},
		{"langgroovy", "Groovy"},
	} {
		t.Run(c.language, func(t *testing.T) {
			e := e.sub(t)
			dir := fixture(t, c.fixture)
			r := e.jk(dir, "-O", "jsonl", "test")
			n := passedCases(t, r.stdout)
			errs := errorsOf(t, r.stdout)
			switch {
			case r.code == 0 && n > 0:
				t.Logf("%s: pass, %d cases, %v", c.language, n, r.wall)
			case r.code == 0:
				t.Errorf("%s: exit 0 with no test run (a false green):\n%s", c.language, tail(r.stdout, 30))
			default:
				named := false
				for _, m := range errs {
					named = named || strings.Contains(m, "not built: "+c.language)
				}
				if !named {
					t.Errorf("%s: exit %d without an error naming %s as not built: %q\n%s", c.language, r.code, c.language, errs, tail(r.stdout+r.stderr, 30))
				} else {
					t.Logf("%s: refused (exit %d): %q", c.language, r.code, errs)
				}
			}
		})
	}
}

// labelsOf are the step labels of a run.
func labelsOf(t *testing.T, stdout string) []string {
	t.Helper()
	var out []string
	for _, ev := range events(t, stdout) {
		if ev["type"] == "step-label" {
			out = append(out, fmt.Sprint(ev["text"]))
		}
	}
	return out
}

// TestJavaFixturesInOtherLanguages: test fixtures in Kotlin, Groovy and Scala are compiled with the
// Java beside them, and read by the module's own tests and by a consumer's (fixtures = true).
func TestJavaFixturesInOtherLanguages(t *testing.T) {
	e := langEnv(t)
	for _, l := range []struct{ name, pin, file, runtime, class string }{
		{"Kotlin", `kotlin = "2.4.21"`, "kotlin/lib/Fix.kt", "", "package lib\n\nclass Fix {\n    fun n(): Int = Lib.N + Base.ONE\n}\n"},
		// A Java consumer of a Groovy class names Groovy itself: every such class is a GroovyObject.
		{"Groovy", `groovy = "6.0.0"`, "groovy/lib/Fix.groovy", "groovy = { group = \"org.apache.groovy\", version = \"6.0.0\" }\n", "package lib\n\nclass Fix {\n    int n() { Lib.N + Base.ONE }\n}\n"},
		{"Scala", `scala = "3.10.1"`, "scala/lib/Fix.scala", "", "package lib\n\nclass Fix {\n  def n(): Int = Lib.N + Base.ONE\n}\n"},
	} {
		t.Run(l.name, func(t *testing.T) {
			if l.name == "Scala" {
				needsCentral(t, "Scala 3.10.1's resolve lists scala3-interfaces' versions, a listing none of this machine's stores holds")
			}
			e := e.sub(t)
			manifest := func(name, pin, dependencies, fixtures string) string {
				return "name = \"" + name + "\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n" + pin + "\n" + dependencies + "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n" + fixtures
			}
			test := func(member, equal string) string {
				return "package " + member + ";\n\nimport static org.junit.jupiter.api.Assertions.*;\n\nimport org.junit.jupiter.api.Test;\n\nclass UseTest {\n    @Test\n    void reads() {\n        assertEquals(" + equal + ");\n    }\n}\n"
			}
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{
				"jk.toml":                             "name = \"ws\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n",
				"lib/jk.toml":                         manifest("lib", l.pin+"\n", "", ""),
				"lib/src/main/java/lib/Lib.java":      "package lib;\n\npublic class Lib {\n    public static final int N = 7;\n}\n",
				"lib/src/fixtures/java/lib/Base.java": "package lib;\n\npublic class Base {\n    public static final int ONE = 1;\n}\n",
				"lib/src/fixtures/" + l.file:          l.class,
				"lib/src/test/java/lib/UseTest.java":  test("lib", "8, new Fix().n()"),
				"app/jk.toml":                         manifest("app", "", "[java.dependencies]\nlib.workspace = true\n"+l.runtime+"\n", "lib-fixtures = { workspace = true, name = \"lib\", fixtures = true }\n"),
				"app/src/main/java/app/App.java":      "package app;\n\npublic class App {}\n",
				"app/src/test/java/app/UseTest.java":  test("app", "8, new lib.Fix().n()"),
			})
			r := e.jk(dir, "-O", "jsonl", "test")
			if n := passedCases(t, r.stdout); r.code != 0 || n != 2 {
				t.Fatalf("jk test: exit %d, %d cases passed, want 2: %q\n%s", r.code, n, errorsOf(t, r.stdout), tail(r.stdout+r.stderr, 30))
			}
		})
	}
}

// TestJavaKotlinMixed: a member whose Kotlin calls its Java and whose Java calls its Kotlin, with
// Kotlin and Java tests (one reads an internal function: the test compile is the main compile's
// friend). jk test passes all three cases; a second build is a no-op; a body edit to one Kotlin
// file compiles that file alone (Kotlin's incremental compile in the action's state); a Kotlin
// compile error exits 1 located at its line; a failing Kotlin test exits 4; jk run starts MainKt.
func TestJavaKotlinMixed(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langmixed")
	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", tail(r.stdout+r.stderr, 40))
	}
	if n := passedCases(t, r.stdout); n != 3 {
		t.Errorf("jk test passed %d cases, want 3:\n%s", n, tail(r.stdout, 30))
	}
	t.Logf("first test %v", r.wall)

	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	if o := outcomeOf(t, r.stdout); o["noop"] == nil {
		t.Errorf("second build: outcome %v, want a no-op (%v)", o, stepStatuses(t, r.stdout))
	}
	t.Logf("no-op %v", r.wall)

	shapes := filepath.Join(dir, "src/main/kotlin/com/example/Shapes.kt")
	orig, _ := os.ReadFile(shapes)
	write(t, shapes, strings.Replace(string(orig), "Math.PI * c.r * c.r", "Math.PI * (c.r * c.r)", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("body edit: %s", tail(r.stdout, 30))
	}
	st := stepStatuses(t, r.stdout)
	if st[". mixed:java:compile-kotlin"] != "succeeded" {
		t.Errorf("body edit: compile-kotlin is %q (%v)", st[". mixed:java:compile-kotlin"], st)
	}
	incremental := false
	for _, l := range labelsOf(t, r.stdout) {
		incremental = incremental || strings.Contains(l, "compiled 1 of 3 files (incremental)")
	}
	if !incremental {
		t.Errorf("body edit did not compile one Kotlin file incrementally: %q", labelsOf(t, r.stdout))
	}
	t.Logf("body edit %v", r.wall)

	write(t, shapes, strings.Replace(string(orig), "JavaUtil.round2(", "JavaUtil.round3(", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 1 {
		t.Fatalf("Kotlin compile error: want exit 1: %s", tail(r.stdout, 30))
	}
	located := false
	for _, ev := range events(t, r.stdout) {
		d, _ := ev["diagnostic"].(map[string]any)
		loc, _ := d["location"].(map[string]any)
		if ev["type"] == "diagnostic" && d["severity"] == "error" && loc != nil &&
			strings.HasSuffix(fmt.Sprint(loc["file"]), "Shapes.kt") && loc["line"] == float64(5) {
			located = true
		}
	}
	if !located {
		t.Errorf("no error located at Shapes.kt:5:\n%s", tail(r.stdout, 30))
	}

	write(t, shapes, string(orig))
	test := filepath.Join(dir, "src/test/kotlin/com/example/ShapesTest.kt")
	tb, _ := os.ReadFile(test)
	write(t, test, strings.Replace(string(tb), "assertEquals(42, secret())", "assertEquals(43, secret())", 1))
	r = e.jk(dir, "test")
	if r.code != 4 {
		t.Fatalf("failing Kotlin test: want exit 4: %s", r)
	}
	write(t, test, string(tb))

	r = e.jk(dir, "run", "--", "2")
	if r.code != 0 || !strings.Contains(r.stdout, "circle 2.0 has area 12.57") {
		t.Errorf("jk run: %s", r)
	}
}

// TestJavaKotlincArgs: [java.kotlinc] args reach the Kotlin compile and are part of its key. Code that
// needs an opt-in compiles with it alone; the tests' table takes the list's place; a flag this Kotlin
// does not know is named; -Werror fails the build at the warning's line.
func TestJavaKotlincArgs(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langkotlin")
	manifest := readFile(t, filepath.Join(dir, "jk.toml"))
	with := func(tables string) { write(t, filepath.Join(dir, "jk.toml"), manifest+"\n"+tables) }
	write(t, filepath.Join(dir, "src/main/kotlin/com/example/Early.kt"),
		"package com.example\n\n@RequiresOptIn\nannotation class Early\n\n@Early\nfun early() = 1\n")
	write(t, filepath.Join(dir, "src/main/kotlin/com/example/Uses.kt"),
		"package com.example\n\nfun uses(n: Int): Int {\n    val spare = n as Int\n    return early()\n}\n")
	const compile = ". kapp:java:compile-kotlin"
	at := func(out, severity, file string, line int) bool {
		for _, ev := range events(t, out) {
			d, _ := ev["diagnostic"].(map[string]any)
			loc, _ := d["location"].(map[string]any)
			if d["severity"] == severity && loc != nil && strings.HasSuffix(fmt.Sprint(loc["file"]), file) && loc["line"] == float64(line) {
				return true
			}
		}
		return false
	}
	run := func(want int, args ...string) string {
		t.Helper()
		r := e.jk(dir, append([]string{"-O", "jsonl"}, args...)...)
		if r.code != want {
			t.Fatalf("jk %v: exit %d, want %d: %s", args, r.code, want, tail(r.stdout+r.stderr, 30))
		}
		return r.stdout
	}

	if out := run(1, "build"); !at(out, "error", "Uses.kt", 5) {
		t.Fatalf("without the opt-in, no error at Uses.kt:5: %q", errorsOf(t, out))
	}
	const optIn = `"-opt-in=com.example.Early"`
	with("[java.kotlinc]\nargs = [" + optIn + "]\n")
	if n := passedCases(t, run(0, "test")); n != 1 {
		t.Errorf("with the opt-in: %d cases passed, want 1", n)
	}
	with("[java.kotlinc]\nargs = [" + optIn + `, "-progressive"]` + "\n")
	if st := stepStatuses(t, run(0, "build")); st[compile] != "succeeded" {
		t.Errorf("another argument: %s is %q, want compiled again", compile, st[compile])
	}

	with("[java.kotlinc]\nargs = [" + optIn + `, "-Xno-such-flag"]` + "\n")
	if out := run(0, "build"); !strings.Contains(out, "not supported by this version of the compiler: -Xno-such-flag") {
		t.Errorf("an unknown -X flag is not named:\n%s", tail(out, 30))
	}
	with("[java.kotlinc]\nargs = [" + optIn + `, "-no-such-option"]` + "\n")
	if errs := errorsOf(t, run(1, "build")); !strings.Contains(strings.Join(errs, "\n"), "-no-such-option") {
		t.Errorf("an unknown option's error does not name it: %q", errs)
	}
	with("[java.kotlinc]\nargs = [" + optIn + `, "-Werror"]` + "\n")
	if out := run(1, "build"); !at(out, "error", "Uses.kt", 4) {
		t.Errorf("-Werror: no error at Uses.kt:4: %q", errorsOf(t, out))
	}

	test := filepath.Join(dir, "src/test/kotlin/com/example/GreeterTest.kt")
	write(t, test, readFile(t, test)+"\nfun testUses() = early()\n")
	with("[java.kotlinc]\nargs = [" + optIn + "]\n")
	run(0, "test")
	with("[java.kotlinc]\nargs = [" + optIn + "]\n\n[java.kotlinc.test]\nargs = []\n")
	if out := run(1, "test"); !strings.Contains(strings.Join(errorsOf(t, out), "\n"), "Early") {
		t.Errorf("the tests' own empty list: %q", errorsOf(t, out))
	}
}

// Two members of one home on two Kotlin versions, or one that moved: each compiler keeps snapshots
// of the class path in the home's cache in a format of its own, and 2.5.0 died on 2.4.21's.
func TestJavaKotlinVersionsShareAHome(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langkotlin")
	toml := filepath.Join(dir, "jk.toml")
	src := filepath.Join(dir, "src/test/kotlin/com/example/GreeterTest.kt")
	was := "2.4.21"
	for i, v := range []string{"2.4.21", "2.5.0", "2.4.21"} {
		text := readFile(t, toml)
		if !strings.Contains(text, `kotlin = "`+was+`"`) {
			t.Fatalf("the fixture names no Kotlin %s:\n%s", was, text)
		}
		write(t, toml, strings.Replace(text, `kotlin = "`+was+`"`, `kotlin = "`+v+`"`, 1))
		was = v
		// Kept, the lock would hold the compiler of the version before.
		if err := os.Remove(filepath.Join(dir, "jk-lock.toml")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		write(t, src, readFile(t, src)+fmt.Sprintf("\nfun round%d() = %d\n", i, i)) // compiled, not replayed
		if r := e.jk(dir, "test"); r.code != 0 {
			t.Fatalf("with Kotlin %s: %s", v, tail(r.stdout+r.stderr, 40))
		} else if out := r.stdout + r.stderr; strings.Contains(out, "deprecated") || strings.Contains(out, "non-incremental") {
			t.Errorf("Kotlin %s warns of what jk asks of it: %s", v, tail(out, 40))
		}
	}
}

// A member that names no Kotlin compiles with jk's own, for the library it declares: one the compiler
// takes is compiled for in silence, and one it does not is refused by jk lock with the line to write, where
// the build failed in kotlinc's words about an -api-version nobody had written. With no library at all it
// says so too: the build passed and the tests ended in NoClassDefFoundError.
func TestJavaKotlinOldLibrary(t *testing.T) {
	needsCentral(t, "Kotlin 2.5.0 and the older libraries are in none of this machine's stores")
	e := langEnv(t)
	dir := fixture(t, "langkotlin")
	toml := filepath.Join(dir, "jk.toml")
	manifest := readFile(t, toml)
	const key = "kotlin = \"2.4.21\"\n"
	if !strings.Contains(manifest, key) {
		t.Fatalf("the fixture names no Kotlin 2.4.21:\n%s", manifest)
	}
	with := func(kotlin, library string) {
		if library != "" {
			library = "\n[java.dependencies]\nkotlin-stdlib = \"org.jetbrains.kotlin:kotlin-stdlib:" + library + "\"\n"
		}
		write(t, toml, strings.Replace(manifest, key, kotlin, 1)+library)
		if err := os.Remove(filepath.Join(dir, "jk-lock.toml")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	with("", "2.2.21")
	if r := e.jk(dir, "test"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "deprecated") {
		t.Errorf("a library of 2.2: exit %d: %s", r.code, tail(r.stdout+r.stderr, 30))
	}
	for _, c := range []struct{ library, says string }{
		{"2.1.21", `kotlin-stdlib 2\.1\.21 on the class path is older than`},
		{"", `no kotlin-stdlib on the class path`},
	} {
		with("", c.library)
		r := e.jk(dir, "lock")
		said := regexp.MustCompile(c.says + `[\s\S]*Add kotlin = "([^"]+)"`).FindStringSubmatch(r.stdout + r.stderr)
		if r.code == 0 || said == nil {
			t.Errorf("library %q: jk lock exit %d: %s", c.library, r.code, tail(r.stdout+r.stderr, 30))
			continue
		}
		with("kotlin = \""+said[1]+"\"\n", c.library)
		if r := e.jk(dir, "test"); r.code != 0 {
			t.Errorf("library %q, with the line jk said to write: %s", c.library, tail(r.stdout+r.stderr, 30))
		}
	}
}

// TestJavaGroovyAndScalaMixed: a Groovy and a Scala member, each with Java that calls the
// language's class, which calls the Java back; their Java test passes, a second build is a no-op,
// and a compile error in the language's file exits 1, located in that file. The Java the language
// calls back and a test lie beside the language, in src/main/groovy and src/test/scala, where Gradle
// and Maven compile Java too: left out, no class in the jar and no case of that test said so.
func TestJavaGroovyAndScalaMixed(t *testing.T) {
	e := langEnv(t)
	for _, c := range []struct {
		fixture, file, broken string
		cases                 int
	}{
		// The Groovy member's Groovy also reads a Lombok class's getters: the joint sweep runs
		// the processor found on the classpath.
		{"langgroovymix", "src/main/groovy/com/example/Greeter.groovy", "JavaUtil.shout(\"hello, ${name}\" +)", 2},
		{"langscalamix", "src/main/scala/com/example/Greeter.scala", "JavaUtil.shout(s\"hello, $name\", 1)", 1},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			e := e.sub(t)
			if c.fixture == "langscalamix" {
				needsCentral(t, "Scala 3.10.1's resolve lists scala3-interfaces' versions, a listing none of this machine's stores holds")
			}
			dir := fixture(t, c.fixture)
			r := e.jk(dir, "-O", "jsonl", "test")
			if r.code != 0 {
				t.Fatalf("jk test: %s", tail(r.stdout+r.stderr, 40))
			}
			if n := passedCases(t, r.stdout); n != c.cases {
				t.Errorf("jk test passed %d cases, want %d", n, c.cases)
			}
			t.Logf("first test %v", r.wall)
			r = e.jk(dir, "-O", "jsonl", "build")
			if o := outcomeOf(t, r.stdout); r.code != 0 || o["noop"] == nil {
				t.Errorf("second build: exit %d, outcome %v (%v)", r.code, o, stepStatuses(t, r.stdout))
			}
			if c.fixture == "langscalamix" {
				// A new engine and pack host that resolve the Scala compiler afresh (its copy gone from
				// the store) key the compiles as the first did: the closure is one list whether
				// resolved or read back. Resolved, it came in resolution order and read back in name
				// order, and the tool's digest keys every Scala compile, so they compiled again; the
				// early plan, resolving it in one host beside the real plan, made the second build
				// after jk test compile again now and then (JK-QN589). The new daemon reads the plan
				// cache the last one kept: reused as it was, it planned that build with no host and
				// the compile below handed the worker jars no longer there ("ClassNotFoundException:
				// xsbt.CompilerInterface"); the plan names the closure's jars as read, so that build
				// is planned again and the host resolves the compiler afresh.
				e.stopDaemon()
				var store string
				for _, kv := range e.vars {
					if v, ok := strings.CutPrefix(kv, "JK_STORE_DIR="); ok {
						store = v
					}
				}
				tools := filepath.Join(store, "tools", "scala")
				if _, err := os.Stat(tools); store == "" || err != nil {
					t.Fatalf("no Scala compiler in the test's store (JK_STORE_DIR=%q): %v", store, err)
				}
				if err := os.RemoveAll(tools); err != nil {
					t.Fatal(err)
				}
				r = e.jk(dir, "-O", "jsonl", "build")
				if o := outcomeOf(t, r.stdout); r.code != 0 || o["noop"] == nil {
					t.Errorf("build with the Scala compiler resolved afresh: exit %d, outcome %v (%v)", r.code, o, stepStatuses(t, r.stdout))
				}
			}
			src := filepath.Join(dir, c.file)
			b, _ := os.ReadFile(src)
			text := string(b)
			i := strings.Index(text, "JavaUtil.shout(")
			j := strings.Index(text[i:], "\n")
			write(t, src, text[:i]+c.broken+text[i+j:])
			r = e.jk(dir, "-O", "jsonl", "build")
			if r.code != 1 {
				t.Fatalf("compile error: want exit 1: %s", tail(r.stdout, 30))
			}
			located := false
			for _, ev := range events(t, r.stdout) {
				d, _ := ev["diagnostic"].(map[string]any)
				loc, _ := d["location"].(map[string]any)
				located = located || (ev["type"] == "diagnostic" && d["severity"] == "error" && loc != nil &&
					strings.HasSuffix(fmt.Sprint(loc["file"]), filepath.Base(c.file)) && loc["line"] != nil)
			}
			if !located {
				t.Errorf("no error located in %s: %q", filepath.Base(c.file), errorsOf(t, r.stdout))
			}
		})
	}
}

// TestJavaFormatKotlin: jk format --check names a Kotlin file ktfmt would change and fails; jk
// format rewrites it; --check then passes. The Java file beside it is formatted as before.
func TestJavaFormatKotlin(t *testing.T) {
	needsCentral(t, "google-java-format 2.0.0 and ktfmt are in none of this machine's stores")
	e := langEnv(t)
	dir := fixture(t, "langmixed")
	src := filepath.Join(dir, "src/main/kotlin/com/example/Extra.kt")
	write(t, src, "package com.example\n\nfun   twice( x :Int ):Int=x*2\n")
	r := e.jk(dir, "-O", "jsonl", "format", "--check")
	if r.code == 0 {
		t.Fatalf("format --check passed an unformatted Kotlin file: %s", tail(r.stdout, 20))
	}
	named := false
	for _, ev := range events(t, r.stdout) {
		d, _ := ev["diagnostic"].(map[string]any)
		loc, _ := d["location"].(map[string]any)
		named = named || (loc != nil && strings.HasSuffix(fmt.Sprint(loc["file"]), "Extra.kt"))
	}
	if !named {
		t.Errorf("format --check did not name Extra.kt:\n%s", tail(r.stdout, 20))
	}
	t.Logf("format --check %v: %q", r.wall, labelsOf(t, r.stdout))
	r = e.jk(dir, "format")
	if r.code != 0 {
		t.Fatalf("jk format: %s", r)
	}
	b, _ := os.ReadFile(src)
	if !strings.Contains(string(b), "fun twice(x: Int): Int = x * 2") {
		t.Errorf("jk format left Extra.kt as:\n%s", b)
	}
	if r = e.jk(dir, "format", "--check"); r.code != 0 {
		t.Errorf("format --check after jk format: %s", r)
	}
}

// TestJavaKspRound: a Kotlin member's KSP processor (Moshi's) runs ahead of its compile, with KSP
// itself pinned by the lock.
func TestJavaKspRound(t *testing.T) {
	needsCentral(t, "KSP and Moshi's processor are in none of this machine's stores")
	e := langEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"kspapp\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 21\nkotlin = \"2.4.21\"\n\n"+
		"[java.dependencies]\nmoshi = \"com.squareup.moshi:moshi:1.15.2\"\n\n[java.processor-dependencies]\nmoshi-kotlin-codegen = \"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\"\n")
	writeAll(t, filepath.Join(dir, "src/main/kotlin/com/example/Bean.kt"),
		"package com.example\n\nimport com.squareup.moshi.JsonClass\nimport com.squareup.moshi.Moshi\n\n@JsonClass(generateAdapter = true)\ndata class Bean(val name: String)\n\nfun adapter() = BeanJsonAdapter(Moshi.Builder().build())\n")
	r := e.jk(dir, "build")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "does not pin") {
		t.Fatalf("jk build with a KSP processor: %s", r)
	}
	text := read(t, filepath.Join(dir, "jk-lock.toml"))
	pin := regexp.MustCompile(`symbol-processing-aa-embeddable"\nversion = "[^"]+"\nchecksum = "sha256:[0-9a-f]{64}`)
	if !pin.MatchString(text) {
		t.Fatalf("jk-lock.toml does not pin KSP:\n%s", text)
	}
}

// TestJavaKotlinReadsExtraJava: Kotlin compiles against the Java of a folder [java.build] extra-src
// names as it does against src/main/java's, in the main sources and the tests, and an edit of that Java
// reaches it.
func TestJavaKotlinReadsExtraJava(t *testing.T) {
	e := langEnv(t)
	dir := t.TempDir()
	class := func(name, value string) string {
		return "package com.example;\n\npublic class " + name + " {\n    public String value() { return " + value + "; }\n}\n"
	}
	for name, text := range map[string]string{
		"jk.toml": "name = \"kj\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 21\nkotlin = \"2.4.21\"\n\n" +
			"[java.build]\nextra-src = [\"src/more\"]\n\n[java.test]\nextra-src = [\"src/more-test\"]\n",
		"src/more/com/example/More.java":         class("More", "\"a\""),
		"src/more-test/com/example/Help.java":    class("Help", "\"b\""),
		"src/main/kotlin/com/example/Use.kt":     "package com.example\n\nfun use(): String = More().value()\n",
		"src/test/kotlin/com/example/UseTest.kt": "package com.example\n\nclass UseTest {\n    @org.junit.jupiter.api.Test\n    fun both() = check(use() + Help().value() == \"ab\")\n}\n",
	} {
		writeAll(t, filepath.Join(dir, filepath.FromSlash(name)), text)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("Kotlin that uses Java of extra-src: %s", r)
	}
	writeAll(t, filepath.Join(dir, "src/more/com/example/More.java"), strings.ReplaceAll(class("More", "1"), "String", "int"))
	if r := e.jk(dir, "build"); r.code == 0 {
		t.Fatalf("Kotlin was not compiled again after the Java it uses changed: %s", r)
	}
}

// TestJavaKspMemberProcessor: a KSP processor that is a member of the workspace generates for the
// member that names it, as one from a repository does.
func TestJavaKspMemberProcessor(t *testing.T) {
	needsCentral(t, "KSP is in none of this machine's stores")
	e := langEnv(t)
	dir := t.TempDir()
	java := "\n[java]\ngroup = \"com.example\"\nversion = 21\nkotlin = \"2.4.21\"\n"
	for name, text := range map[string]string{
		"jk.toml":      "name = \"kspws\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"proc\", \"app\"]\n",
		"proc/jk.toml": "name = \"proc\"\nversion = \"0.1.0\"\n" + java + "\n[java.dependencies]\nksp-api = \"com.google.devtools.ksp:symbol-processing-api:2.3.12\"\n",
		"proc/src/main/resources/META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider": "proc.Provider\n",
		"proc/src/main/kotlin/proc/Provider.kt": `package proc

import com.google.devtools.ksp.processing.*
import com.google.devtools.ksp.symbol.KSAnnotated

class Provider : SymbolProcessorProvider {
    override fun create(environment: SymbolProcessorEnvironment) = object : SymbolProcessor {
        private var done = false
        override fun process(resolver: Resolver): List<KSAnnotated> {
            if (!done) environment.codeGenerator.createNewFile(Dependencies(false), "app", "Made")
                .use { it.write("package app\n\nval made = 1\n".toByteArray()) }
            done = true
            return emptyList()
        }
    }
}
`,
		"app/jk.toml":                    "name = \"app\"\nversion = \"0.1.0\"\n" + java + "\n[java.processor-dependencies]\nproc.workspace = true\n",
		"app/src/main/kotlin/app/Use.kt": "package app\n\nval used = made + 1\n",
	} {
		writeAll(t, filepath.Join(dir, filepath.FromSlash(name)), text)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build with a KSP processor of the workspace: %s", r)
	}
}

// needsCentral skips a test whose tools are in no store this machine holds (so its seeded copy
// lacks them too) unless the network is allowed (JK_E2E_NETWORK=1): offline, the pack refuses the
// fetch, as it should, and the test would fail for the seed, not for the code. Before the offline
// gate covered these tools they passed by reaching Maven Central.
func needsCentral(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("needs Maven Central (JK_E2E_NETWORK=1): " + why)
	}
}
