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
)

// chainTreeOf is chainTree with inv.go, shop.go and shop_test.go as given (the same symbols and
// calls: A->Reserve, B->A, C->B, D->C, Run->Reserve, TestA->A).
func chainTreeOf(t *testing.T, invSrc, shopSrc, testSrc string) (*tree, *graph.Graph) {
	return chainTreeAt(t, t.TempDir(), invSrc, shopSrc, testSrc)
}

// chainTreeAt is chainTreeOf written under root.
func chainTreeAt(t *testing.T, root, invSrc, shopSrc, testSrc string) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: root}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	at := func(src, line, word string, n int) graph.Span { return span(src, lineOf(src, line), word, n) }
	f := tr.file("inv/inv.go", invSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: at(invSrc, "type Inv", "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: at(invSrc, "Reserve(", "Reserve", 0)},
	}
	f = tr.file("shop/shop.go", shopSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chA, Kind: graph.KindFunction, Name: "A", Span: at(shopSrc, "func A", "A", 0)},
		{Symbol: chB, Kind: graph.KindFunction, Name: "B", Span: at(shopSrc, "func B", "B", 0)},
		{Symbol: chC, Kind: graph.KindFunction, Name: "C", Span: at(shopSrc, "func C", "C", 0)},
		{Symbol: chD, Kind: graph.KindFunction, Name: "D", Span: at(shopSrc, "func D", "D", 0)},
		{Symbol: chRun, Kind: graph.KindFunction, Name: "Run", Span: at(shopSrc, "func Run", "Run", 0)},
	}
	f.Refs = []graph.Ref{
		{From: chA, To: chRes, Rel: graph.RelCall, Span: at(shopSrc, "func A", "Reserve", 0)},
		{From: chB, To: chA, Rel: graph.RelCall, Span: at(shopSrc, "func B", "A", 0)},
		{From: chC, To: chB, Rel: graph.RelCall, Span: at(shopSrc, "func C", "B", 0)},
		{From: chD, To: chC, Rel: graph.RelCall, Span: at(shopSrc, "func D", "C", 0)},
		{From: chRun, To: chRes, Rel: graph.RelCall, Span: at(shopSrc, "func Run", "Reserve", 0)},
	}
	f = tr.file("shop/shop_test.go", testSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: chTest, Kind: graph.KindFunction, Name: "TestA", Span: at(testSrc, "func TestA", "TestA", 0)}}
	f.Refs = []graph.Ref{{From: chTest, To: chA, Rel: graph.RelCall, Span: at(testSrc, "func TestA", "A", 1)}}
	return tr, tr.graph()
}

// sigAgainRun plans and applies a change on the tree given: the files after (unchanged when not
// edited) and the answer, or the refusal.
func sigAgainRun(t *testing.T, invSrc, shopSrc, testSrc string, params []string, levels int, keepUncalled bool) (inv, shop, test, out string, err error) {
	t.Helper()
	tr, g := chainTreeOf(t, invSrc, shopSrc, testSrc)
	p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, levels, keepUncalled, callform.MCP)
	if err != nil {
		return invSrc, shopSrc, testSrc, "", err
	}
	got := sigApplied(t, tr.root, p)
	pick := func(path, was string) string {
		if s, ok := got[path]; ok {
			return s
		}
		return was
	}
	return pick("inv/inv.go", invSrc), pick("shop/shop.go", shopSrc), pick("shop/shop_test.go", testSrc),
		strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done(nil), nil
}

// chShopNoClash is chShopSrc with Run's parameter not named reason: Run is kept only because
// nothing in the workspace calls it.
const chShopNoClash = `package shop

import "m/inv"

var I inv.Inv

func A(n int) { I.Reserve(n) }

func B(n int) { A(n) }

func C() { B(1) }

func D() { C() }

func Run(why string) { I.Reserve(2) }
`

