package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An environment variable of a polyglot service (the polyglot fixture: a Go service and a
// TypeScript UI written as ordinary code) is one anchor across languages and file kinds: usages
// names where .env.example and compose set it, where Go reads it (and a Go test sets it), where
// TypeScript reads it through a parameter that is the environment, and, inferred, the README and
// the strings that name it. MCP rename edits every place that sets or reads it, lists the rest as
// candidates and, with also, applies them: no file spells the old name after.
func TestEnvAnchorRenameAcrossLanguages(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "polyglot")

	r := e.jk(dir, "code", "usages", "env:INV_REQUEST_TIMEOUT_MS")
	if r.code != 0 || !strings.Contains(r.stdout, "env:INV_REQUEST_TIMEOUT_MS: 3 definitions, 7 uses (2 declared, 5 inferred)") ||
		!containsInOrder(r.stdout, "defined:", "svc/internal/settings/settings_test.go:6", ".env.example:3", "compose.yaml:6,11",
			"used:", "svc/internal/settings/settings.go:23", "ui/src/settings.ts:8", "README.md:6,8 (inferred)") ||
		!strings.Contains(r.stdout, "ui/test/settings.test.ts:3 (inferred)") {
		t.Errorf("jk code usages of the variable:\n%s", r)
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, isErr := c.tool("rename", map[string]any{"goal": "rename the timeout variable", "address": "env:INV_REQUEST_TIMEOUT_MS", "to": "INV_HTTP_TIMEOUT_MS", "check": false})
	if isErr || !containsInOrder(text, "Renamed env:INV_REQUEST_TIMEOUT_MS to INV_HTTP_TIMEOUT_MS: 6 edits in 5 files (4 where it is set, 2 where it is read).",
		"  .env.example:3  INV_HTTP_TIMEOUT_MS=3000", "  compose.yaml:6  - INV_HTTP_TIMEOUT_MS=3000", "  compose.yaml:11  INV_HTTP_TIMEOUT_MS: \"3000\"",
		"  svc/internal/settings/settings.go:23", "  svc/internal/settings/settings_test.go:6", "  ui/src/settings.ts:8",
		"Matched by name only, not edited (", "text svc/internal/settings/settings.go:17", "Checked by JumpKick: the graph after the edits") {
		t.Fatalf("MCP rename of the variable:\n%s", text)
	}
	// The candidates left the rename's tests to run (build 1); its anchors file, written once the
	// refresh after it is done, names the test that still sets the old name. Waiting for it puts
	// the rename with also after that write, the order a loaded machine gave by chance
	// (JK-73T9V): the file must not keep naming the places also edits.
	anchorsMd := filepath.Join(dir, "target", "jk-anchors.md")
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(anchorsMd); err == nil {
			if !strings.Contains(string(b), "ui/test/settings.test.ts:3") {
				t.Fatalf("build 1's anchors file:\n%s", b)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no anchors file after the rename's tests:\n%s", e.jkdLogTail())
		}
	}
	text, isErr = c.tool("rename", map[string]any{"goal": "rename the timeout variable", "address": "env:INV_REQUEST_TIMEOUT_MS", "to": "INV_HTTP_TIMEOUT_MS", "also": "all", "check": false})
	if isErr || !strings.Contains(text, "of the rename of env:INV_REQUEST_TIMEOUT_MS to INV_HTTP_TIMEOUT_MS; no build") {
		t.Fatalf("MCP rename with also=all:\n%s", text)
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(b), "INV_REQUEST_TIMEOUT_MS") {
			t.Errorf("%s still spells the old name:\n%s", p, b)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "code", "usages", "env:INV_HTTP_TIMEOUT_MS")
	if !strings.Contains(r.stdout, "env:INV_HTTP_TIMEOUT_MS: 3 definitions, 7 uses (2 declared, 5 inferred)") {
		t.Errorf("usages of the new name:\n%s", r)
	}
}

// A route of the polyglot service links its clients written as ordinary code: the Go command
// that makes its requests through a call(client, method, url, into) helper, and the TypeScript
// UI whose ItemsApi calls get and post of an ApiClient another file defines, which puts "/api"
// (a constant) after the base URL it is given. Each request answers under the route the server
// declares, with its method.
func TestRouteAnchorsThroughClientWrappers(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "polyglot")
	for _, tc := range []struct{ route, server, goUse, tsUse string }{
		{"route:GET /api/items", "svc/cmd/invd/main.go:18", "svc/cmd/invctl/main.go:22 (inferred)", "ui/src/items.ts:13 (inferred)"},
		{"route:GET /api/items/{}", "svc/cmd/invd/main.go:19", "svc/cmd/invctl/main.go:24 (inferred)", "ui/src/items.ts:17 (inferred)"},
		{"route:POST /api/items/{}/reserve", "svc/cmd/invd/main.go:20", "svc/cmd/invctl/main.go:26 (inferred)", "ui/src/items.ts:21 (inferred)"},
	} {
		r := e.jk(dir, "code", "usages", tc.route)
		if r.code != 0 || !strings.Contains(r.stdout, tc.route+": 1 definition, 2 uses (0 declared, 2 inferred)") ||
			!containsInOrder(r.stdout, "defined:", tc.server, "used:") || !strings.Contains(r.stdout, tc.goUse) || !strings.Contains(r.stdout, tc.tsUse) {
			t.Errorf("jk code usages %s:\n%s", tc.route, r)
		}
	}
}

