package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// hook runs jk agent-hook with stdin, as an agent's pre-tool hook does.
func (e *env) hook(dir, stdin string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), append([]string{"agent-hook"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		e.t.Fatal(err)
	}
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		e.t.Fatalf("jk agent-hook: %v", err)
	}
	return out.String()
}

// The hook reads the graph state a real jkd wrote, without a daemon of its own: a name the
// workspace declares is nudged once per agent session, from any directory in the workspace, and a
// library's name is not; the session's record is under the jk home, never in the project.
func TestAgentHookNudges(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	if r := e.jk(dir, "code", "usages", "calc.Add"); r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if tables, _ := filepath.Glob(filepath.Join(e.home, "graph", "*", "table.json")); len(tables) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("jkd wrote no graph state")
		}
		time.Sleep(100 * time.Millisecond)
	}
	grep := func(pattern, session, cwd string) []string {
		in, _ := json.Marshal(map[string]any{"session_id": session, "cwd": cwd, "hook_event_name": "PreToolUse", "tool_name": "Grep",
			"tool_input": map[string]any{"pattern": pattern}})
		out := strings.TrimSpace(e.hook(dir, string(in)))
		var names []string
		for _, part := range strings.Split(out, `usages(address=\"`)[1:] {
			names = append(names, part[:strings.Index(part, `\"`)])
		}
		return names
	}
	for i, step := range []struct {
		pattern, session, cwd string
		want                  []string
	}{
		{"Add|Println", "s1", dir, []string{"Add"}},
		{"Add", "s1", dir, nil},
		{"Mul", "s1", filepath.Join(dir, "calc"), []string{"Mul"}},
		{"Println", "s2", dir, nil},
		{"Add", "s2", dir, []string{"Add"}},
	} {
		if got := grep(step.pattern, step.session, step.cwd); !slices.Equal(got, step.want) {
			t.Errorf("step %d, Grep %q in session %s: nudged %q, want %q", i, step.pattern, step.session, got, step.want)
		}
	}
	if records, _ := os.ReadDir(filepath.Join(e.home, "agent-hook")); len(records) != 2 {
		t.Errorf("session records under the jk home: %v, want two", records)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*agent-hook*")); len(left) != 0 {
		t.Errorf("the hook wrote into the project: %v", left)
	}
}

