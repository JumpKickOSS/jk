package nodepack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// unionFixture has a property read through a union whose members two files declare: the
// reference names each member's property, in the order the checker met the two types, which
// depends on what the checker resolved before (z.ts resolves B's type when it is walked).
var unionFixture = map[string]string{
	"src/a.ts": "export interface A {\n  p: number;\n  kind: \"a\";\n}\n",
	"src/b.ts": "export interface B {\n  p: number;\n  kind: \"b\";\n}\n",
	"src/u.ts": "import type { A } from \"./a.js\";\nimport type { B } from \"./b.js\";\n\nexport function f(u: A | B): number {\n  return u.p;\n}\n",
	"src/z.ts": "import type { B } from \"./b.js\";\n\nexport const zb: B = { p: 1, kind: \"b\" };\n",
}

// A file's fragment has one byte form whatever order the checker met its facts in: two hosts
// that walk the project's files in two orders write the union reader's fragment alike.
func TestTSHostFactsCanonical(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsCanonical)
}

func testTSHostFactsCanonical(t *testing.T, dir, _ string) {
	write(t, dir, unionFixture)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	raw := func(files ...string) json.RawMessage {
		t.Helper()
		h := startTSHost(t, 512)
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Fragments {
			f := decodeFacts(t, protocol.ExtractResult{Fragments: []json.RawMessage{r}})
			if f["src/u.ts"] != nil {
				if got := refsTo(f["src/u.ts"], "ts . . . `src/a`/A#p."); len(got) != 1 {
					t.Fatalf("u.ts reads A.p %v", got)
				}
				return r
			}
		}
		t.Fatal("no fragment of u.ts")
		return nil
	}
	first := raw("src/z.ts", "src/u.ts")
	second := raw("src/u.ts", "src/z.ts")
	if !bytes.Equal(first, second) {
		t.Errorf("u.ts's fragment differs with the order of the walk:\n%s\n%s", first, second)
	}
	if !slices.Equal(digests([]json.RawMessage{first}), digests([]json.RawMessage{second})) {
		t.Error("the digests differ")
	}
}

// shapeFixture has a file, a.ts, that other files read in every way a change to it must reach:
// directly, through an import of a file whose types come from it (c.ts names nothing of a.ts),
// through a renamed re-export and an `export *`, through a module augmentation, a `declare
// global` and a script; and imports that resolve to no file yet.
var shapeFixture = map[string]string{
	"src/a.ts": `export interface T {
  a: number;
}

export function make(): T {
  return { a: 1 } as T;
}

export function plain(x: number): number {
  return x;
}

export function inferred(x: number) {
  return x + 1;
}
`,
	"src/b.ts":   "import { make } from \"./a.js\";\n\nexport function getT() {\n  return make();\n}\n",
	"src/c.ts":   "import { getT } from \"./b.js\";\n\nexport const v = getT().extra;\n",
	"src/e.ts":   "import { plain, inferred } from \"./a.js\";\n\nexport const w = plain(1) + inferred(2);\n",
	"src/r.ts":   "export { plain as p2 } from \"./a.js\";\n",
	"src/rr.ts":  "import { p2 } from \"./r.js\";\n\nexport const y = p2(3);\n",
	"src/s.ts":   "export * from \"./a.js\";\n",
	"src/ss.ts":  "import * as s from \"./s.js\";\n\nexport const q = s.star;\n",
	"src/aug.ts": "export {};\n\ndeclare module \"./a.js\" {\n  interface T {\n    aug: number;\n  }\n}\n",
	"src/au.ts":  "import type { T } from \"./a.js\";\n\nexport function k(t: T): number {\n  return t.aug2;\n}\n",
	"src/dg.ts":  "export {};\n\ndeclare global {\n  interface Glob {\n    x: number;\n  }\n}\n",
	"src/dgu.ts": "export function gx(g: Glob): number {\n  return g.y;\n}\n",
	"src/g.d.ts": "declare const G: number;\n",
	"src/gu.ts":  "export const gg: number = G;\n",
	"src/nf.ts":  "import { later } from \"./later.js\";\n\nexport const l = later;\n",
	"src/z.ts":   "export function unused(): number {\n  const u = 1;\n  return 2;\n}\n",
}

