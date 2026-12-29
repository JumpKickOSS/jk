package nodepack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// factsFixture is a TypeScript package with the shapes a rename must get right: an interface
// method implemented by a class, an exported function re-exported (under its name and another),
// imported by name, by default and through a namespace, a string-keyed access that names no
// symbol, a local that shadows an export, a hole in an array pattern, and a plain JavaScript
// consumer the compiler does not check.
var factsFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[],"allowJs":true,"outDir":"dist"},"include":["src"]}`,
	"src/shapes.ts": `/** A shape that has an area. Measured in units. */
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
  let sum = 0;
  for (const s of shapes) sum += s.area();
  return sum;
}

export default function describe(s: Shape): string {
  return "area " + s.area();
}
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
	"src/holes.ts": "export const [, second] = [1, 2];\n",
	"src/legacy.js": `import { total } from "./shapes.js";
import * as m from "./shapes.js";

export function legacy(list) {
  return total(list) + m.total(list);
}
`,
}

const (
	symShapes = "ts . . . `src/shapes`/"
	symUse    = "ts . . . `src/use`/"
	symIndex  = "ts . . . `src/index`/"
	symLegacy = "ts . . . `src/legacy`/"
	symShort  = "ts . . . `src/short`/"
)

// extract asks the host for the exact facts of files under the project at dir (its workspace
// root and member both dir).
func (h *tsHost) extract(ctx context.Context, dir string, files ...string) (protocol.ExtractResult, error) {
	return h.extractHeld(ctx, dir, nil, files...)
}

// extractHeld is extract naming the fragments jkd holds (ExtractParams.Held).
func (h *tsHost) extractHeld(ctx context.Context, dir string, held []string, files ...string) (protocol.ExtractResult, error) {
	return h.extractBased(ctx, dir, held, nil, files...)
}

// extractBased is extractHeld naming also what each held fragment was read under
// (ExtractParams.HeldBases).
func (h *tsHost) extractBased(ctx context.Context, dir string, held []string, bases []protocol.HeldBasis, files ...string) (protocol.ExtractResult, error) {
	h.n++
	exec := "x" + fmt.Sprint(h.n)
	var res protocol.ExtractResult
	err := h.conn.Call(ctx, "worker/extract", protocol.WorkerExtractParams{Exec: exec, Cwd: dir,
		ExtractParams: protocol.ExtractParams{Root: dir, Member: ".", Tier: "exact", Files: files, Held: held, HeldBases: bases}}, &res)
	// The fragments come first in fragments events, as jkd takes them (pack.worker.extract).
	var streamed []json.RawMessage
	h.mu.Lock()
	for _, ev := range h.events[exec] {
		if ev.Type == protocol.WevFragments {
			streamed = append(streamed, ev.Fragments...)
		}
	}
	h.parts = len(h.events[exec])
	h.mu.Unlock()
	if len(streamed) > 0 {
		res.Fragments = append(streamed, res.Fragments...)
	}
	return res, err
}

// digests are the SHA-256 digests (hex, sorted) of raw fragments, as jkd names what it holds.
func digests(raw []json.RawMessage) []string {
	var out []string
	for _, r := range raw {
		sum := sha256.Sum256(r)
		out = append(out, hex.EncodeToString(sum[:]))
	}
	slices.Sort(out)
	return out
}

// A fragment jkd holds is answered by its digest; one that changed, and one jkd does not hold,
// with its bytes. Both compilers: the digest is of the text the shared extractor writes.
func TestTSHostFactsByDigest(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsByDigest)
}

func testTSHostFactsByDigest(t *testing.T, dir, _ string) {
	write(t, dir, factsFixture)
	files := []string{"src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	first, err := h.extract(ctx, dir, files...)
	if err != nil || len(first.Fragments) != len(files) || len(first.Same) != 0 {
		t.Fatalf("the first pass: %d fragments, %d by digest, %v", len(first.Fragments), len(first.Same), err)
	}
	held := digests(first.Fragments)
	again, err := h.extractHeld(ctx, dir, held, files...)
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(slices.Values(again.Same)); len(again.Fragments) != 0 || !slices.Equal(got, held) {
		t.Fatalf("all held: %d fragments, by digest %v, want %v", len(again.Fragments), got, held)
	}
	// use.ts, which nothing imports, edited; legacy.js's fragment not held.
	appendFile(t, filepath.Join(dir, "src", "use.ts"), "export const more = 1;\n")
	legacy := digests(first.Fragments[3:4])[0]
	edited, err := h.extractHeld(ctx, dir, slices.DeleteFunc(slices.Clone(held), func(d string) bool { return d == legacy }), files...)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeFacts(t, edited)
	if len(edited.Fragments) != 2 || got["src/use.ts"] == nil || got["src/legacy.js"] == nil || len(edited.Same) != 2 {
		t.Errorf("after an edit: %d fragments (%v), %d by digest", len(edited.Fragments), slices.Collect(maps.Keys(got)), len(edited.Same))
	}
	if declOf(got["src/use.ts"], symUse+"more.") == nil {
		t.Error("the edit's declaration is missing")
	}
}

func decodeFacts(t *testing.T, res protocol.ExtractResult) map[string]*graph.Fragment {
	t.Helper()
	out := map[string]*graph.Fragment{}
	for _, raw := range res.Fragments {
		f, err := graphwire.Decode(raw)
		if err != nil {
			t.Fatalf("fragment: %v\n%s", err, raw)
		}
		out[f.Files[0].Path] = f
	}
	return out
}

// refAt is the references of f to sym, as "rel@line:col grade".
func refsTo(f *graph.Fragment, sym string) []string {
	var out []string
	for _, r := range f.Refs {
		if r.To == sym {
			g := ""
			if r.Grade != 0 {
				g = " " + r.Grade.String()
			}
			out = append(out, fmt.Sprintf("%s@%d:%d%s", r.Rel, r.Span.Start.Line, r.Span.Start.Col, g))
		}
	}
	slices.Sort(out)
	return out
}

func declOf(f *graph.Fragment, sym string) *graph.Decl {
	for i := range f.Decls {
		if f.Decls[i].Symbol == sym {
			return &f.Decls[i]
		}
	}
	return nil
}

// The host's exact facts on a TypeScript 6 project: declarations under the ids the syntactic tier
// gives them, references resolved through aliases to the declaration, calls, overrides between a
// class's method and its interface's, the shadowing local apart, a string key and the local names
// of renamed or default imports as leads only, and an unchecked JavaScript file graded so.
func TestTSHostFacts(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFacts)
}

// tsCompilers are the seed's fixtures by compiler: the JavaScript API of old and new releases, and
// the native compiler through its own API, whose modules and functions 7.0 and 7.1 name apart. A
// facts test runs on each, since each lacks something another has. TestTSHostFactsNewestReleases
// runs the same over the newest release of every minor, from the registry.
var tsCompilers = []struct{ name, fixture, version string }{
	{"ts3.9", "ts39", "typescript 3.9"},
	{"ts4.7", "ts47", "typescript 4.7"},
	{"ts4.9", "ts49", "typescript 4.9"},
	{"ts5.3", "ts53", "typescript 5.3"},
	{"ts5.9", "ts59", "typescript 5.9"},
	{"ts6", "ts6", "typescript 6."},
	{"ts7.0", "ts70", "typescript 7.0"},
	{"ts7", "ts", "typescript 7."},
}

// forEachCompiler runs test on a project of each seeded compiler, the version its facts name.
func forEachCompiler(t *testing.T, test func(t *testing.T, dir, version string)) {
	for _, c := range tsCompilers {
		t.Run(c.name, func(t *testing.T) { test(t, seededProject(t, c.fixture, 1, false), c.version) })
	}
}

