package e2e

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// jk does what it is asked, whoever asks and wherever it points: an MCP session works in another
// project than the one it started in, and POST /api/jobs starts an install there, with no
// configuration and nobody asked. What an agent may do is its host's permission mode to decide.
func TestAgentsAreNotHeld(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	other := fixture(t, "tiny")

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	for _, d := range []string{dir, other} {
		if text, isErr := c.tool("build", map[string]any{"kind": "build", "dir": d}); isErr || !strings.HasPrefix(text, "OK build tiny ·") {
			t.Fatalf("build in %s: %q (isError %v)\nstderr: %s", d, text, isErr, c.stderrText())
		}
	}
	if text, isErr := c.tool("call", map[string]any{"tool": "history", "args": map[string]any{"dir": other}}); isErr {
		t.Errorf("call(history, dir=<another project>): %q", text)
	}

	h := e.httpClient(e.status())
	unopened := fixture(t, "tiny") // no jk has opened it
	resp, body := h.do("POST", "/api/jobs", map[string]any{"verb": "install", "dir": unopened}, true)
	var out protocol.JobOutcome
	if resp.StatusCode != 202 || json.Unmarshal(body, &out) != nil || out.Job == 0 {
		t.Fatalf("install over HTTP: %d %s", resp.StatusCode, body)
	}
	deadline := time.Now().Add(60 * time.Second)
	for !inHistory(t, h, unopened, "install") {
		if time.Now().After(deadline) {
			t.Fatal("no install in the history")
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
