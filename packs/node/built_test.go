package nodepack

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// builtCore is the source of a workspace package other members read through what its build wrote.
var builtCore = map[string]string{
	"packages/core/src/index.ts":     "export { Svc } from \"./svc.js\";\nexport { size } from \"./util/size.js\";\nexport type { Opts } from \"./util/size.js\";\nexport { box } from \"./box.js\";\n",
	"packages/core/src/svc.ts":       "export class Svc {\n  constructor(readonly port: number) {}\n  start(): void {}\n}\n",
	"packages/core/src/util/size.ts": "export interface Opts { wide?: boolean }\nexport function size(o: Opts): number { return o.wide ? 2 : 1; }\n",
	"packages/core/src/box.ts":       "export const box = { open(): void {}, deep: { lid: 1 } };\n",
}

// The declaration files tsc writes of builtCore, and a bundler's one file of them.
var (
	builtDecls = map[string]string{
		"index.d.ts":     "export { Svc } from \"./svc.js\";\nexport { size } from \"./util/size.js\";\nexport type { Opts } from \"./util/size.js\";\nexport { box } from \"./box.js\";\n",
		"svc.d.ts":       "export declare class Svc {\n    readonly port: number;\n    constructor(port: number);\n    start(): void;\n}\n",
		"util/size.d.ts": "export interface Opts {\n    wide?: boolean;\n}\nexport declare function size(o: Opts): number;\n",
		"box.d.ts":       "export declare const box: {\n    open(): void;\n    deep: {\n        lid: number;\n    };\n};\n",
	}
	builtBundle = "interface Opts {\n    wide?: boolean;\n}\ndeclare function size(o: Opts): number;\n\ndeclare class Svc$1 {\n    readonly port: number;\n    constructor(port: number);\n    start(): void;\n}\n\n" +
		"declare const box: {\n    open(): void;\n    deep: {\n        lid: number;\n    };\n};\n\nexport { type Opts, Svc$1 as Svc, box, size };\n"
)

const builtApp = `import { Svc, box, size } from "@x/core";
import type { Opts } from "@x/core";
const s = new Svc(1);
s.start();
export const o: Opts = { wide: true };
export const n: number = size({ wide: false }) + s.port + box.deep.lid;
box.open();
`

// builtUses are what builtApp's uses are of: the source's declarations.
var builtUses = map[string]string{
	"src/svc`/Svc#start().":     "call@4:3",
	"src/svc`/Svc#port.":        "read@6:52",
	"src/util/size`/Opts#wide.": "write@5:26 write@6:33",
	"src/util/size`/size().":    "call@6:26 import@1:20",
	"src/box`/box.open().":      "call@7:5",
	"src/box`/box.deep.lid.":    "read@6:68",
}

// under is files, each path put under dir.
func under(dir string, files map[string]string) map[string]string {
	out := map[string]string{}
	for p, body := range files {
		out[dir+"/"+p] = body
	}
	return out
}

func joined(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for p, body := range m {
			out[p] = body
		}
	}
	return out
}

// builtProject is a project whose node_modules links the workspace package packages/core.
func builtProject(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	write(t, dir, joined(map[string]string{
		"package.json":  `{"name": "app", "version": "1.0.0", "type": "module"}`,
		"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"noEmit":true},"include":["src"]}`,
		"src/app.ts":    builtApp,
	}, builtCore, files))
	link := filepath.Join(dir, "node_modules", "@x", "core")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "packages", "core"), link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
}

