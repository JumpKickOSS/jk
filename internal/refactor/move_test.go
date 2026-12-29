package refactor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// lang's rules with a move spelling, Java's shape.
var moveRules = func() map[string]*protocol.RefactorRules {
	r := *langRules["lang"]
	r.Moves = &protocol.RefactorMoves{Separator: ".", Static: "static", Import: "import {name}", StaticImport: "import static {name}", Package: "package "}
	return map[string]*protocol.RefactorRules{"lang": &r}
}()

const (
	utilSrc   = "package p\nclass Util {\n  public static int k = 2;\n  /** Twice. */\n  static int twice(int x) { return x * k; }\n  static int use() { return twice(1); }\n  int inst() { return 0; }\n}\n"
	destSrc   = "package q\n\nclass Dest {\n  int other() { return 1; }\n}\n"
	callerSrc = "package p\nclass Caller {\n  int run() { return Util.twice(3); }\n}\n"

	sUtil      = "lang . . . p/Util#"
	sUtilK     = "lang . . . p/Util#k."
	sUtilTwice = "lang . . . p/Util#twice(int)."
	sUtilUse   = "lang . . . p/Util#use()."
	sUtilInst  = "lang . . . p/Util#inst()."
	sDest      = "lang . . . q/Dest#"
	sCaller    = "lang . . . p/Caller#"
	sCallerRun = "lang . . . p/Caller#run()."
)

func moveTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Util.x", utilSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sUtil, Kind: graph.KindType, Name: "Util", Span: span(utilSrc, 2, "Util", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 8, Col: 2}}},
		{Symbol: sUtilK, Kind: graph.KindField, Name: "k", Visibility: graph.VisPublic, Parent: sUtil, Span: span(utilSrc, 3, "k", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 3}, End: graph.Pos{Line: 3, Col: 27}}},
		{Symbol: sUtilTwice, Kind: graph.KindMethod, Name: "twice", Parent: sUtil, Span: span(utilSrc, 5, "twice", 0), Extent: graph.Span{Start: graph.Pos{Line: 5, Col: 3}, End: graph.Pos{Line: 5, Col: 45}}},
		{Symbol: sUtilUse, Kind: graph.KindMethod, Name: "use", Parent: sUtil, Span: span(utilSrc, 6, "use", 0), Extent: graph.Span{Start: graph.Pos{Line: 6, Col: 3}, End: graph.Pos{Line: 6, Col: 40}}},
		{Symbol: sUtilInst, Kind: graph.KindMethod, Name: "inst", Parent: sUtil, Span: span(utilSrc, 7, "inst", 0), Extent: graph.Span{Start: graph.Pos{Line: 7, Col: 3}, End: graph.Pos{Line: 7, Col: 27}}},
	}
	f.Refs = []graph.Ref{
		{From: sUtilTwice, To: sUtilK, Rel: graph.RelRead, Span: span(utilSrc, 5, "k", 0)},
		{From: sUtilUse, To: sUtilTwice, Rel: graph.RelCall, Span: span(utilSrc, 6, "twice", 0)},
	}
	f = tr.file("q/Dest.x", destSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sDest, Kind: graph.KindType, Name: "Dest", Span: span(destSrc, 3, "Dest", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 1}, End: graph.Pos{Line: 5, Col: 2}}},
		{Symbol: "lang . . . q/Dest#other().", Kind: graph.KindMethod, Name: "other", Parent: sDest, Span: span(destSrc, 4, "other", 0)},
	}
	f = tr.file("p/Caller.x", callerSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sCaller, Kind: graph.KindType, Name: "Caller", Span: span(callerSrc, 2, "Caller", 0)},
		{Symbol: sCallerRun, Kind: graph.KindMethod, Name: "run", Parent: sCaller, Span: span(callerSrc, 3, "run", 0)},
	}
	f.Refs = []graph.Ref{
		{From: sCallerRun, To: sUtil, Rel: graph.RelTypeRef, Span: span(callerSrc, 3, "Util", 0)},
		{From: sCallerRun, To: sUtilTwice, Rel: graph.RelCall, Span: span(callerSrc, 3, "twice", 0)},
	}
	return tr, tr.graph()
}

