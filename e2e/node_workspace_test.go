package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// needNode skips t before any work when Node or npm is not on PATH: the node pack discovers Node
// there (it would download one otherwise).
func needNode(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			nodeMissing(t, "no %s on PATH: the node pack discovers Node there (it would download one otherwise)", tool)
		}
	}
}

// nodeSeed is the seed packs/node/test-seed.sh made (JK_E2E_NODE_SEED), or a skip.
func nodeSeed(t *testing.T) string {
	t.Helper()
	seed := os.Getenv("JK_E2E_NODE_SEED")
	if seed == "" || !fileExists(filepath.Join(seed, "fixtures", "ts", "package-lock.json")) {
		nodeMissing(t, "no Node seed: JK_E2E_NODE_SEED (packs/node/test-seed.sh)")
	}
	return seed
}

// nodeMissing skips t for want of Node or the Node seed, and fails it under CI (set on GitHub's
// runners): every CI job that runs these tests has Node and restores the seed (ci.yml), so one
// that skips there has stopped proving anything unseen.
func nodeMissing(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatalf("CI is set and "+format, args...)
	}
	t.Skipf(format, args...)
}

// nodeMono writes a Node workspace with no jk.toml: the root's package.json names packages/*
// (or pnpm's file does, for pnpm), lib builds dist/ from src/ and web builds a page from lib (a
// dependency on the workspace's own package, so the install needs no registry); each tests with
// node --test. dep is how web names lib ("1.0.0" for npm and Yarn 1, "workspace:*" for the rest).
func nodeMono(t *testing.T, dep string, pnpmFile bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "mono")
	ws := `, "workspaces": ["packages/*"]`
	if pnpmFile {
		ws = ""
		writeFile(t, filepath.Join(dir, "pnpm-workspace.yaml"), "packages:\n  - \"packages/*\"\n")
	}
	writeFile(t, filepath.Join(dir, "package.json"), `{ "name": "mono", "version": "1.0.0", "private": true`+ws+`,
  "scripts": { "build": "npm run build --workspaces", "test": "npm test --workspaces" } }
`)
	writeFile(t, filepath.Join(dir, "packages/lib/package.json"), `{ "name": "@mono/lib", "version": "1.0.0", "main": "dist/index.js",
  "scripts": { "build": "node build.mjs", "test": "node --test" } }
`)
	writeFile(t, filepath.Join(dir, "packages/lib/build.mjs"), `import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/index.js", fs.readFileSync("src/greet.js", "utf8"));
`)
	writeFile(t, filepath.Join(dir, "packages/lib/src/greet.js"), "exports.greet = (n) => \"hello \" + n;\n")
	writeFile(t, filepath.Join(dir, "packages/lib/test/greet.test.mjs"), `import test from "node:test";
import assert from "node:assert";
import { createRequire } from "node:module";
const { greet } = createRequire(import.meta.url)("../src/greet.js");
test("greets by name", () => assert.equal(greet("ann"), "hello ann"));
`)
	writeFile(t, filepath.Join(dir, "packages/web/package.json"), `{ "name": "web", "version": "1.0.0", "dependencies": { "@mono/lib": "`+dep+`" },
  "scripts": { "build": "node build.mjs", "test": "node --test" } }
`)
	writeFile(t, filepath.Join(dir, "packages/web/build.mjs"), `import fs from "node:fs";
import { createRequire } from "node:module";
const { greet } = createRequire(import.meta.url)("@mono/lib");
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/index.html", "<p>" + greet("web") + "</p>\n");
`)
	writeFile(t, filepath.Join(dir, "packages/web/test/page.test.mjs"), `import test from "node:test";
import assert from "node:assert";
import { createRequire } from "node:module";
const { greet } = createRequire(import.meta.url)("@mono/lib");
test("the page greets", () => assert.match(greet("x"), /hello/));
test("the page is short", () => assert.ok(greet("x").length < 40));
`)
	return dir
}

// lockWith runs the package manager's own install once, as a person would before committing the
// lock, then removes what it installed: jk's install starts from the lock alone.
func lockWith(t *testing.T, e *env, dir string, argv ...string) {
	t.Helper()
	exe := lookIn(pathOf(e.vars), argv[0])
	if exe == "" {
		t.Fatalf("no %s on the test's PATH", argv[0])
	}
	if r := e.run(dir, nil, exe, argv[1:]...); r.code != 0 {
		t.Fatalf("%s: %s", strings.Join(argv, " "), r)
	}
	for _, p := range []string{"node_modules", "packages/lib/node_modules", "packages/web/node_modules", ".pnp.cjs", ".pnp.loader.mjs", ".yarn/install-state.gz"} {
		_ = os.RemoveAll(filepath.Join(dir, filepath.FromSlash(p)))
	}
}

// pathOf is the last PATH in vars (Windows' names ignore case: its own is Path).
func pathOf(vars []string) string {
	p := ""
	for _, kv := range vars {
		k, v, _ := strings.Cut(kv, "=")
		if k == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(k, "PATH")) {
			p = v
		}
	}
	return p
}

func lookIn(path, name string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" { // npm is npm.cmd there
		exts = []string{".exe", ".cmd", ".bat"}
	}
	for _, d := range filepath.SplitList(path) {
		for _, ext := range exts {
			if f := filepath.Join(d, name+ext); fileExists(f) {
				return f
			}
		}
	}
	return ""
}

