package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// keptPlan runs jk with args until its plan comes from the plan cache.
func keptPlan(t *testing.T, e *env, dir string, code int, args ...string) {
	t.Helper()
	// A directory written within the racy window keeps no plan that read it.
	time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond)
	var r result
	for range 4 {
		r = e.jk(dir, append([]string{"-O", "jsonl"}, args...)...)
		if r.code != code {
			t.Fatalf("jk %v: want exit %d: %s", args, code, r)
		}
		for _, ev := range events(t, r.stdout) {
			if ev["type"] == "phase" && ev["phase"] == "plan" {
				if l, _ := ev["label"].(string); strings.Contains(l, "from the plan cache") {
					return
				}
			}
		}
	}
	t.Fatalf("the plan of jk %v is never kept; jkd's plan cache said:\n%s\n%s", args, planCacheLog(e), r)
}

// TestJavaExtraTestSourcesThroughThePlanCache: whether a member has tests is read from its [java.test]
// extra-src and fixtures roots too, wherever they are. A kept plan notices the first source of an
// empty one, one that did not exist, and one a class selection had passed over.
func TestJavaExtraTestSourcesThroughThePlanCache(t *testing.T) {
	parallel(t, jvmSlots)
	for _, simple := range []bool{false, true} {
		name, layout, main, test := "traditional", "", "src/main/java/", "src/test/java/"
		if simple {
			name, layout, main, test = "simple", "layout = \"simple\"\n", "src/", "test/src/"
		}
		t.Run(name, func(t *testing.T) {
			e := javaEnv(t)
			e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
			manifest := "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n" + layout
			for _, c := range []struct{ what, table, root string }{
				{"empty", "extra-src = [\"it\"]", "it"},
				{"absent", "extra-src = [\"more/it\"]", "more/it"},
				{"outside the member", "extra-src = [\"../shared\"]", "../shared"},
				{"fixtures", "fixtures = \"helpers\"", "helpers"},
			} {
				t.Run(c.what, func(t *testing.T) {
					e := e.sub(t)
					dir := filepath.Join(t.TempDir(), "app")
					writeFile(t, filepath.Join(dir, "jk.toml"), manifest+"\n[java.test]\n"+c.table+"\n")
					writeFile(t, filepath.Join(dir, main+"A.java"), "/** A. */\npublic final class A {\n    private A() {}\n}\n")
					root := filepath.Join(dir, c.root)
					if c.what != "absent" {
						if err := os.MkdirAll(root, 0o755); err != nil {
							t.Fatal(err)
						}
					}
					if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 {
						t.Fatalf("first run: %s", r)
					}
					keptPlan(t, e, dir, 0, "test")
					writeFile(t, filepath.Join(root, "Broken.java"), "class Broken {\n")
					if r := e.jk(dir, "test"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken.java") {
						t.Errorf("the first source of %s was not compiled: %s", c.root, r)
					}
				})
			}

			t.Run("a class selection", func(t *testing.T) {
				e := e.sub(t)
				dir := t.TempDir()
				write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
				write("jk.toml", "name = \"shop\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"a\", \"b\"]\n")
				for _, m := range []string{"a", "b"} {
					write(m+"/jk.toml", "name = \""+m+"\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+layout+
						"\n[java.test]\nextra-src = [\"it\"]\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
					write(m+"/"+main+"A.java", "/** A. */\npublic final class A {\n    private A() {}\n}\n")
				}
				write("a/"+test+"FooTest.java", junitClass("FooTest", ""))
				write("b/"+test+"OtherTest.java", junitClass("OtherTest", ""))
				if err := os.MkdirAll(filepath.Join(dir, "b/it"), 0o755); err != nil {
					t.Fatal(err)
				}
				if r := firstJavaBuild(t, e, dir, "test", "-S", "FooTest"); r.code != 0 {
					t.Fatalf("first run: %s", r)
				}
				keptPlan(t, e, dir, 0, "test", "-S", "FooTest")
				write("b/it/FooTest.java", junitClass("FooTest", "throw new AssertionError(\"b runs\");"))
				if r := e.jk(dir, "test", "-S", "FooTest"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "b runs") {
					t.Errorf("a second member's new FooTest did not run: %s", r)
				}
			})
		})
	}
}

// junitClass is a JUnit class of one test whose body is body.
func junitClass(name, body string) string {
	return "import org.junit.jupiter.api.Test;\n\nclass " + name + " {\n    @Test\n    void t() {\n        " + body + "\n    }\n}\n"
}
