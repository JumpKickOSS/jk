package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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
	t.Run("a refactoring's proof runs in the agent's environment", func(t *testing.T) { mcpProofsInTheAgentsEnv(t, e.sub(t)) })
	t.Run("run starts the program in the agent's environment", func(t *testing.T) { mcpRunInTheAgentsEnv(t, e.sub(t)) })
}

// agentMCP is a `jk mcp` session in dir started with the env's variables and extra (the agent's
// environment), initialized.
func (e *env) agentMCP(t *testing.T, dir string, extra ...string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "mcp")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), extra...)
	cmd.SysProcAttr = e.attr
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	c := startMCP(t, cmd)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	return c
}

// runRecords are the workspace's history records, oldest first.
func (e *env) runRecords(t *testing.T, dir string) []runRecord {
	t.Helper()
	var out []runRecord
	for n := 1; ; n++ {
		r := e.jk(dir, "-O", "jsonl", "history", "show", strconv.Itoa(n))
		if r.code != 0 {
			return out
		}
		for _, line := range strings.Split(r.stdout, "\n") {
			var rec runRecord
			if json.Unmarshal([]byte(line), &rec) == nil && rec.Type == "history-record" {
				out = append(out, rec)
			}
		}
	}
}

type runRecord struct {
	Type    string `json:"type"`
	Job     int64  `json:"job"`
	Verb    string `json:"verb"`
	Trigger string `json:"trigger"`
	Status  string `json:"status"`
	Tests   *struct {
		Total, Passed, Failed, Replayed int
	} `json:"tests"`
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
	// A variable no test reads, whose value must reach no log, record or HTTP answer.
	const secret = "e2e-agent-env-value-9f3c1d"
	c := e.agentMCP(t, dir, "E2E_AGENT_MARK=agent", "E2E_AGENT_SECRET="+secret)
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny ·") {
		t.Fatalf("build in the agent's environment: %q\nstderr: %s", text, c.stderrText())
	}

	// The environment is the job's, never shown: not in the record jk history shows, the job's
	// HTTP representation and event stream, its history route, nor any file under the home
	// (the daemon log, the journal, the session log).
	hist := e.jk(dir, "-O", "jsonl", "history", "show", "1")
	var job int64
	for _, line := range strings.Split(hist.stdout, "\n") {
		var rec struct {
			Type string `json:"type"`
			Job  int64  `json:"job"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Type == "history-record" {
			job = rec.Job
		}
	}
	if job == 0 {
		t.Fatalf("no history record: %s", hist)
	}
	h := e.httpClient(e.status())
	seen := map[string]string{"jk history show -O jsonl": hist.stdout + hist.stderr}
	for _, path := range []string{"/api/jobs/" + strconv.FormatInt(job, 10), "/api/jobs/" + strconv.FormatInt(job, 10) + "/events",
		"/api/history?dir=" + url.QueryEscape(dir)} {
		_, b := h.do(http.MethodGet, path, nil, true)
		seen[path] = string(b)
	}
	_ = filepath.WalkDir(e.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, err := os.ReadFile(p); err == nil {
				seen[p] = string(b)
			}
		}
		return nil
	})
	for where, text := range seen {
		if strings.Contains(text, secret) {
			t.Errorf("the agent's environment shows in %s", where)
		}
	}
	if len(seen) < 5 {
		t.Errorf("read only %d places", len(seen))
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
	// signature is first-class where jkd serves it (internal/refactor does), not behind call.
	for _, want := range []string{"build", "usages", "rename", "signature", "skill", "call"} {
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
	text = anchorsSaid(t, e, dir, text)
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
	if text = anchorsSaid(t, e, dir, text); strings.Contains(text, "Your edit changed") {
		t.Errorf("after fixing every use: %q", text)
	}
}

// anchorsSaid is a verdict with what its anchor check found: when the check outlasted the verdict's
// wait, the verdict says which file will have it for this build, and that file is read as told.
func anchorsSaid(t *testing.T, e *env, dir, text string) string {
	t.Helper()
	m := regexp.MustCompile(`Stale anchors are still being checked: read (\S+) for build #(\d+)`).FindStringSubmatch(text)
	if m == nil {
		return text
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(dir, m[1]))
		if filepath.IsAbs(m[1]) {
			b, _ = os.ReadFile(m[1])
		}
		if strings.HasPrefix(string(b), "# Stale anchors after build "+m[2]+"\n") {
			return text + "\n" + string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never had the result of build #%s:\n%s", m[1], m[2], b)
		}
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
	text = anchorsSaid(t, e, dir, text)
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
	text = anchorsSaid(t, e, dir, text)
	t.Logf("a's verdict:\n%s", text)
	if !strings.Contains(text, "W codex") || !strings.Contains(text, "APP_PORT") {
		t.Errorf("a's verdict lacks the overlap: %q", text)
	}
	write(t, filepath.Join(dir, ".env"), "# the port\nAPP_PORT=9093\nDB_URL=postgres://localhost/app\n")
	text, _ = b.tool("build", map[string]any{"kind": "build"})
	if text = anchorsSaid(t, e, dir, text); !strings.Contains(text, "W claude-code") || !strings.Contains(text, "also editing .env") {
		t.Errorf("b after editing .env too (a shared file): %q", text)
	}
}

// mcpReachesOffListTools: the in-band route through a real `jk mcp` session: a host lets the model call only the tools
// tools/list returned, so the skill card names skill(tool=…), which answers an off-list tool's
// card and, given args, calls it on the same session.
func mcpReachesOffListTools(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	list := c.call("tools/list", map[string]any{})
	for _, x := range list["tools"].([]any) {
		tl := x.(map[string]any)
		if n := tl["name"]; n == "history" || n == "read" || n == "status" {
			t.Errorf("%s is on the default list", n)
		} else if d, _ := tl["description"].(string); n == "skill" && !strings.Contains(d, "tool= an unlisted tool's card") {
			t.Errorf("the skill card does not give the route to off-list tools: %s", d)
		}
	}
	if text, isErr := c.tool("build", map[string]any{"kind": "build"}); isErr || !strings.HasPrefix(text, "OK build tiny ·") {
		t.Fatalf("build: %q\nstderr: %s", text, c.stderrText())
	}
	card, isErr := c.tool("skill", map[string]any{"tool": "history"})
	if isErr || !strings.HasPrefix(card, "Card of `history`; skill(tool=\"history\", args={}) runs it") || !strings.Contains(card, `"inputSchema"`) {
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

// mcpProofsInTheAgentsEnv: after an agent's build(), a rename and a signature change it makes run
// their check build and their test run in the agent's environment, as its build() ran: the test
// that reads a variable only the agent's environment holds passes there, and the proof's test run
// replays the tests of the packages the change left alone from the go command's cache (go keys a
// test's result on the variables it read; the edited package's test may run, or replay too when
// its test binary came out the same). Run in jkd's minimal environment (a module cache, a proxy
// or flags the agent named, dropped), the test fails and nothing is replayed: wp3's 685 s
// signature call.
func mcpProofsInTheAgentsEnv(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "agent_test.go"), "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\n"+
		"func TestAgentsEnv(t *testing.T) {\n\tif v := os.Getenv(\"E2E_AGENT_MARK\"); v != \"agent\" {\n\t\tt.Fatalf(\"E2E_AGENT_MARK=%q\", v)\n\t}\n}\n")
	if err := os.MkdirAll(filepath.Join(dir, "extra"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "extra", "extra.go"), "package extra\n\n// Twice is 2n.\nfunc Twice(n int) int { return 2 * n }\n")
	write(t, filepath.Join(dir, "extra", "extra_test.go"), "package extra\n\nimport \"testing\"\n\n"+
		"func TestTwice(t *testing.T) {\n\tif Twice(2) != 4 {\n\t\tt.Fatal(\"2*2\")\n\t}\n}\n")
	c := e.agentMCP(t, dir, "E2E_AGENT_MARK=agent")
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test tiny ·") {
		t.Fatalf("build(): %q\nstderr: %s", text, c.stderrText())
	}
	// proofRun is the last test run a refactoring made: every test but the edited package's one
	// replayed, none failed.
	proofRun := func(what string, before int) {
		t.Helper()
		recs := e.runRecords(t, dir)
		var last *runRecord
		for i := before; i < len(recs); i++ {
			if recs[i].Verb == "test" {
				last = &recs[i]
			}
		}
		if last == nil || last.Tests == nil {
			t.Fatalf("%s: no test run after the build(): %+v", what, recs[before:])
		}
		if last.Tests.Failed != 0 || last.Tests.Replayed < last.Tests.Total-1 {
			t.Errorf("%s's test run: %d tests, %d replayed, %d failed; want at least all but the edited package's 1 replayed",
				what, last.Tests.Total, last.Tests.Replayed, last.Tests.Failed)
		}
	}
	n := len(e.runRecords(t, dir))
	out, isErr := c.tool("rename", map[string]any{"address": "extra.Twice", "to": "Double", "check": true})
	if isErr || !strings.Contains(out, "Renamed") || strings.Contains(out, "Not done") {
		t.Fatalf("rename: %s\n%s", out, e.jkdLogTail())
	}
	proofRun("rename", n)
	n = len(e.runRecords(t, dir))
	out, isErr = c.tool("signature", map[string]any{"address": "extra.Double", "params": []string{"n", "k int <- 2"}, "check": true})
	if isErr || !strings.Contains(out, "Changed the parameters of extra.Double") {
		t.Fatalf("signature: %s\n%s", out, e.jkdLogTail())
	}
	proofRun("signature", n)
}

// mcpRunInTheAgentsEnv: run's build and the program it starts get the agent's environment, as
// jk run from its shell would.
func mcpRunInTheAgentsEnv(t *testing.T, e *env) {
	dir := fixture(t, "duo")
	write(t, filepath.Join(dir, "app", "main.go"), `// Command app says its mark and serves.
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	fmt.Println("mark=" + os.Getenv("E2E_AGENT_MARK"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	fmt.Println("listening on", ln.Addr())
	_ = http.Serve(ln, nil)
}
`)
	c := e.agentMCP(t, dir, "E2E_AGENT_MARK=agent")
	text, isErr := c.tool("run", map[string]any{"action": "start", "timeout_s": 120})
	if isErr || !strings.HasPrefix(text, "READY") {
		t.Fatalf("run start: %q\n%s", text, c.stderrText())
	}
	defer c.tool("run", map[string]any{"action": "stop"})
	if text, _ := c.tool("run", map[string]any{"action": "logs", "request": "mark"}); !strings.Contains(text, "mark=agent") {
		t.Errorf("the program's environment is not the agent's: %q", text)
	}
}
