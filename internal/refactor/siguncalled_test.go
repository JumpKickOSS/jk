package refactor

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// uncalledLang is one language's workspace for the uncalled opt-in: inv's reserve, called by an
// uncalled public function (open), a method overriding a library's interface method (write) and
// one a framework's annotation marks (handle), each passing nothing for the new parameter.
type uncalledLang struct {
	name             string
	rules            func(string) *protocol.RefactorRules
	invPath, invSrc  string
	invAfter         string // inv with the parameter added, for a call asked after the change
	shopPath, shop   string
	reserve, param   string // the address asked and the new parameter
	scheme           string // the symbols' prefix
	open, write      string // the functions' names in shop
	handle           string
	opened, openedOn string // open given the parameter, and open passing it on to reserve
	n                string // reserve's old parameter as declared
	retyped          string // the new parameter with another type than invAfter's
	elision          string // an elision an agent writes for "as it is"
}

var uncalledLangs = []uncalledLang{
	{name: "go", rules: goRules, invPath: "inv/inv.go", invSrc: chInvSrc,
		invAfter: strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1),
		shopPath: "shop/shop.go", shop: `package shop

import "m/inv"

var I inv.Inv

func Open(n int) { I.Reserve(n) }

type W struct{}

func (W) Write(n int) { I.Reserve(n) }

func Handle(n int) { I.Reserve(n) }
`, reserve: "inv.Inv.Reserve", param: `reason string <- "auto"`, scheme: "go gomod m v1 `m/",
		open: "Open", write: "Write", handle: "Handle",
		opened: "func Open(n int, reason string) {", openedOn: "func Open(n int, reason string) { I.Reserve(n, reason) }",
		n: "n int", retyped: "reason int <- 0", elision: "/* same */"},
	{name: "ts", invPath: "src/inv.ts", invSrc: "export class Inv {\n  reserve(n: number): void {}\n}\n",
		invAfter: "export class Inv {\n  reserve(n: number, reason: string): void {}\n}\n",
		shopPath: "src/shop.ts", shop: `import { Inv } from "./inv"
const I = new Inv()
export function open(n: number): void { I.reserve(n) }
export class W {
  write(n: number): void { I.reserve(n) }
}
export class H {
  @Get()
  handle(n: number): void { I.reserve(n) }
}
`, reserve: "Inv.reserve", param: `reason: string <- "auto"`, scheme: "lang . . . ",
		open: "open", write: "write", handle: "handle",
		opened: "export function open(n: number, reason: string): void {", openedOn: "export function open(n: number, reason: string): void { I.reserve(n, reason) }",
		n: "n: number", retyped: "reason: number <- 0", elision: "[...]"},
	{name: "java", invPath: "src/p/Inv.java", invSrc: "package p;\n\npublic class Inv {\n  public void reserve(int n) {}\n}\n",
		invAfter: "package p;\n\npublic class Inv {\n  public void reserve(int n, String reason) {}\n}\n",
		shopPath: "src/p/Shop.java", shop: `package p;

public class Shop {
  Inv inv;

  public void open(int n) { inv.reserve(n); }

  public void write(int n) { inv.reserve(n); }

  @GetMapping
  public void handle(int n) { inv.reserve(n); }
}
`, reserve: "Inv.reserve", param: `String reason <- "auto"`, scheme: "lang . . . ",
		open: "open", write: "write", handle: "handle",
		opened: "public void open(int n, String reason) {", openedOn: "public void open(int n, String reason) { inv.reserve(n, reason); }",
		n: "int n", retyped: "int reason <- 0", elision: "(...)"},
}

