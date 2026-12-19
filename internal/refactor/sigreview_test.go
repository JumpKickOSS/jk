package refactor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// rvFile is one Go file of a review case: its source and its facts.
type rvFile struct {
	path, src string
	decls     []thDecl
	refs      []thRef
}

// rvTree is a module m holding files.
func rvTree(t *testing.T, files ...rvFile) (*tree, *graph.Graph) {
	t.Helper()
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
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

// rvInv is inv/inv.go declaring Inv and its Reserve, and more.
func rvInv(src string, extra ...thDecl) rvFile {
	ds := []thDecl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}
	return rvFile{path: "inv/inv.go", src: src, decls: append(ds, extra...)}
}

const (
	rvInvNew      = "package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) {}\n"
	rvInvDeclared = "package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int, reason string) {}\n"
	rvInvDelete   = "package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { Delete(n, false) }\n\nfunc Delete(n int, force bool) {}\n"
	rvDelete      = "go gomod m v1 `m/inv`/Delete()."
)

// rvShop is shop/shop.go with functions A, B (and more by name), each declared at "func <name>".
func rvShop(src string, funcs []string, refs ...thRef) rvFile {
	var ds []thDecl
	for _, f := range funcs {
		ds = append(ds, thDecl{thSym(f + "()"), graph.KindFunction, f, "func " + f, ""})
	}
	return rvFile{path: "shop/shop.go", src: src, decls: ds, refs: refs}
}