// shapeEdit is one change to shapeFixture: the files it writes (an empty text deletes the
// file), how many files the pass after it walks on each compiler (-1: not counted), and a file
// the change gives an error ("+src/x.ts") or rids of one ("-src/x.ts").
type shapeEdit struct {
	name             string
	edit             func() map[string]string
	walked6, walked7 int
	errs             string
}

func replaceIn(t *testing.T, dir, file, old, new string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s has no %q", file, old)
	}
	return map[string]string{file: strings.Replace(string(b), old, new, 1)}
}

// After each edit the pass reads again what the edit can change and reuses the rest, and every
// fragment and error it answers is what a host that reads the project afresh answers: a body
// edit walks the edited file alone (on TypeScript 6 even where the return type is inferred, by the
// compiler's declaration signature); a change of what a file exposes reaches the files that read
// it directly, through another file's types, a re-export or an `export *`; a module augmentation,
// a `declare global`, a script and other options reach every file; a new file reaches the imports
// that now find it, and a gone one the files that imported it. On TypeScript 6 the check after
// each edit reports what a cold check reports, and a body edit's check checks one file.
func TestTSHostShapeCutoff(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, version string) {
		testTSHostShapeCutoff(t, dir, version, strings.HasPrefix(version, "typescript 6."))
	})
}

// The same edits with no check between them on TypeScript 6: the pass makes the builder program
// itself, and a file's errors are still those a cold pass reads, not those the last program kept.
func TestTSHostShapeCutoffWithoutChecks(t *testing.T) {
	t.Parallel()
	testTSHostShapeCutoff(t, tsProject(t, 1, false), "typescript 6.", false)
}

func testTSHostShapeCutoff(t *testing.T, dir, version string, checks bool) {
	write(t, dir, shapeFixture)
	ts6 := strings.HasPrefix(version, "typescript 6.")
	files := slices.Sorted(maps.Keys(shapeFixture))
	files = append(slices.DeleteFunc(files, func(f string) bool { return f == "src/g.d.ts" }), "src/later.ts")
	slices.Sort(files)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	passes := 0
	pass := func() (map[string]string, []string, int) {
		t.Helper()
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		passes++
		reused, answered := h.reusedLast(passes)
		return canonicalFacts(t, res), diagnosticTexts(res.Diagnostics), answered - reused
	}
	check := func() []string {
		t.Helper()
		r, evs, err := h.check(ctx, dir, `{"op":"check"}`)
		if err != nil || (r.Status != "succeeded" && r.Status != "failed") {
			t.Fatalf("the check: %+v %v", r, err)
		}
		return diagnosticTexts(diagnosticsOf(evs))
	}
	cold := func() {
		t.Helper()
		var r protocol.WorkerReport
		if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil {
			t.Fatal(err)
		}
	}
	if checks {
		check()
	}
	_, last, _ := pass()
	errsIn := func(diags []string, file string) bool {
		return slices.ContainsFunc(diags, func(d string) bool { return strings.Contains(d, `"file":"`+file+`"`) })
	}
	in := func(file, old, new string) func() map[string]string {
		return func() map[string]string { return replaceIn(t, dir, file, old, new) }
	}
	set := func(file, text string) func() map[string]string {
		return func() map[string]string { return map[string]string{file: text} }
	}
	edits := []shapeEdit{
		{"a body edit", in("src/a.ts", "return x;", "void 0;\n  return x;"), 1, 1, ""},
		{"a body edit under an inferred return type", in("src/a.ts", "return x + 1;", "void 1;\n  return x + 1;"), 1, -1, ""},
		{"a member a file reads through another file's types", in("src/a.ts", "a: number;", "a: number;\n  extra: string;"), -1, -1, "-src/c.ts"},
		{"a parameter's type", in("src/a.ts", "plain(x: number)", "plain(x: string)"), -1, -1, "+src/rr.ts"},
		{"a new export, read through export *", in("src/a.ts", "export function make", "export const star = 1;\n\nexport function make"), -1, -1, "-src/ss.ts"},
		{"a removed export", in("src/a.ts", "export const star = 1;\n\n", ""), -1, -1, "+src/ss.ts"},
		{"a module augmentation", in("src/aug.ts", "aug: number;", "aug: number;\n    aug2: number;"), -1, -1, "-src/au.ts"},
		{"a declare global", in("src/dg.ts", "x: number;", "x: number;\n    y: number;"), -1, -1, "-src/dgu.ts"},
		{"a script's global", set("src/g.d.ts", "declare const G: string;\n"), -1, -1, "+src/gu.ts"},
		{"a new file an import finds", set("src/later.ts", "export const later = 1;\n"), -1, -1, "-src/nf.ts"},
		{"the file gone again", set("src/later.ts", ""), -1, -1, "+src/nf.ts"},
		{"other options", in("tsconfig.json", `"strict":true`, `"strict":true,"noUnusedLocals":true`), -1, -1, "+src/z.ts"},
	}
	major, _ := compilerOf(t, dir)
	for _, e := range edits {
		if major < 4 && e.name == "a module augmentation" {
			continue // 3.9's own builder program keeps the errors of a file an augmentation changes
		}
		for f, text := range e.edit() {
			p := filepath.Join(dir, filepath.FromSlash(f))
			if text == "" {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				continue
			}
			write(t, dir, map[string]string{f: text})
		}
		var warmChecked []string
		if checks {
			warmChecked = check()
			if checked, _, _ := h.lastChecked(); e.walked6 == 1 && checked != 1 {
				t.Errorf("%s: the check checked %d files, want 1", e.name, checked)
			}
		}
		warm, warmDiags, walked := pass()
		want := e.walked7
		if ts6 {
			want = e.walked6
		}
		if want >= 0 && walked != want {
			t.Errorf("%s: the pass walked %d files, want %d", e.name, walked, want)
		}
		cold()
		var coldChecked []string
		if checks {
			coldChecked = check()
		}
		fresh, freshDiags, _ := pass()
		if !slices.Equal(warmChecked, coldChecked) {
			t.Errorf("%s: the check after the edit reports\n%v\na cold one\n%v", e.name, warmChecked, coldChecked)
		}
		if !slices.Equal(warmDiags, freshDiags) {
			t.Errorf("%s: the pass after the edit reports\n%v\na cold one\n%v", e.name, warmDiags, freshDiags)
		}
		if e.errs != "" {
			file, gains := e.errs[1:], e.errs[0] == '+'
			if errsIn(last, file) == gains || errsIn(freshDiags, file) != gains {
				t.Errorf("%s: errors in %s before %v, after %v", e.name, file, errsIn(last, file), errsIn(freshDiags, file))
			}
		}
		last = freshDiags
		for _, f := range slices.Sorted(maps.Keys(fresh)) {
			if warm[f] != fresh[f] {
				t.Errorf("%s: %s after the edit\n%s\nread afresh\n%s", e.name, f, warm[f], fresh[f])
			}
		}
		if len(warm) != len(fresh) {
			t.Errorf("%s: %d fragments after the edit, %d read afresh", e.name, len(warm), len(fresh))
		}
	}
}

