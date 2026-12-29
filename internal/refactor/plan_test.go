package refactor

import (
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// A made-up language "lang" with Java's rules where a case needs them.
var langRules = map[string]*protocol.RefactorRules{"lang": {
	Schemes:    []string{"lang"},
	Identifier: `[A-Za-z_][A-Za-z0-9_]*`,
	Reserved:   []string{"class"},
	Companions: []protocol.RefactorCompanion{
		{Of: "field", Kind: "method", Name: "get{Name}"},
		{Of: "field", Kind: "method", Name: "set{Name}"},
		{Of: "field", Kind: "method", Name: "{name}", ParentSubkind: "record"},
	},
	FileNamedAfter: []string{"type"},
	Entry:          []string{"main"},
	Comments:       []string{"/**", "*", "//"},
}}

type tree struct {
	t     *testing.T
	root  string
	frags []*graph.Fragment
}

// file writes p and returns its exact fragment (tier exact, its digest the file's).
func (tr *tree) file(p, body string, tier graph.Tier) *graph.Fragment {
	fn := filepath.Join(tr.root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.WriteFile(fn, []byte(body), 0o644); err != nil {
		tr.t.Fatal(err)
	}
	f := &graph.Fragment{Unit: p, Tier: tier, Extractor: "x", Version: "1",
		Files: []graph.File{{Path: p, Digest: graph.Digest([]byte(body)), Kind: "code"}}}
	tr.frags = append(tr.frags, f)
	return f
}

func (tr *tree) graph() *graph.Graph {
	l := graph.NewLinker("t")
	for _, f := range tr.frags {
		if err := l.Put(f); err != nil {
			tr.t.Fatal(err)
		}
	}
	return l.Graph()
}

// col is the 1-based byte column of the n-th (0-based) occurrence of word on line of body.
func span(body string, line int, word string, n int) graph.Span {
	l := strings.Split(body, "\n")[line-1]
	i := -1
	for range n + 1 {
		j := strings.Index(l[i+1:], word)
		if j < 0 {
			panic("no " + word + " on line")
		}
		i += 1 + j
	}
	return graph.SpanOn(line, i+1, i+1+len(word))
}

const (
	sShape   = "lang . . . p/Shape#"
	sArea    = "lang . . . p/Shape#area()."
	sSq      = "lang . . . p/Sq#"
	sSqArea  = "lang . . . p/Sq#area()."
	sSqCtor  = "lang . . . p/Sq#`<init>`(int)."
	sSqSide  = "lang . . . p/Sq#side."
	sGetSide = "lang . . . p/Sq#getSide()."
	sSetSide = "lang . . . p/Sq#setSide(int)."
	sSqGrow  = "lang . . . p/Sq#grow()."
	sUse     = "lang . . . p/Use#"
	sUseRun  = "lang . . . p/Use#run()."
	sLibObj  = "lang maven lib 1 l/Base#area()."
)

const (
	shapeSrc = "package p\ninterface Shape {\n  int area();\n}\n"
	sqSrc    = "package p\nclass Sq implements Shape {\n  int side;\n  Sq(int side) { this.side = side; }\n  Sq() { this(1); }\n  public int area() { return side * side; }\n  int getSide() { return side; }\n  void setSide(int s) { side = s; }\n  Sq grow() { return new Sq(side * 2); }\n}\n"
	useSrc   = "package p\nclass Use {\n  int run(Shape s) { return s.area() + new Sq(2).area(); }\n}\n"
)

// shapes is a workspace of three exact files: an interface, its implementation (a field with
// accessors, two constructors, one calling the other), and a user.
func shapes(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Shape.x", shapeSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sShape, Kind: graph.KindInterface, Name: "Shape", Span: span(shapeSrc, 2, "Shape", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 4, Col: 2}}},
		{Symbol: sArea, Kind: graph.KindMethod, Name: "area", Parent: sShape, Span: span(shapeSrc, 3, "area", 0)},
	}
	f = tr.file("p/Sq.x", sqSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sSq, Kind: graph.KindType, Subkind: "class", Name: "Sq", Span: span(sqSrc, 2, "Sq", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 10, Col: 2}}},
		{Symbol: sSqSide, Kind: graph.KindField, Name: "side", Parent: sSq, Span: span(sqSrc, 3, "side", 0)},
		{Symbol: sSqCtor, Kind: graph.KindConstructor, Name: "Sq", Parent: sSq, Span: span(sqSrc, 4, "Sq", 0)},
		{Symbol: "lang . . . p/Sq#`<init>`().", Kind: graph.KindConstructor, Name: "Sq", Parent: sSq, Span: span(sqSrc, 5, "Sq", 0)},
		{Symbol: sSqArea, Kind: graph.KindMethod, Name: "area", Parent: sSq, Span: span(sqSrc, 6, "area", 0), Extent: graph.Span{Start: graph.Pos{Line: 6, Col: 3}, End: graph.Pos{Line: 6, Col: 46}}},
		{Symbol: sGetSide, Kind: graph.KindMethod, Name: "getSide", Parent: sSq, Span: span(sqSrc, 7, "getSide", 0)},
		{Symbol: sSetSide, Kind: graph.KindMethod, Name: "setSide", Parent: sSq, Span: span(sqSrc, 8, "setSide", 0)},
		{Symbol: sSqGrow, Kind: graph.KindMethod, Name: "grow", Parent: sSq, Span: span(sqSrc, 9, "grow", 0), Extent: graph.Span{Start: graph.Pos{Line: 9, Col: 3}, End: graph.Pos{Line: 9, Col: 41}}},
	}
	f.Refs = []graph.Ref{
		{From: sSq, To: sShape, Rel: graph.RelImplements, Span: span(sqSrc, 2, "Shape", 0)},
		{From: sSqCtor, To: sSqSide, Rel: graph.RelWrite, Span: span(sqSrc, 4, "side", 1)},
		{From: "lang . . . p/Sq#`<init>`().", To: sSqCtor, Rel: graph.RelCall, Span: span(sqSrc, 5, "this", 0)},
		{From: sSqArea, To: sArea, Rel: graph.RelOverrides, Span: span(sqSrc, 6, "area", 0)},
		{From: sSqArea, To: sSqSide, Rel: graph.RelRead, Span: span(sqSrc, 6, "side", 0)},
		{From: sSqArea, To: sSqSide, Rel: graph.RelRead, Span: span(sqSrc, 6, "side", 1)},
		{From: sGetSide, To: sSqSide, Rel: graph.RelRead, Span: span(sqSrc, 7, "side", 0)},
		{From: sSetSide, To: sSqSide, Rel: graph.RelWrite, Span: span(sqSrc, 8, "side", 0)},
		{From: sSqGrow, To: sSq, Rel: graph.RelTypeRef, Span: span(sqSrc, 9, "Sq", 0)},
		{From: sSqGrow, To: sSqCtor, Rel: graph.RelCall, Span: span(sqSrc, 9, "Sq", 1)},
		{From: sSqGrow, To: sSq, Rel: graph.RelTypeRef, Span: span(sqSrc, 9, "Sq", 1)},
		{From: sSqGrow, To: sSqSide, Rel: graph.RelRead, Span: span(sqSrc, 9, "side", 0)},
	}
	f = tr.file("p/Use.x", useSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: sUse, Kind: graph.KindType, Name: "Use", Span: span(useSrc, 2, "Use", 0)},
		{Symbol: sUseRun, Kind: graph.KindMethod, Name: "run", Parent: sUse, Span: span(useSrc, 3, "run", 0)},
	}
	f.Refs = []graph.Ref{
		{From: sUseRun, To: sShape, Rel: graph.RelTypeRef, Span: span(useSrc, 3, "Shape", 0)},
		{From: sUseRun, To: sArea, Rel: graph.RelCall, Span: span(useSrc, 3, "area", 0)},
		{From: sUseRun, To: sSqCtor, Rel: graph.RelCall, Span: span(useSrc, 3, "Sq", 0)},
		{From: sUseRun, To: sSq, Rel: graph.RelTypeRef, Span: span(useSrc, 3, "Sq", 0)},
		{From: sUseRun, To: sSqArea, Rel: graph.RelCall, Span: span(useSrc, 3, "area", 1)},
	}
	return tr, tr.graph()
}

