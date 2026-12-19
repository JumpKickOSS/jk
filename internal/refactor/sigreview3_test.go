package refactor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// r3Decl is a declaration of a third-review case: its symbol, kind, name, a marker on its line
// and its parent.
type r3Decl struct {
	sym        string
	kind       graph.DeclKind
	name, line string
	parent     string
}

// r3Ref is a reference: from, to, rel, a marker on its line, the word and which one on the line.
type r3Ref struct {
	from, to, rel, line, word string
	n                         int
}

type r3File struct {
	path, src string
	decls     []r3Decl
	refs      []r3Ref
}

// r3Tree is a workspace of files of any language (a Go module where gomod).
func r3Tree(t *testing.T, gomod bool, files ...r3File) (*tree, *graph.Graph) {
	t.Helper()
	tr := &tree{t: t, root: t.TempDir()}
	if gomod {
		tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
	}
	for _, fl := range files {
		f := tr.file(fl.path, fl.src, graph.Exact)
		for _, d := range fl.decls {
			f.Decls = append(f.Decls, graph.Decl{Symbol: d.sym, Kind: d.kind, Name: d.name, Parent: d.parent, Span: span(fl.src, lineOf(fl.src, d.line), d.name, 0)})
		}
		for _, r := range fl.refs {
			f.Refs = append(f.Refs, graph.Ref{From: r.from, To: r.to, Rel: r.rel, Span: span(fl.src, lineOf(fl.src, r.line), r.word, r.n)})
		}
	}
	return tr, tr.graph()
}

// snapshot is every file under root with its text.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			out[p] = string(b)
		}
		return nil
	})
	return out
}

const (
	r3TS     = "lang . . . "
	r3InvT   = r3TS + "src/inv/Inv#"
	r3ResT   = r3TS + "src/inv/Inv#reserve()."
	r3InvTS  = "export class Inv {\n  reserve(n: number): void {}\n}\n"
	r3InvJS  = "export class Inv {\n  reserve(n) {}\n}\n"
	r3JInvT  = r3TS + "p/Inv#"
	r3JResT  = r3TS + "p/Inv#reserve(int)."
	r3JInv   = "package p;\n\npublic class Inv {\n  public void reserve(int n) {}\n}\n"
	r3GoShop = "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\n"
)

func r3Inv(path, src string) r3File {
	return r3File{path: path, src: src, decls: []r3Decl{{r3InvT, graph.KindType, "Inv", "class Inv", ""}, {r3ResT, graph.KindMethod, "reserve", "reserve(", r3InvT}}}
}

// r3TSShop is src/shop.ts (or another path) holding functions open, calling reserve, and go,
// calling open, each declared at "function <name>".
func r3TSShop(path, src string) r3File {
	mod := strings.TrimSuffix(strings.TrimPrefix(path, ""), filepath.Ext(path))
	open, gof := r3TS+mod+"/open().", r3TS+mod+"/go()."
	return r3File{path: path, src: src,
		decls: []r3Decl{{open, graph.KindFunction, "open", "function open", ""}, {gof, graph.KindFunction, "go", "function go", ""}},
		refs:  []r3Ref{{open, r3ResT, graph.RelCall, "function open", "reserve", 0}, {gof, open, graph.RelCall, "function go", "open", 0}}}
}

func r3JavaFiles(shop, other string) []r3File {
	shopT, open := r3TS+"p/Shop#", r3TS+"p/Shop#open(int)."
	otherT, gof := r3TS+"p/Other#", r3TS+"p/Other#go(int)."
	return []r3File{
		{path: "src/p/Inv.java", src: r3JInv, decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}},
		{path: "src/p/Shop.java", src: shop, decls: []r3Decl{{shopT, graph.KindType, "Shop", "class Shop", ""}, {open, graph.KindMethod, "open", "void open(", shopT}},
			refs: []r3Ref{{open, r3JResT, graph.RelCall, "void open(", "reserve", 0}}},
		{path: "src/p/Other.java", src: other, decls: []r3Decl{{otherT, graph.KindType, "Other", "class Other", ""}, {gof, graph.KindMethod, "go", "void go(", otherT}},
			refs: []r3Ref{{gof, open, graph.RelCall, "void go(", "open", 0}}},
	}
}

// r3GoAB is the Go module: inv's Reserve, shop's A (holding src's A) calling it and B calling A.
func r3GoAB(src string) []r3File {
	inv := r3File{path: "inv/inv.go", src: rvInvNew, decls: []r3Decl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}}
	shop := r3File{path: "shop/shop.go", src: r3GoShop + src,
		decls: []r3Decl{{thSym("A()"), graph.KindFunction, "A", "func A", ""}, {thSym("B()"), graph.KindFunction, "B", "func B", ""}},
		refs:  []r3Ref{{thSym("A()"), chRes, graph.RelCall, "I.Reserve(", "Reserve", 0}, {thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0}}}
	return []r3File{inv, shop}
}

