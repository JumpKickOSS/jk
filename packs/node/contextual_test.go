package nodepack

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// contextualFixture is a property written in object literals and patterns through every kind of type
// TypeScript takes one's property from. A comment before a name says whose it is: /*O*/ Opts's,
// /*A*/ and /*B*/ those of the two halves of a discriminated union, /*L*/ a literal type's; a name
// with none is nobody's, though a rename that went by the name would edit it.
const contextualFixture = `export interface Opts { /*O=*/name: string; size?: number; sub?: Opts; list?: Opts[]; pair?: [Opts, number]; by?: Record<string, Opts>; make?(): Opts }
export interface A { type: "a"; /*A=*/name: string; on: true; n: 1 | 2; x?: { inner: "p" } }
export interface B { type: "b"; /*B=*/name: string; on: false; n: 3 }
export interface Other { name: string }
export type Lit = { /*L=*/name: string } | undefined;
export declare const yes: boolean;
export declare const o: Opts;
export declare const maybe: Opts | undefined;
export declare const full: Required<Opts>;
const v = "v";
const name = "short";

// Nobody's.
JSON.stringify({ name: "shop" });
export const loose = { name: "job" };
export const other: Other = { name: "other" };
export const others: Other[] = [{ name }];
export const table: Record<string, string> = { name: "x" };
export declare function log(x: object): void;
export declare function any(x: any): void;
export declare function id<T>(x: T): T;
log({ name: "x" });
any({ name: "x", sub: { name: "x" } });
id({ name: "x" });
id({ name });
id([{ name: "x" }]);
Object.assign({ name: "x" }, { size: 1 });

table["name"];
loose["name"];

// Read and written by a string.
o["/*O*/name"];
o["sub"]!["/*O*/name"];
maybe?.["/*O*/name"];
o.list![0]["/*O*/name"] = "x";
declare function text(x: string): void;
text("name");

// Parameters: with a default, optional, nullable, a union, a rest.
export function create(u: Opts = { /*O*/name: "d" }): Opts { return u; }
export declare function opt(u?: Opts, after?: number): void;
export declare function nul(u: Opts | null | undefined): void;
export declare function uni(u: string | (() => void) | Opts): void;
export declare function rest(...u: Opts[]): void;
export declare function many(u: Opts | Opts[]): void;
create({ /*O*/name: "ann" });
create({ "/*O*/name": "ann" });
create({ ["/*O*/name"]: "ann" });
create({ /*O*/name });
create({ get /*O*/name() { return "x"; } });
create(({ /*O*/name: "ann" }));
create(yes ? { /*O*/name: "a" } : { /*O*/name: "b" });
create(maybe || { /*O*/name: "a" });
create(maybe ?? { /*O*/name: "a" });
create({ ...{ /*O*/name: "a" }, size: 1 });
create({ ...(yes ? { /*O*/name: "a" } : { /*O*/name: "b" }) });
opt({ /*O*/name: "a" }, 1);
opt({ /*O*/name: "a", sub: { /*O*/name: "b", list: [{ /*O*/name: "c" }, { /*O*/name }], pair: [{ /*O*/name: "d" }, 1] } });
opt({ /*O*/name: "a", by: { name: { /*O*/name: "b" } }, make: () => ({ /*O*/name: "c" }) });
opt({ /*O*/name: "a", make() { return { /*O*/name: "c" }; } });
nul({ /*O*/name: "a" });
uni({ /*O*/name: "a" });
rest({ /*O*/name: "a" }, { /*O*/name: "b" });
rest(...[{ /*O*/name: "a" }]);
many({ /*O*/name: "a" });
many([{ /*O*/name: "a" }]);

// Generics, by their constraints, and the types made of others.
export declare function gen<T extends Opts>(u: T): T;
export declare function genOpt<T extends Opts>(u?: T): T;
export declare function genList<T extends Opts>(u: T[]): T;
export declare function genRest<T extends Opts>(...u: T[]): T;
export declare function genIn<T extends { deep: Opts; all?: Opts[] }>(u: T): T;
export declare function genNul<T extends Opts | undefined>(u: T): T;
export declare function genTwo<T extends Opts>(a: T, b: T): T;
export declare function genAnd<T>(u: T & Opts): T;
export declare function genRet<T extends Opts>(f: () => T): T;
export declare function genTuple<T extends [Opts, ...Opts[]]>(u: T): T;
export declare function genKey<K extends string>(u: { [P in K]: Opts }): K;
export declare function genOver<T extends { by: U }, U extends Opts>(u: T): U;
gen({ /*O*/name: "a" });
gen<Opts>({ /*O*/name: "a" });
gen({ /*O*/name });
gen({ /*O*/name: "a", sub: { /*O*/name: "b" }, list: [{ /*O*/name: "c" }] });
genOpt({ /*O*/name: "a" });
genList([{ /*O*/name: "a" }, { /*O*/name: "b" }]);
genRest({ /*O*/name: "a" }, { /*O*/name: "b" });
genIn({ deep: { /*O*/name: "a" }, all: [{ /*O*/name: "b" }] });
genNul({ /*O*/name: "a" });
genTwo({ /*O*/name: "a" }, { /*O*/name: "b", size: 1 });
genAnd({ /*O*/name: "a", more: 1 });
genRet(() => ({ /*O*/name: "a" }));
genRet(() => { return { /*O*/name: "a" }; });
genRet(function () { return { /*O*/name: "a" }; });
genTuple([{ /*O*/name: "a" }, { /*O*/name: "b" }]);
genKey({ k: { /*O*/name: "a" } });
genOver({ by: { /*O*/name: "a" } });
export class Box<T extends Opts> { constructor(public u?: T, private readonly d: Opts = { /*O*/name: "d" }) {} set(u: T): this { return this; } }
new Box({ /*O*/name: "a" }).set({ /*O*/name: "b" });
new Box<Opts>(undefined, { /*O*/name: "b" }).set({ /*O*/name: "b" });
export const part: Partial<Opts> = { /*O*/name: "a" };
export const ro: Readonly<Opts> = { /*O*/name: "a" };
export const pick: Pick<Opts, "/*O*/name"> = { /*O*/name: "a" };
export const both: Opts & { more: number } = { /*O*/name: "a", more: 1 };
export const map = new Map<string, Opts>([["k", { /*O*/name: "a" }]]);
export const rec: Record<string, Opts> = { name: { /*O*/name: "a" } };
export const tuple: [number, Opts?] = [1, { /*O*/name: "a" }];
export const lit: Lit = { /*L*/name: "a" };
export const lits: Lit[] = [{ /*L*/name: "a" }];

// Discriminated unions.
export const e1: A | B = { type: "a", /*A*/name: "x", on: true, n: 1 };
export const e2: A | B | undefined = { type: "b", /*B*/name: "x", on: false, n: 3 };
export const e3: (A | B)[] = [{ on: false, /*B*/name, type: "b", n: 3 }];
export declare function ev<T extends A | B>(e: T): T;
ev({ type: "a", /*A*/name: "x", on: true, n: 2 });
export declare function evs(...e: (A | B | null)[]): void;
evs({ type: "b", /*B*/name: "x", on: false, n: 3 }, { type: "a", /*A*/name: "x", on: true, n: 1, x: { inner: "p" } });

// Assertions, returns, assignments, members.
export const as = { /*O*/name: "a" } as Opts;
export const angle = <Opts>{ /*O*/name: "a" };
export const asMaybe = { /*O*/name: "a" } as Opts | undefined;
export async function later(): Promise<Opts> { return { /*O*/name: "a" }; }
export async function laterMaybe(): Promise<Opts | undefined> { return yes ? { /*O*/name: "a" } : undefined; }
export function* gens(): Generator<Opts, void> { yield { /*O*/name: "a" }; }
export const arrow = (): Opts | null => ({ /*O*/name: "a" });
export const mapped = [1].map((n): Opts => ({ /*O*/name: "a" + n }));
export class Holder {
  u?: Opts = { /*O*/name: "a" };
  static all: Opts[] = [{ /*O*/name: "a" }];
  put(): void {
    this.u = { /*O*/name: "b" };
    Holder.all.push({ /*O*/name: "c" });
    Holder.all[0] = { /*O*/name: "c" };
  }
  get one(): Opts | undefined { return { /*O*/name: "a" }; }
}
let slot: Opts | undefined;
slot = { /*O*/name: "a" };
slot ??= { /*O*/name: "a" };

// Patterns: the property each reads.
export function p1({ /*O*/name }: Opts): string { return name; }
export function p2({ /*O*/name }: Opts = { /*O*/name: "d" }): string { return name; }
export function p3({ /*O*/name: x = "d", sub: { /*O*/name: y } = { /*O*/name: "s" } }: Partial<Opts> = {}): string { return x + y; }
export function p4({ /*O*/name }: Opts | { /*L2=*/name: string; other: 1 }): string { return name; }
export const p5 = ([{ /*O*/name }]: Opts[]): string => name;
export const p6 = ({ "/*O*/name": z }: Opts): string => z;
[o].forEach(({ /*O*/name }) => name);
for (const { /*O*/name } of [o]) log({ name });
export function p7(): void {
  const { /*O*/name } = maybe || ({} as Partial<Opts>);
  const { list: [{ /*O*/name: first }] = [{ /*O*/name: "f" }] } = o;
  let into: string | undefined;
  let name2: string;
  ({ /*O*/name: into } = o);
  ({ /*O*/name: into = "d" } = o);
  ({ sub: { /*O*/name: into } = { /*O*/name: "x" } } = full);
  [{ /*O*/name: into }] = [o];
  for ({ /*O*/name: name2 } of [o]) log([name, first, into, name2]);
  { let name: string; ({ /*O*/name } = o); ({ /*O*/name = "d" } = o); any(name); }
}
export const { make: made = () => ({ /*O*/name: "m" }) } = o;
export const { name: loose2 } = loose;
void v;
`