// compilerOf is the major and minor version of the TypeScript the project at dir installed.
func compilerOf(t *testing.T, dir string) (major, minor int) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "node_modules", "typescript", "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct{ Version string }
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscanf(p.Version, "%d.%d", &major, &minor); err != nil {
		t.Fatalf("version %q: %v", p.Version, err)
	}
	return major, minor
}

// configFor is a test's tsconfig.json as the TypeScript installed in dir can read it: before 4.7
// there is no NodeNext, and 3.9's newest target is ES2020.
func configFor(t *testing.T, dir, text string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "typescript", "package.json")); err != nil {
		return text
	}
	if major, minor := compilerOf(t, dir); major > 4 || major == 4 && minor >= 7 {
		return text
	}
	return strings.NewReplacer(`"module":"NodeNext"`, `"module":"ES2020"`, `"moduleResolution":"NodeNext"`, `"moduleResolution":"node"`,
		`"target":"ES2022"`, `"target":"ES2020"`).Replace(text)
}

// shortFixture is a shorthand property reading a const, its object of a declared type, a shorthand
// pattern reading that type's property into a local, and a property whose name is empty, which has
// no symbol of its own (one with an empty name once failed the member's whole pass).
var shortFixture = map[string]string{"src/short.ts": `export const origin = "o";
export interface Opts { n: number; origin: string }
export function pack(n: number): Opts {
  return { n, origin };
}
export function unpack(o: Opts): string {
  const { origin } = o;
  return origin;
}
export const lit = { origin };
export const tree = { "": { under: 1 }, named: 2 };
`}

