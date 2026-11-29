package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// The journal verbs against the real daemon: history, history show, results, details, flaky and
// slowest after a passing and a failing test run, in plain and -O jsonl output.
func TestJournalVerbsAgainstDaemon(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	write(t, filepath.Join(dir, "calc", "fail_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken on purpose\") }\n")
	if r := e.jk(dir, "test"); r.code != 4 {
		t.Fatalf("failing jk test: want exit 4: %s", r)
	}

	r := e.jk(dir, "history")
	if r.code != 0 || !strings.Contains(r.stdout, "Build history") || !strings.Contains(r.stdout, "test") {
		t.Fatalf("history: %s", r)
	}
	rows := 0
	for _, ev := range events(t, e.jk(dir, "-O", "jsonl", "history").stdout) {
		if ev["type"] == "history-entry" {
			rows++
		}
	}
	if rows != 2 {
		t.Errorf("history -O jsonl: %d rows, want 2", rows)
	}

	r = e.jk(dir, "history", "show", "2")
	if r.code != 1 || !strings.Contains(r.stdout, "Build 2") || !strings.Contains(r.stdout, "exit 4") || !strings.Contains(r.stdout, "1 failed") {
		t.Errorf("history show 2: %s", r)
	}
	if r = e.jk(dir, "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, "success") {
		t.Errorf("history show 1: %s", r)
	}
	if r = e.jk(dir, "history", "show", "99"); r.code != 1 || !strings.Contains(r.stderr, "no such build: 99") {
		t.Errorf("history show 99: %s", r)
	}

	if r = e.jk(dir, "results"); r.code != 0 || !strings.Contains(r.stdout, "TestBroken") || !strings.Contains(r.stdout, "broken on purpose") {
		t.Errorf("results: %s", r)
	}
	if r = e.jk(dir, "results", "-A"); r.code != 0 || !strings.Contains(r.stdout, "T example.com/tiny/calc.TestBroken") {
		t.Errorf("results -A: %s", r)
	}
	if r = e.jk(dir, "results", "-d"); r.code != 0 || !strings.Contains(r.stdout, `"type":"job-started"`) {
		t.Errorf("results -d: %s", r)
	}

	r = e.jk(dir, "details")
	if r.code != 0 || !strings.Contains(r.stdout, "Details") || !strings.Contains(r.stdout, "go:test:calc") {
		t.Errorf("details: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "details", "-b", "1", "-t", "*")
	if r.code != 0 {
		t.Errorf("details -b 1: %s", r)
	}
	seen := map[string]bool{}
	for _, ev := range events(t, r.stdout) {
		seen[ev["type"].(string)] = true
	}
	if !seen["job-started"] || !seen["job-finished"] {
		t.Errorf("details -b 1 -t *: types %v", seen)
	}

	if r = e.jk(dir, "flaky"); r.code != 0 || !strings.Contains(r.stdout, "(no flaky or quarantined tests)") {
		t.Errorf("flaky: %s", r)
	}
	if r = e.jk(dir, "slowest"); r.code != 0 {
		t.Errorf("slowest: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "slowest", "--steps")
	if r.code != 0 || !strings.Contains(r.stdout, `"type":"slowest-step"`) {
		t.Errorf("slowest --steps: %s", r)
	}
}