// canonicalFacts is each fragment of res in internal/graph's canonical JSON form, by file.
func canonicalFacts(t *testing.T, res protocol.ExtractResult) map[string]string {
	t.Helper()
	out := map[string]string{}
	for f, frag := range decodeFacts(t, res) {
		b, err := json.Marshal(frag)
		if err != nil {
			t.Fatal(err)
		}
		out[f] = string(b)
	}
	return out
}

// diagnosticTexts are diagnostics as sorted texts.
func diagnosticTexts(ds []protocol.Diagnostic) []string {
	out := []string{}
	for _, d := range ds {
		b, _ := json.Marshal(d)
		out = append(out, string(b))
	}
	slices.Sort(out)
	return out
}

// Options that leave out of a declaration file something another file reads do not hide a change
// of it from the check or the pass: with stripInternal an @internal declaration's type, with
// removeComments the documentation a member inherits (the host emits nothing, so it drops both).
// A body edit under an inferred return type still walks that file alone. (TypeScript 6: the
// native compiler's shape is the text's.)
func TestTSHostShapeCutoffDeclarationOptions(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, option, file, old, new, reader, want string
	}{
		{"stripInternal", `"stripInternal":true`, "src/i.ts", "hidden(x: number)", "hidden(x: string)", "src/iu.ts", "Argument of type"},
		{"removeComments", `"removeComments":true`, "src/i.ts", "Measured once.", "Measured twice.", "src/iu.ts", "Measured twice."},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := tsProject(t, 1, false)
			write(t, dir, map[string]string{
				"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],` + c.option + `},"include":["src"]}`,
				"src/i.ts":      "/** @internal */\nexport function hidden(x: number): number {\n  return x;\n}\n\nexport class Base {\n  /** Measured once. */\n  size(): number {\n    return 1;\n  }\n}\n",
				"src/iu.ts":     "import { hidden, Base } from \"./i.js\";\n\nexport const h = hidden(1);\n\nexport class Derived extends Base {\n  size(): number {\n    return 2;\n  }\n}\n",
				"src/o.ts":      "export function inferred(x: number) {\n  return x + 1;\n}\n",
				"src/ou.ts":     "import { inferred } from \"./o.js\";\n\nexport const o = inferred(1);\n",
			})
			files := []string{"src/i.ts", "src/iu.ts", "src/o.ts", "src/ou.ts"}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			h := startTSHost(t, 512)
			passes := 0
			pass := func() (protocol.ExtractResult, int) {
				t.Helper()
				res, err := h.extract(ctx, dir, files...)
				if err != nil {
					t.Fatal(err)
				}
				passes++
				reused, answered := h.reusedLast(passes)
				return res, answered - reused
			}
			pass()
			write(t, dir, replaceIn(t, dir, "src/o.ts", "return x + 1;", "void 0;\n  return x + 1;"))
			if _, walked := pass(); walked != 1 {
				t.Errorf("a body edit under an inferred return type walked %d files, want 1", walked)
			}
			check := func() []string {
				t.Helper()
				_, evs, err := h.check(ctx, dir, `{"op":"check"}`)
				if err != nil {
					t.Fatal(err)
				}
				return diagnosticTexts(diagnosticsOf(evs))
			}
			write(t, dir, replaceIn(t, dir, c.file, c.old, c.new))
			warmChecked := check()
			warm, _ := pass()
			var r protocol.WorkerReport
			if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil {
				t.Fatal(err)
			}
			if coldChecked := check(); !slices.Equal(warmChecked, coldChecked) {
				t.Errorf("the check after the edit reports\n%v\na cold one\n%v", warmChecked, coldChecked)
			}
			fresh, _ := pass()
			w, f := canonicalFacts(t, warm), canonicalFacts(t, fresh)
			if w[c.reader] != f[c.reader] || !slices.Equal(diagnosticTexts(warm.Diagnostics), diagnosticTexts(fresh.Diagnostics)) {
				t.Errorf("%s after the edit\n%s\n%v\nread afresh\n%s\n%v", c.reader, w[c.reader], warm.Diagnostics, f[c.reader], fresh.Diagnostics)
			}
			if !strings.Contains(f[c.reader], c.want) && !slices.ContainsFunc(fresh.Diagnostics, func(d protocol.Diagnostic) bool { return strings.Contains(d.Message, c.want) }) {
				t.Errorf("%s read afresh has no %q: the edit changes nothing there", c.reader, c.want)
			}
		})
	}
}

