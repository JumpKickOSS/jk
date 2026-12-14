package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpClient drives `jk mcp` over its stdio: one JSON-RPC object per line each way.
type mcpClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     io.WriteCloser
	mu     sync.Mutex
	nextID int
	waits  map[int]chan map[string]any
	stderr strings.Builder
}

func (e *env) mcp(dir string) *mcpClient { return e.mcpFor(e.t, dir) }

// mcpFor is mcp with t's cleanup ending the client: a subtest's, so that a client working in
// the subtest's directory is gone before the directory is removed (Windows keeps a process's
// working directory from being removed).
func (e *env) mcpFor(t *testing.T, dir string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "mcp")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	cmd.SysProcAttr = e.attr
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	return startMCP(t, cmd)
}

// startMCP starts cmd, an MCP server on stdio, and drives it.
func startMCP(t *testing.T, cmd *exec.Cmd) *mcpClient {
	t.Helper()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &mcpClient{t: t, cmd: cmd, in: in, waits: map[int]chan map[string]any{}}
	cmd.Stderr = &lockedWriter{mu: &c.mu, b: &c.stderr}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			id, ok := m["id"].(float64)
			if !ok || m["method"] != nil {
				continue // a notification or a server request
			}
			c.mu.Lock()
			ch := c.waits[int(id)]
			delete(c.waits, int(id))
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}()
	t.Cleanup(func() {
		in.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
	})
	return c
}

type lockedWriter struct {
	mu *sync.Mutex
	b  *strings.Builder
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// call sends a request and waits for its response.
func (c *mcpClient) call(method string, params any) map[string]any {
	c.t.Helper()
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan map[string]any, 1)
	c.waits[id] = ch
	c.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
	select {
	case m := <-ch:
		if e, ok := m["error"]; ok {
			c.t.Fatalf("%s: error %v\nstderr: %s", method, e, c.stderrText())
		}
		r, _ := m["result"].(map[string]any)
		return r
	case <-time.After(5 * time.Minute):
		c.t.Fatalf("%s: no answer\nstderr: %s", method, c.stderrText())
	}
	return nil
}

func (c *mcpClient) notify(method string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	_, _ = c.in.Write(append(b, '\n'))
}

func (c *mcpClient) stderrText() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stderr.String()
}

// tool calls a tool and returns its text and whether it was flagged an error.
func (c *mcpClient) tool(name string, args map[string]any) (string, bool) {
	c.t.Helper()
	r := c.call("tools/call", map[string]any{"name": name, "arguments": args})
	var sb strings.Builder
	content, _ := r["content"].([]any)
	for _, x := range content {
		if m, ok := x.(map[string]any); ok && m["type"] == "text" {
			sb.WriteString(fmt.Sprint(m["text"]))
		}
	}
	if sc, ok := r["structuredContent"]; ok {
		b, _ := json.Marshal(sc)
		sb.WriteString("\n" + string(b))
	}
	isErr, _ := r["isError"].(bool)
	return sb.String(), isErr
}

// `jk mcp` sessions on the tiny fixture in one home, each subtest a session of its own on a fresh
// copy.
func TestMCPOverStdio(t *testing.T) {
	e := newEnv(t)
	t.Run("an agent's loop", func(t *testing.T) { mcpAgentLoop(t, e.sub(t)) })
	t.Run("reaches off-list tools", func(t *testing.T) { mcpReachesOffListTools(t, e.sub(t)) })
	t.Run("builds in the agent's environment", func(t *testing.T) { mcpBuildsInTheAgentsEnv(t, e.sub(t)) })
}