// r3GoMultiB is r3GoAB with B's body over lines: pre, then its call of A.
func r3GoMultiB(pre string) []r3File {
	fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) {\n" + pre + "\tA(n)\n}\n")
	fs[1].refs[1] = r3Ref{thSym("B()"), thSym("A()"), graph.RelCall, "\tA(n)", "A", 0}
	return fs
}

// r3GoWhy is a Go workspace where A's call of Reserve sees no why and C's does (its parameter).
func r3GoWhy() []r3File {
	fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n\nfunc C(n int, why string) { I.Reserve(n) }\n\nfunc D() { C(1, \"x\") }\n")
	fs[1].decls = append(fs[1].decls, r3Decl{thSym("C()"), graph.KindFunction, "C", "func C", ""}, r3Decl{thSym("D()"), graph.KindFunction, "D", "func D", ""})
	fs[1].refs = append(fs[1].refs, r3Ref{thSym("C()"), chRes, graph.RelCall, "func C", "Reserve", 0}, r3Ref{thSym("D()"), thSym("C()"), graph.RelCall, "func D", "C", 0})
	return fs
}

func goRulesWith(f func(r *protocol.RefactorRules)) func(string) *protocol.RefactorRules {
	return func(id string) *protocol.RefactorRules {
		r := goRules(id)
		f(r)
		return r
	}
}

// The third independent review of JK-KMJDM (96180c35), its probes as cases. Each rule is narrow
// enough to be plainly true. A caller is threaded only where the first alternative is a literal
// by the syntax tree (F1); the placeholder is replaced only as the argument of a call of a function
// the change changes (F2); a method where interfaces are implicit is never threaded (F3); the
// target's body reading the new name undeclared refuses the change (F4); a variadic caller, and
// one whose file does not see the new type, keep their parameters (F5); every Try: carries the
// asker's propagate and uncalled, a bound one differs from the call refused, an unparsable value's
// shows the form, and the unseen refusal under threading says what threads (F6); a refusal says
// what would be kept, the kept line tells stated from own, an untyped file's function and one
// reading arguments keep their parameters (F7).
func TestSignatureThirdReview(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	tsAuto := []string{"...", `reason: string <- "auto"`}
	tsTree := func(shop string) []r3File {
		return []r3File{r3Inv("src/inv.ts", r3InvTS), r3TSShop("src/shop.ts", shop)}
	}
	tsShop := func(openSig, openBody string) string {
		return "import { Inv } from \"./inv\"\nconst I = new Inv()\nexport function open(" + openSig + "): void { " + openBody + " }\nexport function go(n: number): void { open(n) }\n"
	}
	tests := []struct {
		name     string
		files    []r3File
		gomod    bool
		address  string
		params   []string
		levels   int
		uncalled *bool
		rules    func(string) *protocol.RefactorRules
		form     callform.Form
		refused  string   // the refusal holds it; nothing is edited
		want     []string // in the files after
		lines    []string // in the answer (or the refusal)
		lacks    []string // in neither the files nor the answer (nor the refusal)
	}{
		// F1: a literal by the syntax tree threads; nothing else does.
		{name: "F1: this.tag means another object in the caller: kept, passed as written",
			files: []r3File{r3Inv("src/inv.ts", r3InvTS), {path: "src/shop.ts", src: "import { Inv } from \"./inv\"\nconst I = new Inv()\nexport class A {\n  tag = \"a\"\n  run(n: number): void { I.reserve(n) }\n}\nexport class B {\n  tag = \"b\"\n  a = new A()\n  go(n: number): void { this.a.run(n) }\n}\n",
				decls: []r3Decl{{r3TS + "src/shop/A#", graph.KindType, "A", "class A", ""}, {r3TS + "src/shop/A#run().", graph.KindMethod, "run", "run(n", r3TS + "src/shop/A#"},
					{r3TS + "src/shop/B#", graph.KindType, "B", "class B", ""}, {r3TS + "src/shop/B#go().", graph.KindMethod, "go", "go(n", r3TS + "src/shop/B#"}},
				refs: []r3Ref{{r3TS + "src/shop/A#run().", r3ResT, graph.RelCall, "run(n", "reserve", 0}, {r3TS + "src/shop/B#go().", r3TS + "src/shop/A#run().", graph.RelCall, "go(n", "run", 0}}}},
			address: "Inv.reserve", params: []string{"...", "reason: string <- this.tag"}, levels: 1, uncalled: said(false),
			want:  []string{"run(n: number): void { I.reserve(n, this.tag) }", "go(n: number): void { this.a.run(n) }"},
			lines: []string{"Kept their parameters, their calls passing their own: A.run (its argument (this.tag) is not a literal, so it is passed as written)."},
			lacks: []string{"this.a.run(n, this.tag)"}},
		{name: "F1: a template with a substitution reads the caller's names: kept",
			files:   []r3File{r3Inv("src/inv.ts", r3InvTS), r3TSShop("src/shop.ts", "import { Inv } from \"./inv\"\nconst I = new Inv()\nconst site = \"east\"\nexport function open(n: number): void { I.reserve(n) }\nexport function go(n: number): void { open(n) }\n")},
			address: "Inv.reserve", params: []string{"...", "reason: string <- `${site}`"}, levels: 1, uncalled: said(false),
			lines: []string{"src.shop.open (its argument (`${site}`) is not a literal, so it is passed as written)"},
			lacks: []string{"open(n, `${site}`)"}},
		{name: "F1: a template's substitution a call does not see is unseen, never written",
			files: tsTree(tsShop("n: number", "I.reserve(n)")), address: "Inv.reserve", params: []string{"...", "reason: string <- `${why}`"},
			refused: "1 call sees nothing to pass for reason: the argument \"`${why}`\" reads why"},
		{name: "F1: a template with no substitution is a literal: threaded",
			files: tsTree(tsShop("n: number", "I.reserve(n)")), address: "Inv.reserve", params: []string{"...", "reason: string <- `auto`"}, levels: 1, uncalled: said(false),
			want: []string{"export function open(n: number, reason: string): void { I.reserve(n, reason) }", "open(n, `auto`)"}},
		{name: "F1: a negative number and null are literals: threaded",
			files: tsTree(tsShop("n: number", "I.reserve(n)")), address: "Inv.reserve", params: []string{"...", "k: number <- -1", "r: string | null <- null"}, levels: 1, uncalled: said(false),
			want: []string{"open(n, -1, null)"}},
		{name: "F1: Go new(int) is a fresh value at each call: kept",
			files: r3GoAB("func A(n int) {\n\tfor i := 0; i < n; i++ {\n\t\tI.Reserve(i)\n\t}\n}\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "cnt *int <- new(int)"}, levels: 1, uncalled: said(false), rules: goRules,
			want:  []string{"I.Reserve(i, new(int))", "func B(n int) { A(n) }"},
			lines: []string{"shop.A (its argument (new(int)) is not a literal, so it is passed as written)"}},
		{name: "F1: a Go composite literal is no literal: kept",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "seen map[int]bool <- map[int]bool{}"}, levels: 1, uncalled: said(false), rules: goRules,
			want: []string{"func B(n int) { A(n) }"}, lacks: []string{"A(n, map"}},
		{name: "F1: Java this.name is the caller's own field: kept",
			files:   r3JavaFiles("package p;\n\npublic class Shop {\n  String name = \"shop\";\n  Inv inv;\n  public void open(int n) { inv.reserve(n); }\n}\n", "package p;\n\npublic class Other {\n  String name = \"other\";\n  Shop shop;\n  public void go(int n) { shop.open(n); }\n}\n"),
			address: "Inv.reserve", params: []string{"...", "String reason <- this.name"}, levels: 1, uncalled: said(false),
			want: []string{"inv.reserve(n, this.name)", "shop.open(n); }"}, lacks: []string{"shop.open(n, this.name)"}},
		{name: "F1: Java new Object() is a fresh value: kept",
			files:   r3JavaFiles("package p;\n\npublic class Shop {\n  Inv inv;\n  public void open(int n) { inv.reserve(n); }\n}\n", "package p;\n\npublic class Other {\n  Shop shop;\n  public void go(int n) { shop.open(n); }\n}\n"),
			address: "Inv.reserve", params: []string{"...", "Object lock <- new Object()"}, levels: 1, uncalled: said(false),
			lacks: []string{"shop.open(n, new Object())"}},
		{name: "F1: Java super.toString() is the caller's own: kept",
			files:   r3JavaFiles("package p;\n\npublic class Shop {\n  Inv inv;\n  public void open(int n) { inv.reserve(n); }\n}\n", "package p;\n\npublic class Other {\n  Shop shop;\n  public void go(int n) { shop.open(n); }\n}\n"),
			address: "Inv.reserve", params: []string{"...", "String reason <- super.toString()"}, levels: 1, uncalled: said(false),
			lacks: []string{"shop.open(n, super.toString())"}},
		{name: "F1: a Java string literal threads, as the ladder states it",
			files:   r3JavaFiles("package p;\n\npublic class Shop {\n  Inv inv;\n  public void open(int n) { inv.reserve(n); }\n}\n", "package p;\n\npublic class Other {\n  Shop shop;\n  public void go(int n) { shop.open(n); }\n}\n"),
			address: "Inv.reserve", params: []string{"...", `String reason <- "auto"`}, levels: 1, uncalled: said(false),
			want: []string{"public void open(int n, String reason) { inv.reserve(n, reason); }", `shop.open(n, "auto");`}},

		// F2: the placeholder is replaced only as a changed function's argument.
		{name: "F2: neither a string's text nor another function's argument is replaced",
			files: func() []r3File {
				fs := r3GoAB("func other(ctx context.Context) {}\n\nfunc A(n int) {\n\tother(context.TODO())\n\tfmt.Println(\"pass context.TODO() here\")\n\tI.Reserve(n)\n}\n\nfunc B(n int) { A(n) }\n")
				fs[1].src = strings.Replace(fs[1].src, "import \"m/inv\"", "import (\n\t\"context\"\n\t\"fmt\"\n\n\t\"m/inv\"\n)", 1)
				fs[1].decls = append(fs[1].decls, r3Decl{thSym("other()"), graph.KindFunction, "other", "func other", ""})
				fs[1].refs = append(fs[1].refs, r3Ref{thSym("A()"), thSym("other()"), graph.RelCall, "\tother(context", "other", 0})
				return fs
			}(), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "ctx context.Context"}, levels: 1, uncalled: said(false), rules: goRules,
			want:  []string{"func A(n int, ctx context.Context) {\n\tother(context.TODO())\n\tfmt.Println(\"pass context.TODO() here\")\n\tI.Reserve(n, ctx)"},
			lacks: []string{"pass ctx here", "other(ctx)", "Passing the new parameter in place of"}},
		{name: "F2: a changed function's argument that was the placeholder is the new parameter",
			files: []r3File{{path: "inv/inv.go", src: "package inv\n\nimport \"context\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(ctx context.Context, n int) {}\n",
				decls: []r3Decl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}},
				{path: "shop/shop.go", src: "package shop\n\nimport (\n\t\"context\"\n\n\t\"m/inv\"\n)\n\nvar I inv.Inv\n\nfunc other(ctx context.Context) {}\n\nfunc A(n int) {\n\tother(context.TODO())\n\tI.Reserve(context.TODO(), n)\n}\n",
					decls: []r3Decl{{thSym("A()"), graph.KindFunction, "A", "func A", ""}, {thSym("other()"), graph.KindFunction, "other", "func other", ""}},
					refs:  []r3Ref{{thSym("A()"), chRes, graph.RelCall, "I.Reserve(", "Reserve", 0}, {thSym("A()"), thSym("other()"), graph.RelCall, "\tother(context", "other", 0}}}},
			gomod: true, address: "shop.A, inv.Inv.Reserve", params: []string{"ctx context.Context <- ctx", "..."}, rules: goRules,
			want:  []string{"func A(ctx context.Context, n int) {\n\tother(context.TODO())\n\tI.Reserve(ctx, n)"},
			lines: []string{"Passing the new parameter in place of context.TODO() in the functions given it: shop/shop.go:15."}},

		// F3: a method where interfaces are implicit keeps its parameters, called or not.
		{name: "F3: a Go method with callers may satisfy json.Marshaler: kept",
			files: []r3File{{path: "inv/inv.go", src: rvInvNew, decls: []r3Decl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}},
				{path: "shop/shop.go", src: r3GoShop + "type T struct{}\n\nfunc (T) MarshalJSON() ([]byte, error) { I.Reserve(1); return nil, nil }\n\nfunc B() { T{}.MarshalJSON() }\n",
					decls: []r3Decl{{"go gomod m v1 `m/shop`/T#", graph.KindType, "T", "type T", ""}, {"go gomod m v1 `m/shop`/T#MarshalJSON().", graph.KindMethod, "MarshalJSON", ") MarshalJSON(", "go gomod m v1 `m/shop`/T#"}, {thSym("B()"), graph.KindFunction, "B", "func B", ""}},
					refs:  []r3Ref{{"go gomod m v1 `m/shop`/T#MarshalJSON().", chRes, graph.RelCall, ") MarshalJSON(", "Reserve", 0}, {thSym("B()"), "go gomod m v1 `m/shop`/T#MarshalJSON().", graph.RelCall, "func B", "MarshalJSON", 0}}}},
			gomod: true, address: "inv.Inv.Reserve", params: auto, levels: 1, uncalled: said(false),
			rules: goRulesWith(func(r *protocol.RefactorRules) { r.ImplicitInterfaces = true }),
			want:  []string{`func (T) MarshalJSON() ([]byte, error) { I.Reserve(1, "auto"); return nil, nil }`},
			lines: []string{"shop.T.MarshalJSON (" + implicitWhy + ")"},
			lacks: []string{"MarshalJSON(reason string)"}},
		{name: "F3: plain functions are threaded as before where interfaces are implicit",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: auto, levels: 1, uncalled: said(false), rules: goRulesWith(func(r *protocol.RefactorRules) { r.ImplicitInterfaces = true }),
			want: []string{"func A(n int, reason string) { I.Reserve(n, reason) }", `func B(n int) { A(n, "auto") }`}},

		// F4: the target's body reading the new name, undeclared, refuses before any edit.
		{name: "F4: a Java target reading an inherited field of the name: refused",
			files: []r3File{{path: "src/p/Inv.java", src: "package p;\n\npublic class Inv extends Base {\n  public void reserve(int n) { log(reason); }\n}\n",
				decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}},
				refs:  []r3Ref{{r3JResT, "lang ext ext v1 `ext`/Base#reason.", graph.RelRead, "log(reason)", "reason", 0}}}},
			address: "Inv.reserve", params: []string{"...", `String reason <- "auto"`},
			refused: "Nothing was edited: Inv.reserve reads reason at src/p/Inv.java:4, which it does not declare"},
		{name: "F4: a TypeScript target reading an import of the name: refused",
			files:   []r3File{r3Inv("src/inv.ts", "import { reason } from \"./r\"\nexport class Inv {\n  reserve(n: number): void { log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "reads reason at src/inv.ts:3"},
		{name: "F4: a Go target reading a package variable of the name: refused",
			files: []r3File{{path: "inv/inv.go", src: "package inv\n\nvar reason = \"pkg\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { _ = reason }\n",
				decls: []r3Decl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}}},
			gomod: true, address: "inv.Inv.Reserve", params: auto, rules: goRules, refused: "reads reason at inv/inv.go:7"},
		{name: "F4: a local of the name in the target's body is its own: changed",
			files:   []r3File{r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { const reason = 1; log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, want: []string{"reserve(n: number, reason: string)"}},

		// F5: what the caller's list or file cannot take keeps its parameters.
		{name: "F5: a Go variadic caller: kept",
			files: r3GoAB("func A(n int, xs ...int) { I.Reserve(n) }\n\nfunc B(n int) { A(n, 1, 2) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: auto, levels: 1, uncalled: said(false), rules: goRules,
			lines: []string{"shop.A (it takes a variable number of arguments)"}, lacks: []string{"xs ...int, reason"}},
		{name: "F5: a TypeScript rest caller: kept",
			files:   tsTree(tsShop("n: number, ...xs: number[]", "I.reserve(n)")),
			address: "Inv.reserve", params: tsAuto, levels: 1, uncalled: said(false),
			lines: []string{"src.shop.open (it takes a variable number of arguments)"}, lacks: []string{"xs: number[], reason"}},
		{name: "F5: a Java varargs caller: kept",
			files: []r3File{{path: "src/p/Inv.java", src: r3JInv, decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}},
				{path: "src/p/Shop.java", src: "package p;\n\npublic class Shop {\n  Inv inv;\n  public void open(int n, int... xs) { inv.reserve(n); }\n  public void go(int n) { open(n, 1, 2); }\n}\n",
					decls: []r3Decl{{r3TS + "p/Shop#", graph.KindType, "Shop", "class Shop", ""}, {r3TS + "p/Shop#open(+1).", graph.KindMethod, "open", "void open(", r3TS + "p/Shop#"}, {r3TS + "p/Shop#go(int).", graph.KindMethod, "go", "void go(", r3TS + "p/Shop#"}},
					refs:  []r3Ref{{r3TS + "p/Shop#open(+1).", r3JResT, graph.RelCall, "void open(", "reserve", 0}, {r3TS + "p/Shop#go(int).", r3TS + "p/Shop#open(+1).", graph.RelCall, "void go(", "open", 0}}}},
			address: "Inv.reserve", params: []string{"...", `String reason <- "auto"`}, levels: 1, uncalled: said(false),
			lines: []string{"(it takes a variable number of arguments)"}, lacks: []string{"int... xs, String reason"}},
		{name: "F5: a type the caller's file does not see as written: kept, never written there",
			files: func() []r3File {
				fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n")
				fs[0].src = "package inv\n\ntype Inv struct{}\n\ntype Reason string\n\nfunc (Inv) Reserve(n int) {}\n"
				fs[0].decls = append(fs[0].decls, r3Decl{"go gomod m v1 `m/inv`/Reason#", graph.KindType, "Reason", "type Reason", ""})
				return fs
			}(), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", `reason Reason <- "auto"`}, levels: 1, uncalled: said(false), rules: goRules,
			want:  []string{`func A(n int) { I.Reserve(n, "auto") }`},
			lines: []string{"shop.A (its file does not see the type Reason as written (Reason))"},
			lacks: []string{"reason Reason) { I"}},
		{name: "F5, F7: an optional parameter the call leaves out: kept, saying what the call passes",
			files:   tsTree(tsShop("n: number, tag?: string", "I.reserve(n)")),
			address: "Inv.reserve", params: tsAuto, levels: 1, uncalled: said(false),
			lines: []string{"src.shop.open (a call of it at src/shop.ts:4 passes nothing for tag, which the new list puts before an argument it passes)"}},

		// F6: Try: lines.
		{name: "F6: an unparsable value: the form with propagate and uncalled as given, no value in its place",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", `reason string <- "a", "b"`}, levels: 1, uncalled: said(false), rules: goRules,
			refused: `Try: signature(address="inv.Inv.Reserve", params=["...", "reason string <- <expression>"], propagate=true, uncalled=false)`,
			lacks:   []string{`<- \"\"`}},
		{name: "F6: an elision for a new parameter: the form, no zero",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", `reason string <- /* same */`}, levels: 2, uncalled: said(false), rules: goRules,
			refused: `params=["...", "reason string <- <expression>"], propagate=2, uncalled=false)`},
		{name: "F6, G1: unseen under threading: the Try: keeps the asker's value first, propagate and uncalled carried",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "reason string <- why"}, levels: 2, uncalled: said(false), rules: goRules,
			refused: "With why first, a call that sees it passes it and one that does not passes the last alternative as written, each keeping its parameters; to thread instead, state a literal first.",
			lines:   []string{`Try: signature(address="inv.Inv.Reserve", params=["...", "reason string <- why else \"\""], propagate=2, uncalled=false)`},
			lacks:   []string{`"reason string <- \"\""`}},
		{name: "F6, G1: unseen under threading, the CLI's form",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true, form: callform.CLI,
			address: "inv.Inv.Reserve", params: []string{"...", "reason string <- why"}, levels: 2, uncalled: said(false), rules: goRules,
			refused: `Try: jk code signature inv.Inv.Reserve ... 'reason string <- why else ""' --propagate=2 --uncalled=false`},
		{name: "G1: unseen under threading where one call sees the name: the Try: keeps it there",
			files: r3GoWhy(), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "reason string <- why"}, levels: 1, uncalled: said(false), rules: goRules,
			refused: `Try: signature(address="inv.Inv.Reserve", params=["...", "reason string <- why else \"\""], propagate=true, uncalled=false)`},
		{name: "G1: that Try: applied: the call that sees why passes it, the other the zero, neither threads",
			files: r3GoWhy(), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", `reason string <- why else ""`}, levels: 1, uncalled: said(false), rules: goRules,
			want: []string{`func A(n int) { I.Reserve(n, "") }`, "func B(n int) { A(n) }",
				"func C(n int, why string) { I.Reserve(n, why) }", `func D() { C(1, "x") }`},
			lines: []string{"shop.C (its argument (why) is not a literal, so it is passed as written)", `shop.A (its argument ("") is a later alternative, passed as written)`},
			lacks: []string{"A(n int, reason", "why string, reason", `C(1, "x", "")`, `A(n, "")`}},
		{name: "F6: unseen without threading: the last alternative, as before, uncalled carried",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "reason string <- why"}, rules: goRules,
			refused: `Say what they pass after "else", as the last alternative: signature(address="inv.Inv.Reserve", params=["...", "reason string <- why else \"\""])`,
			lacks:   []string{"threads nothing"}},
		{name: "F6: the later alternative's Left: says it passes that alternative, not a value of its own",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", `reason string <- why else ""`}, levels: 2, uncalled: said(false), rules: goRules,
			lines: []string{`Left: 1 function that calls inv.Inv.Reserve passes "", a later alternative, as written, and keeps its parameters`},
			lacks: []string{"a value of its own"}},

		// G2: a literal written as a name a scope may declare.
		{name: "G2: Go true where a caller declares a local true: kept, never spliced there",
			files: r3GoMultiB("\ttrue := n > 5\n\t_ = true\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "ok bool <- true"}, levels: 1, uncalled: said(false), rules: goRules,
			want:  []string{"func A(n int) { I.Reserve(n, true) }", "\tA(n)\n"},
			lines: []string{"shop.A (shop/shop.go, where it is called, declares a name true)"},
			lacks: []string{"A(n, true)", "A(n int, ok bool)"}},
		{name: "G2: Go nil where another file of the caller's package declares nil: kept",
			files: func() []r3File {
				fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n")
				return append(fs, r3File{path: "shop/names.go", src: "package shop\n\nvar nil = &struct{}{}\n"})
			}(), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "p *struct{} <- nil"}, levels: 1, uncalled: said(false), rules: goRules,
			want:  []string{"func A(n int) { I.Reserve(n, nil) }", "func B(n int) { A(n) }"},
			lines: []string{"shop.A (shop/names.go, where it is called, declares a name nil)"},
			lacks: []string{"A(n, nil)"}},
		{name: "G2: Go true where no caller's file declares it: threaded",
			files: r3GoMultiB("\tok := n > 5\n\t_ = ok\n"), gomod: true,
			address: "inv.Inv.Reserve", params: []string{"...", "ok bool <- true"}, levels: 1, uncalled: said(false), rules: goRules,
			want: []string{"func A(n int, ok bool) { I.Reserve(n, ok) }", "\tA(n, true)\n"}},
		{name: "G2: undefined is a name, not a literal: kept, passed as written",
			files: []r3File{r3Inv("src/inv.ts", r3InvTS),
				{path: "src/shop.ts", src: "import { Inv } from \"./inv\"\nconst I = new Inv()\nexport function open(n: number): void { I.reserve(n) }\n",
					decls: []r3Decl{{r3TS + "src/shop/open().", graph.KindFunction, "open", "function open", ""}},
					refs:  []r3Ref{{r3TS + "src/shop/open().", r3ResT, graph.RelCall, "function open", "reserve", 0}}},
				{path: "src/caller.js", src: "import { open } from \"./shop\"\nexport function go(n) { var undefined = \"west\"; open(n) }\n",
					decls: []r3Decl{{r3TS + "src/caller/go().", graph.KindFunction, "go", "function go", ""}},
					refs:  []r3Ref{{r3TS + "src/caller/go().", r3TS + "src/shop/open().", graph.RelCall, "function go", "open", 0}}}},
			address: "Inv.reserve", params: []string{"...", "reason?: string <- undefined"}, levels: 1, uncalled: said(false),
			want:  []string{"I.reserve(n, undefined)", "open(n) }"},
			lines: []string{"src.shop.open (its argument (undefined) is not a literal, so it is passed as written)"},
			lacks: []string{"open(n, undefined)"}},

		// F7: wording and the functions whose calls the facts may not all hold.
		{name: "F7: a refusal says what would be kept, never Kept",
			files: func() []r3File {
				fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n\nfunc C(n int) { I.Reserve(n) }\n\nfunc E(reason int) { I.Reserve(reason) }\n")
				fs[1].decls = append(fs[1].decls, r3Decl{thSym("C()"), graph.KindFunction, "C", "func C", ""}, r3Decl{thSym("E()"), graph.KindFunction, "E", "func E", ""})
				fs[1].refs = append(fs[1].refs, r3Ref{thSym("C()"), chRes, graph.RelCall, "func C", "Reserve", 0}, r3Ref{thSym("E()"), chRes, graph.RelCall, "func E", "Reserve", 0},
					r3Ref{thSym("B()"), thSym("E()"), graph.RelCall, "func B", "A", 0})
				return fs
			}(), gomod: true,
			address: "inv.Inv.Reserve", params: auto, levels: 1, rules: goRules,
			refused: "has no caller in the workspace (shop.C)",
			lines:   []string{"Would keep their parameters, their calls passing what was stated: shop.E (it already declares or reads a name reason"},
			lacks:   []string{"Kept their parameters"}},
		{name: "F7: an untyped file's function keeps its parameters: its calls may not all be in the facts",
			files:   []r3File{r3Inv("src/inv.js", r3InvJS), r3TSShop("src/shop.js", "import { Inv } from \"./inv\"\nconst I = new Inv()\nexport function open(n) { I.reserve(n) }\nexport function go(n) { open(n) }\n")},
			address: "Inv.reserve", params: []string{"...", `reason <- "auto"`}, levels: 1, uncalled: said(false),
			rules: func(string) *protocol.RefactorRules {
				return &protocol.RefactorRules{Signatures: true, LooseCalls: []string{".js"}}
			},
			want:  []string{`export function open(n) { I.reserve(n, "auto") }`},
			lines: []string{"src.shop.open (no type checker binds the calls of its file, so the facts may not hold every call of it)"}},
		{name: "F7: a body reading arguments keeps its parameters",
			files:   tsTree(tsShop("n: number", "log(arguments.length); I.reserve(n)")),
			address: "Inv.reserve", params: tsAuto, levels: 1, uncalled: said(false),
			lines: []string{"src.shop.open (its body reads arguments, which counts what each call passes)"},
			lacks: []string{"open(n, \"auto\")"}},

		// Threading that keeps its meaning, as before: recursion and a caller at two levels.
		{name: "recursion: the recursive call passes the parameter on",
			files: func() []r3File {
				fs := r3GoAB("func A(n int) {\n\tif n > 0 {\n\t\tA(n - 1)\n\t}\n\tI.Reserve(n)\n}\n\nfunc B(n int) { A(n) }\n")
				fs[1].refs = append(fs[1].refs, r3Ref{thSym("A()"), thSym("A()"), graph.RelCall, "A(n - 1)", "A", 0})
				return fs
			}(), gomod: true,
			address: "inv.Inv.Reserve", params: auto, levels: 2, uncalled: said(false), rules: goRules,
			want: []string{"A(n - 1, reason)", "I.Reserve(n, reason)", `func B(n int) { A(n, "auto") }`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := r3Tree(t, tc.gomod, tc.files...)
			before := snapshot(t, tr.root)
			form := tc.form
			if form == 0 {
				form = callform.MCP
			}
			p, err := planThreaded(context.Background(), g, tr.root, tc.address, tc.params, noneBuilt, tc.rules, tc.levels, tc.uncalled, form)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal with %q", err, tc.refused)
				}
				for _, l := range tc.lines {
					if !strings.Contains(ref.msg, l) {
						t.Errorf("refusal lacks %q:\n%s", l, ref.msg)
					}
				}
				for _, l := range tc.lacks {
					if strings.Contains(ref.msg, l) {
						t.Errorf("refusal has %q:\n%s", l, ref.msg)
					}
				}
				after := snapshot(t, tr.root)
				for k, v := range before {
					if after[k] != v {
						t.Errorf("a refusal changed %s", k)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var all strings.Builder
			got := sigApplied(t, tr.root, p)
			for _, fl := range tc.files {
				if src, edited := got[fl.path]; edited {
					all.WriteString(src)
				} else {
					all.WriteString(fl.src)
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done()
			for _, w := range tc.want {
				if !strings.Contains(all.String(), w) {
					t.Errorf("lacks %q:\n%s", w, all.String())
				}
			}
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
			for _, l := range tc.lacks {
				if strings.Contains(all.String(), l) || strings.Contains(out, l) {
					t.Errorf("has %q:\n%s\n%s", l, all.String(), out)
				}
			}
		})
	}
}

// F6: a bound refusal offers a call that differs from the one refused, worded from what the asker
// set: at the first level the change without threading, whatever propagate and uncalled were.
func TestSignatureBoundTryDiffers(t *testing.T) {
	params := []string{"...", `reason string <- "auto"`}
	for _, tc := range []struct {
		levels   int
		uncalled *bool
		set      string
	}{{0, said(true), "uncalled=true threads"}, {1, nil, "propagate=true threads"}, {2, said(true), "propagate=2 threads"}, {1, said(false), "propagate=true threads"}} {
		tr, g := wideTree(t, maxThreaded+1, false, 20)
		_, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, tc.levels, tc.uncalled, callform.MCP)
		var ref *refusal
		if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.set) {
			t.Fatalf("%d %v: got %v, want a refusal worded %q", tc.levels, tc.uncalled, err, tc.set)
		}
		want := `Try: signature(address="inv.Inv.Reserve", params=["...", "reason string <- \"auto\""])`
		if !strings.Contains(ref.msg, want+"\n") && !strings.HasSuffix(ref.msg, want) {
			t.Errorf("%d %v: the Try: is not the change without threading:\n%s", tc.levels, tc.uncalled, ref.msg)
		}
	}
}