// movesAStaticMethodToAnotherPackage: the qualifier of every use names the new type (imported),
// an unqualified use in the old type is qualified, and the moved body qualifies the old type's
// field it reads, importing the old type.
func TestPlanMoveStatic(t *testing.T) {
	tr, g := moveTree(t)
	p, err := planMove(g, tr.root, moveRules, nil, "Util.twice", "Dest", noneBuilt)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"p/Util.x":   "package p\n\nimport q.Dest\n\nclass Util {\n  public static int k = 2;\n  static int use() { return Dest.twice(1); }\n  int inst() { return 0; }\n}\n",
		"q/Dest.x":   "package q\n\nimport p.Util\n\nclass Dest {\n  int other() { return 1; }\n\n  /** Twice. */\n  static int twice(int x) { return x * Util.k; }\n}\n",
		"p/Caller.x": "package p\n\nimport q.Dest\n\nclass Caller {\n  int run() { return Dest.twice(3); }\n}\n",
	}
	for f, w := range want {
		if got := string(p.contents[f]); got != w {
			t.Errorf("%s:\n%s\nwant:\n%s", f, got, w)
		}
	}
	if p.newIDs[sUtilTwice] != "lang . . . q/Dest#twice(int)." {
		t.Errorf("new id %q", p.newIDs[sUtilTwice])
	}
}

// A member its old type makes public (an interface's in Java) says so where it lands, and one that
// says it already is left as it is.
func TestPlanMoveSaysImpliedPublic(t *testing.T) {
	rules := *moveRules["lang"]
	moves := *rules.Moves
	moves.Public = "public"
	rules.Moves = &moves
	for _, tc := range []struct{ name, was, now string }{
		{"on its own line", "  @Pure\n  static int one() { return 1; }", "  @Pure\n  public static int one() { return 1; }"},
		{"after an annotation", "  @Pure static int one() { return 1; }", "  @Pure public static int one() { return 1; }"},
		{"said", "  public static int one() { return 1; }", "  public static int one() { return 1; }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			text := "package p\ninterface Shape {\n" + tc.was + "\n}\n"
			last := 3 + strings.Count(tc.was, "\n")
			f := tr.file("p/Shape.x", text, graph.Exact)
			f.Decls = []graph.Decl{
				{Symbol: "lang . . . p/Shape#", Kind: graph.KindInterface, Name: "Shape", Span: span(text, 2, "Shape", 0),
					Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: last + 1, Col: 2}}},
				{Symbol: "lang . . . p/Shape#one().", Kind: graph.KindMethod, Name: "one", Visibility: graph.VisPublic, Parent: "lang . . . p/Shape#",
					Span: span(text, last, "one", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 3}, End: graph.Pos{Line: last, Col: 60}}},
			}
			f = tr.file("q/Dest.x", destSrc, graph.Exact)
			f.Decls = []graph.Decl{
				{Symbol: sDest, Kind: graph.KindType, Name: "Dest", Span: span(destSrc, 3, "Dest", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 1}, End: graph.Pos{Line: 5, Col: 2}}},
			}
			p, err := planMove(tr.graph(), tr.root, map[string]*protocol.RefactorRules{"lang": &rules}, nil, "Shape.one", "Dest", noneBuilt)
			if err != nil {
				t.Fatal(err)
			}
			want := "package q\n\nclass Dest {\n  int other() { return 1; }\n\n" + tc.now + "\n}\n"
			if got := string(p.contents["q/Dest.x"]); got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// A move and a pull up in files whose lines end in CRLF write CRLF on every line: the moved text,