// satisfiesFixture is contextualFixture's part a TypeScript before 4.9 does not parse.
const satisfiesFixture = `
export const sat = { /*O*/name: "a" } satisfies Opts;
export const sats = [{ /*O*/name: "a" }] satisfies (Opts | undefined)[];
export const satc = { deep: { /*O*/name: "a" } } as const satisfies { deep: Opts };
`

// contextualJSX is the same of a component's properties.
const contextualJSX = `import { Opts } from "./c.js";
declare global { namespace JSX { interface Element {} interface IntrinsicElements { p: { title?: string; name?: string } } interface ElementAttributesProperty { props: {} } } }
export declare function One(p: Opts): JSX.Element;
export declare function Two(p: Opts | { size: 3; other: string }): JSX.Element;
export declare function Gen<T extends Opts>(p: T): JSX.Element;
export declare function Nest(p: { opts?: Opts; all?: Opts[] }): JSX.Element;
export declare class Cls { constructor(p: Partial<Opts>); props: Partial<Opts>; }
export const all = [<One /*O*/name="a" />, <Two /*O*/name="a" />, <Gen /*O*/name="a" />, <Cls /*O*/name="a" />, <Nest opts={{ /*O*/name: "a" }} all={[{ /*O*/name: "b" }]} />,
  <One {...{ /*O*/name: "a" }} />, <p title="x" name="y" />];
`

