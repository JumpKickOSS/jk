package gograph

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// incomingOf is what arrives at the symbol shown as name (or as a package path that ends with it), "<rel>
// <context> <from> <line>[ named]", named where the edge's span is a name's.
func incomingOf(res *Result, name string) []string {
	var out []string
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			s, err := graph.ParseSymbol(r.To)
			if err != nil || s.Display() != name && !strings.HasSuffix(s.Display(), "/"+name) || r.Rel == graph.RelContains {
				continue
			}
			from := ""
			if s, err := graph.ParseSymbol(r.From); err == nil {
				from = s.Display()
				from = from[strings.LastIndexByte(from, '/')+1:]
			}
			l := strings.Join(strings.Fields(fmt.Sprint(r.Rel, " ", r.Context, " ", from, " ", r.Span.Start.Line)), " ")
			if r.Span.Start != r.Span.End {
				l += " named"
			}
			out = append(out, l)
		}
	}
	slices.Sort(out)
	return out
}

// A declaration is used where its name is not written: each case says every edge that arrives at
// one, so that nothing calls it unused, or says it is where it is not.
func TestImplicitUses(t *testing.T) {
	const head = "package m\n\nimport (\n\t\"encoding/json\"\n\t\"fmt\"\n\t\"sync\"\n\t\"unsafe\"\n)\nvar _, _, _ = json.Marshal, fmt.Print, sync.OnceFunc\ntype _ unsafe.Pointer\n" // 10 lines
	for _, tc := range []struct {
		name, src string
		want      map[string][]string
	}{
		{"a promoted method", "type T struct{ sync.Mutex }\nfunc F(t *T) { t.Lock() }\n", map[string][]string{
			"T.Mutex": {"read promoted m.F() 12"}}},
		{"a promoted field, two deep", "type A struct{ N int }\ntype B struct{ A }\ntype C struct{ *B }\nfunc F(c C) int { return c.N }\n", map[string][]string{
			"B.A": {"read promoted m.F() 14"}, "C.B": {"read promoted m.F() 14"}, "A.N": {"read m.F() 14 named"}}},
		{"an embedded field by its name", "type A struct{ N int }\ntype B struct{ A }\nfunc F(b B) int { return b.A.N }\n", map[string][]string{
			"B.A": {"read m.F() 13 named"}}},
		{"an embedded field of a type without a symbol", "type A struct{ N int }\nfunc F() int { type b struct{ A }; return b{A: A{N: 1}}.A.N }\n", map[string][]string{
			"A": {"type m.F() 12 named", "type m.F() 12 named", "type m.F() 12 named", "type m.F() 12 named"}}},
		{"an embedding nothing uses", "type a struct{ n int }\ntype b struct{ a }\nvar _ = b{}\n", map[string][]string{"b.a": nil}},
		{"a literal by place", "type P struct{ X, Y int }\nvar V = P{1, 2}\nvar W = []*P{{3, 4}}\nvar K = P{X: 1}\n", map[string][]string{
			"P.X": {"read m.K 14 named", "write positional m.V 12", "write positional m.W 13"}, "P.Y": {"write positional m.V 12", "write positional m.W 13"}}},
		{"a conversion", "type A struct{ X, Y int }\ntype B struct{ X, Y int }\nfunc F(a A) B { return B(a) }\n", map[string][]string{
			"A.X": {"reference converted m.F() 13"}, "B.Y": {"reference converted m.F() 13"}}},
		{"a conversion of pointers", "type A struct{ X int }\ntype B struct{ X int }\nfunc F(a *A) *B { return (*B)(a) }\n", map[string][]string{
			"A.X": {"reference converted m.F() 13"}}},
		{"a value of a type with no name", "type A struct{ X int }\nfunc F(a A) { var s struct{ X int } = a; _ = s }\nfunc G() A { return struct{ X int }{1} }\n", map[string][]string{
			"A.X": {"reference converted m.F() 12", "reference converted m.G() 13"}}},
		{"iota", "const (\n\tA = iota\n\tB\n\t_\n\tC\n\tD = 7\n\tE\n)\n", map[string][]string{
			"m.A": {"read counted m.B 13"}, "m.B": {"read counted m.C 15"}, "m.C": nil, "m.D": {"read repeated m.E 17"}, "m.E": nil}},
		{"iota past one that does not count", "const (\n\tA = 1\n\tB = iota\n\tC\n)\n", map[string][]string{
			"m.A": {"read counted m.B 13"}, "m.B": {"read counted m.C 14"}, "m.C": nil}},
		{"an expression repeated", "const (\n\tA = 7\n\tB\n\tC\n)\nconst (\n\tP = 1\n\tQ = 2\n)\n", map[string][]string{
			"m.A": {"read repeated m.B 13", "read repeated m.C 14"}, "m.B": nil, "m.P": nil, "m.Q": nil}},
		{"given as any", "type A struct{ X int }\ntype B struct{ X int }\ntype C struct{ X int }\nfunc F(a *A, b []B, c C) any { fmt.Println(a); json.Marshal(b); return c }\n", map[string][]string{
			"A": {"may-use reflect m.F() 14", "type m.F() 14 named"}, "B": {"may-use reflect m.F() 14", "type m.F() 14 named"}, "C": {"may-use reflect m.F() 14", "type m.F() 14 named"}}},
		{"given to generic code", "type A struct{ X int }\nfunc G[T any](T) {}\nfunc F(a A) { G(a) }\n", map[string][]string{
			"A": {"may-use reflect m.F() 13", "type m.F() 13 named"}}},
		{"given as itself", "type A struct{ X int }\nfunc G(A) {}\nfunc F(a A) { G(a); b := a; _ = b }\n", map[string][]string{
			"A": {"type m.F() 13 named", "type m.G() 12 named"}}},
		{"read as memory", "type A struct{ X int }\ntype B struct{ X int }\nfunc F(b *B) (uintptr, unsafe.Pointer) { return unsafe.Sizeof(A{}), unsafe.Pointer(b) }\n", map[string][]string{
			"A": {"may-use layout m.F() 13", "type m.F() 13 named"}, "B": {"may-use layout m.F() 13", "type m.F() 13 named"}}},
		{"counted after a repeated one", "const (\n\tA = 7\n\tB\n\tC = iota\n)\n", map[string][]string{
			"m.A": {"read counted m.C 14", "read repeated m.B 13"}, "m.B": {"read counted m.C 14"}}},
		{"a tag", "type A struct {\n\tX int `json:\"x\"`\n\tY int\n}\n", map[string][]string{
			"A.X": {"may-use tag 12"}, "A.Y": nil}},
		{"functions called from outside", "func init() {}\nfunc main() {}\n\n//export f\nfunc f() {}\n", map[string][]string{
			"m.init()": {"may-use enter 11"}, "m.main()": nil, "m.f()": {"may-use link 15"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, res := extractTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.24\n", "m.go": head + tc.src})
			for name, want := range tc.want {
				if got := incomingOf(res, name); !slices.Equal(got, want) {
					t.Errorf("%s: %q, want %q", name, got, want)
				}
			}
		})
	}
}

// An example function uses what its name says it is an example of.
func TestExamplesUseWhatTheyAreOf(t *testing.T) {
	_, _, res := extractTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.24\n",
		"m.go":      "package m\n\ntype T struct{}\n\nfunc (T) Do() {}\n\nfunc F() {}\n",
		"m_test.go": "package m_test\n\nimport \"example.com/m\"\n\nvar _ m.T\n\nfunc Example() {}\nfunc ExampleT() {}\nfunc ExampleT_Do_twice() {}\nfunc ExampleF_again() {}\n",
		"n_test.go": "package m\n\nfunc ExampleF() {}\n"})
	for name, want := range map[string][]string{
		"T":     {"reference m_test.ExampleT() 8 named", "reference m_test.ExampleT_Do_twice() 9 named", "type 5 named", "type T.Do() 5 named"},
		"m.F()": {"reference m.ExampleF() 3 named", "reference m_test.ExampleF_again() 10 named"}, "T.Do()": {"reference m_test.ExampleT_Do_twice() 9 named"},
	} {
		if got := incomingOf(res, name); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// What an assembly file names is used there, whichever machine it is for: a function by its middle
// dot, a constant, a type's size and a field as go_asm.h spells them.
func TestAssemblyNames(t *testing.T) {
	_, _, res := extractTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.24\n",
		"m.go":        "package m\n\ntype T struct {\n\tA, B int\n}\n\nconst K, L = 1, 2\n\nfunc called() {}\n\nfunc free() {}\n",
		"m_s390x.s":   "TEXT ·x(SB), 0, $0\n\tMOVD T_A(R1), R2\n\tCALL ·called(SB)\n",
		"m_riscv64.s": "TEXT ·x(SB), 0, $const_K\n\tRET\n"})
	for name, want := range map[string][]string{"T.A": {"may-use asm 4"}, "T.B": nil, "m.K": {"may-use asm 7"}, "m.L": nil, "m.called()": {"may-use asm 9"}, "m.free()": nil} {
		if got := incomingOf(res, name); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// A go:linkname line uses the declaration of the other package it names, imported or not.
func TestLinkname(t *testing.T) {
	_, _, res := extractTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.24\n",
		"a/a.go": "package a\n\ntype T struct{}\n\nfunc (*T) in() {}\n\nfunc hidden() {}\n\nvar state int\n",
		"b/b.go": "package b\n\nimport _ \"unsafe\"\n\n//go:linkname far example.com/m/a.hidden\nfunc far()\n\n//go:linkname in example.com/m/a.(*T).in\nfunc in()\n\n//go:linkname state example.com/m/a.state\nvar state int\n",
		"b/b.s":  "\n"})
	for name, want := range map[string][]string{"a.hidden()": {"reference b.far() 5 named"}, "T.in()": {"reference b.in() 8 named"}, "a.state": {"reference b.state 11 named"}} {
		if got := incomingOf(res, name); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

// What an embedded field makes its struct satisfy is told of the field, for as much as the struct
// does not have itself.
func TestEmbeddedFieldSatisfies(t *testing.T) {
	_, _, res := extractTree(t, map[string]string{"go.mod": "module example.com/m\n\ngo 1.24\n",
		"m.go":   "package m\n\ntype I interface{ M(); N() }\n\ntype J interface{ N() }\n\ntype a struct{}\n\nfunc (a) M() {}\n\ntype B struct{ a }\n\nfunc (B) N() {}\n\ntype C struct{ B }\n",
		"p/p.go": "package p\n\nfunc F(x any) { x.(interface{ M() }).M() }\n"})
	got := map[string][]string{}
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelSatisfies {
				from, _ := graph.ParseSymbol(r.From)
				to, _ := graph.ParseSymbol(r.To)
				got[from.Display()] = append(got[from.Display()], fmt.Sprintf("%s %d", to.Display(), r.Span.Start.Line))
			}
		}
	}
	for f, want := range map[string][]string{
		"B.a": {"I 11", "I 15", "F().interface 11", "F().interface 15"},
		"C.B": {"I 15", "J 15", "F().interface 15"},
	} {
		slices.Sort(want)
		slices.Sort(got[f])
		if !slices.Equal(got[f], want) {
			t.Errorf("%s satisfies %q, want %q", f, got[f], want)
		}
	}
}
