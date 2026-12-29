package refactor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// A workspace of one exact file in a grammar with puns: a type's two properties, a const read
// through a shorthand property of a literal of the type, a const a shorthand pattern declares,
// and a function whose local a shorthand pattern declares from the type's property.
const punSrc = `export interface Opts { origin: string; region: string }
export const origin = "o";
export const defaults: Opts = { origin, region: "r" };
export const { region } = defaults;
export function where(o: Opts) { const { origin } = o; return origin + region; }
`

const (
	pOpts    = "lang . . . p/Opts#"
	pOrigin  = "lang . . . p/Opts#origin."
	pRegion  = "lang . . . p/Opts#region."
	pConst   = "lang . . . p/origin."
	pDefs    = "lang . . . p/defaults."
	pZone    = "lang . . . p/region."
	pWhere   = "lang . . . p/where()."
	pLocal   = "local 1"
	punsPath = "src/a.ts"
)

func punTree(t *testing.T) *tree {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file(punsPath, punSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: pOpts, Kind: graph.KindInterface, Name: "Opts", Span: span(punSrc, 1, "Opts", 0)},
		{Symbol: pOrigin, Kind: graph.KindProperty, Name: "origin", Parent: pOpts, Span: span(punSrc, 1, "origin", 0)},
		{Symbol: pRegion, Kind: graph.KindProperty, Name: "region", Parent: pOpts, Span: span(punSrc, 1, "region", 0)},
		{Symbol: pConst, Kind: graph.KindConstant, Name: "origin", Span: span(punSrc, 2, "origin", 0)},
		{Symbol: pDefs, Kind: graph.KindConstant, Name: "defaults", Span: span(punSrc, 3, "defaults", 0)},
		{Symbol: pZone, Kind: graph.KindConstant, Name: "region", Span: span(punSrc, 4, "region", 0)},
		{Symbol: pWhere, Kind: graph.KindFunction, Name: "where", Span: span(punSrc, 5, "where", 0)},
		{Symbol: pLocal, Kind: graph.KindVariable, Name: "origin", Parent: pWhere, Span: span(punSrc, 5, "origin", 0)},
	}
	f.Refs = []graph.Ref{
		{From: pDefs, To: pOpts, Rel: graph.RelReference, Span: span(punSrc, 3, "Opts", 0)},
		// { origin, region: "r" }: the property origin set and the const read at one name.
		{From: pDefs, To: pOrigin, Rel: graph.RelWrite, Span: span(punSrc, 3, "origin", 0)},
		{From: pDefs, To: pConst, Rel: graph.RelRead, Span: span(punSrc, 3, "origin", 0)},
		{From: pDefs, To: pRegion, Rel: graph.RelWrite, Span: span(punSrc, 3, "region", 0)},
		// const { region } = defaults: the property read, the const declared.
		{From: pZone, To: pRegion, Rel: graph.RelRead, Span: span(punSrc, 4, "region", 0)},
		{From: pZone, To: pDefs, Rel: graph.RelRead, Span: span(punSrc, 4, "defaults", 0)},
		// const { origin } = o: the property read, the local declared; the local and the const
		// region read after.
		{From: pWhere, To: pOpts, Rel: graph.RelReference, Span: span(punSrc, 5, "Opts", 0)},
		{From: pWhere, To: pOrigin, Rel: graph.RelRead, Span: span(punSrc, 5, "origin", 0)},
		{From: pWhere, To: pLocal, Rel: graph.RelRead, Span: span(punSrc, 5, "origin", 1)},
		{From: pWhere, To: pZone, Rel: graph.RelRead, Span: span(punSrc, 5, "region", 0)},
	}
	return tr
}

