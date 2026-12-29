package nodepack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// moveFixture is a TypeScript package whose file src/util/dates.ts is named every way a specifier
// can: relative with and without its extension, a type-only import, a dynamic import, a tsconfig
// paths alias, a barrel's re-exports (export * and a renamed export), a JavaScript require, and a
// triple-slash reference; and the moved file's own relative import. A module importing the barrel
// names nothing that moves. Under importHelpers every module holds an import of tslib the compiler
// made, which has no place in the text.
var moveFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"ESNext","moduleResolution":"Bundler","types":[],"allowJs":true,"noEmit":true,"importHelpers":true,` +
		`"paths":{"@util/*":["./src/util/*"]}},"include":["src"]}`,
	"src/util/dates.ts": `import { pad } from "./pad";
export function day(d: Date): string {
  return pad(d.getDate());
}
export type Day = string;
`,
	"src/util/pad.ts":   "export function pad(n: number): string {\n  return n < 10 ? \"0\" + n : String(n);\n}\n",
	"src/util/index.ts": "export * from \"./dates\";\nexport { day as today } from \"./dates.js\";\n",
	"src/a.ts":          "import { day } from \"./util/dates\";\nexport const a: string = day(new Date());\n",
	"src/b.ts": `import type { Day } from "./util/dates.js";