var contextualMark = regexp.MustCompile(`/\*(\w+)(=?)\*/`)

// marked are the places of text's marks by what each says, as "line:col" of the name after it; a
// declaration's own (=) apart, under its mark with "=".
func marked(text string) map[string][]string {
	out := map[string][]string{}
	for i, line := range strings.Split(text, "\n") {
		for _, m := range contextualMark.FindAllStringSubmatchIndex(line, -1) {
			k := line[m[2]:m[3]] + line[m[4]:m[5]]
			out[k] = append(out[k], fmt.Sprintf("%d:%d", i+1, m[1]+1))
		}
	}
	return out
}

// A property an object literal, a component's attribute or a pattern names is the one TypeScript
// resolves it to, whatever the type it is asked for through; a literal nothing asks a type of names
// nobody's. Every name in the fixtures is either marked with whose it is or must be no one's.
func TestTSHostFactsContextualProperties(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsContextualProperties)
}

func testTSHostFactsContextualProperties(t *testing.T, dir, _ string) {
	major, minor := compilerOf(t, dir)
	text := contextualFixture
	if major > 4 || major == 4 && minor >= 9 {
		text += satisfiesFixture
	}
	if major < 4 {
		text = strings.ReplaceAll(text, "??=", "=")
	}
	// The mark inside a string is no comment: the name takes its place.
	quoted := regexp.MustCompile(`"/\*(\w+)\*/name"`)
	files := map[string]string{"src/c.ts": text, "src/j.tsx": contextualJSX}
	write(t, dir, map[string]string{
		"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"jsx":"preserve"},"include":["src"]}`,
	})
	marks := map[string]map[string][]string{}
	for name, body := range files {
		var lines []string
		for _, line := range strings.Split(body, "\n") {
			// "/*O*/name" as /*O*/"name": the reference is the text between the quotes, so its column
			// is one past the mark.
			lines = append(lines, quoted.ReplaceAllString(line, `/*$1*/"name"`))
		}
		body = strings.Join(lines, "\n")
		m := marked(body)
		for k, at := range m {
			for i, p := range at {
				var l, c int
				fmt.Sscanf(p, "%d:%d", &l, &c)
				if lines[l-1][c-1] == '"' {
					m[k][i] = fmt.Sprintf("%d:%d", l, c+1)
				}
			}
		}
		marks[name] = m
		write(t, dir, map[string]string{name: body})
	}
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.extract(ctx, dir, "src/c.ts", "src/j.tsx")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("a fixture that compiles: %s %+v", d.Message, d.Location)
	}
	got := decodeFacts(t, res)
	const m = "ts . . . `src/c`/"
	syms := map[string]string{"O": m + "Opts#name.", "A": m + "A#name.", "B": m + "B#name.", "L": m + "Lit#name."}
	for file := range files {
		f := got[file]
		if f == nil {
			t.Fatalf("no facts of %s", file)
		}
		for mark, sym := range syms {
			var at []string
			for _, r := range f.Refs {
				if r.To != sym {
					continue
				}
				at = append(at, fmt.Sprintf("%d:%d", r.Span.Start.Line, r.Span.Start.Col))
				if r.Grade != 0 {
					t.Errorf("%s:%d: a use of %s graded %s", file, r.Span.Start.Line, sym, r.Grade)
				}
			}
			want := marks[file][mark]
			lines := strings.Split(files[file], "\n")
			for _, p := range want {
				if !slices.Contains(at, p) {
					t.Errorf("%s:%s: no use of %s: %s", file, p, sym, lineAt(lines, p))
				}
			}
			for _, p := range at {
				if !slices.Contains(want, p) {
					t.Errorf("%s:%s: a use of %s it is not: %s", file, p, sym, lineAt(lines, p))
				}
			}
		}
	}
}

func lineAt(lines []string, at string) string {
	var l, c int
	fmt.Sscanf(at, "%d:%d", &l, &c)
	return strings.TrimSpace(lines[l-1])
}
