package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// builtWorkspace writes an npm workspace on the seed's TypeScript 6: packages/core, whose
// package.json names what its build writes (dist), and packages/app, which uses it. scripts are the
// app's; with refs each builds by project references (tsc -b).
func builtWorkspace(t *testing.T, seed, name, scripts string, refs bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	fixture := read(t, filepath.Join(seed, "fixtures", "ts6", "package.json"))
	_, dep, _ := strings.Cut(fixture, `"typescript": "`)
	version, _, _ := strings.Cut(dep, `"`)
	coreScripts := `, "scripts": { "build": "tsc -p tsconfig.json" }`
	if refs {
		coreScripts = `, "scripts": { "build": "tsc -b" }`
		writeFile(t, filepath.Join(dir, "tsconfig.json"), `{ "files": [], "references": [{ "path": "packages/app" }] }`+"\n")
	}
	options := `"strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": []`
	composite := map[bool]string{true: `, "composite": true`, false: `, "declaration": true`}[refs]
	for p, body := range map[string]string{
		"package.json":                `{ "name": "` + name + `", "version": "1.0.0", "private": true, "type": "module", "workspaces": ["packages/*"], "devDependencies": { "typescript": "` + version + `" } }`,
		".gitignore":                  "node_modules\ndist\n*.tsbuildinfo\n",
		"packages/core/package.json":  `{ "name": "@x/core", "version": "1.0.0", "type": "module", "exports": { ".": { "types": "./dist/index.d.ts", "default": "./dist/index.js" } }` + coreScripts + ` }`,
		"packages/core/tsconfig.json": `{ "compilerOptions": { ` + options + composite + `, "rootDir": "src", "outDir": "dist" }, "include": ["src"] }`,
		"packages/core/src/index.ts":  "export { Svc } from \"./svc.js\";\nexport type { Opts } from \"./svc.js\";\n",
		"packages/core/src/svc.ts":    "export interface Opts { port?: number }\nexport class Svc {\n  constructor(readonly opts: Opts = {}) {}\n  start(): number { return this.opts.port ?? 0; }\n  stop(): void {}\n}\n",
		"packages/app/package.json":   `{ "name": "app", "version": "1.0.0", "type": "module", "dependencies": { "@x/core": "1.0.0" }` + scripts + ` }`,
		"packages/app/tsconfig.json": `{ "compilerOptions": { ` + options + map[bool]string{true: `, "composite": true, "rootDir": "src", "outDir": "dist"`, false: `, "noEmit": true`}[refs] + ` }, "include": ["src"]` +
			map[bool]string{true: `, "references": [{ "path": "../core" }]`, false: ""}[refs] + ` }`,
		"packages/app/src/main.ts": "import { Svc } from \"@x/core\";\nconst s = new Svc({ port: 1 });\nexport const n: number = s.start();\nexport const said = JSON.stringify({ port: 2 });\n",
	} {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), body+"\n")
	}
	seedLock(t, seed, "ts6", dir, name, map[string]string{
		"":                     `{"name": "` + name + `", "version": "1.0.0", "workspaces": ["packages/*"], "devDependencies": {"typescript": "` + version + `"}}`,
		"node_modules/@x/core": `{"resolved": "packages/core", "link": true}`,
		"node_modules/app":     `{"resolved": "packages/app", "link": true}`,
		"packages/core":        `{"name": "@x/core", "version": "1.0.0"}`,
		"packages/app":         `{"version": "1.0.0", "dependencies": {"@x/core": "1.0.0"}}`,
	})
	return dir
}

// seedLock writes the project's lock as npm writes it: the seed's fixture's own, with these packages in it.
func seedLock(t *testing.T, seed, fixture, dir, name string, packages map[string]string) {
	t.Helper()
	var lock struct {
		Packages map[string]json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(seed, "fixtures", fixture, "package-lock.json"))), &lock); err != nil {
		t.Fatal(err)
	}
	for p, body := range packages {
		lock.Packages[p] = json.RawMessage(body)
	}
	b, err := json.MarshalIndent(map[string]any{"name": name, "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": lock.Packages}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "package-lock.json"), string(b)+"\n")
}

