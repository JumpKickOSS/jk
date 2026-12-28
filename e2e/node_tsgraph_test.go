package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tsGraphFiles is a TypeScript package on the seed's TypeScript 6 (allowJs, a plain JavaScript
// consumer beside the TypeScript): an interface method a class implements, an exported function
// re-exported under its name and another, imported by name, by default and through a namespace,
// a string-keyed access that names no symbol, a local that shadows the export.
var tsGraphFiles = map[string]string{
	"tsconfig.json": `{
  "compilerOptions": { "strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": [], "allowJs": true, "noEmit": true },
  "include": ["src"]
}
`,
	"src/shapes.ts": `/** A shape that has an area. */
export interface Shape {
  area(): number;
}

export class Square implements Shape {
  constructor(private readonly side: number) {}
  area(): number {
    return this.side * this.side;
  }
}

export function total(shapes: Shape[]): number {
  let sum = Number(process.env.SHAPES_BASE ?? 0);
  for (const s of shapes) sum += s.area();
  return sum;
}

export default function describe(s: Shape): string {
  return "area " + s.area();
}
`,
	"src/env.d.ts": `declare const process: { env: Record<string, string | undefined> };
`,
	"src/index.ts": `export { total, Square } from "./shapes.js";
export { total as sum } from "./shapes.js";
`,
	"src/use.ts": `import show, { Square, total } from "./shapes.js";
import * as shapes from "./shapes.js";
import { sum } from "./index.js";

const table: Record<string, number> = { total: 1 };

export function run(): string {
  const all = shapes.total([new Square(2)]) + sum([]);
  return show(new shapes.Square(3)) + total([]) + all + table["total"];
}

export function shadow(): number {
  const total = 5;
  return total;
}
`,
	"src/keys.ts": `export interface Counter {
  count: number;
}

export function read(c: Counter): number {
  return c.count + c["count"];
}
`,
	"src/legacy.js": `import { total } from "./shapes.js";

export function legacy(list) {
  return total(list);
}
`,
}

// tsGraphProject is tsHostProject with tsGraphFiles for its sources.
func tsGraphProject(t *testing.T, seed, name string) string {
	t.Helper()
	dir := tsHostProject(t, seed, name, 1, false)
	for p, body := range tsGraphFiles {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	return dir
}

// The exact tier of a TypeScript package comes from its workspace's warm host (graph.worker),
// after the build that started it: the uses of an export through its re-exports, a namespace and
// a plain JavaScript consumer are bound, the shadowing local and the string key are not among them,
// a JavaScript file nothing checks says so, and the syntactic tier's environment anchor stays,
// held by the exact declaration.
func TestNodeTSGraphExact(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "shapes")
	writeFile(t, filepath.Join(dir, "src", "short.ts"), "export const origin = \"o\";\nexport function pack(n: number) {\n  return { n, origin };\n}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	// A const read through a shorthand property is an exact use of it (a rename writes the
	// property and the value apart).
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "origin")
	var shorthand []string
	for _, rec := range recs {
		if rec["type"] == "graph-site" && rec["file"] == "src/short.ts" && fmt.Sprint(rec["line"]) == "3" {
			shorthand = append(shorthand, fmt.Sprintf("%v %v", rec["target"], rec["grade"]))
		}
	}
	if !slices.Contains(shorthand, "ts . . . `src/short`/origin. bound") {
		t.Errorf("usages of a const read through { origin }: %v\n%v", shorthand, recs)
	}
	_, recs = jsonlRecords(t, e, dir, 0, "code", "usages", "total")
	const total = "ts . . . `src/shapes`/total()."
	sites := map[string]string{} // file:line:col -> grade, of the sites of total()
	var sum map[string]any
	for _, rec := range recs {
		switch rec["type"] {
		case "graph-site":
			if rec["target"] == total {
				sites[fmt.Sprintf("%v:%v:%v", rec["file"], rec["line"], rec["col"])] = fmt.Sprint(rec["grade"])
			}
		case "graph-usages":
			sum = rec
		}
	}
	for site, grade := range map[string]string{
		"src/use.ts:8:22":    "bound",    // shapes.total, through the namespace
		"src/use.ts:8:47":    "bound",    // sum, re-exported under another name
		"src/use.ts:9:39":    "bound",    // total, imported by name
		"src/legacy.js:4:10": "bound",    // the JavaScript consumer
		"src/index.ts:2:19":  "inferred", // the re-export's new name
	} {
		if sites[site] != grade {
			t.Errorf("site %s of total() is %q, want %q; sites: %v", site, sites[site], grade, sites)
		}
	}
	for site := range sites {
		if strings.HasPrefix(site, "src/use.ts:13:") || strings.HasPrefix(site, "src/use.ts:14:") || strings.HasPrefix(site, "src/use.ts:9:6") {
			t.Errorf("%s (the shadowing local or the string key) is a use of total(): %v", site, sites)
		}
	}
	if sum == nil || sum["tier"] == "syntactic" {
		t.Errorf("the answer is not from the exact tier: %v\n%s", sum, e.jkdLogTail())
	}
	if !strings.Contains(e.jkdLogTail(), "tshost: extract .:") {
		t.Errorf("jkd's log has no exact pass on the host:\n%s", e.jkdLogTail())
	}

	// node_modules is no member's sources: the compiler's own declarations are not in the graph.
	if r := e.jk(dir, "code", "find", "createProgram"); strings.Contains(r.stdout, "node_modules") {
		t.Errorf("the graph walked node_modules: %s", r)
	}
	r := e.jk(dir, "code", "usages", "Shape.area")
	if r.code != 0 || !strings.Contains(r.stdout, "src/shapes.total()  src/shapes.ts:15") || !strings.Contains(r.stdout, "src/shapes.describe()  src/shapes.ts:20") {
		t.Errorf("usages of the interface method: %s", r)
	}
	r = e.jk(dir, "code", "usages", "env:SHAPES_BASE")
	if r.code != 0 || !strings.Contains(r.stdout, "src/shapes.total()  src/shapes.ts:14") {
		t.Errorf("the environment anchor is not held by the exact declaration: %s", r)
	}
}