// A literal passed where its own type is inferred (a generic call's argument) is its own
// contextual type: its properties write those of the type parameter's constraint, never its own
// or a sibling's, whatever order the checker met them in. A literal typed by a declared type writes
// that type's properties.
func TestTSHostFactsLiteralWritesNotItself(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, version string) {
		write(t, dir, map[string]string{"src/w.ts": `type DeepPartial<T> = T | (T extends Array<infer U> ? DeepPartial<U>[] : T extends object ? { [K in keyof T]?: DeepPartial<T[K]> } : T);
export class Bar { id!: number; description!: string }
export class Foo { id!: number; bars!: Bar[] }
export declare function save<T extends DeepPartial<Foo>>(e: T): Promise<T>;
export async function run(): Promise<void> {
  await save({
    id: 1,
    bars: [
      { id: 1, description: "a" },
      { description: "b" },
      { id: 1, description: "c" },
    ],
  });
  const typed: Bar = { id: 2, description: "d" };
  void typed;
}
`})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		h := startTSHost(t, 512)
		res, err := h.extract(ctx, dir, "src/w.ts")
		if err != nil {
			t.Fatal(err)
		}
		var writes []string
		for _, r := range decodeFacts(t, res)["src/w.ts"].Refs {
			if r.Rel == graph.RelWrite {
				writes = append(writes, fmt.Sprintf("%d:%d %s", r.Span.Start.Line, r.Span.Start.Col, r.To))
			}
		}
		const w = " ts . . . `src/w`/"
		want := []string{"7:5" + w + "Foo#id.", "8:5" + w + "Foo#bars.", "9:9" + w + "Bar#id.", "9:16" + w + "Bar#description.",
			"10:9" + w + "Bar#description.", "11:9" + w + "Bar#id.", "11:16" + w + "Bar#description.",
			"14:24" + w + "Bar#id.", "14:31" + w + "Bar#description."}
		if !slices.Equal(writes, want) {
			t.Errorf("writes\n%s\nwant\n%s", strings.Join(writes, "\n"), strings.Join(want, "\n"))
		}
	})
}