// TestNodeWorkspace: an npm workspace with no jk.toml is a jk workspace of its packages; one
// install at the root (npm ci), each package's build and node --test tests as actions; the output
// contract in a person's three modes (each run doing work, pinned by a golden) with the -O jsonl
// records of a fourth asserted by field; a no-op runs nothing; an edit to lib rebuilds lib and the
// package using it, not the install; jk build in a package builds what it needs; jk test -S
// selects files and names; a deleted node_modules is restored from the cache, its workspace links
// with it; a failing test fails the verb with its message. No registry, no network.
func TestNodeWorkspace(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := nodeMono(t, "1.0.0", false)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	greet := filepath.Join(dir, "packages/lib/src/greet.js")
	if runtime.GOOS == "windows" {
		// The goldens are Unix output; the same three builds run, and the records below hold.
		for i := range 3 {
			if i > 0 {
				appendTo(t, greet, fmt.Sprintf("// edit %d\n", i))
			}
			if r := e.jk(dir, "build"); r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
		}
	} else {
		g := newGolden(t, e, "node-workspace", "DIR="+dir)
		// web builds and tests on lib's build, not its tests: either settles first (lib's test
		// beside web's build and test; a busy runner settled web first). mono, the install
		// both wait for, settles first always.
		g.anyOrder("@mono/lib", "web")
		for i, mode := range []outMode{modeANSI, modePlain, modeQuiet} {
			if i > 0 {
				appendTo(t, greet, fmt.Sprintf("// edit %d\n", i))
			}
			if r := g.run(dir, []outMode{mode}, "build"); r.code != 0 {
				t.Fatalf("jk build (%s): %s", mode.name, r)
			}
		}
		g.check()
	}
	if b, err := os.ReadFile(filepath.Join(dir, "packages/web/dist/index.html")); err != nil || !strings.Contains(string(b), "hello web") {
		t.Fatalf("web's page was not built from lib: %q %v", b, err)
	}

	// The agents' channel: an edit to lib rebuilds lib and web, the install stays.
	appendTo(t, greet, "// edit 3\n")
	r, recs := jsonlRecords(t, e, dir, 0, "build")
	st := stepStatuses(t, r.stdout)
	for step, want := range map[string]string{". node:install": "cached", "packages/lib node:build": "succeeded", "packages/web node:build": "succeeded", "packages/lib node:test": "succeeded"} {
		if st[step] != want {
			t.Errorf("%s: %q, want %q (all %v)", step, st[step], want, st)
		}
	}
	var members []string
	for _, m := range jlist(oneRecord(t, recs, "plan")["members"]) {
		mm := jobj(m)
		members = append(members, fmt.Sprint(mm["member"], " ", mm["packs"]))
		if mm["member"] == "packages/web" {
			var steps []string
			for _, s := range jlist(mm["steps"]) {
				steps = append(steps, fmt.Sprint(jobj(s)["step"], " ", jobj(s)["kind"], " ", jobj(s)["label"]))
			}
			if !slices.Equal(steps, []string{"node:build node:build npm run build", "node:test node:test npm run test"}) {
				t.Errorf("web's steps %v", steps)
			}
		}
	}
	if !slices.Equal(members, []string{". [node]", "packages/lib [node]", "packages/web [node]"}) {
		t.Errorf("the plan's members %v", members)
	}
	rootNote := false
	for _, rec := range recordsOf(recs, "diagnostic") {
		d := jobj(rec["diagnostic"])
		if d["code"] == "node:build" && d["severity"] == "info" && strings.Contains(fmt.Sprint(d["message"]), `mono: the workspace root's "build" script is not run`) {
			rootNote = true
		}
	}
	if !rootNote {
		t.Errorf("-O jsonl lacks the info that the root's build script is not run:\n%s", r.stdout)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(sorted(got), []string{"@mono/lib test/greet.test.mjs greets by name passed",
		"web test/page.test.mjs the page greets passed", "web test/page.test.mjs the page is short passed"}) {
		t.Errorf("test cases %v", got)
	}

	// A no-op runs nothing.
	r = e.jk(dir, "build", "-O", "jsonl")
	for step, s := range stepStatuses(t, r.stdout) {
		if s != "cached" {
			t.Errorf("the no-op ran %s (%s)", step, s)
		}
	}

	// jk build in a package: its install root and the package it uses are planned with it.
	if err := os.RemoveAll(filepath.Join(dir, "packages/web/dist")); err != nil {
		t.Fatal(err)
	}
	r = e.jk(filepath.Join(dir, "packages/web"), "build", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:install"] != "cached" || st["packages/lib node:build"] != "cached" || !fileExists(filepath.Join(dir, "packages/web/dist/index.html")) {
		t.Errorf("jk build in packages/web: %v\n%s", st, r)
	}

	// jk test -S: a file and a name of one package; the other package's tests do not run.
	r = e.jk(dir, "test", "-S", "packages/web/test/page.test.mjs#the page is short", "-O", "jsonl")
	if got := casesIn(t, r.stdout); r.code != 0 || !slices.Equal(got, []string{"web test/page.test.mjs the page is short passed"}) {
		t.Errorf("jk test -S selected %v:\n%s", got, r)
	}

	// node_modules deleted: restored from the cache, npm not run, the workspace's own packages
	// linked again (a junction on Windows) and reached through the links.
	if err := os.RemoveAll(filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "build", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:install"] != "cached" || st["packages/web node:build"] != "cached" {
		t.Errorf("after node_modules was deleted: %v\n%s", st, r)
	}
	if !fileExists(filepath.Join(dir, "node_modules", ".package-lock.json")) {
		t.Errorf("the restore left no marker")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "node_modules", "@mono", "lib", "src", "greet.js")); err != nil || !strings.Contains(string(b), "hello") {
		t.Errorf("node_modules/@mono/lib does not reach packages/lib: %q %v", b, err)
	}

	// A failing test fails jk test, in the runner's words.
	writeFile(t, filepath.Join(dir, "packages/web/test/page.test.mjs"), `import test from "node:test";
import assert from "node:assert";
test("the page greets", () => assert.equal("hello", "bye"));
`)
	r = e.jk(dir, "test", "-O", "jsonl")
	if r.code == 0 || !slices.Contains(casesIn(t, r.stdout), "web test/page.test.mjs the page greets failed") {
		t.Errorf("a failing test: %s", r)
	}
}

