package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// rootBuilt writes an npm workspace whose root builds its packages (core's dist from its src), as
// [node] build says, and app, whose test reads core as built.
func rootBuilt(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "mono")
	for f, s := range map[string]string{
		".gitignore":   "node_modules\ndist\nlib\n",
		"jk.toml":      "[node]\nbuild = \"build\"\n",
		"package.json": `{ "name": "mono", "version": "1.0.0", "private": true, "workspaces": ["packages/*"], "scripts": { "build": "node build.mjs" } }`,
		"build.mjs": `import fs from "node:fs";
for (const out of ["dist", "lib"]) {
  fs.mkdirSync("packages/core/" + out, { recursive: true });
  fs.copyFileSync("packages/core/src/index.js", "packages/core/" + out + "/index.js");
}
fs.appendFileSync(process.env.BUILDS, "built\n");
`,
		"packages/core/package.json": `{ "name": "core", "version": "1.0.0", "main": "dist/index.js" }`,
		"packages/core/src/index.js": "exports.v = 1;\n",
		"packages/app/package.json":  `{ "name": "app", "version": "1.0.0", "dependencies": { "core": "1.0.0" }, "scripts": { "test": "node --test" } }`,
		"packages/app/a.test.js": `const test = require("node:test"), assert = require("node:assert");
test("reads core", () => {
  assert.equal(require("core").v, 1);
  assert.equal(require("../core/lib/index.js").v, 1); // written by the root's build too, declared nowhere
});
`,
	} {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(f)), s)
	}
	return dir
}

// What the root's build script writes in the packages is never older than what it was built from: an
// edit in a package, one put back, an output deleted or edited, and a second checkout that shares the
// cache each have it built again, or as it was.
func TestRootBuildIsNeverStale(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := rootBuilt(t)
	builds := filepath.Join(t.TempDir(), "builds")
	env := []string{"BUILDS=" + builds}
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	ran := func() int {
		b, _ := os.ReadFile(builds)
		return strings.Count(string(b), "built")
	}
	src := func(dir string) string { return filepath.Join(dir, "packages/core/src/index.js") }
	green := func(dir, when string) {
		t.Helper()
		if r := e.runEnv(dir, env, "test"); r.code != 0 {
			t.Fatalf("%s: %s", when, r)
		}
		for _, out := range []string{"dist", "lib"} {
			if b, err := os.ReadFile(filepath.Join(dir, "packages/core", out, "index.js")); err != nil || string(b) != "exports.v = 1;\n" {
				t.Fatalf("%s: core/%s holds %q (%v)", when, out, b, err)
			}
		}
	}
	green(dir, "the first run")
	green(dir, "the second run") // its key holds the undeclared lib, which the first one wrote
	n := ran()
	green(dir, "nothing changed")
	if got := ran(); got != n {
		t.Errorf("nothing changed, and the root's build ran again (%d times, then %d)", n, got)
	}

	write(t, src(dir), "exports.v = 2;\n")
	if r := e.runEnv(dir, env, "test"); r.code != 4 {
		t.Fatalf("core gives 2 where app's test wants 1: want exit 4 (tests failed): %s", r)
	}
	write(t, src(dir), "exports.v = 1;\n")
	green(dir, "the edit undone")

	for _, out := range []string{"dist", "lib"} {
		if err := os.RemoveAll(filepath.Join(dir, "packages/core", out)); err != nil {
			t.Fatal(err)
		}
		green(dir, out+" deleted")
	}
	write(t, filepath.Join(dir, "packages/core/dist/index.js"), "exports.v = 3;\n")
	green(dir, "dist edited")

	// A second checkout, with nothing built, beside the same cache.
	other := rootBuilt(t)
	b, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(other, "package-lock.json"), string(b))
	green(other, "a second checkout")
}