export async function lazy(): Promise<Day> {
  return (await import("./util/dates")).day(new Date());
}
`,
	"src/c.ts": "import { day } from \"@util/dates\";\nexport const c: string = day(new Date());\n",
	"src/d.js": "const { day } = require(\"./util/dates\");\nmodule.exports = { d: day };\n",
	"src/e.ts": "import { today } from \"./util\";\nexport const e: string = today(new Date());\n",
	"src/f.ts": "/// <reference path=\"./util/dates.ts\" />\nexport const f = 1;\n",
}

// linked is dir reached through a symbolic link, as macOS reaches its temporary directory
// (/var -> /private/var): the compiler resolves a module to its real path, and the host must
// still name it by its path under the root it was given. Where no link can be made (Windows
// without the privilege) it is dir.
func linked(t *testing.T, dir string) string {
	t.Helper()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Logf("no symbolic link (%v): the project is reached by its real path", err)
		return dir
	}
	return link
}

// moveEdits asks the host what moving each from to its to edits in the project at dir.
func (h *tsHost) moveEdits(ctx context.Context, dir string, moves ...protocol.PathMove) (protocol.ExtractResult, error) {
	h.n++
	var files []string
	for _, m := range moves {
		files = append(files, m.From)
	}
	var res protocol.ExtractResult
	err := h.conn.Call(ctx, "worker/extract", protocol.WorkerExtractParams{Exec: fmt.Sprint("m", h.n), Cwd: dir,
		ExtractParams: protocol.ExtractParams{Root: dir, Member: ".", Tier: "exact", Files: files, Moves: moves}}, &res)
	return res, err
}

// prove asks the host whether the change, written, holds.
func (h *tsHost) prove(ctx context.Context, dir string, ch protocol.Change) protocol.Proof {
	h.t.Helper()
	h.n++
	var files []string
	for _, e := range ch.Edits {
		files = append(files, e.Path)
	}
	for _, m := range ch.Moves {
		files = append(files, m.From, m.To)
	}
	var res protocol.ExtractResult
	if err := h.conn.Call(ctx, "worker/extract", protocol.WorkerExtractParams{Exec: fmt.Sprint("p", h.n), Cwd: dir,
		ExtractParams: protocol.ExtractParams{Root: dir, Member: ".", Tier: "exact", Files: files, Prove: &ch}}, &res); err != nil {
		h.t.Fatal(err)
	}
	if res.Proof == nil {
		h.t.Fatalf("no proof: %+v", res)
	}
	return *res.Proof
}

// editLines are a move's edits as "path: old -> new", sorted.
func editLines(es []protocol.SpanEdit) []string {
	var out []string
	for _, e := range es {
		out = append(out, fmt.Sprintf("%s: %s -> %s", e.Path, e.Old, e.New))
	}
	slices.Sort(out)
	return out
}

// applyMove writes edits into the files under dir, then moves each from to its to: what jkd does
// with the answer.
func applyMove(t *testing.T, dir string, edits []protocol.SpanEdit, moves ...protocol.PathMove) {
	t.Helper()
	by := map[string][]protocol.SpanEdit{}
	for _, e := range edits {
		if !filepath.IsLocal(filepath.FromSlash(e.Path)) || strings.Contains(e.Path, "\\") {
			t.Fatalf("an edit addressed outside the project, or not by its slashed workspace path: %q", e.Path)
		}
		by[e.Path] = append(by[e.Path], e)
	}
	for p, es := range by {
		fn := filepath.Join(dir, filepath.FromSlash(p))
		b, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		// Right to left, so earlier offsets hold.
		slices.SortFunc(es, func(a, b protocol.SpanEdit) int {
			if a.Line != b.Line {
				return b.Line - a.Line
			}
			return b.Col - a.Col
		})
		lines := strings.SplitAfter(string(b), "\n")
		off := func(line, col int) int {
			n := 0
			for _, l := range lines[:line-1] {
				n += len(l)
			}
			return n + col - 1
		}
		s := string(b)
		for _, e := range es {
			from, to := off(e.Line, e.Col), off(e.EndLine, e.EndCol)
			if s[from:to] != e.Old {
				t.Fatalf("%s:%d:%d reads %q, the edit says %q", p, e.Line, e.Col, s[from:to], e.Old)
			}
			s = s[:from] + e.New + s[to:]
		}
		if err := os.WriteFile(fn, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range moves {
		to := filepath.Join(dir, filepath.FromSlash(m.To))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, filepath.FromSlash(m.From)), to); err != nil {
			t.Fatal(err)
		}
	}
}

// The language service's edits for a move into a new directory: every specifier naming the file,
// as each importer wrote it (an alias stays an alias), the moved file's own, and nothing in a
// module that names only the barrel; the project type-checks after them. A directory moves the
// same way. Each edit is addressed by the path the project spells, also where the compiler
// compares names without case.
func TestTSHostMoveEdits(t *testing.T) {
	t.Parallel()
	for _, fold := range []bool{false, true} {
		t.Run(fmt.Sprint("fold case ", fold), func(t *testing.T) { moveEditsOf(t, fold) })
	}
}

func moveEditsOf(t *testing.T, fold bool) {
	dir := linked(t, tsProject(t, 1, false))
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, moveFixture)
	var env []string
	if fold {
		env = append(env, caseFolding(t))
	}
	h := startTSHost(t, 512, env...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if res, evs, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || res.Status != "succeeded" {
		t.Fatalf("check before: %v %+v %+v", err, res, diagnosticsOf(evs))
	}
	mv := protocol.PathMove{From: "src/util/dates.ts", To: "src/util/time/dates.ts"}
	res, err := h.moveEdits(ctx, dir, mv)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`src/a.ts: ./util/dates -> ./util/time/dates`,
		`src/b.ts: ./util/dates -> ./util/time/dates`,
		`src/b.ts: ./util/dates.js -> ./util/time/dates.js`,
		`src/c.ts: @util/dates -> @util/time/dates`,
		`src/d.js: ./util/dates -> ./util/time/dates`,
		`src/f.ts: ./util/dates.ts -> ./util/time/dates.ts`,
		`src/util/dates.ts: ./pad -> ../pad`,
		`src/util/index.ts: ./dates -> ./time/dates`,
		`src/util/index.ts: ./dates.js -> ./time/dates.js`,
	}
	if got := editLines(res.Edits); !slices.Equal(got, want) {
		t.Fatalf("edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(want, "\n"), res.Diagnostics)
	}
	applyMove(t, dir, res.Edits, mv)
	ch := protocol.Change{Edits: res.Edits, Moves: []protocol.PathMove{mv}}
	if pr := h.prove(ctx, dir, ch); pr.Verdict != protocol.ProofProven || !strings.Contains(pr.Said, "every import (9) resolves as before, and the project type-checks: the TypeScript host checked again the 8 files the change can reach") {
		t.Fatalf("proof: %+v", pr)
	}
	// The host's program is the tree after the change now: a second proof of it cannot tell.
	if pr := h.prove(ctx, dir, ch); pr.Verdict != protocol.ProofUnknown || !strings.Contains(pr.Why, "the program is not the tree before the change") {
		t.Fatalf("a proof from the tree after: %+v", pr)
	}
	if res, evs, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || res.Status != "succeeded" {
		t.Fatalf("check after the move: %v %+v %+v", err, res, diagnosticsOf(evs))
	}

	// The directory the file is in now, moved: the specifiers into it change, the ones inside it
	// between its own files do not, and the alias's directory follows (the language service
	// writes the aliased import relative, the alias's old mapping no longer holding it).
	dm := protocol.PathMove{From: "src/util", To: "src/lib"}
	res, err = h.moveEdits(ctx, dir, dm)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{
		`src/a.ts: ./util/time/dates -> ./lib/time/dates`,
		`src/b.ts: ./util/time/dates -> ./lib/time/dates`,
		`src/b.ts: ./util/time/dates.js -> ./lib/time/dates.js`,
		`src/c.ts: @util/time/dates -> ./lib/time/dates`,
		`src/d.js: ./util/time/dates -> ./lib/time/dates`,
		`src/e.ts: ./util -> ./lib`,
		`src/f.ts: ./util/time/dates.ts -> ./lib/time/dates.ts`,
		`tsconfig.json: ./src/util/* -> ./src/lib/*`,
	}
	if got := editLines(res.Edits); !slices.Equal(got, want) {
		t.Fatalf("directory edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(want, "\n"), res.Diagnostics)
	}
	applyMove(t, dir, res.Edits, dm)
	if pr := h.prove(ctx, dir, protocol.Change{Edits: res.Edits, Moves: []protocol.PathMove{dm}}); pr.Verdict != protocol.ProofProven {
		t.Fatalf("directory proof: %+v", pr)
	}
	if res, evs, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || res.Status != "succeeded" {
		t.Fatalf("check after the directory move: %v %+v %+v", err, res, diagnosticsOf(evs))
	}
}

// A package's entries go with the file they name or that the compiler writes from it, by whichever
// tsconfig of the package says so; one that names it by a pattern, or that another tool builds, is said.
func TestTSHostMoveEditsEntries(t *testing.T) {
	t.Parallel()
	const built = `{"compilerOptions":{"target":"ES2020","module":"commonjs","strict":true,"types":[],"declaration":true,"rootDir":"src","outDir":"dist"},"include":["src"]}`
	const checked = `{"compilerOptions":{"target":"ES2020","module":"commonjs","strict":true,"types":[],"noEmit":true},"include":["src"]}`
	for _, c := range []struct {
		name, manifest string
		configs        map[string]string
		move           protocol.PathMove
		edits          []string
		notes          []string // each a part of one
	}{
		{"what tsc writes", `{
  "main": "dist/index.js",
  "types": "./dist/index.d.ts",
  "exports": { ".": { "types": "./dist/index.d.ts", "default": "./dist/index.js" }, "./other": "./dist/other.js" },
  "bin": { "core": "./dist/index.js" },
  "files": ["dist"]
}`, map[string]string{"tsconfig.json": built}, protocol.PathMove{From: "src/index.ts", To: "src/lib.ts"},
			[]string{"package.json: ./dist/index.d.ts -> ./dist/lib.d.ts", "package.json: ./dist/index.d.ts -> ./dist/lib.d.ts", "package.json: ./dist/index.js -> ./dist/lib.js",
				"package.json: ./dist/index.js -> ./dist/lib.js", "package.json: dist/index.js -> dist/lib.js", "src/other.ts: ./index -> ./lib"}, nil},
		{"by the configuration of the build", `{"main":"./dist/index"}`, map[string]string{"tsconfig.json": checked, "tsconfig.build.json": built},
			protocol.PathMove{From: "src/index.ts", To: "src/lib.ts"}, []string{"package.json: ./dist/index -> ./dist/lib", "src/other.ts: ./index -> ./lib"}, nil},
		{"the source itself", `{"main":"src/index.ts","imports":{"#it":"./src/index.ts"},"files":["src/index.ts"]}`, map[string]string{"tsconfig.json": checked},
			protocol.PathMove{From: "src/index.ts", To: "src/api/lib.ts"}, []string{"package.json: ./src/index.ts -> ./src/api/lib.ts", "package.json: src/index.ts -> src/api/lib.ts", "package.json: src/index.ts -> src/api/lib.ts",
				"src/other.ts: ./index -> ./api/lib"}, nil},
		{"what a bundler builds, and a pattern", "{\n  \"main\": \"./dist/index.cjs\",\n  \"exports\": { \"./*\": \"./src/*.ts\" }\n}", map[string]string{"tsconfig.json": checked},
			protocol.PathMove{From: "src/index.ts", To: "src/lib.ts"}, []string{"src/other.ts: ./index -> ./lib"},
			[]string{`package.json:2 (main: "./dist/index.cjs") may be what a build makes of src/index.ts`, `package.json:3 (exports: "./src/*.ts") takes src/index.ts by a pattern`}},
		{"a file no entry names", `{"main":"./dist/index.js","files":["dist/*"]}`, map[string]string{"tsconfig.json": built},
			protocol.PathMove{From: "src/other.ts", To: "src/more.ts"}, nil, nil},
		{"a directory", `{"main":"./dist/index.js","exports":{"./deep":"./dist/deep/a.js"}}`, map[string]string{"tsconfig.json": built},
			protocol.PathMove{From: "src/deep", To: "src/far"}, []string{"package.json: ./dist/deep/a.js -> ./dist/far/a.js"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := tsProject(t, 1, false)
			if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
				t.Fatal(err)
			}
			write(t, dir, map[string]string{"package.json": c.manifest, "src/index.ts": "export const a = 1;\n", "src/other.ts": "import { a } from \"./index\";\nexport const b = a;\n", "src/deep/a.ts": "export const d = 1;\n"})
			write(t, dir, c.configs)
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if res, evs, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || res.Status != "succeeded" {
				t.Fatalf("check before: %v %+v %+v", err, res, diagnosticsOf(evs))
			}
			res, err := h.moveEdits(ctx, dir, c.move)
			if err != nil {
				t.Fatal(err)
			}
			if got := editLines(res.Edits); !slices.Equal(got, c.edits) {
				t.Errorf("edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(c.edits, "\n"), res.Diagnostics)
			}
			if len(res.Notes) != len(c.notes) {
				t.Errorf("notes %q, want %q", res.Notes, c.notes)
			}
			for i, n := range c.notes {
				if i < len(res.Notes) && !strings.Contains(res.Notes[i], n) {
					t.Errorf("note %q, want %q", res.Notes[i], n)
				}
			}
			applyMove(t, dir, res.Edits, c.move)
			if pr := h.prove(ctx, dir, protocol.Change{Edits: res.Edits, Moves: []protocol.PathMove{c.move}}); pr.Verdict != protocol.ProofProven {
				t.Errorf("proof: %+v", pr)
			}
		})
	}
}

// What a file names by its own place goes with a move, its own and the others': a URL, a mocked
// module; and what takes files by a pattern, or asks where the file is, is said.
func TestTSHostMoveEditsPlaces(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"src/globals.d.ts": "interface ImportMeta { url: string; glob(p: string | string[]): object }\ndeclare class URL { constructor(a: string, b: string); }\ndeclare const vi: { mock(p: string, f: () => object): void };\n",
		"src/work.ts":      "export {};\n",
		"src/jobs/a.ts":    "export const a = 1;\n",
		"src/host.ts": `export const w = new URL("./work.ts?worker", import.meta.url);
export const all = import.meta.glob("./jobs/*.ts");
export const made = new URL("./made.json", import.meta.url);
export const me = import.meta.url;
`,
		"src/other.ts": `export const w = new URL("work.ts", import.meta.url); // new URL("./work.ts", import.meta.url)
export const top = import.meta.glob(["./*.ts", "!./host.ts"]);
`,
		"src/run.ts": `export const j = new URL("./lib/job.js", import.meta.url);
export const m = [new URL("./lib/esm.mjs#x", import.meta.url), new URL("./lib/common.cjs", import.meta.url), new URL("./lib/view.jsx", import.meta.url), new URL("./lib/page.js", import.meta.url)];
export const both = new URL("./lib/real.js", import.meta.url);
export const dir = new URL("./lib/", import.meta.url);
export const made = new URL("./lib/made.js", import.meta.url);
`,
		"src/lib/job.ts": "export {};\n", "src/lib/esm.mts": "export {};\n", "src/lib/common.cts": "export {};\n", "src/lib/view.tsx": "export {};\n", "src/lib/page.tsx": "export {};\n",
		"src/lib/real.js": "export {};\n", "src/lib/real.ts": "export {};\n",
		"src/host.spec.ts": "vi.mock(\"./host\", () => ({}));\nexport {};\n",
	}
	for _, c := range []struct {
		name         string
		move         protocol.PathMove
		edits, notes []string
	}{
		{"the file that names", protocol.PathMove{From: "src/host.ts", To: "src/deep/host.ts"},
			[]string{"src/deep/host.ts: ./work.ts?worker -> ../work.ts?worker", "src/host.spec.ts: ./host -> ./deep/host"},
			[]string{`src/deep/host.ts:3  new URL("./made.json", import.meta.url) names no file there is`, `src/deep/host.ts:2  import.meta.glob("./jobs/*.ts") takes files from the file's own directory`, `src/deep/host.ts:4  import.meta.url is the file's own place`}},
		{"the file named", protocol.PathMove{From: "src/work.ts", To: "src/deep/work.ts"},
			[]string{"src/host.ts: ./work.ts?worker -> ./deep/work.ts?worker", "src/other.ts: work.ts -> deep/work.ts"},
			[]string{`src/other.ts:2  import.meta.glob(["./*.ts", "!./host.ts"]) took it before, and does not take src/deep/work.ts`}},
		{"the directory a pattern takes", protocol.PathMove{From: "src/jobs", To: "src/tasks"}, nil,
			[]string{`src/host.ts:2  import.meta.glob("./jobs/*.ts") took it before, and does not take src/tasks/a.ts`}},
		{"a source named by what it compiles to", protocol.PathMove{From: "src/lib/job.ts", To: "src/deep/work.ts"}, []string{"src/run.ts: ./lib/job.js -> ./deep/work.js"}, nil},
		{"an ES module so named", protocol.PathMove{From: "src/lib/esm.mts", To: "src/esm.mts"}, []string{"src/run.ts: ./lib/esm.mjs#x -> ./esm.mjs#x"}, nil},
		{"a CommonJS module so named", protocol.PathMove{From: "src/lib/common.cts", To: "src/common.cts"}, []string{"src/run.ts: ./lib/common.cjs -> ./common.cjs"}, nil},
		{"JSX so named", protocol.PathMove{From: "src/lib/view.tsx", To: "src/view.tsx"}, []string{"src/run.ts: ./lib/view.jsx -> ./view.jsx"}, nil},
		{"JSX named by .js", protocol.PathMove{From: "src/lib/page.tsx", To: "src/page.tsx"}, []string{"src/run.ts: ./lib/page.js -> ./page.js"}, nil},
		{"the source beside the file named", protocol.PathMove{From: "src/lib/real.ts", To: "src/deep/real.ts"}, nil, nil},
		{"the file that names sources", protocol.PathMove{From: "src/run.ts", To: "src/deep/run.ts"},
			[]string{"src/deep/run.ts: ./lib/ -> ../lib/", "src/deep/run.ts: ./lib/common.cjs -> ../lib/common.cjs", "src/deep/run.ts: ./lib/esm.mjs#x -> ../lib/esm.mjs#x", "src/deep/run.ts: ./lib/job.js -> ../lib/job.js",
				"src/deep/run.ts: ./lib/page.js -> ../lib/page.js", "src/deep/run.ts: ./lib/real.js -> ../lib/real.js", "src/deep/run.ts: ./lib/view.jsx -> ../lib/view.jsx"},
			[]string{`src/other.ts:2  import.meta.glob(["./*.ts", "!./host.ts"]) took it before`, `src/deep/run.ts:5  new URL("./lib/made.js", import.meta.url) names no file there is, and is read from the file's new directory now`}},
		{"the directory of sources", protocol.PathMove{From: "src/lib", To: "src/far"},
			[]string{"src/run.ts: ./lib/ -> ./far/", "src/run.ts: ./lib/common.cjs -> ./far/common.cjs", "src/run.ts: ./lib/esm.mjs#x -> ./far/esm.mjs#x", "src/run.ts: ./lib/job.js -> ./far/job.js",
				"src/run.ts: ./lib/page.js -> ./far/page.js", "src/run.ts: ./lib/real.js -> ./far/real.js", "src/run.ts: ./lib/view.jsx -> ./far/view.jsx"},
			[]string{`src/run.ts:5  new URL("./lib/made.js", import.meta.url) names no file there is, and its directory is another now`}},
		{"a name in its place", protocol.PathMove{From: "src/jobs/a.ts", To: "src/jobs/b.ts"}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := tsProject(t, 1, false)
			if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
				t.Fatal(err)
			}
			write(t, dir, files)
			write(t, dir, map[string]string{"tsconfig.json": `{"compilerOptions":{"target":"ES2022","module":"es2022","moduleResolution":"bundler","strict":true,"types":[],"noEmit":true},"include":["src"]}`})
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := h.moveEdits(ctx, dir, c.move)
			if err != nil {
				t.Fatal(err)
			}
			for i := range res.Edits { // the moved file's own, by where it is after
				if res.Edits[i].Path == c.move.From {
					res.Edits[i].Path = c.move.To
				}
			}
			if got := editLines(res.Edits); !slices.Equal(got, c.edits) {
				t.Errorf("edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(c.edits, "\n"), res.Diagnostics)
			}
			if !slices.EqualFunc(res.Notes, c.notes, strings.HasPrefix) {
				t.Errorf("notes:\n%s\nwant:\n%s", strings.Join(res.Notes, "\n"), strings.Join(c.notes, "\n"))
			}
		})
	}
}

// A file of the package that no project includes (tests beside the sources, a script, a configuration
// of a tool) is edited as the others are: what it imports, mocks and names by its own place, and its
// own when it moves. What a build wrote is not.
func TestTSHostMoveEditsOutsideInclude(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"tsconfig.json":      `{"compilerOptions":{"target":"ES2022","module":"es2022","moduleResolution":"bundler","strict":true,"types":[],"outDir":"dist"},"include":["src"]}`,
		"src/lib/greet.ts":   "export const greet = (n: string): string => n;\n",
		"src/main.ts":        "import { greet } from \"./lib/greet\";\nexport const m = greet(\"a\");\n",
		"dist/main.js":       "import { greet } from \"../src/lib/greet\";\n",
		"test/greet.test.ts": "import { vi } from \"vitest\";\nimport { greet } from \"../src/lib/greet\"; // \"../src/lib/greet\"\nimport type { X } from '../src/lib/greet.js';\nvi.mock(\"../src/lib/greet\");\nexport const lazy = () => import(\"../src/lib/greet\");\n/* é */ export const u = new URL(\"../src/lib/greet.js\", import.meta.url);\n",
		"scripts/run.cjs":    "const { greet } = require(\"../src/lib/greet\");\nmodule.exports = require.resolve(\"../src/lib/greet\");\n",
		"vite.config.mts":    "export { greet } from \"./src/lib/greet.ts\";\nimport { x } from \"~/lib/greet\";\n",
		"test/other.test.ts": "import { m } from \"../src/main\";\nexport const o = m;\n",
	}
	for _, c := range []struct {
		name         string
		move         protocol.PathMove
		edits, notes []string
	}{
		{"a source they name", protocol.PathMove{From: "src/lib/greet.ts", To: "src/hello.ts"}, []string{
			"scripts/run.cjs: ../src/lib/greet -> ../src/hello", "scripts/run.cjs: ../src/lib/greet -> ../src/hello", "src/main.ts: ./lib/greet -> ./hello",
			"test/greet.test.ts: ../src/lib/greet -> ../src/hello", "test/greet.test.ts: ../src/lib/greet -> ../src/hello", "test/greet.test.ts: ../src/lib/greet -> ../src/hello",
			"test/greet.test.ts: ../src/lib/greet.js -> ../src/hello.js", "test/greet.test.ts: ../src/lib/greet.js -> ../src/hello.js", "vite.config.mts: ./src/lib/greet.ts -> ./src/hello.ts",
		}, []string{`vite.config.mts:2  "~/lib/greet" may name it by an alias`}},
		{"one of them", protocol.PathMove{From: "test/other.test.ts", To: "test/unit/other.test.ts"}, []string{"test/other.test.ts: ../src/main -> ../../src/main"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := linked(t, tsProject(t, 1, false))
			if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
				t.Fatal(err)
			}
			write(t, dir, files)
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := h.moveEdits(ctx, dir, c.move)
			if err != nil {
				t.Fatal(err)
			}
			if got := editLines(res.Edits); !slices.Equal(got, c.edits) {
				t.Errorf("edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(c.edits, "\n"), res.Diagnostics)
			}
			if !slices.EqualFunc(res.Notes, c.notes, strings.HasPrefix) {
				t.Errorf("notes:\n%s\nwant:\n%s", strings.Join(res.Notes, "\n"), strings.Join(c.notes, "\n"))
			}
			applyMove(t, dir, res.Edits, c.move) // each edit's text is where it says
		})
	}
}

