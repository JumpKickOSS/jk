package e2e

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// The agent channel's boundaries through the real jk and jkd: an MCP session from `jk mcp` builds
// its project but is refused a dir outside it; POST /api/jobs refuses a verb off its allow-list;
// an outward verb the operator allowed waits on a decision and starts once a person accepts it.
func TestAgentChannelBoundaries(t *testing.T) {
	e := newEnv(t)
	if err := os.MkdirAll(e.home, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.home, "config.toml"), "[agent]\nhttp-verbs = [\"build\", \"install\"]\n")
	dir := fixture(t, "tiny")
	other := fixture(t, "tiny")

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "build"}); isErr || !strings.HasPrefix(text, "OK build tiny ·") {
		t.Fatalf("the loop's build: %q (isError %v)\nstderr: %s", text, isErr, c.stderrText())
	}
	for _, tool := range []string{"build", "diagnostics", "project"} {
		text, isErr := c.tool(tool, map[string]any{"dir": other})
		if !isErr || !strings.HasPrefix(text, "refused: "+other+" is outside this session's workspace") || !strings.Contains(text, "ask the person") ||
			strings.Contains(text, "confine = false") || strings.Contains(text, "config.toml") {
			t.Errorf("%s(dir=<another project>): %q (isError %v)", tool, text, isErr)
		}
	}
	if text, isErr := c.tool("call", map[string]any{"tool": "history", "args": map[string]any{"dir": other}}); !isErr || !strings.HasPrefix(text, "refused: ") {
		t.Errorf("call(history, dir=<another project>): %q (isError %v)", text, isErr)
	}
	if text, isErr := c.tool("diagnostics", map[string]any{"dir": filepath.Join(dir, "calc")}); isErr {
		t.Errorf("a dir inside the project: %q", text)
	}

	h := e.httpClient(e.status())
	if resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "publish", "dir": dir}, true); resp.StatusCode != 403 || !strings.Contains(string(body), "http-verbs") {
		t.Errorf("publish over HTTP: %d %s", resp.StatusCode, body)
	}
	resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "install", "dir": dir}, true)
	var held struct {
		Status, Decision, Question string
	}
	if resp.StatusCode != 202 || json.Unmarshal(body, &held) != nil || held.Status != "needs-decision" || held.Decision == "" {
		t.Fatalf("install over HTTP: %d %s", resp.StatusCode, body)
	}
	// Held: listed as a decision waiting, and no job of the verb runs or ran.
	if _, body := h.do("GET", "/api/decisions", nil, true); !strings.Contains(string(body), held.Decision) || !strings.Contains(string(body), "install") {
		t.Errorf("the decision is not listed: %s", body)
	}
	if jobs := jobsOf(t, h, "install"); len(jobs) != 0 || inHistory(t, h, dir, "install") {
		t.Fatalf("install started before its decision: %+v", jobs)
	}
	if resp, body := h.do("POST", "/api/decisions/"+held.Decision, map[string]any{"action": "accept"}, true); resp.StatusCode != 200 {
		t.Fatalf("accept: %d %s", resp.StatusCode, body)
	}
	deadline := time.Now().Add(60 * time.Second)
	for len(jobsOf(t, h, "install")) == 0 && !inHistory(t, h, dir, "install") {
		if time.Now().After(deadline) {
			t.Fatal("no install job after the decision was accepted")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// inHistory reports whether the journal of dir holds a run of verb.
func inHistory(t *testing.T, h *httpClient, dir, verb string) bool {
	t.Helper()
	_, body := h.do("GET", "/api/history?dir="+url.QueryEscape(dir), nil, true)
	var rows []map[string]any
	_ = json.Unmarshal(body, &rows)
	for _, r := range rows {
		if r["kind"] == verb || r["verb"] == verb {
			return true
		}
	}
	return false
}

// jobsOf is the daemon's jobs of verb, live or recent, as GET /api/status lists them.
func jobsOf(t *testing.T, h *httpClient, verb string) []protocol.JobSummary {
	t.Helper()
	_, body := h.do("GET", "/api/status", nil, true)
	var st protocol.StatusResult
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	var out []protocol.JobSummary
	for _, j := range st.Jobs {
		if j.Verb == verb {
			out = append(out, j)
		}
	}
	return out
}
