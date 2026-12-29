package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestJavaSuitesInOtherLanguages: a suite in Kotlin, Groovy or Scala, and test sources of those
// languages in a folder [java.test] extra-src names, are compiled and run as the default suite's
// are: a failing test fails the run that asks for it. A suite of which nothing ran is never a pass.
func TestJavaSuitesInOtherLanguages(t *testing.T) {
	e := langEnv(t)
	const manifest = "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"
	const junit = "\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n"
	const kotlin = "kotlin = \"2.4.21\"\n"
	kt := func(class, equal string) string {
		return "package app\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass " + class + " {\n    @Test\n    fun reads() {\n        assertEquals(" + equal + ")\n    }\n}\n"
	}
	java := strings.ReplaceAll(strings.ReplaceAll(kt("PlainTest", "7, App.N"), "import org.junit.jupiter.api.Assertions.assertEquals", "import static org.junit.jupiter.api.Assertions.assertEquals;"), "\nimport org.junit.jupiter.api.Test\n", "\nimport org.junit.jupiter.api.Test;\n")
	java = strings.NewReplacer("package app\n", "package app;\n", "fun reads", "void reads", "App.N)", "App.N);").Replace(java)
	for _, c := range []struct {
		name, pin, table, test, file, body string
		central                            bool
	}{
		{"Kotlin", kotlin, "", "src/test/java/app/PlainTest.java", "src/e2e/kotlin/app/DeepTest.kt", kt("DeepTest", "8, App.N"), false},
		{"Kotlin in the default suite too", kotlin, "", "src/test/kotlin/app/PlainTest.kt", "src/e2e/kotlin/app/DeepTest.kt", kt("DeepTest", "8, App.N"), false},
		{"Kotlin, simple layout", kotlin + "layout = \"simple\"\n", "", "test/src/app/PlainTest.java", "e2e/src/app/DeepTest.kt", kt("DeepTest", "8, App.N"), false},
		{"Kotlin in extra-src", kotlin, "\n[java.test]\nextra-src = [\"src/e2e\"]\n", "src/test/java/app/PlainTest.java", "src/e2e/kotlin/app/DeepTest.kt", kt("DeepTest", "8, App.N"), false},
		{"Groovy", "groovy = \"6.0.0\"\n", "", "src/test/java/app/PlainTest.java", "src/e2e/groovy/app/DeepTest.groovy", "package app\n\nimport org.junit.jupiter.api.Test\nimport static org.junit.jupiter.api.Assertions.assertEquals\n\nclass DeepTest {\n    @Test\n    void reads() {\n        assertEquals(8, App.N)\n    }\n}\n", false},
		{"Scala", "scala = \"3.10.1\"\n", "", "src/test/java/app/PlainTest.java", "src/e2e/scala/app/DeepTest.scala", "package app\n\nimport org.junit.jupiter.api.Test\nimport org.junit.jupiter.api.Assertions.assertEquals\n\nclass DeepTest {\n  @Test def reads(): Unit = assertEquals(8, App.N)\n}\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.central {
				needsCentral(t, "Scala 3.10.1's resolve lists scala3-interfaces' versions, a listing none of this machine's stores holds")
			}
			e := e.sub(t)
			dir := t.TempDir()
			main, plain := "src/main/java/app/App.java", java
			if strings.Contains(c.pin, "simple") {
				main = "src/app/App.java"
			}
			if strings.HasSuffix(c.test, ".kt") {
				plain = kt("PlainTest", "7, App.N")
			}
			writeTree(t, dir, map[string]string{
				"jk.toml": manifest + c.pin + c.table + junit,
				main:      "package app;\n\npublic class App {\n    public static final int N = 7;\n}\n",
				c.test:    plain,
				c.file:    c.body,
			})
			args := []string{"-O", "jsonl", "test", "-s", "e2e"}
			if c.table != "" {
				args = args[:3] // the folder is the default suite's
			}
			r := e.jk(dir, args...)
			if failed := failedContainers(t, r.stdout); r.code != 4 || !slices.Equal(failed, []string{"app.DeepTest"}) {
				t.Fatalf("jk %v: exit %d, failed %v, want 4 and DeepTest: %q\n%s", args, r.code, failed, errorsOf(t, r.stdout), tail(r.stdout+r.stderr, 30))
			}
			write(t, dir+"/"+c.file, strings.Replace(c.body, "8, App.N", "7, App.N", 1))
			r = e.jk(dir, "-O", "jsonl", "test", "-A")
			if n := passedCases(t, r.stdout); r.code != 0 || n != 2 {
				t.Errorf("jk test -A: exit %d, %d passed, want 2: %q\n%s", r.code, n, errorsOf(t, r.stdout), tail(r.stdout+r.stderr, 30))
			}
		})
	}
	t.Run("a suite of which nothing ran", func(t *testing.T) {
		e := e.sub(t)
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{
			"jk.toml":                          manifest + junit,
			"src/main/java/app/App.java":       "package app;\n\npublic class App {\n    public static final int N = 7;\n}\n",
			"src/test/java/app/PlainTest.java": java,
			"src/e2e/java/app/Helper.java":     "package app;\n\nclass Helper {}\n",
		})
		r := e.jk(dir, "-O", "jsonl", "test", "-s", "e2e")
		if errs := errorsOf(t, r.stdout); r.code == 0 || !slices.ContainsFunc(errs, func(m string) bool { return strings.Contains(m, "suite e2e") }) {
			t.Errorf("exit %d, %q, want a failure that names the suite", r.code, errs)
		}
	})
}

// failedContainers are the containers of a run's failed cases.
func failedContainers(t *testing.T, stdout string) []string {
	t.Helper()
	var out []string
	for _, ev := range events(t, stdout) {
		res, ok := ev["result"].(map[string]any)
		if !ok || ev["type"] != "test-case" || res["outcome"] != "failed" {
			continue
		}
		test, _ := res["test"].(map[string]any)
		container, _ := test["container"].([]any)
		if len(container) > 0 {
			out = append(out, container[0].(string))
		}
	}
	return out
}