func testTSHostFacts(t *testing.T, dir, version string) {
	write(t, dir, factsFixture)
	write(t, dir, shortFixture)
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.extract(ctx, dir, "package.json", "src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js", "src/holes.ts", "src/short.ts", "src/missing.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
	}
	frags := decodeFacts(t, res)
	if got := slices.Sorted(mapKeys(frags)); !slices.Equal(got, []string{"src/holes.ts", "src/index.ts", "src/legacy.js", "src/shapes.ts", "src/short.ts", "src/use.ts"}) {
		t.Fatalf("fragments for %q", got)
	}
	shapes, use, index, legacy := frags["src/shapes.ts"], frags["src/use.ts"], frags["src/index.ts"], frags["src/legacy.js"]
	for _, f := range frags {
		if f.Tier != graph.Exact || !strings.HasPrefix(f.Version, version) {
			t.Errorf("%s: tier %v version %q", f.Unit, f.Tier, f.Version)
		}
		b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f.Files[0].Path)))
		if f.Files[0].Digest != graph.Digest(b) {
			t.Errorf("%s: digest %s, want the content's", f.Unit, f.Files[0].Digest)
		}
	}

	for _, c := range []struct{ sym, kind, sub, vis string }{
		{symShapes + "Shape#", "interface", "", "public"},
		{symShapes + "Shape#area().", "method", "type-member", "public"},
		{symShapes + "Square#", "type", "class", "public"},
		{symShapes + "Square#area().", "method", "", "public"},
		{symShapes + "Square#side.", "property", "parameter-property", "private"},
		{symShapes + "Square#constructor().", "constructor", "", "public"},
		{symShapes + "total().", "function", "", "public"},
		{symShapes + "describe().", "function", "", "public"},
	} {
		d := declOf(shapes, c.sym)
		if d == nil {
			t.Errorf("no declaration %s", c.sym)
			continue
		}
		if string(d.Kind) != c.kind || d.Subkind != c.sub || d.Visibility != c.vis {
			t.Errorf("%s: %s/%s %s, want %s/%s %s", c.sym, d.Kind, d.Subkind, d.Visibility, c.kind, c.sub, c.vis)
		}
	}
	if d := declOf(shapes, symShapes+"Shape#"); d == nil || d.Doc != "A shape that has an area." || d.Span != graph.SpanOn(2, 18, 23) {
		t.Errorf("Shape: %+v", d)
	}
	// A hole in an array pattern declares nothing; the name after it does (a local: the id scheme
	// names no destructured binding).
	if ds := frags["src/holes.ts"].Decls; len(ds) != 1 || ds[0].Name != "second" {
		t.Errorf("the declarations around the hole: %+v", ds)
	}
	if d := declOf(use, symUse+"run()."); d == nil || d.Signature != "export function run(): string" {
		t.Errorf("run: %+v", d)
	}

	// The class's method overrides the interface's; a call through the interface binds to it.
	if got := refsTo(shapes, symShapes+"Shape#area()."); !slices.Equal(got, []string{"call@15:36", "call@20:22", "overrides@8:3"}) {
		t.Errorf("uses of Shape.area in shapes.ts: %q", got)
	}
	if got := refsTo(shapes, symShapes+"Shape#"); !slices.Equal(got, []string{"implements@6:32", "type@13:31", "type@19:37"}) {
		t.Errorf("uses of Shape in shapes.ts: %q", got)
	}
	// Re-exports name what they export; the other name of a renamed re-export is a lead.
	if got := refsTo(index, symShapes+"total()."); !slices.Equal(got, []string{"exports@1:10", "exports@2:10", "exports@2:19 inferred"}) {
		t.Errorf("total in index.ts: %q", got)
	}
	if got := refsTo(index, symShapes); !slices.Equal(got, []string{"exports@1:32", "exports@2:31"}) {
		t.Errorf("modules index.ts re-exports from: %q", got)
	}
	// Imported by name, through the namespace and through the re-export under another name: all
	// bind to the one declaration. The shadowing local is another symbol.
	if got := refsTo(use, symShapes+"total()."); !slices.Equal(got, []string{"call@8:22", "call@8:47", "call@9:39", "import@1:24", "import@3:10"}) {
		t.Errorf("total in use.ts: %q", got)
	}
	if got := refsTo(use, symShapes+"describe()."); !slices.Equal(got, []string{"call@9:10", "import@1:8"}) {
		t.Errorf("the default import's uses: %q", got)
	}
	for _, r := range use.Refs {
		if r.Span.Start.Line >= 13 && strings.HasPrefix(r.To, symShapes) {
			t.Errorf("the shadowing local's use binds to %s at %v", r.To, r.Span)
		}
	}
	if d := declOf(use, symUse+"table."); d == nil || d.Visibility != "private" {
		t.Errorf("table: %+v", d)
	}
	for _, r := range use.Refs {
		if r.Span.Start.Line == 9 && r.Span.Start.Col > 60 && r.To == symShapes+"total()." {
			t.Errorf("the string key binds to total(): %+v", r)
		}
	}

	// A shorthand property reads its value and sets the property of its contextual type; a
	// shorthand pattern reads the property and declares the local: each exact (a rename writes
	// the two apart).
	short := frags["src/short.ts"]
	if got := refsTo(short, symShort+"origin."); !slices.Equal(got, []string{"read@10:22", "read@4:15"}) {
		t.Errorf("the const read through { origin }: %q", got)
	}
	if got := refsTo(short, symShort+"Opts#origin."); !slices.Equal(got, []string{"read@7:11", "write@4:15"}) {
		t.Errorf("the property { origin } sets and const { origin } = o reads: %q", got)
	}
	local := ""
	for _, d := range short.Decls {
		if d.Name == "origin" && d.Span.Start.Line == 7 {
			local = fmt.Sprintf("%s@%d:%d", d.Kind, d.Span.Start.Line, d.Span.Start.Col)
		}
	}
	if local == "" || !strings.HasPrefix(local, "variable@7:11") && !strings.HasPrefix(local, "constant@7:11") {
		t.Errorf("the local const { origin } = o declares: %q", local)
	}
	// An untyped literal's own shorthand property is a property (a rename of it renames the
	// property side), though one name with the const it reads.
	own := ""
	for _, d := range short.Decls {
		if d.Name == "origin" && d.Span.Start.Line == 10 {
			own = fmt.Sprintf("%s@%d:%d", d.Kind, d.Span.Start.Line, d.Span.Start.Col)
		}
	}
	if own != "property@10:22" {
		t.Errorf("the property { origin } declares: %q (%+v)", own, short.Decls)
	}

	// The unchecked JavaScript consumer: the call through the import is bound, the property
	// access a lead, and the file carries the gap that says why.
	if got := refsTo(legacy, symShapes+"total()."); !slices.Equal(got, []string{"call@5:10", "call@5:26 inferred", "import@1:10"}) {
		t.Errorf("total in legacy.js: %q", got)
	}
	if g := legacy.Files[0].Gaps; len(g) != 1 || !strings.Contains(g[0].Why, "plain JavaScript the compiler does not check") {
		t.Errorf("legacy.js gaps: %+v", g)
	}
	if d := declOf(legacy, symLegacy+"legacy()."); d == nil {
		t.Errorf("legacy() not declared")
	}
	if shapes.Files[0].Gaps != nil || use.Files[0].Gaps != nil {
		t.Errorf("a TypeScript file has gaps")
	}
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// A component's props are set by the attributes of its uses: each names the property of the props'
// type, spelled whole, with no value, and through an intersection as a framework's JSX types make.
func TestTSHostFactsJSXAttributes(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		write(t, dir, map[string]string{
			"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","jsx":"preserve","types":[],"noEmit":true},"include":["src"]}`,
			"src/badge.tsx": `declare global {
  namespace JSX {
    type Element = object;
    interface IntrinsicAttributes { key?: string }
    interface IntrinsicElements { b: { title?: string } }
  }
}
export interface BadgeProps { kind: string; dim?: boolean }
export function Badge(props: BadgeProps) {
  return <b title={props.kind} />;
}
`,
			"src/page.tsx": `import { Badge } from "./badge.js";
export const one = () => <Badge kind="ok" dim key="a" />;
export const two = () => <Badge kind={"no"}></Badge>;
`,
		})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "package.json", "src/badge.tsx", "src/page.tsx")
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Diagnostics) > 0 {
			t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
		}
		frags := decodeFacts(t, res)
		const props = "ts . . . `src/badge`/BadgeProps#"
		if got := refsTo(frags["src/page.tsx"], props+"kind."); !slices.Equal(got, []string{"write@2:33", "write@3:33"}) {
			t.Errorf("uses of kind: %q", got)
		}
		if got := refsTo(frags["src/page.tsx"], props+"dim."); !slices.Equal(got, []string{"write@2:43"}) {
			t.Errorf("uses of dim: %q", got)
		}
		if got := refsTo(frags["src/badge.tsx"], props+"kind."); !slices.Equal(got, []string{"read@10:26"}) {
			t.Errorf("uses of kind in the component: %q", got)
		}
	})
}

// A prop whose type is written in the component's parameter is the component's own: declared,
// read, and set by the attributes of other files, as one of a named type is. Alone, beside a named
// type, within a wrapper, and on an arrow function. A name in a body or a default value stays local.
func TestTSHostFactsInlineProps(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		write(t, dir, map[string]string{
			"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","jsx":"preserve","types":[],"noEmit":true},"include":["src"]}`,
			"src/badge.tsx": `declare global {
  namespace JSX {
    type Element = object;
    interface IntrinsicAttributes { key?: string }
    interface IntrinsicElements { b: { title?: string } }
  }
}
export interface Base { dim?: boolean }
type Wrapped<T> = T & { children?: object };
export function Badge(props: { kind: string }) {
  return <b title={props.kind} />;
}
export function Both(props: Base & { mark: string }) {
  return <b title={props.mark} />;
}
export const Arrow = (props: Wrapped<{ tone: string }>) => <b title={props.tone} />;
export function taken({ size }: { size: number }, more = { extra: 1 }) {
  const inner = (p: { deep: number }) => p.deep;
  return size + more.extra + inner({ deep: 1 });
}
`,
			"src/page.tsx": `import { Arrow, Badge, Both, taken } from "./badge.js";
export const one = () => <Badge kind="ok" />;
export const two = () => <Both dim mark="m" />;
export const three = () => <Arrow tone="t" />;
export const four = taken({ size: 4 });
`,
		})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "package.json", "src/badge.tsx", "src/page.tsx")
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Diagnostics) > 0 {
			t.Fatalf("diagnostics on a project that compiles: %+v", res.Diagnostics)
		}
		frags := decodeFacts(t, res)
		badge, page := frags["src/badge.tsx"], frags["src/page.tsx"]
		const mod = "ts . . . `src/badge`/"
		for _, c := range []struct {
			sym       string
			line      int
			own, uses []string
		}{
			{"Badge().(props)kind.", 10, []string{"read@11:26"}, []string{"write@2:33"}},
			{"Both().(props)mark.", 13, []string{"read@14:26"}, []string{"write@3:36"}},
			{"Arrow.(props)tone.", 16, []string{"read@16:76"}, []string{"write@4:35"}},
			{"taken().(0)size.", 17, []string{"read@17:25"}, []string{"write@5:29"}},
		} {
			if d := declOf(badge, mod+c.sym); d == nil || d.Span.Start.Line != c.line || d.Kind != graph.KindProperty {
				t.Errorf("%s: declared as %+v", c.sym, d)
			}
			if got := refsTo(badge, mod+c.sym); !slices.Equal(got, c.own) {
				t.Errorf("uses of %s in its file: %q, want %q", c.sym, got, c.own)
			}
			if got := refsTo(page, mod+c.sym); !slices.Equal(got, c.uses) {
				t.Errorf("uses of %s in the page: %q, want %q", c.sym, got, c.uses)
			}
		}
		for _, d := range badge.Decls {
			if (d.Name == "deep" || d.Name == "extra") && !strings.HasPrefix(d.Symbol, "local ") {
				t.Errorf("%s is %s, want a local", d.Name, d.Symbol)
			}
		}
	})
}

// The compiler's errors in a file come back as located diagnostics (the graph then counts the
// file's facts partial); a file the compiler checks through // @ts-check is exact like
// TypeScript; a pass after an edit answers the edited content.
func TestTSHostFactsDiagnosticsAndEdits(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsDiagnosticsAndEdits)
}

func testTSHostFactsDiagnosticsAndEdits(t *testing.T, dir, _ string) {
	write(t, dir, factsFixture)
	write(t, dir, map[string]string{"src/checked.js": "// @ts-check\nimport { total } from \"./shapes.js\";\n\nexport const n = total([]);\n"})
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := h.extract(ctx, dir, "src/checked.js")
	if err != nil {
		t.Fatal(err)
	}
	f := decodeFacts(t, res)["src/checked.js"]
	if f == nil || f.Files[0].Gaps != nil {
		t.Fatalf("a checked JavaScript file: %+v", f)
	}
	appendFile(t, filepath.Join(dir, "src", "use.ts"), "export const bad: number = \"x\";\n")
	res, err = h.extract(ctx, dir, "src/use.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Location == nil || *res.Diagnostics[0].Location != (protocol.Location{File: "src/use.ts", Line: 16, Col: 14}) {
		t.Fatalf("diagnostics: %+v %+v", res.Diagnostics, res.Diagnostics[0].Location)
	}
	if d := declOf(decodeFacts(t, res)["src/use.ts"], symUse+"bad."); d == nil {
		t.Fatal("the edit's declaration is missing")
	}
}

