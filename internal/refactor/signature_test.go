package refactor

import (
	"errors"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/protocol"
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

// benchLib and benchUse are sigLib and sigUseSrc after the agent bench's ts1-signature: the rest
// parameter to an array, reordered, the options last and optional.
var (
	benchLib = strings.Replace(sigLib, `    opts: { j?: string } | undefined,
    ...alias: string[]
`, `    alias: string[],
    opts?: { j?: string }
`, 1)
	benchUse = `import { Utils, Plain } from "./lib"
Utils.build(d, ["a", "b"], undefined)
Utils.build(
    d,
    [x],
    { j: "_" },
)
const f = Utils.build
Utils.build(d, [Utils.build(d, ["in"], undefined)], undefined)
new Plain().join(", ", "a", "b")
`
)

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
		{name: "the bench's other mistake: a kept parameter made optional with an argument: refused with the call that keeps it, retyped",
			address: "Utils.build", params: []string{"1", "alias: string[] <- [alias]", "opts?: { j?: string } <- 2"},
			// The Try: is the bench's task above, which keeps opts and makes it optional.
			refused: "Utils.build declares opts already, as `opts: { j?: string } | undefined`, not `opts?: { j?: string }` and as parameter 2, where the list puts it 3; \"<- 2\" makes it a new parameter. To keep opts, with what calls pass for it, and declare it as `opts?: { j?: string }`, give the declaration alone.\n" +
				`Try: signature(address="Utils.build", params=["1", "alias: string[] <- [alias]", "opts?: { j?: string }"])`},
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
		{name: "a parameter in Go's form, read as this language's", address: "Joiner.join",
			params: []string{"sep", "count number <- sep.length * 2", "...parts: string[]"},
			lib:    strings.ReplaceAll(sigLib, "join(sep: string, ...parts: string[])", "join(sep: string, count: number, ...parts: string[])"),
			use:    strings.Replace(sigUseSrc, `join(", ", "a", "b")`, `join(", ", ", ".length * 2, "a", "b")`, 1)},
		{name: "a parameter in Java's form, read as this language's", address: "Joiner.join",
			params: []string{"sep", "number count <- sep.length * 2", "...parts: string[]"},
			lib:    strings.ReplaceAll(sigLib, "join(sep: string, ...parts: string[])", "join(sep: string, count: number, ...parts: string[])"),
			use:    strings.Replace(sigUseSrc, `join(", ", "a", "b")`, `join(", ", ", ".length * 2, "a", "b")`, 1)},
		{name: "a parameter in Java's form that reads two ways is refused with each", address: "Joiner.join",
			params: []string{"sep", "Count n <- 2", "...parts: string[]"},
			refused: `"Count n" declares a parameter here as "n: Count" or "Count: n"; say which.` + "\n" +
				`Try: signature(address="Joiner.join", params=["sep", "n: Count <- 2", "...parts: string[]"])`},
		{name: "a new parameter needs its argument", address: "Utils.build", params: []string{"1", "opts", "n: number", "alias"},
			refused: `n is a new parameter; say what every call passes for it: "n: number <- <expression>"`},
		// A refusal's Try: line is a call that applies as written (JK-8BDKN): a new parameter with no
		// argument is offered its type's zero, never dropped.
		{name: "a new parameter with no argument: Try offers its type's zero", address: "Utils.build", params: []string{"1", "opts", "n: number", "alias"},
			refused: `Try: signature(address="Utils.build", params=["1", "opts", "n: number <- 0", "alias"])`},
		{name: "a new string parameter with no argument: Try offers the empty string", address: "Utils.build", params: []string{"...", "reason: string"},
			refused: `Try: signature(address="Utils.build", params=["...", "reason: string <- \"\""])`},
		{name: "no argument after the arrow, for a new parameter: Try offers its type's zero", address: "Utils.build", params: []string{"...", "ok: boolean <- "},
			refused: `Try: signature(address="Utils.build", params=["...", "ok: boolean <- false"])`},
		{name: "no such position", address: "Utils.build", params: []string{"4", "1"},
			refused: "has no parameter 4.\nUtils.build declares (keep one by its name or position):\n  1  { max }: Driver  (no name: give 1 or { max })\n  2  opts: { j?: string } | undefined\n  3  ...alias: string[]\n" +
				`Try (without it): signature(address="Utils.build", params=["1"])`},
		{name: "a destructured parameter kept by its pattern", address: "Utils.build", params: []string{"{max}", "alias"},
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
		{name: "a destructured parameter retyped by its pattern", address: "Utils.build", params: []string{"{ max }: Partial<Driver>", "opts", "alias"},
			lib: strings.Replace(sigLib, "{ max }: Driver,", "{ max }: Partial<Driver>,", 1), notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "the bench's mistake: a destructured parameter called by a name it does not have", address: "Utils.build", params: []string{"driver", "alias"},
			refused: "driver is a new parameter; say what every call passes for it: \"driver <- <expression>\". Parameter 1 `{ max }: Driver` has no name; to keep it, give 1. If you meant one Utils.build declares, keep it by its name or position.\nUtils.build declares (keep one by its name or position):\n  1  { max }: Driver  (no name: give 1 or { max })\n  2  opts: { j?: string } | undefined\n  3  ...alias: string[]\n" +
				`Try: signature(address="Utils.build", params=["1", "alias"])`},
		{name: "the bench's second mistake: the new parameter passed as its own argument", address: "Utils.build", params: []string{"driver: Driver <- driver", "alias"},
			refused: "Nothing was edited: 4 calls see nothing to pass for driver: the argument \"driver\" reads driver, which they do not see: src/use.ts:2,3,9. Parameter 1 `{ max }: Driver` has no name; to keep it, give 1.\n" +
				`Say what they pass after "else", as the last alternative: signature(address="Utils.build", params=["driver: Driver <- driver else <expression>", "alias"])`},
		{name: "an argument naming what the calls see", address: "Utils.build", params: []string{"1", "n: number <- x.length", "opts", "alias"},
			lib: strings.Replace(sigLib, "    opts: { j?: string } | undefined,\n", "    n: number,\n    opts: { j?: string } | undefined,\n", 1),
			use: `import { Utils, Plain } from "./lib"
Utils.build(d, x.length, undefined, "a", "b")
Utils.build(
    d,
    x.length,
    { j: "_" },
    x,
)
const f = Utils.build
Utils.build(d, x.length, undefined, Utils.build(d, x.length, undefined, "in"))
new Plain().join(", ", "a", "b")
`,
			notDone: []string{"src/use.ts:8 used as a value"}},
		// A rest parameter's every spelling with one meaning where one value goes: the list of what
		// each call passed there (the agent bench's refused guesses, JK-R4V5D).
		{name: "rest to an array, redeclared without its dots", address: "Utils.build",
			params: []string{"1", "alias: string[]", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "rest to an array: its name alone", address: "Utils.build",
			params: []string{"1", "alias: string[] <- alias", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "rest to an array: its name spread", address: "Utils.build",
			params: []string{"1", "alias: string[] <- ...alias", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "rest to an array: spread in a list", address: "Utils.build",
			params: []string{"1", "alias: string[] <- [...alias]", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "rest to an array: its position spread", address: "Utils.build",
			params: []string{"1", "alias: string[] <- ...3", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "rest to an array: its position spread in a list", address: "Utils.build",
			params: []string{"1", "alias: string[] <- [...3]", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		// The agent bench's ts1-signature (tks-base): "<- ..." was spliced into every call as written.
		{name: "rest to an array: its argument written as the dots, what the calls passed", address: "Utils.build",
			params: []string{"1", "alias: string[] <- ...", "opts?: { j?: string }"}, lib: benchLib, use: benchUse, notDone: []string{"src/use.ts:8 used as a value"}},
		{name: "a new parameter's argument written as the dots: refused with the form, no value in the asker's place", address: "Utils.build", params: []string{"...", "n: number <- ..."},
			refused: `Try: signature(address="Utils.build", params=["...", "n: number <- <expression>"])`},
		{name: "a name no call sees where the rest goes: the call offered reads the rest", address: "Utils.build",
			params: []string{"1", "alias: string[] <- [arg]", "opts?: { j?: string }"},
			refused: "The rest parameter alias's name stands for what a call passes there; \"alias: string[]\" keeps it as one list.\n" +
				`If you meant what calls pass for alias: signature(address="Utils.build", params=["1", "alias: string[] <- [alias]", "opts?: { j?: string }"])`},
		{name: "a new list parameter with no argument, where the rest goes", address: "Utils.build",
			params:  []string{"1", "parts: string[]", "opts?: { j?: string }"},
			refused: `Try: signature(address="Utils.build", params=["1", "parts: string[] <- alias", "opts?: { j?: string }"])`},
		{name: "the rest written with its dots, as no declaration", address: "Utils.build",
			params:  []string{"1", "...3", "opts"},
			refused: `Try: signature(address="Utils.build", params=["1", "3", "opts"])`},
		{name: "a misspelt name is offered the old one", address: "Utils.build", params: []string{"1", "opt", "alias"},
			refused: `Try: signature(address="Utils.build", params=["1", "opts", "alias"])`},
		{name: "a spread of a parameter with no name", address: "Utils.build", params: []string{"n: number <- ...1", "alias"},
			refused: "spreads parameter 1, which has no name"},
		{name: "one old parameter twice", address: "Utils.build", params: []string{"1", "opts", "2", "alias"},
			refused: `are both the old parameter 2 ` + "`opts: { j?: string } | undefined`" + `.
Try (without the second): signature(address="Utils.build", params=["1", "opts", "alias"])`},
		{name: "the rest twice", address: "Utils.build", params: []string{"...", "1", "..."},
			refused: `Try: signature(address="Utils.build", params=["...", "1"])`},
		{name: "no argument after the arrow, for an old parameter", address: "Utils.build", params: []string{"1", "opts <- ", "alias"},
			refused: `Try: signature(address="Utils.build", params=["1", "opts", "alias"])`},
		{name: "an empty alternative", address: "Utils.build", params: []string{"1", "opts", "n: number <- x.length else  else 0", "alias"},
			refused: `Try: signature(address="Utils.build", params=["1", "opts", "n: number <- x.length else 0", "alias"])`},
		{name: "nothing to change", address: "Utils.build", params: []string{"1", "opts", "alias"},
			refused: "already declares these parameters"},
		{name: "not a function", address: "Utils", params: []string{"a"},
			refused: "is a type, not a function or method"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := sigTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil, callform.MCP)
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

// Two uses on a line that need one edit for one reason are listed once.
func TestSignatureListsAHandEditOnce(t *testing.T) {
	tr, _ := sigTree(t)
	src := strings.Replace(sigUseSrc, "const f = Utils.build\n", "const f = [Utils.build, Utils.build]\n", 1)
	use := tr.frags[1]
	tr.frags = tr.frags[:1]
	f := tr.file("src/use.ts", src, graph.Exact)
	f.Decls = use.Decls
	f.Refs = append(slices.Clone(use.Refs), graph.Ref{From: sigUse, To: sigBuild, Rel: graph.RelReference, Span: span(src, 8, "build", 1)})
	for i, r := range f.Refs {
		if r.Span.Start.Line == 8 && r.Span == span(sigUseSrc, 8, "build", 0) {
			f.Refs[i].Span = span(src, 8, "build", 0)
		}
	}
	p, err := planSignature(tr.graph(), tr.root, "Utils.build", []string{"1", "alias: string[]", "opts?: { j?: string }"}, noneBuilt, nil, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Not done (1):", "  src/use.ts:8  used as a value: const f = [Utils.build, Utils.build]"}
	if got := p.notDoneLines("Not done"); !slices.Equal(got, want) {
		t.Errorf("not done %q, want %q", got, want)
	}
}

func TestSignatureProof(t *testing.T) {
	tr, g := sigTree(t)
	p, err := planSignature(g, tr.root, "Utils.build", []string{"1", "alias"}, noneBuilt, nil, callform.MCP)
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
		_, err := planSignature(g, tr.root, "Utils.build", []string{"1", "alias"}, noneBuilt, func(string) *protocol.RefactorRules {
			return &protocol.RefactorRules{Signatures: reads}
		}, callform.MCP)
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
		// A template's substitution is code where the language has them; a Go raw string is text.
		{"`${a}-a`", "`${x}-a`", ""},
		{"`${b * 2}`", "`${(y + 1) * 2}`", ""},
		{"`${`${a}`}`", "`${`${x}`}`", ""},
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
		got, _, why := substitute("a.ts", tc.tmpl, vals)
		if got != tc.want || !strings.HasPrefix(why, tc.why) || (tc.why == "") != (why == "") {
			t.Errorf("substitute(%q) = %q, %q; want %q, %q", tc.tmpl, got, why, tc.want, tc.why)
		}
	}
	if got, _, _ := substitute("a.go", "`${a}`", vals); got != "`${a}`" {
		t.Errorf("a Go raw string's text was substituted: %s", got)
	}
}

// A template string's substitution reads names where the language has them (freeNamesIn); the
// same text in a language without them is quoted text.
func TestFreeNamesTemplates(t *testing.T) {
	for _, tc := range []struct {
		path, tmpl string
		want       []string
	}{
		{"a.ts", "`${site}`", []string{"site"}},
		{"a.ts", "`a ${x.y} ${`${z}`}`", []string{"x", "z"}},
		{"a.ts", "`site`", nil},
		{"a.ts", "{ shorten?: boolean }", []string{"boolean"}},
		{"a.go", "`${site}`", nil},
		{"A.java", "\"${site}\"", nil},
	} {
		var got []string
		for _, n := range freeNamesIn(tc.path, tc.tmpl, nil) {
			got = append(got, n.name)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("freeNamesIn(%s, %s) = %v, want %v", tc.path, tc.tmpl, got, tc.want)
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

const (
	goSvc       = "go gomod m v1 `m/svc/log`/Service#"
	goAppend    = "go gomod m v1 `m/svc/log`/Service#Append()."
	goFind      = "go gomod m v1 `m/svc/log`/Service#Find()."
	goStore     = "go gomod m v1 `m/file`/store#"
	goStoreApp  = "go gomod m v1 `m/file`/store#Append()."
	goStoreFind = "go gomod m v1 `m/file`/store#Find()."
	goMock      = "go gomod m v1 `m/mocks`/MockService#"
	goMockApp   = "go gomod m v1 `m/mocks`/MockService#Append()."
	goMockFind  = "go gomod m v1 `m/mocks`/MockService#Find()."
	goRun       = "go gomod m v1 `m/use`/Run()."
)

const goSvcSrc = `package log

import (
	"context"

	"m/model"
)

type Service interface {
	Append(context.Context, *model.Step) error
	Find(n int) error
}
`

const goFileSrc = `package file

import (
	"context"

	"m/model"
)

type store struct{}

func (s store) Append(_ context.Context, step *model.Step) error { return nil }

func (s store) Find(n int) error { return nil }
`

const goMockSrc = `// Code generated by mockery; DO NOT EDIT.

package mocks

import (
	"context"

	"m/model"
)

type MockService struct{ f any }

func (_mock *MockService) Append(ctx context.Context, step *model.Step) error {
	if f, ok := _mock.f.(func(context.Context, *model.Step) error); ok {
		return f(ctx, step)
	}
	return nil
}

func (_mock *MockService) Find(n int) error { return nil }
`

const goUseSrc = `package use

import (
	"context"

	service_log "m/svc/log"
	"m/model"
)

func Run(ctx context.Context, s service_log.Service, st *model.Step) error {
	return s.Append(ctx, st)
}
`

// goSigTree is a Go module: an interface method whose parameters are written as types alone, an
// implementation naming them (one as _), a generated mock in a package that does not import the
// interface's (no fact links it), and a call through the interface in a file that imports its
// package under another name.
func goSigTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := tr.file("svc/log/service.go", goSvcSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: goSvc, Kind: graph.KindInterface, Name: "Service", Span: span(goSvcSrc, 9, "Service", 0)},
		{Symbol: goAppend, Kind: graph.KindMethod, Name: "Append", Parent: goSvc, Span: span(goSvcSrc, 10, "Append", 0)},
		{Symbol: goFind, Kind: graph.KindMethod, Name: "Find", Parent: goSvc, Span: span(goSvcSrc, 11, "Find", 0)},
	}
	f = tr.file("file/file.go", goFileSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: goStore, Kind: graph.KindType, Name: "store", Span: span(goFileSrc, 9, "store", 0)},
		{Symbol: goStoreApp, Kind: graph.KindMethod, Name: "Append", Parent: goStore, Span: span(goFileSrc, 11, "Append", 0)},
		{Symbol: goStoreFind, Kind: graph.KindMethod, Name: "Find", Parent: goStore, Span: span(goFileSrc, 13, "Find", 0)},
	}
	f.Refs = []graph.Ref{
		{From: goStore, To: goSvc, Rel: graph.RelImplements, Span: span(goFileSrc, 9, "store", 0)},
		{From: goStoreApp, To: goAppend, Rel: graph.RelOverrides, Span: span(goFileSrc, 11, "Append", 0)},
		{From: goStoreFind, To: goFind, Rel: graph.RelOverrides, Span: span(goFileSrc, 13, "Find", 0)},
	}
	f = tr.file("mocks/mock_Service.go", goMockSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: goMock, Kind: graph.KindType, Name: "MockService", Span: span(goMockSrc, 11, "MockService", 0)},
		{Symbol: goMockApp, Kind: graph.KindMethod, Name: "Append", Parent: goMock, Span: span(goMockSrc, 13, "Append", 0)},
		{Symbol: goMockFind, Kind: graph.KindMethod, Name: "Find", Parent: goMock, Span: span(goMockSrc, 20, "Find", 0)},
	}
	f = tr.file("use/use.go", goUseSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: goRun, Kind: graph.KindFunction, Name: "Run", Span: span(goUseSrc, 10, "Run", 0)}}
	f.Refs = []graph.Ref{{From: goRun, To: goAppend, Rel: graph.RelCall, Span: span(goUseSrc, 11, "Append", 0)}}
	return tr, tr.graph()
}

func TestPlanSignatureGo(t *testing.T) {
	tests := []struct {
		name, address string
		params        []string
		want          map[string]string // the files after, by path; a file left out is unedited
		lines         []string          // in the answer
		refused       string
	}{
		{name: "a parameter added whose type and argument need an import; the address written with an import's name",
			address: "service_log.Service.Append", params: []string{"ctx", "step", "now time.Time <- time.Now()"},
			want: map[string]string{
				"svc/log/service.go": strings.Replace(strings.Replace(goSvcSrc, "Append(context.Context, *model.Step) error", "Append(context.Context, *model.Step, time.Time) error", 1),
					"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
				"file/file.go": strings.Replace(strings.Replace(goFileSrc, "Append(_ context.Context, step *model.Step) error", "Append(_ context.Context, step *model.Step, now time.Time) error", 1),
					"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
				"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(ctx context.Context, step *model.Step, now time.Time) error",
					"(func(context.Context, *model.Step) error)", "(func(context.Context, *model.Step, time.Time) error)",
					"f(ctx, step)", "f(ctx, step, now)", "\t\"context\"\n", "\t\"context\"\n\t\"time\"\n").Replace(goMockSrc),
				"use/use.go": strings.Replace(strings.Replace(goUseSrc, "s.Append(ctx, st)", "s.Append(ctx, st, time.Now())", 1),
					"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
			},
			lines: []string{"Changed the parameters of service_log.Service.Append (log.Service.Append) to (context.Context, *model.Step, now time.Time): 3 declarations and 1 call in 4 files.",
				`Imported "time" in 4 files: file/file.go, mocks/mock_Service.go, svc/log/service.go, use/use.go.`,
				"Generated file edited (declarations and what forwards their parameters; regenerate to match the rest): mocks/mock_Service.go."}},
		{name: "a parameter in TypeScript's form, read as this language's",
			address: "service_log.Service.Append", params: []string{"ctx", "step", "now: time.Time <- time.Now()"},
			want: goNowAdded(),
			lines: []string{"to (context.Context, *model.Step, now time.Time): 3 declarations",
				`Read "now: time.Time" as "now time.Time", this language's declaration.`}},
		{name: "a parameter in Java's form, read as this language's",
			address: "service_log.Service.Append", params: []string{"ctx", "step", "time.Time now <- time.Now()"},
			want: goNowAdded(),
			lines: []string{"to (context.Context, *model.Step, now time.Time): 3 declarations",
				`Read "time.Time now" as "now time.Time", this language's declaration.`}},
		{name: "an old parameter redeclared in Java's form, its name and type the wrong way round in Go",
			address: "Service.Append", params: []string{"context.Context ctx", "any step <- step"},
			want: map[string]string{
				"svc/log/service.go": strings.NewReplacer("Append(context.Context, *model.Step) error", "Append(context.Context, any) error", "\n\t\"m/model\"\n", "\n").Replace(goSvcSrc),
				"file/file.go":       strings.NewReplacer("Append(_ context.Context, step *model.Step) error", "Append(_ context.Context, step any) error", "\n\t\"m/model\"\n", "\n").Replace(goFileSrc),
				"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(ctx context.Context, step any) error",
					"(func(context.Context, *model.Step) error)", "(func(context.Context, any) error)", "\n\t\"m/model\"\n", "\n").Replace(goMockSrc),
			},
			lines: []string{`Read "context.Context ctx" as "ctx context.Context"`, `Read "any step" as "step any"`}},
		{name: "a parameter removed: the imports only it used go",
			address: "log.Service.Append", params: []string{"2"},
			want: map[string]string{
				"svc/log/service.go": strings.NewReplacer("Append(context.Context, *model.Step) error", "Append(*model.Step) error", "\t\"context\"\n\n", "\n").Replace(goSvcSrc),
				"file/file.go":       strings.NewReplacer("Append(_ context.Context, step *model.Step) error", "Append(step *model.Step) error", "\t\"context\"\n\n", "\n").Replace(goFileSrc),
				"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(step *model.Step) error",
					"(func(context.Context, *model.Step) error)", "(func(*model.Step) error)", "f(ctx, step)", "f(step)", "\t\"context\"\n\n", "\n").Replace(goMockSrc),
				"use/use.go": strings.Replace(goUseSrc, "s.Append(ctx, st)", "s.Append(st)", 1),
			},
			lines: []string{`Dropped the import of "context" in 3 files: file/file.go, mocks/mock_Service.go, svc/log/service.go.`}},
		{name: "parameters written as types alone, retyped by the names the implementations give them, under each one's own name",
			address: "Service.Append", params: []string{"ctx context.Context", "step any <- step"},
			want: map[string]string{
				"svc/log/service.go": strings.NewReplacer("Append(context.Context, *model.Step) error", "Append(context.Context, any) error", "\n\t\"m/model\"\n", "\n").Replace(goSvcSrc),
				"file/file.go":       strings.NewReplacer("Append(_ context.Context, step *model.Step) error", "Append(_ context.Context, step any) error", "\n\t\"m/model\"\n", "\n").Replace(goFileSrc),
				"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(ctx context.Context, step any) error",
					"(func(context.Context, *model.Step) error)", "(func(context.Context, any) error)", "\n\t\"m/model\"\n", "\n").Replace(goMockSrc),
			},
			lines: []string{"3 declarations and 0 calls in 3 files", `Dropped the import of "m/model" in 3 files`}},
		{name: "a refusal lists the types-alone parameters with the implementations' names",
			address: "Service.Append", params: []string{"c"},
			refused: "Service.Append declares (keep one by its name or position):\n  1  context.Context  (no name here: give 1 or ctx, its name in the other declarations)\n  2  *model.Step  (no name here: give 2 or step, its name in the other declarations)"},
		// A new parameter given by its name alone, which Go reads as no declaration: Try declares it
		// with its argument's type (JK-8BDKN: the Try: line dropped it).
		{name: "a new parameter by its name alone: Try declares it with the type of its argument",
			address: "Service.Append", params: []string{"...", `reason <- "auto"`},
			refused: `Try: signature(address="Service.Append", params=["...", "reason string <- \"auto\""])`},
		{name: "a new parameter with no argument, of a type with no placeholder: Try offers its zero",
			address: "Service.Append", params: []string{"...", "n int"},
			refused: `Try: signature(address="Service.Append", params=["...", "n int <- 0"])`},
		// The call sees st, the one other *model.Step there: never passed for again by its type.
		{name: "an argument the call does not see by its name: refused, never another value of its type",
			address: "Service.Append", params: []string{"ctx", "step", "again *model.Step <- again"},
			refused: "Nothing was edited: 1 call sees nothing to pass for again: the argument \"again\" reads again, which it does not see: use/use.go:11 (in use.Run).\n" +
				`Say what they pass after "else", as the last alternative: signature(address="Service.Append", params=["ctx", "step", "again *model.Step <- again else nil"])`},
		{name: "an argument naming a package no file imports",
			address: "Service.Append", params: []string{"ctx", "step", "n int <- nowhere.N"},
			refused: "Nothing was edited: 1 call sees nothing to pass for n: the argument \"nowhere.N\" reads nowhere, which it does not see: use/use.go:11 (in use.Run).\n" +
				`Say what they pass after "else", as the last alternative: signature(address="Service.Append", params=["ctx", "step", "n int <- nowhere.N else 0"])`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := goSigTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil, callform.MCP)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal saying %q", err, tc.refused)
				}
				return
			}
			if err != nil && len(tc.want) == 0 {
				var ref *refusal
				if errors.As(err, &ref) && strings.Contains(ref.msg, "already declares these parameters") {
					return
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			for path, want := range tc.want {
				if got[path] != want {
					t.Errorf("%s:\n%s\nwant:\n%s", path, got[path], want)
				}
			}
			for path := range got {
				if _, ok := tc.want[path]; !ok {
					t.Errorf("%s edited:\n%s", path, got[path])
				}
			}
			edited, _ := editedLines("", p.edits, nil)
			out := strings.Join(p.summaryLines(edited), "\n")
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
		})
	}
}

// A file whose lines end in CRLF keeps CRLF on every line a change of parameters writes: the
// lists, the calls, and an import added or dropped.
func TestSignatureKeepsCRLF(t *testing.T) {
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	tests := []struct {
		name   string
		params []string
		want   map[string]string // the files after, with LF; the test reads them with CRLF
	}{
		{name: "an import added", params: []string{"ctx", "step", "now time.Time <- time.Now()"}, want: goNowAdded()},
		{name: "an import dropped", params: []string{"2"},
			want: map[string]string{
				"svc/log/service.go": strings.NewReplacer("Append(context.Context, *model.Step) error", "Append(*model.Step) error", "\t\"context\"\n\n", "\n").Replace(goSvcSrc),
				"file/file.go":       strings.NewReplacer("Append(_ context.Context, step *model.Step) error", "Append(step *model.Step) error", "\t\"context\"\n\n", "\n").Replace(goFileSrc),
				"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(step *model.Step) error",
					"(func(context.Context, *model.Step) error)", "(func(*model.Step) error)", "f(ctx, step)", "f(step)", "\t\"context\"\n\n", "\n").Replace(goMockSrc),
				"use/use.go": strings.Replace(goUseSrc, "s.Append(ctx, st)", "s.Append(st)", 1),
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := goSigTree(t)
			for _, f := range []string{"svc/log/service.go", "file/file.go", "mocks/mock_Service.go", "use/use.go"} {
				fn := filepath.Join(tr.root, filepath.FromSlash(f))
				b, err := os.ReadFile(fn)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(fn, []byte(crlf(string(b))), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			p, err := planSignature(g, tr.root, "service_log.Service.Append", tc.params, noneBuilt, nil, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			for path, want := range tc.want {
				if got[path] != crlf(want) {
					t.Errorf("%s:\n%q\nwant:\n%q", path, got[path], crlf(want))
				}
			}
		})
	}
}

// goNowAdded is goSigTree after a parameter now time.Time, passed time.Now(), was added last to
// Service.Append.
func goNowAdded() map[string]string {
	return map[string]string{
		"svc/log/service.go": strings.Replace(strings.Replace(goSvcSrc, "Append(context.Context, *model.Step) error", "Append(context.Context, *model.Step, time.Time) error", 1),
			"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
		"file/file.go": strings.Replace(strings.Replace(goFileSrc, "Append(_ context.Context, step *model.Step) error", "Append(_ context.Context, step *model.Step, now time.Time) error", 1),
			"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
		"mocks/mock_Service.go": strings.NewReplacer("Append(ctx context.Context, step *model.Step) error", "Append(ctx context.Context, step *model.Step, now time.Time) error",
			"(func(context.Context, *model.Step) error)", "(func(context.Context, *model.Step, time.Time) error)",
			"f(ctx, step)", "f(ctx, step, now)", "\t\"context\"\n", "\t\"context\"\n\t\"time\"\n").Replace(goMockSrc),
		"use/use.go": strings.Replace(strings.Replace(goUseSrc, "s.Append(ctx, st)", "s.Append(ctx, st, time.Now())", 1),
			"\t\"context\"\n", "\t\"context\"\n\t\"time\"\n", 1),
	}
}

func TestFreeNames(t *testing.T) {
	olds := map[string]bool{"alias": true, "sep": true}
	tests := []struct {
		tmpl string
		want []string // name, with "." when read through
	}{
		{"[alias]", nil},
		{"driver", []string{"driver"}},
		{"time.Now()", []string{"time."}},
		{"{ joiner: sep, shorten: true }", []string{"true"}}, // a global: the scope says so
		{"sep.length * 2 + 1e3", nil},
		{`"driver" + x?.y`, []string{"x"}},
		{"cond ? a : b", []string{"cond", "a", "b"}},
		{"ctx.Value(key)", []string{"ctx.", "key"}},
	}
	for _, tc := range tests {
		var got []string
		for _, n := range freeNames(tc.tmpl, olds) {
			s := n.name
			if n.qual {
				s += "."
			}
			got = append(got, s)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("freeNames(%q) = %q, want %q", tc.tmpl, got, tc.want)
		}
	}
	for in, want := range map[string]string{
		"time.Time":                     "t.Time",
		"log.Step":                      "Step",
		"x.time.Now()":                  "x.time.Now()",
		`"time.Now" + time.Now().log.X`: `"time.Now" + t.Now().log.X`,
	} {
		if got := requalify(in, map[string]string{"time": "t", "log": ""}); got != want {
			t.Errorf("requalify(%q) = %q, want %q", in, got, want)
		}
	}
}

const (
	goJoin = "go gomod m v1 `m/p`/Join()."
	goSum  = "go gomod m v1 `m/p`/Sum()."
	goUse  = "go gomod m v1 `m/p`/use()."
)

const goRestSrc = `package p

func Join(sep string, parts ...string) string { return sep }

func Sum(xs []int) int { return len(xs) }

func use(xs []string, n []int) {
	Join(",", "a", "b")
	Join(",", xs...)
	Join(",")
	Sum(n)
	Sum([]int{1, 2})
}
`

// goRestTree is a Go package: a function with a rest parameter, one taking a slice, and calls of
// each (several values, a spread slice, none).
func goRestTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := tr.file("p/p.go", goRestSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: goJoin, Kind: graph.KindFunction, Name: "Join", Span: span(goRestSrc, 3, "Join", 0)},
		{Symbol: goSum, Kind: graph.KindFunction, Name: "Sum", Span: span(goRestSrc, 5, "Sum", 0)},
		{Symbol: goUse, Kind: graph.KindFunction, Name: "use", Span: span(goRestSrc, 7, "use", 0)},
	}
	for _, l := range []int{8, 9, 10} {
		f.Refs = append(f.Refs, graph.Ref{From: goUse, To: goJoin, Rel: graph.RelCall, Span: span(goRestSrc, l, "Join", 0)})
	}
	for _, l := range []int{11, 12} {
		f.Refs = append(f.Refs, graph.Ref{From: goUse, To: goSum, Rel: graph.RelCall, Span: span(goRestSrc, l, "Sum", 0)})
	}
	return tr, tr.graph()
}

// A Go rest parameter redeclared as a slice takes the slice of what each call passed (a spread
// one as it is); a slice redeclared as a rest parameter is spread at each call.
func TestPlanSignatureGoRest(t *testing.T) {
	joined := strings.NewReplacer("Join(sep string, parts ...string)", "Join(parts []string, sep string)",
		`Join(",", "a", "b")`, `Join([]string{"a", "b"}, ",")`, `Join(",", xs...)`, `Join(xs, ",")`, `Join(",")`, `Join([]string{}, ",")`).Replace(goRestSrc)
	tests := []struct {
		name, address string
		params        []string
		want          string
		refused       string
	}{
		{name: "redeclared without its dots", address: "Join", params: []string{"parts []string", "sep"}, want: joined},
		{name: "its name alone", address: "Join", params: []string{"parts []string <- parts", "sep"}, want: joined},
		{name: "its name with Go's dots", address: "Join", params: []string{"parts []string <- parts...", "sep"}, want: joined},
		{name: "its position spread", address: "Join", params: []string{"parts []string <- ...2", "sep"}, want: joined},
		{name: "a slice to a rest parameter", address: "Sum", params: []string{"xs ...int"},
			want: strings.NewReplacer("Sum(xs []int)", "Sum(xs ...int)", "Sum(n)", "Sum(n...)", "Sum([]int{1, 2})", "Sum([]int{1, 2}...)").Replace(goRestSrc)},
		{name: "a name no call sees offers the rest", address: "Join", params: []string{"parts []string <- []string{arg}", "sep"},
			refused: `"parts []string" keeps it as one list.` + "\n" + `If you meant what calls pass for parts: signature(address="Join", params=["parts []string <- []string{parts}", "sep"])`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := goRestTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil, callform.MCP)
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
			if got := sigApplied(t, tr.root, p)["p/p.go"]; got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// A spread of an old parameter written by its position reads as its name; a number after dots
// that is no position, a word, or text in quotes is left as written.
func TestSpreadPositions(t *testing.T) {
	o := &sigParams{items: make([]syntactic.Param, 3), names: []string{"", "opts", "alias"}}
	for _, tc := range []struct{ in, want, refused string }{
		{"...3", "...alias", ""},
		{"[...3]", "[...alias]", ""},
		{"f(...2, 1.5)", "f(...opts, 1.5)", ""},
		{`"...3" + x`, `"...3" + x`, ""},
		{"...4", "...4", ""},
		{"...3x", "...3x", ""},
		{"...alias", "...alias", ""},
		{"...1", "", "spreads parameter 1, which has no name"},
	} {
		got, err := o.spreadPositions(tc.in)
		if tc.refused != "" {
			if err == nil || !strings.Contains(err.Error(), tc.refused) {
				t.Errorf("%q: %q, %v; want refused %q", tc.in, got, err, tc.refused)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q: %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

// A change that drops an argument, or writes it more than once, says so where evaluating it may do
// something (a call, an increment, an assignment): the compiler cannot tell. A literal, a name or
// a field path is not named.
func TestSignatureNamesEvaluationsItChanges(t *testing.T) {
	for _, tc := range []struct {
		name, arg string // what the call passes for sep
		params    []string
		want      string
	}{
		{"dropped", "it.next()", []string{"parts"}, "No longer evaluated, as the parameter it was passed for is gone: src/use.ts:10 it.next()."},
		{"written twice", "it.next()", []string{"sep", "n: number <- sep.length", "parts"},
			"Evaluated more than once now, as a new argument names its parameter again: src/use.ts:10 it.next() (2 times)."},
		{"an increment dropped", "i++", []string{"parts"}, "src/use.ts:10 i++."},
		{"kept", "it.next()", []string{"parts: string[] <- [parts]", "sep"}, ""},
		{"a literal dropped", `", (x)"`, []string{"parts"}, ""},
		{"a field path dropped", "a.b.c", []string{"parts"}, ""},
		{"a comparison dropped", "a === b.c", []string{"parts"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, _ := sigTree(t)
			use := strings.Replace(sigUseSrc, `join(", "`, `join(`+tc.arg, 1)
			writeFiles(t, tr.root, map[string]string{"src/use.ts": use})
			p, err := planSignature(tr.graph(), tr.root, "Joiner.join", tc.params, noneBuilt, nil, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			out := strings.Join(p.summaryLines(nil), "\n")
			if tc.want == "" {
				if strings.Contains(out, "valuated") || !strings.HasPrefix(p.done(nil), "Nothing is left") {
					t.Errorf("says:\n%s\n%s", out, p.done(nil))
				}
				return
			}
			if !strings.Contains(out, tc.want) || !strings.HasPrefix(p.done(nil), "Left: whether anything relied on the 1 argument named above") {
				t.Errorf("lacks %q:\n%s\n%s", tc.want, out, p.done(nil))
			}
		})
	}
}