// TestNodeManagers: pnpm, Yarn 1, Yarn 4 (Plug'n'Play and node_modules) and Bun workspaces build
// and test through jk with the manager's own frozen install, each found on PATH; a no-op runs
// nothing; the manager's installed tree deleted runs its install again. The managers come from the
// seed (JK_E2E_NODE_SEED); no registry, no network.
func TestNodeManagers(t *testing.T) {
	needNode(t)
	seed := nodeSeed(t)
	cases := []struct {
		name, bin, dep string
		pnpmFile       bool
		yarnrc         string
		lock           []string
		install, tree  string
	}{
		{"pnpm", "tools/bin", "workspace:*", true, "", []string{"pnpm", "install", "--offline"}, "pnpm install --frozen-lockfile --prefer-offline", "node_modules"},
		{"yarn1", "tools/bin", "1.0.0", false, "", []string{"yarn", "install", "--offline"}, "yarn install --frozen-lockfile --prefer-offline --non-interactive", "node_modules"},
		{"berry-pnp", "berry/bin", "workspace:*", false, "enableTelemetry: false\n", []string{"yarn", "install"}, "yarn install --immutable", ".pnp.cjs"},
		{"berry-node-modules", "berry/bin", "workspace:*", false, "enableTelemetry: false\nnodeLinker: node-modules\n", []string{"yarn", "install"}, "yarn install --immutable", "node_modules"},
		{"bun", "bun/bin", "workspace:*", false, "", []string{"bun", "install"}, "bun install --frozen-lockfile", "node_modules"},
	}
	top := newEnv(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// One daemon; each job's environment (its PATH) finds the manager.
			e := top.sub(t)
			e.vars = append(e.vars, "PATH="+filepath.Join(seed, filepath.FromSlash(c.bin))+string(os.PathListSeparator)+pathOf(e.vars))
			dir := nodeMono(t, c.dep, c.pnpmFile)
			if c.name == "yarn1" {
				// Yarn 1 (1.22.20 on) walks up from the project to the first package.json with a
				// packageManager field and refuses to run when it names anything but yarn@0 or
				// yarn@1: on Windows the test's directory is under the user's home, whose own
				// package.json may name pnpm. A project of Yarn 1's names it, as a person's would.
				pj := filepath.Join(dir, "package.json")
				writeFile(t, pj, strings.Replace(read(t, pj), `"private": true`, `"private": true, "packageManager": "yarn@1.22.22"`, 1))
			}
			if c.yarnrc != "" {
				writeFile(t, filepath.Join(dir, ".yarnrc.yml"), c.yarnrc)
				writeFile(t, filepath.Join(dir, "yarn.lock"), "")
			}
			lockWith(t, e, dir, c.lock...)
			r := e.jk(dir, "build", "-O", "jsonl")
			if r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			label := ""
			for _, rec := range recordsOf(events(t, r.stdout), "plan") {
				for _, m := range jlist(rec["members"]) {
					for _, s := range jlist(jobj(m)["steps"]) {
						if jobj(s)["step"] == "node:install" {
							label = fmt.Sprint(jobj(s)["label"])
						}
					}
				}
			}
			if label != c.install {
				t.Errorf("the install is %q, want %q", label, c.install)
			}
			if got := sorted(casesIn(t, r.stdout)); len(got) != 3 {
				t.Errorf("test cases %v", got)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "packages/web/dist/index.html")); err != nil || !strings.Contains(string(b), "hello web") {
				t.Errorf("web's page: %q %v", b, err)
			}
			r = e.jk(dir, "build", "-O", "jsonl")
			for step, s := range stepStatuses(t, r.stdout) {
				if s != "cached" {
					t.Errorf("the no-op ran %s (%s)", step, s)
				}
			}
			if err := os.RemoveAll(filepath.Join(dir, c.tree)); err != nil {
				t.Fatal(err)
			}
			r = e.jk(dir, "build", "-O", "jsonl")
			if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:install"] != "succeeded" {
				t.Errorf("after %s was deleted the install did not run: %v\n%s", c.tree, st, r)
			}
		})
	}
}

