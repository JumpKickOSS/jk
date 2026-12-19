package refactor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// The review of JK-KMJDM: propagate made edits that compiled but meant something else, and said
// "Nothing is left". Each case is a shop.go calling inv.Inv.Reserve, given a new parameter with
// propagate; what each function passes and which are threaded or kept, with why.

// thDecl is a declaration of the test's shop.go: its symbol, kind, name and the text of its line.
type thDecl struct {
	sym    string
	kind   graph.DeclKind
	name   string
	line   string
	parent string
}

// thRef is a fact of shop.go: from, to, rel, at the n-th word on the line holding line.
type thRef struct {
	from, to string
	rel      string
	line     string
	word     string
	n        int
}

func thSym(name string) string { return "go gomod m v1 `m/shop`/" + name + "." }

func threadTree(t *testing.T, src string, decls []thDecl, refs []thRef) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := tr.file("inv/inv.go", chInvSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: span(chInvSrc, lineOf(chInvSrc, "type Inv"), "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: span(chInvSrc, lineOf(chInvSrc, "Reserve("), "Reserve", 0)},
	}
	f = tr.file("shop/shop.go", src, graph.Exact)
	for _, d := range decls {
		f.Decls = append(f.Decls, graph.Decl{Symbol: d.sym, Kind: d.kind, Name: d.name, Parent: d.parent, Span: span(src, lineOf(src, d.line), d.name, 0)})
	}
	for _, r := range refs {
		f.Refs = append(f.Refs, graph.Ref{From: r.from, To: r.to, Rel: r.rel, Span: span(src, lineOf(src, r.line), r.word, r.n)})
	}
	return tr, tr.graph()
}

func TestSignatureThreadsOnlyWhatKeepsItsMeaning(t *testing.T) {
	var (
		symA, symB, symC = thSym("A()"), thSym("B()"), thSym("C()")
		symHandle        = thSym("Handle()")
		symDoer, symDo   = "go gomod m v1 `m/shop`/Doer#", "go gomod m v1 `m/shop`/Doer#Do()."
		symW, symWDo     = "go gomod m v1 `m/shop`/W#", "go gomod m v1 `m/shop`/W#Do()."
		symWWrite        = "go gomod m v1 `m/shop`/W#Write()."
		symUse, symTop   = thSym("Use()"), thSym("Top()")
		symPlain         = thSym("Plain()")
		extWrite         = "go gomod ext v1 `ext/io`/Writer#Write()."
	)
	auto := []string{"...", `reason string <- "auto"`}
	chain := []thDecl{{symA, graph.KindFunction, "A", "func A", ""}, {symB, graph.KindFunction, "B", "func B", ""}}
	chainRefs := []thRef{{symA, chRes, graph.RelCall, "func A", "Reserve", 0}, {symB, symA, graph.RelCall, "func B", "A", 0}}
	tests := []struct {
		name   string
		src    string
		decls  []thDecl
		refs   []thRef
		params []string
		levels int
		want   []string // shop.go after
		lines  []string // in the answer
		lacks  []string
	}{
		{name: "a package-level name of the new parameter's: the caller threaded passes its new parameter, not the package's",
			src: `package shop

import "m/inv"

var I inv.Inv

var reason = "out of stock"

func A(n int) { I.Reserve(n) }

func B(n int) { A(n) }
`, decls: chain, refs: chainRefs, params: auto, levels: 1,
			want: []string{`func A(n int, reason string) { I.Reserve(n, reason) }`, `func B(n int) { A(n, "auto") }`, `var reason = "out of stock"`}},
		{name: "a caller reading a package-level name of the new parameter's keeps its parameters and passes what was stated",
			src: `package shop

import "m/inv"

var I inv.Inv

var reason = "out of stock"

func A(n int) { _ = reason; I.Reserve(n) }

func B(n int) { A(n) }
`, decls: chain, refs: chainRefs, params: auto, levels: 1,
			want: []string{`func A(n int) { _ = reason; I.Reserve(n, "auto") }`, `func B(n int) { A(n) }`},
			lines: []string{"Kept their parameters, their calls passing what was stated: shop.A (it already declares or reads a name reason, which the new parameter would shadow).",
				`Left: 1 function that calls inv.Inv.Reserve still passes "auto": it already uses the name reason, and renaming that lets this call give it the parameter.`},
			lacks: []string{"Threaded through"}},
		// The bench's ladder (tks-ab): its callers' callers, past the one level asked, were kept as
		// uncalled and offered to be threaded, which the asker had not asked.
		{name: "past the levels asked, an uncalled caller is neither kept nor offered",
			src: `package shop

import "m/inv"

var I inv.Inv

func A(n int) { I.Reserve(n) }

func B(n int) { A(n) }
`, decls: chain, refs: chainRefs, params: auto, levels: 1,
			want:  []string{`func A(n int, reason string) { I.Reserve(n, reason) }`, `func B(n int) { A(n, "auto") }`},
			lines: []string{"Nothing is left in the workspace"},
			lacks: []string{"Kept their", "Left:", "shop.B"}},
		{name: "a caller with a local of the name: not given the parameter, and its local is not passed",
			src: `package shop

import "m/inv"

var I inv.Inv

func A(n int) { reason := "audit"; _ = reason; I.Reserve(n) }

func B(n int) { A(n) }
`, decls: chain, refs: chainRefs, params: auto, levels: 1,
			want:  []string{`func A(n int) { reason := "audit"; _ = reason; I.Reserve(n, "auto") }`, `func B(n int) { A(n) }`},
			lines: []string{"shop.A (it already declares or reads a name reason, which the new parameter would shadow)"}},
		{name: "without propagate a local of the name is not passed either",
			src: `package shop

import "m/inv"

var I inv.Inv

func A(n int) { reason := "audit"; _ = reason; I.Reserve(n) }

func B(n int) { A(n) }
`, decls: chain, refs: chainRefs, params: auto,
			want: []string{`func A(n int) { reason := "audit"; _ = reason; I.Reserve(n, "auto") }`}},
		{name: "a caller with a parameter of the name passes what was stated, not its own",
			src: `package shop

import "m/inv"

var I inv.Inv

func A(reason string, n int) { I.Reserve(n) }

func B(n int) { A("x", n) }
`, decls: chain, refs: chainRefs, params: auto, levels: 1,
			want: []string{`func A(reason string, n int) { I.Reserve(n, "auto") }`, `func B(n int) { A("x", n) }`}},
		{name: "an exported function nothing in the workspace calls keeps its parameters: its callers are outside",
			src: `package shop

import "m/inv"

var I inv.Inv

func Handle(n int) { I.Reserve(n) }
`, decls: []thDecl{{symHandle, graph.KindFunction, "Handle", "func Handle", ""}},
			refs:   []thRef{{symHandle, chRes, graph.RelCall, "func Handle", "Reserve", 0}},
			params: auto, levels: 1,
			want: []string{`func Handle(n int) { I.Reserve(n, "auto") }`},
			lines: []string{"Kept their parameters, their calls passing what was stated: shop.Handle (nothing in the workspace calls it).",
				`Left: 1 function that calls inv.Inv.Reserve still passes "auto" itself; it kept its parameters because nothing in the workspace calls it. To give it the parameter: signature(address="inv.Inv.Reserve", params=["...", "reason string <- \"auto\""], uncalled=true)`},
			lacks: []string{"Threaded through", "Nothing is left"}},
		// The critical one: an argument reading an old parameter means what the call passed there.
		// Threaded, B's callers would read their own argument for B's n.
		{name: "an argument reading an old parameter is passed as written, never threaded",
			src: `package shop

import "m/inv"

var I inv.Inv

func B(n int, m int) { I.Reserve(m) }

func C() { B(1, 5) }
`, decls: []thDecl{{symB, graph.KindFunction, "B", "func B", ""}, {symC, graph.KindFunction, "C", "func C", ""}},
			refs:   []thRef{{symB, chRes, graph.RelCall, "func B", "Reserve", 0}, {symC, symB, graph.RelCall, "func C", "B", 0}},
			params: []string{"...", "twice int <- n*2"}, levels: 1,
			want: []string{`func B(n int, m int) { I.Reserve(m, m*2) }`, `func C() { B(1, 5) }`},
			lines: []string{"shop.B (the argument there (n*2) reads what the call sees, so it is passed as written)",
				"Left: 1 function that calls inv.Inv.Reserve passes a value of its own there, as written, and keeps its parameters: only an edit by hand gives it the new parameter."},
			lacks: []string{"Threaded through"}},
		{name: "a cycle of callers: each is threaded once, and threading ends",
			src: `package shop

import "m/inv"

var I inv.Inv

func A(n int) { I.Reserve(n); B(n) }

func B(n int) { A(n) }
`, decls: chain, refs: []thRef{{symA, chRes, graph.RelCall, "func A", "Reserve", 0}, {symA, symB, graph.RelCall, "func A", "B", 0}, {symB, symA, graph.RelCall, "func B", "A", 0}},
			params: auto, levels: 1 << 30,
			want: []string{`func A(n int, reason string) { I.Reserve(n, reason); B(n, reason) }`, `func B(n int, reason string) { A(n, reason) }`}},
		// An implementation whose calls bind to the interface it implements: the interface method,
		// every implementation and the calls through it change together.
		{name: "an interface implementation as the caller, the interface in the workspace: the family is threaded together",
			src: `package shop

import "m/inv"

var I inv.Inv

type Doer interface {
	Do(n int)
}

type W struct{}

func (W) Do(n int) { I.Reserve(n) }

func Use(d Doer) { d.Do(1) }
`, decls: []thDecl{{symDoer, graph.KindType, "Doer", "type Doer", ""}, {symDo, graph.KindMethod, "Do", "\tDo(n int)", symDoer},
				{symW, graph.KindType, "W", "type W", ""}, {symWDo, graph.KindMethod, "Do", "func (W) Do", symW}, {symUse, graph.KindFunction, "Use", "func Use", ""}},
			refs: []thRef{{symWDo, symDo, graph.RelOverrides, "func (W) Do", "Do", 0}, {symWDo, chRes, graph.RelCall, "func (W) Do", "Reserve", 0},
				{symUse, symDo, graph.RelCall, "func Use", "Do", 1}},
			params: auto, levels: 1,
			want: []string{"\tDo(n int, reason string)", `func (W) Do(n int, reason string) { I.Reserve(n, reason) }`, `func Use(d Doer) { d.Do(1, "auto") }`}},
		// A method that implements a library's interface cannot change its parameters: kept,
		// named with why, and the other caller of the same level is threaded all the same.
		{name: "an override of a library interface keeps its parameters; the rest of its level is threaded",
			src: `package shop

import "m/inv"

var I inv.Inv

type W struct{}

func (W) Write(n int) { I.Reserve(n) }

func Plain(n int) { I.Reserve(n) }

func Use(w W) { w.Write(1) }

func Top() { Plain(2) }
`, decls: []thDecl{{symW, graph.KindType, "W", "type W", ""}, {symWWrite, graph.KindMethod, "Write", "func (W) Write", symW},
				{symPlain, graph.KindFunction, "Plain", "func Plain", ""}, {symUse, graph.KindFunction, "Use", "func Use", ""}, {symTop, graph.KindFunction, "Top", "func Top", ""}},
			refs: []thRef{{symWWrite, extWrite, graph.RelOverrides, "func (W) Write", "Write", 0}, {symWWrite, chRes, graph.RelCall, "func (W) Write", "Reserve", 0},
				{symPlain, chRes, graph.RelCall, "func Plain", "Reserve", 0}, {symUse, symWWrite, graph.RelCall, "func Use", "Write", 0}, {symTop, symPlain, graph.RelCall, "func Top", "Plain", 0}},
			params: auto, levels: 1,
			want: []string{`func (W) Write(n int) { I.Reserve(n, "auto") }`, `func Plain(n int, reason string) { I.Reserve(n, reason) }`,
				`func Use(w W) { w.Write(1) }`, `func Top() { Plain(2, "auto") }`},
			lines: []string{"Threaded through shop.Plain:", "shop.W.Write (it overrides or implements " + extWrite + ", which is outside the workspace)"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := threadTree(t, tc.src, tc.decls, tc.refs)
			p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", tc.params, noneBuilt, goRules, tc.levels, false, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)["shop/shop.go"]
			if got == "" {
				got = tc.src
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("lacks %q:\n%s", w, got)
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done()
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
			for _, l := range tc.lacks {
				if strings.Contains(out, l) {
					t.Errorf("answer has %q:\n%s", l, out)
				}
			}
		})
	}
}

// A refusal's Try: is a call that applies as written, asserted by asking with it: Go, Java and
// TypeScript, each language's zero values; where no value is honest (a function type, a rest
// parameter, a boxed number, a type with no zero) it holds <expression>, and asking with that is
// refused loudly rather than applying a value jk made up (the review of JK-8BDKN).
func TestSignatureTryApplies(t *testing.T) {
	trees := map[string]func(*testing.T) (*tree, *graph.Graph){"ts": sigTree, "go": goSigTree, "java": olTree}
	rules := map[string]func(string) *protocol.RefactorRules{"go": goRules}
	tests := []struct {
		lang, address string
		params        []string
		try           string // the Try: line's params, as the refusal gives them
		loud          bool   // asking with it is refused for its <expression>
	}{
		{"ts", "Utils.build", []string{"...", "reason: string"}, `["...", "reason: string <- \"\""]`, false},
		{"ts", "Utils.build", []string{"...", "ok: boolean <- "}, `["...", "ok: boolean <- false"]`, false},
		{"ts", "Utils.build", []string{"...", "cb: () => string[]"}, `["...", "cb: () => string[] <- <expression>"]`, true},
		{"ts", "Utils.build", []string{"1", "opts", "...more: number[]"}, `["1", "opts", "...more: number[] <- <expression>"]`, true},
		{"ts", "Utils.build", []string{"driver: Driver <- driver", "alias"}, `["driver: Driver <- driver else <expression>", "alias"]`, true},
		{"go", "Service.Append", []string{"...", `reason <- "auto"`}, `["...", "reason string <- \"auto\""]`, false},
		{"go", "Service.Append", []string{"...", "n int"}, `["...", "n int <- 0"]`, false},
		{"go", "Service.Append", []string{"...", "fn func() []int"}, `["...", "fn func() []int <- nil"]`, false},
		{"go", "Service.Find", []string{"...", "k int"}, `["...", "k int <- 0"]`, false}, // k is near n: kept, not replaced by it
		{"go", "Service.Find", []string{"...", "xs ...int"}, `["...", "xs ...int <- <expression>"]`, true},
		// "x <- ..." for a new parameter: its calls passed nothing, so the dots stand for nothing;
		// a type with the pack's placeholder is offered alone (each call's own value, else that).
		{"go", "Service.Find", []string{"...", "ctx context.Context <- ..."}, `["...", "ctx context.Context"]`, false},
		{"go", "Service.Find", []string{"...", "k int <- ..."}, `["...", "k int <- 0"]`, false},
		{"java", "Store.hold(String,int)", []string{"...", `reason <- "auto"`}, `["...", "String reason <- \"auto\""]`, false},
		{"java", "Store.hold(String,int)", []string{"...", "boolean force"}, `["...", "boolean force <- false"]`, false},
		{"java", "Store.hold(String,int)", []string{"...", "n <- 1L"}, `["...", "long n <- 1L"]`, false},
		{"java", "Store.hold(String,int)", []string{"...", "Integer n"}, `["...", "Integer n <- <expression>"]`, true},
		{"java", "Store.hold(String,int)", []string{"...", "int... xs"}, `["...", "int... xs <- <expression>"]`, true},
		{"java", "Store.hold(String,int)", []string{"...", "Integer n <- ..."}, `["...", "Integer n <- <expression>"]`, true},
	}
	quoted := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	for _, tc := range tests {
		t.Run(tc.lang+" "+strings.Join(tc.params, ", "), func(t *testing.T) {
			tr, g := trees[tc.lang](t)
			_, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, rules[tc.lang], callform.MCP)
			var ref *refusal
			if !errors.As(err, &ref) {
				t.Fatalf("got %v, want a refusal", err)
			}
			want := "signature(address=" + strconv.Quote(tc.address) + ", params=" + tc.try + ")"
			if !strings.Contains(ref.msg, want) {
				t.Fatalf("refusal lacks %s:\n%s", want, ref.msg)
			}
			var params []string
			for _, q := range quoted.FindAllString(tc.try, -1) {
				s, _ := strconv.Unquote(q)
				params = append(params, s)
			}
			tr, g = trees[tc.lang](t)
			p, err := planSignature(g, tr.root, tc.address, params, noneBuilt, rules[tc.lang], callform.MCP)
			if tc.loud {
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, "still holds <expression>") {
					t.Fatalf("asking with %v: %v, want a refusal for its <expression>", params, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("asking with %v: %v", params, err)
			}
			if len(p.edits) == 0 {
				t.Fatalf("asking with %v edited nothing", params)
			}
		})
	}
}

// The bench (tks-ab2): an agent added the parameter to the function by hand, then asked for it
// with propagate. The list states as new the parameter declared already: the declaration is kept
// as done and a call passing its own value keeps it, so with nothing else to do nothing is
// edited (siguncalled_test.go has the calls that lack it). And the callers past the levels asked
// are reached as asked: the answer names them and that a higher propagate reaches them, with no
// call (it would go past what was asked), never as what is left.
func TestSignatureThreadsOnlyNewParameters(t *testing.T) {
	tr, g := threadTree(t, `package shop

import "m/inv"

var I inv.Inv

func A(n int) { I.Reserve(n) }

func B(n int) { A(n) }

func C() { B(1) }
`, []thDecl{{thSym("A()"), graph.KindFunction, "A", "func A", ""}, {thSym("B()"), graph.KindFunction, "B", "func B", ""}, {thSym("C()"), graph.KindFunction, "C", "func C", ""}},
		[]thRef{{thSym("A()"), chRes, graph.RelCall, "func A", "Reserve", 0}, {thSym("B()"), thSym("A()"), graph.RelCall, "func B", "A", 0}, {thSym("C()"), thSym("B()"), graph.RelCall, "func C", "B", 0}})
	p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", []string{"...", `reason string <- "auto"`}, noneBuilt, goRules, 1, false, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if out := p.done(); !strings.HasPrefix(out, "Nothing is left in the workspace") {
		t.Errorf("past the levels asked is not left: %s", out)
	}
	if out := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(out, `as asked: the calls in 1 more function that could take it pass what was stated: shop.B; a higher propagate reaches it.`) || strings.Contains(out, `signature(address="shop.B"`) {
		t.Errorf("past the levels asked not named, or offered a call:\n%s", out)
	}

	old := strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1)
	tr2 := &tree{t: t, root: t.TempDir()}
	tr2.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
	f := tr2.file("inv/inv.go", old, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: span(old, lineOf(old, "type Inv"), "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: span(old, lineOf(old, "Reserve("), "Reserve", 0)},
	}
	shop := "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int) { I.Reserve(n, \"x\") }\n"
	f = tr2.file("shop/shop.go", shop, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: thSym("A()"), Kind: graph.KindFunction, Name: "A", Span: span(shop, lineOf(shop, "func A"), "A", 0)}}
	f.Refs = []graph.Ref{{From: thSym("A()"), To: chRes, Rel: graph.RelCall, Span: span(shop, lineOf(shop, "func A"), "Reserve", 0)}}
	_, err = planThreaded(context.Background(), tr2.graph(), tr2.root, "inv.Inv.Reserve", []string{"...", `reason string <- "auto"`}, noneBuilt, goRules, 1, false, callform.MCP)
	var ref *refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.msg, "inv.Inv.Reserve already declares these parameters, and no call passes other arguments") {
		t.Fatalf("got %v, want nothing to edit", err)
	}
	_, err = planThreaded(context.Background(), tr2.graph(), tr2.root, "inv.Inv.Reserve", []string{"...", "reason"}, noneBuilt, goRules, 1, false, callform.MCP)
	if !errors.As(err, &ref) || !strings.Contains(ref.msg, "this list states none") && !strings.Contains(ref.msg, "already declares these parameters") {
		t.Fatalf("got %v, want a list stating no new parameter refused", err)
	}
}