// tree is the language's workspace, inv as invSrc and shop as l.shop; declared, inv declaring the
// parameter (invAfter); passed, shop's calls passing "auto" for it. Both are what the change of
// inv leaves; declared alone is a hand edit of its declaration.
func (l uncalledLang) tree(t *testing.T, declared, passed bool) (*tree, *graph.Graph) {
	invSrc, shop := l.invSrc, l.shop
	if declared {
		invSrc = l.invAfter
	}
	if passed {
		shop = strings.NewReplacer("Reserve(n)", `Reserve(n, "auto")`, "reserve(n)", `reserve(n, "auto")`).Replace(shop)
	}
	t.Helper()
	tr := &tree{t: t, root: t.TempDir()}
	sym := func(s string) string { return l.scheme + s }
	var inv, res, shopPkg, w string
	switch l.name {
	case "go":
		tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
		inv, res, shopPkg, w = chInv, chRes, "shop`/", sym("shop`/W#")
	case "ts":
		inv, res, shopPkg, w = sym("src/inv/Inv#"), sym("src/inv/Inv#reserve()."), "src/shop/", sym("src/shop/W#")
	case "java":
		inv, res, shopPkg, w = sym("p/Inv#"), sym("p/Inv#reserve(int)."), "p/Shop#", sym("p/Shop#")
	}
	f := tr.file(l.invPath, invSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: inv, Kind: graph.KindType, Name: "Inv", Span: span(invSrc, lineOf(invSrc, "Inv"), "Inv", 0)},
		{Symbol: res, Kind: graph.KindMethod, Name: map[bool]string{true: "Reserve", false: "reserve"}[l.name == "go"], Parent: inv,
			Span: span(invSrc, lineOf(invSrc, "eserve("), map[bool]string{true: "Reserve", false: "reserve"}[l.name == "go"], 0)},
	}
	src := shop
	f = tr.file(l.shopPath, src, graph.Exact)
	call := map[bool]string{true: "Reserve", false: "reserve"}[l.name == "go"]
	decl := func(name, id string, kind graph.DeclKind, parent string) {
		f.Decls = append(f.Decls, graph.Decl{Symbol: id, Kind: kind, Name: name, Parent: parent, Span: span(src, lineOf(src, name+"("), name, 0)})
		f.Refs = append(f.Refs, graph.Ref{From: id, To: res, Rel: graph.RelCall, Span: span(src, lineOf(src, name+"("), call, 0)})
	}
	var open, write, handle string
	switch l.name {
	case "go":
		open, write, handle = sym(shopPkg+"Open()."), sym(shopPkg+"W#Write()."), sym(shopPkg+"Handle().")
		f.Decls = append(f.Decls, graph.Decl{Symbol: w, Kind: graph.KindType, Name: "W", Span: span(src, lineOf(src, "type W"), "W", 0)})
		decl("Open", open, graph.KindFunction, "")
		decl("Write", write, graph.KindMethod, w)
		decl("Handle", handle, graph.KindFunction, "")
	case "ts":
		open, write, handle = sym(shopPkg+"open()."), sym(shopPkg+"W#write()."), sym(shopPkg+"H#handle().")
		h := sym(shopPkg + "H#")
		f.Decls = append(f.Decls, graph.Decl{Symbol: w, Kind: graph.KindType, Subkind: "class", Name: "W", Span: span(src, lineOf(src, "class W"), "W", 0)},
			graph.Decl{Symbol: h, Kind: graph.KindType, Subkind: "class", Name: "H", Span: span(src, lineOf(src, "class H"), "H", 0)})
		decl("open", open, graph.KindFunction, "")
		decl("write", write, graph.KindMethod, w)
		decl("handle", handle, graph.KindMethod, h)
	case "java":
		open, write, handle = sym(shopPkg+"open(int)."), sym(shopPkg+"write(int)."), sym(shopPkg+"handle(int).")
		f.Decls = append(f.Decls, graph.Decl{Symbol: w, Kind: graph.KindType, Subkind: "class", Name: "Shop", Span: span(src, lineOf(src, "class Shop"), "Shop", 0)})
		decl("open", open, graph.KindMethod, w)
		decl("write", write, graph.KindMethod, w)
		decl("handle", handle, graph.KindMethod, w)
	}
	// write overrides a library's interface method; handle is a framework's, by its annotation.
	f.Refs = append(f.Refs,
		graph.Ref{From: write, To: "lang ext ext v1 `ext/io`/Writer#write().", Rel: graph.RelOverrides, Span: span(src, lineOf(src, l.write+"("), l.write, 0)},
		graph.Ref{From: handle, To: "lang ext ext v1 `ext/fw`/Get#", Rel: graph.RelReference, Context: "annotation", Span: span(src, lineOf(src, l.handle+"("), l.handle, 0)})
	return tr, tr.graph()
}

