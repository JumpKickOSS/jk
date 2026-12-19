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
func sigAgainRun(t *testing.T, invSrc, shopSrc, testSrc string, params []string, levels int, uncalled *bool) (inv, shop, test, out string, err error) {
	t.Helper()
	tr, g := chainTreeOf(t, invSrc, shopSrc, testSrc)
	p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, levels, uncalled, callform.MCP)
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
		strings.Join(p.summaryLines(nil), "\n") + "\n" + p.done(), nil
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
// asked again with uncalled=true on the tree it left is refused, nothing edited: that is not the
// first call with the other answer (at propagate 2 and more it would thread less than a fresh
// uncalled=true call, then say nothing is left), and the calls passing the stated value are left
// as written, as a declaration done by hand leaves them (the review of tk-answers).
func TestSignatureAskedAgainOnTheTreeLeft(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	tests := []struct {
		name          string
		inv, shop     string
		params        []string
		levels        int
		first         bool // run uncalled=false first, then again with true on what it left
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
				inv, shop, test, out, err = sigAgainRun(t, inv, shop, test, tc.params, tc.levels, said(false))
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
			inv2, shop2, test2, out, err := sigAgainRun(t, inv, shop, test, tc.params, tc.levels, said(true))
			var ref *refusal
			if !errors.As(err, &ref) || !strings.Contains(ref.msg, "already declares these parameters, and no call passes other arguments") {
				t.Errorf("uncalled=true on the tree left: %v\n%s", err, out)
			}
			if inv2 != inv || shop2 != shop || test2 != test {
				t.Errorf("uncalled=true on the tree left edited:\n%s", shop2)
			}
		})
	}
}

// With uncalled not given, a function nothing calls that is kept anyway for another reason (it
// declares the new name, or takes a variadic) is not asked about: the answer would change no edit.
// The change is made, with the edits either answer gives; a function kept only because nothing
// calls it still asks.
func TestSignatureAsksOnlyWhenTheAnswerChangesSomething(t *testing.T) {
	noClash := strings.Replace(chShopSrc, "func Run(reason string)", "func Run(why string)", 1)
	auto := []string{"...", `reason string <- "auto"`}
	for _, tc := range []struct {
		name   string
		shop   string
		levels int
		asks   bool
	}{
		{"Run, uncalled, declares reason", chShopSrc, 1, false},
		{"Run, uncalled, takes a variadic", strings.Replace(noClash, "func Run(why string)", "func Run(why ...string)", 1), 1, false},
		{"Run, uncalled, nothing else keeps it", noClash, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, shop, test, out, err := sigAgainRun(t, chInvSrc, tc.shop, chTestSrc, auto, tc.levels, nil)
			var ref *refusal
			if asked := errors.As(err, &ref) && strings.Contains(ref.msg, "uncalled"); asked != tc.asks {
				t.Fatalf("asked %v, want %v: %v\n%s", asked, tc.asks, err, out)
			}
			if tc.asks {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if shop == tc.shop {
				t.Fatalf("nothing edited:\n%s", out)
			}
			for _, u := range []bool{false, true} {
				_, shopU, testU, _, err := sigAgainRun(t, chInvSrc, tc.shop, chTestSrc, auto, tc.levels, said(u))
				if err != nil {
					t.Fatalf("uncalled=%v: %v", u, err)
				}
				if shopU != shop || testU != test {
					t.Errorf("uncalled=%v edits otherwise:\n%s\nnot given:\n%s", u, shopU, shop)
				}
			}
		})
	}
}