// A kind's listing (route:*) names each route's request sites with the declaration they are in,
// not only counts: the Go command's and the TypeScript UI's requests through their client
// wrappers, so an agent that never asks for one route still sees its clients. Each channel
// carries them: jk code usages in text, -O jsonl (every site a record), and MCP usages.
func TestKindListingNamesUseSites(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "polyglot")
	const head = "route anchors matching *, each with where it is used:"
	wants := []string{
		"  route:GET /api/items  1 definition, 2 uses  svc/cmd/invd/main.go:18",
		"invctl.main()  svc/cmd/invctl/main.go:22 (inferred)", "ItemsApi.list()  ui/src/items.ts:13 (inferred)",
		"  route:POST /api/items/{}/reserve  1 definition, 2 uses  svc/cmd/invd/main.go:20",
		"invctl.main()  svc/cmd/invctl/main.go:26 (inferred)", "ItemsApi.reserve()  ui/src/items.ts:21 (inferred)",
	}
	listed := func(channel, text string) {
		t.Helper()
		if !strings.Contains(text, head) || !containsInOrder(text, wants...) {
			t.Errorf("%s of route:*:\n%s", channel, text)
		}
	}

	r := e.jk(dir, "code", "usages", "route:*")
	if r.code != 0 {
		t.Fatalf("jk code usages route:*:\n%s", r)
	}
	listed("jk code usages", r.stdout)

	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:*")
	uses := map[string]bool{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" && ev["rel"] != "defines" {
			uses[ev["target"].(string)+" "+ev["file"].(string)] = true
		}
	}
	for _, want := range []string{"route:GET /api/items svc/cmd/invctl/main.go", "route:GET /api/items ui/src/items.ts",
		"route:POST /api/items/{}/reserve ui/src/items.ts"} {
		if !uses[want] {
			t.Errorf("-O jsonl lacks the site %q: %v\n%s", want, uses, r.stdout)
		}
	}
	if sum := summaryOf(t, r, "graph-usages"); sum["complete"] == true || sum["sites"] == float64(0) {
		t.Errorf("-O jsonl summary: %v", sum)
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("usages", map[string]any{"address": "route:*"})
	listed("MCP usages", text)
}

