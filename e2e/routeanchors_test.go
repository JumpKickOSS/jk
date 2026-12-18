package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	if !strings.Contains(text, "4 route anchors") {
		t.Errorf("MCP usages route:*:\n%s", text)
	}
}

// A file whose parse a limit stopped (a generated 3.5 MB JavaScript file, past the 3 s of CPU the
// largest file gets) is named in every channel's answer, found or not: jk code in text and -O
// jsonl, and MCP; an answer that omits what it holds says so. Each line leaves a bracket open, so
// the parse is error recovery from start to end: given a minute, an Apple M4 core never parsed it
// whole (its other limits stopped it at 13 s, four times the CPU limit). Well-formed lines parsed
// whole within the limit there (3.0 s), and the test passed only on a core slow enough.
func TestStoppedParseIsNamedInAnswers(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routes")
	line := "const o = { a: [1, { b: (x) => ({ c: `t${x}` ) }], d: 2 ;\n"
	writeFile(t, filepath.Join(dir, "web", "gen", "big.js"), strings.Repeat(line, (3500<<10)/len(line)))
	const said = "a parse stopped at its limit in 1 file (web/gen/big.js)"

	r := e.jk(dir, "code", "usages", "route:GET /nowhere")
	if !strings.Contains(r.stdout+r.stderr, said) {
		t.Errorf("jk code usages of a route no file defines does not name the stopped file:\n%s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:GET /api/orders/{id}")
	if sum := summaryOf(t, r, "graph-usages"); !strings.Contains(fmt.Sprint(sum["note"]), said) {
		t.Errorf("-O jsonl note: %v", sum["note"])
	}
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, _ := c.tool("usages", map[string]any{"address": "route:*"}); !strings.Contains(text, said) {
		t.Errorf("MCP usages route:*:\n%s", text)
	}
}

// A route anchor links a TypeScript client and a Go client to a Java server: the routes
// fixture's shop/ holds a Spring controller no member builds (a service built elsewhere), so the
// link comes from the syntactic tier alone, without the Java pack. The class's mapping joins the
// method's, under the context path the module's application.properties sets (a mount another file
// applies), and each channel carries it: jk code usages in text and -O jsonl, a file's anchors,
// MCP usages.
func TestRouteLinksClientsToJavaServer(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routes")
	ctl := "shop/src/main/java/shop/CartController.java"

	r := e.jk(dir, "code", "usages", "route:GET /shop/carts/{id}")
	if r.code != 0 || !strings.Contains(r.stdout, "route:GET /shop/carts/{}: 1 definition, 2 uses") ||
		!containsInOrder(r.stdout, "defined:", "CartController.cart()", ctl+":13", "used:", "api/carts.go:11 (inferred)", "web/src/carts.ts:5 (inferred)") {
		t.Errorf("jk code usages of the route:\n%s", r)
	}

	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:POST /shop/carts")
	sites := map[string]string{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" {
			sites[ev["file"].(string)] = ev["rel"].(string) + " " + ev["grade"].(string) + " " + ev["target"].(string)
		}
	}
	if sites[ctl] != "defines declared route:POST /shop/carts" || sites["web/src/carts.ts"] != "uses inferred route:POST /shop/carts" || len(sites) != 2 {
		t.Errorf("-O jsonl sites %v:\n%s", sites, r.stdout)
	}

	r = e.jk(dir, "code", "usages", "file:web/src/carts.ts")
	for _, want := range []string{"L5 route:GET /shop/carts/{}: " + ctl + ":13", "L10 route:POST /shop/carts: " + ctl + ":18"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usages file:web/src/carts.ts lacks %q:\n%s", want, r)
		}
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("usages", map[string]any{"address": "route:GET /shop/carts/{id}"})
	if !containsInOrder(text, "route:GET /shop/carts/{}: 1 definition, 2 uses", ctl+":13", "api/carts.go:11 (inferred)", "web/src/carts.ts:5 (inferred)") {
		t.Errorf("MCP usages of the route:\n%s", text)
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

// read pushes the anchors on the lines it returns, with the other side's location, the same on
// every channel: jk code read (text and -O jsonl), MCP through jk mcp, and MCP straight over the
// daemon's HTTP endpoint. A range that names none says nothing about anchors.
func TestReadCarriesAnchorsOnEveryChannel(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routes")
	const server = "Anchors on these lines:\n" +
		"  L12 route:GET /api/orders/{} (defined here): web/src/orders.ts:5 (inferred)\n" +
		"  L13 route:POST /api/orders (defined here): web/src/orders.ts:10 (inferred)\n" +
		"  L14 env:API_ADDR: no other place names it"
	const client = "Anchors on these lines:\n  L2 env:SHOP_API_URL: web/.env:1, web/src/carts.ts:2\n  L5 route:GET /api/orders/{}: api/main.go:12\n"
	none := func(channel, text string) {
		t.Helper()
		if strings.Contains(text, "Anchors on these lines") {
			t.Errorf("%s: a range without anchors lists some:\n%s", channel, text)
		}
	}

	r := e.jk(dir, "code", "read", "api/main.go#line=10,15")
	if r.code != 0 || !strings.Contains(r.stdout, "15| }\n"+server) {
		t.Errorf("jk code read:\n%s", r)
	}
	r = e.jk(dir, "code", "read", "api/main.go#line=17,19")
	none("jk code read", r.stdout)

	r = e.jk(dir, "-O", "jsonl", "code", "read", "web/src/orders.ts#line=1,7")
	var text string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "code-read" {
			text, _ = ev["text"].(string)
		}
	}
	if !strings.Contains(text, client) || strings.Contains(text, "L10 ") {
		t.Errorf("-O jsonl code-read text:\n%s", r)
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ = c.tool("read", map[string]any{"address": "main"})
	if !strings.Contains(text, "15| }\n"+server) {
		t.Errorf("MCP read of main():\n%s", text)
	}
	text, _ = c.tool("read", map[string]any{"address": "placeOrder"})
	if !strings.Contains(text, "12| }\nAnchors on these lines:\n  L10 route:POST /api/orders: api/main.go:13\n") {
		t.Errorf("MCP read of placeOrder:\n%s", text)
	}
	text, _ = c.tool("read", map[string]any{"address": "web/src/orders.ts#line=3,4"})
	none("MCP read", text)

	text = mcpOverHTTP(t, e.httpClient(e.status()), dir, "read", map[string]any{"address": "api/main.go", "view": "content"})
	if !strings.Contains(text, "19| func createOrder") || !strings.Contains(text, server) {
		t.Errorf("MCP over HTTP read:\n%s", text)
	}
}

// mcpOverHTTP initializes a session on the daemon's /mcp for dir and answers one tool call's text.
func mcpOverHTTP(t *testing.T, h *httpClient, dir, tool string, args map[string]any) string {
	t.Helper()
	session := ""
	post := func(body map[string]any) map[string]any {
		b, _ := json.Marshal(body)
		req, err := http.NewRequest("POST", h.base+"/mcp", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+h.token)
		req.Header.Set("Jk-Project", dir)
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
			req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
			session = id
		}
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode/100 != 2 {
			t.Fatalf("POST /mcp %v: %d %s", body["method"], resp.StatusCode, raw)
		}
		var m map[string]any
		for _, line := range strings.Split(string(raw), "\n") { // a JSON body, or an SSE stream's data line
			if line = strings.TrimSpace(strings.TrimPrefix(line, "data:")); strings.HasPrefix(line, "{") && json.Unmarshal([]byte(line), &m) == nil {
				break
			}
		}
		return m
	}
	post(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}}})
	post(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	m := post(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	res, _ := m["result"].(map[string]any)
	content, _ := res["content"].([]any)
	var sb strings.Builder
	for _, x := range content {
		if c, ok := x.(map[string]any); ok && c["type"] == "text" {
			s, _ := c["text"].(string)
			sb.WriteString(s)
		}
	}
	if sb.Len() == 0 {
		t.Fatalf("tools/call %s: %v", tool, m)
	}
	return sb.String()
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
