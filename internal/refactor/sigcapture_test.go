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

// A new parameter whose name the function already reads, undeclared, is refused only where
// something outside the function binds that name, naming what and where; where nothing does (the
// body read it before it compiled) the change goes ahead and says so; where jk cannot tell, the
// refusal says that, with a remedy that works.
func TestSignatureCapture(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	tsAuto := []string{"...", `reason: string <- "auto"`}
	jAuto := []string{"...", `String reason <- "auto"`}
	jInv := func(body string, extra ...string) r3File {
		return r3File{path: "src/p/Inv.java", src: "package p;\n\n" + strings.Join(extra, "") + "public class Inv extends Base {\n" + body + "  public void reserve(int n) { log(reason); }\n}\n",
			decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}}
	}
	goInv := func(src string) r3File {
		return r3File{path: "inv/inv.go", src: src, decls: []r3Decl{{chInv, graph.KindType, "Inv", "type Inv", ""}, {chRes, graph.KindMethod, "Reserve", "Reserve(", chInv}}}
	}
	// tsErr is src/inv.ts reading reason, which nothing declares, with a call past it the
	// compiler bound (a reference the facts hold after the use).
	tsErr := r3File{path: "src/inv.ts", src: "export class Inv {\n  reserve(n: number): void {\n    log(reason)\n  }\n  other(): void { log(\"x\") }\n}\nfunction log(x: unknown) {}\n",
		decls: []r3Decl{{r3InvT, graph.KindType, "Inv", "class Inv", ""}, {r3ResT, graph.KindMethod, "reserve", "reserve(", r3InvT},
			{r3InvT + "other().", graph.KindMethod, "other", "other(", r3InvT}, {r3TS + "src/inv/log().", graph.KindFunction, "log", "function log", ""}},
		refs: []r3Ref{{r3ResT, r3TS + "src/inv/log().", graph.RelCall, "log(reason)", "log", 0}, {r3InvT + "other().", r3TS + "src/inv/log().", graph.RelCall, "other()", "log", 0}}}
	tests := []struct {
		name    string
		files   []r3File
		partial []string // files the compiler found in error
		gomod   bool
		address string
		params  []string
		rules   func(string) *protocol.RefactorRules
		refused string
		want    []string
		lines   []string
	}{
		// Java.
		{name: "Java: a field of the class, named bare: refused, naming the field",
			files:   []r3File{jInv("  String reason = \"x\";\n")},
			address: "Inv.reserve", params: jAuto,
			refused: "Nothing was edited: Inv.reserve reads reason at src/p/Inv.java:5, which names the field at src/p/Inv.java:4: the new parameter would take its place there. Name the new parameter otherwise."},
		{name: "Java: the compiler's binding names the field as the graph holds it",
			files: func() []r3File {
				f := jInv("  String reason = \"x\";\n")
				f.decls = append(f.decls, r3Decl{r3TS + "p/Inv#reason.", graph.KindField, "reason", "String reason", r3JInvT})
				f.refs = []r3Ref{{r3JResT, r3TS + "p/Inv#reason.", graph.RelRead, "log(reason)", "reason", 0}}
				return []r3File{f}
			}(),
			address: "Inv.reserve", params: jAuto, refused: "which names the field Inv.reason at src/p/Inv.java:4"},
		{name: "Java: an inherited field outside the workspace: refused, naming it",
			files: func() []r3File {
				f := jInv("")
				f.refs = []r3Ref{{r3JResT, "lang ext ext v1 `ext`/Base#reason.", graph.RelRead, "log(reason)", "reason", 0}}
				return []r3File{f}
			}(),
			address: "Inv.reserve", params: jAuto, refused: "which names Base.reason, declared outside the workspace"},
		{name: "Java: a static import of the name: refused, naming the import",
			files:   []r3File{jInv("", "import static q.Why.reason;\n\n")},
			address: "Inv.reserve", params: jAuto, refused: "which names the import at src/p/Inv.java:3"},
		{name: "Java: nothing the file or the facts show binds it (a supertype's, maybe): jk cannot tell",
			files:   []r3File{jInv("")},
			address: "Inv.reserve", params: jAuto,
			refused: "Nothing was edited: jk cannot tell what reason at src/p/Inv.java:4 names (Inv.reserve does not declare it, and no fact binds it), and the new parameter would take its place there. Take that use out and put it back after this call, or name the new parameter otherwise."},

		// TypeScript.
		{name: "TypeScript: an import of the name: refused, naming the import",
			files:   []r3File{r3Inv("src/inv.ts", "import { reason } from \"./r\"\nexport class Inv {\n  reserve(n: number): void { log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "reads reason at src/inv.ts:3, which names the import at src/inv.ts:1"},
		{name: "TypeScript: a module's variable of the name: refused, naming it",
			files:   []r3File{r3Inv("src/inv.ts", "const reason = \"m\"\nexport class Inv {\n  reserve(n: number): void { log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "which names the top-level declaration at src/inv.ts:1"},
		{name: "TypeScript: bound to nothing (the compiler found the file in error and bound nothing there): changed, and said",
			files: []r3File{tsErr}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: tsAuto,
			want:  []string{"reserve(n: number, reason: string): void {\n    log(reason)"},
			lines: []string{"reason at src/inv.ts:3 named nothing before; it now reads the new parameter."}},
		{name: "TypeScript: a file the compiler read clean binds every name: jk cannot tell what",
			files:   []r3File{tsErr},
			address: "Inv.reserve", params: tsAuto, refused: "jk cannot tell what reason at src/inv.ts:3 names"},
		{name: "TypeScript: a name the language declares everywhere: refused, saying so",
			files:   []r3File{r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log(console) }\n}\n")},
			address: "Inv.reserve", params: []string{"...", `console: string <- "auto"`}, refused: "which names console, which the language declares everywhere"},

		// Go.
		{name: "Go: a package variable in the file: refused, naming it",
			files: []r3File{goInv("package inv\n\nvar reason = \"pkg\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { _ = reason }\n")},
			gomod: true, address: "inv.Inv.Reserve", params: auto, rules: goRules,
			refused: "reads reason at inv/inv.go:7, which names the top-level declaration at inv/inv.go:3"},
		{name: "Go: a package variable in another file of the package: refused, naming it",
			files: []r3File{goInv("package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { _ = reason }\n"),
				{path: "inv/vars.go", src: "package inv\n\nconst reason = \"pkg\"\n"}},
			gomod: true, address: "inv.Inv.Reserve", params: auto, rules: goRules,
			refused: "which names the top-level declaration at inv/vars.go:3"},
		{name: "Go: an import of the name: refused, naming it",
			files: []r3File{goInv("package inv\n\nimport reason \"strings\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { _ = reason.ToUpper }\n")},
			gomod: true, address: "inv.Inv.Reserve", params: auto, rules: goRules,
			refused: "which names the import at inv/inv.go:3"},
		{name: "Go: a built-in name: refused, saying the language declares it",
			files: []r3File{goInv("package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) { _ = len(\"x\") }\n")},
			gomod: true, address: "inv.Inv.Reserve", params: []string{"...", `len int <- 1`}, rules: goRules,
			refused: "which names len, which the language declares everywhere"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			if tc.gomod {
				tr.file("go.mod", "module m\n\ngo 1.22\n", graph.Exact)
			}
			for _, fl := range tc.files {
				f := tr.file(fl.path, fl.src, graph.Exact)
				for _, p := range tc.partial {
					if p == fl.path {
						f.Files[0].Partial = true
					}
				}
				for _, d := range fl.decls {
					f.Decls = append(f.Decls, graph.Decl{Symbol: d.sym, Kind: d.kind, Name: d.name, Parent: d.parent, Span: span(fl.src, lineOf(fl.src, d.line), d.name, 0)})
				}
				for _, r := range fl.refs {
					f.Refs = append(f.Refs, graph.Ref{From: r.from, To: r.to, Rel: r.rel, Span: span(fl.src, lineOf(fl.src, r.line), r.word, r.n)})
				}
			}
			g := tr.graph()
			before := snapshot(t, tr.root)
			p, err := planThreaded(context.Background(), g, tr.root, tc.address, tc.params, noneBuilt, tc.rules, 0, false, callform.MCP)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal with %q", err, tc.refused)
				}
				for k, v := range snapshot(t, tr.root) {
					if before[k] != v {
						t.Errorf("a refusal changed %s", k)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			var all strings.Builder
			for _, fl := range tc.files {
				all.WriteString(got[fl.path])
			}
			for _, w := range tc.want {
				if !strings.Contains(all.String(), w) {
					t.Errorf("lacks %q:\n%s", w, all.String())
				}
			}
			out := strings.Join(p.summaryLines(nil), "\n")
			for _, l := range tc.lines {
				if !strings.Contains(out, l) {
					t.Errorf("answer lacks %q:\n%s", l, out)
				}
			}
		})
	}
}
