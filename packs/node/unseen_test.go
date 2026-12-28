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

	"jumpkick.build/jk/internal/graph"
)

// unseenFixture uses members in every way that writes no name of theirs, one type a way.
var unseenFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"experimentalDecorators":true},"include":["src"]}`,
	"src/u.ts": `import * as mods from "./m.js";
export class Param { own = 1; constructor(readonly price: number, plain: number) { void plain; } }
export class Spread { a = 1; }
export const copy = { ...new Spread() };
export class Rest { b = 1; c = 2; }
export function rest(r: Rest) { const { b, ...more } = r; return [b, more]; }
export class Keyed { d = 1; }
export function keyed(k: Keyed, n: string) { return k[n as "d"]; }
export interface Row { e: number }
export const row = (r: Row) => Object.values(r);
export interface Cell { f: number }
export function cell(c: Cell) { for (const k in c) void k; }
export interface Json { g: number }
export const json = (j: Json[]) => JSON.stringify(j);
export interface Given { h: number }
export declare function log(...xs: unknown[]): void;
export const given = (g: Given) => log("x", g);
export interface Part { i: number; j: number }
export const part = (p: Partial<Part>) => p.i;
export interface Got { k: number }
export function get<T, K extends keyof T>(o: T, k: K): T[K] { return o[k]; }
export const got = (g: Got) => get(g, "k");
export interface Has { l?: number }
export const has = (h: Has) => "l" in h;
export enum E { One, Two, Seven = 7, Eight }
export const table: Record<string, number> = { m: 1 };
export const all = Object.keys(mods);
function mark(_t: unknown, _k: string) {}
export class Marked { @mark n = 1; }
export function inBody() { return (o: { req: number; opt?: number }) => o.req; }
export class Repo<T> { by(k: keyof T) { return k; } }
export const repo = new Repo<Row>();
export interface Named { o: number }
export const named = (n: Named) => n.o + n["o"];
export const kept = (n: Named) => { const m: Named = n; return m; };
export interface Later { q: number }
let later: any;
export const set = (l: Later) => { later = l; return later; };
`,
	"src/m.ts": "export const x = 1;\n",
	"src/aug.ts": `import type { Named } from "./u.js";
declare module "./u.js" { interface Named { added?: number } }
export const added = (n: Named) => n.added;
`,
}

// What uses a member with no name of its own written there, on each compiler.
func TestTSHostFactsUnseenUses(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testUnseenUses)
}

// Before TypeScript 4.8 the compiler has no getModifiers or getDecorators: its facts are the same.
// TypeScript 3.9 also refuses to make two programs from one, which a pass that finds nothing new
// and the edit after it do.
func TestTSHostFactsOlderCompiler(t *testing.T) {
	t.Parallel()
	dir := seededProject(t, "ts6", 1, false)
	lib := filepath.Join(dir, "node_modules", "typescript", "lib")
	// The compiler's file is a hard link to the seed's: moved aside, never written.
	if err := os.Rename(filepath.Join(lib, "typescript.js"), filepath.Join(lib, "whole.js")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, map[string]string{"node_modules/typescript/lib/typescript.js": `const ts = { ...require('./whole.js') };
