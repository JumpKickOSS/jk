package javapack_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
)

// TestJavaBesideGroovyAndScala proves the Java in the folders of the languages compiled jointly with
// it is the member's as src/main/java's is (Gradle's groovy and scala plugins, gmavenplus and
// scala-maven-plugin compile it): its classes are in the jar, its tests run, and an edit of it is
// built. It was dropped under a green build. No Groovy or Scala lies here, so no compiler is fetched.
func TestJavaBesideGroovyAndScala(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	class := func(name, value string) string {
		return "package com.example;\n\npublic class " + name + " {\n    public static String value() { return \"" + value + "\"; }\n}\n"
	}
	test := func(name, of, want string) string {
		return "package com.example;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\nclass " + name +
			" {\n    @Test\n    void value() { assertEquals(\"" + want + "\", " + of + ".value()); }\n}\n"
	}
	write(t, filepath.Join(dir, "src/main/groovy/com/example/InGroovy.java"), class("InGroovy", "g"))
	write(t, filepath.Join(dir, "src/main/scala/com/example/InScala.java"), class("InScala", "s"))
	write(t, filepath.Join(dir, "src/test/groovy/com/example/InGroovyTest.java"), test("InGroovyTest", "InGroovy", "g"))
	write(t, filepath.Join(dir, "src/test/scala/com/example/InScalaTest.java"), test("InScalaTest", "InScala", "s"))
	out := filepath.Join(t.TempDir(), "out")
	b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran", "jar": "ran"})
	if n := len(b.cases()); n != 4 {
		t.Errorf("%d test cases, want GreeterTest's 2 and one in each language's folder: %v", n, b.cases())
	}
	for jar, ext := range map[string]string{"app-0.1.0-SNAPSHOT.jar": ".class", "app-0.1.0-SNAPSHOT-sources.jar": ".java"} {
		files := jarFiles(t, out, jar)
		for _, want := range []string{"com/example/InGroovy", "com/example/InScala"} {
			if !slices.Contains(files, want+ext) {
				t.Errorf("%s holds %v, not %s", jar, files, want+ext)
			}
		}
	}
	if said := notCompiled(b.plan.Diagnostics); len(said) != 0 {
		t.Errorf("a compiled source is said not to be: %v", said)
	}

	write(t, filepath.Join(dir, "src/main/scala/com/example/InScala.java"), class("InScala", "edited"))
	write(t, filepath.Join(dir, "src/test/scala/com/example/InScalaTest.java"), test("InScalaTest", "InScala", "edited"))
	did, _ = b.build()
	expect(t, "after an edit", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran", "jar": "ran"})
}

// TestJavaSaysWhatNothingCompiles proves a source in a member's folders that no compile takes is
// said, not dropped: Java beside Kotlin, which Gradle leaves out too, and Kotlin in a folder
// outside the member, which is compiled for its Java alone; and tests in a folder of src that is
// no suite's. A folder [java.build] extra-src names is compiled, so its
// Java is not said.
func TestJavaSaysWhatNothingCompiles(t *testing.T) {
	java := "package com.example;\n\npublic class Beside {}\n"
	for _, c := range []struct {
		name, toml string
		files      map[string]string
		want       []string
	}{
		{"java beside kotlin", "", map[string]string{
			"src/main/kotlin/com/example/Beside.java":     java,
			"src/test/kotlin/com/example/BesideTest.java": strings.ReplaceAll(java, "Beside", "BesideTest"),
		}, []string{
			"src/main/kotlin/com/example/Beside.java is not compiled: Java is compiled from src/main/java. Move it there, or name the folder in [java.build] extra-src",
			"src/test/kotlin/com/example/BesideTest.java is not compiled: Java is compiled from src/test/java. Move it there, or name the folder in [java.test] extra-src",
		}},
		{"named in extra-src", "\n[java.build]\nextra-src = [\"src/main/kotlin\"]\n", map[string]string{
			"src/main/kotlin/com/example/Beside.java": java,
		}, nil},
		{"kotlin in extra-src outside the member", "\n[java.build]\nextra-src = [\"../more\"]\n", map[string]string{
			"../more/com/example/One.kt":      "package com.example\nclass One\n",
			"../more/com/example/Two.kt":      "package com.example\nclass Two\n",
			"../more/com/example/Beside.java": java,
		}, []string{
			"../more/com/example/One.kt and 1 more Kotlin file are not compiled: Kotlin is compiled from src/main/kotlin alone. Move them there",
		}},
		{"tests no suite has", "", map[string]string{
			"src/int.test/java/com/example/OneTest.java": suiteTest("OneTest", true),
			"src/int.test/java/com/example/TwoTest.java": suiteTest("TwoTest", true),
			"src/e2e/com/example/AtTheRootTest.java":     suiteTest("AtTheRootTest", true),
			"src/e2e/com/example/Helper.java":            java,
			"src/it/project/pom.xml":                     "<project/>",
			"src/it/project/src/test/java/ATest.java":    suiteTest("ATest", true),
			"src/test/resources/Template.java":           suiteTest("Template", true),
			"src/smokeTest/java/com/example/STest.java":  suiteTest("STest", true),
		}, []string{
			"src/e2e/com/example/AtTheRootTest.java is a test that nothing runs: a suite's are in src/<suite>/java (kotlin, groovy, scala), its name of letters, digits, - and _, a letter first. Move it there, or name the folder in [java.test] extra-src",
			"src/int.test/java/com/example/OneTest.java and 1 more in src/int.test are tests that nothing runs: a suite's are in src/<suite>/java (kotlin, groovy, scala), its name of letters, digits, - and _, a letter first. Move them there, or name the folder in [java.test] extra-src",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			for p, body := range c.files {
				write(t, filepath.Join(dir, p), body)
			}
			b := newBuilder(t, f, dir)
			b.build()
			said := notCompiled(b.plan.Diagnostics)
			if len(said) != len(c.want) {
				t.Fatalf("said %q, want %q", said, c.want)
			}
			for i, w := range c.want {
				if !strings.HasSuffix(said[i], w) {
					t.Errorf("said %q, want %q", said[i], w)
				}
			}
		})
	}
}

// notCompiled is what the plan warns that nothing compiles, sorted.
func notCompiled(diags []pack.PackDiagnostic) []string {
	var out []string
	for _, d := range diags {
		if d.Code == "java:not-compiled" && d.Severity == "warning" {
			out = append(out, d.Message)
		}
	}
	slices.Sort(out)
	return out
}

// jarFiles are the names of the files in the jar named name under out.
func jarFiles(t *testing.T, out, name string) []string {
	t.Helper()
	z := openJar(t, out, name)
	defer z.Close()
	var files []string
	for _, f := range z.File {
		files = append(files, f.Name)
	}
	return files
}