// The second independent review of JK-KMJDM (3491be5f), its probes as cases: a change of
// parameters infers nothing from text about what an earlier call did. A function given the new
// parameter passes it only to the functions the change edits (no pass-on into another callee); a
// call that already passes an argument for a parameter declared already is left as it is and is
// no reason to thread (no walk-through); only the first alternative of a stated argument decides;
// what a function's body names is read from its syntax tree, a Go receiver included; a refusal
// keeps the functions kept; a function whose declaration did not change is not said changed.
func TestSignatureSecondReview(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	delInv := rvInv(rvInvDelete, thDecl{rvDelete, graph.KindFunction, "Delete", "func Delete", ""})
	delInv.refs = []thRef{{chRes, rvDelete, graph.RelCall, "Reserve(n int)", "Delete", 0}}
	tests := []struct {
		name     string
		files    []rvFile
		params   []string
		levels   int
		uncalled *bool
		rules    func(string) *protocol.RefactorRules
		refused  string   // the refusal holds it ("" for none)
		lacksErr []string // the refusal lacks
		want     []string // in the files after
		lacks    []string // in the files after, or in the answer
		lines    []string // in the answer
	}{
		{name: "finding 1: a function declaring the parameter is not walked through; its other call keeps its constant",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, reason string) {\n\tI.Reserve(n, reason)\n\tI.Reserve(1, \"auto\")\n}\n\nfunc B(n int) { A(n, \"manual\") }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "I.Reserve(n, reason)", "Reserve", 0}, thRef{thSym("A()"), chRes, graph.RelCall, `I.Reserve(1, "auto")`, "Reserve", 0},
				thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: auto, levels: 2, uncalled: said(false),
			refused: "inv.Inv.Reserve already declares these parameters, and no call passes other arguments", lacksErr: []string{"shop.A"}},
		{name: "finding 2: no pass-on into another callee's parameter of the name, even where the caller sees an alternative",
			files: []rvFile{delInv, rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, f bool) { I.Reserve(n) }\n\nfunc B(n int, f bool) { A(n, f) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: []string{"...", `force bool <- f else false`}, levels: 1, uncalled: said(false),
			want:  []string{"func (Inv) Reserve(n int, force bool) { Delete(n, false) }", "func A(n int, f bool) { I.Reserve(n, f) }"},
			lacks: []string{"Delete(n, force)", "Passing the new parameter on"}},
		{name: "finding 2: a constant stated alone is not passed on either; the caller is threaded as asked",
			files: []rvFile{delInv, rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: []string{"...", `force bool <- false`}, levels: 1, uncalled: said(false),
			want:  []string{"func (Inv) Reserve(n int, force bool) { Delete(n, false) }", "func A(n int, force bool) { I.Reserve(n, force) }", "func B(n int) { A(n, false) }"},
			lacks: []string{"Delete(n, force)"}},
		{name: "finding 10: a Go receiver named as the new parameter is a clash: the method keeps its parameters",
			files: []rvFile{rvInv(rvInvNew), {path: "shop/shop.go", src: "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\ntype S struct{}\n\nfunc (reason S) A(n int) { I.Reserve(n) }\n\nfunc B(n int) { S{}.A(n) }\n",
				decls: []thDecl{{"go gomod m v1 `m/shop`/S#", graph.KindType, "S", "type S", ""}, {"go gomod m v1 `m/shop`/S#A().", graph.KindMethod, "A", ") A(", "go gomod m v1 `m/shop`/S#"}, {thSym("B()"), graph.KindFunction, "B", "func B", ""}},
				refs:  []thRef{{"go gomod m v1 `m/shop`/S#A().", chRes, graph.RelCall, ") A(", "Reserve", 0}, {thSym("B()"), "go gomod m v1 `m/shop`/S#A().", graph.RelCall, "func B", "A", 0}}}},
			params: auto, levels: 1, uncalled: said(false),
			want:  []string{`func (reason S) A(n int) { I.Reserve(n, "auto") }`, "func B(n int) { S{}.A(n) }"},
			lines: []string{"shop.S.A (it already declares or reads a name reason, which the new parameter would shadow)"}},
		{name: "a call already passing the stated constant for a parameter declared already is no reason to thread",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n, \"auto\") }\n\nfunc C(n int) { I.Reserve(n, \"manual\") }\n\nfunc B(n int) { A(n) }\n",
				[]string{"A", "B", "C"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("C()"), chRes, graph.RelCall, "func C", "Reserve", 0},
				thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: auto, levels: 1, uncalled: said(false),
			refused: "already declares these parameters, and no call passes other arguments"},
		{name: "a function declaring the parameter at another place is not walked through",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(reason string, n int) { I.Reserve(n, reason) }\n\nfunc B(n int) { A(\"auto\", n) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: auto, levels: 2, uncalled: said(false),
			refused: "inv.Inv.Reserve already declares these parameters", lacksErr: []string{"shop.A"}},
		{name: "finding 4: a call passing the second alternative is left as it is, not threaded to pass the first",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n, \"b\") }\n\nfunc B(n int) { A(n) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: []string{"...", `reason string <- "a" else "b"`}, levels: 1, uncalled: said(false),
			refused: "already declares these parameters"},
		{name: "finding 4: a new parameter's call that takes a later constant alternative is not threaded",
			files: []rvFile{rvInv(rvInvNew), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: []string{"...", `reason string <- why else "b"`}, levels: 1, uncalled: said(false),
			want:  []string{`func A(n int) { I.Reserve(n, "b") }`, "func B(n int) { A(n) }"},
			lines: []string{`shop.A (the argument there ("b") is a later alternative, passed as written)`}},
		{name: "finding 8: a refusal keeps the functions kept",
			files: []rvFile{rvInv(rvInvNew), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nvar reason = \"pkg\"\n\nfunc A(n int) { _ = reason; I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n\nfunc Open(n int) { I.Reserve(n) }\n",
				[]string{"A", "B", "Open"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0},
				thRef{thSym("Open()"), chRes, graph.RelCall, "func Open", "Reserve", 0})},
			params: auto, levels: 1,
			refused:  "1 function that would take the new parameter has no caller in the workspace (shop.Open)",
			lacksErr: []string{"Changed"}, lines: []string{"shop.A (it already declares or reads a name reason, which the new parameter would shadow)"}},
		{name: "a local of the name shadowing the parameter: not walked through",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, reason string) {\n\tif n > 0 {\n\t\treason := \"auto\"\n\t\tI.Reserve(n, reason)\n\t}\n\t_ = reason\n}\n\nfunc B(n int) { A(n, \"auto\") }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "I.Reserve(n, reason)", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: auto, levels: 2, uncalled: said(false),
			refused: "Nothing was edited: inv.Inv.Reserve already declares", lacksErr: []string{"shop.A"}},
		{name: "finding 6: a chain through a parameter that is not what reaches the target is not threaded",
			files: []rvFile{rvInv(rvInvDeclared), {path: "shop/shop.go", src: "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, reason string) {\n\taudit(reason)\n\t{\n\t\treason := \"auto\"\n\t\tI.Reserve(n, reason)\n\t}\n}\n\nfunc audit(s string) {}\n\nfunc B(n int) { A(n, \"auto\") }\n\nfunc Main() { B(1) }\n",
				decls: []thDecl{{thSym("A()"), graph.KindFunction, "A", "func A", ""}, {thSym("B()"), graph.KindFunction, "B", "func B", ""}, {thSym("Main()"), graph.KindFunction, "Main", "func Main", ""}, {thSym("audit()"), graph.KindFunction, "audit", "func audit", ""}},
				refs: []thRef{{thSym("A()"), chRes, graph.RelCall, "I.Reserve(n, reason)", "Reserve", 0}, {thSym("A()"), thSym("audit()"), graph.RelCall, "audit(reason)", "audit", 0},
					{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0}, {thSym("Main()"), thSym("B()"), graph.RelCall, "func Main", "B", 0}}}},
			params: auto, levels: 2, uncalled: said(false),
			refused: "already declares these parameters", lacksErr: []string{"shop.B"}},
		{name: "N1: no caller nothing in the workspace calls: not said, the change runs",
			files: []rvFile{rvInv(rvInvNew), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n",
				[]string{"A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})},
			params: auto, levels: 1,
			want: []string{"func A(n int, reason string) { I.Reserve(n, reason) }", `func B(n int) { A(n, "auto") }`}},
		{name: "N5: a Go method nothing in the workspace calls may implement an interface the facts do not link: kept under uncalled",
			files: []rvFile{rvInv(rvInvNew), {path: "shop/shop.go", src: "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\ntype S struct{}\n\nfunc (S) String(n int) { I.Reserve(n) }\n",
				decls: []thDecl{{"go gomod m v1 `m/shop`/S#", graph.KindType, "S", "type S", ""}, {"go gomod m v1 `m/shop`/S#String().", graph.KindMethod, "String", ") String(", "go gomod m v1 `m/shop`/S#"}},
				refs:  []thRef{{"go gomod m v1 `m/shop`/S#String().", chRes, graph.RelCall, ") String(", "Reserve", 0}}}},
			params: auto, levels: 1, uncalled: said(true), rules: func(string) *protocol.RefactorRules { r := goRules(""); r.ImplicitInterfaces = true; return r },
			want:  []string{`func (S) String(n int) { I.Reserve(n, "auto") }`},
			lines: []string{"shop.S.String (nothing in the workspace calls it, and it may implement an interface the facts do not link)"},
			lacks: []string{"Nothing in the workspace calls this one"}},
		{name: "N6: a target declaring the parameter already is not said changed; its calls are",
			files: []rvFile{rvInv(rvInvDeclared), rvShop("package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n) }\n",
				[]string{"A"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0})},
			params: auto, uncalled: nil,
			want:  []string{`func A(n int) { I.Reserve(n, "auto") }`},
			lines: []string{"Changed the calls of inv.Inv.Reserve: 0 declarations and 1 call in 1 file."},
			lacks: []string{"Changed the parameters of"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := rvTree(t, tc.files...)
			rules := tc.rules
			if rules == nil {
				rules = goRules
			}
			p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", tc.params, noneBuilt, rules, tc.levels, tc.uncalled, callform.MCP)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal with %q", err, tc.refused)
				}
				for _, l := range tc.lacksErr {
					if strings.Contains(ref.msg, l) {
						t.Errorf("refusal has %q:\n%s", l, ref.msg)
					}
				}
				for _, l := range tc.lines {
					if !strings.Contains(ref.msg, l) {
						t.Errorf("refusal lacks %q:\n%s", l, ref.msg)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var all strings.Builder
			for _, src := range sigApplied(t, tr.root, p) {
				all.WriteString(src)
			}
			for _, fl := range tc.files {
				if _, edited := p.edits[fl.path]; !edited {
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

// Finding 3: a TypeScript regular expression holding a quote hid a module variable's read from the
// text scan, and the function was threaded, its read captured by the new parameter. Read from the
// syntax tree, the function reads the name and keeps its parameters.
func TestSignatureRegexHidesNoRead(t *testing.T) {
	l := uncalledLangs[1]
	l.shop = `import { Inv } from "./inv"
const I = new Inv()
const reason = "pkg"
export function open(n: number): void { const q = "a'b".replace(/'/g, ""); console.log(reason); I.reserve(n) }
export class W {
  write(n: number): void { I.reserve(n) }
}
export class H {
  @Get()
  handle(n: number): void { I.reserve(n) }
}
`
	tr, g := l.tree(t, false, false)
	p, err := planThreaded(context.Background(), g, tr.root, l.reserve, []string{"...", l.param}, noneBuilt, l.rules, 1, said(true), callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	got := sigApplied(t, tr.root, p)[l.shopPath]
	if strings.Contains(got, "export function open(n: number, reason: string)") || !strings.Contains(got, `I.reserve(n, "auto") }`) {
		t.Errorf("open threaded, capturing the module's reason:\n%s", got)
	}
	if out := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(out, "src.shop.open (it already declares or reads a name reason") {
		t.Errorf("answer does not name open kept for the name:\n%s", out)
	}
}

// The proof holds the uses of a declaration named as a new parameter in the files the change
// edits: one that a new parameter took the place of (a module's variable read where it is now the
// parameter) fails it.
func TestSignatureProofHoldsNamesakes(t *testing.T) {
	src := "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nvar reason = \"pkg\"\n\nfunc Log() { _ = reason }\n\nfunc A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"
	varSym := thSym("reason")
	files := func(read bool) []rvFile {
		shop := rvShop(src, []string{"Log", "A", "B"}, thRef{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, thRef{thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0})
		shop.decls = append(shop.decls, thDecl{varSym, graph.KindVariable, "reason", "var reason", ""})
		if read {
			shop.refs = append(shop.refs, thRef{thSym("Log()"), varSym, graph.RelRead, "func Log", "reason", 0})
		}
		return []rvFile{rvInv(rvInvNew), shop}
	}
	tr, g := rvTree(t, files(true)...)
	p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", []string{"...", `reason string <- "auto"`}, noneBuilt, goRules, 1, said(false), callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if p.namesakes[varSym]["shop/shop.go"] != 1 {
		t.Fatalf("namesakes %v", p.namesakes)
	}
	if ok, why := p.prove(g); !ok {
		t.Errorf("the same uses do not prove: %s", why)
	}
	_, lost := rvTree(t, files(false)...)
	if ok, why := p.prove(lost); ok || !strings.Contains(why, "a new parameter took the place of the name") {
		t.Errorf("a lost read of the variable proves: %v %s", ok, why)
	}
}