// tsProject is a TypeScript package of the seed's (TypeScript and Vitest): tsc builds lib/ from
// src/, Vitest tests two modules each through its own test file.
func tsProject(t *testing.T, seed string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "ts")
	lock := read(t, filepath.Join(seed, "fixtures", "ts", "package-lock.json"))
	pj := read(t, filepath.Join(seed, "fixtures", "ts", "package.json"))
	writeFile(t, filepath.Join(dir, "package-lock.json"), lock)
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(pj, `"private": true,`, `"private": true,
  "scripts": { "build": "tsc -p tsconfig.json", "test": "vitest run" },`, 1))
	writeFile(t, filepath.Join(dir, "tsconfig.json"), `{
  // tsc writes lib/
  "compilerOptions": { "outDir": "lib", "rootDir": "src", "module": "nodenext", "target": "es2022", "strict": true, },
  "include": ["src"],
}
`)
	writeFile(t, filepath.Join(dir, "src/math.ts"), "export const add = (a: number, b: number): number => a + b;\n")
	writeFile(t, filepath.Join(dir, "src/text.ts"), "export const shout = (s: string): string => s.toUpperCase();\n")
	writeFile(t, filepath.Join(dir, "test/math.test.ts"), "import { test, expect } from \"vitest\";\nimport { add } from \"../src/math\";\ntest(\"adds\", () => expect(add(1, 2)).toBe(3));\n")
	writeFile(t, filepath.Join(dir, "test/text.test.ts"), "import { test, expect } from \"vitest\";\nimport { shout } from \"../src/text\";\ntest(\"shouts\", () => expect(shout(\"a\")).toBe(\"A\"));\n")
	return dir
}

// TestNodeTypeScript: a TypeScript package builds with its own tsc into the outDir its tsconfig
// names (comments and all), a type error fails the build as a located error, Vitest's results are
// the verdict, and after a pass an edit runs only the tests Vitest relates to the changed file,
// saying so; --rerun runs them all. npm installs offline from the seed's cache.
func TestNodeTypeScript(t *testing.T) {
	needNode(t)
	seed := nodeSeed(t)
	e := newEnv(t)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	copyTree(t, filepath.Join(seed, "npm-cache"), cache)
	e.vars = append(e.vars, "npm_config_cache="+cache, "npm_config_offline=true")
	dir := tsProject(t, seed)

	r := e.jk(dir, "build", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	if !fileExists(filepath.Join(dir, "lib", "math.js")) {
		t.Errorf("tsc wrote no lib/math.js")
	}
	if got := sorted(casesIn(t, r.stdout)); !slices.Equal(got, []string{"ts-fixture test/math.test.ts adds passed", "ts-fixture test/text.test.ts shouts passed"}) {
		t.Errorf("test cases %v", got)
	}

	// A type error: the build fails with tsc's error at its place.
	// The tests follow the build: they do not run at all, compile errors first.
	math := filepath.Join(dir, "src/math.ts")
	writeFile(t, math, "export const add = (a: number, b: number): number => \"no\";\n")
	r = e.jk(dir, "build", "-O", "jsonl")
	located := false
	for _, rec := range recordsOf(events(t, r.stdout), "diagnostic") {
		d := jobj(rec["diagnostic"])
		loc := jobj(d["location"])
		if d["severity"] == "error" && d["code"] == "tsc" && strings.HasSuffix(fmt.Sprint(loc["file"]), "src/math.ts") && jnum(loc["line"]) == 1 {
			located = true
		}
	}
	if st := stepStatuses(t, r.stdout); r.code == 0 || !located || st[". node:build"] != "failed" || st[". node:test"] != "skipped" {
		t.Errorf("a type error: exit %d, located %v, steps %v\n%s", r.code, located, st, r.stdout)
	}

	// Fixed and passing; then an edit to math alone runs math's tests alone.
	writeFile(t, math, "export const add = (a: number, b: number): number => a + b;\n")
	if r = e.jk(dir, "test", "-O", "jsonl"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	writeFile(t, math, "export const add = (a: number, b: number): number => b + a;\n")
	r = e.jk(dir, "test", "-O", "jsonl")
	said := false
	for _, rec := range recordsOf(events(t, r.stdout), "diagnostic") {
		if d := jobj(rec["diagnostic"]); d["code"] == "node:related" && strings.Contains(fmt.Sprint(d["message"]), "vitest ran the tests related to 1 file(s) changed since the last passing run (src/math.ts)") {
			said = true
		}
	}
	// The run reports the whole suite: text's test as replayed from the last pass.
	if got, ran := casesIn(t, r.stdout), ranCasesIn(t, r.stdout); r.code != 0 || !said || !slices.Equal(sorted(got), []string{"ts-fixture test/math.test.ts adds passed", "ts-fixture test/text.test.ts shouts passed"}) ||
		!slices.Equal(ran, []string{"ts-fixture test/math.test.ts adds passed"}) {
		t.Errorf("after an edit to math: said %v, cases %v, ran %v\n%s", said, got, ran, r)
	}
	// Nothing changed since: the related run's pass is the suite's, replayed; no test runs.
	if r = e.jk(dir, "test", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". node:test"] != "cached" || len(casesIn(t, r.stdout)) != 2 || len(ranCasesIn(t, r.stdout)) != 0 {
		t.Errorf("with nothing changed: steps %v, cases %v, ran %v\n%s", stepStatuses(t, r.stdout), casesIn(t, r.stdout), ranCasesIn(t, r.stdout), r)
	}
	writeFile(t, math, "export const add = (a: number, b: number): number => a + b + 0;\n")
	if r = e.jk(dir, "test", "--rerun", "-O", "jsonl"); len(casesIn(t, r.stdout)) != 2 {
		t.Errorf("--rerun ran %v", casesIn(t, r.stdout))
	}
}

// TestNodeGoWorkspace: a jk.toml workspace of a Go module and a Node package with no manifest of
// its own builds and tests in one job, one plan, each language's results in it; an edit to the
// Node package leaves the Go module's steps cached.
func TestNodeGoWorkspace(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "duo")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"duo\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"api\", \"web\"]\n")
	writeFile(t, filepath.Join(dir, "api/go.mod"), "module example.com/api\n\ngo 1.24\n")
	writeFile(t, filepath.Join(dir, "api/api.go"), "package api\n\n// Greeting is the API's answer.\nfunc Greeting() string { return \"hello\" }\n")
	writeFile(t, filepath.Join(dir, "api/api_test.go"), "package api\n\nimport \"testing\"\n\nfunc TestGreeting(t *testing.T) {\n\tif Greeting() != \"hello\" {\n\t\tt.Fatal(Greeting())\n\t}\n}\n")
	writeFile(t, filepath.Join(dir, "web/package.json"), `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs", "test": "node --test" } }
`)
	writeFile(t, filepath.Join(dir, "web/package-lock.json"), `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }
`)
	writeFile(t, filepath.Join(dir, "web/build.mjs"), "import fs from \"node:fs\";\nfs.mkdirSync(\"dist\", { recursive: true });\nfs.copyFileSync(\"index.html\", \"dist/index.html\");\n")
	writeFile(t, filepath.Join(dir, "web/index.html"), "<p>hello</p>\n")
	writeFile(t, filepath.Join(dir, "web/test/page.test.mjs"), "import test from \"node:test\";\nimport assert from \"node:assert\";\nimport fs from \"node:fs\";\ntest(\"the page greets\", () => assert.match(fs.readFileSync(\"index.html\", \"utf8\"), /hello/));\n")

	r, recs := jsonlRecords(t, e, dir, 0, "test")
	var packs []string
	for _, m := range jlist(oneRecord(t, recs, "plan")["members"]) {
		packs = append(packs, fmt.Sprint(jobj(m)["member"], " ", jobj(m)["packs"]))
	}
	if !slices.Equal(packs, []string{"api [go]", "web [node]"}) {
		t.Errorf("the plan's members %v", packs)
	}
	got := strings.Join(casesIn(t, r.stdout), "\n")
	if !strings.Contains(got, "TestGreeting passed") || !strings.Contains(got, "web test/page.test.mjs the page greets passed") {
		t.Errorf("one job's results lack a language's: %s", got)
	}
	appendTo(t, filepath.Join(dir, "web/index.html"), "<p>more</p>\n")
	r = e.jk(dir, "test", "-O", "jsonl")
	for step, s := range stepStatuses(t, r.stdout) {
		if strings.HasPrefix(step, "api ") && s != "cached" {
			t.Errorf("an edit to web ran %s (%s)", step, s)
		}
	}
	if st := stepStatuses(t, r.stdout); st["web node:build"] != "succeeded" {
		t.Errorf("an edit to web did not build it: %v", st)
	}
}

