package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const planReadsLib = `name = "lib"
version = "1.0.0"

[java]
group = "com.example"
version = 25
`

// Every test here keeps a plan first (keptPlan), then changes what that plan rested on: a kept plan
// that did not say it read it builds the project as it was.

// TestJavaPluginReadsThroughThePlanCache: a build plugin's inputs and the source roots it adds are
// seen when they appear, change, or turn from a file into a directory.
func TestJavaPluginReadsThroughThePlanCache(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDK(t, repo)
	e := langEnv(t)
	e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+fileURL(repo)+"/", "JK_PLAN_CACHE_DEBUG=1")
	work := fixture(t, "javaplugin")
	plugin, consumer := filepath.Join(work, "hello-plugin"), filepath.Join(work, "consumer")
	edit := func(p string, pairs ...string) {
		t.Helper()
		text := read(t, p)
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(text, pairs[i]) {
				t.Fatalf("%s has no %q", p, pairs[i])
			}
			text = strings.Replace(text, pairs[i], pairs[i+1], 1)
		}
		write(t, p, text)
	}
	// The plugin writes what it finds at "greeting", a file or a directory's files, and adds a source root.
	edit(filepath.Join(plugin, "src/main/java/com/example/hello/HelloPlugin.java"),
		".inputs(In.config())", `.inputs(In.config(), In.projectFiles("greeting"))`,
		`String greeting = exec.config().stringOpt("greeting").orElse("hello");`,
		`Path at = exec.moduleDir().resolve("greeting");
        String greeting = Files.isDirectory(at)
                ? Files.readString(at.resolve("text"), StandardCharsets.UTF_8)
                : Files.exists(at) ? Files.readString(at, StandardCharsets.UTF_8) : "nothing";`)
	edit(filepath.Join(plugin, "src/main/resources/jk-plugin.toml"),
		"[[contribute.compiler-args]]", "[[contribute.source-roots]]\ndir  = \"more/code\"\nkind = \"source\"\n\n[[contribute.compiler-args]]")
	if r := firstJavaBuild(t, e, plugin, "build"); r.code != 0 {
		t.Fatalf("plugin build: %s", r)
	}
	sha := sha256File(t, filepath.Join(plugin, "target", "hello-plugin-0.1.0-SNAPSHOT.jar"))
	edit(filepath.Join(consumer, "jk.toml"), "SHA256", sha)
	if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha); r.code != 0 {
		t.Fatalf("trust plugin: %s", r)
	}
	says := func(what, want string) {
		t.Helper()
		if r := e.jk(consumer, "build"); r.code != 0 {
			t.Fatalf("%s: %s", what, r)
		}
		jar := findOut(t, consumer, "greeter-0.1.0-SNAPSHOT.jar")
		if got := strings.TrimSpace(string(zipEntry(t, jar, "greeting.txt"))); got != want {
			t.Errorf("%s: the plugin's step wrote %q, want %q", what, got, want)
		}
	}
	greeting := filepath.Join(consumer, "greeting")

	says("no input yet", "nothing")
	keptPlan(t, e, consumer, 0, "build")
	write(t, greeting, "one")
	says("the input appeared", "one")
	keptPlan(t, e, consumer, 0, "build")
	write(t, greeting, "two")
	says("the input was edited", "two")

	keptPlan(t, e, consumer, 0, "build")
	if err := os.Remove(greeting); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(greeting, "text"), "three")
	says("the input became a directory", "three")
	write(t, filepath.Join(greeting, "text"), "four")
	says("a file of the directory was edited", "four")

	keptPlan(t, e, consumer, 0, "build")
	writeFile(t, filepath.Join(consumer, "more/code/Broken.groovy"), "class Broken {\n")
	if r := e.jk(consumer, "build"); r.code == 0 || !strings.Contains(strings.ToLower(r.stdout+r.stderr), "groovy") {
		t.Errorf("the first Groovy source of the plugin's root was not compiled: %s", r)
	}
}