// An environment variable whose test sets it from a table of names (a loop of Setenv, the names in
// strings): the rename's planned edits (.env.example, compose, the Go read) prove from the graph,
// but the tests fail without the table, which is matched by name only; so the rename tries again
// with every such use edited, its tests pass, and it is kept in one call, naming each site it took
// by name. Tests never restore a rename the graph proves: a test red whatever the name stays red
// and the rename is kept, with the candidates when they fixed some failures, without them when
// they changed none.
func TestEnvAnchorRenameTakesTheUsesItsTestsNeed(t *testing.T) {
	e := newEnv(t)
	settings := func(dir string) string { return filepath.Join(dir, "svc", "settings") }
	red := "package settings\n\nimport \"testing\"\n\nfunc TestRed(t *testing.T) { t.Fatal(\"red before any rename\") }\n"

	t.Run("the table is taken by name, and the tests pass", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := fixture(t, "envtable")
		r := e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS")
		if r.code != 0 || !containsInOrder(r.stdout,
			"Renamed env:APP_TIMEOUT_MS to APP_HTTP_TIMEOUT_MS: 3 edits in 3 files",
			"Edited by name only (2): svc/settings/settings.go:10 (", "svc/settings/settings_test.go:9 (", "; without them the tests of svc failed (build #",
			"Checked by JumpKick: the graph after the edits", "Tests of svc: 1 passed") || strings.Contains(r.stdout, "Not done") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		for _, p := range []string{".env.example", "compose.yaml", "svc/settings/settings.go", "svc/settings/settings_test.go"} {
			if b := read(t, filepath.Join(dir, filepath.FromSlash(p))); strings.Contains(b, "APP_TIMEOUT_MS") || !strings.Contains(b, "APP_HTTP_TIMEOUT_MS") {
				t.Errorf("%s:\n%s", p, b)
			}
		}
	})

	t.Run("a test red whatever the name: the candidates fix the others, kept with them, red", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := fixture(t, "envtable")
		write(t, filepath.Join(settings(dir), "red_test.go"), red)
		r := e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS")
		if r.code != 0 || !containsInOrder(r.stdout,
			"Edited by name only (2): ", "; without them the tests of svc failed (build #", "Checked by JumpKick: the graph after the edits",
			"The tests of svc failed (the rename is kept", "TestRed", "run the tests again") ||
			strings.Contains(r.stdout, "TestTimeout") || strings.Contains(r.stdout, "same call") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		if b := read(t, filepath.Join(settings(dir), "settings_test.go")); !strings.Contains(b, "APP_HTTP_TIMEOUT_MS") {
			t.Errorf("the table was not kept:\n%s", b)
		}
	})

	t.Run("a test red whatever the name, and candidates that change nothing: kept without them, red", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := fixture(t, "envtable")
		write(t, filepath.Join(settings(dir), "settings_test.go"), "package settings\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestTimeout(t *testing.T) {\n\tt.Setenv(\"APP_TIMEOUT_MS\", \"250\")\n\tif got := Timeout(); got != 250*time.Millisecond {\n\t\tt.Fatalf(\"Timeout() = %v, want 250ms\", got)\n\t}\n}\n")
		write(t, filepath.Join(settings(dir), "red_test.go"), red)
		r := e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS")
		if r.code != 0 || !containsInOrder(r.stdout, "Renamed env:APP_TIMEOUT_MS to APP_HTTP_TIMEOUT_MS: 4 edits in 4 files",
			"Matched by name only, not edited (1):", "Checked by JumpKick: the graph after the edits", "The tests of svc failed (the rename is kept", "TestRed",
			"Edited with the 1 use matched by name only too, the tests failed as they did without them (build #", "Not done:") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		if b := read(t, filepath.Join(settings(dir), "settings.go")); !strings.Contains(b, `os.Getenv("APP_HTTP_TIMEOUT_MS")`) || !strings.Contains(b, "// Timeout is how long a request may take: APP_TIMEOUT_MS") {
			t.Errorf("settings.go is not the planned edits alone:\n%s", b)
		}
	})
}

