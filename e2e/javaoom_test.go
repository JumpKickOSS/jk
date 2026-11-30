package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A compile that needs more heap than the compiler was first given (a processor that asks for an
// array larger than the heap: the JVM's own OutOfMemoryError, ExitOnOutOfMemoryError's exit 3)
// runs again on a compiler twice the size (jk-java, which serves the javac pool, started again): the build is green, says so in one warning,
// the second compile had more heap than the first, and the results file carries the warning. The
// next build after a clean starts the worker at the larger size, with no retry.
func TestJavaCompileRunsAgainWithMoreHeap(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaoom")
	marker := filepath.Join(t.TempDir(), "heaps")
	src := filepath.Join(dir, "app/src/main/java/app/Main.java")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, src, strings.Replace(string(b), `"MARKER"`, strconv.Quote(marker), 1))

	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	var retries []string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		if d["code"] == "core:memory-retry" {
			if d["severity"] != "warning" {
				t.Errorf("a memory retry is a %v", d["severity"])
			}
			retries = append(retries, d["message"].(string))
		}
	}
	// The compiler is jk-java itself (the host serves the javac pool), or with
	// JK_PACK_JAVA_ONE_HOST=0 a javac worker of its own: either is what ran out and started again.
	ranOut := len(retries) == 1 && (strings.Contains(retries[0], "jk-java (pack java) ran out of memory at ") ||
		strings.Contains(retries[0], "worker java/javac ran out of memory at "))
	if !ranOut || !strings.Contains(retries[0], "; ran it again at ") {
		t.Fatalf("memory retries: %q", retries)
	}
	heaps := readHeaps(t, marker)
	if len(heaps) != 2 || heaps[1] <= heaps[0] {
		t.Fatalf("the compiler's heaps: %v, want a second larger than the first", heaps)
	}
	t.Logf("%s; heaps %d then %d MiB", retries[0], heaps[0]>>20, heaps[1]>>20)
	results, err := os.ReadFile(e.out(dir, "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(results), "ran out of memory at ") {
		t.Errorf("the results file does not carry the retry:\n%s", results)
	}

	// The daemon stops and a clean build compiles again: the compiler starts at the size that worked.
	if r := e.jk(dir, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
	if err := os.RemoveAll(e.out(dir)); err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "-O", "jsonl", "build", "--force")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	if strings.Contains(r.stdout, "core:memory-retry") {
		t.Errorf("the second build retried again:\n%s", r.stdout)
	}
	heaps = readHeaps(t, marker)
	if len(heaps) != 3 || heaps[2] < heaps[1] {
		t.Errorf("the second build's compiler heap: %v, want at least the retry's", heaps)
	}
}

func readHeaps(t *testing.T, path string) []int64 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []int64
	for _, l := range strings.Fields(string(b)) {
		n, err := strconv.ParseInt(l, 10, 64)
		if err != nil {
			t.Fatalf("%s: %q", path, l)
		}
		out = append(out, n)
	}
	return out
}
