package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// twoFailures is a workspace of two Go members that share nothing, each broken on its own: alpha
// does not compile, beta's test fails.
func twoFailures(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "twofail")
	files := map[string]string{
		"jk.toml":             "name = \"twofail\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"alpha\", \"beta\"]\n",
		"alpha/go.mod":        "module example.com/alpha\n\ngo 1.24\n",
		"alpha/alpha.go":      "package alpha\n\nfunc Count() int { return \"one\" }\n",
		"alpha/alpha_test.go": "package alpha\n\nimport \"testing\"\n\nfunc TestCount(t *testing.T) {\n\tif Count() != 1 {\n\t\tt.Fatal(\"count\")\n\t}\n}\n",
		"beta/go.mod":         "module example.com/beta\n\ngo 1.24\n",
		"beta/beta.go":        "package beta\n\nfunc Half(n int) int { return n / 3 }\n",
		"beta/beta_test.go":   "package beta\n\nimport \"testing\"\n\nfunc TestHalf(t *testing.T) {\n\tif got := Half(10); got != 5 {\n\t\tt.Fatalf(\"Half(10) = %d, want 5\", got)\n\t}\n}\n",
		"beta/other.go":       "package beta\n\n// Twice doubles n.\nfunc Twice(n int) int { return 2 * n }\n",
		"beta/other_test.go":  "package beta\n\nimport \"testing\"\n\nfunc TestTwice(t *testing.T) {\n\tif Twice(2) != 4 {\n\t\tt.Fatal(\"twice\")\n\t}\n}\n",
	}
	for p, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}
	return dir
}

// One build reports every failure that does not depend on another: alpha's compile error and
// beta's failed test in the same records, results file and MCP verdict; alpha's tests, which need
// its build, are not run and are said to be not run, with why. Before, the first failure stopped
// the other member (an agent built once per failure).
func TestIndependentFailuresInOneBuild(t *testing.T) {
	e := newEnv(t)
	dir := twoFailures(t)

	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 1 && r.code != 4 {
		t.Fatalf("build: want a failure: %s", r)
	}
	finished := map[string]map[string]any{}
	failedCase := false
	located := false
	for _, ev := range events(t, r.stdout) {
		switch ev["type"] {
		case "step-finished":
			finished[fmt.Sprint(ev["member"], " ", ev["step"])] = ev
		case "test-case":
			res := jobj(ev["result"])
			if ev["member"] == "beta" && res["outcome"] == "failed" && fmt.Sprint(jobj(res["test"])["case"]) == "TestHalf" {
				failedCase = true
			}
		case "diagnostic":
			d := jobj(ev["diagnostic"])
			if loc := jobj(d["location"]); d["severity"] == "error" && loc["file"] == "alpha/alpha.go" && jnum(loc["line"]) == 3 {
				located = true
			}
		}
	}
	status := func(k string) string { return fmt.Sprint(finished[k]["status"]) }
	if status("alpha go:build") != "failed" || status("beta go:test") != "failed" || !failedCase || !located {
		t.Errorf("both failures: alpha go:build %s, beta go:test %s, TestHalf failed %v, alpha.go:3 located %v\n%s",
			status("alpha go:build"), status("beta go:test"), failedCase, located, r.stdout)
	}
	if f := finished["alpha go:test"]; fmt.Sprint(f["status"]) != "skipped" || f["label"] != "dependency alpha:go:build failed" {
		t.Errorf("alpha's tests: want skipped after its build failed: %v", f)
	}
	for k, f := range finished {
		if f["status"] == "cancelled" || strings.Contains(fmt.Sprint(f["label"]), "stopped after") {
			t.Errorf("%s was stopped by another member's failure: %v", k, f)
		}
	}

	res, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| example.com/alpha | `go:build` | FAILED |", "TestHalf", "- not run: example.com/alpha `go:test` — dependency alpha:go:build failed"} {
		if !strings.Contains(string(res), want) {
			t.Errorf("results file lacks %q:\n%s", want, res)
		}
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "build"})
	for _, want := range []string{"FAIL build twofail · ", "\nE alpha/alpha.go:3:", "\nT example.com/beta.TestHalf\n",
		"\nN not run: example.com/alpha go:test — dependency alpha:go:build failed\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("MCP verdict lacks %q:\n%s", want, text)
		}
	}

	// Asked to fail fast, the first failure stops the rest, and the verdict names what it stopped.
	r = e.jk(dir, "-O", "jsonl", "build", "--fail-fast")
	if r.code == 0 {
		t.Fatalf("build --fail-fast: want a failure: %s", r)
	}
	stopped := false
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "step-finished" && strings.HasPrefix(fmt.Sprint(ev["label"]), "stopped after ") {
			stopped = true
		}
	}
	if !stopped {
		t.Errorf("--fail-fast stopped nothing:\n%s", r.stdout)
	}
}

// The Java and Go paths keep going alike: a Java compile error and a failing Go test in one
// build, the Java tests not run with why.
func TestMixedIndependentFailuresInOneBuild(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "mixed")
	write(t, filepath.Join(dir, "javalib", "src", "main", "java", "mix", "Adder.java"),
		"package mix;\n\npublic final class Adder {\n    private Adder() {}\n\n    public static int add(int a, int b) {\n        return \"a\";\n    }\n}\n")
	write(t, filepath.Join(dir, "gotool", "main_test.go"),
		"package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif add(2, 3) != 6 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code == 0 {
		t.Fatalf("build: want a failure: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if st["javalib java:compile"] != "failed" || st["javalib java:test"] != "skipped" {
		t.Errorf("javalib: compile %q, test %q, want failed and skipped (%v)", st["javalib java:compile"], st["javalib java:test"], st)
	}
	goFailed := false
	for k, s := range st {
		if strings.HasPrefix(k, "gotool ") && strings.Contains(k, "go:test") && s == "failed" {
			goFailed = true
		}
	}
	if !goFailed {
		t.Errorf("the Go test did not run to its failure: %v", st)
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "build"})
	for _, want := range []string{"\nE javalib/src/main/java/mix/Adder.java:7", "TestAdd", "\nN not run: javalib ", "javalib java:test — dependency javalib:java:compile failed\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("MCP verdict lacks %q:\n%s", want, text)
		}
	}
}
