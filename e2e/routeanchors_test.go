package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A route anchor links a TypeScript client to a Go server in one workspace (the routes fixture:
// a Go module serving GET and POST /api/orders with net/http, a Node package requesting them with
// fetch and reading SHOP_API_URL, which its .env sets). Each channel an agent reads carries the
// link: `jk code usages` of the route in text and -O jsonl (the server's definition, the client's
// requests, graded), a file's anchors (usages file:), and through MCP usages, find and a kind's
// list (route:*).
func TestRouteLinksTypeScriptClientToGoServer(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routes")

	r := e.jk(dir, "code", "usages", "route:GET /api/orders/{id}")
	if r.code != 0 || !strings.Contains(r.stdout, "route:GET /api/orders/{}: 1 definition, 1 use") ||
		!containsInOrder(r.stdout, "defined:", "api/main.go:12", "used:", "web/src/orders.ts:5 (inferred)") {
		t.Errorf("jk code usages of the route:\n%s", r)
	}

	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:GET /api/orders/{id}")
	sites := map[string]string{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" {
			sites[ev["file"].(string)] = ev["rel"].(string) + " " + ev["grade"].(string) + " " + ev["target"].(string)
		}
	}
	if sites["api/main.go"] != "defines declared route:GET /api/orders/{}" || sites["web/src/orders.ts"] != "uses inferred route:GET /api/orders/{}" || len(sites) != 2 {
		t.Errorf("-O jsonl sites %v:\n%s", sites, r.stdout)
	}
	if sum := summaryOf(t, r, "graph-usages"); sum["complete"] == true {
		t.Errorf("an anchor answer claims completeness: %v", sum)
	}

	r = e.jk(dir, "code", "usages", "file:web/src/orders.ts")
	for _, want := range []string{"L2 env:SHOP_API_URL: web/.env:1", "L5 route:GET /api/orders/{}: api/main.go:12", "L10 route:POST /api/orders: api/main.go:13"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usages file:web/src/orders.ts lacks %q:\n%s", want, r)
		}
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("usages", map[string]any{"address": "route:POST /api/orders"})
	if !containsInOrder(text, "route:POST /api/orders: 1 definition, 1 use", "api/main.go:13", "web/src/orders.ts:10 (inferred)") {
		t.Errorf("MCP usages of the route:\n%s", text)
	}
	text, _ = c.tool("find", map[string]any{"name": "*orders*"})
	if !strings.Contains(text, "route:GET /api/orders/{}  1 definition, 1 use") || !strings.Contains(text, "route:POST /api/orders  1 definition, 1 use") {
		t.Errorf("MCP find:\n%s", text)
	}
	text, _ = c.tool("usages", map[string]any{"address": "route:*"})
	if !strings.Contains(text, "2 route anchors") {
		t.Errorf("MCP usages route:*:\n%s", text)
	}
}

// Anchors pushed after an edit carry the TypeScript client's names: the Go server's route renamed
// makes the next passing build's verdict (and jk-anchors.md) list the client's request still under
// the old route; .env's variable renamed lists the client's process.env read.
func TestRouteAnchorsAfterAnEdit(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := fixture(t, "routes")
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")

	text, _ := c.tool("build", map[string]any{"kind": "build"})
	if !strings.HasPrefix(text, "OK build") || strings.Contains(text, "Your edit changed") {
		t.Fatalf("first build: %q", text)
	}
	if r := e.jk(dir, "code", "status", "--refresh"); r.code != 0 || strings.Contains(r.stdout, "not indexed") {
		t.Fatalf("graph: %s", r)
	}

	main := filepath.Join(dir, "api", "main.go")
	b, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	write(t, main, strings.Replace(string(b), `"GET /api/orders/{id}"`, `"GET /api/purchases/{id}"`, 1))
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	t.Logf("verdict after the route's rename:\n%s", text)
	if !strings.HasPrefix(text, "OK build") || !strings.Contains(text, "route:GET /api/orders/{}, now GET /api/purchases/{}: ") ||
		!strings.Contains(text, "web/src/orders.ts:5") || strings.Contains(text, "POST /api/orders") {
		t.Errorf("verdict after the route's rename: %q", text)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		b, _ := os.ReadFile(e.out(dir, "jk-anchors.md"))
		if strings.Contains(string(b), "route:GET /api/orders/{}") && strings.Contains(string(b), "web/src/orders.ts:5") {
			break
		}
		if time.Now().After(deadline) {
			t.Errorf("jk-anchors.md lacks the client:\n%s", b)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	write(t, filepath.Join(dir, "web", ".env"), "SHOP_API_BASE=http://localhost:8080\n")
	text, _ = c.tool("build", map[string]any{"kind": "build"})
	t.Logf("verdict after the variable's rename:\n%s", text)
	if !strings.Contains(text, "env:SHOP_API_URL, now SHOP_API_BASE: ") || !strings.Contains(text, "web/src/orders.ts:2") {
		t.Errorf("verdict after the variable's rename: %q", text)
	}
}

// containsInOrder reports whether s holds each of parts, in order.
func containsInOrder(s string, parts ...string) bool {
	for _, p := range parts {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return true
}
