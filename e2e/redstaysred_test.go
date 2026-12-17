package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// caseOutcomes reads a -O jsonl run's test cases: each case's outcome by its class and name, and
// how many were replayed rather than run.
func caseOutcomes(t *testing.T, out string) (outcomes map[string]string, replayed int) {
	t.Helper()
	outcomes = map[string]string{}
	for _, ev := range events(t, out) {
		if ev["type"] != "test-case" {
			continue
		}
		res, _ := ev["result"].(map[string]any)
		test, _ := res["test"].(map[string]any)
		c, _ := test["container"].([]any)
		if len(c) == 0 {
			continue
		}
		name, _ := test["case"].(string)
		outcome, _ := res["outcome"].(string)
		outcomes[c[0].(string)+"#"+name] = outcome
		if jnum(res["replayedFrom"]) > 0 {
			replayed++
		}
	}
	return outcomes, replayed
}

// A red Java suite stays red until what failed passes in a run that runs it:
//
//   - Run again with nothing changed, it runs whole. A class that fails on what another left in
//     their JVM (a system property) never runs alone, where it would pass: 0.73.0 left the class
//     that passed out and ran the failed one alone, and jk test went green while jk test --rerun
//     failed.
//   - A jk test --rerun that goes red after a green result was stored makes the key red: the next
//     jk test runs rather than answering green from the cache (0.73.0 answered green and left the
//     failed class out of its report).
func TestJavaRedStaysRed(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	src := func(rel, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, rel), body)
	}
	test := func(name, body string) {
		t.Helper()
		src("src/test/java/com/example/"+name+".java", `package com.example;

import static org.junit.jupiter.api.Assertions.*;

import java.nio.file.*;
import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void check() throws Exception {
        `+body+`
    }
}
`)
	}
	if err := os.Remove(filepath.Join(dir, "src/test/java/com/example/GreeterTest.java")); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "jk.toml")
	write(t, manifest, readFile(t, manifest)+"\n[test]\nworkers = 1\n")
	// Each class fails on what the other left in their one JVM ([test] workers = 1), so whichever
	// runs second fails and passes alone, in any class order (a runner may start either first).
	for _, name := range []string{"ATest", "BTest"} {
		test(name, `assertNull(System.getProperty("polluted"), "a class before me in this JVM set it");
        System.setProperty("polluted", "`+name+`");`)
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for i, what := range []string{"first jk test", "jk test again, nothing changed", "jk test a third time"} {
		r := e.jk(dir, "-O", "jsonl", "test")
		got, replayed := caseOutcomes(t, r.stdout)
		a, b := got["com.example.ATest#check()"], got["com.example.BTest#check()"]
		if r.code != 4 || len(got) != 2 || (a == "failed") == (b == "failed") || a == "" || b == "" || replayed != 0 {
			t.Fatalf("%s (%d): exit %d, cases %v, %d replayed: want exit 4, both run, one failed, nothing replayed\n%s", what, i, r.code, got, replayed, tail(r.stdout, 30))
		}
	}

	// Green and stored; then red under the same key through what the key does not hold (a file
	// left under the build output, which a test reads).
	test("ATest", `assertTrue(true);`)
	test("ShakyTest", `assertFalse(Files.exists(Path.of("target", "rain")), "it rained");`)
	if r := e.jk(dir, "-O", "jsonl", "test"); r.code != 0 {
		t.Fatalf("green: %s", r)
	}
	src("target/rain", "")
	if r := e.jk(dir, "-O", "jsonl", "test", "--rerun"); r.code != 4 {
		t.Fatalf("jk test --rerun with rain: exit %d, want 4\n%s", r.code, tail(r.stdout, 30))
	}
	r := e.jk(dir, "-O", "jsonl", "test")
	got, _ := caseOutcomes(t, r.stdout)
	if r.code != 4 || got["com.example.ShakyTest#check()"] != "failed" {
		t.Fatalf("jk test after a red --rerun: exit %d, cases %v: want exit 4, ShakyTest failed\n%s", r.code, got, tail(r.stdout, 30))
	}
	if err := os.Remove(filepath.Join(dir, "target", "rain")); err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "-O", "jsonl", "test")
	if got, _ = caseOutcomes(t, r.stdout); r.code != 0 || got["com.example.ShakyTest#check()"] != "passed" {
		t.Fatalf("jk test once it stopped raining: exit %d, cases %v\n%s", r.code, got, tail(r.stdout, 30))
	}
}