// TestGoEmbedsTheWebBundle: a Go module whose package embeds the bundle the web member below it
// builds into web/dist (Woodpecker CI's shape). An edit to the page rebuilds the bundle and runs
// the Go tests that embed it after it, on the new bundle; the next build with nothing changed runs
// nothing: the Go tests' tree is keyed when they are about to run, the bundle as the build's
// output (keyed when planned, the rewritten bundle moved it, and every web edit cost one more pass
// through go).
func TestGoEmbedsTheWebBundle(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "app")
	writeFile(t, filepath.Join(dir, "jk.toml"), "[workspace]\nmembers = [\".\", \"web\"]\n")
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/app\n\ngo 1.24\n")
	writeFile(t, filepath.Join(dir, "web/web.go"), "// Package web serves the bundle.\npackage web\n\nimport \"embed\"\n\n//go:embed all:dist\nvar files embed.FS\n\n// Page is the bundle's page.\nfunc Page() string { b, _ := files.ReadFile(\"dist/index.html\"); return string(b) }\n")
	writeFile(t, filepath.Join(dir, "web/web_test.go"), "package web\n\nimport (\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestPage(t *testing.T) {\n\tif !strings.Contains(Page(), \"hello\") {\n\t\tt.Fatal(Page())\n\t}\n}\n")
	writeFile(t, filepath.Join(dir, "web/dist/index.html"), "placeholder hello\n")
	writeFile(t, filepath.Join(dir, "web/package.json"), `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs" } }
`)
	writeFile(t, filepath.Join(dir, "web/package-lock.json"), `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }
`)
	writeFile(t, filepath.Join(dir, "web/build.mjs"), "import fs from \"node:fs\";\nfs.rmSync(\"dist\", { recursive: true, force: true });\nfs.mkdirSync(\"dist\", { recursive: true });\nfs.copyFileSync(\"index.html\", \"dist/index.html\");\n")
	writeFile(t, filepath.Join(dir, "web/index.html"), "<p>hello</p>\n")

	if r := e.jk(dir, "test", "-O", "jsonl"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	writeFile(t, filepath.Join(dir, "web/index.html"), "<p>hello again</p>\n")
	r := e.jk(dir, "test", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st["web node:build"] != "succeeded" || st[". go:test"] != "succeeded" {
		t.Fatalf("an edit to the page: steps %v\n%s", st, r)
	}
	r = e.jk(dir, "test", "-O", "jsonl")
	for step, s := range stepStatuses(t, r.stdout) {
		if s != "cached" {
			t.Errorf("nothing changed, and %s ran (%s)", step, s)
		}
	}
}

// embedsWeb is a workspace of a Go program (cmd/show) that prints the page the member web makes, which
// it embeds, then does what then says, and a member of web's shape (other) that nothing reads.
func embedsWeb(t *testing.T, then string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	in := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	writeFile(t, in("jk.toml"), "[workspace]\nmembers = [\".\", \"web\", \"other\"]\n")
	writeFile(t, in("go.mod"), "module example.com/app\n\ngo 1.24\n")
	writeFile(t, in("bundle.go"), "// Package app holds the page.\npackage app\n\nimport \"embed\"\n\n// Files are the page's.\n//\n//go:embed all:web/dist\nvar Files embed.FS\n")
	writeFile(t, in("cmd/show/main.go"), "package main\n\nimport (\n\t\"fmt\"\n\t\"time\"\n\n\t\"example.com/app\"\n)\n\nvar wait = time.Sleep\n\nfunc main() {\n\tb, _ := app.Files.ReadFile(\"web/dist/index.html\")\n\tfmt.Print(string(b))\n\t"+then+"\n}\n")
	writeFile(t, in("web/dist/.gitkeep"), "")
	for _, m := range []string{"web", "other"} {
		writeFile(t, in(m+"/package.json"), `{ "name": "`+m+`", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs", "typecheck": "node -e 0" } }`+"\n")
		writeFile(t, in(m+"/package-lock.json"), `{ "name": "`+m+`", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "`+m+`", "version": "1.0.0" } } }`+"\n")
		writeFile(t, in(m+"/build.mjs"), "import fs from \"node:fs\";\nfs.mkdirSync(\"dist\", { recursive: true });\nfs.copyFileSync(\"index.html\", \"dist/index.html\");\n")
		writeFile(t, in(m+"/index.html"), "<p>0</p>\n")
	}
	return dir
}

// TestSelectionBuildsWhatItEmbeds: a program selected by -m (as a member, or a directory in one) is
// built of the page the member beside it makes now, not of the one the last whole build left; the
// page's own checks are not run for it. A member nothing selected reads stays out.
func TestSelectionBuildsWhatItEmbeds(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := embedsWeb(t, "")
	in := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("the whole build: %s", r)
	}
	for i, args := range [][]string{{"run", "-m", "cmd/show"}, {"run", "-m", "."}, {"build", "-S", "-m", "cmd/show"}, {"build", "-m", "."}} {
		page := fmt.Sprintf("<p>%d</p>\n", i+1)
		writeFile(t, in("web/index.html"), page)
		if args[0] == "run" {
			if r := e.jk(dir, args...); r.code != 0 || !strings.HasSuffix(r.stdout, page) {
				t.Errorf("jk %v does not show the page as it is: %s", args, r)
			}
			continue
		}
		r := e.jk(dir, append(args, "-O", "jsonl")...)
		st := stepStatuses(t, r.stdout)
		if r.code != 0 || st["web node:build"] != "succeeded" || st["web node:check"] != "" || st["other node:build"] != "" {
			t.Errorf("jk %v: steps %v\n%s", args, st, r)
		}
		if b, err := os.ReadFile(in("web/dist/index.html")); err != nil || string(b) != page {
			t.Errorf("jk %v left the page %q (%v)", args, b, err)
		}
	}
}