// A pass's errors are the check's: a JSDoc link the check never resolves ({@link Long.compare},
// an instance method named as a static one) is resolved by the pass to bind it, and the compiler
// then records an error tsc does not report; asked after the walk, the file's errors carried it.
// Asked cold (no check before) and after a check, the pass reports none, as the check does; the
// native compiler's too.
func TestTSHostFactsErrorsAreTheChecks(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsErrorsAreTheChecks)
}

func testTSHostFactsErrorsAreTheChecks(t *testing.T, dir, _ string) {
	write(t, dir, map[string]string{"src/long.ts": `export declare class Long {
  compare(other: Long): number;
  /** An alias of {@link Long.compare} */
  comp(other: Long): number;
}
`})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	res, err := h.extract(ctx, dir, "src/long.ts")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("a cold pass: %+v, want none", res.Diagnostics)
	}
	if decodeFacts(t, res)["src/long.ts"] == nil {
		t.Fatal("no facts for src/long.ts")
	}
	// A file outside the program: an answer with no fragments, still a well-formed one.
	if res, err = h.extract(ctx, dir, "none.ts"); err != nil || len(res.Fragments) != 0 {
		t.Fatalf("a file outside the program: %+v %v", res, err)
	}
	r, evs, err := h.check(ctx, dir, `{"op":"check"}`)
	if err != nil || r.Status != "succeeded" || len(diagnosticsOf(evs)) != 0 {
		t.Fatalf("the check: %+v %v %+v", r, err, diagnosticsOf(evs))
	}

	h = startTSHost(t, 512)
	if r, _, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || r.Status != "succeeded" {
		t.Fatalf("the check: %+v %v", r, err)
	}
	if res, err = h.extract(ctx, dir, "src/long.ts"); err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) != 0 {
		t.Errorf("a pass after the check: %+v, want none", res.Diagnostics)
	}
}

// An answer of more fragments than the host writes in one piece (512), and in more than one
// fragments event (a part bounded at 64 KiB here, 8 MiB in a daemon's host: a large project's
// answer passes the framing's 64 MiB line bound, JK-1X0FS), arrives whole: every file's fragment,
// each with the facts it had alone; on either compiler, whose answers go out the same way.
func TestTSHostFactsInPieces(t *testing.T) {
	t.Parallel()
	const n = 1100
	for _, c := range tsCompilers {
		t.Run(c.name, func(t *testing.T) { testTSHostFactsInPieces(t, seededProject(t, c.fixture, n, false), n) })
	}
}

func testTSHostFactsInPieces(t *testing.T, dir string, n int) {
	files := make([]string, n)
	for i := range files {
		files[i] = fmt.Sprintf("src/m%d.ts", i)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512, "JK_TSHOST_PART_BYTES=65536")
	res, err := h.extract(ctx, dir, files...)
	if err != nil {
		t.Fatal(err)
	}
	if h.parts < 2 {
		t.Errorf("the answer came in %d fragments events, want several", h.parts)
	}
	got := decodeFacts(t, res)
	if len(res.Fragments) != n || len(got) != n {
		t.Fatalf("%d fragments for %d files, %d decoded", len(res.Fragments), n, len(got))
	}
	for _, i := range []int{1, 511, 512, 513, 1024, n - 1} {
		want := fmt.Sprintf("ts . . . `src/m%d`/f%d().", i-1, i-1)
		if refs := refsTo(got[fmt.Sprintf("src/m%d.ts", i)], want); len(refs) == 0 {
			t.Errorf("src/m%d.ts names no %s", i, want)
		}
	}
}

// A pass after a check of an unchanged project reads the check's program (its checker has
// resolved every type the pass asks for), and so does a check after a pass; an edit makes a new
// one, which the next pass keeps again. The facts are the same either way. (TypeScript 6 only:
// the native compiler checks as its own tsc, a process apart from the API session facts read.)
func TestTSHostFactsKeepTheChecksProgram(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 1, false)
	write(t, dir, factsFixture)
	files := []string{"src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	check := func(want int) {
		t.Helper()
		if r, _, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || r.Status != "succeeded" {
			t.Fatalf("the check: %+v %v", r, err)
		}
		if checked, _, _ := h.lastChecked(); want >= 0 && checked != want {
			t.Errorf("the check read %d files, want %d", checked, want)
		}
	}
	n := 0
	pass := func(want string) map[string]*graph.Fragment {
		t.Helper()
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		n++
		if got := h.programOf(n); got != want {
			t.Errorf("pass %d read %s, want %s", n, got, want)
		}
		return decodeFacts(t, res)
	}
	check(-1)
	first := pass("the last program")
	check(0)
	appendFile(t, filepath.Join(dir, "src", "use.ts"), "export const more = 1;\n")
	pass("a new program")
	again := pass("the last program")
	if !slices.Equal(refsTo(again["src/use.ts"], symShapes+"total()."), refsTo(first["src/use.ts"], symShapes+"total().")) {
		t.Error("the facts differ")
	}
}

// On the native compiler a pass that finds nothing changed since the last takes a snapshot that
// reads no change, so the compiler keeps the last snapshot's program and checker (its own, apart
// from the check's tsc); an edit makes a new one, which the next pass keeps again.
func TestTSHostFactsNativeKeepsTheLastProgram(t *testing.T) {
	t.Parallel()
	dir := seededProject(t, "ts", 1, false)
	write(t, dir, factsFixture)
	files := []string{"src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js"}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	h := startTSHost(t, 512)
	n := 0
	pass := func(want string) {
		t.Helper()
		if _, err := h.extract(ctx, dir, files...); err != nil {
			t.Fatal(err)
		}
		n++
		if got := h.programOf(n); got != want {
			t.Errorf("pass %d read %s, want %s", n, got, want)
		}
	}
	pass("a new program")
	pass("the last program")
	appendFile(t, filepath.Join(dir, "src", "use.ts"), "export const more = 1;\n")
	pass("a new program")
	pass("the last program")
}

// programOf is the program the host's nth pass read, from its log line: "the last program" or
// "a new program".
func (h *tsHost) programOf(n int) string {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if m := programLine.FindAllStringSubmatch(h.stderr.String(), -1); len(m) >= n {
			return m[n-1][1]
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the host logged no pass %d:\n%s", n, h.stderr.String())
		}
	}
}

var programLine = regexp.MustCompile(`extract \.: \d+ of \d+ files \(\d+ reused, \d+ by digest\), (the last program|a new program)`)

// hangingAPI is a native TypeScript's API whose process never answers: its constructor starts the
// process (as 7.0's and 7.1's do) and every request waits on it until it exits.
const hangingAPI = `import { spawn } from "node:child_process";
import { readSync } from "node:fs";
export const SymbolFlags = {};
export const DiagnosticCategory = {};
export class API {
  constructor() {
    // Like tsc --api, it exits when its input closes (its host gone).
    this.child = spawn(process.execPath, ["-e", "process.stdin.on('end', () => process.exit()); process.stdin.resume()"], { stdio: ["pipe", "pipe", "ignore"] });
    this.child.unref();
  }
  wait() {
    // As the real client reads its pipe: blocked until the process answers, or exits.
    if (process.platform !== "win32") {
      const fd = this.child.stdout._handle.fd;
      this.child.stdout._handle.setBlocking(true);
      if (readSync(fd, Buffer.alloc(1)) === 0) throw new Error("the API process exited");
      throw new Error("an answer");
    }
    const b = new Int32Array(new SharedArrayBuffer(4));
    for (;;) {
      try { process.kill(this.child.pid, 0); } catch { throw new Error("the API process exited"); }
      Atomics.wait(b, 0, 0, 20);
    }
  }
  parseConfigFile() { return this.wait(); }
  updateSnapshot() { return this.wait(); }
  close() { try { this.child.kill(); } catch {} }
}
`

