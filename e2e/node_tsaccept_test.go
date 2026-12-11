package e2e

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// nodeTestTypes declares the two node: modules the tests import, since the seed has no
// @types/node: the tests are in the program, so their uses are type-checked as the sources' are.
const nodeTestTypes = `declare module "node:test" {
  export function test(name: string, fn: () => void): void;
}
declare module "node:assert/strict" {
  export function equal(actual: unknown, expected: unknown): void;
}
`

// acceptProject writes a package named name on the seed's TypeScript 6 with files, its scripts
// scripts (a JSON object's members) and a config (tsconfig.json or jsconfig.json) holding
// compilerOptions options and including src, test and types.
func acceptProject(t *testing.T, seed, name, scripts, config, options string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	fixture := filepath.Join(seed, "fixtures", "ts6")
	writeFile(t, filepath.Join(dir, "package-lock.json"), strings.Replace(read(t, filepath.Join(fixture, "package-lock.json")), "ts6-fixture", name, -1))
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(strings.Replace(read(t, filepath.Join(fixture, "package.json")), "ts6-fixture", name, 1),
		`"private": true,`, `"private": true,
  "type": "module",
  "scripts": { `+scripts+` },`, 1))
	writeFile(t, filepath.Join(dir, config), `{
  "compilerOptions": { "strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": [], "noEmit": true, `+options+` },
  "include": ["src", "test", "types"]
}
`)
	writeFile(t, filepath.Join(dir, "types/node-test.d.ts"), nodeTestTypes)
	for p, body := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	return dir
}

