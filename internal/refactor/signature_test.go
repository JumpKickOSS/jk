package refactor

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

const (
	sigUtils     = "lang . . . src/Utils#"
	sigBuild     = "lang . . . src/Utils#build()."
	sigJoiner    = "lang . . . src/Joiner#"
	sigJoin      = "lang . . . src/Joiner#join()."
	sigPlain     = "lang . . . src/Plain#"
	sigPlainJoin = "lang . . . src/Plain#join()."
	sigUse       = "lang . . . src/use#"
)

const sigLib = `export interface Joiner {
  join(sep: string, ...parts: string[]): string
}
export class Plain implements Joiner {
  join(sep: string, ...parts: string[]): string { return parts.join(sep) }
}
export class Utils {
  static build(
    { max }: Driver,
    opts: { j?: string } | undefined,
    ...alias: string[]
  ): string { return "" }
}
`

const sigUseSrc = `import { Utils, Plain } from "./lib"
Utils.build(d, undefined, "a", "b")
Utils.build(
    d,
    { j: "_" },
    x,
)
const f = Utils.build
Utils.build(d, undefined, Utils.build(d, undefined, "in"))
new Plain().join(", ", "a", "b")
`

// sigTree is a TypeScript workspace of two exact files: a static function with a destructured
// parameter and a rest parameter, an interface method with its implementation, and their uses
// (a call over lines, a call inside another's argument, a value).
func sigTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("src/lib.ts", sigLib, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sigJoiner, Kind: graph.KindInterface, Name: "Joiner", Span: span(sigLib, 1, "Joiner", 0)},
		{Symbol: sigJoin, Kind: graph.KindMethod, Name: "join", Parent: sigJoiner, Span: span(sigLib, 2, "join", 0)},
		{Symbol: sigPlain, Kind: graph.KindType, Name: "Plain", Span: span(sigLib, 4, "Plain", 0)},
		{Symbol: sigPlainJoin, Kind: graph.KindMethod, Name: "join", Parent: sigPlain, Span: span(sigLib, 5, "join", 0)},
		{Symbol: sigUtils, Kind: graph.KindType, Name: "Utils", Span: span(sigLib, 7, "Utils", 0)},
		{Symbol: sigBuild, Kind: graph.KindMethod, Name: "build", Parent: sigUtils, Span: span(sigLib, 8, "build", 0)},
	}
	f.Refs = []graph.Ref{
		{From: sigPlain, To: sigJoiner, Rel: graph.RelImplements, Span: span(sigLib, 4, "Joiner", 0)},
		{From: sigPlainJoin, To: sigJoin, Rel: graph.RelOverrides, Span: span(sigLib, 5, "join", 0)},
	}
	f = tr.file("src/use.ts", sigUseSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: sigUse, Kind: graph.KindModule, Name: "use", Span: graph.SpanOn(1, 1, 2)}}
	f.Refs = []graph.Ref{
		{From: sigUse, To: sigUtils, Rel: graph.RelImport, Span: span(sigUseSrc, 1, "Utils", 0)},
		{From: sigUse, To: sigBuild, Rel: graph.RelCall, Span: span(sigUseSrc, 2, "build", 0)},
		{From: sigUse, To: sigBuild, Rel: graph.RelCall, Span: span(sigUseSrc, 3, "build", 0)},
		{From: sigUse, To: sigBuild, Rel: graph.RelReference, Span: span(sigUseSrc, 8, "build", 0)},
		{From: sigUse, To: sigBuild, Rel: graph.RelCall, Span: span(sigUseSrc, 9, "build", 0)},
		{From: sigUse, To: sigBuild, Rel: graph.RelCall, Span: span(sigUseSrc, 9, "build", 1)},
		{From: sigUse, To: sigPlainJoin, Rel: graph.RelCall, Span: span(sigUseSrc, 10, "join", 0)},
	}
	return tr, tr.graph()
}

// sigApplied is each edited file's text after p's edits.
func sigApplied(t *testing.T, root string, p *sigPlan) map[string]string {
	out := map[string]string{}
	for path, es := range p.edits {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			t.Fatal(err)
		}
		nb, err := spliced(b, es)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out[path] = string(nb)
	}
	return out
}