// A native TypeScript whose API stops answering ends the pass within the bound with a warning (the
// member stays syntactic) and never hangs the host: the next pass and other requests are answered.
func TestTSHostFactsNativeAPIThatHangs(t *testing.T) {
	t.Setenv("JK_TSHOST_API_BOUND_MS", "1500")
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"package.json":  `{}`,
		"tsconfig.json": `{}`,
		"a.ts":          "export const a = 1;\n",
		"node_modules/typescript/package.json": `{"name":"typescript","version":"7.0.9","bin":{"tsc":"bin/tsc.js"},"exports":{"./package.json":"./package.json",` +
			`"./unstable/sync":"./sync.mjs","./unstable/ast":"./empty.mjs","./unstable/ast/is":"./empty.mjs","./unstable/ast/scanner":"./empty.mjs"}}`,
		"node_modules/typescript/bin/tsc.js": "process.exit(1);\n",
		"node_modules/typescript/sync.mjs":   hangingAPI,
		"node_modules/typescript/empty.mjs":  "export const SyntaxKind = {};\n",
	})
	h := startTSHost(t, 256)
	for pass := 1; pass <= 2; pass++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		began := time.Now()
		res, err := h.extract(ctx, dir, "a.ts")
		cancel()
		if err != nil || len(res.Fragments) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityWarning ||
			!strings.Contains(res.Diagnostics[0].Message, "TypeScript 7.0.9's compiler API did not answer within 2 s") {
			t.Fatalf("pass %d: %+v %v\n%s", pass, res, err, h.stderr.String())
		}
		if d := time.Since(began); d > 15*time.Second {
			t.Errorf("pass %d took %v", pass, d)
		}
	}
}