// A use of a sibling package through the declarations its build wrote is a use of the source's
// declaration, also when nothing type-checks the package that uses it: usages lists it, a delete is
// refused for it, and a rename edits both packages, proven against the declarations as they are
// after it, and the workspace builds.
func TestNodeTSBuiltSibling(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	for _, c := range []struct {
		name, scripts string
		refs          bool
	}{
		{"checked", `, "scripts": { "typecheck": "tsc --noEmit" }`, false},
		{"unchecked", ``, false},
		{"references", `, "scripts": { "build": "tsc -b" }`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_ = e.sub(t) // its directory is removed once jkd's late writes there are done
			dir := builtWorkspace(t, seed, c.name, c.scripts, c.refs)
			if r := e.jk(dir, "build"); r.code != 0 {
				t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
			}
			main := filepath.Join(dir, "packages", "app", "src", "main.ts")
			r := e.jk(dir, "code", "usages", "Svc.start")
			t.Logf("usages:\n%s", r.stdout)
			if r.code != 0 || !strings.Contains(r.stdout, "packages/app/src/main.ts:3") || strings.Contains(r.stdout, "packages/core/dist") {
				t.Fatalf("usages: %s\n%s", r, e.jkdLogTail())
			}
			if r := e.jk(dir, "code", "delete", "Svc.start"); r.code == 0 || !strings.Contains(r.stderr, "packages/app/src/main.ts:3") {
				t.Errorf("delete of a method the app calls: %s", r)
			}
			for _, rn := range []struct{ address, to, core, app string }{
				{"Svc.start", "begin", "  begin(): number {", "s.begin();"},
				{"Opts.port", "socket", "{ socket?: number }", "new Svc({ socket: 1 })"},
				{"Opts", "Settings", "export interface Settings {", "new Svc({ socket: 1 })"}, // the app uses only what it holds
				{"Svc", "Server", "export class Server {", "new Server("},
			} {
				r := e.jk(dir, "code", "rename", rn.address, rn.to)
				t.Logf("rename %s:\n%s%s", rn.address, r.stdout, r.stderr)
				if r.code != 0 || !strings.Contains(r.stdout, "Checked by JumpKick") || strings.Contains(r.stdout, "Edited by name only") {
					t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
				}
				if s := read(t, filepath.Join(dir, "packages", "core", "src", "svc.ts")); !strings.Contains(s, rn.core) {
					t.Errorf("svc.ts lacks %q:\n%s", rn.core, s)
				}
				if s := read(t, main); !strings.Contains(s, rn.app) || !strings.Contains(s, "JSON.stringify({ port: 2 })") {
					t.Errorf("main.ts lacks %q, or its unrelated literal changed:\n%s", rn.app, s)
				}
			}
			if r := e.jk(dir, "build"); r.code != 0 {
				t.Fatalf("build after the renames: %s", r)
			}
			// The app's own compiler, over what the last build wrote.
			tsc := filepath.Join(dir, "node_modules", "typescript", "lib", "tsc.js")
			if r := e.run(filepath.Join(dir, "packages", "app"), nil, lookIn(pathOf(e.vars), "node"), tsc, "--noEmit", "-p", "."); r.code != 0 {
				t.Errorf("tsc of the app after the renames: %s", r)
			}
			if r := e.jk(dir, "code", "delete", "Server.stop"); r.code != 0 {
				t.Errorf("delete of a method nothing calls: %s", r)
			}
			// A change by hand reaches the app's facts with the next build.
			for _, f := range []string{main, filepath.Join(dir, "packages", "core", "src", "svc.ts")} {
				writeFile(t, f, strings.ReplaceAll(read(t, f), "begin", "launch"))
			}
			if r := e.jk(dir, "build"); r.code != 0 {
				t.Fatalf("build after a change by hand: %s", r)
			}
			if r := e.jk(dir, "code", "usages", "Server.launch"); !strings.Contains(r.stdout, "packages/app/src/main.ts:3") {
				t.Errorf("usages after a change by hand: %s", r)
			}
		})
	}
}

