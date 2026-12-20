package refactor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// A new parameter whose name the function already reads where no declaration of its own is in
// scope is refused: naming what binds that name and where, when jk knows, else saying jk cannot
// tell, with a remedy that works. It never goes ahead on the ground that the use named nothing,
// which no fact proves: not where the file is in error with facts past the use, not for a library
// or DOM global the facts do not reach, not at a shorthand property. A nested function's or
// class's own declaration of the name is its own: the change goes ahead and leaves it as it is.
func TestSignatureCapture(t *testing.T) {
	auto := []string{"...", `reason string <- "auto"`}
	tsAuto := []string{"...", `reason: string <- "auto"`}
	jAuto := []string{"...", `String reason <- "auto"`}
	jInv := func(body string, extra ...string) r3File {
		return r3File{path: "src/p/Inv.java", src: "package p;\n\n" + strings.Join(extra, "") + "public class Inv extends Base {\n" + body + "  public void reserve(int n) { log(reason); }\n}\n",
			decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}}
	}
	jInvBody := func(body string) r3File {
		return r3File{path: "src/p/Inv.java", src: "package p;\n\npublic class Inv extends Base {\n" + body + "}\n",
			decls: []r3Decl{{r3JInvT, graph.KindType, "Inv", "class Inv", ""}, {r3JResT, graph.KindMethod, "reserve", "reserve(", r3JInvT}}}
	}
	// tsGlobal is src/inv.ts reading name bare, with a call past it the compiler bound.
	tsGlobal := func(name string) r3File {
		f := r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void {\n    log("+name+")\n  }\n  other(): void { log(\"x\") }\n}\nfunction log(x: unknown) {}\n")
		f.decls = append(f.decls, r3Decl{r3InvT + "other().", graph.KindMethod, "other", "other(", r3InvT}, r3Decl{r3TS + "src/inv/log().", graph.KindFunction, "log", "function log", ""})
		f.refs = []r3Ref{{r3ResT, r3TS + "src/inv/log().", graph.RelCall, "log(" + name + ")", "log", 0}, {r3InvT + "other().", r3TS + "src/inv/log().", graph.RelCall, "other()", "log", 0}}
		return f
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
		// inferred are the indexes of the first file's references graded inferred (a lead).
		inferred []int
		gomod    bool
		address  string
		params   []string
		rules    func(string) *protocol.RefactorRules
		refused  string
		want     []string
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
		{name: "Java: an anonymous class's field of the name, read outside it too: refused for the outer use",
			files:   []r3File{jInvBody("  public void reserve(int n) { Runnable r = new Runnable() { int reason = 1; public void run() { log(reason); } }; log(reason); }\n")},
			address: "Inv.reserve", params: jAuto, refused: "jk cannot tell what reason at src/p/Inv.java:4 names"},
		{name: "Java: a local class's own parameter of the name: changed, the class left as it is",
			files:   []r3File{jInvBody("  public void reserve(int n) { class L { int f(int reason) { return reason; } } }\n")},
			address: "Inv.reserve", params: jAuto,
			want: []string{"public void reserve(int n, String reason) { class L { int f(int reason) { return reason; } } }"}},
		{name: "Java: nothing the file or the facts show binds it (a supertype's, maybe): jk cannot tell",
			files:   []r3File{jInv("")},
			address: "Inv.reserve", params: jAuto,
			refused: "Nothing was edited: jk cannot tell what reason at src/p/Inv.java:4 names (Inv.reserve does not declare it there, and no fact binds it), and the new parameter would take its place there. Take that use out and put it back after this call, or name the new parameter otherwise."},

		// TypeScript.
		{name: "TypeScript: an import of the name: refused, naming the import",
			files:   []r3File{r3Inv("src/inv.ts", "import { reason } from \"./r\"\nexport class Inv {\n  reserve(n: number): void { log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "reads reason at src/inv.ts:3, which names the import at src/inv.ts:1"},
		{name: "TypeScript: a module's variable of the name: refused, naming it",
			files:   []r3File{r3Inv("src/inv.ts", "const reason = \"m\"\nexport class Inv {\n  reserve(n: number): void { log(reason) }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "which names the top-level declaration at src/inv.ts:1"},
		{name: "TypeScript: the file in error, facts past the use, none at it: jk cannot tell (no fact proves it named nothing)",
			files: []r3File{tsErr}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: tsAuto, refused: "jk cannot tell what reason at src/inv.ts:3 names"},
		{name: "TypeScript: a shorthand property, its value's binder unknown (the facts hold only the property it sets): jk cannot tell",
			files: func() []r3File {
				f := r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log({ n, origin }); log(reason) }\n}\n")
				f.decls = append(f.decls, r3Decl{r3TS + "src/inv/Opts#origin.", graph.KindProperty, "origin", "{ n, origin }", r3InvT})
				f.refs = []r3Ref{{r3ResT, r3TS + "src/inv/Opts#origin.", graph.RelWrite, "{ n, origin }", "origin", 0}}
				return []r3File{f}
			}(), partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `origin: string <- "x"`}, refused: "jk cannot tell what origin at src/inv.ts:2 names"},
		{name: "TypeScript: a shorthand property whose value the facts read: refused, naming the value's binder, not the property",
			files: func() []r3File {
				f := r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log({ n, origin }) }\n}\n")
				f.refs = []r3Ref{{r3ResT, r3TS + "src/inv/Opts#origin.", graph.RelWrite, "{ n, origin }", "origin", 0},
					{r3ResT, "ts lib lib . `lib.dom.d.ts`/origin.", graph.RelRead, "{ n, origin }", "origin", 0}}
				return []r3File{f}
			}(), inferred: []int{1},
			address: "Inv.reserve", params: []string{"...", `origin: string <- "x"`}, refused: "which names lib.dom.d.ts.origin, declared outside the workspace"},
		{name: "TypeScript: the reviewer's program (a shorthand read of a DOM global the facts do not reach): jk cannot tell",
			files:   []r3File{r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log({ n, origin }); log(\"x\") }\n}\n")},
			partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `origin: string <- "x"`}, refused: "jk cannot tell what origin at src/inv.ts:2 names"},
		{name: "TypeScript: a declare global in another file, bound at the use: refused, naming it",
			files: func() []r3File {
				f := r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { log(region) }\n}\n")
				f.refs = []r3Ref{{r3ResT, r3TS + "src/globals/region.", graph.RelRead, "log(region)", "region", 0}}
				g := r3File{path: "src/globals.ts", src: "declare global {\n  var region: string\n}\nexport {}\n",
					decls: []r3Decl{{r3TS + "src/globals/region.", graph.KindVariable, "region", "var region", ""}}}
				return []r3File{f, g}
			}(),
			address: "Inv.reserve", params: []string{"...", `region: string <- "x"`}, refused: "which names the variable globals.region at src/globals.ts:2"},
		{name: "TypeScript: an import a nested arrow's parameter shadows only inside it: refused, naming the import",
			files:   []r3File{r3Inv("src/inv.ts", "import { version } from \"node:process\"\nexport class Inv {\n  reserve(n: number): void { const f = (version: string) => version; log(version + f(\"x\")) }\n}\n")},
			address: "Inv.reserve", params: []string{"...", `version: string <- "x"`}, refused: "reads version at src/inv.ts:3, which names the import at src/inv.ts:1"},
		{name: "TypeScript: an assignment through a pattern to a module's variable: refused, naming it (a pattern there declares nothing)",
			files:   []r3File{r3Inv("src/inv.ts", "let reason = \"m\"\nexport class Inv {\n  reserve(n: number): void { [reason] = [\"x\"] }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "reads reason at src/inv.ts:3, which names the top-level declaration at src/inv.ts:1"},
		{name: "TypeScript: a loop assigning a module's variable through a pattern, its body reading it: refused, naming it",
			files:   []r3File{r3Inv("src/inv.ts", "let reason = \"m\"\nexport class Inv {\n  reserve(n: number): void { for ({ reason } of [{ reason: \"x\" }]) { log(reason) } }\n}\n")},
			address: "Inv.reserve", params: tsAuto, refused: "reads reason at src/inv.ts:3, which names the top-level declaration at src/inv.ts:1"},
		{name: "JavaScript: a nested function's own plain parameter of the name: changed, the function left as it is",
			files:   []r3File{r3Inv("src/inv.js", "export class Inv {\n  reserve(n) { function g(reason) { return reason } log(g(n)) }\n}\n")},
			address: "Inv.reserve", params: []string{"...", `reason <- "auto"`},
			want: []string{"reserve(n, reason) { function g(reason) { return reason } log(g(n)) }"}},
		{name: "TypeScript: a nested arrow's own parameter of the name: changed, the arrow left as it is",
			files:   []r3File{r3Inv("src/inv.ts", "export class Inv {\n  reserve(n: number): void { const f = (version: string) => version; log(f(\"x\")) }\n}\n")},
			address: "Inv.reserve", params: []string{"...", `version: string <- "x"`},
			want: []string{"reserve(n: number, version: string): void { const f = (version: string) => version; log(f(\"x\")) }"}},
		{name: "TypeScript: the DOM's or the library's name, which the facts do not reach, the file in error: jk cannot tell",
			files: []r3File{tsGlobal("name")}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `name: string <- "x"`}, refused: "jk cannot tell what name at src/inv.ts:3 names"},
		{name: "TypeScript: the DOM's or the library's status, which the facts do not reach, the file in error: jk cannot tell",
			files: []r3File{tsGlobal("status")}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `status: string <- "x"`}, refused: "jk cannot tell what status at src/inv.ts:3 names"},
		{name: "TypeScript: the DOM's or the library's length, which the facts do not reach, the file in error: jk cannot tell",
			files: []r3File{tsGlobal("length")}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `length: string <- "x"`}, refused: "jk cannot tell what length at src/inv.ts:3 names"},
		{name: "TypeScript: the DOM's or the library's top, which the facts do not reach, the file in error: jk cannot tell",
			files: []r3File{tsGlobal("top")}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `top: string <- "x"`}, refused: "jk cannot tell what top at src/inv.ts:3 names"},
		{name: "TypeScript: the DOM's or the library's event, which the facts do not reach, the file in error: jk cannot tell",
			files: []r3File{tsGlobal("event")}, partial: []string{"src/inv.ts"},
			address: "Inv.reserve", params: []string{"...", `event: string <- "x"`}, refused: "jk cannot tell what event at src/inv.ts:3 names"},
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
		{name: "Go: a dot import's name, declared only in a nested block: jk cannot tell (the outer use is checked)",
			files: []r3File{goInv("package inv\n\nimport . \"strings\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) string { if n > 0 { ToUpper := 1; _ = ToUpper }; return ToUpper(\"x\") }\n")},
			gomod: true, address: "inv.Inv.Reserve", params: []string{"...", `ToUpper func(string) string <- nil`}, rules: goRules,
			refused: "jk cannot tell what ToUpper at inv/inv.go:7 names"},
		{name: "Go: the same, the compiler's binding at the use: refused, naming it",
			files: func() []r3File {
				f := goInv("package inv\n\nimport . \"strings\"\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) string { if n > 0 { ToUpper := 1; _ = ToUpper }; return ToUpper(\"x\") }\n")
				f.refs = []r3Ref{{chRes, "go std std . strings/ToUpper().", graph.RelCall, "return ToUpper", "ToUpper", 2}}
				return []r3File{f}
			}(),
			gomod: true, address: "inv.Inv.Reserve", params: []string{"...", `ToUpper func(string) string <- nil`}, rules: goRules,
			refused: "reads ToUpper at inv/inv.go:7, which names strings.ToUpper(), declared outside the workspace"},
		{name: "Go: a closure's own parameter of the name: changed, the closure left as it is",
			files: []r3File{goInv("package inv\n\ntype Inv struct{}\n\nfunc (Inv) Reserve(n int) func(int) int { return func(ToUpper int) int { return ToUpper } }\n")},
			gomod: true, address: "inv.Inv.Reserve", params: []string{"...", `ToUpper int <- 1`}, rules: goRules,
			want: []string{"Reserve(n int, ToUpper int) func(int) int { return func(ToUpper int) int { return ToUpper } }"}},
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
				for i, r := range fl.refs {
					ref := graph.Ref{From: r.from, To: r.to, Rel: r.rel, Span: span(fl.src, lineOf(fl.src, r.line), r.word, r.n)}
					if fl.path == tc.files[0].path && slices.Contains(tc.inferred, i) {
						ref.Grade = graph.Inferred
					}
					f.Refs = append(f.Refs, ref)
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
			if out := strings.Join(p.summaryLines(nil), "\n"); strings.Contains(out, "named nothing") {
				t.Errorf("the answer says a use named nothing:\n%s", out)
			}
		})
	}
}