// A call asked again on the changed code continues where the code is (the coordinator's C): a
// function that passes the parameter itself, declaring it (threaded before), is walked through to
// its own calls, given nothing, and a caller of it that passes what was stated is threaded as the
// levels and uncalled say; the answer names the functions walked apart from those given it.
func TestSignatureContinuesThroughWhatWasThreaded(t *testing.T) {
	inv := strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1)
	shop := "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, reason string) { I.Reserve(n, reason) }\n\nfunc B(n int) { A(n, \"auto\") }\n"
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
	f := tr.file("inv/inv.go", inv, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: span(inv, lineOf(inv, "type Inv"), "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: span(inv, lineOf(inv, "Reserve("), "Reserve", 0)},
	}
	f = tr.file("shop/shop.go", shop, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: thSym("A()"), Kind: graph.KindFunction, Name: "A", Span: span(shop, lineOf(shop, "func A"), "A", 0)},
		{Symbol: thSym("B()"), Kind: graph.KindFunction, Name: "B", Span: span(shop, lineOf(shop, "func B"), "B", 0)},
	}
	f.Refs = []graph.Ref{
		{From: thSym("A()"), To: chRes, Rel: graph.RelCall, Span: span(shop, lineOf(shop, "func A"), "Reserve", 0)},
		{From: thSym("B()"), To: thSym("A()"), Rel: graph.RelCall, Span: span(shop, lineOf(shop, "func B"), "A", 0)},
	}
	params := []string{"...", `reason string <- "auto"`}
	p, err := planThreaded(context.Background(), tr.graph(), tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 2, true, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := sigApplied(t, tr.root, p)["shop/shop.go"]; !strings.Contains(got, "func B(n int, reason string) { A(n, reason) }") ||
		!strings.Contains(got, "func A(n int, reason string) { I.Reserve(n, reason) }") {
		t.Errorf("B not threaded through A:\n%s", got)
	}
	out := strings.Join(p.summaryLines(nil), "\n")
	for _, w := range []string{"Threaded through shop.B: given", "Declaring them already, walked through to their calls: shop.A."} {
		if !strings.Contains(out, w) {
			t.Errorf("answer lacks %q:\n%s", w, out)
		}
	}
	// One level: A is walked, B past the levels asked, named.
	p, err = planThreaded(context.Background(), tr.graph(), tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 1, true, callform.MCP)
	var ref *refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.msg, `the calls in 1 more function that could take it pass what was stated: shop.B; a higher propagate reaches it.`) {
		t.Fatalf("one level: got %v, %v; want nothing to edit, naming B", p, err)
	}
}