for (const f of ['canHaveModifiers', 'getModifiers', 'canHaveDecorators', 'getDecorators']) delete ts[f];
const create = ts.createProgram;
ts.createProgram = (o, ...rest) => {
  if (o.oldProgram && o.oldProgram.structureIsReused) throw new Error('Debug Failure. False expression.');
  const p = create(o, ...rest);
  delete p.structureIsReused;
  if (o.oldProgram) o.oldProgram.structureIsReused = 2;
  return p;
};
module.exports = ts;
`})
	write(t, dir, map[string]string{"src/u.ts": "export default function f(): void {}\nexport abstract class C { private p = 1; }\n"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	for range 2 {
		if _, err := h.extract(ctx, dir, "src/u.ts"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, dir, map[string]string{"src/u.ts": "export default function g(): void {}\nexport abstract class C { private p = 1; }\n"})
	res, err := h.extract(ctx, dir, "src/u.ts")
	if err != nil {
		t.Fatal(err)
	}
	f := decodeFacts(t, res)["src/u.ts"]
	if f == nil {
		t.Fatalf("no facts: %+v", res.Diagnostics)
	}
	c := declOf(f, "ts . . . `src/u`/C#")
	if c == nil || c.Subkind != "abstract-class" || !slices.Contains(c.Tags, "abstract") {
		t.Errorf("C: %+v", c)
	}
}

func testUnseenUses(t *testing.T, dir, _ string) {
	write(t, dir, unseenFixture)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := startTSHost(t, 512).extract(ctx, dir, "src/u.ts", "src/m.ts", "src/aug.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
	}
	frags := decodeFacts(t, res)
	u := frags["src/u.ts"]
	to := func(f *graph.Fragment, sym string) []string {
		var out []string
		for _, r := range f.Refs {
			if r.To == sym && r.Rel != graph.RelTypeRef {
				g := ""
				if r.Grade == graph.Inferred {
					g = r.Grade.String()
				}
				if r.Span.Start == r.Span.End {
					g += "0"
				}
				out = append(out, strings.Join(strings.Fields(fmt.Sprintf("%s %s %d %s", r.Rel, r.Context, r.Span.Start.Line, g)), " "))
			}
		}
		slices.Sort(out)
		return out
	}
	for sym, want := range map[string][]string{
		"Spread#":       {"call 4", "may-use copy 4 0"},
		"Rest#":         {"may-use copy 6 0"},
		"Keyed#":        {"may-use key 8 0"},
		"Row#":          {"may-use key 10 0"},
		"Cell#":         {"may-use key 12 0"},
		"Json#":         {"may-use reflect 14 0"},
		"Given#":        {"may-use reflect 17 0"},
		"Later#":        {"may-use reflect 38 0"},
		"Part#":         {"may-use part 19 0"},
		"Part#i.":       {"read 19"},
		"Got#k.":        {"reference 22"},
		"Has#l.":        {"reference 24 inferred"},
		"E#One.":        {"read counted 25 0"},
		"E#Two.":        nil,
		"E#Seven.":      {"read counted 25 0"},
		"table.m.":      {"may-use key 26 0"},
		"Marked#n.":     {"may-use tag 29 0"},
		"Named#":        nil,
		"Named#o.":      {"read 34", "reference 34 inferred"},
		"Named#added.":  nil,
		"Param#price.":  nil,
		"inBody().req.": nil,
	} {
		if got := to(u, "ts . . . `src/u`/"+sym); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", sym, got, want)
		}
	}
	if got := to(u, "ts . . . `src/m`/"); !slices.Contains(got, "may-use key 27 0") {
		t.Errorf("the module read by Object.keys: %q", got)
	}
	if d := declOf(u, "ts . . . `src/u`/Param#price."); d == nil || d.Parent != "ts . . . `src/u`/Param#" {
		t.Errorf("a parameter property is not its class's member: %+v", d)
	}
	for _, d := range u.Decls {
		if d.Name == "req" && d.Signature != "{ req }" || d.Name == "opt" && d.Signature != "{ req }" {
			t.Errorf("%s of a type written in a body: %q", d.Name, d.Signature)
		}
	}
	// A member one file adds to another's interface is that interface's, and its use is found.
	aug := frags["src/aug.ts"]
	i := slices.IndexFunc(aug.Decls, func(d graph.Decl) bool { return d.Name == "added" && d.Kind == graph.KindProperty })
	if i < 0 || strings.HasPrefix(aug.Decls[i].Symbol, "local ") || aug.Decls[i].Parent != "ts . . . `src/u`/Named#" || !slices.Equal(to(aug, aug.Decls[i].Symbol), []string{"read 3"}) {
		t.Errorf("an added member: %+v", aug.Decls)
	}
}