func TestPlanSignature(t *testing.T) {
	tests := []struct {
		name, address string
		params        []string
		lib, use      string // the files after, "" for unedited
		notDone       []string
		refused       string
	}{
		{name: "the bench's task: rest to an array, reordered, optional last", address: "Utils.build",
			params: []string{"1", "alias: string[] <- [alias]", "opts?: { j?: string }"},
			lib: strings.Replace(sigLib, `    opts: { j?: string } | undefined,
    ...alias: string[]
`, `    alias: string[],
    opts?: { j?: string }
`, 1),
			use: `import { Utils, Plain } from "./lib"
Utils.build(d, ["a", "b"], undefined)
Utils.build(
    d,
    [x],
    { j: "_" },
)
const f = Utils.build
Utils.build(d, [Utils.build(d, ["in"], undefined)], undefined)
new Plain().join(", ", "a", "b")
`,
			notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "remove a parameter", address: "Utils.build", params: []string{"1", "alias"},
			lib: strings.Replace(sigLib, "    { max }: Driver,\n    opts: { j?: string } | undefined,\n", "    { max }: Driver,\n", 1),
			use: `import { Utils, Plain } from "./lib"
Utils.build(d, "a", "b")
Utils.build(
    d,
    x,
)
const f = Utils.build
Utils.build(d, Utils.build(d, "in"))
new Plain().join(", ", "a", "b")
`,
			notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "add a parameter before the rest", address: "Utils.build", params: []string{"1", "opts", "n: number <- 0", "alias"},
			lib: strings.Replace(sigLib, "| undefined,\n", "| undefined,\n    n: number,\n", 1),
			use: `import { Utils, Plain } from "./lib"
Utils.build(d, undefined, 0, "a", "b")
Utils.build(
    d,
    { j: "_" },
    0,
    x,
)
const f = Utils.build
Utils.build(d, undefined, 0, Utils.build(d, undefined, 0, "in"))
new Plain().join(", ", "a", "b")
`,
			notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "reorder an interface method with its implementation", address: "Joiner.join",
			params: []string{"parts: string[] <- [parts]", "sep"},
			lib:    strings.ReplaceAll(sigLib, "join(sep: string, ...parts: string[])", "join(parts: string[], sep: string)"),
			use:    strings.Replace(sigUseSrc, `join(", ", "a", "b")`, `join(["a", "b"], ", ")`, 1)},
		{name: "the implementation names the family too", address: "Plain.join",
			params: []string{"parts: string[] <- [parts]", "sep"},
			lib:    strings.ReplaceAll(sigLib, "join(sep: string, ...parts: string[])", "join(parts: string[], sep: string)"),
			use:    strings.Replace(sigUseSrc, `join(", ", "a", "b")`, `join(["a", "b"], ", ")`, 1)},
		{name: "an argument that is an expression is parenthesized inside one", address: "Joiner.join",
			params: []string{"sep", "count: number <- sep.length * 2", "...parts: string[]"},
			lib:    strings.ReplaceAll(sigLib, "join(sep: string, ...parts: string[])", "join(sep: string, count: number, ...parts: string[])"),
			use:    strings.Replace(sigUseSrc, `join(", ", "a", "b")`, `join(", ", ", ".length * 2, "a", "b")`, 1)},
		{name: "a new parameter needs its argument", address: "Utils.build", params: []string{"1", "opts", "n: number", "alias"},
			refused: `n is a new parameter; say what every call passes for it: "n: number <- <expression>"`},
		{name: "no such position", address: "Utils.build", params: []string{"4"},
			refused: "has no parameter 4; it declares 1 `{ max }: Driver`, 2 `opts: { j?: string } | undefined`, 3 `...alias: string[]`"},
		{name: "rest to an array needs its argument", address: "Utils.build", params: []string{"1", "opts", "alias: string[]"},
			refused: "changes whether ...alias: string[] takes the rest of the arguments"},
		{name: "one old parameter twice", address: "Utils.build", params: []string{"1", "opts", "2", "alias"},
			refused: "are both the old parameter"},
		{name: "nothing to change", address: "Utils.build", params: []string{"1", "opts", "alias"},
			refused: "already declares these parameters"},
		{name: "not a function", address: "Utils", params: []string{"a"},
			refused: "is a type, not a function or method"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := sigTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal saying %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			for path, want := range map[string]string{"src/lib.ts": tc.lib, "src/use.ts": tc.use} {
				if want == "" {
					want = map[string]string{"src/lib.ts": sigLib, "src/use.ts": sigUseSrc}[path]
				}
				g, ok := got[path]
				if !ok {
					g = map[string]string{"src/lib.ts": sigLib, "src/use.ts": sigUseSrc}[path]
				}
				if g != want {
					t.Errorf("%s:\n%s\nwant:\n%s", path, g, want)
				}
			}
			var nd []string
			for _, s := range p.notDone {
				nd = append(nd, s.path+":"+strconv.Itoa(s.line)+" "+s.why)
			}
			if !slices.Equal(nd, tc.notDone) {
				t.Errorf("not done %q, want %q", nd, tc.notDone)
			}
			if p.uses[p.primary.ID] == nil {
				t.Errorf("no uses counted for the proof")
			}
		})
	}
}