// Where the source of a built declaration cannot be told (one file of a package whose modules
// declare the name twice), no answer calls itself complete: the use is named, and a delete is
// refused for it.
func TestNodeTSBuiltSiblingNotTold(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := builtWorkspace(t, seed, "bundled", `, "scripts": { "typecheck": "tsc --noEmit" }`, false)
	core := filepath.Join(dir, "packages", "core")
	writeFile(t, filepath.Join(core, "package.json"), `{ "name": "@x/core", "version": "1.0.0", "type": "module", "types": "dist/index.d.ts", "main": "dist/index.js", "scripts": { "build": "node build.mjs" } }`+"\n")
	writeFile(t, filepath.Join(core, "src", "old.ts"), "export class Svc {\n  start(): number { return 1; }\n}\n")
	writeFile(t, filepath.Join(core, "src", "index.ts"), "export { Svc } from \"./svc.js\";\nexport { Svc as Old } from \"./old.js\";\n")
	writeFile(t, filepath.Join(core, "build.mjs"), `import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/index.js", "export class Svc { start() { return 1; } }\n");
fs.writeFileSync("dist/index.d.ts", "declare class Svc$1 {\n  constructor(o?: { port?: number });\n  start(): number;\n}\nexport { Svc$1 as Svc };\n");
`)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	r := e.jk(dir, "code", "usages", "src/svc.Svc.start")
	t.Logf("usages:\n%s", r.stdout)
	if r.code != 0 || !containsInOrder(r.stdout, "Not complete: ", "through a declaration of the name that a build wrote", "packages/app/src/main.ts:3", "No use found") || strings.Contains(r.stdout, "Nothing uses it") {
		t.Errorf("usages: %s\n%s", r, e.jkdLogTail())
	}
	if r := e.jk(dir, "code", "delete", "src/svc.Svc.start"); r.code == 0 || !strings.Contains(r.stderr, "packages/app/src/main.ts:3") {
		t.Errorf("delete: %s", r)
	}
	r = e.jk(dir, "code", "rename", "src/svc.Svc.start", "begin")
	t.Logf("rename:\n%s%s", r.stdout, r.stderr)
	if out := r.stdout + r.stderr; !strings.Contains(out, "packages/app/src/main.ts:3") || strings.Contains(out, "Nothing is left") {
		t.Errorf("rename does not name the app's use: %s", r)
	}
}

// Declarations that no script jk runs writes (the workspace built them by hand) are stale once a
// rename edits their source, so a rename that reaches another package through them cannot be proven:
// it is refused, with every file as it was, and says so.
func TestNodeTSBuiltByHand(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := builtWorkspace(t, seed, "byhand", "", true)
	pj := filepath.Join(dir, "packages", "core", "package.json")
	writeFile(t, pj, strings.Replace(read(t, pj), `, "scripts": { "build": "tsc -b" }`, "", 1))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	tsc := filepath.Join(dir, "node_modules", "typescript", "lib", "tsc.js")
	if r := e.run(dir, nil, lookIn(pathOf(e.vars), "node"), tsc, "-b"); r.code != 0 {
		t.Fatalf("tsc -b: %s", r)
	}
	r := e.jk(dir, "code", "usages", "Svc.start")
	t.Logf("usages:\n%s", r.stdout)
	if !strings.Contains(r.stdout, "packages/app/src/main.ts:3") || !strings.Contains(r.stdout, "all verified") {
		t.Errorf("usages: %s", r)
	}
	main := filepath.Join(dir, "packages", "app", "src", "main.ts")
	before := read(t, main)
	r = e.jk(dir, "code", "rename", "Svc.start", "begin")
	t.Logf("rename:\n%s%s", r.stdout, r.stderr)
	if r.code == 0 || !strings.Contains(r.stderr, "Nothing was kept") || read(t, main) != before {
		t.Errorf("rename: %s", r)
	}
}
