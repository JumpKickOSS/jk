package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// selectionRefusal is the core:test-selection error diagnostic of a -O jsonl run ("" when none).
func selectionRefusal(t *testing.T, out string) string {
	t.Helper()
	for _, ev := range events(t, out) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d := jobj(ev["diagnostic"])
		if d["code"] == "core:test-selection" && d["severity"] == "error" {
			return d["message"].(string)
		}
	}
	return ""
}

// A test selection that matches no test is never a green answer (JK-M01H9), on a Go workspace
// whose beta member is red: a selector naming nothing fails with exit 2 and names it, on the
// terminal, on -O jsonl (an error diagnostic and the outcome), in the results file and in the MCP
// verdict. A selection across members that matches in one member is green; a case selector no
// test has fails when no case ran; a cached run of matching tests counts as run.
func TestEmptySelectionGo(t *testing.T) {
	e := newEnv(t)
	dir := fiveMembers(t)

	for _, c := range []struct {
		name, sel string
		code      int
		says      string // in the refusal; "" for a run that passes
	}{
		{"a package no member has", "example.com/nope", 2, "example.com/nope"},
		{"one selector of two names nothing", "example.com/alpha,example.com/nope", 2, "example.com/nope"},
		{"a case no package has", "example.com/alpha#TestNope", 2, "example.com/alpha#TestNope"},
		{"a directory no member has", "./nope/...", 2, "./nope/..."},
		{"a case one member of five has", "example.com/beta#TestTwice", 0, ""},
		{"a case in two members", "example.com/alpha#TestHalf,example.com/delta#TestHalf", 0, ""},
		{"a case in one member", "example.com/gamma#TestHalf", 0, ""},
		{"the same, from the cache", "example.com/gamma#TestHalf", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			r := e.jk(dir, "-O", "jsonl", "test", "-S", c.sel)
			msg := selectionRefusal(t, r.stdout)
			if r.code != c.code || fmtExit(outcomeOf(t, r.stdout)) != c.code {
				t.Fatalf("-S %s: want exit %d: %s", c.sel, c.code, r)
			}
			if c.says == "" {
				if msg != "" {
					t.Errorf("-S %s passed with a refusal: %s", c.sel, msg)
				}
				return
			}
			if !strings.Contains(msg, c.says) || r.stderr != "" {
				t.Errorf("-S %s: the jsonl refusal %q does not name %q (stderr %q)", c.sel, msg, c.says, r.stderr)
			}
			plain := e.jk(dir, "--no-ansi", "test", "-S", c.sel)
			if plain.code != c.code || !strings.Contains(plain.stdout+plain.stderr, msg) {
				t.Errorf("-S %s, plain: want exit %d and %q: %s", c.sel, c.code, msg, plain)
			}
			res, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md"))
			if err != nil || !strings.Contains(string(res), c.says) {
				t.Errorf("-S %s: the results file does not name %q (%v):\n%s", c.sel, c.says, err, res)
			}
		})
	}
	t.Run("the cached case ran", func(t *testing.T) {
		e := e.sub(t)
		r := e.jk(dir, "-O", "jsonl", "test", "-S", "example.com/gamma#TestHalf")
		if r.code != 0 || stepStatuses(t, r.stdout)["gamma go:test"] != "cached" {
			t.Errorf("want gamma's test from the cache, green: %s", r)
		}
	})

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "test", "tests": []any{"example.com/alpha#TestNope"}})
	if !strings.HasPrefix(text, "FAIL test ") || !strings.Contains(text, "example.com/alpha#TestNope") {
		t.Errorf("the MCP verdict of a selection no test matches:\n%s", text)
	}
}

