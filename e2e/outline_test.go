package e2e

import (
	"strings"
	"testing"
)

// The outline tier through the real query surface: a Kubernetes manifest's container, image,
// ports and environment names, and a CI workflow's jobs and commands, answer jk code (the graph/*
// methods) and the MCP tools; the manifest's environment name leads to the Go code that reads
// it, its image to the workflow job that runs in it, a job to the job that needs it. The answers
// say their tier.
func TestOutlineTierAnswers(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := fixture(t, "outline")
	if r := e.jk(dir, "code", "status", "--refresh"); r.code != 0 {
		t.Fatalf("graph: %s", r)
	}
	tests := []struct {
		args []string
		want []string
	}{
		{[]string{"code", "outline", "deploy/shop.yaml"},
			[]string{"Deployment shop", "container web", "image ghcr.io/acme/shop:2.0", "port 8080", "env SHOP_DB_URL", "Service shop", "port 80 -> 8080", "only outline facts"}},
		{[]string{"code", "outline", ".github/workflows/ci.yml"},
			[]string{"workflow CI", "job build", "step Test: run go vet ./...", "run go test ./...", "job smoke", "run ./smoke.sh"}},
		{[]string{"code", "usages", "env:SHOP_DB_URL"}, []string{"deploy/shop.yaml:14", "cmd/shop/main.go:9"}},
		{[]string{"code", "usages", "image:ghcr.io/acme/shop"}, []string{"deploy/shop.yaml:10", ".github/workflows/ci.yml:15"}},
		{[]string{"code", "usages", "port:8080"}, []string{"deploy/shop.yaml:12", "deploy/shop.yaml:24"}},
		{[]string{"code", "usages", "job:build"}, []string{".github/workflows/ci.yml:4", ".github/workflows/ci.yml:13"}},
		{[]string{"code", "find", "smoke"}, []string{".github/workflows/ci.yml:12"}},
	}
	for _, tt := range tests {
		r := e.jk(dir, tt.args...)
		for _, w := range tt.want {
			if r.code != 0 || !strings.Contains(r.stdout, w) {
				t.Errorf("jk %s: no %q in:\n%s", strings.Join(tt.args, " "), w, r)
				break
			}
		}
	}
	// Agents get the tier on every answer.
	if r := e.jk(dir, "-O", "jsonl", "code", "outline", "deploy/shop.yaml"); !strings.Contains(r.stdout, `"tier":"outline"`) {
		t.Errorf("the outline's records do not say tier outline: %s", tail(r.stdout, 3))
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	for _, tt := range []struct {
		tool string
		args map[string]any
		want []string
	}{
		{"read", map[string]any{"address": "deploy/shop.yaml", "view": "structure"}, []string{"container web", "image ghcr.io/acme/shop:2.0", "port 8080", "env SHOP_DB_URL"}},
		{"read", map[string]any{"address": ".github/workflows/ci.yml", "view": "structure"}, []string{"job build", "run go vet ./...", "job smoke", "run ./smoke.sh"}},
		{"usages", map[string]any{"address": "env:SHOP_DB_URL"}, []string{"deploy/shop.yaml:14", "cmd/shop/main.go:9"}},
		{"usages", map[string]any{"address": "image:ghcr.io/acme/shop"}, []string{"deploy/shop.yaml:10", ".github/workflows/ci.yml:15"}},
		{"find", map[string]any{"name": "smoke"}, []string{".github/workflows/ci.yml:12"}},
	} {
		text, isErr := c.tool(tt.tool, tt.args)
		for _, w := range tt.want {
			if isErr || !strings.Contains(text, w) {
				t.Errorf("MCP %s %v: no %q in:\n%s", tt.tool, tt.args, w, text)
				break
			}
		}
	}
}
