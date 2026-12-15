package e2e

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An agent reading jk on the command line (agent mode, -a) reads what an agent on MCP reads: a
// job verb ends with the build tool's verdict, made by the same function, and jk code's verbs
// print the tool's answer, byte for byte, refusals too. One difference is by design: a call the
// answer names next is the reader's channel's (jk test -S … in a shell, build(kind=test, …) on
// MCP). The agent bench's jk-cli arm stands on this (e2e/BENCH.md, the arms).
func TestAgentCLIAnswersAsMCP(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	// Two copies of one project: a refactoring changes its tree, so the shell asks one and MCP the
	// other the same question.
	shell, mcpDir := fixture(t, "tiny"), filepath.Join(t.TempDir(), "tiny")
	copyTree(t, filepath.Join("testdata", "tiny"), mcpDir)
	for _, dir := range []string{shell, mcpDir} {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		// A graph question makes the workspace graph-active, as an agent's first question or MCP
		// session does: the verdicts below then both carry the stale-anchor check.
		if r := e.jk(dir, "code", "usages", "calc.Add"); r.code != 0 {
			t.Fatalf("usages: %s", r)
		}
	}
	c := e.mcp(mcpDir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		r := c.call("tools/call", map[string]any{"name": name, "arguments": args})
		var sb strings.Builder
		content, _ := r["content"].([]any)
		for _, x := range content {
			if m, ok := x.(map[string]any); ok && m["type"] == "text" {
				sb.WriteString(fmt.Sprint(m["text"]))
			}
		}
		isErr, _ := r["isError"].(bool)
		return sb.String(), isErr
	}
	failing := "package calc\n\nimport \"testing\"\n\nfunc TestBroken(t *testing.T) { t.Fatal(\"broken on purpose\") }\n"
	// What a proof took, and a run's wall, differ between two runs of one question.
	took := regexp.MustCompile(`\(\d+(?:\.\d+)?(?:ms|s)\)| · \d+(?:\.\d+)?(?:ms|s)\n|waited \d+(?:\.\d+)?(?:ms|s)`)
	rerun := regexp.MustCompile(`build\(kind=test, tests=\["([^"]+)"\]\)`)

	tests := []struct {
		name string
		cli  []string
		tool string
		args map[string]any
		// mcpForm turns the MCP answer into the shell's: the calls it names (nil: none differ).
		mcpForm func(string) string
		fails   bool
		before  func(t *testing.T) // run against both copies first
	}{
		{name: "a passing build's verdict", cli: []string{"-a", "test"}, tool: "build", args: map[string]any{"kind": "test"}},
		{name: "a failing build's verdict", cli: []string{"-a", "test"}, tool: "build", args: map[string]any{"kind": "test"}, fails: true,
			before: func(t *testing.T) {
				write(t, filepath.Join(shell, "calc", "broken_test.go"), failing)
				write(t, filepath.Join(mcpDir, "calc", "broken_test.go"), failing)
			},
			mcpForm: func(s string) string { return rerun.ReplaceAllString(s, "jk test -S $1") }},
		{name: "usages", cli: []string{"-a", "code", "usages", "calc.Add"}, tool: "usages", args: map[string]any{"address": "calc.Add"}},
		{name: "usages of nothing", cli: []string{"-a", "code", "usages", "calc.Nope"}, tool: "usages", args: map[string]any{"address": "calc.Nope"}},
		{name: "find", cli: []string{"-a", "code", "find", "A*"}, tool: "find", args: map[string]any{"name": "A*"}},
		{name: "rename", cli: []string{"-a", "code", "rename", "calc.Add", "Plus", "--no-check"}, tool: "rename",
			args: map[string]any{"address": "calc.Add", "to": "Plus", "check": false}},
		{name: "a refused rename", cli: []string{"-a", "code", "rename", "calc.Nope", "Other", "--no-check"}, tool: "rename",
			args: map[string]any{"address": "calc.Nope", "to": "Other", "check": false}, fails: true},
		{name: "signature", cli: []string{"-a", "code", "signature", "calc.Plus", "a", "b", "c int <- 0"}, tool: "signature",
			args: map[string]any{"address": "calc.Plus", "params": []string{"a", "b", "c int <- 0"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.before != nil {
				tc.before(t)
			}
			r := e.jk(shell, tc.cli...)
			got, isErr := text(tc.tool, tc.args)
			if (r.code != 0) != tc.fails || isErr != (tc.fails && tc.tool != "build") {
				t.Errorf("exit %d (tool error %v), want failure %v: %s", r.code, isErr, tc.fails, r)
			}
			want := got
			if !strings.HasSuffix(want, "\n") {
				want += "\n" // a shell's last line ends
			}
			if tc.mcpForm != nil {
				want = tc.mcpForm(got)
				if want == got {
					t.Errorf("the MCP answer names no call of its own:\n%s", got)
				}
			}
			if took.ReplaceAllString(r.stdout, "(T)") != took.ReplaceAllString(want, "(T)") || strings.TrimSpace(want) == "" {
				t.Errorf("the shell's answer:\n%s\nwant MCP's:\n%s", r.stdout, want)
			}
			if r.stderr != "" {
				t.Errorf("stderr beside the answer: %q", r.stderr)
			}
		})
	}
}