// renamedText is file p's text with the plan's edits written.
func renamedText(t *testing.T, p *Plan, path, src string) string {
	t.Helper()
	b, err := spliced([]byte(src), p.Edits[path])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRenameWritesAPunApart renames at each pun the value or the property, in an object literal
// and in a destructuring pattern: the other name keeps its own, and the proof expects the new
// name where it now begins.
func TestRenameWritesAPunApart(t *testing.T) {
	for _, tc := range []struct {
		name, address, to string
		old               string // the renamed symbol, whose expected sites are checked
		want              string // the file after
		expect            []graph.Pos
	}{
		{"the value at a literal's shorthand property", "p.origin", "source", pConst,
			strings.NewReplacer(
				`export const origin = "o";`, `export const source = "o";`,
				`{ origin, region: "r" }`, `{ origin: source, region: "r" }`).Replace(punSrc),
			[]graph.Pos{{Line: 2, Col: 14}, {Line: 3, Col: 41}}},
		{"the value a destructuring shorthand declares", "p.region", "zone", pZone,
			strings.NewReplacer(
				`export const { region } = defaults;`, `export const { region: zone } = defaults;`,
				`origin + region;`, `origin + zone;`).Replace(punSrc),
			[]graph.Pos{{Line: 4, Col: 24}, {Line: 5, Col: 72}}},
		{"the property at a literal's shorthand and a destructuring shorthand", "Opts.origin", "start", pOrigin,
			strings.NewReplacer(
				`{ origin: string;`, `{ start: string;`,
				`{ origin, region: "r" }`, `{ start: origin, region: "r" }`,
				`const { origin } = o;`, `const { start: origin } = o;`).Replace(punSrc),
			[]graph.Pos{{Line: 1, Col: 25}, {Line: 3, Col: 33}, {Line: 5, Col: 42}}},
		{"the property at a destructuring shorthand", "Opts.region", "area", pRegion,
			strings.NewReplacer(
				`region: string }`, `area: string }`,
				`region: "r" }`, `area: "r" }`,
				`export const { region } = defaults;`, `export const { area: region } = defaults;`).Replace(punSrc),
			[]graph.Pos{{Line: 1, Col: 41}, {Line: 3, Col: 41}, {Line: 4, Col: 16}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := punTree(t)
			p, err := planRename(tr.graph(), tr.root, langRules, nil, tc.address, tc.to, noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := renamedText(t, p, punsPath, punSrc); got != tc.want {
				t.Errorf("after the rename:\n%s\nwant\n%s", got, tc.want)
			}
			var got []graph.Pos
			for _, s := range p.expected(tc.old, p.Edits) {
				got = append(got, s.pos)
			}
			slices.SortFunc(got, func(a, b graph.Pos) int {
				if a.Less(b) {
					return -1
				}
				return 1
			})
			if !slices.Equal(got, tc.expect) {
				t.Errorf("the proof expects the new name at %v, want %v", got, tc.expect)
			}
			if len(p.Candidates) != 0 || len(p.Left) != 0 {
				t.Errorf("candidates %v, left %v: want none", p.Candidates, p.Left)
			}
		})
	}
}

// TestRenameTakesAPunByNameApart lists a use matched by name only at a pun written apart, and
// expects the name the trial takes where it begins.
func TestRenameTakesAPunByNameApart(t *testing.T) {
	const useSrc = "import { origin } from \"./a\";\nexport const o = { origin };\n"
	tr := punTree(t)
	f := tr.file("src/u.ts", useSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . p/u/o.", Kind: graph.KindConstant, Name: "o", Span: span(useSrc, 2, "o", 0)}}
	f.Refs = []graph.Ref{
		{From: "lang . . . p/u/o.", To: pConst, Rel: graph.RelImport, Span: span(useSrc, 1, "origin", 0)},
		{From: "lang . . . p/u/o.", To: pConst, Rel: graph.RelRead, Span: span(useSrc, 2, "origin", 0), Grade: graph.Inferred},
	}
	p, err := planRename(tr.graph(), tr.root, langRules, nil, "p.origin", "source", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Candidates) != 1 || p.Candidates[0].Old != "origin" || p.Candidates[0].New != "origin: source" || p.Candidates[0].at != 8 {
		t.Fatalf("candidates %+v, want { origin } written apart", p.Candidates)
	}
	if got := string(must(spliced([]byte(useSrc), withTaken(p.Edits, p.Candidates)["src/u.ts"]))); got != "import { source } from \"./a\";\nexport const o = { origin: source };\n" {
		t.Errorf("with the candidate taken:\n%s", got)
	}
}

// TestRenameAtAMocksShorthand: a mock's factory that gives an export by a shorthand sets the export
// from another file, so the property takes the new name and the local it reads keeps its own; one
// that gives the import itself renames both.
func TestRenameAtAMocksShorthand(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"a local of its name", "const origin = 1;\nmock(\"./a\", () => ({ origin }));\n", "const origin = 1;\nmock(\"./a\", () => ({ source: origin }));\n"},
		{"the import", "import { origin } from \"./a\";\nmock(\"./a\", () => ({ origin }));\n", "import { source } from \"./a\";\nmock(\"./a\", () => ({ source }));\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := punTree(t)
			f := tr.file("src/u.ts", tc.src, graph.Exact)
			f.Decls = []graph.Decl{{Symbol: "lang . . . p/u/o.", Kind: graph.KindConstant, Name: "mock", Span: span(tc.src, 2, "mock", 0)}}
			at := span(tc.src, 2, "origin", 0)
			f.Refs = []graph.Ref{{From: "lang . . . p/u/o.", To: pConst, Rel: graph.RelWrite, Span: at}}
			if strings.HasPrefix(tc.src, "import") {
				f.Refs = append(f.Refs, graph.Ref{From: "lang . . . p/u/o.", To: pConst, Rel: graph.RelImport, Span: span(tc.src, 1, "origin", 0)},
					graph.Ref{From: "lang . . . p/u/o.", To: pConst, Rel: graph.RelRead, Span: at})
			}
			p, err := planRename(tr.graph(), tr.root, langRules, nil, "p.origin", "source", noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := renamedText(t, p, "src/u.ts", tc.src); got != tc.want {
				t.Errorf("after the rename:\n%s\nwant\n%s", got, tc.want)
			}
			if !slices.ContainsFunc(p.expected(pConst, p.Edits), func(s site) bool { return s.path == "src/u.ts" && s.pos == at.Start }) {
				t.Errorf("the proof does not expect the new name at %v: %+v", at.Start, p.expected(pConst, p.Edits))
			}
		})
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// TestRenameLeavesAPunItCannotPlace: where a syntax error surrounds the name, whether it is a
// pun is unknown: a use matched by name only is left and named, never rewritten; a planned edit
// there refuses the rename.
func TestRenameLeavesAPunItCannotPlace(t *testing.T) {
	const brokenSrc = "export const o = { origin @@ };\n"
	for _, tc := range []struct {
		name  string
		grade graph.Grade
	}{
		{"matched by name only: left and named", graph.Inferred},
		{"bound: the rename refused", graph.Bound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := punTree(t)
			f := tr.file("src/b.ts", brokenSrc, graph.Exact)
			f.Decls = []graph.Decl{{Symbol: "lang . . . p/b/o.", Kind: graph.KindConstant, Name: "o", Span: span(brokenSrc, 1, "o", 0)}}
			f.Refs = []graph.Ref{{From: "lang . . . p/b/o.", To: pConst, Rel: graph.RelRead, Span: span(brokenSrc, 1, "origin", 0), Grade: tc.grade}}
			p, err := planRename(tr.graph(), tr.root, langRules, nil, "p.origin", "source", noneBuilt, callform.MCP)
			if tc.grade == graph.Bound {
				if err == nil || !strings.Contains(err.Error(), "Nothing was edited: jk cannot tell whether origin at src/b.ts:1 is a shorthand, one name for a property and its value (the parser finds a syntax error around it)") {
					t.Fatalf("want the refusal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Edits["src/b.ts"]) != 0 || len(p.Candidates) != 0 {
				t.Errorf("the site was taken: edits %v, candidates %v", p.Edits["src/b.ts"], p.Candidates)
			}
			left := strings.Join(p.summaryLines(nil), "\n")
			if !strings.Contains(left, "Left as they are: origin in src/b.ts:1 (not taken: whether it is a shorthand for a property and its value is unknown, the parser finds a syntax error around it).") {
				t.Errorf("the answer does not name the site left:\n%s", left)
			}
		})
	}
}

// TestRenameAnchorAtAPun: an environment variable read through a destructuring shorthand
// (const { PORT } = process.env) is the property's name: renamed apart, the local keeps its own.
func TestRenameAnchorAtAPun(t *testing.T) {
	const src = "const { PORT } = process.env;\nexport const port = Number(PORT);\n"
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "env.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	l := graph.NewLinker("t")
	l.Put(&graph.Fragment{Unit: "src/env.ts", Tier: graph.Syntactic, Extractor: "x", Version: "1",
		Files:   []graph.File{{Path: "src/env.ts", Digest: graph.Digest([]byte(src)), Kind: "code"}},
		Anchors: []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "PORT", Rel: graph.RelUses, Grade: graph.Declared, Span: span(src, 1, "PORT", 0)}}})
	p, err := planAnchorRename(l.Graph(), root, nil, "env:PORT", "env:PORT", "HTTP_PORT", callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	got, err := spliced([]byte(src), p.Edits["src/env.ts"])
	if err != nil {
		t.Fatal(err)
	}
	if want := "const { HTTP_PORT: PORT } = process.env;\nexport const port = Number(PORT);\n"; string(got) != want {
		t.Errorf("after the rename:\n%s\nwant\n%s", got, want)
	}
}

// TestPunHazard: a move cannot qualify a use at a pun, nor one the parse cannot place.
func TestPunHazard(t *testing.T) {
	root := t.TempDir()
	const src = "const o = { origin, x: origin };\nconst b = { origin @@ };\n"
	if err := os.WriteFile(filepath.Join(root, "a.ts"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	fs := newFiles(root)
	for _, tc := range []struct {
		span graph.Span
		want string
	}{
		{span(src, 1, "origin", 0), "a use as a shorthand, one name for a property and its value (a.ts:1)"},
		{span(src, 1, "origin", 1), ""},
		{span(src, 2, "origin", 0), "a use where jk cannot tell whether the name is a shorthand for a property and its value (a.ts:2: the parser finds a syntax error around it)"},
	} {
		if got := punHazard(fs, graph.Edge{File: "a.ts", Span: tc.span}); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.span, got, tc.want)
		}
	}
}

// TestRenameALiteralsOwnShorthandProperty: the property an object literal declares at its
// shorthand is the property side, in a checked file and in one nothing checks: renamed, it is
// written { start: origin }, never { origin: start }.
func TestRenameALiteralsOwnShorthandProperty(t *testing.T) {
	for _, path := range []string{"src/lit.ts", "src/lit.js"} {
		t.Run(path, func(t *testing.T) {
			const src = "export const origin = \"o\";\nexport const lit = { origin };\nexport const got = lit.origin;\n"
			const (
				cOrigin = "lang . . . p/origin."
				cLit    = "lang . . . p/lit."
				cProp   = "lang . . . p/lit.origin."
				cGot    = "lang . . . p/got."
			)
			tr := &tree{t: t, root: t.TempDir()}
			f := tr.file(path, src, graph.Exact)
			f.Decls = []graph.Decl{
				{Symbol: cOrigin, Kind: graph.KindConstant, Name: "origin", Span: span(src, 1, "origin", 0)},
				{Symbol: cLit, Kind: graph.KindConstant, Name: "lit", Span: span(src, 2, "lit", 0)},
				{Symbol: cProp, Kind: graph.KindProperty, Name: "origin", Parent: cLit, Span: span(src, 2, "origin", 0)},
				{Symbol: cGot, Kind: graph.KindConstant, Name: "got", Span: span(src, 3, "got", 0)},
			}
			f.Refs = []graph.Ref{
				{From: cLit, To: cOrigin, Rel: graph.RelRead, Span: span(src, 2, "origin", 0)},
				{From: cGot, To: cProp, Rel: graph.RelRead, Span: span(src, 3, "origin", 0)},
			}
			p, err := planRename(tr.graph(), tr.root, langRules, nil, "lit.origin", "start", noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			want := "export const origin = \"o\";\nexport const lit = { start: origin };\nexport const got = lit.start;\n"
			if got := renamedText(t, p, path, src); got != want {
				t.Errorf("after the rename:\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// A use may spell the name in lower case with hyphens where the rules know that form: it takes the new
// name so, and one that gives the value of the same name (:sub-title) is written apart where the
// value keeps its own.
func TestRenameKeepsAHyphenatedSpelling(t *testing.T) {
	const src = "<script setup lang=\"ts\">\nimport Item from './Item.vue';\nconst subTitle = 's';\n</script>\n<template>\n  <Item sub-title=\"a\" />\n  <Item :sub-title />\n</template>\n"
	const decl = "interface Props { subTitle: string }\n"
	const prop, local = "lang . . . p/Props#subTitle.", "lang . . . p/subTitle."
	rules := *langRules["lang"]
	rules.Hyphenated = true
	for _, c := range []struct {
		name, address, to string
		rules             *protocol.RefactorRules
		want              [2]string // the two uses after
	}{
		{"the property", "Props.subTitle", "headLine", &rules, [2]string{`<Item head-line="a" />`, `<Item :head-line="subTitle" />`}},
		{"the value", "p.subTitle", "headLine", &rules, [2]string{`<Item sub-title="a" />`, `<Item :sub-title="headLine" />`}},
		{"a language without that form", "Props.subTitle", "headLine", langRules["lang"], [2]string{`<Item sub-title="a" />`, `<Item :sub-title />`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			d := tr.file("src/props.ts", decl, graph.Exact)
			d.Decls = []graph.Decl{
				{Symbol: "lang . . . p/Props#", Kind: graph.KindInterface, Name: "Props", Span: span(decl, 1, "Props", 0)},
				{Symbol: prop, Parent: "lang . . . p/Props#", Kind: graph.KindProperty, Name: "subTitle", Span: span(decl, 1, "subTitle", 0)},
			}
			f := tr.file("src/App.vue", src, graph.Exact)
			f.Decls = []graph.Decl{{Symbol: local, Kind: graph.KindConstant, Name: "subTitle", Span: span(src, 3, "subTitle", 0)}}
			f.Refs = []graph.Ref{
				{To: prop, Rel: graph.RelWrite, Span: span(src, 6, "sub-title", 0)},
				{To: prop, Rel: graph.RelWrite, Span: span(src, 7, "sub-title", 0)},
				{To: local, Rel: graph.RelRead, Span: span(src, 7, "sub-title", 0)},
			}
			p, err := planRename(tr.graph(), tr.root, map[string]*protocol.RefactorRules{"lang": c.rules}, nil, c.address, c.to, noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(renamedText(t, p, "src/App.vue", src), "\n")
			if got := [2]string{strings.TrimSpace(lines[5]), strings.TrimSpace(lines[6])}; got != c.want {
				t.Errorf("after: %q, want %q", got, c.want)
			}
		})
	}
}

func TestSpelled(t *testing.T) {
	rules := &protocol.RefactorRules{Hyphenated: true}
	for _, c := range []struct {
		rules           *protocol.RefactorRules
		text, old, name string
		want            string // "" for a text that is no spelling of old
	}{
		{rules, "subTitle", "subTitle", "headLine", "headLine"},
		{rules, "sub-title", "subTitle", "headLine", "head-line"},
		{rules, "my-card", "MyCard", "BigCard", "big-card"},
		{rules, "label", "label", "aB", "aB"},
		{rules, "sub-titles", "subTitle", "headLine", ""},
		{nil, "sub-title", "subTitle", "headLine", ""},
		{&protocol.RefactorRules{}, "sub-title", "subTitle", "headLine", ""},
	} {
		if got, ok := spelled(c.rules, c.text, c.old, c.name); got != c.want || ok != (c.want != "") {
			t.Errorf("spelled(%q, %q, %q): %q %v, want %q", c.text, c.old, c.name, got, ok, c.want)
		}
	}
}