// mcpBuildsInTheAgentsEnv: a build an agent starts over `jk mcp` runs in the environment the agent
// started jk mcp in, as a jk build from the agent's shell would, not in jkd's minimal one: a test
// that reads a variable only the agent's environment holds passes. (Woodpecker in the agent bench:
// the module cache and proxy the agent's shell named were dropped, so the first build() compiled
// and ran every Go test again, e2e/BENCH.md wp3, JK-7PA8R.)
func mcpBuildsInTheAgentsEnv(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "agent_test.go"), "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestAgentsEnv(t *testing.T) {\n\tif v := os.Getenv(\"E2E_AGENT_MARK\"); v != \"agent\" {\n\t\tt.Fatalf(\"E2E_AGENT_MARK=%q\", v)\n\t}\n}\n")
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "mcp")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), "E2E_AGENT_MARK=agent")
	cmd.SysProcAttr = e.attr
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, cmd)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny ·") {
		t.Fatalf("build in the agent's environment: %q\nstderr: %s", text, c.stderrText())
	}
}

// mcpAgentLoop: an agent's loop over `jk mcp`: initialize, the tool list, a passing build (OK), a
// broken edit (FAIL with the located diagnostic and its source line), diagnostics, details,
// history, status.
func mcpAgentLoop(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	c := e.mcpFor(t, dir)

	init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	if info, _ := init["serverInfo"].(map[string]any); info["name"] != "jkd" {
		t.Fatalf("initialize: %v", init)
	}
	c.notify("notifications/initialized")

	list := c.call("tools/list", map[string]any{})
	var names []string
	for _, x := range list["tools"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"build", "usages"} {
		if !strings.Contains(" "+strings.Join(names, " ")+" ", " "+want+" ") {
			t.Errorf("tools/list lacks %s: %v", want, names)
		}
	}

	t0 := time.Now()
	text, isErr := c.tool("build", map[string]any{"kind": "build"})
	t.Logf("build (OK) in %v: %q", time.Since(t0).Round(time.Millisecond), text)
	if isErr || !strings.HasPrefix(text, "OK build tiny ·") {
		t.Fatalf("passing build: %q (isError %v)\nstderr: %s", text, isErr, c.stderrText())
	}

	write(t, filepath.Join(dir, "calc", "calc.go"), "package calc\n\nfunc Add(a, b int) int { return a + undefinedThing }\n\nfunc Mul(a, b int) int { return a * b }\n")
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	t.Logf("build (FAIL): %q", text)
	if !strings.HasPrefix(text, "FAIL build tiny · 1 error ·") || !strings.Contains(text, "E calc/calc.go:3:") ||
		!strings.Contains(text, "undefinedThing") || !strings.Contains(text, "  3|\tfunc Add(a, b int) int { return a + undefinedThing }") {
		t.Errorf("failing build verdict: %q", text)
	}

	text, _ = c.tool("diagnostics", map[string]any{})
	if !strings.Contains(text, "calc/calc.go:3:") {
		t.Errorf("diagnostics: %q", text)
	}
	text, _ = c.tool("details", map[string]any{})
	if !strings.Contains(text, "diagnostic") {
		t.Errorf("details: %.400q", text)
	}
	text, _ = c.tool("history", map[string]any{})
	if !strings.Contains(text, "failed") || !strings.Contains(text, "succeeded") {
		t.Errorf("history: %.600q", text)
	}
	text, _ = c.tool("status", map[string]any{})
	if !strings.Contains(text, "daemon") || !strings.Contains(text, "pid") {
		t.Errorf("status: %.400q", text)
	}
}

