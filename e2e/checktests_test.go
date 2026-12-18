package e2e

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A rename's check runs the tests that use what it renamed, not the whole suite: the test
// containers the code graph links to it (a test that uses it, or uses a declaration whose body
// the rename edited), passed to the test run as a selection. Its answer says how many tests in how
// many containers passed, and that the rest did not run. Tests that do not finish inside the limit
// lead the answer with "Tests did NOT finish" and the call that runs them; never a pass.

// lastTestRun is the newest test run in dir's history: its selection's containers and its counts.
func lastTestRun(t *testing.T, e *env, dir string) (containers []string, total int, ok bool) {
	t.Helper()
	for n := 1; ; n++ {
		r := e.jk(dir, "-O", "jsonl", "history", "show", strconv.Itoa(n))
		if r.code != 0 {
			return containers, total, ok
		}
		for _, line := range strings.Split(r.stdout, "\n") {
			var rec struct {
				Type    string `json:"type"`
				Verb    string `json:"verb"`
				Request *struct {
					Tests *struct {
						Containers []string `json:"containers"`
					} `json:"tests"`
				} `json:"request"`
				Tests *struct {
					Total int `json:"total"`
				} `json:"tests"`
			}
			if json.Unmarshal([]byte(line), &rec) != nil || rec.Type != "history-record" || rec.Verb != "test" {
				continue
			}
			containers, total, ok = nil, 0, true
			if rec.Request != nil && rec.Request.Tests != nil {
				containers = rec.Request.Tests.Containers
			}
			if rec.Tests != nil {
				total = rec.Tests.Total
			}
		}
	}
}

// checkFixture is tiny with a package extra (Twice, its test, and slow when given a test that
// outlasts any limit) and a package other whose test uses nothing of extra's.
func checkFixture(t *testing.T, slow bool) string {
	dir := fixture(t, "tiny")
	writeAll(t, filepath.Join(dir, "extra", "extra.go"), "package extra\n\n// Twice is 2n.\nfunc Twice(n int) int { return 2 * n }\n")
	write(t, filepath.Join(dir, "extra", "extra_test.go"), "package extra\n\nimport \"testing\"\n\n"+
		"func TestTwice(t *testing.T) {\n\tif Twice(2) != 4 {\n\t\tt.Fatal(\"2*2\")\n\t}\n}\n")
	if slow {
		write(t, filepath.Join(dir, "extra", "slow_test.go"), "package extra\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n"+
			"func TestTwiceSlowly(t *testing.T) {\n\ttime.Sleep(10 * time.Minute)\n\tif Twice(1) != 2 {\n\t\tt.Fatal(\"2*1\")\n\t}\n}\n")
	}
	writeAll(t, filepath.Join(dir, "other", "other.go"), "package other\n\n// Three is 3.\nfunc Three() int { return 3 }\n")
	write(t, filepath.Join(dir, "other", "other_test.go"), "package other\n\nimport \"testing\"\n\n"+
		"func TestThree(t *testing.T) {\n\tif Three() != 3 {\n\t\tt.Fatal(\"3\")\n\t}\n}\n")
	return dir
}

func TestGoRenameCheckRunsTheTestsThatUseIt(t *testing.T) {
	e := newEnv(t)
	dir := checkFixture(t, false)
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	r := e.jk(dir, "code", "rename", "extra.Twice", "Double", "--check")
	if r.code != 0 || !strings.Contains(r.stdout, "Renamed extra.Twice to Double") ||
		!strings.Contains(r.stdout, " 1 test in 1 container that uses extra.Twice passed in ") ||
		!strings.Contains(r.stdout, "the rest of the suite did not run: jk test runs it.") {
		t.Fatalf("jk code rename --check: %s\n%s", r, e.jkdLogTail())
	}
	containers, total, ok := lastTestRun(t, e, dir)
	if !ok || !slices.Equal(containers, []string{"./extra"}) || total != 1 {
		t.Errorf("the check's test run: containers %v, %d tests (found %v); want ./extra alone, 1 test", containers, total, ok)
	}
}

func TestGoRenameCheckPastTheLimit(t *testing.T) {
	e := newEnv(t)
	writeAll(t, filepath.Join(e.home, "config.toml"), "[agent]\ncheck-limit = \"4s\"\n")
	dir := checkFixture(t, true)
	r := e.jk(dir, "code", "rename", "extra.Twice", "Double", "--check")
	first, _, _ := strings.Cut(strings.TrimLeft(r.stdout, "\n"), "\n")
	if r.code != 0 || !strings.HasPrefix(first, "Tests did NOT finish: the 1 test container that uses extra.Twice ran past 4 s and were cancelled (build #") ||
		!strings.HasSuffix(first, "so they verify nothing. To run them: jk test -S ./extra.") || strings.Contains(r.stdout, "passed in") {
		t.Fatalf("jk code rename --check past the limit: %s\n%s", r, e.jkdLogTail())
	}
	if b := readFile(t, filepath.Join(dir, "extra", "extra.go")); !strings.Contains(b, "func Double(") {
		t.Errorf("the rename is not kept:\n%s", b)
	}
	if containers, _, ok := lastTestRun(t, e, dir); !ok || !slices.Equal(containers, []string{"./extra"}) {
		t.Errorf("the check's test run: containers %v (found %v); want ./extra alone", containers, ok)
	}
}

func TestJavaRenameCheckRunsTheTestsThatUseIt(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/OtherTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class OtherTest {
    @Test
    void adds() {
        assertEquals(4, 2 + 2);
    }
}
`)
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "Greeter.greet", "welcome", "--check")
	if r.code != 0 || !strings.Contains(r.stdout, "Renamed Greeter.greet to welcome") ||
		!strings.Contains(r.stdout, " 2 tests in 1 container that uses Greeter.greet passed in ") {
		t.Fatalf("jk code rename --check: %s\n%s", r, e.jkdLogTail())
	}
	containers, total, ok := lastTestRun(t, e, dir)
	if !ok || !slices.Equal(containers, []string{"com.example.GreeterTest"}) || total != 2 {
		t.Errorf("the check's test run: containers %v, %d tests (found %v); want com.example.GreeterTest alone, 2 tests", containers, total, ok)
	}
}
