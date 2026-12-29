package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The jars a carried plugin provides ([[contribute.provided-classpath]]: the IntelliJ Platform's
// modules, its test framework, the distribution) reach every compiler of a member, not javac
// alone: a Kotlin, a Groovy and a mixed Java and Kotlin member of [java.intellij] compile against a
// class that exists only in a provided jar, and a changed provided jar compiles them again. The
// platform is a fake one served from a private Maven repository: a module, the test framework and
// a distribution of a few files with two bundled plugins, so the test is offline and small.

// classFile is a minimal class file (Java 8, public, no members) named name ("a/b/C"), extending
// java.lang.Object: enough for a compiler to resolve the type.
func classFile(name string) []byte {
	var b bytes.Buffer
	w := func(v any) { _ = binary.Write(&b, binary.BigEndian, v) }
	utf8 := func(s string) { w(uint8(1)); w(uint16(len(s))); b.WriteString(s) }
	w(uint32(0xCAFEBABE))
	w(uint16(0))  // minor
	w(uint16(52)) // major: Java 8
	w(uint16(5))  // constant pool count: four entries
	w(uint8(7))
	w(uint16(2)) // #1 Class #2
	utf8(name)   // #2
	w(uint8(7))
	w(uint16(4))             // #3 Class #4
	utf8("java/lang/Object") // #4
	w(uint16(0x0021))        // public super
	w(uint16(1))             // this
	w(uint16(3))             // super
	w(uint16(0))             // interfaces
	w(uint16(0))             // fields
	w(uint16(0))             // methods
	w(uint16(0))             // attributes
	return b.Bytes()
}

// zipOf is a zip (or jar) of entries, name to content.
func zipOf(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, data := range entries {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// publishFake lays group:artifact:version down in repo in Maven's layout: its file (ext) and a POM
// naming no dependency.
func publishFake(t *testing.T, repo, group, artifact, version, ext string, data []byte) {
	t.Helper()
	dir := filepath.Join(repo, filepath.FromSlash(strings.ReplaceAll(group, ".", "/")), artifact, version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, artifact+"-"+version+"."+ext), data, 0o644); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, artifact+"-"+version+".pom"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>`+group+`</groupId><artifactId>`+artifact+`</artifactId><version>`+version+`</version></project>
`)
}

// fakeIntellij publishes a fake IntelliJ Platform build into repo: platform:fake-core holding
// class (and nothing else), the three test-framework jars (FakeFixture in the first), and the
// ideaIC distribution: class and AppThing in lib/app.jar (the platform the tests run on),
// product-info.json naming two bundled plugins, fakeplug (PlugThing) which requires reqplug
// (ReqThing), and a third, unnamed.
func fakeIntellij(t *testing.T, repo, version, class string) {
	t.Helper()
	g := "com.jetbrains.intellij.platform"
	publishFake(t, repo, g, "fake-core", version, "jar", zipOf(t, map[string][]byte{class + ".class": classFile(class)}))
	publishFake(t, repo, g, "test-framework", version, "jar",
		zipOf(t, map[string][]byte{"com/intellij/testFramework/FakeFixture.class": classFile("com/intellij/testFramework/FakeFixture")}))
	publishFake(t, repo, g, "test-framework-core", version, "jar", zipOf(t, map[string][]byte{"tfc.txt": []byte("core")}))
	publishFake(t, repo, g, "test-framework-common", version, "jar", zipOf(t, map[string][]byte{"tfm.txt": []byte("common")}))
	info := `{"name":"IntelliJ IDEA","version":"2026.2","buildNumber":"` + version + `",
 "launch":[{"os":"Linux","arch":"amd64","additionalJvmArguments":[]},{"os":"Linux","arch":"aarch64","additionalJvmArguments":[]},
  {"os":"macOS","arch":"amd64","additionalJvmArguments":[]},{"os":"macOS","arch":"aarch64","additionalJvmArguments":[]},
  {"os":"Windows","arch":"amd64","additionalJvmArguments":[]},{"os":"Windows","arch":"aarch64","additionalJvmArguments":[]}],
 "layout":[{"name":"com.fake.plug","kind":"plugin","classPath":["plugins/fakeplug/lib/fakeplug.jar"]},
  {"name":"com.fake.req","kind":"plugin","classPath":["plugins/reqplug/lib/reqplug.jar"]}]}`
	plug := zipOf(t, map[string][]byte{
		"META-INF/plugin.xml":      []byte(`<idea-plugin><id>com.fake.plug</id><depends>com.fake.req</depends></idea-plugin>`),
		"com/fake/PlugThing.class": classFile("com/fake/PlugThing"),
	})
	req := zipOf(t, map[string][]byte{
		"META-INF/plugin.xml":     []byte(`<idea-plugin><id>com.fake.req</id></idea-plugin>`),
		"com/fake/ReqThing.class": classFile("com/fake/ReqThing"),
	})
	ide := zipOf(t, map[string][]byte{
		"product-info.json":                 []byte(info),
		"build.txt":                         []byte("IC-" + version),
		"lib/app.jar":                       zipOf(t, map[string][]byte{"com/fake/AppThing.class": classFile("com/fake/AppThing"), class + ".class": classFile(class)}),
		"plugins/fakeplug/lib/fakeplug.jar": plug,
		"plugins/reqplug/lib/reqplug.jar":   req,
		"plugins/unnamed/lib/unnamed.jar":   zipOf(t, map[string][]byte{"com/fake/Unnamed.class": classFile("com/fake/Unnamed")}),
	})
	publishFake(t, repo, "com.jetbrains.intellij.idea", "ideaIC", version, "zip", ide)
}

// intellijManifest is a [java.intellij] member on the fake platform at version, from repo.
func intellijManifest(name, version, repo, extra string) string {
	return `name = "` + name + `"
version = "1.0.0"

[java]
group = "com.example"
version = 25
` + extra + `
[java.intellij]
version = "` + version + `"
libraries = ["platform:fake-core"]
plugins = ["fakeplug"]
requires = ["reqplug"]

[java.repositories.jetbrains]
url = "` + fileURL(repo) + `/"
groups = ["com.jetbrains.intellij.*"]
`
}

// providedElsewhere: javadoc resolves the provided types its sources name, and the IDE's model lists
// the jars the compiles read, the test framework for the tests alone and nothing of the
// distribution, which an import must not fetch.
func providedElsewhere(t *testing.T, e *env, dir string) {
	t.Helper()
	r := e.jk(dir, "-O", "jsonl", "javadoc")
	if st := stepStatuses(t, r.stdout); r.code != 0 || rootStep(st, "java:javadoc") != "succeeded" {
		t.Errorf("jk javadoc of a member with provided jars: exit %d %q (%v)", r.code, errorsOf(t, r.stdout), st)
	}
	r = e.jk(dir, "ide", "--print-model")
	var m ideModel
	if err := json.Unmarshal([]byte(r.stdout), &m); r.code != 0 || err != nil {
		t.Fatalf("jk ide --print-model (%v): %s", err, r)
	}
	scopes := map[string]string{}
	for _, entry := range m.LibEntries {
		if f := strings.Split(entry, "|"); len(f) == 3 {
			scopes[f[1]] = f[2]
		}
	}
	if scopes["intellij-libraries/fake-core-262.1.1.jar"] != "PROVIDED" || scopes["intellij-test-framework"] != "TEST" {
		t.Errorf("the model's libraries lack the provided jars: %v", m.LibEntries)
	}
	for _, name := range m.LibNames {
		if strings.Contains(name, "intellij-ide") {
			t.Errorf("the model lists the distribution, which only the test JVMs run on: %s", name)
		}
	}
}

func TestJavaProvidedJarsReachEveryCompiler(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "packs", "java", "plugins", "intellij")); err != nil {
		t.Skip("the Java pack was assembled without jk's intellij plugin (packs/java/assemble.sh lays it down)")
	}
	e := langEnv(t)
	repo := filepath.Join(t.TempDir(), "jetbrains")
	fakeIntellij(t, repo, "262.1.1", "com/intellij/fake/Thing")
	// The next build moves Thing: a compile keyed on the provided jars fails against it.
	fakeIntellij(t, repo, "262.1.2", "com/intellij/fake/Moved")

	cases := []struct {
		name, extra string
		files       map[string]string
		step        string // the language's compile, which must have run
	}{
		// The test run also checks [intellij] plugins and requires: the named plugin's jars and the
		// one it requires are on the test JVM's classpath, a bundled plugin neither names is not.
		{"kotlin", `kotlin = "2.4.21"` + "\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n", map[string]string{
			"src/main/kotlin/p/K.kt": "package p\n\nfun describe(t: com.intellij.fake.Thing?): String = \"thing \" + (t != null)\n",
			"src/test/kotlin/p/KTest.kt": `package p

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertThrows
import org.junit.jupiter.api.Test

class KTest {
    fun fixture(f: com.intellij.testFramework.FakeFixture?, t: com.intellij.fake.Thing?) = describe(t) + (f != null)

    @Test
    fun compilesAgainstTheProvidedJars() {
        assertEquals("thing falsefalse", fixture(null, null))
    }

    @Test
    fun namedAndRequiredPluginsAreOnTheTestJvm() {
        Class.forName("com.fake.PlugThing")
        Class.forName("com.fake.ReqThing")
        Class.forName("com.fake.AppThing")
        assertThrows(ClassNotFoundException::class.java) { Class.forName("com.fake.Unnamed") }
    }
}
`,
		}, "java:compile-kotlin"},
		{"groovy", `groovy = "6.0.0"` + "\n", map[string]string{
			"src/main/groovy/p/G.groovy": "package p\n\nimport com.intellij.fake.Thing\n\nclass G {\n    static String describe(Thing t) { \"thing \" + (t != null) }\n}\n",
		}, "java:compile-groovy"},
		{"mixed", `kotlin = "2.4.21"` + "\n", map[string]string{
			"src/main/kotlin/p/K.kt": "package p\n\nfun describe(t: com.intellij.fake.Thing?): String = \"thing \" + (t != null)\n",
			"src/main/java/p/J.java": "package p;\n\npublic final class J {\n    public static String both(com.intellij.fake.Thing t) { return KKt.describe(t); }\n}\n",
		}, "java:compile-kotlin"},
		// A member that names no Kotlin and has no library among its dependencies: the platform has the IDE's.
		{"platform-kotlin", "", map[string]string{
			"src/main/kotlin/p/K.kt": "package p\n\nfun describe(t: com.intellij.fake.Thing?): String = \"thing \" + (t != null)\n",
		}, "java:compile-kotlin"},
		// javac alone, which saw the provided jars before: the fake platform's control.
		{"java", "", map[string]string{
			"src/main/java/p/J.java": "package p;\n\npublic final class J {\n    public static boolean has(com.intellij.fake.Thing t) { return t != null; }\n}\n",
		}, "java:compile"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "platform-kotlin" {
				needsCentral(t, "Kotlin 2.5.0 is in none of this machine's stores")
			}
			e := e.sub(t)
			dir := t.TempDir()
			manifest := filepath.Join(dir, "jk.toml")
			writeAll(t, manifest, intellijManifest(c.name, "262.1.1", repo, c.extra))
			writeAll(t, filepath.Join(dir, "src/main/resources/META-INF/plugin.xml"),
				"<idea-plugin><id>com.example."+c.name+"</id><name>"+c.name+"</name><vendor>example</vendor></idea-plugin>\n")
			for rel, text := range c.files {
				writeAll(t, filepath.Join(dir, filepath.FromSlash(rel)), text)
			}
			// compile and package (-S: no tests), then for Kotlin the tests too.
			r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
			if r.code != 0 {
				t.Fatalf("jk build -S of a %s member against a provided jar: exit %d %q\n%s", c.name, r.code, errorsOf(t, r.stdout), tail(r.stdout+r.stderr, 40))
			}
			if st := stepStatuses(t, r.stdout); rootStep(st, c.step) != "succeeded" {
				t.Errorf("%s did not run (%v)", c.step, st)
			}
			if c.name == "java" {
				providedElsewhere(t, e, dir)
			}
			if c.name == "kotlin" {
				r = e.jk(dir, "-O", "jsonl", "test")
				if r.code != 0 {
					t.Fatalf("jk test (the test compile against the provided test framework, the run in the fake IDE): exit %d %q\n%s", r.code, errorsOf(t, r.stdout), tail(r.stdout+r.stderr, 40))
				}
				if st := stepStatuses(t, r.stdout); rootStep(st, "java:compile-test-kotlin") != "succeeded" {
					t.Errorf("java:compile-test-kotlin did not run (%v)", st)
				}
				if n := passedCases(t, r.stdout); n != 2 {
					t.Errorf("jk test passed %d cases, want 2:\n%s", n, tail(r.stdout+r.stderr, 40))
				}
			}
			// The platform moves to a build whose module holds no Thing: the language's compile
			// is keyed on the provided jar, so it runs again and fails, naming Thing.
			writeAll(t, manifest, intellijManifest(c.name, "262.1.2", repo, c.extra))
			r = e.jk(dir, "-O", "jsonl", "build", "-S")
			if r.code == 0 {
				t.Fatalf("a provided jar without Thing still compiled (%v)", stepStatuses(t, r.stdout))
			}
			if errs := strings.Join(errorsOf(t, r.stdout), "\n"); !strings.Contains(errs, "Thing") {
				t.Errorf("the failed compile does not name Thing: %q\n%s", errs, tail(r.stdout+r.stderr, 30))
			}
			if st := stepStatuses(t, r.stdout); rootStep(st, c.step) != "failed" {
				t.Errorf("%s is %q after the provided jar changed, want failed (%v)", c.step, rootStep(st, c.step), st)
			}
		})
	}
}
