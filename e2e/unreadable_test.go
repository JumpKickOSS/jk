package e2e

import (
	"os"
	"path/filepath"
	"runtime"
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