// A member without a compiler or a project gets no exact facts and says so quietly; a native
// TypeScript that exports no compiler API (neither 7.0's typescript/unstable/sync nor 7.1's
// typescript/sync) says so in a warning.
func TestTSHostFactsWithoutAnAPI(t *testing.T) {
	t.Parallel()
	h := startTSHost(t, 256)
	ctx := context.Background()
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{}`, "a.ts": "export const a = 1;\n"})
	res, err := h.extract(ctx, dir, "a.ts")
	if err != nil || len(res.Fragments) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityInfo {
		t.Fatalf("no compiler: %+v %v", res, err)
	}
	bare := t.TempDir()
	write(t, bare, map[string]string{
		"package.json":                         `{}`,
		"tsconfig.json":                        `{}`,
		"a.ts":                                 "export const a = 1;\n",
		"node_modules/typescript/package.json": `{"name":"typescript","version":"7.0.0","bin":{"tsc":"bin/tsc.js"},"exports":{"./package.json":"./package.json",".":"./lib/version.cjs"}}`,
		"node_modules/typescript/bin/tsc.js":   "process.exit(1);\n",
	})
	res, err = h.extract(ctx, bare, "a.ts")
	if err != nil || len(res.Fragments) != 0 || len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityWarning ||
		!strings.Contains(res.Diagnostics[0].Message, "TypeScript 7.0.0 exports no compiler API") {
		t.Fatalf("a native TypeScript without an API: %+v %v", res, err)
	}
}

// A pass asked while the host checks waits its turn; a cancelled one is answered as cancelled
// and the host goes on.
func TestTSHostFactsCancel(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 1, false)
	write(t, dir, factsFixture)
	h := startTSHost(t, 512)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.extract(ctx, dir, "src/use.ts"); err == nil {
		t.Fatal("a cancelled pass answered")
	}
	res, err := h.extract(context.Background(), dir, "src/use.ts")
	if err != nil || len(res.Fragments) != 1 {
		t.Fatalf("the pass after a cancel: %+v %v", res, err)
	}
	var raw json.RawMessage = res.Fragments[0]
	if !strings.Contains(string(raw), `"tier":"exact"`) {
		t.Fatalf("%s", raw)
	}
}

// The exact tier declares what the syntactic tier declares under the same ids, so its facts
// replace the syntactic ones by id and a syntactic file's references find exact declarations
// (internal/graph/extract/ids). The exact tier declares more (a parameter property, a
// constructor), never another id for the same name.
func TestTSHostFactsShareTheSyntacticIDs(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsShareTheSyntacticIDs)
}

func testTSHostFactsShareTheSyntacticIDs(t *testing.T, dir, _ string) {
	write(t, dir, factsFixture)
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	files := []string{"src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js"}
	res, err := h.extract(ctx, dir, files...)
	if err != nil {
		t.Fatal(err)
	}
	exact := decodeFacts(t, res)
	compared := 0
	for _, p := range files {
		// The default parse limit counts the parse's own CPU time: a loaded host or -race does
		// not cut it short (a parse cut short declares less).
		o := syntactic.Options{}
		x := syntactic.NewTypeScript(o)
		if strings.HasSuffix(p, ".js") {
			x = syntactic.NewJavaScript(o)
		}
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		syn, err := x.Extract(p, src)
		if err != nil {
			t.Fatal(err)
		}
		if syn.Files[0].Partial {
			t.Fatalf("%s: the syntactic parse stopped early", p)
		}
		byName := map[string]string{} // name span -> exact id
		for _, d := range exact[p].Decls {
			byName[d.Span.String()] = d.Symbol
		}
		for _, d := range syn.Decls {
			if strings.HasPrefix(d.Symbol, "local ") {
				continue
			}
			compared++
			if got, ok := byName[d.Span.String()]; !ok || got != d.Symbol {
				t.Errorf("%s: the syntactic tier declares %s at %s; the exact tier %q", p, d.Symbol, d.Span, got)
			}
		}
	}
	if compared < 12 {
		t.Fatalf("compared %d declarations", compared)
	}
	t.Logf("%d declarations compared", compared)
}

var extractedLine = regexp.MustCompile(`extract \.: (\d+) of \d+ files \((\d+) reused, (\d+) by digest\)`)

// reusedLast is how many fragments the n-th pass the host logged reused, of how many it answered.
func (h *tsHost) reusedLast(n int) (reused, answered int) {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if m := extractedLine.FindAllStringSubmatch(h.stderr.String(), -1); len(m) >= n {
			answered, _ = strconv.Atoi(m[n-1][1])
			reused, _ = strconv.Atoi(m[n-1][2])
			return reused, answered
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the host logged no pass %d:\n%s", n, h.stderr.String())
		}
	}
}

// A pass reuses a file's facts while it is what the last pass read and nothing it imports, directly
// or through other files, exposes something new: all of them when nothing changed; after a new
// export, all but the edited file and the files importing it (whose facts are read again, and
// right); none after a new script, which may declare a global any file's names bind to.
func TestTSHostFactsReuse(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testTSHostFactsReuse)
}

func testTSHostFactsReuse(t *testing.T, dir, _ string) {
	write(t, dir, factsFixture)
	write(t, dir, map[string]string{"src/lone.ts": "export const lone = 1;\n"})
	files := []string{"src/shapes.ts", "src/index.ts", "src/use.ts", "src/legacy.js", "src/lone.ts"}
	h := startTSHost(t, 512)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pass := func(n int) (map[string]*graph.Fragment, int) {
		t.Helper()
		res, err := h.extract(ctx, dir, files...)
		if err != nil {
			t.Fatal(err)
		}
		reused, answered := h.reusedLast(n)
		if answered != len(files) {
			t.Fatalf("pass %d answered %d files", n, answered)
		}
		return decodeFacts(t, res), reused
	}
	first, reused := pass(1)
	if reused != 0 {
		t.Errorf("the first pass reused %d", reused)
	}
	again, reused := pass(2)
	if reused != len(files) {
		t.Errorf("an unchanged project: %d reused, want %d", reused, len(files))
	}
	if !slices.Equal(refsTo(again["src/use.ts"], symShapes+"total()."), refsTo(first["src/use.ts"], symShapes+"total().")) {
		t.Error("a reused fragment differs")
	}

	// A new export above every declaration of shapes.ts: it and the files importing it, directly
	// or through index.ts, are read again.
	shapes := filepath.Join(dir, "src", "shapes.ts")
	b, err := os.ReadFile(shapes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shapes, append([]byte("export const unit = 1;\n"), b...), 0o644); err != nil {
		t.Fatal(err)
	}
	edited, reused := pass(3)
	if reused != 1 {
		t.Errorf("after an edit to shapes.ts: %d reused, want 1 (lone.ts)", reused)
	}
	if d := declOf(edited["src/shapes.ts"], symShapes+"total()."); d == nil || d.Span.Start.Line != 14 {
		t.Errorf("total() after the edit: %+v", d)
	}
	if got := refsTo(edited["src/use.ts"], symShapes+"total()."); !slices.Equal(got, refsTo(first["src/use.ts"], symShapes+"total().")) {
		t.Errorf("use.ts's uses of total() after the edit: %v", got)
	}

	write(t, dir, map[string]string{"src/globals.d.ts": "declare const G: number;\n"})
	if _, reused = pass(4); reused != 0 {
		t.Errorf("after a new script: %d reused, want 0", reused)
	}
	if _, reused = pass(5); reused != len(files) {
		t.Errorf("unchanged again: %d reused, want %d", reused, len(files))
	}

	// Other options: everything is read again.
	cfg := filepath.Join(dir, "tsconfig.json")
	b, err = os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(b), `"strict":true`, `"strict":true,"noUnusedLocals":true`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, reused = pass(6); reused != 0 {
		t.Errorf("after a change of options: %d reused, want 0", reused)
	}
}

// A pass whose compiler throws (TypeScript 6 overflows its stack on an import chain of about
// 12,000 modules, as tsc does on the same project) answers an error of one line saying what threw
// and where, so jkd counts the pass failed and says why, rather than an answer with no facts and
// a stack trace as a diagnostic, which read as a pass that landed (JK-1X0FS). The host lives on.
// The function named differs by platform (TestTSHostThrowSite holds the recorded stacks).
func TestTSHostFactsCompilerThatThrows(t *testing.T) {
	t.Parallel()
	const n = 13000
	dir := seededProject(t, "ts6", n, false)
	h := startTSHost(t, 1024)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for i := range 2 {
		_, err := h.extract(ctx, dir, "src/m0.ts", fmt.Sprintf("src/m%d.ts", n-1))
		var re *rpc.Error
		if !errors.As(err, &re) {
			t.Fatalf("pass %d: %v, want the host's error", i, err)
		}
		const want = "compiler failed on this project (RangeError: Maximum call stack size exceeded in "
		if !strings.HasPrefix(re.Message, "TypeScript 6.") || !strings.Contains(re.Message, want) ||
			!strings.Contains(re.Message, "`tsc --noEmit` there shows whether it fails on its own") || strings.Contains(re.Message, "\n") {
			t.Fatalf("pass %d: %q", i, re.Message)
		}
	}
	if !strings.Contains(h.stderr.String(), "extract .: failed after") {
		t.Errorf("the host logged no failure:\n%s", h.stderr.String())
	}
}

// Where a pass threw decides whose failure it is, by the frames' files, on every platform: inside
// the project's TypeScript package the compiler's, in the host's own files the host's. Recorded
// stacks: a stack overflow surfaces in TypeScript's parser on Linux and in String.replace under
// its path functions on Windows (gate integ6), with native and Node frames passed over.
func TestTSHostThrowSite(t *testing.T) {
	t.Parallel()
	node := needNodeOnPath(t)
	script, err := writeTSHost(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const (
		winTS   = `C:\Users\ada\AppData\Local\Temp\jkrw-5f7ad\28\TEMPOR~1\TestTSHostFactsCompilerThatThrows4073198102\001\proj\node_modules\typescript`
		winHost = `C:\Users\ada\.jk\cache\packs\node\tshost\0123456789abcdef`
		linTS   = "/var/tmp/orch/p/pchain/node_modules/typescript"
		linHost = "/home/u/.jk/cache/packs/node/tshost/0123456789abcdef"
	)
	cases := []struct {
		name, stack, ts, host string
		compiler              bool
		fn                    string
	}{
		{"windows: String.replace under TypeScript's path functions", `RangeError: Maximum call stack size exceeded
    at String.replace (<anonymous>)
    at Object.toFileNameLowerCase [as getCanonicalFileName] (` + winTS + `\lib\typescript.js:3375:46)
    at getCanonicalFileName (` + winTS + `\lib\typescript.js:129467:17)
    at toPath (` + winTS + `\lib\typescript.js:9002:10)
    at resolveModuleName (` + winTS + `\lib\typescript.js:45049:47)`, winTS, winHost, true, "Object.toFileNameLowerCase"},
		{"windows: the parser", `RangeError: Maximum call stack size exceeded
    at parseMemberExpressionRest (` + winTS + `\lib\typescript.js:36992:37)`, winTS, winHost, true, "parseMemberExpressionRest"},
		{"windows: the root spelled in another case and with slashes", `RangeError: Maximum call stack size exceeded
    at String.replace (<anonymous>)
    at toPath (` + winTS + `\lib\typescript.js:9002:10)`, strings.ReplaceAll(strings.ToLower(winTS), `\`, "/"), winHost, true, "toPath"},
		{"linux: the parser", `RangeError: Maximum call stack size exceeded
    at createIdentifier (` + linTS + `/lib/typescript.js:34107:28)
    at parseIdentifier (` + linTS + `/lib/typescript.js:34146:12)`, linTS, linHost, true, "createIdentifier"},
		{"linux: TypeScript's statSync", `RangeError: Maximum call stack size exceeded
    at statSync (` + linTS + `/lib/typescript.js:8412:22)`, linTS, linHost, true, "statSync"},
		{"linux: Node's own frames first", `RangeError: Maximum call stack size exceeded
    at Object.statSync (node:fs:1658:25)
    at fileSystemEntryExists (` + linTS + `/lib/typescript.js:8615:20)`, linTS, linHost, true, "fileSystemEntryExists"},
		{"the host's own code", `TypeError: Cannot read properties of undefined (reading 'kind')
    at walk (` + linHost + `/facts.cjs:410:12)
    at facts (` + linHost + `/facts.cjs:120:5)
    at extract (` + linHost + `/host.cjs:805:15)`, linTS, linHost, false, "walk"},
		{"the host's own code calling TypeScript", `TypeError: x is not a function
    at Array.map (<anonymous>)
    at facts (` + winHost + `\facts.cjs:120:5)
    at getTypeAtLocation (` + winTS + `\lib\typescript.js:1:1)`, winTS, winHost, false, "facts"},
		{"no frame with a file", "RangeError: Maximum call stack size exceeded\n    at String.replace (<anonymous>)", linTS, linHost, false, "String.replace"},
		{"no compiler", "Error: boom\n    at walk (" + linHost + "/facts.cjs:1:1)", "", linHost, false, "walk"},
	}
	type in struct{ Stack, TS, Host string }
	var ins []in
	for _, c := range cases {
		ins = append(ins, in{c.stack, c.ts, c.host})
	}
	b, err := json.Marshal(ins)
	if err != nil {
		t.Fatal(err)
	}
	facts := filepath.Join(filepath.Dir(script), "facts.cjs")
	cmd := exec.Command(node, "-e", `const { throwSite } = require(process.argv[1]);
let s = ''; process.stdin.on('data', (d) => (s += d)).on('end', () =>
  console.log(JSON.stringify(JSON.parse(s).map((c) => throwSite(c.Stack, c.TS, c.Host)))));`, facts)
	cmd.Stdin = strings.NewReader(string(b))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got []struct {
		Compiler bool
		Fn       string
	}
	if err := json.Unmarshal(out, &got); err != nil || len(got) != len(cases) {
		t.Fatalf("%s: %v", out, err)
	}
	for i, c := range cases {
		if got[i].Compiler != c.compiler || got[i].Fn != c.fn {
			t.Errorf("%s: compiler %v in %q, want %v in %q", c.name, got[i].Compiler, got[i].Fn, c.compiler, c.fn)
		}
	}
}

// A file of the member is read where an editor reads it: in the member's project, in a project
// it references (a solution's), in the nearest project that includes it, else in an inferred
// program (the member's loose files, with the nearest configuration's resolution; JavaScript
// read, not checked). Each one's uses of the project's symbols are bound; only a file no program
// can read (a component without its tooling) keeps the syntactic tier's facts.
func TestTSHostFactsOutsideTheProject(t *testing.T) {
	t.Parallel()
	const greet = "ts . . . `src/lib`/greet()."
	opts := `"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[]`
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  map[string]string // file -> its uses of greet; "" a fragment with none
		gaps  []string          // files whose fragment carries a gap
	}{
		{
			name: "a solution: the member's project references the one that includes the sources",
			files: map[string]string{
				"tsconfig.json":     `{"compilerOptions":{` + opts + `},"files":[],"references":[{"path":"./tsconfig.app.json"}]}`,
				"tsconfig.app.json": `{"compilerOptions":{` + opts + `,"composite":true},"include":["src"]}`,
			},
			want: map[string]string{"src/lib.ts": "", "src/main.ts": "call@2:1 import@1:10"},
		},
		{
			name: "loose files: a script, a declaration file and a configuration in JavaScript",
			files: map[string]string{
				"tools/gen.ts":      "import { greet } from \"../src/lib.js\";\ngreet(\"gen\");\n",
				"globals.d.ts":      "import type { greet } from \"./src/lib.js\";\nexport type Greet = typeof greet;\n",
				"scripts/build.mjs": "import { greet } from \"../src/lib.js\";\ngreet(\"build\");\n",
			},
			want: map[string]string{"src/lib.ts": "", "src/main.ts": "call@2:1 import@1:10", "tools/gen.ts": "call@2:1 import@1:10", "globals.d.ts": "import@1:15 type@2:28", "scripts/build.mjs": "call@2:1 import@1:10"},
			gaps: []string{"scripts/build.mjs"},
		},
		{
			name: "a nested project no one references",
			files: map[string]string{
				"sub/tsconfig.json": `{"compilerOptions":{` + opts + `},"include":["*.ts"]}`,
				"sub/x.ts":          "import { greet } from \"../src/lib.js\";\ngreet(\"x\");\n",
			},
			want: map[string]string{"src/lib.ts": "", "sub/x.ts": "call@2:1 import@1:10"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := seededProject(t, "ts6", 1, false)
			files := map[string]string{
				"src/lib.ts":  "export function greet(name: string): string {\n  return \"hi \" + name;\n}\n",
				"src/main.ts": "import { greet } from \"./lib.js\";\ngreet(\"main\");\n",
				"Widget.vue":  "<script setup lang=\"ts\">\nimport { greet } from \"./src/lib.js\";\ngreet(\"widget\");\n</script>\n",
			}
			maps.Copy(files, tc.files)
			write(t, dir, files)
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			asked := slices.Sorted(maps.Keys(tc.want))
			res, err := h.extract(ctx, dir, append(asked, "Widget.vue")...)
			if err != nil {
				t.Fatal(err)
			}
			// The component no program reads is named, and nothing else is said.
			if len(res.Diagnostics) != 1 || !strings.Contains(res.Diagnostics[0].Message, "1 of 1 Vue components of . keep syntactic facts") {
				t.Errorf("diagnostics: %+v", res.Diagnostics)
			}
			frags := decodeFacts(t, res)
			for f, want := range tc.want {
				frag := frags[f]
				if frag == nil {
					t.Errorf("%s: not read", f)
					continue
				}
				if got := strings.Join(refsTo(frag, greet), " "); got != want {
					t.Errorf("%s: uses of greet %q, want %q", f, got, want)
				}
				if gap := len(frag.Files[0].Gaps) > 0; gap != slices.Contains(tc.gaps, f) {
					t.Errorf("%s: gaps %+v", f, frag.Files[0].Gaps)
				}
			}
			if len(frags) != len(tc.want) {
				t.Errorf("read %v, want %v", slices.Sorted(maps.Keys(frags)), asked)
			}
			// The next pass reads the same from the programs it kept.
			again, err := h.extract(ctx, dir, asked...)
			if err != nil || len(again.Fragments) != len(res.Fragments) {
				t.Errorf("the next pass: %d fragments, %v; want %d", len(again.Fragments), err, len(res.Fragments))
			}
		})
	}
}