// Routes of a server shaped as Woodpecker CI (the routesdeep fixture) link the clients written
// as that project writes them: the server's router redeclares a group in a nested block (each
// route at its true path), the Go SDK builds its URLs with Sprintf of path constants handed
// through get, do and url.Parse, and the web client's class extends another module's default
// export, whose _get hands the path to _request and fetch. A page global the server's rendered
// script sets links to the browser code that reads it. The member's [go] tags reach the exact
// pass: the package only -tags test builds is read without a problem. A Go file in the web
// member, mains behind man and generate tags, and the documentation site's TypeScript leave an
// answer complete or named.
func TestRouteAnchorsThroughDeeperClients(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routesdeep")
	for _, tc := range []struct {
		route string
		sites []string
	}{
		{"route:GET /api/repos/{}", []string{"server/router/api.go:18", "sdk/repo.go:13 (inferred)", "web/src/lib/api/index.ts:5 (inferred)"}},
		{"route:GET /api/repos/{}/cron", []string{"server/router/api.go:19", "web/src/lib/api/index.ts:9 (inferred)"}},
		{"route:DELETE /api/repos/{}/cron/{}", []string{"server/router/api.go:20", "sdk/repo.go:18 (inferred)", "web/src/lib/api/index.ts:13 (inferred)"}},
		{"route:POST /api/repos/repair", []string{"server/router/api.go:23"}},
		{"global:DEEP_USER", []string{"server/web/config.go:5 (inferred)", "web/src/config.ts:1"}},
	} {
		r := e.jk(dir, "code", "usages", tc.route)
		if r.code != 0 || !containsInOrder(r.stdout, tc.sites...) {
			t.Errorf("jk code usages %s:\n%s", tc.route, r)
		}
	}
	// No route at a path a shadowed group would give.
	r := e.jk(dir, "code", "usages", "route:*")
	if r.code != 0 || strings.Contains(r.stdout, "/api/repos/cron") || strings.Contains(r.stdout, "route:GET /api/repos/{}/{}") {
		t.Errorf("jk code usages route:*:\n%s", r)
	}

	// The Go member's exact pass, with the member's tags: no package left out.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		st := summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "status"), "graph-status")
		done := false
		for _, m := range st["members"].([]any) {
			m := m.(map[string]any)
			done = done || m["member"] == "." && (m["exact"] == true || strings.Contains(fmt.Sprint(m["note"]), "failed"))
		}
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Go member's exact pass did not land: %v", st)
		}
		time.Sleep(200 * time.Millisecond)
	}
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:GET /api/repos/{}")
	if note := fmt.Sprint(summaryOf(t, r, "graph-usages")["note"]); strings.Contains(note, "build constraints") || strings.Contains(note, "member . reported") {
		t.Errorf("the exact pass did not read the member as its builds do: %s", note)
	}

	// A Go file inside the node member (web/web.go, which serves the built UI) is read by the Go
	// member's exact pass; a man.go and docs.go that are mains of their own beside cmd/cli's
	// main.go are read as the programs go run builds of them; tools.go is no problem. An answer
	// about a Go symbol they use is complete and lists them.
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Template")
	u := summaryOf(t, r, "graph-usages")
	for _, f := range []string{"web/web.go", "cmd/cli/app.go", "cmd/cli/man.go"} {
		if sitesOf(t, r.stdout, f) == 0 {
			t.Errorf("no use of Template in %s:\n%s", f, r)
		}
	}
	if u["complete"] != true || strings.Contains(fmt.Sprint(u["note"]), "reported") {
		t.Errorf("usages of a Go symbol used in another member's directory and in tagged mains is not complete: %v\n%s", u["completeness"], u["note"])
	}
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "newApp")
	if sitesOf(t, r.stdout, "cmd/cli/man.go") == 0 || sitesOf(t, r.stdout, "cmd/cli/docs.go") == 0 {
		t.Errorf("the mains of man.go and docs.go do not use their package's newApp:\n%s", r)
	}
	// The documentation site's TypeScript, outside every member that builds TypeScript, is read
	// by a parser only and named so: no build compiles it.
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "DeepClient")
	if c := fmt.Sprint(summaryOf(t, r, "graph-usages")["completeness"]); !strings.Contains(c, "no build compiles") || !strings.Contains(c, "docs/src/site.ts") ||
		strings.Contains(c, "only syntactic facts (no type checker read them), so a use there may be missed or matched by name: docs/") {
		t.Errorf("docs/src/site.ts is not named as a file no build compiles: %s", c)
	}
}