// checksOf is how many checks jkd's log has of the workspace named ws.
func checksOf(checks []tsHostCheck, ws string) int {
	n := 0
	for _, c := range checks {
		if c.workspace == ws {
			n++
		}
	}
	return n
}

// jk code rename and MCP rename on a TypeScript package, edits from the host's exact facts, kept
// only once the host's check of the edited tree passes and the graph after it has the new name at
// every planned site: the cases of the old engine's rename tests that TypeScript has.
func TestNodeTSRename(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	built := func(t *testing.T, name string) string {
		t.Helper()
		dir := tsGraphProject(t, seed, name)
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		e.tsHostLogWith(1)
		return dir
	}
	src := func(t *testing.T, dir, p string) string {
		t.Helper()
		return read(t, filepath.Join(dir, filepath.FromSlash(p)))
	}
	has := func(t *testing.T, dir, p string, want, not []string) {
		t.Helper()
		s := src(t, dir, p)
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s lacks %q:\n%s", p, w, s)
			}
		}
		for _, w := range not {
			if strings.Contains(s, w) {
				t.Errorf("%s still has %q:\n%s", p, w, s)
			}
		}
	}

	t.Run("an export through its re-exports, a namespace, a JavaScript consumer; the shadowing local and the string key stay", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "exported")
		_, before := e.tsHostLog()
		r := e.jk(dir, "code", "rename", "src/shapes.total", "sumAreas")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed src/shapes.total to sumAreas: 8 edits in 4 files") ||
			!strings.Contains(e.proven(r.stdout), "Checked by JumpKick: the project type-checks: the TypeScript host checked again the ") ||
			!strings.Contains(r.stdout, "Nothing is left: the compiler finds no use of the old name") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		// The host proved the edited tree from its program before: no build checked it.
		if _, after := e.tsHostLog(); checksOf(after, "exported") != checksOf(before, "exported") {
			t.Errorf("the edited tree was checked %d times besides the proof", checksOf(after, "exported")-checksOf(before, "exported"))
		}
		has(t, dir, "src/shapes.ts", []string{"export function sumAreas(shapes: Shape[])"}, []string{"total"})
		has(t, dir, "src/index.ts", []string{`export { sumAreas, Square } from "./shapes.js";`, `export { sumAreas as sum } from "./shapes.js";`}, nil)
		has(t, dir, "src/use.ts", []string{
			`import show, { Square, sumAreas } from "./shapes.js";`,
			`import { sum } from "./index.js";`,
			"shapes.sumAreas([new Square(2)]) + sum([])",
			"sumAreas([]) + all",
			`const table: Record<string, number> = { total: 1 };`, `table["total"]`,
			"const total = 5;\n  return total;",
		}, nil)
		has(t, dir, "src/legacy.js", []string{`import { sumAreas } from "./shapes.js";`, "return sumAreas(list);"}, []string{"total"})
	})

	t.Run("a method written in a string: listed, applied with also and proven", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := tsGraphProject(t, seed, "instring")
		writeFile(t, filepath.Join(dir, "src", "label.ts"), "export const label = `Square.area() is side * side`;\nexport const word = \"area\";\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "Square.area", "size")
		t.Logf("rename (%d bytes):\n%s", len(r.stdout), r.stdout)
		if r.code != 0 || !containsInOrder(r.stdout, "Renamed Square.area to size:", "In strings, not edited (1):", "  c1 string src/label.ts:1",
			"Checked by JumpKick:", "Not done: the strings listed above still spell the old name; apply them with --also strings (or ids).") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		r = e.jk(dir, "code", "rename", "Square.area", "size", "--also", "c1")
		if r.code != 0 || !containsInOrder(r.stdout, "Applied c1 of the rename of Square.area to size; build #", " passed.", "The tests ran, as strings were edited") {
			t.Fatalf("also=c1: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/label.ts", []string{"`Square.size() is side * side`", `"area"`}, nil)
	})

	t.Run("a method named in a README beside a configuration key holding its name: the key is no mention", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := tsGraphProject(t, seed, "prosekey")
		writeFile(t, filepath.Join(dir, "README.md"), proseKeyReadme("Square", "area"))
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "Square.area", "size")
		t.Logf("rename (%d bytes):\n%s", len(r.stdout), r.stdout)
		if r.code != 0 || !strings.Contains(r.stdout, "Left as written: 1 mention in a comment or doc (c1: README.md:6); --also comments renames it.") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		r = e.jk(dir, "code", "rename", "Square.area", "size", "--also", "comments")
		if r.code != 0 || !strings.Contains(r.stdout, "Applied c1") {
			t.Fatalf("also=comments: %s\n%s", r, e.jkdLogTail())
		}
		checkProseKey(t, src(t, dir, "README.md"), "Square", "area", "size")
	})

	t.Run("a module moved: its importers' specifiers, as written, in one call, proven by the host; then its directory over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "moved")
		writeFile(t, filepath.Join(dir, "NOTES.md"), "The shapes live in src/shapes.ts.\n")
		r := e.jk(dir, "code", "rename", "file:src/shapes.ts", "src/geo/shapes.ts")
		if r.code != 0 || !strings.Contains(r.stdout, "Moved src/shapes.ts to src/geo/shapes.ts: 5 edits in 3 files.") ||
			!strings.Contains(r.stdout, "Checked by JumpKick: every import (") || !strings.Contains(e.proven(r.stdout), ") resolves as before, and the project type-checks: the TypeScript host checked again the ") ||
			!strings.Contains(r.stdout, "c1 text NOTES.md:1") {
			t.Fatalf("move: %s\n%s", r, e.jkdLogTail())
		}
		if _, err := os.Stat(filepath.Join(dir, "src", "shapes.ts")); err == nil {
			t.Error("src/shapes.ts is still there")
		}
		has(t, dir, "src/geo/shapes.ts", []string{"export function total(shapes: Shape[])"}, nil)
		has(t, dir, "src/index.ts", []string{`export { total, Square } from "./geo/shapes.js";`, `export { total as sum } from "./geo/shapes.js";`}, nil)
		has(t, dir, "src/use.ts", []string{`import show, { Square, total } from "./geo/shapes.js";`, `import * as shapes from "./geo/shapes.js";`}, nil)
		has(t, dir, "src/legacy.js", []string{`import { total } from "./geo/shapes.js";`}, nil)

		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("rename", map[string]any{"address": "file:src/geo/", "to": "src/shapes/", "dir": dir, "check": false})
		if isErr || !strings.Contains(out, "Moved src/geo to src/shapes (1 file): 5 edits in 3 files.") {
			t.Fatalf("directory move: %v\n%s", isErr, out)
		}
		has(t, dir, "src/use.ts", []string{`import * as shapes from "./shapes/shapes.js";`}, nil)
		if _, err := os.Stat(filepath.Join(dir, "src", "geo")); err == nil {
			t.Error("src/geo is still there")
		}
	})

	t.Run("a method through an interface, its implementation and the calls through it, over MCP", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "iface")
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		out, isErr := c.tool("rename", map[string]any{"address": "Shape.area", "to": "surface", "dir": dir, "check": false})
		if isErr || !strings.Contains(out, "Renamed Shape.area to surface: 4 edits in 1 file") || !strings.Contains(out, "surface (override)") || !strings.Contains(out, "Checked by JumpKick") {
			t.Fatalf("rename: %v\n%s", isErr, out)
		}
		has(t, dir, "src/shapes.ts", []string{"  surface(): number;", "  surface(): number {", "sum += s.surface();", `"area " + s.surface()`}, []string{"area()"})
	})

	t.Run("a method and a function calling themselves: the calls in their own bodies are renamed, and the check passes", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := tsGraphProject(t, seed, "self")
		writeFile(t, filepath.Join(dir, "src", "chain.ts"), `export class Link {
  next?: Link;
  depth(n: number): number {
    if (n <= 0) return 0;
    const other: Link = new Link();
    const later = () => this.depth(n - 2);
    return this.depth(n - 1) + other.depth(n - 1) + (this.next ? this.next.depth(n) : 0) + later();
  }
}

export function count(n: number): number {
  return n <= 0 ? 0 : 1 + count(n - 1);
}

export const deep = new Link().depth(3) + count(2);
`)
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		e.tsHostLogWith(1)
		r := e.jk(dir, "code", "rename", "Link.depth", "levels")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed Link.depth to levels: 6 edits in 1 file") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		r = e.jk(dir, "code", "rename", "src/chain.count", "tally")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed src/chain.count to tally: 3 edits in 1 file") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/chain.ts", []string{"  levels(n: number): number {", "() => this.levels(n - 2)", "this.levels(n - 1) + other.levels(n - 1)",
			"this.next.levels(n)", "export function tally(n: number)", "1 + tally(n - 1)", "new Link().levels(3) + tally(2)"}, []string{"depth", "count"})
	})

	t.Run("a method a Pick key names: the key is an exact use, renamed with the calls in one call", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := tsGraphProject(t, seed, "picked")
		writeFile(t, filepath.Join(dir, "src", "picked.ts"), `export class Col {
  read(): number { return 1; }
}

export const ctx = { read: () => 2 } as Pick<Col, "read">;
export const n = new Col().read() + ctx.read();
`)
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		e.tsHostLogWith(1)
		r := e.jk(dir, "code", "rename", "Col.read", "value")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed Col.read to value: 5 edits in 1 file") || !strings.Contains(r.stdout, "Checked by JumpKick") ||
			strings.Contains(r.stdout, "by name only") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/picked.ts", []string{"  value(): number {", `{ value: () => 2 } as Pick<Col, "value">`, "new Col().value() + ctx.value()"}, []string{"read"})
	})

	t.Run("a default export: the importer's own name stays", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "default")
		r := e.jk(dir, "code", "rename", "describe", "explain")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed describe to explain") {
			t.Fatalf("rename: %s", r)
		}
		has(t, dir, "src/shapes.ts", []string{"export default function explain(s: Shape)"}, []string{"describe"})
		has(t, dir, "src/use.ts", []string{`import show, {`, "return show(new shapes.Square(3))"}, nil)
	})

	t.Run("a property read by a string key, which the compiler resolves: an exact use, renamed with the others", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "keyed")
		r := e.jk(dir, "code", "rename", "Counter.count", "amount")
		if r.code != 0 || !containsInOrder(e.proven(r.stdout), "Renamed Counter.count to amount:",
			"Checked by JumpKick: the project type-checks: the TypeScript host checked again the ", "Nothing is left") ||
			strings.Contains(r.stdout, "by name only") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/keys.ts", []string{"  amount: number;", `return c.amount + c["amount"];`}, []string{"count"})
	})

	t.Run("a property set through a defaulted parameter: its own literals, and no literal of another type", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "literals")
		const others = `export function log(o: { name: string }): string { return o.name; }
export const said = JSON.stringify({ name: "shop" }) + log({ name: "job" });
export const loose = { name: "x" };
`
		writeFile(t, filepath.Join(dir, "src", "user.ts"), `export interface NewUser { name?: string }
export function create(u: NewUser = {}): string { return u.name ?? ""; }
export const ann = create({ name: "ann" });
`+others)
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "NewUser.name", "fullName")
		if r.code != 0 || !strings.Contains(r.stdout, "Renamed NewUser.name to fullName: 3 edits in 1 file") || strings.Contains(r.stdout, "Edited by name only") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/user.ts", []string{"{ fullName?: string }", "u.fullName ??", `create({ fullName: "ann" })`, others}, nil)

		// A property written in place is the type's, whose rename it needs; nor is it unused.
		writeFile(t, filepath.Join(dir, "src", "levels.ts"), "export interface Level { rank: number; [more: string]: unknown }\nexport const levels: Record<string, Partial<Level>> = {\n  low: { rank: 1 },\n};\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		if r := e.jk(dir, "code", "rename", "levels.low.rank", "place"); r.code == 0 || !strings.Contains(r.stderr, "src/levels.ts:3) sets Level.rank by its name, so it has no name of its own; rename that: jk code rename Level.rank place.") {
			t.Errorf("rename of a property written in place: %s", r)
		}
		if r := e.jk(dir, "code", "delete", "levels.low.rank"); r.code == 0 || !strings.Contains(r.stderr, "it sets Level.rank") {
			t.Errorf("delete of a property written in place: %s", r)
		}
	})

	t.Run("a property: the constructor's and the setter's parameters assigned to it go with it; one only compared stays, said", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "assigned")
		writeFile(t, filepath.Join(dir, "src", "account.ts"), `export class Account {
  private owner: string;
  constructor(owner: string, readonly limit: number) {
    this.owner = owner;
  }
  setOwner(owner: string): void {
    this.owner = owner;
  }
  ownedBy(owner: string): boolean {
    return this.owner === owner;
  }
}
`)
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "Account.owner", "holder")
		t.Logf("rename Account.owner:\n%s", r.stdout)
		if r.code != 0 || !containsInOrder(e.proven(r.stdout), "Renamed Account.owner to holder:", "owner -> holder (parameters of ", ", assigned to it)",
			"Left as they are: owner in Account.ownedBy", "(not assigned to the field)",
			"Checked by JumpKick: the project type-checks: the TypeScript host checked again the ",
			"Nothing is left: the compiler finds no use of the old name, and no string or comment writes it as one. ",
			"Still spelled owner (2 places, first letter in either case), none a use of Account.owner: src/account.ts:9,10 (another declaration, a parameter of Account.ownedBy",
			" Not searched: names built at run time, files jk does not read.") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/account.ts", []string{"constructor(holder: string", "    this.holder = holder;", "setOwner(holder: string)", "ownedBy(owner: string)", "this.holder === owner"},
			[]string{"this.owner"})
	})

	t.Run("a shorthand property and a shorthand pattern: renaming the value or the property writes the two apart, and the other keeps its name", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := built(t, "puns")
		const opts = `export interface Opts { origin: string; n: number }
export const origin = "o";
export function typed(n: number): Opts { return { n, origin }; }
export function loose(n: number) { return { n, origin }; }
export function unpack(o: Opts): string { const { origin } = o; return origin; }
`
		writeFile(t, filepath.Join(dir, "src", "opts.ts"), opts)
		// An untyped consumer, which no checker reads, and a typed one: both read the property
		// loose's object has.
		writeFile(t, filepath.Join(dir, "src", "consume.js"), "import { loose } from \"./opts.js\";\nexport function read() { return loose(1).origin; }\n")
		writeFile(t, filepath.Join(dir, "src", "reads.ts"), "import { loose } from \"./opts.js\";\nexport const got: string = loose(1).origin;\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "src/opts.origin", "source")
		t.Logf("rename src/opts.origin:\n%s", r.stdout)
		if r.code != 0 || !containsInOrder(e.proven(r.stdout), "Renamed src/opts.origin to source: 3 edits in 1 file (1 declaration, 2 uses)",
			"Checked by JumpKick: the project type-checks: the TypeScript host checked again the ") || strings.Contains(r.stdout, "by name only") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/opts.ts", []string{`export const source = "o";`, "return { n, origin: source }; }\nexport function loose(n: number) { return { n, origin: source }; }",
			"const { origin } = o; return origin;"}, []string{"{ n, source }"})
		has(t, dir, "src/consume.js", []string{"return loose(1).origin;"}, nil)
		has(t, dir, "src/reads.ts", []string{"loose(1).origin;"}, nil)

		r = e.jk(dir, "code", "rename", "Opts.origin", "start")
		t.Logf("rename Opts.origin:\n%s", r.stdout)
		// loose's object fits Opts, but no type names it: its property and the consumers' reads of it
		// are leads, not edited.
		if r.code != 0 || !containsInOrder(e.proven(r.stdout), "Renamed Opts.origin to start: 3 edits in 1 file (1 declaration, 2 uses)",
			"Matched by name only, not edited (3):", "c1 inferred src/consume.js:2", "c2 inferred src/opts.ts:4", "c3 inferred src/reads.ts:2",
			"Checked by JumpKick: the project type-checks: the TypeScript host checked again the ") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/opts.ts", []string{"export interface Opts { start: string; n: number }", "return { n, start: source }; }",
			"export function loose(n: number) { return { n, origin: source }; }", "const { start: origin } = o; return origin;"}, nil)
		has(t, dir, "src/consume.js", []string{"return loose(1).origin;"}, nil)

		// An object literal's own property declared at its shorthand, in a checked file and in a
		// JavaScript file nothing checks: the property side, written { label: tag }.
		writeFile(t, filepath.Join(dir, "src", "lits.ts"), "const tag = \"t\";\nexport const lit = { tag };\nexport const shown: string = lit.tag;\n")
		writeFile(t, filepath.Join(dir, "src", "jlits.js"), "const tag = \"t\";\nexport const jlit = { tag };\nexport function shown() { return jlit.tag; }\n")
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		for _, c := range []struct{ address, file, want, wantUse string }{
			{"src/lits.lit.tag", "src/lits.ts", "export const lit = { label: tag };", "lit.label;"},
			{"src/jlits.jlit.tag", "src/jlits.js", "export const jlit = { label: tag };", ""},
		} {
			r := e.jk(dir, "code", "rename", c.address, "label")
			t.Logf("rename %s:\n%s", c.address, r.stdout)
			if r.code != 0 || !strings.Contains(r.stdout, "Renamed "+c.address+" to label:") {
				t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
			}
			want := []string{c.want, `const tag = "t";`}
			if c.wantUse != "" {
				want = append(want, c.wantUse)
			}
			has(t, dir, c.file, want, []string{"tag: label", "{ label }"})
		}
	})

	t.Run("with no type-check step, the host's proof type-checks the change all the same", func(t *testing.T) {
		_ = e.sub(t) // its directory is removed once jkd's late writes there are done
		dir := tsGraphProject(t, seed, "unchecked")
		pj := filepath.Join(dir, "package.json")
		writeFile(t, pj, strings.Replace(read(t, pj), `"scripts": { "typecheck": "tsc --noEmit" },`, "", 1))
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
		}
		r := e.jk(dir, "code", "rename", "Counter.count", "amount")
		if r.code != 0 || !strings.Contains(e.proven(r.stdout), ": the TypeScript host checked again the ") {
			t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, "src/keys.ts", []string{`return c.amount + c["amount"];`}, []string{"count"})
	})
}

