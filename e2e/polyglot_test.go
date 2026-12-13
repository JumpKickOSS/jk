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