// A suite asked for that names a test container (JK-WD1MD: build(suites=["StringUtilsContainsTest"])
// answered "unknown test suite" and the agent ran every test): the Go pack has no suites, and the
// refusal says the selection that runs the container in the asking channel's words (the command
// line's on -O jsonl and the plain terminal; the build tool's, with the command line's beside it,
// in the MCP verdict); a lower-case word gets no such hint.
func TestUnknownSuitesGo(t *testing.T) {
	e := newEnv(t)
	dir := fiveMembers(t)
	for _, c := range []struct {
		suite string
		says  []string
		not   string
	}{
		{"TestHalf", []string{"pack go does not apply the test selection's suites", `TestHalf reads as a test container, which tests selects: jk test -S TestHalf`}, ""},
		{"integration", []string{"pack go does not apply the test selection's suites"}, "reads as a test container"},
	} {
		t.Run(c.suite, func(t *testing.T) {
			e := e.sub(t)
			r := e.jk(dir, "-O", "jsonl", "test", "-s", c.suite)
			msg := selectionRefusal(t, r.stdout)
			if r.code != 2 || r.stderr != "" {
				t.Fatalf("-s %s: want exit 2 and nothing on stderr: %s", c.suite, r)
			}
			for _, w := range c.says {
				if !strings.Contains(msg, w) {
					t.Errorf("-s %s: the jsonl refusal %q lacks %q", c.suite, msg, w)
				}
			}
			if c.not != "" && strings.Contains(msg, c.not) {
				t.Errorf("-s %s: the refusal %q says %q", c.suite, msg, c.not)
			}
			if plain := e.jk(dir, "--no-ansi", "test", "-s", c.suite); plain.code != 2 || !strings.Contains(plain.stdout+plain.stderr, c.says[len(c.says)-1]) {
				t.Errorf("-s %s, plain: want exit 2 and %q: %s", c.suite, c.says[len(c.says)-1], plain)
			}
		})
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "test", "suites": []any{"TestHalf"}})
	if !strings.HasPrefix(text, "FAIL test ") || !strings.Contains(text, `which tests selects: build(kind=test, tests=["TestHalf"])`) {
		t.Errorf("the MCP verdict of a test container asked as a suite:\n%s", text)
	}
}

// The same on Java members (javatrio): the Java pack answers the suites no member has
// (PlanResult.unknownSuites), and jkd refuses them, listing the suites there are; a test class
// asked as a suite gets the selection that runs it, a typo none.
func TestUnknownSuitesJava(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for _, c := range []struct {
		suite string
		says  []string
		not   string
	}{
		{"NamesTest", []string{"unknown test suite NamesTest; the suites are ", `NamesTest reads as a test container, which tests selects: jk test -S NamesTest`}, ""},
		{"integation", []string{"unknown test suite integation; the suites are "}, "reads as a test container"},
		{"guard", []string{"unknown test suite guard", "guards are judged by the guard verb, not by a test suite: jk guard;"}, "reads as a test container"},
	} {
		r := e.jk(dir, "-O", "jsonl", "test", "-s", c.suite)
		msg := selectionRefusal(t, r.stdout)
		if r.code != 2 || len(casesIn(t, r.stdout)) != 0 {
			t.Errorf("-s %s: want exit 2 and no case: %s", c.suite, r)
		}
		for _, w := range c.says {
			if !strings.Contains(msg, w) {
				t.Errorf("-s %s: the refusal %q lacks %q", c.suite, msg, w)
			}
		}
		if c.not != "" && strings.Contains(msg, c.not) {
			t.Errorf("-s %s: the refusal %q says %q", c.suite, msg, c.not)
		}
	}
	// The selection the refusal names runs the class.
	if r := e.jk(dir, "-O", "jsonl", "test", "-S", "NamesTest"); r.code != 0 || len(casesIn(t, r.stdout)) == 0 {
		t.Errorf("-S NamesTest: want its cases, green: %s", r)
	}
}

