package graph

import (
	"slices"
	"strings"
	"testing"
)

// A name match is what the using file could write: the exact spelling, a declaration its
// visibility lets it see, and, in a module the file imports nothing of, only a guess.
func TestNameMentionReach(t *testing.T) {
	const (
		goLine   = "go gomod jk . `jk/proc`/HostLine#"
		goEqual  = goLine + "equal()."
		goWait   = "go gomod jk . `jk/proc`/HostLine#Wait()."
		goUse    = "go gomod nested . `nested/a`/use()."
		goNear   = "go gomod jk . `jk/proc`/near()."
		goFar    = "go gomod jk . `jk/other`/far()."
		tsSecret = "ts npm app . `src/a`/secret()."
		tsOpen   = "ts npm app . `src/a`/open()."
		tsUse    = "ts npm app . `src/b`/use()."
	)
	fn := func(sym, name, vis string, line int) Decl {
		return Decl{Symbol: sym, Kind: KindMethod, Name: name, Visibility: vis, Span: SpanOn(line, 1, 2)}
	}
	call := func(from, scheme, name string, line int) Mention {
		return Mention{From: from, Kind: MentionName, Text: name, Rel: RelCall, Scheme: scheme, Unique: true, Span: SpanOn(line, 5, 9)}
	}
	hidden := call(goUse, "go", "equal", 4)
	hidden.Hidden = true
	frag := func(p string, ds []Decl, ms ...Mention) *Fragment {
		return &Fragment{Unit: p, Tier: Syntactic, Extractor: "scan", Version: "1", Files: file(p), Decls: ds, Mentions: ms}
	}
	for _, c := range []struct {
		name  string
		frags []*Fragment
		sym   string
		want  []string // "from grade"
	}{
		{"go: another case of the name", []*Fragment{
			frag("proc/p.go", []Decl{fn(goEqual, "equal", VisPackage, 1)}),
			frag("proc/q.go", []Decl{fn(goNear, "near", VisPackage, 1)}, call(goNear, "go", "Equal", 2)),
		}, goEqual, nil},
		{"go: an unexported name of another package", []*Fragment{
			frag("proc/p.go", []Decl{fn(goEqual, "equal", VisPackage, 1)}),
			frag("other/o.go", []Decl{fn(goFar, "far", VisPackage, 1)}, call(goFar, "go", "equal", 2)),
		}, goEqual, nil},
		{"go: an unexported name of its own package", []*Fragment{
			frag("proc/p.go", []Decl{fn(goEqual, "equal", VisPackage, 1)}),
			frag("proc/q.go", []Decl{fn(goNear, "near", VisPackage, 1)}, call(goNear, "go", "equal", 2)),
		}, goEqual, []string{goNear + " inferred"}},
		{"go: a hidden name a call at run time reaches", []*Fragment{
			frag("proc/p.go", []Decl{fn(goEqual, "equal", VisPackage, 1)}),
			frag("nested/a.go", []Decl{fn(goUse, "use", VisPackage, 1)}, hidden),
		}, goEqual, []string{goUse + " ambiguous"}},
		{"go: a module nothing here imports", []*Fragment{
			frag("proc/p.go", []Decl{fn(goWait, "Wait", VisPublic, 1)}),
			frag("nested/a.go", []Decl{fn(goUse, "use", VisPackage, 1)}, call(goUse, "go", "Wait", 2)),
		}, goWait, []string{goUse + " ambiguous"}},
		{"go: a module the file imports", []*Fragment{
			frag("proc/p.go", []Decl{fn(goWait, "Wait", VisPublic, 1)}),
			frag("nested/a.go", []Decl{fn(goUse, "use", VisPackage, 1)}, call(goUse, "go", "Wait", 2),
				Mention{Kind: MentionQualified, Text: "jk/proc", Rel: RelImport, Scheme: "go", Span: SpanOn(1, 1, 9)}),
		}, goWait, []string{goUse + " inferred"}},
		{"ts: a name its module does not export", []*Fragment{
			frag("src/a.ts", []Decl{fn(tsSecret, "secret", VisPrivate, 1)}),
			frag("src/b.ts", []Decl{fn(tsUse, "use", VisPrivate, 1)}, call(tsUse, "ts", "secret", 2)),
		}, tsSecret, nil},
		{"ts: an exported name", []*Fragment{
			frag("src/a.ts", []Decl{fn(tsOpen, "open", VisPublic, 1)}),
			frag("src/b.ts", []Decl{fn(tsUse, "use", VisPrivate, 1)}, call(tsUse, "ts", "open", 2)),
		}, tsOpen, []string{tsUse + " inferred"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, e := range link(t, c.frags...).Callers(c.sym) {
				got = append(got, e.From+" "+e.Grade.String())
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("callers of %s:\n%s\nwant:\n%s", c.sym, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}

	// A declaration that becomes visible, or moves to another file, is matched afresh.
	l := NewLinker("t")
	use := frag("src/b.ts", []Decl{fn(tsUse, "use", VisPrivate, 1)}, call(tsUse, "ts", "secret", 2))
	for _, f := range []*Fragment{use, frag("src/a.ts", []Decl{fn(tsSecret, "secret", VisPrivate, 1)})} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(l.Graph().Callers(tsSecret)); n != 0 {
		t.Errorf("%d callers of a private name", n)
	}
	if err := l.Put(frag("src/a.ts", []Decl{fn(tsSecret, "secret", VisPublic, 1)})); err != nil {
		t.Fatal(err)
	}
	if n := len(l.Graph().Callers(tsSecret)); n != 1 {
		t.Errorf("%d callers once it is exported, want 1", n)
	}
}

// A declaration whose uses may be missing says so on its node, in any form its facts are kept.
func TestPartialDeclaration(t *testing.T) {
	f := &Fragment{Unit: "u", Tier: Exact, Extractor: "c", Version: "1", Files: file("a.x"),
		Decls: []Decl{{Symbol: "lang . . . f().", Kind: KindFunction, Name: "f", Span: SpanOn(1, 1, 2), Partial: true},
			{Symbol: "lang . . . g().", Kind: KindFunction, Name: "g", Span: SpanOn(2, 1, 2)}}}
	b, err := f.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var back Fragment
	if err := back.UnmarshalBinary(b); err != nil {
		t.Fatal(err)
	}
	g := link(t, &back)
	if n, _ := g.Node("lang . . . f()."); !n.Partial {
		t.Error("f's node does not say its uses may be missing")
	}
	if n, _ := g.Node("lang . . . g()."); n.Partial {
		t.Error("g's node says its uses may be missing")
	}
}