// TestGoEmbedsAnUnbuiltBundle: the same shape with the web project in no jk.toml. jk builds the Go
// module alone, and says so where the bundle it embeds is missing or older than the page's sources,
// naming the lines that make the web project a member; those lines, written, build it first. A
// bundle that is committed, up to date, or built some other way on purpose (excluded) is left alone.
func TestGoEmbedsAnUnbuiltBundle(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "app")
	in := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	writeFile(t, in("go.mod"), "module example.com/app\n\ngo 1.24\n")
	writeFile(t, in("main.go"), "package main\n\nimport (\n\t\"embed\"\n\t\"fmt\"\n)\n\n//go:embed all:web/dist\nvar files embed.FS\n\nfunc main() { b, _ := files.ReadFile(\"web/dist/index.html\"); fmt.Print(string(b)) }\n")
	writeFile(t, in("web/dist/.gitkeep"), "")
	writeFile(t, in("web/package.json"), `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs" } }`+"\n")
	writeFile(t, in("web/build.mjs"), "import fs from \"node:fs\";\nfs.mkdirSync(\"dist\", { recursive: true });\nfs.copyFileSync(\"index.html\", \"dist/index.html\");\n")
	writeFile(t, in("web/index.html"), "<p>hello</p>\n")
	const lines = "Try: write in jk.toml\n[workspace]\nmembers = [\".\", \"web\"]"
	warned := func(when, want string) {
		t.Helper()
		r, recs := jsonlRecords(t, e, dir, 0, "build")
		var got []string
		for _, rec := range recs {
			if d := jobj(rec["diagnostic"]); d["code"] == "core:embed-unbuilt" {
				got = append(got, fmt.Sprint(d["severity"], ": ", d["message"]))
			}
		}
		if want == "" && len(got) > 0 || want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], "warning: web/dist is embedded") || !strings.Contains(got[0], want)) {
			t.Errorf("%s: warnings %q, want one with %q\n%s", when, got, want, r)
		}
	}
	at := func(rel string, ago time.Duration) {
		t.Helper()
		when := time.Now().Add(-ago)
		if err := os.Chtimes(in(rel), when, when); err != nil {
			t.Fatal(err)
		}
	}

	warned("nothing built", `holds nothing built: it is made by the "build" script of package.json in web`)
	warned("nothing built, again", lines)
	if r := e.jk(dir, "build"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "members = [\".\", \"web\"]") {
		t.Errorf("a person is not told the lines: %s", r)
	}

	writeFile(t, in("web/dist/index.html"), "<p>old</p>\n")
	at("web/dist/index.html", time.Hour)
	warned("a committed bundle", "")
	writeFile(t, in(".gitignore"), "web/dist/*\n!web/dist/.gitkeep\n")
	at("web/build.mjs", 2*time.Hour)
	at("web/package.json", 2*time.Hour)
	warned("an old bundle", "is older than web/index.html")
	at("web/index.html", 2*time.Hour)
	warned("a bundle newer than its sources", "")
	at("web/index.html", 0)
	writeFile(t, in("jk.toml"), "[workspace]\nmembers = [\".\"]\n")
	warned("a workspace that lists others", "Try: add \"web\" to `members` of [workspace] in jk.toml")
	writeFile(t, in("jk.toml"), "[workspace]\nmembers = [\".\"]\nexclude = [\"web\"]\n")
	warned("an excluded project", "")

	needNode(t)
	writeFile(t, in("web/package-lock.json"), `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }`+"\n")
	writeFile(t, in("jk.toml"), strings.TrimPrefix(lines, "Try: write in jk.toml\n")+"\n")
	warned("the lines written", "")
	if b, err := os.ReadFile(in("web/dist/index.html")); err != nil || string(b) != "<p>hello</p>\n" {
		t.Errorf("the web project was not built: %q %v", b, err)
	}
}