// A suite asked of node members (relayts, whose delivery member is red): their Node tests belong
// to no named suite, so the node pack answers every suite unknown and jkd refuses the job before it
// runs (exit 2), where it used to plan no test and answer green; a name that reads as a test file
// gets the selection that runs it. The MCP verdict says the same.
func TestUnknownSuitesNode(t *testing.T) {
	nodeStripsTypes(t)
	e := newEnv(t)
	dir := fixture(t, "relayts")
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	for _, c := range []struct {
		suite string
		says  string
	}{
		{"integration", "unknown test suite integration; no member here has a named suite; nothing was run"},
		{"format.test.ts", `format.test.ts reads as a test container, which tests selects: jk test -S format.test.ts`},
	} {
		r := e.jk(dir, "-O", "jsonl", "test", "-s", c.suite)
		msg := selectionRefusal(t, r.stdout)
		if r.code != 2 || len(casesIn(t, r.stdout)) != 0 || !strings.Contains(msg, c.says) {
			t.Errorf("-s %s: want exit 2, no case and %q; refusal %q: %s", c.suite, c.says, msg, r)
		}
		if plain := e.jk(dir, "--no-ansi", "test", "-s", c.suite); plain.code != 2 || !strings.Contains(plain.stdout+plain.stderr, c.says) {
			t.Errorf("-s %s, plain: want exit 2 and %q: %s", c.suite, c.says, plain)
		}
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, _ := c.tool("build", map[string]any{"kind": "test", "suites": []any{"integration"}}); !strings.HasPrefix(text, "FAIL test ") ||
		!strings.Contains(text, "unknown test suite integration") {
		t.Errorf("the MCP verdict of a suite node members do not have:\n%s", text)
	}
}

// The same on a node workspace (relayts: two TypeScript members tested with node --test): a test
// file no member has, and a case no file has, fail; a file and a directory of one member's
// tests pass. delivery is red, so a run that ran nothing must not come back green.
func TestEmptySelectionNode(t *testing.T) {
	nodeStripsTypes(t)
	e := newEnv(t)
	dir := fixture(t, "relayts")
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	for _, c := range []struct {
		name, sel string
		code      int
		says      string
	}{
		{"a file no member has", "packages/delivery/test/nope.test.ts", 2, "packages/delivery/test/nope.test.ts"},
		{"one of two names nothing", "packages/format/test/format.test.ts,packages/format/test/nope.test.ts", 2, "packages/format/test/nope.test.ts"},
		{"a case no file has", "packages/format/test/format.test.ts#no such case", 2, "no such case"},
		{"a file of one member", "packages/format/test/format.test.ts", 0, ""},
		{"a directory of one member", "packages/format/test", 0, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			r := e.jk(dir, "-O", "jsonl", "test", "-S", c.sel)
			msg := selectionRefusal(t, r.stdout)
			if r.code != c.code || fmtExit(outcomeOf(t, r.stdout)) != c.code {
				t.Fatalf("-S %s: want exit %d: %s", c.sel, c.code, r)
			}
			if c.says == "" {
				if msg != "" || len(casesIn(t, r.stdout)) == 0 {
					t.Errorf("-S %s: want cases and no refusal (%q): %s", c.sel, msg, r)
				}
				return
			}
			if !strings.Contains(msg, c.says) {
				t.Errorf("-S %s: the jsonl refusal %q does not name %q", c.sel, msg, c.says)
			}
			plain := e.jk(dir, "--no-ansi", "test", "-S", c.sel)
			if plain.code != c.code || !strings.Contains(plain.stdout+plain.stderr, msg) {
				t.Errorf("-S %s, plain: want exit %d and %q: %s", c.sel, c.code, msg, plain)
			}
		})
	}
}

// The same on Java members (javatrio: lib's and service's tests): a class in one member of two
// passes; a class no member has, and a method no class has, fail. The Java pack's runner already
// fails a member whose selection matched nothing it holds when it is the only one the selection
// reaches; the core's rules hold whatever a pack does.
func TestEmptySelectionJava(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for _, c := range []struct {
		sel  string
		code int
	}{
		{"trio.lib.NamesTest", 0},
		{"trio.lib.NoSuchTest", -1},
		{"trio.lib.NamesTest#noSuchCase", -1},
	} {
		r := e.jk(dir, "-O", "jsonl", "test", "-S", c.sel)
		cases := casesIn(t, r.stdout)
		switch {
		case c.code == 0 && (r.code != 0 || len(cases) == 0):
			t.Errorf("-S %s: want its cases, green: ran %v: %s", c.sel, cases, r)
		case c.code != 0 && (r.code == 0 || len(cases) != 0):
			t.Errorf("-S %s: want a failure and no case: ran %v: %s", c.sel, cases, r)
		}
		t.Logf("-S %s: exit %d, %d cases, refusal %q", c.sel, r.code, len(cases), selectionRefusal(t, r.stdout))
	}
}

// fmtExit is a -O jsonl outcome's exit code.
func fmtExit(o map[string]any) int {
	f, _ := o["exitCode"].(float64)
	return int(f)
}
