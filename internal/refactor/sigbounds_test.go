package refactor

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// wideTree is n functions each calling inv.Inv.Reserve in files files, each called once by a
// function of its own (chain false); or a chain of n, each calling the next and the last Reserve.
func wideTree(t *testing.T, n int, chain bool, files int) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
	f := tr.file("inv/inv.go", chInvSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: chInv, Kind: graph.KindType, Name: "Inv", Span: span(chInvSrc, lineOf(chInvSrc, "type Inv"), "Inv", 0)},
		{Symbol: chRes, Kind: graph.KindMethod, Name: "Reserve", Parent: chInv, Span: span(chInvSrc, lineOf(chInvSrc, "Reserve("), "Reserve", 0)},
	}
	per := (n + files - 1) / files
	for k := 0; k < files; k++ {
		var b strings.Builder
		fmt.Fprintf(&b, "package shop\n\nimport \"m/inv\"\n\nvar I%d inv.Inv\n\n", k)
		type fn struct{ name, line, callee, word string }
		var fns []fn
		for i := k * per; i < min(n, (k+1)*per); i++ {
			name := fmt.Sprintf("F%d", i)
			var line string
			switch {
			case chain && i < n-1:
				line = fmt.Sprintf("func %s(x int) { F%d(x) }", name, i+1)
				fns = append(fns, fn{name, line, thSym(fmt.Sprintf("F%d()", i+1)), fmt.Sprintf("F%d", i+1)})
			default:
				line = fmt.Sprintf("func %s(x int) { I%d.Reserve(x) }", name, k)
				fns = append(fns, fn{name, line, chRes, "Reserve"})
			}
			b.WriteString(line + "\n\n")
			if !chain {
				line = fmt.Sprintf("func T%d() { %s(1) }", i, name)
				b.WriteString(line + "\n\n")
				fns = append(fns, fn{fmt.Sprintf("T%d", i), line, thSym(name + "()"), name})
			}
		}
		src := b.String()
		f := tr.file(fmt.Sprintf("shop/s%03d.go", k), src, graph.Exact)
		for _, x := range fns {
			sym := thSym(x.name + "()")
			f.Decls = append(f.Decls, graph.Decl{Symbol: sym, Kind: graph.KindFunction, Name: x.name, Span: span(src, lineOf(src, x.line), x.name, 0)})
			f.Refs = append(f.Refs, graph.Ref{From: sym, To: x.callee, Rel: graph.RelCall, Span: span(src, lineOf(src, x.line), x.word, 0)})
		}
	}
	return tr, tr.graph()
}

// Threading is bounded: past maxThreaded functions one call refuses, naming the counts and the
// call that threads fewer levels; a cancelled ask stops; and the answer to a wide change names
// every file and every function threaded and kept (a 90-file change).
func TestSignatureThreadingBounds(t *testing.T) {
	params := []string{"...", `reason string <- "auto"`}
	t.Run("past the bound", func(t *testing.T) {
		tr, g := wideTree(t, maxThreaded+1, false, 100)
		_, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 1, true, callform.MCP)
		want := fmt.Sprintf("propagate=true threads the new parameter through more than the %d functions one call does: %d at level 1. Ask without threading", maxThreaded, maxThreaded+1)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	})
	t.Run("a refusal says what would be kept, never Kept", func(t *testing.T) {
		tr, _ := wideTree(t, maxThreaded+1, false, 20)
		src := "package shop\n\nfunc E(reason int) { I0.Reserve(reason) }\n"
		f := tr.file("shop/e.go", src, graph.Exact)
		f.Decls = []graph.Decl{{Symbol: thSym("E()"), Kind: graph.KindFunction, Name: "E", Span: span(src, lineOf(src, "func E"), "E", 0)}}
		f.Refs = []graph.Ref{{From: thSym("E()"), To: chRes, Rel: graph.RelCall, Span: span(src, lineOf(src, "func E"), "Reserve", 0)}}
		_, err := planThreaded(context.Background(), tr.graph(), tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 1, false, callform.MCP)
		var ref *refusal
		if !errors.As(err, &ref) || !strings.Contains(ref.msg, "Would keep their parameters, their calls passing what was stated: shop.E (it already declares or reads a name reason") ||
			strings.Contains(ref.msg, "Kept their parameters") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		tr, g := wideTree(t, 3, true, 1)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := planThreaded(ctx, g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 5, true, callform.MCP); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})
	// Kept as uncalled=false asks, or threaded by default: the 90 functions nothing calls (T0 to
	// T89) are named either way; threaded, they are counted by directory in the answer, second
	// after its first line, and each is named in the record.
	for _, keep := range []bool{true, false} {
		t.Run(fmt.Sprintf("every fact of a 90-file change is named, in the answer or its record, uncalled=%v", !keep), func(t *testing.T) {
			tr, g := wideTree(t, 90, false, 90)
			p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 2, keep, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			p.rec = &record{}
			edited, full := editedLines(tr.root, p.edits, nil)
			p.rec.add("Edited:", full)
			lines := p.summaryLines(edited)
			answer := strings.Join(lines, "\n") + "\n" + p.done(nil)
			if len(answer) > 4*shownBudget {
				t.Errorf("the answer is %d bytes:\n%s", len(answer), answer)
			}
			out := answer + "\n" + strings.Join(p.rec.parts, "\n")
			for i := 0; i < 90; i++ {
				for _, w := range []string{fmt.Sprintf("s%03d.go", i), fmt.Sprintf("shop.F%d", i), fmt.Sprintf("shop.T%d", i)} {
					if !regexp.MustCompile(regexp.QuoteMeta(w) + `\b`).MatchString(out) {
						t.Fatalf("answer lacks %s:\n%s", w, out)
					}
				}
			}
			if keep {
				return
			}
			want := "Outside callers must change: 90 functions nothing in the workspace calls now take reason: by directory, shop/ 90; each named in the record below. Code outside the workspace, or a framework that calls them by reflection or by name, must pass it; nothing in the workspace checks those calls. To keep their parameters instead, ask with uncalled=false."
			if len(lines) < 2 || lines[1] != want {
				t.Errorf("the second line is not the uncalled ones threaded, counted:\n%s", answer)
			}
			if strings.Contains(answer, "shop.T5,") {
				t.Errorf("the answer lists the uncalled ones past a few:\n%s", answer)
			}
		})
	}
}
