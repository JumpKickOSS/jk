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
		_, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 1, said(false), callform.MCP)
		want := fmt.Sprintf("propagate=true threads the new parameter through more than the %d functions one call does: %d at level 1. Ask without threading", maxThreaded, maxThreaded+1)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		tr, g := wideTree(t, 3, true, 1)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := planThreaded(ctx, g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 5, said(false), callform.MCP); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})
	t.Run("every fact of a 90-file change is named, in the answer or its record", func(t *testing.T) {
		tr, g := wideTree(t, 90, false, 90)
		p, err := planThreaded(context.Background(), g, tr.root, "inv.Inv.Reserve", params, noneBuilt, goRules, 2, said(false), callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		p.rec = &record{}
		edited, full := editedLines(tr.root, p.edits, nil)
		p.rec.add("Edited:", full)
		answer := strings.Join(p.summaryLines(edited), "\n") + "\n" + p.done()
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
	})
}