// the blank line before it and the imports added.
func TestPlanMoveKeepsCRLF(t *testing.T) {
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	tests := []struct {
		name string
		tree func(*testing.T) (*tree, *graph.Graph)
		plan func(*graph.Graph, string) (*movePlan, error)
		want map[string]string // with LF; the files are read with CRLF
	}{
		{name: "move", tree: moveTree,
			plan: func(g *graph.Graph, root string) (*movePlan, error) {
				return planMove(g, root, moveRules, nil, "Util.twice", "Dest", noneBuilt)
			},
			want: map[string]string{
				"p/Util.x":   "package p\n\nimport q.Dest\n\nclass Util {\n  public static int k = 2;\n  static int use() { return Dest.twice(1); }\n  int inst() { return 0; }\n}\n",
				"q/Dest.x":   "package q\n\nimport p.Util\n\nclass Dest {\n  int other() { return 1; }\n\n  /** Twice. */\n  static int twice(int x) { return x * Util.k; }\n}\n",
				"p/Caller.x": "package p\n\nimport q.Dest\n\nclass Caller {\n  int run() { return Dest.twice(3); }\n}\n",
			}},
		{name: "pull up", tree: pullTree,
			plan: func(g *graph.Graph, root string) (*movePlan, error) {
				return planPullUp(g, root, moveRules, "Sub.twice", "", noneBuilt)
			},
			want: map[string]string{
				"p/Base.x": "package p\n\nimport q.Helper\n\nclass Base {\n  int unit() { return 1; }\n\n  int twice() { return Helper.two() * unit(); }\n}\n",
				"p/Sub.x":  "package p\nclass Sub extends Base {\n  int own = 3;\n  int mine() { return own; }\n}\n",
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := tc.tree(t)
			for _, f := range tr.frags {
				fn := filepath.Join(tr.root, filepath.FromSlash(f.Unit))
				b, err := os.ReadFile(fn)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(fn, []byte(crlf(string(b))), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			p, err := tc.plan(g, tr.root)
			if err != nil {
				t.Fatal(err)
			}
			for f, w := range tc.want {
				if got := string(p.contents[f]); got != crlf(w) {
					t.Errorf("%s:\n%q\nwant:\n%q", f, got, crlf(w))
				}
			}
		})
	}
}

func TestPlanMoveRefusals(t *testing.T) {
	tr, g := moveTree(t)
	for _, c := range []struct{ address, to, want string }{
		{"Util.inst", "Dest", "instance member"},
		{"Util.nothing", "Dest", "no method or field"},
		{"Util.twice", "Nowhere", "no type in this workspace is Nowhere"},
		{"Util.twice", "Util", "already declared in"},
	} {
		if _, err := planMove(g, tr.root, moveRules, nil, c.address, c.to, noneBuilt); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s → %s: %v, want %q", c.address, c.to, err, c.want)
		}
	}
	if _, err := planMove(g, tr.root, langRules, nil, "Util.twice", "Dest", noneBuilt); err == nil || !strings.Contains(err.Error(), "RefactorRules.moves") {
		t.Errorf("no move rules: %v", err)
	}
}

const (
	baseSrc = "package p\nclass Base {\n  int unit() { return 1; }\n}\n"
	subSrc  = "package p\nimport q.Helper\nclass Sub extends Base {\n  int own = 3;\n  int twice() { return Helper.two() * unit(); }\n  int mine() { return own; }\n}\n"

	sBase      = "lang . . . p/Base#"
	sBaseUnit  = "lang . . . p/Base#unit()."
	sSub       = "lang . . . p/Sub#"
	sSubOwn    = "lang . . . p/Sub#own."
	sSubTwice  = "lang . . . p/Sub#twice()."
	sSubMine   = "lang . . . p/Sub#mine()."
	sHelper    = "lang . . . q/Helper#"
	sHelperTwo = "lang . . . q/Helper#two()."
)

func pullTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Base.x", baseSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sBase, Kind: graph.KindType, Name: "Base", Span: span(baseSrc, 2, "Base", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 4, Col: 2}}},
		{Symbol: sBaseUnit, Kind: graph.KindMethod, Name: "unit", Parent: sBase, Span: span(baseSrc, 3, "unit", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 3}, End: graph.Pos{Line: 3, Col: 27}}},
	}
	f = tr.file("p/Sub.x", subSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sSub, Kind: graph.KindType, Name: "Sub", Span: span(subSrc, 3, "Sub", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 1}, End: graph.Pos{Line: 7, Col: 2}}},
		{Symbol: sSubOwn, Kind: graph.KindField, Name: "own", Parent: sSub, Span: span(subSrc, 4, "own", 0), Extent: graph.Span{Start: graph.Pos{Line: 4, Col: 3}, End: graph.Pos{Line: 4, Col: 15}}},
		{Symbol: sSubTwice, Kind: graph.KindMethod, Name: "twice", Parent: sSub, Span: span(subSrc, 5, "twice", 0), Extent: graph.Span{Start: graph.Pos{Line: 5, Col: 3}, End: graph.Pos{Line: 5, Col: 52}}},
		{Symbol: sSubMine, Kind: graph.KindMethod, Name: "mine", Parent: sSub, Span: span(subSrc, 6, "mine", 0), Extent: graph.Span{Start: graph.Pos{Line: 6, Col: 3}, End: graph.Pos{Line: 6, Col: 31}}},
	}
	f.Refs = []graph.Ref{
		{From: "", To: sHelper, Rel: graph.RelImport, Span: span(subSrc, 2, "Helper", 0)},
		{From: sSub, To: sBase, Rel: graph.RelInherits, Span: span(subSrc, 3, "Base", 0)},
		{From: sSubTwice, To: sHelper, Rel: graph.RelTypeRef, Span: span(subSrc, 5, "Helper", 0)},
		{From: sSubTwice, To: sHelperTwo, Rel: graph.RelCall, Span: span(subSrc, 5, "two", 0)},
		{From: sSubTwice, To: sBaseUnit, Rel: graph.RelCall, Span: span(subSrc, 5, "unit", 0)},
		{From: sSubMine, To: sSubOwn, Rel: graph.RelRead, Span: span(subSrc, 6, "own", 0)},
	}
	return tr, tr.graph()
}