// TestJavaPluginToolThroughThePlanCache: a kept plan names a plugin's tool by its path in jk's store;
// once the store has lost it, the next step that needs it has it fetched again.
func TestJavaPluginToolThroughThePlanCache(t *testing.T) {
	e := pluginEnv(t, "antlr", antlrPackages)
	e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
	dir := fixture(t, "javaantlr")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	keptPlan(t, e, dir, 0, "build")
	e.stopDaemon() // a host that is up would plan from what it holds
	tools := filepath.Join(e.lookup("JK_STORE_DIR"), "tools", "plugin-tools")
	if held, err := os.ReadDir(tools); err != nil || len(held) == 0 {
		t.Fatalf("the store holds no plugin tool: %v", err)
	}
	if err := os.RemoveAll(tools); err != nil {
		t.Fatal(err)
	}
	g := filepath.Join(dir, "src/main/antlr4/calc/parse/Calc.g4")
	write(t, g, strings.Replace(read(t, g), "('*'|'/')", "('*'|'/'|'%')", 1))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Errorf("after the store lost the plugin's tool: %s", r)
	}
}

// TestJavaRootsThroughThePlanCache: a directory a manifest names that is not there yet is in what
// is shipped, and in what a build script is keyed on, once it is.
func TestJavaRootsThroughThePlanCache(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
	has := func(t *testing.T, dir, archive, entry string) {
		t.Helper()
		b, err := os.ReadFile(findOut(t, dir, archive))
		if err != nil {
			t.Fatal(err)
		}
		if !zipHas(t, b, entry) {
			t.Errorf("%s has no %s (it has %v)", archive, entry, zipNames(t, b))
		}
	}

	t.Run("war", func(t *testing.T) {
		e := e.sub(t)
		dir := bundleApp(t, "\n[java.war]\nwebapp = \"web\"\n")
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("first build: %s", r)
		}
		keptPlan(t, e, dir, 0, "build", "-S")
		writeFile(t, filepath.Join(dir, "web/index.html"), "<p>hello</p>\n")
		if r := e.jk(dir, "build", "-S"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		has(t, dir, "hello-1.2.0-SNAPSHOT.war", "index.html")
	})

	t.Run("sources jar", func(t *testing.T) {
		e := e.sub(t)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "jk.toml"), planReadsLib+"\n[java.build]\nextra-src = [\"gen\"]\n")
		writeFile(t, filepath.Join(dir, "src/main/java/A.java"), "/** A. */\npublic final class A {\n    private A() {}\n}\n")
		if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
			t.Fatalf("first build: %s", r)
		}
		keptPlan(t, e, dir, 0, "build")
		writeFile(t, filepath.Join(dir, "gen/B.java"), "/** B. */\npublic final class B {\n    private B() {}\n}\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		has(t, dir, "lib-1.0.0-SNAPSHOT.jar", "B.class")
		has(t, dir, "lib-1.0.0-SNAPSHOT-sources.jar", "B.java")
	})

	t.Run("build script", func(t *testing.T) {
		e := e.sub(t)
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "jk.toml"), planReadsLib+"\n[java.build]\nextra-src = [\"gen\"]\n")
		writeFile(t, filepath.Join(dir, "src/main/java/A.java"), "/** A. */\npublic final class A {\n    private A() {}\n}\n")
		writeFile(t, filepath.Join(dir, ".jk/scripts/after-resources.groovy"),
			"def n = projectDir.resolve('gen').toFile().list()\noutDir.resolve('count.txt').toFile().text = \"${n == null ? 0 : n.length}\"\n")
		r := firstJavaBuild(t, e, dir, "build")
		buildLogicFetched(t, r)
		if r.code != 0 {
			t.Fatalf("first build: %s", r)
		}
		count := func(want string) {
			t.Helper()
			if got := string(zipEntry(t, findOut(t, dir, "lib-1.0.0-SNAPSHOT.jar"), "count.txt")); got != want {
				t.Errorf("the script counted %q files, want %q", got, want)
			}
		}
		count("0")
		keptPlan(t, e, dir, 0, "build")
		writeFile(t, filepath.Join(dir, "gen/B.java"), "/** B. */\npublic final class B {\n    private B() {}\n}\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		count("1")
	})
}
