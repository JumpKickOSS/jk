package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestVerdictNamesWhatRanAndWhatWasUpToDate: after an edit to one Go package the build's verdict
// says the tests step ran and how many of the module's tests it ran, the others being up to date
// (go test answered their package from its cache); with nothing changed it says every step and
// test was up to date, still naming the tests it covers. An agent reading it knows what its edit
// was verified by and does not run the build again.
func TestVerdictNamesWhatRanAndWhatWasUpToDate(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	if err := os.MkdirAll(filepath.Join(dir, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "other", "other.go"), "// Package other is a second tested package.\npackage other\n\n// Half returns n / 2.\nfunc Half(n int) int { return n / 2 }\n")
	write(t, filepath.Join(dir, "other", "other_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestHalf(t *testing.T) {\n\tif Half(4) != 2 {\n\t\tt.Fatal(\"4/2\")\n\t}\n}\n")

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny · 5 tests, 1 skipped · ran go:test · ") {
		t.Fatalf("first verdict: %q", text)
	}

	calc := filepath.Join(dir, "calc", "calc.go")
	src, err := os.ReadFile(calc)
	if err != nil {
		t.Fatal(err)
	}
	write(t, calc, strings.Replace(string(src), "return a * b", "return b * a", 1))
	text, isErr := c.tool("build", map[string]any{"kind": "test"})
	if isErr || !strings.HasPrefix(text, "OK test tiny · 5 tests, 1 skipped · ran go:test (4 of 5 tests); up to date: 1 test · ") {
		t.Errorf("verdict after an edit to calc: %q", text)
	}

	text, isErr = c.tool("build", map[string]any{"kind": "test"})
	if isErr || !strings.HasPrefix(text, "OK test tiny · 5 tests, 1 skipped · up to date: 1 step, 5 tests · ") {
		t.Errorf("verdict with nothing changed: %q", text)
	}
}