// pullsAnInstanceMethodUp: the declaration moves to the type above with the import it needs, and
// the old file's import only it used goes; uses are left as written.
func TestPlanPullUp(t *testing.T) {
	tr, g := pullTree(t)
	p, err := planPullUp(g, tr.root, moveRules, "Sub.twice", "", noneBuilt)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"p/Base.x": "package p\n\nimport q.Helper\n\nclass Base {\n  int unit() { return 1; }\n\n  int twice() { return Helper.two() * unit(); }\n}\n",
		"p/Sub.x":  "package p\nclass Sub extends Base {\n  int own = 3;\n  int mine() { return own; }\n}\n",
	}
	for f, w := range want {
		if got := string(p.contents[f]); got != w {
			t.Errorf("%s:\n%s\nwant:\n%s", f, got, w)
		}
	}
	if _, err := planPullUp(g, tr.root, moveRules, "Sub.mine", "", noneBuilt); err == nil || !strings.Contains(err.Error(), "it uses Sub.own") {
		t.Errorf("a method using the type's own field: %v", err)
	}
	if _, err := planPullUp(g, tr.root, moveRules, "Base.unit", "", noneBuilt); err == nil || !strings.Contains(err.Error(), "extends no type") {
		t.Errorf("a type with nothing above it: %v", err)
	}
}

// A file asked of move is answered with the rename that moves it, in the asking channel's form;
// nothing is read or written.
func TestMoveOfAFileNamesTheRename(t *testing.T) {
	for _, tc := range []struct {
		form          callform.Form
		address, want string
	}{
		{callform.MCP, "file:src/a.ts", `rename: rename(address="file:src/a.ts", to="src/b/a.ts")`},
		{callform.CLI, "src/a.ts", "rename: jk code rename file:src/a.ts src/b/a.ts"},
		{callform.Code, `src\a.ts`, `rename: code(verb="rename", address="file:src\\a.ts", to="src/b/a.ts")`},
	} {
		_, err := (&call{Engine: &Engine{}}).move(callform.With(context.Background(), tc.form), tools.RefactorRequest{Address: tc.address, To: "src/b/a.ts"})
		var ref *refusal
		if !errors.As(err, &ref) || !strings.HasPrefix(ref.msg, "Nothing was moved: move moves a member to another type; a file moves, its imports fixed, by ") || !strings.HasSuffix(ref.msg, tc.want) {
			t.Errorf("%s: %v, want a refusal ending %q", tc.address, err, tc.want)
		}
	}
}