// tsc -b at the root, which builds what its projects refer to, on TypeScript 5 and 7: an edit, a type
// error, a file added and removed, an output deleted (beside which the compiler's notes say that it is up to
// date) and a second checkout.
func TestRootBuildByTsc(t *testing.T) {
	needNode(t)
	seed := nodeSeed(t)
	e := tsHostEnv(t, seed)
	for _, fixture := range []string{"ts59", "ts"} {
		t.Run(fixture, func(t *testing.T) {
			e := e.sub(t)
			b, err := os.ReadFile(filepath.Join(seed, "fixtures", fixture, "package.json"))
			if err != nil {
				t.Fatal(err)
			}
			var pj struct {
				DevDependencies map[string]string `json:"devDependencies"`
			}
			if err := json.Unmarshal(b, &pj); err != nil {
				t.Fatal(err)
			}
			tsc := pj.DevDependencies["typescript"]
			project := func(refs string) string {
				return `{ "compilerOptions": { "composite": true, "module": "nodenext", "target": "es2022", "types": [], "strict": true, "rootDir": "src", "outDir": "dist" }, "include": ["src"], "references": [` + refs + `] }`
			}
			lay := func() string {
				dir := filepath.Join(t.TempDir(), "mono")
				for f, s := range map[string]string{
					"jk.toml":                     "[node]\nbuild = \"build\"\n",
					".gitignore":                  "node_modules\ndist\n*.tsbuildinfo\n",
					"package.json":                `{ "name": "mono", "version": "1.0.0", "private": true, "workspaces": ["packages/*"], "devDependencies": { "typescript": "` + tsc + `" }, "scripts": { "build": "tsc -b" } }`,
					"tsconfig.json":               `{ "files": [], "references": [{ "path": "packages/core" }, { "path": "packages/app" }] }`,
					"packages/core/package.json":  `{ "name": "core", "version": "1.0.0", "type": "module", "main": "dist/index.js", "types": "dist/index.d.ts" }`,
					"packages/core/tsconfig.json": project(""),
					"packages/core/src/index.ts":  "export const v: number = 1;\n",
					"packages/app/package.json":   `{ "name": "app", "version": "1.0.0", "type": "module", "main": "dist/index.js", "dependencies": { "core": "1.0.0" }, "scripts": { "test": "node --test" } }`,
					"packages/app/tsconfig.json":  project(`{ "path": "../core" }`),
					"packages/app/src/index.ts":   "import { v } from \"core\";\nexport const w: number = v;\n",
					"packages/app/a.test.js": `import test from "node:test";
import assert from "node:assert";
import { w } from "./dist/index.js";
test("reads core", () => assert.equal(w, 1));
`,
				} {
					writeFile(t, filepath.Join(dir, filepath.FromSlash(f)), s)
				}
				seedLock(t, seed, fixture, dir, "mono", map[string]string{
					"":                  `{"name": "mono", "version": "1.0.0", "workspaces": ["packages/*"], "devDependencies": {"typescript": "` + tsc + `"}}`,
					"node_modules/core": `{"resolved": "packages/core", "link": true}`,
					"node_modules/app":  `{"resolved": "packages/app", "link": true}`,
					"packages/core":     `{"version": "1.0.0"}`,
					"packages/app":      `{"version": "1.0.0", "dependencies": {"core": "1.0.0"}}`,
				})
				return dir
			}
			dir := lay()
			src := filepath.Join(dir, "packages/core/src/index.ts")
			for _, step := range []struct {
				name string
				do   func()
				ok   bool
			}{
				{"the first run", func() {}, true},
				{"again", func() {}, true},
				{"another value", func() { write(t, src, "export const v: number = 2;\n") }, false},
				{"put back", func() { write(t, src, "export const v: number = 1;\n") }, true},
				{"a type error", func() { write(t, src, "export const v: string = 1;\n") }, false},
				{"it again", func() {}, false},
				{"put back again", func() { write(t, src, "export const v: number = 1;\n") }, true},
				{"a file with an error", func() { writeFile(t, filepath.Join(dir, "packages/core/src/new.ts"), "export const n: string = 1;\n") }, false},
				{"the file gone", func() { _ = os.Remove(filepath.Join(dir, "packages/core/src/new.ts")) }, true},
				{"core's dist gone", func() { _ = os.RemoveAll(filepath.Join(dir, "packages/core/dist")) }, true},
				{"every dist gone", func() {
					_ = os.RemoveAll(filepath.Join(dir, "packages/core/dist"))
					_ = os.RemoveAll(filepath.Join(dir, "packages/app/dist"))
				}, true},
			} {
				step.do()
				if r := e.jk(dir, "test"); (r.code == 0) != step.ok {
					t.Fatalf("%s: want it green: %v: %s", step.name, step.ok, r)
				}
			}
			other := lay()
			if r := e.jk(other, "test"); r.code != 0 {
				t.Fatalf("a second checkout: %s", r)
			}
		})
	}
}

