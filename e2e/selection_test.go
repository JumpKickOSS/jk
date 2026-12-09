package e2e

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// testSelectionAndProfile: jk test's selection reaches the pack: the Go pack applies containers and cases; a part it does
// not apply (tags) fails the job with that said, rather than run every test. An undeclared
// profile is refused.
func testSelectionAndProfile(t *testing.T, e *env) {
	dir := fixture(t, "tiny")

	r := e.jk(dir, "-O", "jsonl", "test", "-S", "./calc#TestAdd")
	if r.code != 0 {
		t.Fatalf("selected test: %s", r)
	}
	var cases []string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "test-case" {
			res, _ := ev["result"].(map[string]any)
			test, _ := res["test"].(map[string]any)
			cases = append(cases, test["case"].(string))
		}
	}
	if len(cases) != 1 || cases[0] != "TestAdd" {
		t.Fatalf("cases run %v, want only TestAdd", cases)
	}

	r = e.jk(dir, "test", "-I", "fast")
	if r.code != protocol.ExitConfig || !strings.Contains(r.stdout+r.stderr, "pack go does not apply the test selection's includeTags") {
		t.Fatalf("an unapplied tag selection: %s", r)
	}

	r = e.jk(dir, "build", "-p", "nightly")
	if r.code != protocol.ExitConfig || !strings.Contains(r.stdout+r.stderr, "nightly") {
		t.Fatalf("an undeclared profile: %s", r)
	}
}