// What a mock's factory gives is followed through variables, functions called or passed by name,
// spreads, assignments and vi.hoisted, for each call that mocks; a read off the object is a use too.
// Where it cannot be, the module's exports may be used there.
func TestTSHostFactsMockForms(t *testing.T) {
	t.Parallel()
	const head = `declare const vi: { mock(p: unknown, f?: unknown): void; doMock(p: unknown, f?: unknown): void; hoisted<T>(f: () => T): T; fn(f?: unknown): any; importActual<T>(p: string): Promise<T> };
declare const jest: { mock(p: string, f?: unknown): void; doMock(p: string, f?: unknown): void; unstable_mockModule(p: string, f: unknown): void; requireActual(p: string): object };
`
	forms := []struct {
		name, src string
		want      []string // the uses of fm, by its lines from the third
	}{
		{"a variable", "vi.mock(\"./money.js\", () => {\n  const m = { fm: vi.fn() };\n  m.fm.mock = 1;\n  return m;\n});", []string{"read@5", "write@4"}},
		{"a variable outside the factory", "const mm = { fm: 1 };\njest.doMock(\"./money.js\", () => mm);", []string{"write@3"}},
		{"set by name", "vi.doMock(\"./money.js\", () => {\n  const m: any = {};\n  m.fm = 1;\n  return m;\n});", []string{"write@5"}},
		{"a function by name", "function make() { return { fm: 1 }; }\njest.unstable_mockModule(\"./money.js\", make);", []string{"write@3"}},
		{"an arrow by name", "const make = async () => ({ fm: 1 });\nvi.mock(\"./money.js\", make);", []string{"write@3"}},
		{"a function called", "const make = () => ({ fm: 1 });\nvi.mock(\"./money.js\", () => ({ ...make() }));", []string{"write@3"}},
		{"hoisted", "const h = vi.hoisted(() => ({ m: { fm: 1 } }));\nvi.mock(\"./money.js\", () => h.m);", []string{"write@3"}},
		{"hoisted, taken apart", "const { m } = vi.hoisted(() => ({ m: { fm: 1 } }));\nvi.mock(\"./money.js\", () => m);", []string{"write@3"}},
		{"the module's own beside it", "vi.mock(\"./money.js\", async (orig: () => Promise<object>) => {\n  const real = await orig();\n  return Object.assign({}, real, cond ? { fm: 1 } : { other: 2 });\n});\ndeclare const cond: boolean;", []string{"write@5"}},
		{"another file's factory", "import { make } from \"./make.js\";\nvi.mock(\"./money.js\", make);", []string{"may-use@4"}},
		{"a computed object", "vi.mock(\"./money.js\", () => new Proxy({}, {}));", []string{"may-use@3"}},
		{"the module's own alone", "jest.mock(\"./money.js\", () => ({ ...jest.requireActual(\"./money.js\") }));", nil},
		{"options", "vi.mock(\"./money.js\", { spy: true });", nil},
		{"an object that mocks nothing", "const m = { fm: 1 };\nvi.mock(\"./money.js\", () => ({ other: m }));", nil},
	}
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		files := map[string]string{
			"tsconfig.json": configFor(t, dir, `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[]},"include":["src"]}`),
			"src/money.ts":  "export function fm(n: number): string { return `${n}`; }\nexport function other() {}\nexport default fm;\n",
			"src/make.ts":   "export const make = () => ({ fm: 1 });\n",
			// What stands beside the module, for a test that mocks it with no factory.
			"src/__mocks__/money.ts": "export const fm = () => \"x\";\nconst fake = () => fm();\nexport { fake as other };\n",
		}
		asked := []string{"src/money.ts", "src/make.ts", "src/__mocks__/money.ts"}
		for i, f := range forms {
			name := fmt.Sprintf("src/f%d.test.ts", i)
			files[name] = head + f.src + "\nexport {};\n"
			asked = append(asked, name)
		}
		write(t, dir, files)
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, append(asked, "tsconfig.json")...)
		if err != nil {
			t.Fatal(err)
		}
		frags := decodeFacts(t, res)
		syms := map[string]string{}
		for _, d := range frags["src/money.ts"].Decls {
			syms[d.Name] = d.Symbol
		}
		lines := func(file, sym string) []string {
			var out []string
			for _, r := range frags[file].Refs {
				if r.To == sym && (r.Rel != graph.RelMayUse || r.Context == graph.MayStandIn) {
					out = append(out, fmt.Sprintf("%s@%d", r.Rel, r.Span.Start.Line))
				}
			}
			slices.Sort(out)
			return out
		}
		for i, f := range forms {
			if got := lines(fmt.Sprintf("src/f%d.test.ts", i), syms["fm"]); !slices.Equal(got, f.want) {
				t.Errorf("%s: %q, want %q", f.name, got, f.want)
			}
		}
		if got := lines("src/__mocks__/money.ts", syms["fm"]); !slices.Equal(got, []string{"overrides@1"}) {
			t.Errorf("__mocks__'s export: %q", got)
		}
		if got := lines("src/__mocks__/money.ts", syms["other"]); !slices.Equal(got, []string{"exports@3"}) {
			t.Errorf("__mocks__'s export of another name: %q", got)
		}
	})
}

