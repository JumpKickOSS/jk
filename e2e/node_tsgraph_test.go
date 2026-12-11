package e2e

import (
	"fmt"
	"path/filepath"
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
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "total")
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