func noneBuilt(string) bool { return false }

func editLines(p *Plan) []string {
	var out []string
	for path, es := range p.Edits {
		for _, e := range es {
			out = append(out, path+":"+e.Span.String()+" "+e.Old+">"+e.New)
		}
	}
	slices.Sort(out)
	return out
}

// renamesTheDeclarationEveryCallAndTheOverrides; anOverrideAndACallThroughTheInterfaceAreRenamedWithIt.
func TestPlanMethodFamily(t *testing.T) {
	tr, g := shapes(t)
	for _, address := range []string{"Shape.area", "Sq.area"} {
		p, err := planRename(g, tr.root, langRules, nil, address, "surface", noneBuilt, callform.MCP)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		got := editLines(p)
		want := []string{
			"p/Shape.x:3:7-11 area>surface",
			"p/Sq.x:6:14-18 area>surface",
			"p/Use.x:3:31-35 area>surface",
			"p/Use.x:3:50-54 area>surface",
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: edits\n%s\nwant\n%s", address, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// The proof expects the second call on Use's line 3 after the first one grew it by 3.
		if !slices.Contains(p.expected(sSqArea, p.Edits), site{"p/Use.x", graph.Pos{Line: 3, Col: 53}}) {
			t.Errorf("%s: Sq.area's expected sites %v", address, p.expected(sSqArea, p.Edits))
		}
	}
}

// A use in a file with exact facts that the compiler did not bind (a string key, a dynamic call,
// the new name a re-export gives) is a candidate whose text spells the name, never an edit, and
// the proof does not expect it; one that spells another name is neither.
func TestPlanUnboundUsesInAnExactFileAreCandidates(t *testing.T) {
	const keySrc = "package p\nclass Keys {\n  int k(Sq s) { return s[\"area\"] + s.size(); }\n}\n"
	tr, _ := shapes(t)
	f := tr.file("p/Keys.x", keySrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . p/Keys#", Kind: graph.KindType, Name: "Keys", Span: span(keySrc, 2, "Keys", 0)}}
	f.Refs = []graph.Ref{
		{From: "lang . . . p/Keys#", To: sSqArea, Rel: graph.RelCall, Span: span(keySrc, 3, "area", 0), Grade: graph.Inferred},
		{From: "lang . . . p/Keys#", To: sSqArea, Rel: graph.RelCall, Span: span(keySrc, 3, "size", 0), Grade: graph.Inferred},
	}
	p, err := planRename(tr.graph(), tr.root, langRules, nil, "Sq.area", "surface", func(string) bool { return true }, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range editLines(p) {
		if strings.HasPrefix(e, "p/Keys.x") {
			t.Errorf("an unbound use was edited: %s", e)
		}
	}
	if len(p.Candidates) != 1 || p.Candidates[0].Path != "p/Keys.x" || p.Candidates[0].Span != span(keySrc, 3, "area", 0) {
		t.Errorf("candidates %+v, want the string key alone", p.Candidates)
	}
	for _, s := range p.expected(sSqArea, p.Edits) {
		if s.path == "p/Keys.x" {
			t.Errorf("the proof expects an unbound use: %v", p.expected(sSqArea, p.Edits))
		}
	}
}

// theFieldItsAccessorsAndEveryBoundUseAreRenamed; a constructor call spelled this(…) stays.
func TestPlanFieldWithAccessors(t *testing.T) {
	tr, g := shapes(t)
	p, err := planRename(g, tr.root, langRules, nil, "Sq.side", "edge", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range p.Renames {
		names = append(names, r.Name+">"+r.To)
	}
	if want := []string{"side>edge", "getSide>getEdge", "setSide>setEdge"}; !slices.Equal(names, want) {
		t.Errorf("renames %v, want %v", names, want)
	}
	if n := len(p.Edits["p/Sq.x"]); n != 9 {
		t.Errorf("edits in Sq.x: %d, want 9 (the field, its 6 uses, 2 accessors):\n%s", n, strings.Join(editLines(p), "\n"))
	}
	// A record's component accessor goes only with a record's field.
	for _, r := range p.Renames {
		if r.Name == "side" && r.Why == "accessor" {
			t.Errorf("a class's field took a same-named method as its record accessor")
		}
	}
}

// aClassItsFileAndEveryUseJavacResolvedAreRenamed.
func TestPlanTypeWithConstructorsAndFile(t *testing.T) {
	tr, g := shapes(t)
	p, err := planRename(g, tr.root, langRules, nil, "Sq", "Box", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Move{{From: "p/Sq.x", To: "p/Box.x"}}; !slices.Equal(p.Moves, want) {
		t.Errorf("moves %v", p.Moves)
	}
	sq := strings.Join(editLines(p), "\n")
	for _, want := range []string{"p/Sq.x:2:7-9 Sq>Box", "p/Sq.x:4:3-5 Sq>Box", "p/Sq.x:5:3-5 Sq>Box", "p/Sq.x:9:3-5 Sq>Box", "p/Sq.x:9:26-28 Sq>Box", "p/Use.x:3:44-46 Sq>Box"} {
		if !strings.Contains(sq, want) {
			t.Errorf("no edit %s in\n%s", want, sq)
		}
	}
	if strings.Contains(sq, ":5:10-14") {
		t.Errorf("this(1) was edited:\n%s", sq)
	}
	// Constructors' new ids carry the type's new name, and this(1) is expected where it stands.
	for _, r := range p.Renames {
		if r.Kind == graph.KindConstructor && !strings.Contains(r.New, "p/Box#`<init>`") {
			t.Errorf("constructor %s became %s", r.Old, r.New)
		}
	}
	if !slices.Contains(p.expected(sSqCtor, p.Edits), site{"p/Box.x", graph.Pos{Line: 5, Col: 11}}) {
		t.Errorf("Sq(int)'s expected sites %v", p.expected(sSqCtor, p.Edits))
	}
}

// A package is not renamed; the answer gives the call that moves its files, the one that works.
func TestAPackageIsNotRenamed(t *testing.T) {
	tr, g := named(t, in("lib/a.x", "lang gomod ex.com/shop . `ex.com/shop/lib`/", graph.KindModule, "lib", ""))
	for _, address := range []string{"lib", "ex.com/shop/lib"} {
		_, err := planRename(g, tr.root, langRules, nil, address, "ex.com/shop/depot", noneBuilt, callform.CLI)
		if err == nil || !strings.Contains(err.Error(), "move its files one by one: ") || !strings.Contains(err.Error(), "file:lib/a.x") {
			t.Errorf("rename %s: %v", address, err)
		}
	}
}

func TestPlanRefusals(t *testing.T) {
	tr, g := shapes(t)
	for _, c := range []struct{ address, to, want string }{
		{"Sq.grow", "area", "already declares area"},
		{"Sq.grow", "class", "reserved word"},
		{"Sq.grow", "9x", "not a name"},
		{"Sq.grow", "grow", "already named grow"},
		{"Sq.grow", "q.Other.grow", "rename keeps a member in its type; to move it to another type: call(tool=\"move\", args={\"address\": \"Sq.grow\", \"to\": \"q.Other\"})."},
		{"Sq", "q.Box", "another package is not in jkd yet"},
		{"Nope.none", "x", "no declaration"},
		{"Sq.Sq(int)", "Other", "constructor is named after its type"},
		// A related type's method of the same signature: Sq implements Shape.
		{"Sq.grow", "area", "Sq already declares"},
	} {
		_, err := planRename(g, tr.root, langRules, nil, c.address, c.to, noneBuilt, callform.MCP)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing was edited") {
			t.Errorf("%s → %s: %v, want %q", c.address, c.to, err, c.want)
		}
	}
}

// refusesANameARelatedTypeAlreadyHasAndAnOverrideOfALibraryMethod.
func TestPlanRefusesALibraryOverride(t *testing.T) {
	tr, g0 := shapes(t)
	_ = g0
	for _, f := range tr.frags {
		if f.Unit == "p/Sq.x" {
			f.Refs = append(f.Refs, graph.Ref{From: sSqGrow, To: sLibObj, Rel: graph.RelOverrides, Span: span(sqSrc, 9, "grow", 0)})
		}
	}
	g := tr.graph()
	_, err := planRename(g, tr.root, langRules, nil, "Sq.grow", "enlarge", noneBuilt, callform.MCP)
	if err == nil || !strings.Contains(err.Error(), "outside the workspace") {
		t.Errorf("err %v", err)
	}
}

// refusesWhileASourceIsNewerThanItsClasses: a file of a built member without exact facts.
func TestPlanRefusesAFileWithoutExactFacts(t *testing.T) {
	tr, _ := shapes(t)
	const testSrc = "package p\nclass UseTest {\n  void t() { new Sq(1).area(); }\n}\n"
	f := tr.file("p/UseTest.x", testSrc, graph.Syntactic)
	f.Decls = []graph.Decl{{Symbol: "lang . . . p/UseTest#t().", Kind: graph.KindMethod, Name: "t", Span: span(testSrc, 3, "t", 0)}}
	f.Mentions = []graph.Mention{{From: "lang . . . p/UseTest#t().", Kind: graph.MentionMember, Text: "p.Sq#area", Span: span(testSrc, 3, "area", 0)}}
	g := tr.graph()
	_, err := planRename(g, tr.root, langRules, nil, "Sq.area", "surface", func(p string) bool { return true }, callform.MCP)
	if err == nil || !strings.Contains(err.Error(), "p/UseTest.x") || !strings.Contains(err.Error(), "no exact facts") {
		t.Fatalf("a member's file without exact facts: %v", err)
	}
	// Outside any built member the same use is a candidate, listed and not edited.
	p, err := planRename(g, tr.root, langRules, nil, "Sq.area", "surface", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Candidates) != 1 || p.Candidates[0].ID != "c1" || p.Candidates[0].Path != "p/UseTest.x" || len(p.Edits["p/UseTest.x"]) != 0 {
		t.Errorf("candidates %+v, edits %v", p.Candidates, editLines(p))
	}
}

// aNameAUserAlreadyImportsForAnotherTypeIsRefused.
func TestPlanRefusesANameAnEditedFileImports(t *testing.T) {
	tr, _ := shapes(t)
	for _, f := range tr.frags {
		if f.Unit == "p/Use.x" {
			f.Refs = append(f.Refs, graph.Ref{To: "lang maven lib 1 l/Box#", Rel: graph.RelImport, Span: graph.SpanOn(1, 1, 2)})
		}
	}
	lib := tr.file("l/Box.x", "package l\nclass Box {}\n", graph.Exact)
	lib.Decls = []graph.Decl{{Symbol: "lang maven lib 1 l/Box#", Kind: graph.KindType, Name: "Box", Span: graph.SpanOn(2, 7, 10)}}
	g := tr.graph()
	_, err := planRename(g, tr.root, langRules, nil, "Sq", "Box", noneBuilt, callform.MCP)
	if err == nil || !strings.Contains(err.Error(), "imports another Box") {
		t.Errorf("err %v", err)
	}
}

func TestShiftAndSplice(t *testing.T) {
	const src = "a = area() + area();\nz\n"
	es := []Edit{
		{Span: span(src, 1, "area", 0), Old: "area", New: "surface"},
		{Span: span(src, 1, "area", 1), Old: "area", New: "surface"},
	}
	if got := shift(es, es[1].Span.Start); got.Col != es[1].Span.Start.Col+3 {
		t.Errorf("the second site moved to %d, want 19 (one edit before it)", got.Col)
	}
	if got := shift(es, graph.Pos{Line: 2, Col: 14}); got.Col != 14 {
		t.Errorf("another line moved: %d", got.Col)
	}
	b, err := spliced([]byte(src), es)
	if err != nil || string(b) != "a = surface() + surface();\nz\n" {
		t.Errorf("spliced %q, %v", b, err)
	}
	if _, err := spliced([]byte("a = aria() + area();\n"), es); err == nil {
		t.Error("a span that no longer reads its old text was spliced")
	}
}

func TestChooseAlso(t *testing.T) {
	cs := []Candidate{{ID: "c1", Grade: graph.Inferred}, {ID: "c2", Grade: graph.Ambiguous}, {ID: "c3", Grade: graph.Inferred}, {ID: "c4", Grade: graph.Inferred, Where: inComment}}
	for _, c := range []struct {
		also string
		want []string
	}{
		{"c1,c3", []string{"c1", "c3"}},
		{"c1-c2", []string{"c1", "c2"}},
		{"c2-3", []string{"c2", "c3"}},
		{"inferred", []string{"c1", "c3"}},
		{"comments", []string{"c4"}},
		{"all", []string{"c1", "c2", "c3", "c4"}},
	} {
		got, err := chooseAlso(cs, c.also)
		var ids []string
		for _, x := range got {
			ids = append(ids, x.ID)
		}
		if err != nil || !slices.Equal(ids, c.want) {
			t.Errorf("also=%s: %v %v", c.also, ids, err)
		}
	}
	for _, bad := range []string{"c9", "c3-c1", "x"} {
		if _, err := chooseAlso(cs, bad); err == nil {
			t.Errorf("also=%s was taken", bad)
		}
	}
}

func TestMemberDir(t *testing.T) {
	ms := []graphsvc.Member{{Dir: "."}, {Dir: "a"}, {Dir: "a/b"}}
	for p, want := range map[string]string{"x.go": ".", "a/x.go": "a", "a/b/c/x.go": "a/b", "ab/x.go": "."} {
		if got := memberDir(ms, p); got != want {
			t.Errorf("memberDir(%s) = %q, want %q", p, got, want)
		}
	}
	if got := memberDir([]graphsvc.Member{{Dir: "a"}}, "b/x"); got != "" {
		t.Errorf("outside every member: %q", got)
	}
}

// SafeDeleteTest: refuses with the uses, an override and an entry name; cuts an unused method with
// its comment lines.
func TestPlanDelete(t *testing.T) {
	tr, g := shapes(t)
	for _, c := range []struct{ address, want string }{
		{"Sq.side", "p/Sq.x:4"},
		{"Sq.area", "overrides"},
		{"Shape.area", "Sq.area() overrides it"},
		{"Nope", "no declaration"},
	} {
		_, err := planDelete(g, tr.root, langRules, nil, c.address, "", noneBuilt)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("delete %s: %v, want %q", c.address, err, c.want)
		}
	}
	d, err := planDelete(g, tr.root, langRules, nil, "Sq.grow", "", noneBuilt)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.cuts["p/Sq.x"]; len(got) != 1 || got[0] != [2]int{9, 9} {
		t.Errorf("cuts %v", d.cuts)
	}
	// A declaration whose uses the facts may miss is never deleted for having none.
	for _, f := range tr.frags {
		for i := range f.Decls {
			f.Decls[i].Partial = f.Decls[i].Name == "grow"
		}
	}
	if _, err := planDelete(tr.graph(), tr.root, langRules, nil, "Sq.grow", "", noneBuilt); err == nil || !strings.Contains(err.Error(), "its compiler left no trace of") {
		t.Errorf("delete of a declaration whose uses may be missing: %v", err)
	}
}

// A method a type gains by embedding another is no use of it, at the type's own name or as a
// signature's edit by hand, and the imports only a deleted declaration used go with it.
func TestPlanDeleteGo(t *testing.T) {
	const src = "package lib\n\nimport (\n\t\"fmt\"\n\tstr \"strings\"\n)\n\ntype Base struct{}\n\nfunc (Base) Say() { fmt.Println(str.ToUpper(\"x\")) }\n\ntype Emb struct{ Base }\n\nfunc Low() string { return str.ToLower(\"X\") }\n"
	const pkg = "go . . . `m/lib`/"
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("lib/lib.go", src, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: pkg + "Base#", Kind: graph.KindType, Name: "Base", Span: span(src, 8, "Base", 0)},
		{Symbol: pkg + "Base#Say().", Kind: graph.KindMethod, Name: "Say", Parent: pkg + "Base#", Span: span(src, 10, "Say", 0),
			Extent: graph.Span{Start: graph.Pos{Line: 10, Col: 1}, End: graph.Pos{Line: 10, Col: 54}}},
		{Symbol: pkg + "Emb#", Kind: graph.KindType, Name: "Emb", Span: span(src, 12, "Emb", 0)},
	}
	f.Refs = []graph.Ref{{From: pkg + "Emb#", To: pkg + "Base#Say().", Rel: "promotes", Span: span(src, 12, "Emb", 0)}}
	d, err := planDelete(tr.graph(), tr.root, langRules, nil, "Base.Say", "", noneBuilt)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(strings.Replace(src, "\t\"fmt\"\n", "", 1), "func (Base) Say() { fmt.Println(str.ToUpper(\"x\")) }\n\n", "", 1)
	if got := string(d.changes[0].text); got != want || !slices.Equal(d.imports["lib/lib.go"], []string{"fmt"}) {
		t.Errorf("imports dropped %q:\n%s", d.imports, got)
	}
	p, err := planSignature(tr.graph(), tr.root, "Base.Say", []string{"n int <- 1"}, noneBuilt, nil, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.notDone) > 0 {
		t.Errorf("edits by hand: %+v", p.notDone)
	}
}

// A file of a built member that no build compiles (a guard source, a template) is matched by
// name; one that had facts and lost them refuses the rename.
func TestBuiltMembersLeavesOutFilesNoBuildCompiles(t *testing.T) {
	_, g := shapes(t)
	v := graphsvc.View{Graph: g, Members: []graphsvc.Member{{Dir: "p"}, {Dir: "q"}},
		Uncompiled: map[string][]string{"p": {"p/src/guard/Rules.x"}}}
	built := builtMembers(v)
	for p, want := range map[string]bool{"p/UseTest.x": true, "p/src/guard/Rules.x": false, "q/Other.x": false} {
		if got := built(p); got != want {
			t.Errorf("built(%s) = %v, want %v", p, got, want)
		}
	}
	// The graph service lists a file outside every source root of its member (jk's own
	// server/guard/src/guard/java) as no build compiles it, not as uncompiled: a wide rename on
	// jk's tree refused over such a file that only spells the name.
	v = graphsvc.View{Graph: g.WithNoBuild(map[string]bool{"p/src/guard/Rules.x": true}), Members: v.Members}
	if built := builtMembers(v); built("p/src/guard/Rules.x") || !built("p/UseTest.x") {
		t.Errorf("a file no build compiles: built %v; a built member's file: built %v", built("p/src/guard/Rules.x"), built("p/UseTest.x"))
	}
}

// The proof refuses an edited file the compiler reads whole before the edit and not after it; a
// file that was not read whole before, or that was not edited, does not count. A file the graph's
// parse of was cut short by its limit (stopped) is read again whole: it passes when it parses, is
// refused for its syntax error when it does not, and where it cannot be read again the reason
// says the parse stopped, never that the compiler reports problems.
func TestCheckedClean(t *testing.T) {
	files := []string{"a.x", "b.x", "c.ts", "d.ts", "was.x", "moved.x"}
	graphOf := func(partial ...string) *graph.Graph {
		tr := &tree{t: t, root: t.TempDir()}
		for _, p := range files {
			f := tr.file(p, "x\n", graph.Exact)
			f.Files[0].Partial = slices.Contains(partial, p)
		}
		return tr.graph()
	}
	src := map[string]string{"c.ts": "export function f(a: number) { return a }\n", "d.ts": "export function f(a: number { return a }\n"}
	read := func(p string) ([]byte, error) {
		if s, ok := src[p]; ok {
			return []byte(s), nil
		}
		return nil, fmt.Errorf("no file %s", p)
	}
	for _, c := range []struct {
		name                   string
		before, after, stopped []string
		touched                []string
		ok                     bool
		why                    string
	}{
		{"clean before and after", nil, nil, nil, []string{"a.x"}, true, ""},
		{"an edited file now has problems", nil, []string{"a.x"}, nil, []string{"a.x"}, false, "the compiler reports problems in a.x"},
		{"it had them before", []string{"a.x"}, []string{"a.x"}, nil, []string{"a.x"}, true, ""},
		{"a file not edited, whose use broke", nil, []string{"b.x"}, nil, []string{"a.x"}, false, "the compiler reports problems in b.x"},
		{"a file not edited, stopped", nil, []string{"b.x"}, []string{"b.x"}, []string{"a.x"}, true, ""},
		{"a moved file, whole before and not now", nil, []string{"moved.x"}, nil, []string{"moved.x"}, false, "the compiler reports problems in moved.x"},
		{"a moved file, not whole before either", []string{"was.x"}, []string{"moved.x"}, nil, []string{"moved.x"}, true, ""},
		{"stopped, and it parses whole", nil, []string{"c.ts"}, []string{"c.ts"}, []string{"c.ts"}, true, ""},
		{"stopped, and a syntax error", nil, []string{"d.ts"}, []string{"d.ts"}, []string{"d.ts"}, false, "the parser reports a syntax error in d.ts"},
		{"stopped, in a language not read again", nil, []string{"a.x"}, []string{"a.x"}, []string{"a.x"}, false, "the graph's parse of a.x stopped at its limit"},
	} {
		ok, why := checkedClean(graphOf(c.before...), graphOf(c.after...), c.touched, []Move{{From: "was.x", To: "moved.x"}}, c.stopped, read)
		if ok != c.ok || !strings.Contains(why, c.why) {
			t.Errorf("%s: %v %q", c.name, ok, why)
		}
	}
}

// Every declaration of one symbol is renamed: an overloaded function's signatures and its body
// (three declarations of one id), a call in its own body and a caller's; the proof over the graph
// after the edit finds every one of them under the new id.
func TestPlanOverloadsAndSelfUses(t *testing.T) {
	const (
		pickSrc = "package p\nfunc pick(s string) string\nfunc pick(n int) int\nfunc pick(x any) any { return pick(1) }\nfunc use() int { return pick(2) }\n"
		sPick   = "lang . . . p/pick()."
		sUse    = "lang . . . p/use()."
	)
	frag := func(tr *tree, body, name string) {
		f := tr.file("p/pick.x", body, graph.Exact)
		sym := "lang . . . p/" + name + "()."
		for line := 2; line <= 4; line++ {
			f.Decls = append(f.Decls, graph.Decl{Symbol: sym, Kind: graph.KindFunction, Name: name, Span: span(body, line, name, 0)})
		}
		f.Decls = append(f.Decls, graph.Decl{Symbol: sUse, Kind: graph.KindFunction, Name: "use", Span: span(body, 5, "use", 0)})
		f.Refs = []graph.Ref{
			{From: sym, To: sym, Rel: graph.RelCall, Span: span(body, 4, name, 1)},
			{From: sUse, To: sym, Rel: graph.RelCall, Span: span(body, 5, name, 0)},
		}
	}
	tr := &tree{t: t, root: t.TempDir()}
	frag(tr, pickSrc, "pick")
	p, err := planRename(tr.graph(), tr.root, langRules, nil, "pick", "choose", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"p/pick.x:2:6-10 pick>choose",
		"p/pick.x:3:6-10 pick>choose",
		"p/pick.x:4:31-35 pick>choose",
		"p/pick.x:4:6-10 pick>choose",
		"p/pick.x:5:25-29 pick>choose",
	}
	if got := editLines(p); !slices.Equal(got, want) {
		t.Fatalf("edits\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	after := &tree{t: t, root: t.TempDir()}
	frag(after, strings.ReplaceAll(pickSrc, "pick", "choose"), "choose")
	if ok, why := p.prove(after.graph(), p.Edits, nil); !ok {
		t.Errorf("the proof after the edit: %s", why)
	}
}

// The proof expects each site where the edits written leave it: moved by every edit before it on
// its line, a candidate taken with the plan's edits included, and under a moved file's new path.
func TestPlanExpectedAfterTheEditsWritten(t *testing.T) {
	p := &Plan{expect: map[string][]site{"x": {{"a.x", graph.Pos{Line: 1, Col: 20}}, {"b.x", graph.Pos{Line: 2, Col: 3}}}},
		Moves: []Move{{From: "b.x", To: "c.x"}}}
	planned := map[string][]Edit{"a.x": {{Path: "a.x", Span: graph.SpanOn(1, 1, 5), Old: "area", New: "surface"}}}
	key := Candidate{Path: "a.x", Span: graph.SpanOn(1, 10, 14), Old: "area", New: "surface"}
	later := Candidate{Path: "a.x", Span: graph.SpanOn(1, 30, 34), Old: "area", New: "surface"}
	for _, c := range []struct {
		name  string
		taken []Candidate
		want  []site
	}{
		{"the plan's edits", nil, []site{{"a.x", graph.Pos{Line: 1, Col: 23}}, {"c.x", graph.Pos{Line: 2, Col: 3}}}},
		{"with a key taken before the site", []Candidate{key}, []site{{"a.x", graph.Pos{Line: 1, Col: 26}}, {"c.x", graph.Pos{Line: 2, Col: 3}}}},
		{"with a key taken after it", []Candidate{later}, []site{{"a.x", graph.Pos{Line: 1, Col: 23}}, {"c.x", graph.Pos{Line: 2, Col: 3}}}},
	} {
		if got := p.expected("x", withTaken(planned, c.taken)); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if len(planned["a.x"]) != 1 {
		t.Errorf("taking candidates changed the plan's edits: %v", planned)
	}
}