// A use of another workspace package through the declarations its build wrote is a use of the
// source's declaration, whatever names them (types, exports, typesVersions) and wherever the build
// put them: found by the declaration map, by the package's configuration, by the path, or by the one
// module of a bundle that declares the name. One whose source cannot be told keeps the built
// declaration's name; each is marked as read through a built declaration.
func TestTSHostFactsBuiltDeclarations(t *testing.T) {
	pj := func(more string) string {
		return `{"name": "@x/core", "version": "1.0.0", "type": "module", ` + more + `}`
	}
	const types = `"main": "dist/index.js", "types": "dist/index.d.ts"`
	mapOf := func(src string) string {
		return `{"version":3,"file":"x.d.ts","sourceRoot":"","sources":["` + src + `"],"names":[],"mappings":"AAAA"}`
	}
	withMap := func(name, body string) string { return body + "//# sourceMappingURL=" + name + ".d.ts.map" }
	twoOfAName := map[string]string{"packages/core/src/other.ts": "export class Svc {}\n", "packages/core/src/index.ts": builtCore["packages/core/src/index.ts"] + "export { Svc as Svc2 } from \"./other.js\";\n"}
	for _, c := range []struct {
		name  string
		since [2]int // the first TypeScript that reads the package so
		files map[string]string
		lost  string // a symbol whose uses keep the built declaration's id, under packages/core/
	}{
		{"by outDir and rootDir", [2]int{}, joined(under("packages/core/dist", builtDecls), map[string]string{
			"packages/core/package.json": pj(types),
			"packages/core/tsconfig.json": `{ // what is emitted
  "compilerOptions": {"outDir": "./dist", "rootDir": "src", "declaration": true,}, "include": ["src"] }`}), ""},
		{"by declarationDir, of a configuration that another extends, with no rootDir", [2]int{}, joined(under("packages/core/types", builtDecls), map[string]string{
			"packages/core/package.json":        pj(`"types": "types/index.d.ts"`),
			"packages/core/tsconfig.base.json":  `{"compilerOptions": {"declarationDir": "types", "outDir": "js"}}`,
			"packages/core/tsconfig.build.json": `{"extends": "./tsconfig.base", "include": ["src/**/*.ts"]}`}), ""},
		{"by a link that the compiler keeps", [2]int{}, joined(under("packages/core/dist", builtDecls), map[string]string{
			"tsconfig.json":               `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"noEmit":true,"preserveSymlinks":true},"include":["src"]}`,
			"packages/core/package.json":  pj(types),
			"packages/core/tsconfig.json": `{"compilerOptions": {"outDir": "dist", "rootDir": "src"}, "include": ["src"]}`}), ""},
		{"by a configuration that one references", [2]int{}, joined(under("packages/core/gen/ts", builtDecls), map[string]string{
			"packages/core/package.json":  pj(`"types": "gen/ts/index.d.ts"`),
			"packages/core/tsconfig.json": `{"files": [], "references": [{"path": "./cfg/lib.json"}]}`,
			"packages/core/cfg/lib.json":  `{"compilerOptions": {"composite": true, "rootDir": "../src", "outDir": "../gen/ts"}, "include": ["../src"]}`}), ""},
		{"by the declaration map, whatever its positions", [2]int{}, map[string]string{
			"packages/core/package.json":           pj(`"types": "gen/index.d.ts"`),
			"packages/core/gen/index.d.ts":         builtDecls["index.d.ts"],
			"packages/core/gen/svc.d.ts":           withMap("svc", builtDecls["svc.d.ts"]),
			"packages/core/gen/svc.d.ts.map":       mapOf("../src/svc.ts"),
			"packages/core/gen/util/size.d.ts":     withMap("size", builtDecls["util/size.d.ts"]),
			"packages/core/gen/util/size.d.ts.map": mapOf("../../src/util/size.ts"),
			"packages/core/gen/box.d.ts":           withMap("box", builtDecls["box.d.ts"]),
			"packages/core/gen/box.d.ts.map":       mapOf("../src/box.ts")}, ""},
		{"by exports, and the path where no configuration tells", [2]int{4, 7}, joined(under("packages/core/dist/esm", builtDecls), map[string]string{
			"packages/core/package.json": pj(`"exports": {".": {"import": {"types": "./dist/esm/index.d.ts", "default": "./dist/esm/index.js"}}}`)}), ""},
		{"by typesVersions", [2]int{}, joined(under("packages/core/dist/ts", builtDecls), map[string]string{
			"packages/core/package.json": pj(`"main": "dist/index.js", "typesVersions": {"*": {"*": ["./dist/ts/index.d.ts"]}}`)}), ""},
		{"by the one module of a bundle that declares the name", [2]int{4, 7}, map[string]string{
			"packages/core/package.json":    pj(types),
			"packages/core/tsconfig.json":   `{"compilerOptions": {"noEmit": true}, "include": ["src"]}`,
			"packages/core/test/svc.ts":     "class Svc {}\n", // no entry reaches it
			"packages/core/dist/index.d.ts": builtBundle}, ""},
		{"by the source a bundle's map gives, of two modules that declare the name", [2]int{4, 7}, joined(twoOfAName, map[string]string{
			"packages/core/package.json":        pj(types),
			"packages/core/dist/index.d.ts":     withMap("index", builtBundle),
			"packages/core/dist/index.d.ts.map": `{"version":3,"sources":["../src/util/size.ts","../src/svc.ts","../src/box.ts"],"mappings":"AAAA;;;AACA;;ACDA;;;;;ACAA"}`}), ""},
		{"not told: a bundle of two modules that declare the name", [2]int{4, 7}, joined(twoOfAName, map[string]string{
			"packages/core/package.json":    pj(types),
			"packages/core/dist/index.d.ts": builtBundle}), "Svc"},
		{"not told: the source is not there", [2]int{}, joined(under("packages/core/dist", builtDecls), map[string]string{
			"packages/core/package.json": pj(types),
			"packages/core/src/svc.ts":   "export class Server {\n  start(): void {}\n}\n"}), "Svc"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			forEachCompiler(t, func(t *testing.T, dir, _ string) {
				if major, minor := compilerOf(t, dir); major < c.since[0] || major == c.since[0] && minor < c.since[1] {
					t.Skip("this TypeScript does not read a package so")
				}
				builtProject(t, dir, c.files)
				h := startTSHost(t, 512)
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				res, err := h.extract(ctx, dir, "src/app.ts")
				if err != nil {
					t.Fatal(err)
				}
				f := decodeFacts(t, res)["src/app.ts"]
				if f == nil || len(res.Diagnostics) > 0 {
					t.Fatalf("no facts, or not whole: %+v", res.Diagnostics)
				}
				for sym, want := range builtUses {
					if c.lost != "" && strings.Contains(sym, "`/"+c.lost) {
						if got := refsTo(f, "ts . . . `packages/core/"+sym); len(got) > 0 {
							t.Errorf("%s: %q, though its source is not told", sym, got)
						}
						continue
					}
					if got := strings.Join(refsTo(f, "ts . . . `packages/core/"+sym), " "); got != want {
						t.Errorf("%s: %q, want %q", sym, got, want)
					}
				}
				for _, r := range f.Refs {
					if strings.Contains(r.To, "packages/core/") && !strings.HasSuffix(r.To, "`/") && r.Context != "built" {
						t.Errorf("%s at %v is not marked as read through a built declaration", r.To, r.Span)
					}
					if c.lost == "" && !strings.Contains(r.To, "`packages/core/src/") && strings.Contains(r.To, "packages/core/") && !strings.HasSuffix(r.To, "`/") {
						t.Errorf("a use of %s, which no source declares", r.To)
					}
				}
				if !slices.ContainsFunc(res.Beside, func(p string) bool {
					return strings.HasPrefix(p, "packages/core/") && strings.HasSuffix(p, "index.d.ts")
				}) {
					t.Errorf("the built declarations are not among the files read: %q", res.Beside)
				}
			})
		})
	}
}

