package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A transitive usages answer spends its budget on the main sources first (JK-WD1MD: on pflag
// 162 of 177 callers were tests and the 2,000-token answer was cut inside them, so the agent
// grepped the chain). A Go module whose Wrap is reached by a chain of three main functions and
// by sixty test functions: under a small budget the answer lists every main caller, says how many
// tests it left out and the budget that lists them, and stays "Complete"; that budget lists them
// all, uncut. The CLI's `jk code usages -t` says the same.
func TestUsagesTransitiveMainSourcesFirst(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "chain")
	files := map[string]string{
		"jk.toml": "name = \"chain\"\nversion = \"0.1.0\"\n",
		"go.mod":  "module example.com/chain\n\ngo 1.24\n",
		"chain.go": "package chain\n\n// Set is a set of flags.\ntype Set struct{}\n\n// Wrap wraps s.\nfunc (Set) Wrap(s string) string { return \"[\" + s + \"]\" }\n\n" +
			"// Usage is the usage text.\nfunc Usage() string { return Set{}.Wrap(\"usage\") }\n\n" +
			"// Print prints the usage.\nfunc Print() string { return Usage() }\n\n" +
			"// Fail fails with the usage.\nfunc Fail() string { return Print() }\n\n" +
			"// Hooks names Usage as a value: a dependent, not a caller.\nvar Hooks = []func() string{Usage}\n",
	}
	var tests strings.Builder
	tests.WriteString("package chain\n\nimport \"testing\"\n")
	for i := range 60 {
		fmt.Fprintf(&tests, "\nfunc TestWrapsTheUsageTextOfCase%02d(t *testing.T) {\n\tif (Set{}).Wrap(%q) == \"\" {\n\t\tt.Fatal(\"empty\")\n\t}\n}\n", i, strconv.Itoa(i))
	}
	files["chain_test.go"] = tests.String()
	for p, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	// The first answer may come before the type-checked pass, which on a loaded machine has taken over
	// a minute with nothing of the standard library compiled: ask until it has landed.
	var text string
	for deadline := time.Now().Add(4 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		text, _ = c.tool("usages", map[string]any{"address": "Set.Wrap", "transitive": true, "token_budget": 400})
		if strings.Contains(text, "tier exact") || time.Now().After(deadline) {
			break
		}
	}
	for _, want := range []string{"Every caller that reaches ", "(3 in main sources, 60 in tests), every one", "Complete: ",
		"Usage()", "Print()", "Fail()", "Shown in part: the 3 in main sources; the 60 callers in tests (1 file) are left out for the 400-token budget: token_budget="} {
		if !strings.Contains(text, want) {
			t.Errorf("usages transitive, 400 tokens, lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "TestWrapsTheUsageTextOfCase") || strings.Contains(text, "TRUNCATED") {
		t.Errorf("a test caller or a cut in the part shown:\n%s", text)
	}
	m := regexp.MustCompile(`token_budget=(\d+)`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no budget named:\n%s", text)
	}
	need, _ := strconv.Atoi(m[1])
	full, _ := c.tool("usages", map[string]any{"address": "Set.Wrap", "transitive": true, "token_budget": need})
	if n := strings.Count(full, "TestWrapsTheUsageTextOfCase"); n != 60 || strings.Contains(full, "Shown in part") || strings.Contains(full, "TRUNCATED") {
		t.Errorf("token_budget=%s lists %d of 60 test callers:\n%s", m[1], n, full)
	}

	// A top-level function's transitive usages are its callers too, as a method's: Hooks, which
	// names Usage as a value, is not one.
	fn, _ := c.tool("usages", map[string]any{"address": "Usage", "transitive": true})
	if !strings.Contains(fn, "Every caller that reaches ") || !strings.Contains(fn, "Print()") || !strings.Contains(fn, "Fail()") ||
		strings.Contains(fn, "Hooks") {
		t.Errorf("usages transitive of a top-level function: want its callers only:\n%s", fn)
	}

	r := e.jk(dir, "code", "usages", "-t", "--budget", "400", "Set.Wrap")
	if r.code != 0 || !strings.Contains(r.stdout, "Shown in part: the 3 in main sources") || !strings.Contains(r.stdout, "--budget "+m[1]) {
		t.Errorf("jk code usages -t --budget 400:\n%s", r)
	}
}