// TestAgentsWiring drives jk agents, the skill, the hook and the dependency tools over MCP
// through the real jk, jkd and Java pack: the section names what jkd serves and the Java pack's
// line, the hook turns mvn back, a second run changes nothing, a build keeps the section, and the
// dependency tools answer from the pack.
func TestAgentsWiring(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	ended := len(refreshesEnded(t, e))
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	// The refresh after it finds no AGENTS.md; it must be over before jk agents writes one, or
	// the count below would take it for the next build's.
	if got := waitRefreshes(t, e, ended+1)[ended]; got != "no section" {
		t.Errorf("the refresh after the first build ended %q, want no section", got)
	}

	r := e.jk(dir, "agents", "--all", "-v") // -v: the files it wrote
	if r.code != 0 || !strings.Contains(r.stdout, "Wired") || !strings.Contains(r.stdout, "created AGENTS.md") {
		t.Fatalf("jk agents --all: %s", r)
	}
	guide, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	for _, want := range []string{"<!-- BEGIN:jumpkick -->", "- Dependencies: MCP `call(tool=\"deps\", args={action, packages})` (add, remove, pin)", "Never add `pom.xml`", "`[java]`"} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("AGENTS.md lacks %q:\n%s", want, guide)
		}
	}
	// jkd serves rename (internal/refactor): the section gives its call, and the CLI's.
	if !strings.Contains(string(guide), "- Rename or move `file:<path>` or a type to `pkg.T`: `rename(goal=…, address=…, to=\"new\")` (`jk code rename`)") {
		t.Errorf("AGENTS.md must give rename's call, which this jkd serves:\n%s", guide)
	}
	// signature is served and the Java pack's rules say jkd changes its methods' parameters: a
	// Java workspace's section names it, a first-class tool, with its call.
	if !strings.Contains(string(guide), "- Change a function's parameters at its declaration and every call: `signature(address=") {
		t.Errorf("AGENTS.md of a Java workspace lacks the signature line:\n%s", guide)
	}
	settings, _ := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if !strings.Contains(string(settings), `"command": "jk agent-hook --deny gradle,gradlew,mvn,mvnw"`) {
		t.Errorf("settings:\n%s", settings)
	}
	for _, f := range []string{".mcp.json", "CLAUDE.md", ".cursor/mcp.json", ".cursor/rules/jk.mdc", ".vscode/mcp.json", ".gemini/settings.json", "opencode.json", ".agents/rules/jk.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("%s not written", f)
		}
	}
	if r := e.jk(dir, "agents", "--all"); r.code != 0 || !strings.Contains(r.stdout, "Already wired") {
		t.Errorf("second jk agents: %s", r)
	}

	// The hook, with the arguments the settings carry.
	deny := e.hook(dir, `{"tool_name":"Bash","tool_input":{"command":"./mvnw -q test"}}`, "--deny", "gradle,gradlew,mvn,mvnw")
	var reply struct {
		Out struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal([]byte(deny), &reply) != nil || reply.Out.Decision != "deny" {
		t.Errorf("hook on mvnw: %q", deny)
	}
	if out := e.hook(dir, `{"tool_name":"Bash","tool_input":{"command":"jk test"}}`, "--deny", "mvn"); out != "" {
		t.Errorf("hook on jk test: %q", out)
	}

	// The skill: neutral topics and the Java pack's.
	if r := e.jk(dir, "skill", "--list"); r.code != 0 || !strings.Contains(r.stdout, "dependencies") || !strings.Contains(r.stdout, "jdk") || !strings.Contains(r.stdout, "layout") {
		t.Errorf("jk skill --list: %s", r)
	}
	if r := e.jk(dir, "skill", "dependencies"); r.code != 0 || !strings.Contains(r.stdout, "# Dependencies") || !strings.Contains(r.stdout, "## Java") {
		t.Errorf("jk skill dependencies: %s", r)
	}
	if r := e.jk(dir, "skill"); r.code != 0 || !strings.HasPrefix(r.stdout, "---\nname: jk\n") || !strings.Contains(r.stdout, "rename(") || strings.Contains(r.stdout, "move(") {
		t.Errorf("jk skill: %s", r)
	}

	// A build keeps the section as it is (nothing it says changed): the refresh after it, once
	// jkd's log says it ended, left the file alone.
	ended = len(refreshesEnded(t, e))
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if got := waitRefreshes(t, e, ended+1)[ended]; got != "unchanged" {
		t.Errorf("the refresh after the build ended %q, want unchanged", got)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md")); string(after) != string(guide) {
		t.Errorf("a build rewrote an up-to-date section:\n%s", after)
	}

	// MCP: the dependency tools are listed and answer from the Java pack.
	// The section is the playbook: the instructions only point at it.
	c := e.mcp(dir)
	init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	if instr, _ := init["instructions"].(string); !strings.HasPrefix(instr, "The playbook is the JumpKick section of AGENTS.md.") || len(instr) > 120 {
		t.Errorf("instructions in a project with jk's section: %q, want one line pointing at it", instr)
	}
	c.notify("notifications/initialized")
	list := c.call("tools/list", map[string]any{"extended": true})
	b, _ := json.Marshal(list)
	for _, name := range []string{`"deps"`, `"why"`, `"outdated"`, `"update"`, `"graph"`, `"slowest"`} {
		if !bytes.Contains(b, []byte(`"name":`+name)) {
			t.Errorf("tools/list lacks %s", name)
		}
	}
	if text, isErr := c.tool("why", map[string]any{"package": "junit-jupiter-api"}); isErr || !strings.Contains(text, "maven:org.junit.jupiter:junit-jupiter-api@6.1.3") {
		t.Errorf("why: %v %s", isErr, text)
	}
	if text, isErr := c.tool("graph", nil); isErr || !strings.Contains(text, "maven:org.apache.commons:commons-lang3 3.21.0") {
		t.Errorf("graph: %v %s", isErr, text)
	}
	if text, isErr := c.tool("skill", map[string]any{"topic": "layout"}); isErr || !strings.Contains(text, "# Layout (Java)") {
		t.Errorf("skill layout: %v %s", isErr, text)
	}

	if r := e.jk(dir, "agents", "--remove"); r.code != 0 || !strings.Contains(r.stdout, "Removed jk") {
		t.Errorf("jk agents --remove: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil {
		t.Error("AGENTS.md (only jk's section) left behind")
	}
}

// jk agents -R takes out everything jk agents -A wrote, through the real jk and jkd: the project
// is byte for byte what it was, and so is the home after --global and --global -R (every host's
// files, created directories included).
func TestAgentsRemoveLeavesNothing(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	home := ""
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			home = v
		}
	}
	if home == "" || !strings.HasPrefix(home, os.TempDir()) && !strings.Contains(home, "/var/tmp/") {
		t.Fatalf("the test's HOME %q is not private", home)
	}
	// A user file of a host's that jk merges into: it must come back as it was.
	if err := os.MkdirAll(filepath.Join(dir, ".zed"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".zed", "settings.json"), "{\n  \"theme\": \"One Dark\"\n}\n")
	snap := func(root string) map[string]string {
		out := map[string]string{}
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			if d.IsDir() {
				// jk's own state under the home is not the agents' wiring.
				if rel == ".jk" || rel == "jkhome" || strings.HasPrefix(rel, ".cache") {
					return filepath.SkipDir
				}
				out[rel+"/"] = ""
				return nil
			}
			b, _ := os.ReadFile(p)
			out[rel] = string(b)
			return nil
		})
		return out
	}
	diff := func(what string, before, after map[string]string) {
		t.Helper()
		for k, v := range after {
			if b, ok := before[k]; !ok {
				t.Errorf("%s: %s left behind", what, k)
			} else if b != v {
				t.Errorf("%s: %s changed:\n%s", what, k, v)
			}
		}
		for k := range before {
			if _, ok := after[k]; !ok {
				t.Errorf("%s: %s is gone", what, k)
			}
		}
	}
	project, homeBefore := snap(dir), snap(home)
	if r := e.jk(dir, "agents", "--all"); r.code != 0 || !strings.Contains(r.stdout, "codex") {
		t.Fatalf("jk agents --all: %s", r)
	}
	if r := e.jk(dir, "agents", "--remove"); r.code != 0 {
		t.Fatalf("jk agents --remove: %s", r)
	}
	diff("project", project, snap(dir))
	if r := e.jk(dir, "agents", "--global", "--all"); r.code != 0 {
		t.Fatalf("jk agents --global --all: %s", r)
	}
	if len(snap(home)) == len(homeBefore) {
		t.Errorf("--global wrote nothing under the home")
	}
	if r := e.jk(dir, "agents", "--global", "--remove"); r.code != 0 {
		t.Fatalf("jk agents --global --remove: %s", r)
	}
	diff("home", homeBefore, snap(home))
}
