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

// fiveMembers is a workspace of five Go members that share nothing, each with one test; beta's
// fails (Half divides by 3), and beta has a second test that passes.
func fiveMembers(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "five")
	files := map[string]string{
		"jk.toml":            "name = \"five\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"alpha\", \"beta\", \"gamma\", \"delta\", \"epsilon\"]\n",
		"beta/twice_test.go": "package beta\n\nimport \"testing\"\n\nfunc TestTwice(t *testing.T) {\n\tif Half(4)*2 == 0 {\n\t\tt.Fatal(\"zero\")\n\t}\n}\n",
	}
	for _, m := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		files[m+"/go.mod"] = "module example.com/" + m + "\n\ngo 1.24\n"
		files[m+"/"+m+".go"] = "package " + m + "\n\n// Half halves n.\nfunc Half(n int) int { return n / 2 }\n"
		files[m+"/"+m+"_test.go"] = "package " + m + "\n\nimport \"testing\"\n\nfunc TestHalf(t *testing.T) {\n\tif got := Half(10); got != 5 {\n\t\tt.Fatalf(\"Half(10) = %d, want 5\", got)\n\t}\n}\n"
	}
	files["beta/beta.go"] = "package beta\n\n// Half halves n.\nfunc Half(n int) int { return n / 3 }\n"
	for p, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, path, text)
	}
	return dir
}

// A red run of five members, one failed: every agent channel says 4 of 5 passed, names beta, and
// gives the call that reruns only its failed test (the command line on -O jsonl and in the
// results file, the build tool's arguments in the MCP verdict), then the same call again. The
// call, run as given, runs beta's failed test alone; it fails until the fix and passes after;
// the whole run after it replays the four members that passed.
func TestRedVerdictNamesTheRerun(t *testing.T) {
	e := newEnv(t)
	dir := fiveMembers(t)

	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 4 {
		t.Fatalf("test: want exit 4 (tests failed): %s", r)
	}
	var rerun map[string]any
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "job-finished" {
			rerun = jobj(jobj(ev["outcome"])["rerun"])
		}
	}
	const command = "jk test -S example.com/beta#TestHalf"
	if fmt.Sprint(rerun["members"], rerun["passed"], rerun["failed"], rerun["tests"]) != "5 4 [beta] [example.com/beta#TestHalf]" || rerun["command"] != command {
		t.Fatalf("-O jsonl's outcome: rerun %v", rerun)
	}

	res, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "\nNext: 4 of 5 members passed; failed: `beta`. Rerun only the failed tests: `" + command +
		"`; once they pass, run the same call again: passing members replay from the cache.\n"; !strings.Contains(string(res), want) {
		t.Errorf("results file lacks %q:\n%s", want, res)
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "test"})
	if want := "\nNEXT 4 of 5 members passed; failed: beta. Rerun only the failed tests: build(kind=test, tests=[\"example.com/beta#TestHalf\"]); " +
		"once they pass, run the same call again: passing members replay from the cache.\n"; !strings.HasSuffix(text, want) {
		t.Errorf("MCP verdict lacks %q last:\n%s", want, text)
	}

	// The call as given: the command line, then the build tool's arguments, each before the fix
	// and after it.
	ran := func(out string) (members []string, cases []string) {
		for _, ev := range events(t, out) {
			switch ev["type"] {
			case "step-finished":
				if ev["status"] != "cached" {
					members = append(members, fmt.Sprint(ev["member"], " ", ev["step"]))
				}
			case "test-case":
				res := jobj(ev["result"])
				cases = append(cases, fmt.Sprint(ev["member"], " ", jobj(res["test"])["case"], " ", res["outcome"]))
			}
		}
		return members, cases
	}
	args := append([]string{"-O", "jsonl"}, strings.Fields(command)[1:]...)
	r = e.jk(dir, args...)
	steps, cases := ran(r.stdout)
	if r.code != 4 || fmt.Sprint(steps) != "[beta go:test]" || fmt.Sprint(cases) != "[beta TestHalf failed]" {
		t.Errorf("%s before the fix: exit %d, ran %v, cases %v, want beta's TestHalf alone, failed", command, r.code, steps, cases)
	}
	text, _ = c.tool("build", map[string]any{"kind": "test", "tests": []any{"example.com/beta#TestHalf"}})
	if !strings.HasPrefix(text, "FAIL test ") || !strings.Contains(text, "T example.com/beta.TestHalf\n") {
		t.Errorf("the MCP call before the fix:\n%s", text)
	}
	write(t, filepath.Join(dir, "beta", "beta.go"), "package beta\n\n// Half halves n.\nfunc Half(n int) int { return n / 2 }\n")
	r = e.jk(dir, args...)
	steps, cases = ran(r.stdout)
	if r.code != 0 || fmt.Sprint(steps) != "[beta go:test]" || fmt.Sprint(cases) != "[beta TestHalf passed]" {
		t.Errorf("%s after the fix: exit %d, ran %v, cases %v, want beta's TestHalf alone, passed", command, r.code, steps, cases)
	}
	if text, _ = c.tool("build", map[string]any{"kind": "test", "tests": []any{"example.com/beta#TestHalf"}}); !strings.HasPrefix(text, "OK test ") || strings.Contains(text, "NEXT") {
		t.Errorf("the MCP call after the fix:\n%s", text)
	}

	// The same call again: the four members that passed replay; beta's tests run, both.
	r = e.jk(dir, "-O", "jsonl", "test")
	steps, _ = ran(r.stdout)
	if r.code != 0 || fmt.Sprint(steps) != "[beta go:test]" {
		t.Errorf("the whole run after the fix: exit %d, ran %v, want beta's tests alone", r.code, steps)
	}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "job-finished" && jobj(ev["outcome"])["rerun"] != nil {
			t.Errorf("a green outcome with a rerun: %v", ev)
		}
	}
}

