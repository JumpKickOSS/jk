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
				{"holding a link to itself", "extra-src = [\"it\"]", "it"},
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
					if c.what == "holding a link to itself" {
						if err := os.Symlink(root, filepath.Join(root, "self")); err != nil {
							t.Skipf("no links here: %v", err)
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

// TestJavaSimpleLayoutBesideNonASCII: a directory beside the sources whose name the locale cannot
// spell, composed or decomposed, is no suite and no failure, and the plan beside it is kept.
func TestJavaSimpleLayoutBesideNonASCII(t *testing.T) {
	parallel(t, jvmSlots)
	for _, c := range []struct {
		name   string
		locale []string
		linked string // what is reached through a link: the project, or a member of it
	}{
		{"C", []string{"LC_ALL=C"}, ""},
		{"no locale", nil, ""}, // a test's environment holds no LANG and no LC_
		{"UTF-8", []string{"LC_ALL=C.UTF-8"}, ""},
		{"through a link", nil, "project"},
		{"a member through a link", nil, "member"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := javaEnv(t)
			e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
			e.vars = append(e.vars, c.locale...)
			at := t.TempDir()
			dir := at
			write := func(rel, body string) { writeFile(t, filepath.Join(at, rel), body) }
			link := func(from string) {
				if err := os.Symlink(at, from); err != nil {
					t.Skipf("no links here: %v", err)
				}
			}
			switch c.linked {
			case "project":
				dir = filepath.Join(t.TempDir(), "link")
				link(dir)
			case "member":
				dir = t.TempDir()
				writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\"]\n")
				link(filepath.Join(dir, "app"))
			}
			write("jk.toml", "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nlayout = \"simple\"\n")
			write("src/A.java", "/** A. */\npublic final class A {\n    private A() {}\n}\n")
			write("donn\u00e9es/src/notes.txt", "x\n")
			write("re\u0301sume\u0301s/src/notes.txt", "x\n")
			for _, args := range [][]string{{"build"}, {"test"}, {"test", "-A"}} {
				if r := firstJavaBuild(t, e, dir, args...); r.code != 0 {
					t.Fatalf("jk %v: %s", args, r)
				}
				keptPlan(t, e, dir, 0, args...)
			}
			write("perf/src/Broken.java", "class Broken {\n")
			if r := e.jk(dir, "test", "-A"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken.java") {
				t.Errorf("a suite made beside them was not compiled: %s", r)
			}
		})
	}
}

// TestJavaSuiteCreatedLaterMixed: in a workspace of two packs, an answer that knows no such suite
// is kept like any other, by the daemon and across a restart, and starts no host; the suite is
// noticed once it is there, whichever selection runs it.
func TestJavaSuiteCreatedLaterMixed(t *testing.T) {
	parallel(t, jvmSlots)
	needNode(t)
	for _, c := range []struct{ name, layout, main, test, suite string }{
		{"traditional", "", "src/main/java/", "src/test/java/", "src/perf/java/"},
		{"simple", "layout = \"simple\"\n", "src/", "test/src/", "perf/src/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := javaEnv(t)
			e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
			dir := t.TempDir()
			write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
			write("jk.toml", "name = \"shop\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"a\", \"b\", \"web\"]\n")
			for _, m := range []string{"a", "b"} {
				write(m+"/jk.toml", "name = \""+m+"\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+c.layout+
					"\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
				write(m+"/"+c.main+"A.java", "/** A. */\npublic final class A {\n    private A() {}\n}\n")
				write(m+"/"+c.test+"ATest.java", junitClass("ATest", ""))
			}
			write("web/jk.toml", "name = \"web\"\npack = \"node\"\n\n[node]\nversion = 18\n")
			write("web/package.json", `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "test": "node --test" } }`+"\n")
			write("web/package-lock.json", `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }`+"\n")
			write("web/test/web.test.mjs", "import test from \"node:test\";\ntest(\"passes\", () => {});\n")

			// kept runs jk test with args until the Java pack's plan comes from the cache. The node
			// pack keeps none, so the plan's label does not say it; jkd's log does.
			asked := func() int { return strings.Count(planCacheLog(e), "pack java: plan/actions not ") }
			kept := func(code int, args ...string) {
				t.Helper()
				time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond)
				for range 4 {
					before := asked()
					r := e.jk(dir, append([]string{"test"}, args...)...)
					if r.code != code {
						t.Fatalf("jk test %v: want exit %d: %s", args, code, r)
					}
					if asked() == before {
						return
					}
				}
				t.Fatalf("the plan of jk test %v is never kept; jkd's plan cache said:\n%s", args, planCacheLog(e))
			}
			restart := func() {
				t.Helper()
				if r := e.jk(dir, "daemon", "stop"); r.code != 0 {
					t.Fatalf("daemon stop: %s", r)
				}
			}
			named, all, guard := []string{"-s", "perf"}, []string{"-A"}, []string{"-g"}
			routes := [][]string{named, all, guard}
			if r := firstJavaBuild(t, e, dir, "test", "-A"); r.code != 0 {
				t.Fatalf("first run: %s", r)
			}
			for _, stopped := range []bool{false, true} {
				kept(2, named...)
				kept(0, all...)
				kept(0, guard...)
				if stopped {
					restart()
					before, started := asked(), hostStarts(e)
					if r := e.jk(dir, append([]string{"test"}, named...)...); r.code != 2 || !strings.Contains(r.stdout+r.stderr, "unknown test suite perf") {
						t.Errorf("after a restart: want the suite refused: %s", r)
					}
					if asked() != before || hostStarts(e) != started {
						t.Errorf("after a restart the refusal asked the host; jkd's plan cache said:\n%s", planCacheLog(e))
					}
					restart()
				}
				write("a/"+c.suite+"Broken.java", "class Broken {\n")
				for _, args := range routes {
					if r := e.jk(dir, append([]string{"test"}, args...)...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken.java") {
						t.Errorf("jk test %v (daemon restarted: %v) did not compile the new suite: %s", args, stopped, r)
					}
				}
				if err := os.RemoveAll(filepath.Join(dir, "a", strings.SplitAfter(c.suite, "perf")[0])); err != nil {
					t.Fatal(err)
				}
			}

			// One member has the suite, the other gets it.
			write("a/"+c.suite+"FlowTest.java", junitClass("FlowTest", ""))
			kept(0, named...)
			write("b/"+c.suite+"Broken.java", "class Broken {\n")
			if r := e.jk(dir, append([]string{"test"}, named...)...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken.java") {
				t.Errorf("a second member's new suite was not compiled: %s", r)
			}
		})
	}
}

// junitClass is a JUnit class of one test whose body is body.
func junitClass(name, body string) string {
	return "import org.junit.jupiter.api.Test;\n\nclass " + name + " {\n    @Test\n    void t() {\n        " + body + "\n    }\n}\n"
}