// A member move names each file whose uses it requalified; past a screenful, it counts them by
// directory and the record names every one.
func TestRequalified(t *testing.T) {
	many := map[string]int{}
	for i := range 120 {
		many[fmt.Sprintf("src/pkg%02d/File%03d.x", i%6, i)] = 1 + i%2
	}
	for _, tc := range []struct {
		name   string
		edited map[string]int
		want   []string
		kept   int // lines the record keeps
	}{
		{"a few: each file", map[string]int{"b/B.x": 2, "a/A.x": 1}, []string{"a/A.x: 1 use requalified", "b/B.x: 2 uses requalified"}, 0},
		{"past a screenful: by directory, every file in the record", many, []string{"src/pkg00/ 20 files, 20 uses", "src/pkg01/ 20 files, 40 uses", "src/pkg02/ 20 files, 20 uses",
			"src/pkg03/ 20 files, 40 uses", "src/pkg04/ 20 files, 20 uses", "src/pkg05/ 20 files, 40 uses"}, 121},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &record{}
			if got := requalified(rec, tc.edited); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if len(rec.parts) != tc.kept {
				t.Errorf("the record keeps %d lines, want %d", len(rec.parts), tc.kept)
			}
		})
	}
}

// The moved text is indented as its new type's members are, but for what is inside a string over
// several lines: those lines, blank ones too, stay as they are, or the string's value would
// change. Where jk cannot read the language's strings, text that may hold one is refused.
func TestMoveLeavesStringsAsTheyAre(t *testing.T) {
	const dest = "class Dest {\n    int other;\n}\n"
	for _, tc := range []struct {
		name, file, block, want, refused string
	}{
		{"a text block", "Util.java", "  static String q() {\n    return \"\"\"\nselect 1\n   \n  from t\n    \"\"\";\n  }\n",
			"    static String q() {\n      return \"\"\"\nselect 1\n   \n  from t\n    \"\"\";\n    }\n", ""},
		{"a template with code in it", "util.ts", "  static q() {\n    return `\nselect ${f(\n    1)}\n  from t`;\n  }\n",
			"    static q() {\n      return `\nselect ${f(\n      1)}\n  from t`;\n    }\n", ""},
		{"one-line strings", "Util.java", "  static String q() {\n\n    return \"a\" +\n      \"b\";\n  }\n",
			"    static String q() {\n\n      return \"a\" +\n        \"b\";\n    }\n", ""},
		{"strings jk does not read", "Util.x", "  static q() {\n    return \"\"\"\nselect\n\"\"\";\n  }\n", "", "may hold a string over several lines"},
		{"a language jk does not read, no such string", "Util.x", "  static q() {\n    return 1;\n  }\n", "    static q() {\n      return 1;\n    }\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{tc.file: "class Util {\n" + tc.block + "}\n", "Dest.x": dest})
			p := &movePlan{src: graph.Node{File: tc.file, Span: graph.SpanOn(1, 7, 11)}, dest: graph.Node{File: "Dest.x", Name: "Dest", Span: graph.SpanOn(1, 7, 11),
				Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 3, Col: 2}}},
				contents: map[string][]byte{}, block: [2]int{2, 1 + strings.Count(tc.block, "\n")}}
			err := p.render(newFiles(root), moveRules["lang"].Moves, nil)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("answered %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, want := string(p.contents["Dest.x"]), "class Dest {\n    int other;\n\n"+tc.want+"}\n"; got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