func TestSignatureProof(t *testing.T) {
	tr, g := sigTree(t)
	p, err := planSignature(g, tr.root, "Utils.build", []string{"1", "alias"}, noneBuilt, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ok, why := p.prove(g); !ok {
		t.Errorf("the same uses do not prove: %s", why)
	}
	// One call fewer in use.ts after: not proven.
	tr.frags[1].Refs = slices.DeleteFunc(tr.frags[1].Refs, func(r graph.Ref) bool { return r.Span.Start.Line == 2 && r.To == sigBuild })
	if ok, why := p.prove(tr.graph()); ok || !strings.Contains(why, "5 uses in src/use.ts before, 4 after") {
		t.Errorf("a lost call proves: %v %s", ok, why)
	}
}

// A language whose rules do not say jkd reads its parameter lists is refused before any edit.
func TestSignatureNeedsTheLanguage(t *testing.T) {
	tr, g := sigTree(t)
	for _, reads := range []bool{false, true} {
		_, err := planSignature(g, tr.root, "Utils.build", []string{"1", "alias"}, noneBuilt, func(string) bool { return reads })
		if refused := err != nil && strings.Contains(err.Error(), "does not change the parameters"); refused == reads {
			t.Errorf("reads %v: %v", reads, err)
		}
	}
}

func TestSubstitute(t *testing.T) {
	vals := map[string]sigVal{
		"a":    {args: []string{"x"}},
		"b":    {args: []string{"y + 1"}},
		"rest": {args: []string{"p", "q"}, variadic: true},
		"none": {variadic: true},
		"gone": {absent: true},
		"many": {args: []string{"...zs"}, variadic: true, spread: true},
	}
	tests := []struct{ tmpl, want, why string }{
		{"a", "x", ""},
		{"b", "y + 1", ""},
		{"b * 2", "(y + 1) * 2", ""},
		{"a.b", "x.b", ""},
		{`"a" + a`, `"a" + x`, ""},
		{"[rest]", "[p, q]", ""},
		{"[...rest]", "[p, q]", ""},
		{"[]string{rest...}", "[]string{p, q}", ""},
		{"[none]", "[]", ""},
		{"gone", "", "passes no argument for gone"},
		{"[many]", "", "spreads a list into many"},
	}
	for _, tc := range tests {
		got, why := substitute(tc.tmpl, vals)
		if got != tc.want || !strings.HasPrefix(why, tc.why) || (tc.why == "") != (why == "") {
			t.Errorf("substitute(%q) = %q, %q; want %q, %q", tc.tmpl, got, why, tc.want, tc.why)
		}
	}
}

func TestSplicedSpansLines(t *testing.T) {
	src := "f(\n  a,\n  b,\n)\n"
	starts := lineStarts([]byte(src))
	es := []Edit{{Span: graph.Span{Start: posOf(starts, 6), End: posOf(starts, 11)}, Old: src[6:11], New: ""}}
	got, err := spliced([]byte(src), es)
	if err != nil || string(got) != "f(\n  a,\n)\n" {
		t.Errorf("spliced = %q, %v", got, err)
	}
	es[0].Old = "nope"
	if _, err := spliced([]byte(src), es); err == nil {
		t.Errorf("a span that no longer reads its text was spliced")
	}
}