// Which members a value may lack, and which of a literal no type names, with the properties beside
// each: what tells the graph that a literal kept first, then passed, may hold a type's member
// (internal/graph/query, Alike).
func TestTSHostFactsMembersNoTypeNames(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, version string) {
		write(t, dir, map[string]string{"src/o.ts": `export interface Options { strict?: boolean; onEnd?(): void; level: number }
export declare function take(o: Options): void;
export function run(rest: object): void {
  const kept = { strict: true, level: 1 };
  take(kept);
  const open = { strict: true, ...rest };
  void open;
  const typed: Options = { strict: true, level: 1 };
  take(typed);
  take({ strict: false, level: 2 });
}
`})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		h := startTSHost(t, 512)
		res, err := h.extract(ctx, dir, "src/o.ts")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, d := range decodeFacts(t, res)["src/o.ts"].Decls {
			if d.Name == "strict" || d.Name == "onEnd" || d.Name == "level" {
				sig := ""
				if strings.HasPrefix(d.Symbol, "local ") {
					sig = " " + d.Signature
				}
				got[fmt.Sprintf("%d:%s", d.Span.Start.Line, d.Name)] = strings.TrimSpace(d.Subkind + sig)
			}
		}
		for at, want := range map[string]string{
			"1:strict": "optional-property", "1:onEnd": "optional-method", "1:level": "type-member",
			"4:strict": "literal-property { strict, level }", "4:level": "literal-property { strict, level }",
			"6:strict": "open-literal-property { strict, ... }", "8:strict": "", "10:strict": "",
		} {
			if got[at] != want {
				t.Errorf("%s: %q, want %q", at, got[at], want)
			}
		}
	})
}