// The functions nothing in the workspace calls are the asker's to decide, before any edit (the
// second review of JK-KMJDM): uncalled true threads them too, inner calls included, and the answer
// names them as ones code outside must now pass the parameter to; false keeps them, passing what
// was stated; not said, where there are any, the change is refused untouched, asking, with both
// calls. An override of a library's method and a framework's function are kept whatever is asked.
func TestSignatureUncalled(t *testing.T) {
	quoted := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	for _, l := range uncalledLangs {
		openAddr := map[string]string{"go": "shop.Open", "ts": "src.shop.open", "java": "p.Shop.open(int)"}[l.name]
		t.Run(l.name+": true threads an uncalled public function and its inner call; an override and a framework's are kept", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, said(true), callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)[l.shopPath]
			if !strings.Contains(got, l.openedOn) {
				t.Errorf("open not threaded with its inner call:\n%s", got)
			}
			for _, kept := range []string{l.write + "(", l.handle + "("} {
				line := l.shop[strings.Index(l.shop, kept):]
				line = line[:strings.IndexByte(line, '\n')]
				want := strings.Replace(line, ")"+map[bool]string{true: "", false: ";"}[l.name != "java"]+" }", `, "auto")`+map[bool]string{true: "", false: ";"}[l.name != "java"]+" }", 1)
				if !strings.Contains(got, want) {
					t.Errorf("lacks %q, kept with the stated value:\n%s", want, got)
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done()
			for _, w := range []string{"Nothing in the workspace calls this one; it now takes reason. Code outside the workspace, or a framework that calls it by reflection or by name, must pass it: " + openAddr + ".",
				"Kept their parameters", "overrides or implements", "annotated @Get"} {
				if !strings.Contains(out, w) {
					t.Errorf("answer lacks %q:\n%s", w, out)
				}
			}
			if !strings.Contains(out, `still passes "auto": a runner or framework calls it, so its parameters stay as they are; 1 function that calls `) || !strings.Contains(out, `still passes "auto": it overrides or implements code outside the workspace, so its parameters cannot change.`) || strings.Contains(out, "Nothing is left") {
				t.Errorf("answer does not end with what is left:\n%s", out)
			}
		})
		t.Run(l.name+": false keeps the uncalled one, passing what was stated, says so in Left:, and ends with the call that threads it", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, said(false), callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := sigApplied(t, tr.root, p)[l.shopPath]; strings.Contains(got, l.opened) || strings.Count(got, `"auto")`) != 3 {
				t.Errorf("open threaded, or a call without the stated value:\n%s", got)
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done()
			try := callform.MCP.SignatureThreaded(l.reserve, []string{"...", l.param}, 1, said(true))
			for _, w := range []string{
				"Kept as uncalled=false asked: 1 function that calls " + l.reserve + ` directly still takes its old parameters and passes "auto", as nothing in the workspace calls it: ` + openAddr + ".",
				"Left: the function above that calls " + l.reserve + " keeps its old parameters, as uncalled=false asked; ",
				"\nTry: " + try + "\n  It takes the parameter too; whatever calls it from outside the workspace must pass it.",
			} {
				if !strings.Contains(out, w) {
					t.Errorf("answer lacks %q:\n%s", w, out)
				}
			}
			if strings.Contains(out, "Nothing is left") || strings.Count(out, openAddr) != 1 || !strings.HasSuffix(out, "must pass it.") {
				t.Errorf("answer says nothing is left, names open twice, or does not end with the call:\n%s", out)
			}
			// The Try: applies to the tree as this call left it, giving open the parameter.
			var params []string
			for _, q := range quoted.FindAllString(try[strings.Index(try, "params="):], -1) {
				s, _ := strconv.Unquote(q)
				params = append(params, s)
			}
			left, g2 := l.tree(t, true, true)
			p2, err := planThreaded(context.Background(), g2, left.root, l.reserve, params, noneBuilt, l.rules, 1, said(true), callform.MCP)
			if err != nil {
				t.Fatalf("%s on the tree as left: %v", try, err)
			}
			if got := sigApplied(t, left.root, p2)[l.shopPath]; !strings.Contains(got, l.openedOn) || strings.Count(got, `"auto")`) != 2 {
				t.Errorf("%s did not give open the parameter:\n%s", try, got)
			}
		})
		t.Run(l.name+": not said, refused untouched, asking, with two calls that apply", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			params := []string{"...", l.param}
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, params, noneBuilt, l.rules, 1, nil, callform.MCP)
			var ref *refusal
			if p != nil || !errors.As(err, &ref) || !strings.HasPrefix(ref.msg, "Nothing was edited: 1 function that would take the new parameter has no caller in the workspace ("+openAddr+"). Say whether it takes it too:") ||
				!strings.Contains(ref.msg, "It takes the parameter; whatever calls it from outside the workspace must pass it.") || !strings.Contains(ref.msg, `It keeps its parameters and passes "auto" itself.`) {
				t.Fatalf("got %v", err)
			}
			for _, on := range []bool{true, false} {
				try := callform.MCP.SignatureThreaded(l.reserve, params, 1, said(on))
				if !strings.Contains(ref.msg, "Try: "+try+"\n") {
					t.Errorf("lacks Try: %s:\n%s", try, ref.msg)
				}
				var got []string
				for _, q := range quoted.FindAllString(try[strings.Index(try, "params="):], -1) {
					s, _ := strconv.Unquote(q)
					got = append(got, s)
				}
				if _, err := planThreaded(context.Background(), g, tr.root, l.reserve, got, noneBuilt, l.rules, 1, said(on), callform.MCP); err != nil {
					t.Errorf("%s does not apply: %v", try, err)
				}
			}
		})
		t.Run(l.name+": the same call on the code it left: nothing edited", func(t *testing.T) {
			tr, g := l.tree(t, true, true)
			_, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, said(false), callform.MCP)
			var ref *refusal
			if !errors.As(err, &ref) || !strings.Contains(ref.msg, "already declares these parameters, and no call passes other arguments") {
				t.Errorf("got %v", err)
			}
		})
		t.Run(l.name+": uncalled alone threads one level", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 0, said(true), callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := sigApplied(t, tr.root, p)[l.shopPath]; !strings.Contains(got, l.openedOn) {
				t.Errorf("open not threaded:\n%s", got)
			}
		})
		t.Run(l.name+": a declaration edited by hand first, then the call: the calls lacking it are given it and threaded", func(t *testing.T) {
			tr, g := l.tree(t, true, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, said(true), callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			applied := sigApplied(t, tr.root, p)
			got := applied[l.shopPath]
			if !strings.Contains(got, l.openedOn) || strings.Count(got, `"auto")`) != 2 {
				t.Errorf("calls not given it, or open not threaded:\n%s", got)
			}
			if _, edited := applied[l.invPath]; edited {
				t.Errorf("the declaration, done, was edited:\n%s", applied[l.invPath])
			}
			out := strings.Join(p.summaryLines(nil), "\n")
			if !strings.Contains(out, l.reserve+" declares reason already: kept as declared") || strings.Contains(out, "parameters of "+l.reserve+" to") {
				t.Errorf("answer does not say the declaration was there, or names it changed:\n%s", out)
			}
		})
		t.Run(l.name+": declared with another type or at another place: refused untouched, saying which", func(t *testing.T) {
			tr, g := l.tree(t, true, false)
			for _, tc := range []struct {
				params []string
				want   string
			}{
				{[]string{"...", l.retyped}, "declares reason already, as `"},
				{[]string{l.param, "..."}, "declares reason already, as parameter 2, where the list puts it 1"},
			} {
				_, err := planThreaded(context.Background(), g, tr.root, l.reserve, tc.params, noneBuilt, l.rules, 1, said(false), callform.MCP)
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.want) {
					t.Errorf("%v: got %v, want a refusal with %q", tc.params, err, tc.want)
				}
			}
		})
		t.Run(l.name+": an elision for an old parameter keeps what the calls passed, said", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{l.n + " <- " + l.elision, l.param}, noneBuilt, l.rules, 0, said(false), callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := sigApplied(t, tr.root, p)[l.shopPath]; strings.Count(got, `(n, "auto")`) != 3 || strings.Contains(got, l.elision) {
				t.Errorf("the calls do not pass what they passed and the stated value:\n%s", got)
			}
			if out := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(out, "Read "+strconv.Quote(l.elision)+" as what the calls passed for "+l.n+", kept.") {
				t.Errorf("answer does not say the elision was read:\n%s", out)
			}
		})
		t.Run(l.name+": a value that is no expression is refused before any edit, its Try: the form, never a value in its place", func(t *testing.T) {
			tr, g := l.tree(t, false, false)
			decl, _, _ := strings.Cut(l.param, " <- ")
			for _, tc := range []struct {
				arg, want string
			}{
				{l.elision, "is a new parameter, so " + strconv.Quote(l.elision) + " stands for nothing its calls passed"},
				{`"auto" +`, "does not read as one expression"},
			} {
				_, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", decl + " <- " + tc.arg}, noneBuilt, l.rules, 0, said(false), callform.MCP)
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.want) || !strings.Contains(ref.msg, "Try: ") {
					t.Fatalf("%s: got %v, want a refusal with %q and a Try:", tc.arg, err, tc.want)
				}
				try := ref.msg[strings.Index(ref.msg, "Try: ")+len("Try: "):]
				var params []string
				for _, q := range quoted.FindAllString(try[strings.Index(try, "params="):], -1) {
					s, _ := strconv.Unquote(q)
					params = append(params, s)
				}
				if !slices.Contains(params, decl+" <- <expression>") {
					t.Errorf("%s: the Try: puts a value in the asker's place", try)
				}
				if _, err := planThreaded(context.Background(), g, tr.root, l.reserve, params, noneBuilt, l.rules, 0, said(false), callform.MCP); err == nil || !strings.Contains(err.Error(), "still holds <expression>") {
					t.Errorf("%s: asking with the form as it is: %v, want a refusal for its <expression>", try, err)
				}
			}
		})
	}
	t.Run("nothing kept: Nothing is left", func(t *testing.T) {
		tr, g := chainTree(t)
		p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", []string{"...", `reason string <- "auto"`}, noneBuilt, goRules, 0, said(false), callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		if out := p.done(); !strings.HasPrefix(out, "Nothing is left: ") {
			t.Errorf("got %q", out)
		}
	})
}
