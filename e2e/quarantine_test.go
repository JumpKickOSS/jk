package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/quarantine"
)

// A Java test class that fails and then passes with nothing changed is flaky: the run says it
// passed on a re-run; the second time in its window it is quarantined, after which its failures
// no longer fail a run; jk flaky lists, tracks and releases it; --quarantined runs it alone.
// The class reads a switch file in the member's output tree, which no key holds (as the time of
// day or a race would not be).
func TestJavaQuarantine(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/ShakyTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertFalse;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class ShakyTest {
    @Test
    void dependsOnTheWeather() {
        assertFalse(Files.exists(Path.of("target", "flaky-switch")), "it rained");
    }
}
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	sw := filepath.Join(dir, "target", "flaky-switch")
	rain := func(on bool) {
		t.Helper()
		if on {
			write(t, sw, "")
		} else if err := os.Remove(sw); err != nil {
			t.Fatal(err)
		}
	}
	flip := func(round int) result {
		t.Helper()
		// Another round is another key: a green run under the last one is in the cache.
		write(t, filepath.Join(dir, "src/test/java/com/example/Round"+strconv.Itoa(round)+"Test.java"),
			"package com.example;\n\nclass Round"+strconv.Itoa(round)+"Test {\n    @org.junit.jupiter.api.Test\n    void ok() {}\n}\n")
		rain(true)
		if r := e.jk(dir, "test"); r.code == 0 {
			t.Fatalf("round %d: the red run passed: %s", round, r)
		}
		rain(false)
		r := e.jk(dir, "test")
		if r.code != 0 {
			t.Fatalf("round %d: the green run: %s", round, r)
		}
		if !strings.Contains(r.stdout+r.stderr, "passed on a re-run with no input changed") {
			t.Errorf("round %d: no re-run warning:\n%s", round, r)
		}
		// A red suite runs again whole: no class that passed is left out of the green run.
		if strings.Contains(r.stdout+r.stderr, "not run again") {
			t.Errorf("round %d: classes that passed were left out:\n%s", round, r)
		}
		return r
	}
	flip(1)
	if _, err := os.Stat(quarantine.Path(dir)); err == nil {
		t.Fatal("quarantined after one re-run pass (the policy is two)")
	}
	if r := e.jk(dir, "flaky"); r.code != 0 || !strings.Contains(r.stdout, "ShakyTest") || !strings.Contains(r.stdout, "R") {
		t.Errorf("jk flaky after one re-run pass: %s", r)
	}
	// The second at a release's checkout, whose tree jk leaves as the tag has it: the re-run is said
	// and counted, and the next one off the tag quarantines.
	git := gitOrSkip(t)
	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/TaggedTest.java"), "package com.example;\n\nclass TaggedTest {}\n")
	formGit(t, git, dir, "init", "-q")
	commitAll(t, git, dir, "Release")
	formGit(t, git, dir, "tag", "v0.1.0")
	rain(true)
	if r := e.jk(dir, "test"); r.code == 0 {
		t.Fatalf("the red run at the tag passed: %s", r)
	}
	rain(false)
	if r := e.jk(dir, "test"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "passed on a re-run with no input changed") {
		t.Fatalf("the green run at the tag: %s", r)
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("jk test at the tag changed the checkout:\n%s", st)
	}
	formGit(t, git, dir, "tag", "-d", "v0.1.0")
	// Nor does the build of jk release quarantine, before its tag is there: the release would stop
	// at the file.
	formGit(t, git, dir, "config", "user.name", "Ada")
	formGit(t, git, dir, "config", "user.email", "ada@example.invalid")
	write(t, filepath.Join(dir, "src/test/java/com/example/CutTest.java"), "package com.example;\n\nclass CutTest {}\n")
	commitAll(t, git, dir, "To release")
	rain(true)
	if r := e.jk(dir, "release", "--no-push"); r.code == 0 {
		t.Fatalf("the red release passed: %s", r)
	}
	rain(false)
	if r := e.jk(dir, "release", "--no-push"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "passed on a re-run with no input changed") {
		t.Fatalf("the green release: %s", r)
	}
	if r := e.jk(dir, "release", "--undo"); r.code != 0 {
		t.Fatalf("jk release --undo: %s", r)
	}
	r := flip(2)
	if !strings.Contains(r.stdout+r.stderr, "quarantined com.example.ShakyTest") {
		t.Errorf("the second re-run pass does not say it quarantined:\n%s", r)
	}
	q, err := quarantine.Read(dir)
	if err != nil || len(q.Entries) != 1 || q.Entries[0].Container != "com.example.ShakyTest" || q.Entries[0].Member != "." {
		t.Fatalf("quarantine %+v %v", q, err)
	}

	write(t, filepath.Join(dir, "src/test/java/com/example/Round3Test.java"), "package com.example;\n\nclass Round3Test {}\n")
	rain(true)
	r = e.jk(dir, "test")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "quarantined flaky test failed, not your change: com.example.ShakyTest") {
		t.Fatalf("a quarantined failure fails the run, or does not say so: %s", r)
	}
	if res := readFile(t, filepath.Join(dir, "target", "jk-results.md")); !strings.Contains(res, "quarantined flaky test failed") {
		t.Errorf("results file:\n%s", res)
	}
	if r := e.jk(dir, "flaky"); r.code != 0 || !strings.Contains(r.stdout, "quarantined since") {
		t.Errorf("jk flaky: %s", r)
	}
	if r := e.jk(dir, "flaky", "issue", "ShakyTest", "PROJ-88", "https://issues.example/PROJ-88"); r.code != 0 {
		t.Errorf("jk flaky issue: %s", r)
	}
	if b := readFile(t, quarantine.Path(dir)); !strings.Contains(b, `issue = "PROJ-88"`) || !strings.Contains(b, `issue-url = "https://issues.example/PROJ-88"`) {
		t.Errorf("the issue is not in the file:\n%s", b)
	}
	r = e.jk(dir, "-O", "jsonl", "test", "--quarantined")
	var ran []string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "test-case" {
			continue
		}
		res, _ := ev["result"].(map[string]any)
		test, _ := res["test"].(map[string]any)
		c, _ := test["container"].([]any)
		if len(c) > 0 {
			ran = append(ran, c[0].(string))
		}
	}
	if r.code != 0 || len(ran) != 1 || ran[0] != "com.example.ShakyTest" {
		t.Errorf("--quarantined ran %v: %s", ran, r)
	}
	if r := e.jk(dir, "flaky", "release", "com.example.ShakyTest"); r.code != 0 || !strings.Contains(r.stdout, "released com.example.ShakyTest") {
		t.Errorf("jk flaky release: %s", r)
	}
	if _, err := os.Stat(quarantine.Path(dir)); err == nil {
		t.Error("released, and the file is still there")
	}
	if r := e.jk(dir, "test"); r.code == 0 {
		t.Errorf("released, and its failure still does not fail the run: %s", r)
	}
	if r := e.jk(dir, "flaky", "show", "ShakyTest"); !strings.Contains(r.stdout, "|") {
		t.Errorf("the release is not in the history: %s", r)
	}
	rain(false)
	if r := e.jk(dir, "test", "--quarantined"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "nothing is in quarantine") {
		t.Errorf("--quarantined with nothing in quarantine: %s", r)
	}
}
