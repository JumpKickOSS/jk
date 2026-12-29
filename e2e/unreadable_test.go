package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestJavaUnreadableDirectoryFailsTheBuild: a source, resource or test directory that is there and
// cannot be read fails the run with one error naming it, never a pass with what it holds left out;
// in a first build and in one whose plan and actions were kept from a build that read it. Readable
// again, it builds; one that does not exist is nothing.
func TestJavaUnreadableDirectoryFailsTheBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	e := javaEnv(t)
	dir := t.TempDir()
	write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
	write("jk.toml", "name = \"closed\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	write("src/main/java/a/A.java", "package a;\n\n/** Uses nothing of b. */\npublic final class A {\n    private A() {}\n}\n")
	write("src/main/java/b/B.java", "package b;\n\n/** Nothing uses it. */\npublic final class B {\n    private B() {}\n}\n")
	write("src/main/resources/r/x.txt", "x\n")

	// refused runs jk with rel closed and wants one error naming it.
	refused := func(rel string, args ...string) {
		t.Helper()
		closed := filepath.Join(dir, rel)
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
		r := e.jk(dir, args...)
		if err := os.Chmod(closed, 0o755); err != nil {
			t.Fatal(err)
		}
		out := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "cannot read the directory") || strings.Contains(out, "rpc error") || !strings.Contains(filepath.ToSlash(out), rel+": permission denied") {
			t.Errorf("jk %v with %s unreadable: want one error naming it: %s", args, rel, r)
		}
		if n := strings.Count(out, "permission denied"); n != 1 {
			t.Errorf("jk %v with %s unreadable: said %d times: %s", args, rel, n, r)
		}
	}
	built := func(verb string) {
		t.Helper()
		if r := firstJavaBuild(t, e, dir, verb); r.code != 0 {
			t.Fatalf("jk %s, all readable: %s", verb, r)
		}
	}

	refused("src/main/java/b", "build") // the first build
	built("build")
	for _, rel := range []string{"src/main/java/b", "src/main/java", "src/main/resources/r", "src/main/resources", "src"} {
		refused(rel, "build")
	}
	built("build")

	// Kotlin beside the Java: unreadable, its compile was left out of the plan and the build passed.
	write("src/main/kotlin/k/K.kt", "package k\n\nclass K\n")
	refused("src/main/kotlin/k", "build")
	refused("src/main/kotlin", "build")
	if err := os.RemoveAll(filepath.Join(dir, "src/main/kotlin")); err != nil {
		t.Fatal(err)
	}

	// Tests that cannot be listed are not "no tests". They do not compile, so nothing is fetched.
	write("src/test/java/t/BrokenTest.java", "package t;\n\nclass BrokenTest {\n")
	for _, rel := range []string{"src/test/java/t", "src/test/java", "src/test"} {
		refused(rel, "test")
	}
	write("src/integration/java/i/BrokenIT.java", "package i;\n\nclass BrokenIT {\n")
	refused("src/integration/java/i", "test", "-A")
}

