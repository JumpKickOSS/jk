package refactor

import (
	"context"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// A change that gives the calls a stated value says what they now pass, where it came from, and
// that propagate threads the parameter through the functions around them instead; the calls in
// tests are counted apart from those in main sources, with their places (a test, which a runner
// calls, keeps its parameters: it is no function propagate threads through).
func TestSignatureSaysWhatCallsPass(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	// A test file calling Reserve beside shop's A, which calls it, and B, which calls A.
	withTest := func() []r3File {
		fs := r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n")
		fs = append(fs, r3File{path: "shop/shop_test.go", src: r3GoShop + "func TestA(t *testing.T) {\n\tI.Reserve(1)\n\tI.Reserve(2)\n}\n",
			decls: []r3Decl{{thSym("TestA()"), graph.KindFunction, "TestA", "func TestA", ""}},
			refs: []r3Ref{{thSym("TestA()"), chRes, graph.RelCall, "\tI.Reserve(1)", "Reserve", 0},
				{thSym("TestA()"), chRes, graph.RelCall, "\tI.Reserve(2)", "Reserve", 0}}})
		return fs
	}
	for _, tc := range []struct {
		name   string
		files  []r3File
		levels int
		form   callform.Form
		lines  []string
		lacks  []string
	}{
		{name: "no threading: the value, its source, and propagate",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"),
			lines: []string{`Passed "auto" (stated) at 1 call in 1 function; propagate=true threads reason through it instead.`}},
		{name: "no threading, on the command line",
			files: r3GoAB("func A(n int) { I.Reserve(n) }\n\nfunc B(n int) { A(n) }\n"), form: callform.CLI,
			lines: []string{`Passed "auto" (stated) at 1 call in 1 function; --propagate=1 threads reason through it instead.`}},
		{name: "no threading, calls in tests too: counted apart, with their places",
			files: withTest(),
			lines: []string{`Passed "auto" (stated) at 1 call in main sources (shop/shop.go:7) and 2 in tests (shop/shop_test.go:8,9); propagate=true threads reason through the 1 function around them instead.`}},
		{name: "threaded: the stated value's calls in tests apart",
			files: withTest(), levels: 1,
			lines: []string{`"auto" (stated) at 1 call in main sources (shop/shop.go:9) and 2 in tests (shop/shop_test.go:8,9)`},
			lacks: []string{"threads reason through"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := r3Tree(t, true, tc.files...)
			form := tc.form
			if form == 0 {
				form = callform.MCP
			}
			p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", auto, noneBuilt, goRules, tc.levels, true, form)
			if err != nil {
				t.Fatal(err)
			}
			out := strings.Join(p.summaryLines(nil), "\n")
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

// One item of params is one parameter: a list written as one ("now, run") is refused with the call
// that gives each apart, before any edit. A comma inside a type, a pattern or a value stays one.
func TestSignatureListInOneItem(t *testing.T) {
	inv := r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log(n) }\n}\n")
	for _, tc := range []struct {
		name, params string
		refused      string
	}{
		{"two new names", "now, run", `params=["now", "run"]`},
		{"two declarations", "now: number, run: string", `params=["now: number", "run: string"]`},
		{"kept and new, with arguments", `n, tag: string <- "a, b"`, `params=["n", "tag: string <- \"a, b\""]`},
		{"a trailing comma", "n,", `params=["n"]`},
		{"a comma in a type", "n: Map<string, number>", ""},
		{"a comma in a pattern's type", "n: {a: number, b: string}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := r3Tree(t, false, inv)
			_, err := planThreaded(context.Background(), g, tr.root, "Inv.reserve", []string{tc.params}, noneBuilt, nil, 0, false, callform.MCP)
			if tc.refused == "" {
				if err != nil && strings.Contains(err.Error(), "one argument each") {
					t.Fatalf("refused as a list: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("taken as one parameter")
			}
			for _, want := range []string{"Nothing was edited", "one argument each", tc.refused} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal lacks %q: %v", want, err)
				}
			}
		})
	}
}