// A component's alias is one of the projects that a tsconfig.json with no files refers to
// (create-vue's); one that no project has is said.
func TestTSHostMoveEditsReferencedAlias(t *testing.T) {
	t.Parallel()
	dir := linked(t, vueProject(t, vueFixture))
	write(t, dir, map[string]string{
		"tsconfig.json":      `{"files":[],"references":[{"path":"./tsconfig.node.json"},{"path":"./tsconfig.app.json"}]}`,
		"tsconfig.node.json": `{"compilerOptions":{"target":"ES2022","module":"es2022","moduleResolution":"bundler","composite":true,"types":[]},"files":["vite.ts"]}`,
		"tsconfig.app.json":  `{"compilerOptions":{"target":"ES2022","module":"es2022","moduleResolution":"bundler","composite":true,"types":[],"paths":{"@/*":["./src/*"]}},"include":["src/**/*.ts"]}`,
		"vite.ts":            "export {};\n", "src/lib/greet.ts": "export const greet = 1;\n",
		"src/One.vue": "<script setup lang=\"ts\">\nimport { greet } from \"@/lib/greet\";\n</script>\n",
		"src/Two.vue": "<script setup lang=\"ts\">\nimport { greet } from \"~~/lib/greet\";\n</script>\n",
	})
	h := startTSHost(t, 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.moveEdits(ctx, dir, protocol.PathMove{From: "src/lib/greet.ts", To: "src/util/greet.ts"})
	if err != nil {
		t.Fatal(err)
	}
	if got := editLines(res.Edits); !slices.Equal(got, []string{"src/One.vue: @/lib/greet -> @/util/greet"}) {
		t.Errorf("edits %q, diagnostics %+v", got, res.Diagnostics)
	}
	if len(res.Notes) != 1 || !strings.HasPrefix(res.Notes[0], `src/Two.vue:2  "~~/lib/greet" may name it by an alias`) {
		t.Errorf("notes %q", res.Notes)
	}
}

// A component's script block names a moved module, and a moved component is named by a module
// (through the bundler's resolution, which the plain program does not hold) and names a module
// itself: each specifier is rewritten as written.
func TestTSHostMoveEditsComponents(t *testing.T) {
	t.Parallel()
	dir := linked(t, vueProject(t, vueFixture))
	h := startTSHost(t, 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	files := map[string]string{"src/components/Badge.vue": "<template><b>{{ n }}</b></template>\n<script setup lang=\"ts\">\nimport { api } from '../lib/api';\nconst n = api.getRepo(1);\n</script>\n"}
	write(t, dir, files)
	mv := protocol.PathMove{From: "src/lib/api.ts", To: "src/core/api.ts"}
	res, err := h.moveEdits(ctx, dir, mv)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`src/components/Badge.vue: ../lib/api -> ../core/api`,
		`src/components/RepoCard.vue: ~/lib/api -> ~/core/api`,
		`src/main.ts: ./lib/api -> ./core/api`,
	}
	if got := editLines(res.Edits); !slices.Equal(got, want) {
		t.Fatalf("edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(want, "\n"), res.Diagnostics)
	}
	applyMove(t, dir, res.Edits, mv)

	cm := protocol.PathMove{From: "src/components/Badge.vue", To: "src/ui/Badge.vue"}
	write(t, dir, map[string]string{"src/use.ts": "import Badge from './components/Badge.vue';\nexport const b = Badge;\n"})
	res, err = h.moveEdits(ctx, dir, cm)
	if err != nil {
		t.Fatal(err)
	}
	// Badge's own ../core/api reads the same from src/ui: no edit.
	want = []string{`src/use.ts: ./components/Badge.vue -> ./ui/Badge.vue`}
	if got := editLines(res.Edits); !slices.Equal(got, want) {
		t.Fatalf("component edits:\n%s\nwant:\n%s\ndiagnostics %+v", strings.Join(got, "\n"), strings.Join(want, "\n"), res.Diagnostics)
	}
}

// caseFolding is the environment of a host whose TypeScript compares file names without case, as
// it does on macOS and Windows, on any file system: a preloaded module sets the flag as the
// compiler loads.
func caseFolding(t *testing.T) string {
	t.Helper()
	pre := filepath.Join(t.TempDir(), "fold.cjs")
	src := `const M = require('node:module');
const load = M._load;
M._load = function () {
  const m = load.apply(this, arguments);
  if (m && m.sys && typeof m.getEditsForFileRename === 'function') m.sys.useCaseSensitiveFileNames = false;
  return m;
};
`
	if err := os.WriteFile(pre, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return `NODE_OPTIONS=--require="` + strings.ReplaceAll(pre, `\`, `\\`) + `"` // Node reads a backslash in quotes as an escape
}

// The proof of a move refutes one that changes what an import nobody edited resolves to: a file
// moved beside a directory of its name takes "./lib" from the directory's index, and one moved
// into the first directory of a paths alias takes the alias's import from the file it named. A
// move that changes nothing else is proven, and a new error in a changed file refutes it. Each
// file is named in the reason as the project spells it, also where the compiler compares names
// without case (the project's path has capitals: the test's name).
func TestTSHostMoveProof(t *testing.T) {
	t.Parallel()
	dir := linked(t, tsProject(t, 1, false))
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"ESNext","moduleResolution":"Bundler","types":[],"noEmit":true,` +
			`"paths":{"@app/*":["./src/overrides/*","./src/*"]}},"include":["src"]}`,
		"src/lib/index.ts":      "export const fromIndex = 1;\n",
		"src/e.ts":              "import { fromIndex } from \"./lib\";\nexport const e = fromIndex;\n",
		"src/Dates.ts":          "export const day = 1;\n",
		"src/f.ts":              "import { day } from \"@app/Dates\";\nexport const f = day;\n",
		"src/tools/other.ts":    "export const fromIndex = 2;\nexport const day = 2;\n",
		"src/tools/use.ts":      "import { day } from \"./other\";\nexport const u: number = day;\n",
		"src/overrides/keep.ts": "export const keep = 1;\n",
	})
	for _, fold := range []bool{false, true} {
		t.Run(fmt.Sprint("fold case ", fold), func(t *testing.T) { proveMoves(t, dir, fold) })
	}
}

func proveMoves(t *testing.T, dir string, fold bool) {
	var env []string
	if fold {
		env = append(env, caseFolding(t))
	}
	h := startTSHost(t, 512, env...)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, c := range []struct {
		name   string
		mv     protocol.PathMove
		extra  []protocol.SpanEdit // edits of the change beside the move's
		behind map[string]string   // written after the change, not part of it
		want   string              // verdict
		why    string
	}{
		{"a file shadows a directory's index", protocol.PathMove{From: "src/tools/other.ts", To: "src/lib.ts"}, nil, nil, protocol.ProofRefuted,
			"an import in src/e.ts resolves to src/lib.ts, where it resolved to src/lib/index.ts"},
		{"a file takes a paths alias's import", protocol.PathMove{From: "src/tools/other.ts", To: "src/overrides/Dates.ts"}, nil, nil, protocol.ProofRefuted,
			"an import in src/f.ts resolves to src/overrides/Dates.ts, where it resolved to src/Dates.ts"},
		{"a new error in a changed file", protocol.PathMove{From: "src/tools/other.ts", To: "src/util/other.ts"},
			[]protocol.SpanEdit{{Path: "src/tools/use.ts", Line: 2, Col: 17, EndLine: 2, EndCol: 23, Old: "number", New: "string"}}, nil, protocol.ProofRefuted,
			"src/tools/use.ts:2 has an error it did not have"},
		{"a file changed beside the change", protocol.PathMove{From: "src/tools/other.ts", To: "src/util/other.ts"},
			nil, map[string]string{"src/overrides/keep.ts": "export const keep = 2;\n"}, protocol.ProofUnknown,
			"src/overrides/keep.ts changed since this host last read it"},
		{"a plain move", protocol.PathMove{From: "src/tools/other.ts", To: "src/util/other.ts"}, nil, nil, protocol.ProofProven, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			snap := map[string][]byte{}
			_ = filepath.WalkDir(filepath.Join(dir, "src"), func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(p)
					snap[p] = b
				}
				return nil
			})
			defer func() { // the tree as it was, for the next case
				_ = os.RemoveAll(filepath.Join(dir, "src"))
				for p, b := range snap {
					_ = os.MkdirAll(filepath.Dir(p), 0o755)
					_ = os.WriteFile(p, b, 0o644)
				}
			}()
			res, err := h.moveEdits(ctx, dir, c.mv)
			if err != nil {
				t.Fatal(err)
			}
			applyMove(t, dir, append(slices.Clone(res.Edits), c.extra...), c.mv)
			write(t, dir, c.behind)
			pr := h.prove(ctx, dir, protocol.Change{Edits: append(res.Edits, c.extra...), Moves: []protocol.PathMove{c.mv}})
			if pr.Verdict != c.want || !strings.Contains(pr.Why, c.why) {
				t.Fatalf("proof %+v, want %s with %q (edits %v)", pr, c.want, c.why, editLines(res.Edits))
			}
		})
	}
}