// The keys of what a mock's factory returns are the mocked module's exports, whether or not the file
// imports the module: a rename of one renames them. A key of another object is not, nor of a mock of
// another module, nor default.
func TestTSHostFactsMocks(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		const mocks = `declare const vi: { mock(p: unknown, f?: unknown): void; fn(): any };
declare const jest: { mock(p: string, f?: () => unknown): void };
import { money } from "./use.js";
vi.mock("./money.js", () => ({ fm: () => "x", default: 1 }));
vi.mock("./money.js", async (orig: () => Promise<object>) => ({ ...(await orig()), fm: vi.fn() }));
jest.mock("./money.js", () => { return { "fm": 1, other: { fm: 2 } }; });
vi.mock("./use.js", () => ({ fm: 1 }));
vi.mock("./gone.js", () => ({ fm: 1 }));
vi.fn(); export const free = { fm: money };
`
		write(t, dir, map[string]string{
			"tsconfig.json": configFor(t, dir, `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[]},"include":["src"]}`),
			"src/money.ts":  "export function fm(n: number): string { return `${n}`; }\nexport default fm;\n",
			"src/use.ts":    "import { fm } from \"./money.js\";\nexport const money = fm(1);\n",
			"src/a.test.ts": mocks})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		sym := ""
		facts := func() []string {
			t.Helper()
			res, err := h.extract(ctx, dir, "tsconfig.json", "src/money.ts", "src/use.ts", "src/a.test.ts")
			if err != nil {
				t.Fatal(err)
			}
			frags := decodeFacts(t, res)
			for _, d := range frags["src/money.ts"].Decls {
				if d.Name == "fm" {
					sym = d.Symbol
				}
			}
			return refsTo(frags["src/a.test.ts"], sym)
		}
		if got, want := facts(), []string{"write@4:32", "write@5:84", "write@6:43"}; !slices.Equal(got, want) {
			t.Errorf("references to %s %q, want %q", sym, got, want)
		}
		// The mocked module, which the file does not import, takes its function from another now.
		write(t, dir, map[string]string{"src/money.ts": "export function fmt(n: number): string { return `${n}`; }\n", "src/use.ts": "export const money = 1;\n"})
		if got := facts(); len(got) != 0 {
			t.Errorf("after the export went: %q", got)
		}
	})
}

// The types a JavaScript file's JSDoc gives are uses; in a TypeScript file they are prose.
func TestTSHostFactsJSDocTypes(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		const js = `/** @type {import("./types").Shape} */
export const one = { a: 1 };
/**
 * Not a use: Shape.
 * @param {import("./types").Shape} s
 * @returns {number}
 */
export function f(s) { return s.a; }
`
		write(t, dir, map[string]string{
			"tsconfig.json": `{"compilerOptions":{"strict":true,"allowJs":true,"checkJs":true,"noEmit":true,"target":"ES2020","module":"commonjs","types":[]},"include":["src"]}`,
			"src/types.ts":  "export interface Shape { a: number }\n",
			"src/m.js":      js,
			"src/n.ts":      "import type { Shape } from \"./types\";\n/** @type {Shape} */\nexport const n: Shape = { a: 1 };\n",
		})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "src/m.js", "src/n.ts")
		if err != nil {
			t.Fatal(err)
		}
		got := decodeFacts(t, res)
		for file, want := range map[string][]int{"src/m.js": {1, 5}, "src/n.ts": {1, 3}} {
			var at []int
			for _, r := range got[file].Refs {
				if r.To == "ts . . . `src/types`/Shape#" {
					at = append(at, r.Span.Start.Line)
				}
			}
			slices.Sort(at)
			if at = slices.Compact(at); !slices.Equal(at, want) {
				t.Errorf("%s uses it on lines %v, want %v", file, at, want)
			}
		}
	})
}

// A class or an object inside a function, or with no name, overrides what it implements as one at
// the file's top does.
func TestTSHostFactsLocalOverrides(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, func(t *testing.T, dir, _ string) {
		write(t, dir, map[string]string{
			"tsconfig.json": `{"compilerOptions":{"strict":true,"noEmit":true,"target":"ES2020","module":"commonjs","types":[]},"include":["src"]}`,
			"src/m.ts": `export interface Mailer { send(to: string): void }
export class Top implements Mailer { send(to: string) {} }
export function make(): Mailer {
  class Local implements Mailer { send(to: string) {} }
  return new Local();
}
export const Anon = class implements Mailer { send(to: string) {} };
export const other = () => { class Free { send(to: string) {} } return new Free(); };
`})
		h := startTSHost(t, 512)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := h.extract(ctx, dir, "src/m.ts")
		if err != nil {
			t.Fatal(err)
		}
		var at []int
		for _, r := range decodeFacts(t, res)["src/m.ts"].Refs {
			if r.Rel == graph.RelOverrides && strings.HasSuffix(r.To, "Mailer#send().") {
				at = append(at, r.Span.Start.Line)
			}
		}
		slices.Sort(at)
		if !slices.Equal(at, []int{2, 4, 7}) {
			t.Errorf("overrides on lines %v, want 2, 4 and 7", at)
		}
	})
}
