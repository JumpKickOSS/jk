package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sourceLib writes a jk project outside any workspace: com.example.lib:lib at version, one class
// whose name() answers word through commons-lang3 (a dependency of its own, which reaches the
// project that builds it from source), and a test that fails (never run by a consumer's jk test).
func sourceLib(t *testing.T, dir, version, word string) {
	t.Helper()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"lib\"\nversion = \""+version+"\"\n\n[java]\ngroup = \"com.example.lib\"\nversion = 25\n\n[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/example/lib/Lib.java"),
		"package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return org.apache.commons.lang3.StringUtils.trim(\" "+word+" \");\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/example/lib/LibTest.java"), `package com.example.lib;

class LibTest {
    @org.junit.jupiter.api.Test
    void neverRunByAConsumer() {
        org.junit.jupiter.api.Assertions.fail("a project built from source had its tests run");
    }
}
`)
}

// sourceApp writes a project whose main class and test use com.example.lib.Lib, declared as dep
// (the value of `lib = …` in [java.dependencies]); its test expects Lib to answer "source".
func sourceApp(t *testing.T, dir, dep string) {
	t.Helper()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nlib = "+dep+"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/example/App.java"),
		"package com.example;\n\npublic final class App {\n    public static String word() {\n        return com.example.lib.Lib.name();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/example/AppTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class AppTest {
    @Test
    void usesTheSource() {
        assertEquals("source", App.word());
    }
}
`)
}

// TestJavaPathDependency: a member depends on another jk project by path, outside its workspace.
// jk includes that project in the build (@lib), compiles and jars it through the same actions and
// cache as a member's, never runs its tests, folds its dependencies into the member's (commons-lang3
// reaches app's test run), and locks it in a section of its own. A second build is frozen and
// cached; an edit to the project's source reaches the member; with the project gone the build
// fails naming the path, and a path onto a member of the workspace says to write workspace = true.
func TestJavaPathDependency(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
	sourceLib(t, lib, "1.0.0", "source")
	sourceApp(t, app, `{ path = "../lib" }`)

	r := e.jk(app, "test")
	if r.code != 0 {
		t.Fatalf("jk test with a path dependency: %s", r)
	}
	if _, err := os.Stat(filepath.Join(lib, "target")); err == nil {
		t.Errorf("building app wrote into the path dependency's own tree (%s)", filepath.Join(lib, "target"))
	}
	lock := read(t, filepath.Join(app, "jk-lock.toml"))
	if sec := lockSection(t, lock, "@lib"); !strings.Contains(sec, "commons-lang3") {
		t.Fatalf("the lock has no section of @lib's own, with its commons-lang3:\n%s", lock)
	}
	if sec := lockSection(t, lock, "."); sec == "" || strings.Contains(sec, "com.example.lib:lib") {
		t.Errorf("app's section locks a published com.example.lib:lib, which the path dependency serves:\n%s", sec)
	}

	// Frozen and cached: nothing runs again.
	r = e.jk(app, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("a second jk test: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	libCompiled := false
	for step, status := range st {
		if status != "cached" {
			t.Errorf("a second jk test: %s is %q, want cached (%v)", step, status, st)
		}
		if strings.HasPrefix(step, "@lib ") && strings.HasSuffix(step, "java:test") {
			t.Errorf("a second jk test planned the path dependency's tests: %s (%v)", step, st)
		}
		libCompiled = libCompiled || strings.HasPrefix(step, "@lib ") && strings.HasSuffix(step, "java:compile")
	}
	if !libCompiled {
		t.Errorf("a second jk test has no compile of @lib: %v", st)
	}
	if r = e.jk(app, "lock"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml is up to date") {
		t.Fatalf("jk lock after a build: %s", r)
	}

	// The project's source is the dependency: an edit reaches app's test.
	write(t, filepath.Join(lib, "src/main/java/com/example/lib/Lib.java"),
		"package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return \"edited\";\n    }\n}\n")
	if r = e.jk(app, "test"); r.code != 4 || !strings.Contains(r.stdout+r.stderr, "usesTheSource") {
		t.Fatalf("jk test after an edit to the path dependency's source (want app's test to fail on it): %s", r)
	}

	// The project gone, the lock as it was: the build fails naming the path, before resolving.
	if err := os.Rename(lib, lib+".moved"); err != nil {
		t.Fatal(err)
	}
	r = e.jk(app, "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, `lib = { path = "../lib" }: `+lib+" is no directory") {
		t.Fatalf("jk build with the path dependency's directory gone: %s", r)
	}

	// A path onto a member of the workspace.
	ws := filepath.Join(root, "ws")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"core\", \"app\"]\n")
	writeAll(t, filepath.Join(ws, "core/jk.toml"), "name = \"core\"\n")
	writeAll(t, filepath.Join(ws, "app/jk.toml"), "name = \"app\"\n\n[java.dependencies]\ncore = { path = \"../core\" }\n")
	r = e.jk(ws, "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "names member core of this workspace: write core.workspace = true") {
		t.Fatalf("jk build with a path dependency onto a member: %s", r)
	}
}

// TestJavaSourceDependencyCycle: projects that build each other from source are a cycle, refused
// naming its members, whether it closes on the workspace's own member or between two included
// projects.
func TestJavaSourceDependencyCycle(t *testing.T) {
	e := javaEnv(t)
	cases := []struct {
		name string
		lay  func(root string) string // writes the projects, answers the one to build
		want []string
	}{
		{"back to the member", func(root string) string {
			lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
			sourceLib(t, lib, "1.0.0", "source")
			write(t, filepath.Join(lib, "jk.toml"), read(t, filepath.Join(lib, "jk.toml"))+"app = { path = \"../app\" }\n")
			sourceApp(t, app, `{ path = "../lib" }`)
			return app
		}, []string{"cycle", ". → @lib → ."}},
		{"between two included projects", func(root string) string {
			lib, lib2, app := filepath.Join(root, "lib"), filepath.Join(root, "lib2"), filepath.Join(root, "app")
			sourceLib(t, lib, "1.0.0", "source")
			write(t, filepath.Join(lib, "jk.toml"), read(t, filepath.Join(lib, "jk.toml"))+"lib2 = { path = \"../lib2\" }\n")
			writeAll(t, filepath.Join(lib2, "jk.toml"), "name = \"lib2\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.lib\"\nversion = 25\n\n[java.dependencies]\nlib = { path = \"../lib\" }\n")
			sourceApp(t, app, `{ path = "../lib" }`)
			return app
		}, []string{"cycle", "@lib → @lib2 → @lib"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			app := c.lay(t.TempDir())
			r := e.jk(app, "build")
			out := strings.ReplaceAll(r.stdout+r.stderr, "->", "→") // plain output spells the arrow so
			for _, w := range c.want {
				if r.code == 0 || !strings.Contains(out, w) {
					t.Fatalf("jk build with a cycle of source dependencies (want %q): %s", w, r)
				}
			}
		})
	}
}

// TestJavaIncludedProjectFilesSelect: a file of a project a member builds from source maps to the
// included member and its dependants, wherever a changed file is mapped to members: `jk selective
// resolve --files` (named relative to the workspace or absolute), the same with the changes git
// reports (the project in the same repository), and a fresh daemon that has planned nothing yet.
func TestJavaIncludedProjectFilesSelect(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
	sourceLib(t, lib, "1.0.0", "source")
	sourceApp(t, app, `{ path = "../lib" }`)
	libFile := filepath.Join(lib, "src/main/java/com/example/lib/Lib.java")
	selects := func(what string, args ...string) {
		t.Helper()
		r := e.jk(app, append([]string{"selective", "resolve"}, args...)...)
		if r.code != 0 || !strings.Contains(r.stdout, "@lib") || !strings.Contains(r.stdout, ".  (through @lib)") {
			t.Errorf("selective resolve of %s selects not @lib and app through it: %s", what, r)
		}
	}
	selects("a file of the included project, before any build", "--files", libFile)
	if r := e.jk(app, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	// With the tests: the included project's own never run; app's are its member's.
	if r := e.jk(app, "-O", "jsonl", "selective", "resolve", "--tests", "--files", libFile+",src/test/java/com/example/AppTest.java"); r.code != 0 ||
		strings.Contains(r.stdout, "LibTest") || !strings.Contains(r.stdout, `"member":"."`) || !strings.Contains(r.stdout, "AppTest") {
		t.Errorf("selective resolve --tests over a file of @lib and app's test: %s", r)
	}
	selects("an absolute path", "--files", libFile)
	selects("a path relative to the workspace", "--files", "../lib/src/main/java/com/example/lib/Lib.java")
	selects("its jk.toml", "--files", filepath.Join(lib, "jk.toml"))
	if r := e.jk(app, "selective", "resolve", "--files", "src/main/java/com/example/App.java"); r.code != 0 || strings.Contains(r.stdout, "@lib") {
		t.Errorf("a change in app selects @lib: %s", r)
	}

	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	writeAll(t, filepath.Join(root, ".gitignore"), "target/\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	writeAll(t, libFile, strings.Replace(read(t, libFile), "trim", "strip", 1))
	selects("an uncommitted change git reports")
	git("commit", "-q", "-am", "two")
	selects("a change since a revision", "--since", "HEAD~1")
}
