package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		!containsInOrder(r.stdout, "defined:", ".env.example:3", "compose.yaml:6,11", "svc/internal/settings/settings_test.go:6",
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
		"  .env.example:3", "  compose.yaml:6,11", "  svc/internal/settings/settings.go:23", "  svc/internal/settings/settings_test.go:6", "  ui/src/settings.ts:8",
		"Matched by name only, not edited (", "text svc/internal/settings/settings.go:17", "Checked by JumpKick: the graph after the edits") {
		t.Fatalf("MCP rename of the variable:\n%s", text)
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
// by name. A test that fails whatever the name (red before the rename) fails both attempts: every
// file is restored, and the answer says so and how to rename without the tests.
func TestEnvAnchorRenameTakesTheUsesItsTestsNeed(t *testing.T) {
	e := newEnv(t)

	t.Run("the table is taken by name, and the tests pass", func(t *testing.T) {
		dir := fixture(t, "envtable")
		r := e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS")
		if r.code != 0 || !containsInOrder(r.stdout,
			"Renamed env:APP_TIMEOUT_MS to APP_HTTP_TIMEOUT_MS: 3 edits in 3 files",
			"Edited by name only (2), as without them the tests of svc failed (build #", "svc/settings/settings.go:10", "svc/settings/settings_test.go:9",
			"Checked by JumpKick: the graph after the edits", "Tests of svc: 1 passed") || strings.Contains(r.stdout, "Not done") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		for _, p := range []string{".env.example", "compose.yaml", "svc/settings/settings.go", "svc/settings/settings_test.go"} {
			if b := read(t, filepath.Join(dir, filepath.FromSlash(p))); strings.Contains(b, "APP_TIMEOUT_MS") || !strings.Contains(b, "APP_HTTP_TIMEOUT_MS") {
				t.Errorf("%s:\n%s", p, b)
			}
		}
	})

	t.Run("a test red whatever the name: restored, then kept without the tests", func(t *testing.T) {
		dir := fixture(t, "envtable")
		write(t, filepath.Join(dir, "svc", "settings", "red_test.go"), "package settings\n\nimport \"testing\"\n\nfunc TestRed(t *testing.T) { t.Fatal(\"red before any rename\") }\n")
		before := read(t, filepath.Join(dir, "svc", "settings", "settings.go"))
		r := e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS")
		if r.code == 0 || !containsInOrder(r.stdout+r.stderr,
			"Nothing was kept: the tests of svc failed (build #", "; edited with the 2 uses matched by name only too, the tests of svc failed (build #", "; so every file was restored.",
			"TestRed", "rename again with check=false", "Matched by name only, edited in the second attempt and restored (2):") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		if got := read(t, filepath.Join(dir, "svc", "settings", "settings.go")); got != before {
			t.Errorf("settings.go was not restored:\n%s", got)
		}
		r = e.jk(dir, "code", "rename", "env:APP_TIMEOUT_MS", "APP_HTTP_TIMEOUT_MS", "--no-check")
		if r.code != 0 || !containsInOrder(r.stdout, "Renamed env:APP_TIMEOUT_MS to APP_HTTP_TIMEOUT_MS: 3 edits in 3 files",
			"Matched by name only, not edited (2):", "Checked by JumpKick: the graph after the edits", "Not done:") {
			t.Fatalf("rename without the tests: %s\n%s", r, e.jkdLogTail())
		}
	})
}
