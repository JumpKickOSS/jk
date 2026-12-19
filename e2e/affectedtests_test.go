package e2e

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The affected tests' answer names each test as a test selection takes it: an agent (the
// affected_tests tool, `jk selective resolve --tests`) hands those containers to a test run
// verbatim, and the run runs the tests. A test file that declares a helper type beside its test
// functions is still named as its runner addresses it, never by the helper.

// affectedContainers are the test containers `jk selective resolve --tests` names for files.
func affectedContainers(t *testing.T, e *env, dir string, files ...string) []string {
	t.Helper()
	r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--tests", "--files", strings.Join(files, ","))
	if r.code != 0 {
		t.Fatalf("jk selective resolve: %s", r)
	}
	var out []string
	for _, line := range strings.Split(r.stdout, "\n") {
		var rec struct {
			Type  string `json:"type"`
			Tests []struct {
				Container string `json:"container"`
			} `json:"tests"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil || rec.Type != "affected" {
			continue
		}
		for _, x := range rec.Tests {
			out = append(out, x.Container)
		}
	}
	return out
}

func TestGoAffectedTestsRunAsNamed(t *testing.T) {
	e := newEnv(t)
	dir := checkFixture(t, false)
	// The test file declares a helper type whose method uses Twice: the edit reaches the test
	// through the helper. A test in the member's own directory uses Twice too.
	write(t, filepath.Join(dir, "extra", "extra_test.go"), "package extra\n\nimport \"testing\"\n\n"+
		"type twicer struct{ n int }\n\nfunc (w twicer) get() int { return Twice(w.n) }\n\n"+
		"func TestTwice(t *testing.T) {\n\tif (twicer{2}).get() != 4 {\n\t\tt.Fatal(\"2*2\")\n\t}\n}\n")
	write(t, filepath.Join(dir, "root.go"), "// Package tiny is the module's root.\npackage tiny\n")
	write(t, filepath.Join(dir, "root_test.go"), "package tiny\n\nimport (\n\t\"testing\"\n\n\t\"example.com/tiny/extra\"\n)\n\n"+
		"func TestRoot(t *testing.T) {\n\tif extra.Twice(3) != 6 {\n\t\tt.Fatal(\"2*3\")\n\t}\n}\n")
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	containers := affectedContainers(t, e, dir, "extra/extra.go")
	slices.Sort(containers)
	if !slices.Equal(containers, []string{"./.", "./extra"}) {
		t.Fatalf("affected containers for extra/extra.go: %v, want [./. ./extra]\n%s", containers, e.jkdLogTail())
	}
	// Handed to a test run verbatim, they run both tests and nothing else.
	r := e.jk(dir, "test", "-S", strings.Join(containers, ","))
	got, total, ok := lastTestRun(t, e, dir)
	if r.code != 0 || !ok || total != 2 {
		t.Fatalf("jk test -S %s: containers %v, %d tests (found %v), want TestTwice and TestRoot\n%s", strings.Join(containers, ","), got, total, ok, r)
	}
	// So does the verb that runs the answer itself.
	r = e.jk(dir, "selective", "run", "test", "--tests", "--files", "extra/extra.go")
	got, total, ok = lastTestRun(t, e, dir)
	slices.Sort(got)
	if r.code != 0 || !ok || total != 2 || !slices.Equal(got, containers) {
		t.Fatalf("jk selective run test --tests: containers %v, %d tests (found %v), want %v and 2 tests\n%s", got, total, ok, containers, r)
	}
}

func TestJavaAffectedTestsRunAsNamed(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	containers := affectedContainers(t, e, dir, "src/main/java/com/example/Greeter.java")
	if !slices.Equal(containers, []string{"com.example.GreeterTest"}) {
		t.Fatalf("affected containers for Greeter.java: %v, want [com.example.GreeterTest]\n%s", containers, e.jkdLogTail())
	}
	r := e.jk(dir, "test", "-S", strings.Join(containers, ","))
	got, total, ok := lastTestRun(t, e, dir)
	if r.code != 0 || !ok || total != 2 {
		t.Fatalf("jk test -S %s: containers %v, %d tests (found %v), want GreeterTest's 2\n%s", strings.Join(containers, ","), got, total, ok, r)
	}
}
