package graph

import (
	"fmt"
	"strings"
	"testing"
)

// keptFixture: Hashing.x declares two overloads of hex; the exact tier tells them apart by
// signature, the syntactic one by source order. Use.x (exact) calls both.
const (
	keptType   = "lang . . . p/Hashing#"
	keptHexSyn = "lang . . . p/Hashing#hex()."
	keptHexS2  = "lang . . . p/Hashing#hex(+1)."
	keptHexEx  = "lang . . . p/Hashing#hex(Path)."
	keptHexEx2 = "lang . . . p/Hashing#hex(String)."
	keptUser   = "lang . . . p/Use#run()."
)

func keptSyn(digest string, shift int, sig2 string) *Fragment {
	return &Fragment{Unit: "p/Hashing.x", Tier: Syntactic, Extractor: "scan", Version: "1",
		Files: []File{{Path: "p/Hashing.x", Digest: digest, Kind: "code"}},
		Decls: []Decl{
			{Symbol: keptType, Kind: KindType, Name: "Hashing", Span: SpanOn(1, 7, 14)},
			{Symbol: keptHexSyn, Kind: KindMethod, Name: "hex", Parent: keptType, Signature: "static String hex(Path p)", Span: SpanOn(3+shift, 17, 20)},
			{Symbol: keptHexS2, Kind: KindMethod, Name: "hex", Parent: keptType, Signature: sig2, Span: SpanOn(6+shift, 17, 20)},
		}}
}

func keptExact(digest string) []*Fragment {
	return []*Fragment{
		{Unit: "ex:p/Hashing.x", Tier: Exact, Extractor: "c", Version: "1",
			Files: []File{{Path: "p/Hashing.x", Digest: digest, Kind: "code"}},
			Decls: []Decl{
				{Symbol: keptType, Kind: KindType, Name: "Hashing", Span: SpanOn(1, 7, 14)},
				{Symbol: keptHexEx, Kind: KindMethod, Name: "hex", Parent: keptType, Signature: "static String hex(Path p)", Span: SpanOn(3, 17, 20)},
				{Symbol: keptHexEx2, Kind: KindMethod, Name: "hex", Parent: keptType, Signature: "static String  hex(String s)", Span: SpanOn(6, 17, 20)},
			}},
		{Unit: "ex:p/Use.x", Tier: Exact, Extractor: "c", Version: "1", Files: file("p/Use.x"),
			Decls: []Decl{{Symbol: keptUser, Kind: KindMethod, Name: "run", Span: SpanOn(2, 7, 10)}},
			Refs: []Ref{
				{From: keptUser, To: keptHexEx, Rel: RelCall, Grade: Bound, Span: SpanOn(3, 9, 12)},
				{From: keptUser, To: keptHexEx2, Rel: RelCall, Grade: Bound, Span: SpanOn(4, 9, 12)},
			}},
	}
}