// The root's build is the same thing by whichever manager the workspace has.
func TestRootBuildByEachManager(t *testing.T) {
	needNode(t)
	seed := nodeSeed(t)
	top := newEnv(t)
	for _, c := range []struct {
		name, bin, dep string
		lock           []string
	}{
		{"pnpm", "tools/bin", "workspace:*", []string{"pnpm", "install", "--offline"}},
		{"yarn", "berry/bin", "workspace:*", []string{"yarn", "install"}},
		{"bun", "bun/bin", "workspace:*", []string{"bun", "install"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := top.sub(t)
			e.vars = append(e.vars, "PATH="+filepath.Join(seed, filepath.FromSlash(c.bin))+string(os.PathListSeparator)+pathOf(e.vars), "BUILDS="+filepath.Join(t.TempDir(), "builds"))
			dir := rootBuilt(t)
			writeFile(t, filepath.Join(dir, "packages/app/package.json"), `{ "name": "app", "version": "1.0.0", "dependencies": { "core": "`+c.dep+`" }, "scripts": { "test": "node --test" } }`)
			switch c.name {
			case "pnpm":
				writeFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - \"packages/*\"\n")
			case "yarn":
				writeFile(t, filepath.Join(dir, ".yarnrc.yml"), "enableTelemetry: false\nnodeLinker: node-modules\n")
			}
			lockWith(t, e, dir, c.lock...)
			src := filepath.Join(dir, "packages/core/src/index.js")
			for _, step := range []struct {
				name string
				do   func()
				ok   bool
			}{
				{"the first run", func() {}, true},
				{"an edit", func() { write(t, src, "exports.v = 2;\n") }, false},
				{"put back", func() { write(t, src, "exports.v = 1;\n") }, true},
				{"dist gone", func() { _ = os.RemoveAll(filepath.Join(dir, "packages/core/dist")) }, true},
			} {
				step.do()
				if r := e.jk(dir, "test"); (r.code == 0) != step.ok {
					t.Fatalf("%s: want it green: %v: %s", step.name, step.ok, r)
				}
			}
		})
	}
}

// The root's build beside a package that builds itself, in whose dist it writes as well: nothing says so,
// so it runs each time.
func TestRootBuildBesideAPackagesOwn(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := rootBuilt(t)
	writeFile(t, filepath.Join(dir, "packages/core/package.json"), `{ "name": "core", "version": "1.0.0", "main": "dist/index.js", "scripts": { "build": "node own.mjs" } }`)
	writeFile(t, filepath.Join(dir, "packages/core/own.mjs"), `import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.copyFileSync("src/index.js", "dist/index.js");
`)
	writeFile(t, filepath.Join(dir, "build.mjs"), `import fs from "node:fs";
fs.mkdirSync("packages/core/lib", { recursive: true });
fs.copyFileSync("packages/core/src/index.js", "packages/core/lib/index.js");
fs.copyFileSync("packages/core/src/index.js", "packages/core/dist/extra.js");
`)
	writeFile(t, filepath.Join(dir, "packages/app/a.test.js"), `const test = require("node:test"), assert = require("node:assert");
test("reads core", () => { assert.equal(require("core").v, 1); assert.equal(require("../core/dist/extra.js").v, 1); });
`)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	src, extra := filepath.Join(dir, "packages/core/src/index.js"), filepath.Join(dir, "packages/core/dist/extra.js")
	for i, step := range []struct {
		do   func()
		code int
	}{
		{func() {}, 0}, {func() {}, 0},
		{func() { write(t, src, "exports.v = 2;\n") }, 4},
		{func() { write(t, src, "exports.v = 1;\n") }, 0},
		{func() { _ = os.RemoveAll(filepath.Dir(extra)) }, 0},
	} {
		step.do()
		if r := e.jk(dir, "test"); r.code != step.code {
			t.Fatalf("step %d: want exit %d: %s", i, step.code, r)
		}
	}
	if !fileExists(extra) {
		t.Error("what the root's build adds to core's dist is gone")
	}
}

