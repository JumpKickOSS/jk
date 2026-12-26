package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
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

	// The jars the plugin forks with lie in jk's store: one gone from it is had again.
	keptPlan(t, e, consumer, 0, "build")
	e.stopDaemon() // a host that is up may hold them
	forgotten := []string{sha}
	_ = filepath.WalkDir(repo, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jar") {
			forgotten = append(forgotten, sha256File(t, p))
		}
		return nil
	})
	gone := 0
	for _, h := range forgotten {
		if os.Remove(filepath.Join(e.lookup("JK_STORE_DIR"), "sha256", h[:2], h[2:4], h[4:])) == nil {
			gone++
		}
	}
	if gone < 2 {
		t.Fatalf("the store held %d of the plugin's jars and its SDK's", gone)
	}
	write(t, filepath.Join(greeting, "text"), "five")
	says("the store lost the plugin's jars", "five")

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
	tools := filepath.Join(e.lookup("JK_STORE_DIR"), "tools", "plugin-tools")
	g := filepath.Join(dir, "src/main/antlr4/calc/parse/Calc.g4")
	grammar := read(t, g)
	for _, c := range []struct{ lost, glob, ops string }{
		{"a jar of the tool", "*/antlr4-4*.jar", "('*'|'/'|'%')"},
		{"the tool", "*", "('*'|'/'|'%'|'^')"},
	} {
		keptPlan(t, e, dir, 0, "build")
		e.stopDaemon() // a host that is up would plan from what it holds
		held, err := filepath.Glob(filepath.Join(tools, c.glob))
		if err != nil || len(held) == 0 {
			t.Fatalf("the store holds no %s: %v", c.glob, err)
		}
		for _, p := range held {
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
		}
		write(t, g, strings.Replace(grammar, "('*'|'/')", c.ops, 1))
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Errorf("after the store lost %s: %s", c.lost, r)
		}
	}
}

// TestJavaPlanWithAToolIsKeptByTheFirstBuild: a plan that takes a plugin's tool from the store stamps
// the tool as used; that is no change of what it read. With one build to a daemon the plan of the
// first is the next one's, else every such build would plan anew.
func TestJavaPlanWithAToolIsKeptByTheFirstBuild(t *testing.T) {
	e := pluginEnv(t, "antlr", antlrPackages)
	e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
	dir := fixture(t, "javaantlr")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	keptPlan(t, e, dir, 0, "build")
	e.stopDaemon()
	manifest := filepath.Join(dir, "jk.toml")
	write(t, manifest, read(t, manifest)+"\n# planned anew\n")
	time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond) // nothing but the tool is fresh
	for i, cached := range []bool{false, true} {
		r := e.jk(dir, "-O", "jsonl", "build")
		if r.code != 0 {
			t.Fatalf("build %d: %s", i+1, r)
		}
		if l := planLabel(t, r.stdout); strings.Contains(l, "from the plan cache") != cached {
			t.Errorf("build %d after the edit: plan %q, from the plan cache want %v; jkd's plan cache said:\n%s", i+1, l, cached, planCacheLog(e))
		}
		e.stopDaemon()
	}
}

// TestJavaPackageJarThroughThePlanCache: a kept resolution names a dependency's jar where it lies in
// jk's store; once the store has lost it, the next compile has it from elsewhere.
func TestJavaPackageJarThroughThePlanCache(t *testing.T) {
	e := javaEnv(t)
	dir := bundleApp(t, "")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	keptPlan(t, e, dir, 0, "build")
	e.stopDaemon()
	const jar = "commons-lang3-3.21.0.jar"
	h := ""
	_ = filepath.WalkDir(e.lookup("JK_M2_LOCAL"), func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == jar {
			h = sha256File(t, p)
		}
		return nil
	})
	if h == "" {
		t.Fatalf("no %s in the local repository", jar)
	}
	// Every copy but the local repository's, jkd's own of it too.
	gone := 0
	for _, p := range []string{
		filepath.Join(e.lookup("JK_STORE_DIR"), "sha256", h[:2], h[2:4], h[4:]),
		filepath.Join(e.home, "cache", "packages", h[:2], h),
	} {
		if _, err := os.Stat(p); err == nil && os.RemoveAll(p) == nil {
			gone++
		}
	}
	if gone == 0 {
		t.Fatalf("no copy of %s to lose", jar)
	}
	src := filepath.Join(dir, "src/main/java/hello/Main.java")
	write(t, src, read(t, src)+"\n// edited\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Errorf("after the store lost %s (%d copies): %s", jar, gone, r)
	}
}

