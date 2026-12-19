package e2e

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp/tools"
)

// An agent reading jk on the command line (agent mode, -a) reads what an agent on MCP reads: a
// job verb ends with the build tool's verdict, made by the same function, and jk code's verbs
// print the tool's answer, byte for byte, refusals too. One difference is by design: a call the
// answer names next is the reader's channel's (jk test -S … in a shell, build(kind=test, …) on
// MCP; internal/callform says each). The two are compared after shellForm maps exactly those
// calls, and the shell's text names no tool call at all. The agent bench's jk-cli arm stands on
// this (e2e/BENCH.md, the arms).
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
	// What a proof took, a run's wall, and whether an answer waited for the type-checked pass (the
	// copy asked first may find it still running) differ between two runs of one question.
	took := regexp.MustCompile(`\(\d+(?:\.\d+)?(?:ms|s)\)| · \d+(?:\.\d+)?(?:ms|s)\n|waited \d+(?:\.\d+)?(?:ms|s)`)
	waited := regexp.MustCompile(`; waited \d+(?:\.\d+)?(?:ms|s) for the type-checked pass[^\n]*`)
	same := func(s string) string { return took.ReplaceAllString(waited.ReplaceAllString(s, ""), "(T)") }
	toolCall := toolCallForm()

	tests := []struct {
		name string
		cli  []string
		tool string
		args map[string]any
		// names says the answer names a follow-up call, which the shell says otherwise.
		names  bool
		fails  bool
		before func(t *testing.T) // run against both copies first
	}{
		{name: "a passing build's verdict", cli: []string{"-a", "test"}, tool: "build", args: map[string]any{"kind": "test"}},
		{name: "a failing build's verdict", cli: []string{"-a", "test"}, tool: "build", args: map[string]any{"kind": "test"}, fails: true,
			before: func(t *testing.T) {
				write(t, filepath.Join(shell, "calc", "broken_test.go"), failing)
				write(t, filepath.Join(mcpDir, "calc", "broken_test.go"), failing)
			},
			names: true},
		{name: "usages", cli: []string{"-a", "code", "usages", "calc.Add"}, tool: "usages", args: map[string]any{"address": "calc.Add"}},
		{name: "usages of nothing", cli: []string{"-a", "code", "usages", "calc.Nope"}, tool: "usages", args: map[string]any{"address": "calc.Nope"}},
		{name: "find", cli: []string{"-a", "code", "find", "A*"}, tool: "find", args: map[string]any{"name": "A*"}},
		{name: "rename", cli: []string{"-a", "code", "rename", "calc.Add", "Plus"}, tool: "rename",
			args: map[string]any{"address": "calc.Add", "to": "Plus", "check": false}, names: true},
		{name: "a refused rename", cli: []string{"-a", "code", "rename", "calc.Nope", "Other"}, tool: "rename",
			args: map[string]any{"address": "calc.Nope", "to": "Other", "check": false}, fails: true},
		{name: "a refused signature names the call to make", cli: []string{"-a", "code", "signature", "calc.Plus", "a", "b", "c int"}, tool: "signature",
			args: map[string]any{"address": "calc.Plus", "params": []string{"a", "b", "c int"}}, fails: true, names: true},
		{name: "signature", cli: []string{"-a", "code", "signature", "calc.Plus", "a", "b", "c int <- 0"}, tool: "signature",
			args: map[string]any{"address": "calc.Plus", "params": []string{"a", "b", "c int <- 0"}}, names: true},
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
			want := shellForm(got)
			if (want != got) != tc.names {
				t.Errorf("the MCP answer names a follow-up call: %v, want %v:\n%s", want != got, tc.names, got)
			}
			if !strings.HasSuffix(want, "\n") {
				want += "\n" // a shell's last line ends
			}
			// An edit's shell answer ends with every edited file's new_sha: the command line opens a
			// session per call, which no earlier read gave a sha. The agent's session read nothing
			// here, so its answer has none.
			shellOut := r.stdout
			if (tc.tool == "rename" || tc.tool == "signature") && !tc.fails {
				i := strings.Index(shellOut, "\nnew_sha ")
				if i < 0 || strings.Contains(got, "new_sha ") {
					t.Errorf("new_sha: the shell's answer has none, or the agent's has one:\n%s\n%s", shellOut, got)
				} else {
					shellOut = shellOut[:i+1]
				}
			}
			if same(shellOut) != same(want) || strings.TrimSpace(want) == "" {
				t.Errorf("the shell's answer:\n%s\nwant MCP's:\n%s", r.stdout, want)
			}
			if r.stderr != "" {
				t.Errorf("stderr beside the answer: %q", r.stderr)
			}
			if m := toolCall.FindString(r.stdout); m != "" {
				t.Errorf("the shell's answer names the tool call %q:\n%s", m, r.stdout)
			}
		})
	}
}