// A change of shape after a cold check is checked as far as it reaches: the edited file and the
// file importing it, whose own declaration signature did not change, not every file importing
// them at any depth, whose signature the cold check never computed. TypeScript 6: the native check is
// its tsc.
func TestTSHostCheckAfterAShapeChange(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 1, false)
	write(t, dir, map[string]string{
		"src/a.ts": "export function f(x: number): number {\n  return x;\n}\n",
		"src/b.ts": "import { f } from \"./a.js\";\n\nexport function g(): number {\n  return f(1);\n}\n",
		"src/c.ts": "import { g } from \"./b.js\";\n\nexport const c = g();\n",
		"src/d.ts": "import { c } from \"./c.js\";\n\nexport const d = c + 1;\n",
		"src/e.ts": "import { d } from \"./d.js\";\n\nexport const e = d + 1;\n",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	check := func() []string {
		t.Helper()
		_, evs, err := h.check(ctx, dir, `{"op":"check"}`)
		if err != nil {
			t.Fatal(err)
		}
		return diagnosticTexts(diagnosticsOf(evs))
	}
	check()
	write(t, dir, replaceIn(t, dir, "src/a.ts", "f(x: number)", "f(x: string)"))
	warm := check()
	if checked, _, _ := h.lastChecked(); checked != 2 {
		t.Errorf("the check after a change of shape checked %d files, want 2 (a and b)", checked)
	}
	var r protocol.WorkerReport
	if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil {
		t.Fatal(err)
	}
	if cold := check(); !slices.Equal(warm, cold) || len(cold) == 0 {
		t.Errorf("the check after the edit reports\n%v\na cold one\n%v", warm, cold)
	}
	// A deleted file: the file importing it is checked again, and the change reaches no further
	// than its own signature does.
	if err := os.Remove(filepath.Join(dir, "src/a.ts")); err != nil {
		t.Fatal(err)
	}
	warm = check()
	if checked, _, _ := h.lastChecked(); checked != 1 {
		t.Errorf("the check after a deletion checked %d files, want 1 (b)", checked)
	}
	if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil {
		t.Fatal(err)
	}
	if cold := check(); !slices.Equal(warm, cold) || len(cold) == 0 {
		t.Errorf("the check after the deletion reports\n%v\na cold one\n%v", warm, cold)
	}
}

// A change of shape is read again as far as declaration files carry it: the files importing the
// changed one, and those importing them only where their declaration file names it (or a file it
// reached). TypeScript 6: the native compiler emits no declaration files, so there the pass reads
// every importer at any depth (TestTSHostShapeCutoff).
func TestTSHostShapeReach(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 1, false)
	write(t, dir, map[string]string{
		"src/a.ts":  "export interface A {\n  p: number;\n}\n\nexport function f(x: number): number {\n  return x;\n}\n",
		"src/b.ts":  "import { f } from \"./a.js\";\n\nexport function g(): number {\n  return f(1);\n}\n",
		"src/c.ts":  "import { g } from \"./b.js\";\n\nexport const c = g();\n",
		"src/d.ts":  "import { c } from \"./c.js\";\n\nexport const d = c + 1;\n",
		"src/t.ts":  "import type { A } from \"./a.js\";\n\nexport const t: A = { p: 1 };\n",
		"src/tu.ts": "import { t } from \"./t.js\";\n\nexport const u = t.p;\n",
		"src/tw.ts": "import { u } from \"./tu.js\";\n\nexport const w: number = u;\n",
	})
	files := []string{"src/a.ts", "src/b.ts", "src/c.ts", "src/d.ts", "src/t.ts", "src/tu.ts", "src/tw.ts"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	passes := 0
	pass := func() (protocol.ExtractResult, int) {
		t.Helper()
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		passes++
		reused, answered := h.reusedLast(passes)
		return res, answered - reused
	}
	pass()
	// f's parameter: a, b and t (they import a), tu (t's declaration file names A); not c and d
	// (b's declaration file names nothing of a), nor tw (tu's is the same and names neither).
	// A's member: tw too, as u's type changes with it.
	for _, c := range []struct {
		name, old, new string
		walked         int
	}{
		{"a function's parameter", "f(x: number)", "f(x: string)", 4},
		{"an interface's member", "p: number;", "p: string;", 5},
	} {
		write(t, dir, replaceIn(t, dir, "src/a.ts", c.old, c.new))
		warm, walked := pass()
		if walked != c.walked {
			t.Errorf("%s: the pass walked %d files, want %d", c.name, walked, c.walked)
		}
		var r protocol.WorkerReport
		if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil {
			t.Fatal(err)
		}
		fresh, _ := pass()
		w, f := canonicalFacts(t, warm), canonicalFacts(t, fresh)
		for _, file := range files {
			if w[file] != f[file] {
				t.Errorf("%s: %s after the edit\n%s\nread afresh\n%s", c.name, file, w[file], f[file])
			}
		}
		if !slices.Equal(diagnosticTexts(warm.Diagnostics), diagnosticTexts(fresh.Diagnostics)) {
			t.Errorf("%s: errors after the edit\n%v\nread afresh\n%v", c.name, warm.Diagnostics, fresh.Diagnostics)
		}
	}
}

// A declaration file that changes alone (what a build of a sibling writes) has the files that read
// it, through others too, read again: the shapes the host follows are those of sources.
func TestTSHostDeclarationFileChanges(t *testing.T) {
	t.Parallel()
	for _, c := range tsCompilers {
		t.Run(c.fixture, func(t *testing.T) {
			dir := seededProject(t, c.fixture, 1, false)
			write(t, dir, map[string]string{
				"lib/index.d.ts": "export type { Opts } from \"./opts.js\";\n",
				"lib/opts.d.ts":  "export interface Opts { port?: number }\n",
				"src/main.ts":    "import type { Opts } from \"../lib/index.js\";\nexport const o: Opts = { socket: 1 };\n",
			})
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			for _, step := range []struct {
				member string
				errs   int
			}{{"port", 1}, {"socket", 0}, {"port", 1}} {
				write(t, dir, map[string]string{"lib/opts.d.ts": "export interface Opts { " + step.member + "?: number }\n"})
				res, err := h.extract(ctx, dir, "src/main.ts")
				if err != nil {
					t.Fatal(err)
				}
				if len(res.Diagnostics) != step.errs {
					t.Errorf("with %s declared: %d errors, want %d: %v", step.member, len(res.Diagnostics), step.errs, res.Diagnostics)
				}
			}
		})
	}
}