// After an edit of Hashing.x and before its next exact pass, the calls in the unchanged Use.x
// still arrive at declarations of Hashing.x: its syntactic declarations take the ids its stale
// exact facts gave them (by signature, whitespace aside), so the bound uses stay in the answer.
func TestLinkerKeepsExactIDsOfAnEditedFile(t *testing.T) {
	for _, mode := range []string{"at once", "edited after"} {
		t.Run(mode, func(t *testing.T) {
			l := NewLinker("test")
			put := func(f *Fragment) {
				t.Helper()
				if err := l.Put(f); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "edited after" {
				put(keptSyn("sha256:one", 0, "static String hex(String s)"))
			}
			for _, f := range keptExact("sha256:one") {
				put(f)
			}
			put(keptSyn("sha256:two", 2, "static String hex(String s)"))
			g := l.Graph()
			if len(g.Stale()) != 1 {
				t.Fatalf("Stale() = %v, want Hashing.x's exact fragment", g.Stale())
			}
			for _, id := range []string{keptHexEx, keptHexEx2} {
				n, ok := g.Node(id)
				if !ok || !n.Declared() || n.File != "p/Hashing.x" || n.Span.Line() < 5 {
					t.Errorf("%s: %+v %v, want declared in Hashing.x at its edited line", id, n, ok)
				}
				if c := g.Callers(id); len(c) != 1 || c[0].Grade != Bound || c[0].File != "p/Use.x" {
					t.Errorf("callers of %s: %v, want Use.x's bound call", id, edgeLines(c))
				}
			}
			for _, id := range []string{keptHexSyn, keptHexS2} {
				if g.Has(id) {
					t.Errorf("the syntactic id %s is still a node", id)
				}
			}
		})
	}
}

// A declaration the edit changed so that it no longer matches keeps its syntactic id when it is
// not the only one left of its name; the exact call to the old one names a symbol nothing
// declares, as before.
func TestLinkerKeptIDsNeedAMatch(t *testing.T) {
	l := NewLinker("test")
	syn := keptSyn("sha256:two", 2, "static String hex(byte[] b)")
	syn.Decls = append(syn.Decls, Decl{Symbol: "lang . . . p/Hashing#hex(+2).", Kind: KindMethod, Name: "hex", Parent: keptType, Signature: "static String hex(int i)", Span: SpanOn(9, 17, 20)})
	for _, f := range append(keptExact("sha256:one"), syn) {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	if n, ok := g.Node(keptHexEx); !ok || !n.Declared() {
		t.Errorf("hex(Path), unchanged: %+v %v", n, ok)
	}
	if n, ok := g.Node(keptHexEx2); ok && n.Declared() {
		t.Errorf("hex(String) was replaced by two candidates and is still declared: %+v", n)
	}
	if !g.Has(keptHexS2) || !g.Has("lang . . . p/Hashing#hex(+2).") {
		t.Error("the unmatched declarations lost their syntactic ids")
	}
}

// A parse of the edited file that stopped early (a deadline on a loaded machine) leaves out
// declarations it did not reach: they keep the ids, kinds and names the stale exact facts gave
// them, without the old lines, so the unchanged file's bound calls still arrive at Hashing.x and
// the file is partial. A parse that read the whole file and has no hex(String) means the edit
// removed it: it is not declared.
func TestLinkerKeepsStaleDeclsAPartialParseMissed(t *testing.T) {
	for _, partial := range []bool{true, false} {
		t.Run(map[bool]string{true: "stopped early", false: "whole"}[partial], func(t *testing.T) {
			l := NewLinker("test")
			syn := keptSyn("sha256:two", 2, "static String hex(String s)")
			syn.Decls = syn.Decls[:2] // the type and hex(Path): the parse stopped before hex(String)
			syn.Files[0].Partial = partial
			for _, f := range append(keptExact("sha256:one"), syn) {
				if err := l.Put(f); err != nil {
					t.Fatal(err)
				}
			}
			g := l.Graph()
			if n, ok := g.Node(keptHexEx); !ok || !n.Declared() || n.File != "p/Hashing.x" || n.Span.Line() != 5 {
				t.Errorf("hex(Path), parsed: %+v %v, want declared at its edited line", n, ok)
			}
			n, ok := g.Node(keptHexEx2)
			if !partial {
				if ok && n.Declared() {
					t.Errorf("hex(String), gone from a whole parse, is declared: %+v", n)
				}
				return
			}
			if !ok || !n.Declared() || n.File != "p/Hashing.x" || n.Kind != KindMethod || n.Parent != keptType || n.Span != (Span{}) {
				t.Errorf("hex(String), not reached: %+v %v, want declared in Hashing.x with no span", n, ok)
			}
			if c := g.Callers(keptHexEx2); len(c) != 1 || c[0].Grade != Bound || c[0].File != "p/Use.x" {
				t.Errorf("callers of hex(String): %v, want Use.x's bound call", edgeLines(c))
			}
			if f, ok := g.Node(FileID("p/Hashing.x")); !ok || !f.Partial {
				t.Errorf("Hashing.x: %+v %v, want partial", f, ok)
			}
		})
	}
}

// An edited file's stale exact fragment that cannot be read back is the linker's error: without
// its ids the syntactic declarations do not take the ids the unchanged Use.x's exact calls name,
// and an answer would find no target. The caller drops such a linker and relinks.
func TestLinkerStaleExactReadBackFailureIsAnError(t *testing.T) {
	frags := map[string]*Fragment{}
	lost := ""
	l := NewLinker("test")
	l.SetLoader(func(unit string, tier Tier) (*Fragment, error) {
		if unit == lost {
			return nil, fmt.Errorf("blob of %s lost", unit)
		}
		f := frags[unit]
		if f == nil {
			return nil, fmt.Errorf("no %s", unit)
		}
		return f, nil
	})
	put := func(f *Fragment) {
		t.Helper()
		frags[f.Unit] = f
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	// Both tiers read the first content: the file's facts merge two fragments, so its stale
	// exact one is read back through the loader once the syntactic one changes.
	put(keptSyn("sha256:one", 0, "static String hex(String s)"))
	for _, f := range keptExact("sha256:one") {
		put(f)
	}
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	lost = "ex:p/Hashing.x"
	put(keptSyn("sha256:two", 2, "static String hex(String s)"))
	if err := l.Err(); err == nil || !strings.Contains(err.Error(), "p/Hashing.x") {
		t.Errorf("Err() = %v, want the stale exact facts of p/Hashing.x unread", err)
	}
}