// A test passed in one environment is not said to pass in another; a new terminal alone runs nothing
// again. So for a build script.
func TestNodeResultsAreOfTheirEnvironment(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "app")
	writeFile(t, filepath.Join(dir, "package.json"), `{ "name": "app", "version": "1.0.0", "main": "dist/i.js", "scripts": { "build": "node build.mjs", "test": "node --test" } }`)
	writeFile(t, filepath.Join(dir, "build.mjs"), `import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/i.js", "exports.url = " + JSON.stringify(process.env.API_URL ?? "none"));
`)
	writeFile(t, filepath.Join(dir, "a.test.js"), `const test = require("node:test"), assert = require("node:assert");
test("has no flag", () => assert.equal(process.env.FEATURE_FLAG, undefined));
`)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	test := func(code int, status string, env ...string) {
		t.Helper()
		r := e.runEnv(dir, env, "-O", "jsonl", "test")
		if r.code != code {
			t.Fatalf("with %v: want exit %d: %s", env, code, r)
		}
		for step, st := range stepStatuses(t, r.stdout) {
			if strings.HasSuffix(step, "node:test") && st != status {
				t.Errorf("with %v: %s %s, want %s", env, step, st, status)
			}
		}
	}
	test(0, "succeeded")
	test(0, "cached")
	test(0, "cached", "SHLVL=9", "WT_SESSION=another", "SSH_CONNECTION=1 2 3 4")
	test(4, "failed", "FEATURE_FLAG=1")
	test(4, "failed", "FEATURE_FLAG=") // set to nothing is set
	test(0, "cached")

	for _, url := range []string{"one", "two", "one"} {
		if r := e.runEnv(dir, []string{"API_URL=" + url}, "build"); r.code != 0 {
			t.Fatal(r)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "dist/i.js")); err != nil || !strings.Contains(string(b), `"`+url+`"`) {
			t.Errorf("API_URL=%s: built %q (%v)", url, b, err)
		}
	}
}

// A rename of an export reaches what tests put in its module's place, whichever way the mock is
// written; where one cannot be followed the answer says where, and does not say that nothing is left.
func TestNodeRenameReachesMocks(t *testing.T) {
	needNode(t)
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	const head = "declare const vi: { mock(p: unknown, f?: unknown): void; doMock(p: unknown, f?: unknown): void; fn(): any };\n"
	project := func(name string, files map[string]string) string {
		dir := tsHostProject(t, seed, name, 1, false)
		writeFile(t, filepath.Join(dir, "src/money.ts"), "export function fmt(n: number): string { return `${n}`; }\n")
		writeFile(t, filepath.Join(dir, "src/bill.ts"), "import { fmt } from \"./money.js\";\nexport const bill = () => fmt(1);\n")
		for f, s := range files {
			writeFile(t, filepath.Join(dir, filepath.FromSlash(f)), s)
		}
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		return dir
	}
	followed := map[string]string{
		"src/variable.test.ts":   head + "vi.mock(\"./money.js\", () => {\n  const m = { fmt: vi.fn() };\n  m.fmt.x = 1;\n  return m;\n});\n",
		"src/named.test.ts":      head + "const fake = () => ({ fmt: vi.fn() });\nvi.doMock(\"./money.js\", fake);\n",
		"src/__mocks__/money.ts": "export const fmt = () => \"x\";\nexport const both = () => fmt() + fmt();\n",
	}
	dir := project("followed", followed)
	r := e.jk(dir, "code", "rename", "src/money.fmt", "show")
	if r.code != 0 || !strings.Contains(r.stdout, "Nothing is left") {
		t.Fatalf("rename: %s", r)
	}
	for f := range followed {
		if s := read(t, filepath.Join(dir, filepath.FromSlash(f))); strings.Contains(s, "fmt") || !strings.Contains(s, "show") {
			t.Errorf("%s still has the old name:\n%s", f, s)
		}
	}

	dir = project("lost", map[string]string{
		"src/helpers.ts":   "export const make = () => ({ fmt: 1 });\n",
		"src/lost.test.ts": head + "import { make } from \"./helpers.js\";\nvi.mock(\"./money.js\", make);\n",
	})
	r = e.jk(dir, "code", "rename", "src/money.fmt", "show")
	if r.code != 0 || strings.Contains(r.stdout, "Nothing is left") || !strings.Contains(r.stdout, "Left to check by hand: what stands in for its module at src/lost.test.ts:3 (a mock)") {
		t.Fatalf("a mock that cannot be followed: %s", r)
	}

	// Tests and their __mocks__ that the project's configuration leaves out are read all the same.
	dir = project("outside", map[string]string{"src/__mocks__/money.ts": "export const fmt = () => \"x\";\n",
		"src/plain.test.ts": head + "vi.mock(\"./money.js\", () => ({ fmt: 1 }));\n",
		"tsconfig.json":     `{ "compilerOptions": { "strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": [] }, "include": ["src"], "exclude": ["src/__mocks__", "src/*.test.ts"] }`})
	r = e.jk(dir, "code", "rename", "src/money.fmt", "show")
	for _, f := range []string{"src/__mocks__/money.ts", "src/plain.test.ts"} {
		if s := read(t, filepath.Join(dir, f)); r.code != 0 || strings.Contains(s, "fmt") {
			t.Errorf("%s, outside the project, still has the old name: %s\n%s", f, r, s)
		}
	}
}