// TestNodeRefusals: what the node pack refuses to plan, each in a person's two modes with its
// remedy whole (a golden) and as one error record in -O jsonl: a pnpm lock with no pnpm on PATH
// and no pin for corepack, and a package installed by a workspace root that no member holds.
func TestNodeRefusals(t *testing.T) {
	needNode(t)
	node, _ := exec.LookPath("node")
	nodeBin := filepath.Dir(node)
	if lookIn(nodeBin, "pnpm") != "" {
		t.Skip("pnpm sits beside node: the refusal cannot be shown")
	}
	e := newEnv(t)
	e.vars = append(e.vars, "PATH="+nodeBin)
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real // jk names a directory by its real path: /private/var on macOS, the long form of RUNNER~1 on Windows
	}
	pnpm := filepath.Join(root, "pnpm")
	writeFile(t, filepath.Join(pnpm, "package.json"), `{ "name": "app", "version": "1.0.0", "scripts": { "build": "node -e 0" } }`+"\n")
	writeFile(t, filepath.Join(pnpm, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	unlisted := filepath.Join(root, "unlisted")
	writeFile(t, filepath.Join(unlisted, "jk.toml"), "name = \"front\"\n\n[workspace]\nmembers = [\"front/app\"]\n")
	writeFile(t, filepath.Join(unlisted, "front/package.json"), `{ "name": "front", "private": true, "workspaces": ["app"] }`+"\n")
	writeFile(t, filepath.Join(unlisted, "front/package-lock.json"), "{}\n")
	writeFile(t, filepath.Join(unlisted, "front/app/package.json"), `{ "name": "app", "version": "1.0.0", "scripts": { "build": "node -e 0" } }`+"\n")
	var g *golden // the goldens are Unix output; on Windows the records alone are asserted
	if runtime.GOOS != "windows" {
		g = newGolden(t, e, "node-refusals", "ROOT="+root)
	}
	for _, c := range []struct {
		dir  string
		want string
	}{
		{pnpm, `app: pnpm-lock.yaml names pnpm, which is not on PATH: install pnpm (https://pnpm.io/installation), or pin it in package.json ("packageManager": "pnpm@<version>") for Node's corepack to fetch`},
		{unlisted, `app: its packages are installed at ` + filepath.Join(unlisted, "front") + ` (the workspace's install root), which is no member of the workspace; list "front" in the root jk.toml's [workspace] members`},
	} {
		var r result
		if g != nil {
			r = g.run(c.dir, humanModes, "build")
		} else {
			r = e.jk(c.dir, "build")
		}
		if r.code == 0 {
			t.Errorf("jk build in %s passed: %s", filepath.Base(c.dir), r)
		}
		_, recs := jsonlRecords(t, e, c.dir, r.code, "build")
		var msgs []string
		for _, rec := range recs {
			if rec["type"] == "error" || (rec["type"] == "diagnostic" && jobj(rec["diagnostic"])["severity"] == "error") {
				msgs = append(msgs, fmt.Sprint(rec["message"], jobj(rec["diagnostic"])["message"]))
			}
		}
		if all := strings.Join(msgs, "\n"); !strings.Contains(all, c.want) {
			t.Errorf("%s: -O jsonl's error lacks %q:\n%s", filepath.Base(c.dir), c.want, all)
		}
	}
	if g != nil {
		g.check()
	}
}

func sorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

// nodeTree is every entry under root: a file's bytes (as a digest) and executable bit, a
// directory, a link's target (a Windows junction's, relative to it, so two checkouts compare).
func nodeTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if target, junction, ok, err := osfile.ReadTreeLink(p, de.Type()); err != nil {
			return err
		} else if ok {
			if junction {
				target, _ = filepath.Rel(filepath.Dir(p), target)
			}
			out[rel] = "link " + filepath.ToSlash(target)
			return nil
		}
		switch {
		case de.IsDir():
			out[rel] = "dir"
		case de.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			fi, err := de.Info()
			if err != nil {
				return err
			}
			h := sha256.Sum256(b)
			out[rel] = hex.EncodeToString(h[:]) + map[bool]string{true: " exec"}[runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 != 0]
		default:
			out[rel] = "other " + de.Type().String()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sameTree fails t for every entry got and want do not share.
func sameTree(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	bad := 0
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] != want[k] && bad < 20 {
			t.Errorf("%s: %s is %q, want %q", what, k, got[k], want[k])
			bad++
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok && bad < 20 {
			t.Errorf("%s: %s is there (%q), and npm ci makes no such entry", what, k, got[k])
			bad++
		}
	}
}

// TestNodeModulesRestored (JK-2ZB5B): a second checkout of a project already installed under the
// same jk home gets its node_modules from jk's cache, not from npm: byte for byte the tree npm ci
// makes (compared with npm ci's own in a third copy), and with an npm cache that is empty and
// offline, so an npm that ran would have failed. A checkout whose install key differs (its .npmrc,
// NODE_ENV) is a miss: npm ci runs. A file of a restored tree edited in place reaches nothing
// stored: the next checkout's tree is npm's again. npm installs offline from the seed's cache.
func TestNodeModulesRestored(t *testing.T) {
	needNode(t)
	seed := nodeSeed(t)
	e := newEnv(t)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	copyTree(t, filepath.Join(seed, "npm-cache"), cache)
	e.vars = append(e.vars, "npm_config_offline=true")
	withCache := []string{"npm_config_cache=" + cache}
	first := tsProject(t, seed)
	if r := e.run(first, withCache, filepath.Join(bin, exe("jk")), "build", "-O", "jsonl"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}

	// npm's own tree, in a copy of its own.
	ref := tsProject(t, seed)
	npm := lookIn(pathOf(e.vars), "npm")
	if r := e.run(ref, withCache, npm, "ci", "--no-audit", "--no-fund"); r.code != 0 {
		t.Fatalf("npm ci: %s", r)
	}
	want := nodeTree(t, filepath.Join(ref, "node_modules"))
	if len(want) < 100 {
		t.Fatalf("npm ci made %d entries: the test proves little", len(want))
	}

	// npm's cache, emptied in its place: under another path the build would run again, whose script gets it.
	full := cache + ".full"
	if err := os.Rename(cache, full); err != nil {
		t.Fatal(err)
	}
	restored := func(what string) string {
		t.Helper()
		dir := tsProject(t, seed)
		r := e.run(dir, withCache, filepath.Join(bin, exe("jk")), "build", "-O", "jsonl")
		if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:install"] != "cached" || st[". node:build"] != "cached" {
			t.Fatalf("%s: the install was not restored: %v\n%s", what, st, r)
		}
		sameTree(t, what, nodeTree(t, filepath.Join(dir, "node_modules")), want)
		if !fileExists(filepath.Join(dir, "lib", "math.js")) {
			t.Errorf("%s: the build's lib/ was not restored", what)
		}
		return dir
	}
	second := restored("a second checkout")

	// Edited in place, as a person or a tool may: nothing stored changes.
	edit := filepath.Join(second, "node_modules", "typescript", "package.json")
	f, err := os.OpenFile(edit, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n// edited in place\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	restored("a third checkout after an edit in the second")
	_ = os.RemoveAll(cache)
	if err := os.Rename(full, cache); err != nil {
		t.Fatal(err)
	}

	// A key input differs: npm ci runs (from the seed's cache: an empty one would fail).
	for _, c := range []struct {
		name  string
		files map[string]string
		vars  []string
	}{
		{"its .npmrc", map[string]string{".npmrc": "fund=false\n"}, nil},
		{"NODE_ENV", nil, []string{"NODE_ENV=development"}},
	} {
		dir := tsProject(t, seed)
		for name, body := range c.files {
			writeFile(t, filepath.Join(dir, name), body)
		}
		r := e.run(dir, append(slices.Clone(withCache), c.vars...), filepath.Join(bin, exe("jk")), "build", "-O", "jsonl")
		if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:install"] != "succeeded" {
			t.Errorf("%s differs, and npm ci did not run: %v\n%s", c.name, st, r)
		}
	}
}

// ranCasesIn are the test cases of a -O jsonl run that ran in it: not replayed from an earlier run.
func ranCasesIn(t *testing.T, out string) []string {
	t.Helper()
	var got []string
	for _, ev := range events(t, out) {
		if ev["type"] != "test-case" {
			continue
		}
		res, _ := ev["result"].(map[string]any)
		if res["replayedFrom"] != nil {
			continue
		}
		id, _ := res["test"].(map[string]any)
		var parts []string
		if cs, ok := id["container"].([]any); ok {
			for _, c := range cs {
				parts = append(parts, fmt.Sprint(c))
			}
		}
		got = append(got, strings.Join(append(parts, fmt.Sprint(id["case"]), fmt.Sprint(res["outcome"])), " "))
	}
	return got
}
