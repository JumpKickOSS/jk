package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestVerdictNamesTheChecksThatRan: a run names the checks it ran (the check stage's steps, by
// their kinds' labels; Go's vet, which [go] vet = true adds to a build) on every channel an agent reads: -O jsonl's outcome,
// jk-results.md and the MCP verdict, from the cache too. An agent that sees the check ran does not
// ask for it again.
func TestVerdictNamesTheChecksThatRan(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "jk.toml"), "[go]\nvet = true\n")
	for _, pass := range []string{"run", "cached"} {
		r := e.jk(dir, "-O", "jsonl", "build")
		if r.code != 0 {
			t.Fatalf("build (%s): %s", pass, r)
		}
		if got := fmt.Sprint(outcomeOf(t, r.stdout)["checks"]); got != "[vet]" {
			t.Errorf("-O jsonl's outcome (%s): checks %s, want [vet]", pass, got)
		}
		res, err := os.ReadFile(e.out(dir, "jk-results.md"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(res), " · checks: vet\n") {
			t.Errorf("jk-results.md (%s) lacks the checks:\n%s", pass, res)
		}
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "build"}); isErr || !strings.HasPrefix(text, "OK build tiny · vet and 3 tests pass, 1 skipped · ") {
		t.Errorf("MCP verdict: %q", text)
	}
	// A test run of Go runs no vet, and names none.
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny · ") || strings.Contains(text, "vet") {
		t.Errorf("MCP verdict of the tests: %q", text)
	}
}
