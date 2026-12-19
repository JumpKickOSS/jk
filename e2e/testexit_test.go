package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaTestJvmThatDoesNotExit proves a test JVM whose tests all passed and which then never
// exits (a shutdown hook that sleeps) is ended after its own bound and the run stays green, past a
// [test] idle-timeout far shorter than its silence: no case fails, no java:test-hung, and the
// warning that says the tests passed and the JVM was ended reaches every agent channel (-O jsonl,
// jk-results.md, the details transcript). Slow: it waits out the minute a JVM has to exit.
func TestJavaTestJvmThatDoesNotExit(t *testing.T) {
	slowTest(t)
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), manifest+"\n[test]\nidle-timeout = \"2s\"\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/HookTest.java"), `package com.example;

import org.junit.jupiter.api.Test;

class HookTest {
    @Test
    void leavesAHookThatNeverEnds() {
        Runtime.getRuntime().addShutdownHook(new Thread(() -> {
            try {
                Thread.sleep(3_600_000);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        }));
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test: %s", tail(r.stdout, 20))
	}
	const said = "the tests passed; test JVM "
	var warned bool
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		msg := fmt.Sprint(d["message"])
		if d["code"] == "java:test-hung" || d["severity"] == "error" {
			t.Errorf("diagnostic %v %v: %s", d["severity"], d["code"], msg)
		}
		if d["code"] == "java:test-exit" {
			warned = d["severity"] == "warning" && strings.HasPrefix(msg, said) && strings.Contains(msg, "did not exit")
			t.Logf("%v %v: %s", d["severity"], d["code"], msg)
		}
	}
	if !warned {
		t.Errorf("-O jsonl lacks the java:test-exit warning:\n%s", tail(r.stdout, 30))
	}
	if md := read(t, e.out(dir, "jk-results.md")); !strings.Contains(md, said) {
		t.Errorf("jk-results.md lacks %q:\n%s", said, md)
	}
	if d := e.jk(dir, "results", "-d"); d.code != 0 || !strings.Contains(d.stdout, said) {
		t.Errorf("the details transcript lacks %q: %s", said, tail(d.stdout, 20))
	}
}