// A package that names its sources, read by a link the compiler keeps, is read as the source it is.
func TestTSHostFactsLinkedSources(t *testing.T) {
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		builtProject(t, dir, map[string]string{
			"tsconfig.json":              `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"noEmit":true,"preserveSymlinks":true},"include":["src"]}`,
			"packages/core/package.json": `{"name": "@x/core", "version": "1.0.0", "type": "module", "types": "src/index.ts"}`})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "src/app.ts")
		if err != nil {
			t.Fatal(err)
		}
		f := decodeFacts(t, res)["src/app.ts"]
		for sym, want := range builtUses {
			if got := strings.Join(refsTo(f, "ts . . . `packages/core/"+sym), " "); got != want {
				t.Errorf("%s: %q, want %q", sym, got, want)
			}
		}
	})
}

// A sibling that is not built yet is said (its declarations are awaited), and a later pass, when they
// are there, or once they changed, names their sources, on the same program.
func TestTSHostFactsAwaitABuild(t *testing.T) { forEachCompiler(t, testTSHostFactsAwaitABuild) }

// The same in a project opened through a link: the compiler names the sibling by its real path.
func TestTSHostFactsThroughALink(t *testing.T) {
	forEachCompiler(t, func(t *testing.T, dir, version string) {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		testTSHostFactsAwaitABuild(t, link, version)
	})
}

func testTSHostFactsAwaitABuild(t *testing.T, dir, _ string) {
	builtProject(t, dir, map[string]string{"packages/core/package.json": `{"name": "@x/core", "type": "module", "main": "dist/index.js", "types": "dist/index.d.ts"}`})
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pass := func() (string, []string) {
		t.Helper()
		res, err := h.extract(ctx, dir, "src/app.ts")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(refsTo(decodeFacts(t, res)["src/app.ts"], "ts . . . `packages/core/src/svc`/Svc#start()."), " "), res.Beside
	}
	if got, beside := pass(); got != "" || !slices.Equal(beside, []string{"packages/core/dist/index.d.ts"}) {
		t.Errorf("before the build: %q, beside %q", got, beside)
	}
	write(t, dir, under("packages/core/dist", builtDecls))
	if got, beside := pass(); got != "call@4:3" || !slices.Contains(beside, "packages/core/dist/svc.d.ts") {
		t.Errorf("after the build: %q, beside %q", got, beside)
	}
	write(t, dir, map[string]string{"packages/core/src/svc.ts": "export class Server {}\n", "packages/core/src/svc2.ts": "export class Svc {\n  start(): void {}\n}\n",
		"packages/core/src/index.ts": strings.Replace(builtCore["packages/core/src/index.ts"], "./svc.js", "./svc2.js", 1)})
	if got, _ := pass(); got != "" {
		t.Errorf("the source moved, and the use still names the old one: %q", got)
	}
}