// Exact facts landing on a TypeScript member keep the routes a mount in another file puts under
// its prefix (the syntactic tier's mount and route facts, joined in the linker): the router's
// file and the mounting file are both exact, and the route answers under the prefix, held by the
// exact declaration.
func TestNodeTSGraphKeepsMountedRoutes(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "mounted", 1, false)
	writeFile(t, filepath.Join(dir, "tsconfig.json"), `{
  "compilerOptions": { "strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": [], "noEmit": true },
  "include": ["src", "types"]
}
`)
	for p, body := range map[string]string{
		"types/express.d.ts": `declare module "express" {
  export interface IRouter {
    get(path: string, handler: () => void): void;
  }
  export function Router(): IRouter;
  export interface Application {
    use(path: string, router: IRouter): void;
  }
  export default function express(): Application;
}
`,
		"src/orders.ts": "import { Router } from \"express\";\n\nconst r = Router();\nr.get(\"/:id\", () => {});\nexport default r;\n",
		"src/app.ts":    "import express from \"express\";\nimport orders from \"./orders.js\";\n\nconst app = express();\napp.use(\"/api\", orders);\n",
	} {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), body)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "route:GET /api/{id}")
	sum := recordsOf(recs, "graph-usages")
	if targets, _ := sum0(sum)["targets"].([]any); len(targets) != 1 {
		t.Fatalf("the mounted route: %v\n%s", sum, e.jkdLogTail())
	}
	if !strings.Contains(e.jkdLogTail(), "tshost: extract .:") {
		t.Fatalf("no exact pass ran:\n%s", e.jkdLogTail())
	}
	// Both files have exact facts: an answer over them is exact.
	_, recs = jsonlRecords(t, e, dir, 0, "code", "usages", "src/orders.r")
	if s := recordsOf(recs, "graph-usages"); len(s) != 1 || s[0]["tier"] != "exact" {
		t.Errorf("the router's file is not exact: %v", s)
	}
	if r := e.jk(dir, "code", "usages", "route:GET /{id}"); strings.Contains(r.stdout, "orders.ts") {
		t.Errorf("the route answers without its prefix too: %s", r)
	}
}