// TestJavaNonASCIINamesInAnyLocale: a resource, a resource directory and a directory of source
// templates whose names the locale cannot spell, or spells otherwise, are in the Boot jar and the
// war under their own names, as in a UTF-8 build's.
func TestJavaNonASCIINamesInAnyLocale(t *testing.T) {
	parallel(t, jvmSlots)
	want := map[string][]string{}
	for _, c := range []struct {
		name   string
		locale []string
	}{
		{"UTF-8", []string{"LC_ALL=C.UTF-8"}},
		{"no locale", nil}, // a test's environment holds no LANG and no LC_
		{"Latin-1", []string{"LC_ALL=en_US.ISO-8859-1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "Latin-1" {
				skipWithoutLatin1(t, c.locale)
			}
			const tables = "\n[java.resources]\ndirs = [\"données\"]\nsource-templates = [{ from = \"modèles\" }]\n"
			boot := fixture(t, "javaboot")
			write(t, filepath.Join(boot, "jk.toml"), read(t, filepath.Join(boot, "jk.toml"))+tables)
			for _, p := range []struct {
				env               func(*testing.T) *env
				jar, classes, dir string
			}{
				{springBootEnv, "sb-1.0.0-SNAPSHOT.jar", "BOOT-INF/classes/", boot},
				{javaEnv, "hello-1.2.0-SNAPSHOT.war", "WEB-INF/classes/", bundleApp(t, "\n[java.war]\n"+tables)},
			} {
				writeFile(t, filepath.Join(p.dir, "données/liste.json"), "{}\n")
				writeFile(t, filepath.Join(p.dir, "modèles/made/Stamp.java"), "package made;\n\n/** The version. */\npublic final class Stamp {\n    private Stamp() {}\n\n    /** Its text. */\n    public static final String VERSION = \"${project.version}\";\n}\n")
				e := p.env(t)
				e.vars = append(e.vars, c.locale...)
				// Two names that would read alike where neither can be spelled.
				for _, f := range []string{"données.json", "donnèes.json"} {
					writeFile(t, filepath.Join(p.dir, "src/main/resources/été", f), "{}\n")
				}
				if r := firstJavaBuild(t, e, p.dir, "build", "-S"); r.code != 0 {
					t.Errorf("%s: %s", p.jar, r)
					continue
				}
				b, err := os.ReadFile(findOut(t, p.dir, p.jar))
				if err != nil {
					t.Fatal(err)
				}
				names := zipNames(t, b)
				for _, entry := range []string{"été/données.json", "liste.json", "made/Stamp.class"} {
					if !zipHas(t, b, p.classes+entry) {
						t.Errorf("%s has no %s: %q", p.jar, p.classes+entry, names)
					}
				}
				if want[p.jar] == nil {
					want[p.jar] = names
				} else if !slices.Equal(names, want[p.jar]) {
					t.Errorf("%s holds %q, a UTF-8 build's %q", p.jar, names, want[p.jar])
				}
			}
		})
	}
}

// TestJavaProjectInANonASCIIDirectory: a project below a directory whose name the locale cannot
// spell, or spells otherwise, builds and is tested as any other: the pack's JVMs read the paths they
// are given in UTF-8, whatever the person's locale. (`jk run` starts the program in the person's own
// environment, where a JVM with no locale opens no such path, jk or no jk.)
func TestJavaProjectInANonASCIIDirectory(t *testing.T) {
	parallel(t, jvmSlots)
	for name, locale := range narrowLocales {
		t.Run(name, func(t *testing.T) {
			skipWithoutLatin1(t, locale)
			e := javaEnv(t)
			e.vars = append(e.vars, locale...)
			lib := filepath.Join(t.TempDir(), "projets-été", "javaapp")
			copyTree(t, filepath.Join("testdata", "javaapp"), lib)
			if r := firstJavaBuild(t, e, lib, "build"); r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			src := filepath.Join(lib, "src/main/java/com/example/Greeter.java")
			write(t, src, read(t, src)+"\n// edited\n")
			if r := e.jk(lib, "build"); r.code != 0 {
				t.Errorf("after an edit: %s", r)
			}
		})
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