// A move of the file a package's entries are built from takes the entries with it: what uses the package
// builds after it.
func TestNodeMoveOfAnEntry(t *testing.T) {
	needNode(t)
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := builtWorkspace(t, seed, "entries", `, "scripts": { "build": "tsc -b" }`, true)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "file:packages/core/src/index.ts", "packages/core/src/lib.ts")
	t.Logf("move: %s", r)
	if s := read(t, filepath.Join(dir, "packages/core/package.json")); r.code != 0 || !strings.Contains(s, `"types": "./dist/lib.d.ts", "default": "./dist/lib.js"`) || strings.Contains(r.stdout, "no file names it") {
		t.Fatalf("move: %s\n%s", r, s)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Errorf("the build after the move: %s", r)
	}
}

// A project whose tests lie outside what its tsconfig.json includes: a rename, a change of parameters
// and a move reach them, and the answer's word that no test ran is true.
func TestNodeRefactorsOutsideInclude(t *testing.T) {
	needNode(t)
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "beside", 1, false)
	ran := filepath.Join(t.TempDir(), "ran.txt")
	pj := read(t, filepath.Join(dir, "package.json"))
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(pj, `"typecheck": "tsc --noEmit"`, `"typecheck": "tsc --noEmit", "test": "node --test test/*.test.ts"`, 1))
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(read(t, filepath.Join(dir, "package.json")), `"private": true,`, `"private": true, "type": "module",`, 1))
	for f, s := range map[string]string{
		"src/globals.d.ts":   "interface ImportMeta { url: string }\n",
		"src/lib/greet.ts":   "export function greet(who: string): string {\n  return \"hello \" + who;\n}\n",
		"src/main.ts":        "import { greet } from \"./lib/greet.js\";\nexport const said = greet(\"ts\");\nexport const at = new URL(\"./lib/greet.js\", import.meta.url);\n",
		"test/greet.test.ts": "import test from \"node:test\";\nimport { appendFileSync } from \"node:fs\";\nimport { greet } from \"../src/lib/greet.ts\";\ntest(\"greets\", () => {\n  appendFileSync(" + strconv.Quote(ran) + ", \"ran\\n\");\n  if (!greet(\"a\").includes(\"a\")) throw new Error(\"no a\");\n});\n",
	} {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(f)), s)
	}
	if r := e.jk(dir, "test"); r.code != 0 || read(t, ran) != "ran\n" {
		t.Fatalf("test: %s", r)
	}
	for _, c := range []struct {
		args             []string
		main, test, says string
	}{
		{[]string{"rename", "src/lib/greet.greet", "salute"}, "said = salute(\"ts\")", "salute(\"a\").includes", "Renamed "},
		{[]string{"signature", "src/lib/greet.salute", "loud: boolean <- true", "who"}, "said = salute(true, \"ts\")", "salute(true, \"a\")", "Changed the parameters"},
		{[]string{"rename", "file:src/lib/greet.ts", "src/words/salute.ts"}, `new URL("./words/salute.js", import.meta.url)`, `from "../src/words/salute.ts"`, "Moved "},
	} {
		r := e.jk(dir, append([]string{"code"}, c.args...)...)
		if r.code != 0 || !strings.Contains(r.stdout, c.says) || !strings.Contains(r.stdout, "Tests not run") {
			t.Fatalf("%s: %s\n%s", c.args, r, e.jkdLogTail())
		}
		for f, want := range map[string]string{"src/main.ts": c.main, "test/greet.test.ts": c.test} {
			if s := read(t, filepath.Join(dir, f)); !strings.Contains(s, want) {
				t.Errorf("%s: %s lacks %q:\n%s", c.args, f, want, s)
			}
		}
		if got := read(t, ran); got != "ran\n" {
			t.Errorf("%s: its check ran the tests: %q", c.args, got)
		}
	}
	if r := e.jk(dir, "test"); r.code != 0 || read(t, ran) != "ran\nran\n" {
		t.Errorf("the tests after: %s", r)
	}
}

// node --test that finds no file passes, and no test passed.
func TestNodeRunOfNoTest(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "none")
	writeFile(t, filepath.Join(dir, "package.json"), `{ "name": "none", "version": "1.0.0", "scripts": { "test": "node --test" } }`)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	for _, when := range []string{"run", "replayed"} {
		if r := e.jk(dir, "test"); r.code != 0 || !strings.Contains(r.stdout, "No test ran") || strings.Contains(r.stdout, "Tests passed") {
			t.Errorf("%s: %s", when, r)
		}
	}
}