// A build in a shell does not make the workspace graph-active: its verdict is asked of jkd as
// agents/verdict, not through an MCP session (which is an agent's, and activates the graph). Both
// verdicts of two runs on a fresh home say no graph was active.
func TestAgentCLIVerdictLeavesTheGraphAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	for i, args := range [][]string{{"-a", "test"}, {"-a", "test", "--rerun"}} {
		r := e.jk(dir, args...)
		if r.code != 0 || !strings.HasPrefix(r.stdout, "OK test ") {
			t.Fatalf("run %d: %s", i+1, r)
		}
		if !strings.Contains(r.stdout, "Stale anchors not checked:\nno active graph") {
			t.Errorf("run %d: the workspace is graph-active after a shell's build:\n%s", i+1, r.stdout)
		}
	}
}

// toolCallForm matches a tool call as an MCP answer writes one: a registered tool's name and "(".
func toolCallForm() *regexp.Regexp {
	names := tools.New(tools.Backends{}).Catalog()
	return regexp.MustCompile(`\b(?:` + strings.Join(names, "|") + `)\(`)
}

// shellForm is an MCP answer with each follow-up call it names said as jk's command line, as
// internal/callform says them; everything else is left as it is.
func shellForm(s string) string {
	word := func(v string) string {
		if regexp.MustCompile(`^[A-Za-z0-9_./:@#,=+%-]+$`).MatchString(v) {
			return v
		}
		return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
	}
	list := func(l string) []string {
		var out []string
		for _, q := range regexp.MustCompile(`"(?:[^"\\]|\\.)*"`).FindAllString(l, -1) {
			v, _ := strconv.Unquote(q)
			out = append(out, v)
		}
		return out
	}
	for _, m := range []struct {
		re *regexp.Regexp
		to func([]string) string
	}{
		{regexp.MustCompile(`build\(kind=test, tests=\[([^\]]*)\]\)`), func(g []string) string { return "jk test -S " + word(strings.Join(list(g[1]), ",")) }},
		{regexp.MustCompile(`build\(\)`), func([]string) string { return "jk test" }},
		{regexp.MustCompile(`jk results -A \| skill\(tool="diagnostics", args=\{[^}]*\}\)`), func([]string) string { return "jk results -A" }},
		{regexp.MustCompile(`usages\(address=("(?:[^"\\]|\\.)*")\)`), func(g []string) string { return "jk code usages " + word(list(g[1])[0]) }},
		{regexp.MustCompile(`also=("(?:[^"\\]|\\.)*")`), func(g []string) string { return "--also " + word(list(g[1])[0]) }},
		{regexp.MustCompile(`, propagate=(\d+), uncalled=true\)`), func(g []string) string { return ") --propagate=" + g[1] + " --uncalled" }},
		{regexp.MustCompile(`, propagate=true, uncalled=false\)`), func([]string) string { return ") --propagate=1 --uncalled=false" }},
		{regexp.MustCompile(`, propagate=(\d+), uncalled=false\)`), func(g []string) string { return ") --propagate=" + g[1] + " --uncalled=false" }},
		{regexp.MustCompile(`, uncalled=true\)`), func([]string) string { return ") --uncalled" }},
		{regexp.MustCompile(`uncalled=true`), func([]string) string { return "--uncalled" }},
		{regexp.MustCompile(`uncalled=false`), func([]string) string { return "--uncalled=false" }},
		{regexp.MustCompile(`, propagate=true\)`), func([]string) string { return ") --propagate=1" }},
		{regexp.MustCompile(`, propagate=(\d+)\)`), func(g []string) string { return ") --propagate=" + g[1] }},
		{regexp.MustCompile(`propagate=true`), func([]string) string { return "--propagate=1" }},
		{regexp.MustCompile(`propagate=(\d+)`), func(g []string) string { return "--propagate=" + g[1] }},
		{regexp.MustCompile(`signature\(address=("(?:[^"\\]|\\.)*"), params=\[([^\]]*)\]\)`), func(g []string) string {
			parts := []string{"jk code signature", word(list(g[1])[0])}
			for _, p := range list(g[2]) {
				parts = append(parts, word(p))
			}
			return strings.Join(parts, " ")
		}},
	} {
		s = m.re.ReplaceAllStringFunc(s, func(x string) string { return m.to(m.re.FindStringSubmatch(x)) })
	}
	return s
}
