package e2e

import (
	"os"
	"path/filepath"
	"regexp"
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

// TestJavaVerdictNamesWhatWasUpToDate: the same on the Java path, three modules: with nothing
// changed the verdict names every step and test as up to date (not a bare "up to date"), and a
// body edit in service runs service's steps and tests while lib's stay up to date. The builds
// are the MCP server's: a test step is keyed on the variables its tests read of the caller's
// environment, which a shell and the MCP server need not share.
func TestJavaVerdictNamesWhatWasUpToDate(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	copyTree(t, fixture(t, "javatrio"), dir)
	if r := firstJavaBuild(t, e, dir, "build", "--offline"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test ") {
		t.Fatalf("first verdict: %q", text)
	}
	upToDate := regexp.MustCompile(`^OK test \S+ · [^\n]*\b2 tests · up to date: \d+ steps, 2 tests · `)
	text, isErr := c.tool("build", map[string]any{"kind": "test"})
	if isErr || !upToDate.MatchString(text) {
		t.Fatalf("verdict with nothing changed: %q", text)
	}
	t.Logf("nothing changed: %s", strings.TrimSpace(text))

	greeting := filepath.Join(dir, "service", "src", "main", "java", "trio", "service", "Greeting.java")
	src, err := os.ReadFile(greeting)
	if err != nil {
		t.Fatal(err)
	}
	write(t, greeting, strings.Replace(string(src), `return "Hello, " + Names.title(name) + "!";`, `String titled = Names.title(name);
        return "Hello, " + titled + "!";`, 1))
	text, isErr = c.tool("build", map[string]any{"kind": "test"})
	ran := regexp.MustCompile(`^OK test \S+ · [^\n]*\b2 tests · ran [^\n]*\((\d) of 2 tests\); up to date: \d+ steps?, (\d) tests? · `)
	t.Logf("after the edit: %s", strings.TrimSpace(text))
	m := ran.FindStringSubmatch(text)
	if isErr || m == nil || m[1] == "0" || m[2] == "0" {
		t.Errorf("verdict after a body edit in service: %q", text)
	}
	text, isErr = c.tool("build", map[string]any{"kind": "test"})
	if isErr || !upToDate.MatchString(text) {
		t.Errorf("verdict with nothing changed after the edit: %q", text)
	}
}