// The epic's first acceptance item: a TypeScript package and a plain JavaScript one build, test
// and answer graph questions at the exact tier through jk (jk code's text, -O jsonl, MCP), offline
// on the seed. The TypeScript tests run on Node's own type stripping (erasable syntax only), the
// JavaScript is checked (checkJs) with JSDoc types.
func TestNodeTSAndJSAcceptance(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	cases := []struct {
		name, config, options string
		files                 map[string]string
		test                  string // the test case jk reports
		usages                string // the address asked
		sites                 []string
	}{
		{
			name: "tsaccept", config: "tsconfig.json", options: `"allowImportingTsExtensions": true, "erasableSyntaxOnly": true`,
			files: map[string]string{
				"src/area.ts":        "export interface Shape {\n  area(): number;\n}\n\nexport class Square implements Shape {\n  readonly side: number;\n  constructor(side: number) {\n    this.side = side;\n  }\n  area(): number {\n    return this.side * this.side;\n  }\n}\n",
				"src/total.ts":       "import { type Shape } from \"./area.ts\";\n\nexport function total(shapes: Shape[]): number {\n  return shapes.reduce((sum, s) => sum + s.area(), 0);\n}\n",
				"test/total.test.ts": "import { test } from \"node:test\";\nimport { equal } from \"node:assert/strict\";\nimport { Square } from \"../src/area.ts\";\nimport { total } from \"../src/total.ts\";\n\ntest(\"sums the areas\", () => {\n  equal(total([new Square(2), new Square(3)]), 13);\n  equal(new Square(1).area(), 1);\n});\n",
			},
			test:   "test/total.test.ts sums the areas passed",
			usages: "Square.area", // the call through the interface too, as its own group
			sites:  []string{"src/total.ts:4", "test/total.test.ts:8"},
		},
		{
			name: "jsaccept", config: "jsconfig.json", options: `"checkJs": true, "allowJs": true`,
			files: map[string]string{
				"src/area.js":        "export class Square {\n  /** @param {number} side */\n  constructor(side) {\n    this.side = side;\n  }\n\n  /** @returns {number} */\n  area() {\n    return this.side * this.side;\n  }\n}\n",
				"src/total.js":       "/** @typedef {import(\"./area.js\").Square} Square */\n\n/** @param {Square[]} shapes */\nexport function total(shapes) {\n  return shapes.reduce((sum, s) => sum + s.area(), 0);\n}\n",
				"test/total.test.js": "import { test } from \"node:test\";\nimport { equal } from \"node:assert/strict\";\nimport { Square } from \"../src/area.js\";\nimport { total } from \"../src/total.js\";\n\ntest(\"sums the areas\", () => {\n  equal(total([new Square(2), new Square(3)]), 13);\n  equal(new Square(1).area(), 1);\n});\n",
			},
			test:   "test/total.test.js sums the areas passed",
			usages: "Square.area",
			sites:  []string{"src/total.js:5", "test/total.test.js:8"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := acceptProject(t, seed, c.name, `"typecheck": "tsc --noEmit -p `+c.config+`", "test": "node --test"`, c.config, c.options, c.files)
			r := e.jk(dir, "test", "-O", "jsonl")
			if got := casesIn(t, r.stdout); r.code != 0 || !slices.Equal(got, []string{c.name + " " + c.test}) {
				t.Fatalf("jk test: cases %v\n%s\n%s", got, r, e.jkdLogTail())
			}

			// jk code, as a person reads it.
			r = e.jk(dir, "code", "usages", c.usages)
			if r.code != 0 || !strings.Contains(r.stdout, "tier exact") {
				t.Errorf("jk code usages %s is not exact: %s\n%s", c.usages, r, e.jkdLogTail())
			}
			for _, s := range c.sites {
				if !strings.Contains(r.stdout, s) {
					t.Errorf("jk code usages %s lacks %s: %s", c.usages, s, r)
				}
			}

			// -O jsonl, as an agent reads it: every site bound, the answer exact and complete.
			_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", c.usages)
			var got []string
			for _, s := range recordsOf(recs, "graph-site") {
				got = append(got, fmt.Sprintf("%v:%v", s["file"], s["line"]))
				if s["grade"] != "bound" {
					t.Errorf("site %v is not bound", s)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, c.sites) {
				t.Errorf("-O jsonl sites %v, want %v", got, c.sites)
			}
			if sum := recordsOf(recs, "graph-usages"); len(sum) != 1 || sum[0]["tier"] != "exact" {
				t.Errorf("-O jsonl answer: %v", sum)
			}

			// MCP.
			m := e.mcpFor(t, dir)
			m.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
				"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
			m.notify("notifications/initialized")
			out, isErr := m.tool("usages", map[string]any{"address": c.usages, "dir": dir})
			if isErr || !strings.Contains(out, "tier exact") {
				t.Errorf("MCP usages %s: %v\n%s", c.usages, isErr, out)
			}
			for _, s := range c.sites {
				if !strings.Contains(out, s) {
					t.Errorf("MCP usages %s lacks %s:\n%s", c.usages, s, out)
				}
			}
		})
	}
}

// A TypeScript 7.0 package (the seed's ts fixture, 7.0.2) has no JavaScript API to read facts
// from: its answers stay at the syntactic tier and say why, in the text and in -O jsonl.
func TestNodeTS7AnswersSyntactic(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsProject(t, seed)
	pj := filepath.Join(dir, "package.json")
	writeFile(t, pj, strings.Replace(read(t, pj), `"build": "tsc -p tsconfig.json"`, `"typecheck": "tsc --noEmit -p tsconfig.json"`, 1))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	const why = "TypeScript 7.0.2 has no JavaScript API (7.0, the native compiler), so the facts of . stay syntactic"
	if r := e.jk(dir, "code", "usages", "add"); r.code != 0 || !strings.Contains(r.stdout, "tier syntactic") || !strings.Contains(r.stdout, why) {
		t.Errorf("jk code usages add: %s", r)
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "add")
	if sum := recordsOf(recs, "graph-usages"); len(sum) != 1 || sum[0]["tier"] != "syntactic" || !strings.Contains(fmt.Sprint(sum[0]["note"]), why) {
		t.Errorf("-O jsonl: %v", sum)
	}
	for _, s := range recordsOf(recs, "graph-site") {
		if s["grade"] == "bound" {
			t.Errorf("a bound site from a compiler with no API: %v", s)
		}
	}
}