// sum0 is the one summary record of recs' graph-usages, or none.
func sum0(sum []map[string]any) map[string]any {
	if len(sum) != 1 {
		return nil
	}
	return sum[0]
}

// A file of the member that its tsconfig.json does not include (a script under tools/, a
// declaration file beside the configuration) is read in an inferred program, as an editor reads
// it: its uses of the project's exports are bound sites and the answer over them is complete.
func TestNodeTSGraphLooseFiles(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "loose", 2, false)
	writeFile(t, filepath.Join(dir, "tools", "report.ts"), "import { f1 } from \"../src/m1.js\";\n\nconsole.log(f1(2));\ndeclare const console: { log(x: unknown): void };\n")
	writeFile(t, filepath.Join(dir, "globals.d.ts"), "import type { f0 } from \"./src/m0.js\";\nexport type F0 = typeof f0;\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "f1")
	sites := map[string]string{}
	for _, rec := range recordsOf(recs, "graph-site") {
		sites[fmt.Sprintf("%v:%v", rec["file"], rec["line"])] = fmt.Sprint(rec["grade"])
	}
	sum := recordsOf(recs, "graph-usages")
	if len(sum) != 1 || sum[0]["tier"] != "exact" || sum[0]["complete"] != true || sites["tools/report.ts:3"] != "bound" {
		t.Errorf("usages f1 with a loose script: %v\nsites %v\n%s", sum, sites, e.jkdLogTail())
	}
	if r := e.jk(dir, "code", "usages", "f0"); r.code != 0 || !strings.Contains(r.stdout, "globals.d.ts:2") {
		t.Errorf("jk code usages f0 with a loose declaration file: %s", r)
	}
}