// The rerun's call works as given on the Java path too: a failed Java test beside a passing Go
// member and a passing Java class is named in its class, and the call runs that case alone.
func TestRedVerdictRerunJava(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "mixed")
	test := filepath.Join(dir, "javalib", "src", "test", "java", "mix")
	write(t, filepath.Join(test, "AdderTest.java"), "package mix;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\n"+
		"class AdderTest {\n    @Test\n    void adds() {\n        assertEquals(6, Adder.add(2, 3));\n    }\n\n    @Test\n    void zero() {\n        assertEquals(0, Adder.add(0, 0));\n    }\n}\n")
	write(t, filepath.Join(test, "OtherTest.java"), "package mix;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\n"+
		"class OtherTest {\n    @Test\n    void ones() {\n        assertEquals(2, Adder.add(1, 1));\n    }\n}\n")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 4 {
		t.Fatalf("test: want exit 4 (tests failed): %s", r)
	}
	var rerun map[string]any
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "job-finished" {
			rerun = jobj(jobj(ev["outcome"])["rerun"])
		}
	}
	command, _ := rerun["command"].(string)
	if fmt.Sprint(rerun["members"], rerun["passed"], rerun["failed"]) != "2 1 [javalib]" || !strings.HasPrefix(strings.Join(shellFields(t, command), " "), "jk test -S mix.AdderTest#adds") {
		t.Fatalf("-O jsonl's outcome: rerun %v", rerun)
	}
	r = e.jk(dir, append([]string{"-O", "jsonl"}, shellFields(t, command)[1:]...)...)
	var cases []string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "test-case" {
			res := jobj(ev["result"])
			cases = append(cases, fmt.Sprint(jobj(res["test"])["case"], " ", res["outcome"]))
		}
	}
	if r.code != 4 || len(cases) != 1 || !strings.HasPrefix(cases[0], "adds") || !strings.HasSuffix(cases[0], " failed") {
		t.Errorf("%s: exit %d, cases %v, want adds alone, failed\n%s", command, r.code, cases, tail(r.String(), 30))
	}
}

// shellFields splits a command line as a POSIX shell does the rerun's: words between spaces, a
// single-quoted part taken as written, and a backslash's next character outside one (how a
// quote inside a quoted part is written).
func shellFields(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var w strings.Builder
	in, quoted, esc := false, false, false
	for _, r := range line {
		switch {
		case esc:
			w.WriteRune(r)
			esc = false
		case r == '\'':
			in, quoted = !in, true
		case r == '\\' && !in:
			esc = true
		case r == ' ' && !in:
			if w.Len() > 0 || quoted {
				words = append(words, w.String())
			}
			w.Reset()
			quoted = false
		default:
			w.WriteRune(r)
		}
	}
	if in {
		t.Fatalf("unbalanced quote in %q", line)
	}
	if w.Len() > 0 || quoted {
		words = append(words, w.String())
	}
	return words
}
