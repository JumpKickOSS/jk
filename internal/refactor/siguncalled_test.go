package refactor

import (
	"context"
	"errors"
	"regexp"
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
		opened: "func Open(n int, reason string) {", openedOn: "func Open(n int, reason string) { I.Reserve(n, reason) }"},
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
		opened: "export function open(n: number, reason: string): void {", openedOn: "export function open(n: number, reason: string): void { I.reserve(n, reason) }"},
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
		opened: "public void open(int n, String reason) {", openedOn: "public void open(int n, String reason) { inv.reserve(n, reason); }"},
}

// tree is the language's workspace, inv as invSrc and shop as l.shop; after, both as the change
// to inv left them (its calls passing "auto").
func (l uncalledLang) tree(t *testing.T, after bool) (*tree, *graph.Graph) {
	invSrc, shop := l.invSrc, l.shop
	if after {
		invSrc = l.invAfter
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

// The uncalled opt-in (the review of JK-KMJDM): the asker, who knows whether the workspace is an
// application (its public functions called by nothing outside it) or a library, threads the
// functions nothing in the workspace calls too, inner calls included, and the answer names them
// as ones whose outside callers must now pass the parameter; an override of a library's method
// and a framework's function are kept whatever is asked. Without it they are kept, and the answer
// ends Left: with the call that gives them the parameter on the changed code, which applies.
func TestSignatureUncalled(t *testing.T) {
	quoted := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	for _, l := range uncalledLangs {
		t.Run(l.name+": uncalled threads an uncalled public function and its inner call; an override and a framework's are kept", func(t *testing.T) {
			tr, g := l.tree(t, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, true, callform.MCP)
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
			for _, w := range []string{"Callers outside the workspace must now pass the new parameters to ", "(uncalled=true)", "Kept their parameters", "overrides or implements", "annotated @Get"} {
				if !strings.Contains(out, w) {
					t.Errorf("answer lacks %q:\n%s", w, out)
				}
			}
			if !strings.Contains(out, "Left: the 2 functions kept") || strings.Contains(out, "Nothing is left") {
				t.Errorf("answer does not end with what is left:\n%s", out)
			}
		})
		t.Run(l.name+": without it the uncalled one is kept, Left: gives the call, which applies on the changed code", func(t *testing.T) {
			tr, g := l.tree(t, false)
			p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, false, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := sigApplied(t, tr.root, p)[l.shopPath]; strings.Contains(got, l.opened) {
				t.Errorf("open threaded without uncalled:\n%s", got)
			}
			out := p.done()
			at := strings.Index(out, "(an application's, not a library's): ")
			if !strings.HasPrefix(out, "Left: the 3 functions kept (1 that nothing in the workspace calls") || at < 0 {
				t.Fatalf("no Left: line offering the call:\n%s", out)
			}
			try := out[at+len("(an application's, not a library's): "):]
			try = try[:strings.Index(try, "propagate=true)")+len("propagate=true)")]
			if !strings.HasPrefix(try, "signature(address=") || !strings.Contains(try, "propagate=true") {
				t.Fatalf("not a call: %q", try)
			}
			// The call, asked on the changed code: open takes the parameter and passes it on.
			addr, _ := strconv.Unquote(quoted.FindString(try))
			var params []string
			for _, q := range quoted.FindAllString(try[strings.Index(try, "params="):], -1) {
				s, _ := strconv.Unquote(q)
				params = append(params, s)
			}
			tr2, g2 := l.tree(t, true)
			p2, err := planThreaded(context.Background(), g2, tr2.root, addr, params, noneBuilt, l.rules, 1, false, callform.MCP)
			if err != nil {
				t.Fatalf("%s: %v", try, err)
			}
			if got := sigApplied(t, tr2.root, p2)[l.shopPath]; !strings.Contains(got, l.openedOn) {
				t.Errorf("%s did not pass the parameter on:\n%s", try, got)
			}
			if out := strings.Join(p2.summaryLines(nil), "\n"); !strings.Contains(out, `Passing the new parameter on in place of "auto", as stated`) {
				t.Errorf("answer lacks the passing on:\n%s", out)
			}
		})
		t.Run(l.name+": uncalled without propagate is refused with the call", func(t *testing.T) {
			tr, g := l.tree(t, false)
			_, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 0, true, callform.MCP)
			var ref *refusal
			want := "Try: " + callform.MCP.SignatureThreaded(l.reserve, []string{"...", l.param}, 1, true)
			if !errors.As(err, &ref) || !strings.Contains(ref.msg, "which only propagate=true does") || !strings.Contains(ref.msg, want) {
				t.Fatalf("got %v, want a refusal with %q", err, want)
			}
		})
	}
	t.Run("nothing kept: Nothing is left", func(t *testing.T) {
		tr, g := chainTree(t)
		p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", []string{"...", `reason string <- "auto"`}, noneBuilt, goRules, 0, false, callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		if out := p.done(); !strings.HasPrefix(out, "Nothing is left: ") {
			t.Errorf("got %q", out)
		}
	})
}