// TestJavaUnreadableOutsideTheSourceTree: a source root outside src, test and resources (a simple
// layout's suite, an extra-src inside the module and one outside it) is an error while it cannot be
// read, whether a plan that read it was kept or not, and the error is not kept: readable again, the
// same command reads it. A directory beside them that nothing says is a suite's, such as a
// database's data, is not jk's to read.
func TestJavaUnreadableOutsideTheSourceTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	e := javaEnv(t)
	top := t.TempDir()
	dir := filepath.Join(top, "app")
	write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
	write("jk.toml", "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nlayout = \"simple\"\n\n[java.test]\nextra-src = [\"qa/src\", \"../shared-tests\"]\n")
	write("src/A.java", "/** A. */\npublic final class A {\n    private A() {}\n}\n")
	// They compile and hold no test, so nothing is fetched.
	for rel, class := range map[string]string{"test/src": "T", "integration/src": "I", "qa/src": "Q", "../shared-tests": "S"} {
		write(rel+"/"+class+".java", "/** Helper. */\nfinal class "+class+" {\n    private "+class+"() {}\n}\n")
	}
	write("pgdata/base/1", "x\n")
	chmod := func(rel string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(filepath.Join(dir, rel), mode); err != nil {
			t.Fatal(err)
		}
	}
	first := firstJavaBuild(t, e, dir, "test", "-A")
	if strings.Contains(first.stdout+first.stderr, "cannot read") {
		t.Fatalf("all readable: %s", first)
	}
	for _, c := range []struct {
		rel  string
		args []string
	}{
		{"integration/src", []string{"test", "-A"}},
		{"integration", []string{"test", "-A"}},
		{"integration/src", []string{"test", "-s", "integration"}},
		{"qa/src", []string{"test", "-A"}},
		{"qa", []string{"test", "-A"}},
		{"../shared-tests", []string{"test", "-A"}},
	} {
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, c.rel), 0o755) })
		chmod(c.rel, 0)
		for _, when := range []string{"closed", "still closed"} {
			r := e.jk(dir, c.args...)
			if out := r.stdout + r.stderr; r.code == 0 || strings.Count(out, "permission denied") != 1 ||
				!strings.Contains(filepath.ToSlash(out), filepath.Base(c.rel)+": permission denied") || strings.Contains(out, "rpc error") {
				t.Errorf("jk %v, %s %s: want one error naming it: %s", c.args, c.rel, when, r)
			}
		}
		chmod(c.rel, 0o755)
		want := first.code
		if slices.Contains(c.args, "-s") {
			want = 2 // the suite holds no test, and a run that names it alone ran none
		}
		r := e.jk(dir, c.args...)
		if strings.Contains(r.stdout+r.stderr, "permission denied") || r.code != want {
			t.Errorf("jk %v, %s readable again: want rc %d and no word of it: %s", c.args, c.rel, want, r)
		}
	}

	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "pgdata"), 0o755) })
	chmod("pgdata", 0)
	// What takes every suite says that it left the directory out, from the kept plan too; what
	// would not have read it says nothing.
	for _, c := range []struct {
		warns, code int
		args        []string
	}{
		{1, 0, []string{"test", "-A"}},
		{1, 0, []string{"test", "-A"}},
		{1, 0, []string{"-O", "jsonl", "test", "-A"}},
		{1, 0, []string{"test", "-g"}},
		{0, 0, []string{"test"}},
		{0, 2, []string{"test", "-s", "test"}}, // the suite holds no test
		{0, 0, []string{"build"}},
	} {
		r := e.jk(dir, c.args...)
		out := filepath.ToSlash(r.stdout + r.stderr)
		if n := strings.Count(out, "app/pgdata: permission denied; tests there"); r.code != c.code || n != c.warns {
			t.Errorf("jk %v beside a data directory nobody named: warned %d times, want %d and rc %d: %s", c.args, n, c.warns, c.code, r)
		}
	}
	// A source whose name shows makes it a suite, though the directory tells no more of it.
	chmod("pgdata", 0o755)
	write("pgdata/src/Shown.java", "class Shown {}\n")
	chmod("pgdata/src", 0o444)
	if r := e.jk(dir, "test", "-A"); r.code == 0 || !strings.Contains(filepath.ToSlash(r.stdout+r.stderr), "pgdata/src: permission denied") {
		t.Errorf("jk test -A beside a suite whose sources show and cannot be read: %s", r)
	}
	chmod("pgdata/src", 0o755)
	if err := os.RemoveAll(filepath.Join(dir, "pgdata/src")); err != nil {
		t.Fatal(err)
	}
	chmod("pgdata", 0)
	if r := e.jk(dir, "test", "-s", "pgdata"); r.code == 0 {
		t.Errorf("jk test -s pgdata, which cannot be read: %s", r)
	}
	// A workspace member beside the root's sources is no suite of the root: read as one, it was
	// compiled with the root's tests.
	manifest, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write("tools/jk.toml", "name = \"tools\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nlayout = \"simple\"\n")
	write("tools/src/Broken.java", "class Broken {\n")
	write("jk.toml", string(manifest)+"\n[workspace]\nmembers = [\".\", \"tools\"]\n")
	if r := e.jk(dir, "test", "-A", "-m", "app"); r.code != first.code || strings.Contains(r.stdout+r.stderr, "Broken") {
		t.Errorf("jk test -A at a root compiled its member's sources: %s", r)
	}
	write("jk.toml", string(manifest))
	if err := os.RemoveAll(filepath.Join(dir, "tools")); err != nil {
		t.Fatal(err)
	}

	// Readable and holding sources, it is a suite: that it was none was not kept.
	chmod("pgdata", 0o755)
	write("pgdata/src/Broken.java", "class Broken {\n")
	chmod("pgdata", 0)
	if r := e.jk(dir, "test", "-A"); strings.Contains(r.stdout+r.stderr, "Broken") {
		t.Errorf("closed: %s", r)
	}
	chmod("pgdata", 0o755)
	if r := e.jk(dir, "test", "-A"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken") {
		t.Errorf("jk test -A with a suite that became readable did not compile it: %s", r)
	}
}