// A Java overload a change makes more specific for a call bound to its sibling (open(n, "x") to
// open(int, Object) while open(int) becomes open(int, String)): the plan holds the sibling's uses,
// which the proof counts after the compile (prove), so the capture refuses the change.
func TestSignatureOverloadCaptureHeld(t *testing.T) {
	shop := "package p;\n\npublic class Shop {\n  Inv inv;\n  public void open(int n) { inv.reserve(n); }\n  public void open(int n, Object o) { }\n  public void go(int n) {\n    open(n);\n    open(n, \"x\");\n  }\n}\n"
	shopT, open, open2, gof := r3TS+"p/Shop#", r3TS+"p/Shop#open(int).", r3TS+"p/Shop#open(+2).", r3TS+"p/Shop#go(int)."
	tr, g := r3Tree(t, false,
		r3File{path: "src/p/Inv.java", src: r3JInv, decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}},
		r3File{path: "src/p/Shop.java", src: shop, decls: []r3Decl{{shopT, graph.KindType, "Shop", "class Shop", ""},
			{open, graph.KindMethod, "open", "open(int n) {", shopT}, {open2, graph.KindMethod, "open", "Object o", shopT}, {gof, graph.KindMethod, "go", "void go(", shopT}},
			refs: []r3Ref{{open, r3JResT, graph.RelCall, "open(int n) {", "reserve", 0}, {gof, open, graph.RelCall, "    open(n);", "open", 0}, {gof, open2, graph.RelCall, "open(n, \"x\")", "open", 0}}})
	p, err := planThreaded(context.Background(), g, tr.root, "Inv.reserve", []string{"...", `String reason <- "auto"`}, noneBuilt, nil, 1, said(false), callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if p.siblings[open2]["src/p/Shop.java"] != 1 {
		t.Errorf("the plan does not hold open(int, Object)'s use for the proof: %v", p.siblings)
	}
}