// The bench (tks-cde, java2): an agent dropped from the target a parameter threaded before, to
// undo. The functions that passed their own parameter of the name still declare it and their
// callers still pass it: the answer says so, and what is left names them.
func TestSignatureDropSaysWhoStillPassesIt(t *testing.T) {
	inv := strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1)
	shop := "package shop\n\nimport \"m/inv\"\n\nvar I inv.Inv\n\nfunc A(n int, reason string) { I.Reserve(n, reason) }\n\nfunc B(n int) { A(n, \"auto\") }\n"
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
	f := tr.file("inv/inv.go", inv, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: span(inv, lineOf(inv, "type Inv"), "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: span(inv, lineOf(inv, "Reserve("), "Reserve", 0)},
	}
	f = tr.file("shop/shop.go", shop, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: thSym("A()"), Kind: graph.KindFunction, Name: "A", Span: span(shop, lineOf(shop, "func A"), "A", 0)},
		{Symbol: thSym("B()"), Kind: graph.KindFunction, Name: "B", Span: span(shop, lineOf(shop, "func B"), "B", 0)},
	}
	f.Refs = []graph.Ref{
		{From: thSym("A()"), To: chRes, Rel: graph.RelCall, Span: span(shop, lineOf(shop, "func A"), "Reserve", 0)},
		{From: thSym("B()"), To: thSym("A()"), Rel: graph.RelCall, Span: span(shop, lineOf(shop, "func B"), "A", 0)},
	}
	p, err := planSignature(tr.graph(), tr.root, "inv.Inv.Reserve", []string{"n"}, noneBuilt, goRules, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := sigApplied(t, tr.root, p)["shop/shop.go"]; !strings.Contains(got, "func A(n int, reason string) { I.Reserve(n) }") {
		t.Errorf("the call did not drop it:\n%s", got)
	}
	out := strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done()
	for _, w := range []string{"1 function still declares reason and its callers still pass it, though the calls of inv.Inv.Reserve no longer take it: shop.A.",
		"Left: the 1 function above that still declares reason."} {
		if !strings.Contains(out, w) {
			t.Errorf("answer lacks %q:\n%s", w, out)
		}
	}
}