// A change asked with uncalled=false says what it kept and offers no second call; the same change
// asked again without it on the tree it left is refused, nothing edited: that is not the first
// call threading the uncalled ones (at propagate 2 and more it would thread less than a fresh
// call, then say nothing is left), and the calls passing the stated value are left as written, as
// a declaration done by hand leaves them.
func TestSignatureAskedAgainOnTheTreeLeft(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	tests := []struct {
		name          string
		inv, shop     string
		params        []string
		levels        int
		first         bool // run uncalled=false first, then again without it on what it left
		firstLines    []string
		firstKeptLeft string // the Left: entry for the kept, "" for none
	}{
		{name: "no clash, one level", shop: chShopNoClash, params: auto, levels: 1, first: true,
			firstLines:    []string{`Kept as uncalled=false asked: 1 function that calls inv.Inv.Reserve directly still takes its old parameters and passes "auto", as nothing in the workspace calls it: shop.Run.`},
			firstKeptLeft: "Left: the function above that calls inv.Inv.Reserve keeps its old parameters, as uncalled=false asked."},
		{name: "no clash, two levels", shop: chShopNoClash, params: auto, levels: 2, first: true,
			firstKeptLeft: "Left: the function above that calls inv.Inv.Reserve keeps its old parameters, as uncalled=false asked; "},
		{name: "no clash, past the last level", shop: chShopNoClash, params: auto, levels: 9, first: true,
			firstLines:    []string{"as nothing in the workspace calls them: shop.Run, shop.D."},
			firstKeptLeft: "Left: the 2 functions above that call the functions changed keep their old parameters, as uncalled=false asked; "},
		{name: "Run declares reason: kept for that, at any level", shop: chShopSrc, params: auto, levels: 9, first: true,
			firstLines:    []string{"shop.Run (it already declares or reads a name reason, which the new parameter would shadow)"},
			firstKeptLeft: "Left: the function above that calls shop.C keeps its old parameters, as uncalled=false asked; "},
		{name: "the stated value a name, not a literal", shop: chShopSrc + "\nconst defaultReason = \"auto\"\n", params: []string{"...", `reason string <- defaultReason`}, levels: 1, first: true},
		// A declaration done by hand: the calls that pass a value, the stated one or another, in a
		// function called or not, are left as written.
		{name: "by hand: an uncalled caller passing another literal, a called one the stated one",
			inv:    strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1),
			shop:   strings.NewReplacer(`func A(n int) { I.Reserve(n) }`, `func A(n int) { I.Reserve(n, "auto") }`, `func Run(reason string) { I.Reserve(2) }`, `func Run(why string) { I.Reserve(2, "manual") }`).Replace(chShopSrc),
			params: auto, levels: 1},
		{name: "by hand: a called caller passing another literal, an uncalled one the stated one",
			inv:    strings.Replace(chInvSrc, "Reserve(n int)", "Reserve(n int, reason string)", 1),
			shop:   strings.NewReplacer(`func A(n int) { I.Reserve(n) }`, `func A(n int) { I.Reserve(n, "manual") }`, `func Run(reason string) { I.Reserve(2) }`, `func Run(reason string) { I.Reserve(2, "auto") }`).Replace(chShopSrc),
			params: auto, levels: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inv, shop, test := tc.inv, tc.shop, chTestSrc
			if inv == "" {
				inv = chInvSrc
			}
			if tc.first {
				var out string
				var err error
				inv, shop, test, out, err = sigAgainRun(t, inv, shop, test, tc.params, tc.levels, true)
				if err != nil {
					t.Fatalf("uncalled=false: %v", err)
				}
				for _, w := range tc.firstLines {
					if !strings.Contains(out, w) {
						t.Errorf("uncalled=false answer lacks %q:\n%s", w, out)
					}
				}
				if tc.firstKeptLeft != "" && !strings.Contains(out, tc.firstKeptLeft) {
					t.Errorf("uncalled=false answer lacks %q:\n%s", tc.firstKeptLeft, out)
				}
				if tc.firstKeptLeft != "" && strings.Contains(out, "Nothing is left") || strings.Contains(out, "Try:") || strings.Contains(out, "uncalled=true") {
					t.Errorf("uncalled=false answer says nothing is left while one was kept, or offers a second call:\n%s", out)
				}
			}
			inv2, shop2, test2, out, err := sigAgainRun(t, inv, shop, test, tc.params, tc.levels, false)
			var ref *refusal
			if !errors.As(err, &ref) || !strings.Contains(ref.msg, "already declares these parameters, and no call passes other arguments") {
				t.Errorf("asked again on the tree left: %v\n%s", err, out)
			}
			if inv2 != inv || shop2 != shop || test2 != test {
				t.Errorf("asked again on the tree left, edited:\n%s", shop2)
			}
		})
	}
}
