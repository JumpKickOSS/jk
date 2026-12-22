package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestVerdictSaysWhatRanAndWhatPassedBefore: after an edit to one Go package the build's verdict
// says the tests pass, then how many ran now, the others having passed before on identical inputs
// (go test answered their package from its cache); with nothing changed it says all passed before
// on identical inputs, still naming the tests that hold. An agent reading it knows what its edit
// was verified by and does not run the build again. The counts the line folds (steps run and
// kept, tests replayed) stay in jk-results.md and the -O jsonl records.
func TestVerdictSaysWhatRanAndWhatPassedBefore(t *testing.T) {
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
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny · 4 tests pass, 1 skipped · go:test ran now · ") {
		t.Fatalf("first verdict: %q", text)
	}

	calc := filepath.Join(dir, "calc", "calc.go")
	src, err := os.ReadFile(calc)
	if err != nil {
		t.Fatal(err)
	}
	write(t, calc, strings.Replace(string(src), "return a * b", "return b * a", 1))
	text, isErr := c.tool("build", map[string]any{"kind": "test"})
	if isErr || !strings.HasPrefix(text, "OK test tiny · 4 tests pass, 1 skipped · 4 ran now; 1 passed before on identical inputs · ") {
		t.Errorf("verdict after an edit to calc: %q", text)
	}
	// The agents' other channels keep the counts: the results file's test line, and the records.
	if md := read(t, e.out(dir, "jk-results.md")); !strings.Contains(md, "(5 total; 1 passed before on identical inputs)") {
		t.Errorf("jk-results.md after an edit to calc:\n%s", md)
	}
	if r := e.jk(dir, "history", "show", "2", "-O", "jsonl"); r.code != 0 || !strings.Contains(r.stdout, `"replayed":1`) ||
		!strings.Contains(r.stdout, `"total":5`) || !strings.Contains(r.stdout, `"succeeded"`) {
		t.Errorf("the record of a run with one test replayed lacks its counts:\n%s", r)
	}

	text, isErr = c.tool("build", map[string]any{"kind": "test"})
	if isErr || !strings.HasPrefix(text, "OK test tiny · 4 tests pass, 1 skipped · all passed before on identical inputs · ") {
		t.Errorf("verdict with nothing changed: %q", text)
	}

	// A person reads the same counts (an edit that compiles to other code: go test answers the
	// same binary from its cache).
	write(t, calc, strings.Replace(string(src), "return a * b", "return a - -a*(b-1)", 1))
	if r := e.jk(dir, "test", "--no-ansi"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Tests passed: 4 ran, 1 before, same inputs; 1 skipped") {
		t.Errorf("a person's verdict after an edit to calc:\n%s", r)
	}
	if r := e.jk(dir, "test", "--no-ansi"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Tests passed before, same inputs") {
		t.Errorf("a person's verdict with nothing changed:\n%s", r)
	}
}

// TestJavaVerdictSaysWhatPassedBefore: the same on the Java path, three modules: with nothing
// changed the verdict says the tests pass and all passed before on identical inputs, and a body
// edit in service runs service's tests while lib's passed before on identical inputs. The builds
// are the MCP server's: a test step is keyed on the variables its tests read of the caller's
// environment, which a shell and the MCP server need not share.
func TestJavaVerdictSaysWhatPassedBefore(t *testing.T) {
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
	upToDate := regexp.MustCompile(`^OK test \S+ · [^\n]*\b2 tests pass · all passed before on identical inputs · `)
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
	ran := regexp.MustCompile(`^OK test \S+ · [^\n]*\b2 tests pass · (\d) ran now; (\d) passed before on identical inputs · `)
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