// Anchors pushed after an edit: a variable renamed in .env makes the next passing build's verdict
// (and jk-anchors.md, which jk-results.md names) list the Dockerfile, shell and Go uses still under the old name; a decoy edit
// (a value, a comment) lists nothing. The session's first call made the workspace graph-active.
func TestAnchorsAfterAnEdit(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "anchors")
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")

	text, _ := c.tool("build", map[string]any{"kind": "build"})
	if !strings.HasPrefix(text, "OK build") || strings.Contains(text, "Your edit changed") {
		t.Fatalf("first build: %q", text)
	}
	// The session made the workspace graph-active, so its builds refresh the graph; index it now.
	if r := e.jk(dir, "code", "status", "--refresh"); r.code != 0 || strings.Contains(r.stdout, "not indexed") {
		t.Fatalf("graph: %s", r)
	}

	// A decoy: a value and a comment change, no name does.
	write(t, filepath.Join(dir, ".env"), "# the port\nAPP_PORT=9090\nDB_URL=postgres://localhost/app\n")
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	if !strings.HasPrefix(text, "OK build") || strings.Contains(text, "Your edit changed") {
		t.Errorf("decoy edit: %q", text)
	}

	// The rename.
	write(t, filepath.Join(dir, ".env"), "# the port\nSERVER_PORT=9090\nDB_URL=postgres://localhost/app\n")
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	t.Logf("verdict after the rename:\n%s", text)
	want := "Your edit changed these names; these places still use the old one:\n" +
		"  env:APP_PORT, now SERVER_PORT: "
	if !strings.HasPrefix(text, "OK build") || !strings.Contains(text, want) ||
		!strings.Contains(text, "Dockerfile:2") || !strings.Contains(text, "scripts/run.sh:2 and 1 more line") || !strings.Contains(text, "cmd/app/main.go:9") {
		t.Errorf("verdict after the rename: %q", text)
	}
	if strings.Contains(text, "DB_URL") || strings.Contains(text, ".env:") {
		t.Errorf("the verdict names what the edit did not make stale: %q", text)
	}
	// The results file said at once that the check runs; its result file has the same section.
	if b, _ := os.ReadFile(e.out(dir, "jk-results.md")); !strings.Contains(string(b), "## Stale anchors being checked") {
		t.Errorf("jk-results.md does not say the check runs:\n%s", b)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		b, _ := os.ReadFile(e.out(dir, "jk-anchors.md"))
		if strings.Contains(string(b), "## Your edit changed these names; these places still use the old one") && strings.Contains(string(b), "Dockerfile:2") {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("jk-anchors.md lacks the section:\n%s", b)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// usages file:.env leads with what its edit left.
	if r := e.jk(dir, "code", "usages", "file:.env"); r.code != 0 || !strings.Contains(r.stdout, "env:APP_PORT, now SERVER_PORT") {
		t.Errorf("usages file:.env: %s", r)
	}

	// Fixing the uses: the next verdict says nothing.
	write(t, filepath.Join(dir, "Dockerfile"), "FROM alpine\nCMD [\"sh\", \"-c\", \"app --port $SERVER_PORT\"]\n")
	write(t, filepath.Join(dir, "scripts", "run.sh"), "#!/bin/sh\necho \"starting on ${SERVER_PORT}\"\nexec app --db \"$DB_URL\" --port \"$SERVER_PORT\"\n")
	write(t, filepath.Join(dir, "cmd", "app", "main.go"), "// Command app serves on SERVER_PORT.\npackage main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() { fmt.Println(os.Getenv(\"SERVER_PORT\")) }\n")
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	if strings.Contains(text, "Your edit changed") {
		t.Errorf("after fixing every use: %q", text)
	}
}

// Two sessions editing what meets: one edits .env's APP_PORT (it defines the variable), the other
// the Dockerfile that reads it; each passing build after says once that the other session is
// editing env APP_PORT, and both editing one file say its name (the old engine's Overlaps).
func TestOverlapsAcrossSessions(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "anchors")
	open := func(name string) *mcpClient {
		c := e.mcp(dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": name, "version": "1"}})
		c.notify("notifications/initialized")
		return c
	}
	a, b := open("claude-code"), open("codex")
	if text, _ := a.tool("build", map[string]any{"kind": "build"}); !strings.HasPrefix(text, "OK build") {
		t.Fatalf("first build: %q", text)
	}
	if r := e.jk(dir, "code", "status", "--refresh"); r.code != 0 || strings.Contains(r.stdout, "not indexed") {
		t.Fatalf("graph: %s", r)
	}

	write(t, filepath.Join(dir, ".env"), "# the port\nAPP_PORT=9091\nDB_URL=postgres://localhost/app\n")
	text, _ := a.tool("build", map[string]any{"kind": "build"})
	if strings.Contains(text, "also editing") {
		t.Errorf("nobody else edits yet: %q", text)
	}
	write(t, filepath.Join(dir, "Dockerfile"), "FROM alpine\nCMD [\"sh\", \"-c\", \"app --port  $APP_PORT\"]\n")
	text, _ = b.tool("build", map[string]any{"kind": "build"})
	t.Logf("b's verdict:\n%s", text)
	if !strings.Contains(text, "W claude-code") || !strings.Contains(text, "is also editing") || !strings.Contains(text, "APP_PORT") {
		t.Errorf("b's verdict lacks the overlap at APP_PORT: %q", text)
	}
	text, _ = b.tool("build", map[string]any{"kind": "build"})
	if strings.Contains(text, "also editing") {
		t.Errorf("told once: %q", text)
	}
	write(t, filepath.Join(dir, ".env"), "# the port\nAPP_PORT=9092\nDB_URL=postgres://localhost/app\n")
	text, _ = a.tool("build", map[string]any{"kind": "build"})
	t.Logf("a's verdict:\n%s", text)
	if !strings.Contains(text, "W codex") || !strings.Contains(text, "APP_PORT") {
		t.Errorf("a's verdict lacks the overlap: %q", text)
	}
	write(t, filepath.Join(dir, ".env"), "# the port\nAPP_PORT=9093\nDB_URL=postgres://localhost/app\n")
	text, _ = b.tool("build", map[string]any{"kind": "build"})
	if !strings.Contains(text, "W claude-code") || !strings.Contains(text, "also editing .env") {
		t.Errorf("b after editing .env too (a shared file): %q", text)
	}
}

// mcpReachesOffListTools: the in-band route through a real `jk mcp` session: a host lets the model call only the tools
// tools/list returned, so the instructions name skill(tool=…), which answers an off-list tool's
// card and, given args, calls it on the same session.
func mcpReachesOffListTools(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	c := e.mcpFor(t, dir)
	init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	instr, _ := init["instructions"].(string)
	if !strings.Contains(instr, `skill(tool="history")`) || strings.Contains(instr, "extended") {
		t.Errorf("instructions: %s", instr)
	}
	c.notify("notifications/initialized")
	list := c.call("tools/list", map[string]any{})
	for _, x := range list["tools"].([]any) {
		if n := x.(map[string]any)["name"]; n == "history" || n == "read" || n == "status" {
			t.Errorf("%s is on the default list", n)
		}
	}
	if text, isErr := c.tool("build", map[string]any{"kind": "build"}); isErr || !strings.HasPrefix(text, "OK build tiny ·") {
		t.Fatalf("build: %q\nstderr: %s", text, c.stderrText())
	}
	card, isErr := c.tool("skill", map[string]any{"tool": "history"})
	if isErr || !strings.HasPrefix(card, "Card of `history`; skill(tool=\"history\", args={…}) runs it") || !strings.Contains(card, `"inputSchema"`) {
		t.Errorf("card: %q", card)
	}
	text, isErr := c.tool("skill", map[string]any{"tool": "history", "args": map[string]any{"limit": 1}})
	if isErr || !strings.Contains(text, `"succeeded"`) {
		t.Errorf("history through skill: %.600q", text)
	}
	text, isErr = c.tool("skill", map[string]any{"tool": "status", "args": map[string]any{}})
	if isErr || !strings.Contains(text, "pid") {
		t.Errorf("status through skill: %.400q", text)
	}
	text, isErr = c.tool("skill", map[string]any{"tool": "read", "args": map[string]any{"address": "calc.Add"}})
	t.Logf("read through skill: %q", text)
	if isErr || !strings.Contains(text, "func Add") {
		t.Errorf("read through skill: %.600q", text)
	}
	// A tool that writes: skill runs nothing, call runs it (and call is not read-only, so a host
	// that asks before a tool that writes asks there).
	if text, isErr = c.tool("skill", map[string]any{"tool": "bind", "args": map[string]any{"dir": dir}}); isErr || !strings.Contains(text, "Nothing ran.") {
		t.Errorf("bind through skill: %q", text)
	}
	if text, isErr = c.tool("call", map[string]any{"tool": "bind", "args": map[string]any{"dir": dir}}); isErr {
		t.Errorf("bind through call: %q", text)
	}
}
