package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// usages of a file: address answers who depends on the file: the files that import it (a module
// by its path, re-exported; a package; a type by name), counted by directory and by main and
// test sources, those that use what it declares without importing it, the call that moves it
// where a pack moves the file (and no such call where none does), then its anchors. Each channel
// carries it: jk code in text and -O jsonl (a site per import), and MCP.
func TestFileUsagesNameImporters(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "routes")
	web := filepath.Join(dir, "web", "src")
	writeFile(t, filepath.Join(web, "util", "dates.ts"), "export function fmt(d: Date): string { return d.toISOString(); }\n")
	writeFile(t, filepath.Join(web, "a.ts"), "import { fmt } from \"./util/dates\";\nexport const a = fmt(new Date());\n")
	writeFile(t, filepath.Join(web, "view", "b.ts"), "import * as d from \"../util/dates.js\";\nexport const b = d.fmt(new Date());\n")
	writeFile(t, filepath.Join(web, "index.ts"), "export { fmt } from \"./util/dates\";\n")
	writeFile(t, filepath.Join(web, "test", "dates.test.ts"), "\nimport { fmt } from \"../util/dates\";\nconsole.log(fmt(new Date()));\n")
	java := filepath.Join(dir, "shop", "src", "main", "java", "shop")
	writeFile(t, filepath.Join(java, "web", "Front.java"), "package shop.web;\n\nimport shop.CartController;\n\npublic class Front {\n  CartController c;\n}\n")
	writeFile(t, filepath.Join(java, "Helper.java"), "package shop;\n\npublic class Helper {\n  CartController c = new CartController();\n}\n")

	const dates = "web/src/util/dates.ts"
	r := e.jk(dir, "code", "usages", "file:"+dates)
	if r.code != 0 || !containsInOrder(r.stdout, dates+" is imported by 4 files in 3 directories (3 in main sources, 1 in tests):",
		"  web/src/a.ts:1\n", "  web/src/index.ts:1 (re-exports it)\n", "  web/src/view/b.ts:1\n", "  web/src/test/dates.test.ts:2\n",
		"To move it and rewrite its importers: jk code rename file:"+dates+" '<new path or package>'") {
		t.Errorf("jk code usages of a TypeScript module:\n%s", r)
	}

	r = e.jk(dir, "-O", "jsonl", "code", "usages", "file:"+dates)
	importers := map[string]string{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" && ev["target"] == "file:"+dates {
			importers[ev["file"].(string)] = ev["rel"].(string)
		}
	}
	if len(importers) != 4 || importers["web/src/a.ts"] != "import" || importers["web/src/index.ts"] != "exports" || importers["web/src/test/dates.test.ts"] != "import" {
		t.Errorf("-O jsonl importers %v:\n%s", importers, r.stdout)
	}

	r = e.jk(dir, "code", "usages", "file:web/src/orders.ts")
	if !containsInOrder(r.stdout, "No file imports web/src/orders.ts.", "L5 route:GET /api/orders/{}: api/main.go:12") {
		t.Errorf("usages of a module nothing imports:\n%s", r)
	}

	ctl := "shop/src/main/java/shop/CartController.java"
	r = e.jk(dir, "code", "usages", "file:"+ctl)
	if !containsInOrder(r.stdout, ctl+" is imported by 1 file in 1 directory (1 in main sources, 0 in tests):", "  shop/src/main/java/shop/web/Front.java:3",
		"Used without an import of it by 1 file in 1 directory", "  shop/src/main/java/shop/Helper.java:4", "L13 route:GET /shop/carts/{}") ||
		strings.Contains(r.stdout, "To move it") {
		t.Errorf("usages of a Java file no member builds (no pack moves it: no move named):\n%s", r)
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("usages", map[string]any{"address": "file:" + dates})
	if !containsInOrder(text, dates+" is imported by 4 files in 3 directories", "  web/src/view/b.ts:1",
		`To move it and rewrite its importers: rename(address="file:`+dates+`", to="<new path or package>")`) {
		t.Errorf("MCP usages of a TypeScript module:\n%s", text)
	}

	gdir := fixture(t, "tiny")
	writeFile(t, filepath.Join(gdir, "calc", "twice.go"), "package calc\n\n// Twice is n + n.\nfunc Twice(n int) int { return Add(n, n) }\n")
	r = e.jk(gdir, "code", "usages", "file:calc/calc.go")
	if r.code != 0 || !containsInOrder(r.stdout, "calc/calc.go is in package example.com/tiny/calc, imported by ", "  cmd/tiny/main.go:",
		"Used without an import of it by 2 files in 1 directory (1 in main sources, 1 in tests):", "  calc/twice.go:4", "  calc/calc_test.go:",
		"To move it and rewrite its importers: jk code rename file:calc/calc.go '<new path or package>'") {
		t.Errorf("jk code usages of a Go file:\n%s", r)
	}
}

// usages of a Java file: address with the Java pack loaded (no build: the syntactic tier's
// imports): the files importing its type, the file of its package that uses it without an
// import, and the move the pack makes.
func TestFileUsagesNameJavaImporters(t *testing.T) {
	packs := javaPacks(t)
	e := newEnv(t)
	e.vars = append(e.vars, "JK_PACKS="+packs)
	if h := jdkHome(); h != "" {
		e.vars = append(e.vars, "JAVA_HOME="+h)
	}
	dir := fixture(t, "javagraph")
	const shape = "api/src/main/java/shapes/api/Shape.java"
	r := e.jk(dir, "code", "usages", "file:"+shape)
	if r.code != 0 || !containsInOrder(r.stdout, shape+" is imported by 3 files in 1 directory (3 in main sources, 0 in tests):",
		"  impl/src/main/java/shapes/impl/Circle.java:4", "  impl/src/main/java/shapes/impl/Gallery.java:5", "  impl/src/main/java/shapes/impl/Square.java:3",
		"Used without an import of it by 1 file in 1 directory", "  api/src/main/java/shapes/api/Area.java:",
		"To move it and rewrite its importers: jk code rename file:"+shape+" '<new path or package>'") {
		t.Errorf("jk code usages of a Java file:\n%s", r)
	}
}
