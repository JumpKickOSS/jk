package gograph

import (
	"context"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// libIfaceTree is a module whose package kinds imports nothing, its types' methods matching
// interfaces of the standard library by name (or by name alone), and an app that imports
// encoding/json, fmt and kinds: every interface of the standard library the program links is a
// candidate, not only those of the packages kinds imports.
var libIfaceTree = map[string]string{
	"go.mod": "module example.com/lib\n\ngo 1.22\n",
	"kinds/kinds.go": `package kinds

// J marshals itself.
type J struct{}

func (J) MarshalJSON() ([]byte, error) { return nil, nil }

// S names itself.
type S struct{}

func (S) String() string { return "s" }

// P marshals itself as text through its pointer only.
type P struct{}

func (*P) MarshalText() ([]byte, error) { return nil, nil }

// W writes a string: not io.Writer's Write.
type W struct{}

func (W) Write(s string) {}

// N matches nothing.
type N struct{}

func (N) Frobnicate() {}

// L names itself unexported: not fmt.Stringer.
type L struct{}

func (L) string() string { return "l" }

// Q has a length: only unexported and internal interfaces of the standard library have Len
// alone.
type Q struct{}

func (Q) Len() int { return 0 }

// E gains J's MarshalJSON by embedding.
type E struct{ J }

// RW reads and writes: io.ReadWriter's methods come from embedded interfaces.
type RW struct{}

func (RW) Read(p []byte) (int, error)  { return 0, nil }
func (RW) Write(p []byte) (int, error) { return 0, nil }
`,
	"app/main.go": `package main

import (
	"encoding/json"
	"fmt"

	"example.com/lib/kinds"
)

func main() {
	b, _ := json.Marshal(kinds.J{})
	fmt.Println(string(b), kinds.S{})
}
`,
}

// TestMemberLibraryInterfaces: a method satisfying an interface of any package the program
// depends on (the standard library included) overrides that interface's method, though its own
// package imports none of them; a method of the same name and another signature, an unexported
// one and one matching nothing override nothing, and a promoted method gives its embedder no
// overrides edge of its own.
func TestMemberLibraryInterfaces(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	var files []string
	for p, body := range libIfaceTree {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, ".go") {
			files = append(files, p)
		}
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{}}
	res, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	overrides := map[string][]string{}
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelOverrides {
				overrides[r.From] = append(overrides[r.From], r.To)
			}
		}
	}
	kinds := "go gomod example.com/lib . `example.com/lib/kinds`/"
	std := "go gomod std . "
	tests := []struct {
		name, method string
		want         string // a method it overrides, by its package and its interface's; "": none
	}{
		// encoding/json's Marshaler is encoding/json/v2's where the json/v2 experiment is on.
		{"MarshalJSON of a package not importing encoding/json", "J#MarshalJSON().", "`encoding/json`/Marshaler#MarshalJSON()."},
		{"String of a package not importing fmt", "S#String().", "fmt/Stringer#String()."},
		{"a pointer receiver's MarshalText", "P#MarshalText().", "encoding/TextMarshaler#MarshalText()."},
		{"Write of another signature", "W#Write().", ""},
		{"a method matching nothing", "N#Frobnicate().", ""},
		{"an unexported method", "L#string().", ""},
		{"methods of embedded interfaces", "RW#Write().", "io/Writer#Write()."},
		{"methods of embedded interfaces, the other", "RW#Read().", "io/Reader#Read()."},
		{"Len, which no exported interface of a dependency has alone", "Q#Len().", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := overrides[kinds+tc.method]
			if tc.want == "" {
				if len(got) > 0 {
					t.Errorf("%s overrides %v, want nothing", tc.method, got)
				}
				return
			}
			v2 := strings.Replace(tc.want, "`encoding/json`/", "`encoding/json/v2`/", 1)
			if !slices.Contains(got, std+tc.want) && !slices.Contains(got, std+v2) {
				t.Errorf("%s overrides %v, want %s among them", tc.method, got, tc.want)
			}
		})
	}
	// The embedder declares no method: no overrides edge starts at it, but it implements.
	for from := range overrides {
		if strings.HasPrefix(from, kinds+"E#") {
			t.Errorf("the embedder has an overrides edge of its own: %s", from)
		}
	}
	implements := false
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelImplements && r.From == kinds+"E#" && strings.HasPrefix(r.To, std+"`encoding/json") && strings.HasSuffix(r.To, "`/Marshaler#") {
				implements = true
			}
		}
	}
	if !implements {
		t.Error("E implements encoding/json.Marshaler is missing")
	}

	// Again, every package reused: the same answer, from the interfaces kept.
	res2, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostPass(m); h.Checked != 0 {
		t.Errorf("unchanged tree checked again: %s", h)
	}
	if !equalFacts(byFile(t, res.Fragments), byFile(t, res2.Fragments)) {
		t.Error("a cached answer differs")
	}
}

// TestMemberDependencyInterfaces: of a dependency (a module replaced by a local directory), the
// interfaces are related, those it keeps to itself too (an unexported one, an internal package's,
// one a function declares or writes), which its sources tell; a change of the dependency behind the
// replace moves the edge at the next extract.
func TestMemberDependencyInterfaces(t *testing.T) {
	goBin := needGo(t)
	base := t.TempDir()
	root := base + "/main"
	tree := map[string]string{
		"main/go.mod": "module example.com/main\n\ngo 1.22\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ../dep\n",
		"main/kinds/kinds.go": `package kinds

import "example.com/dep"

// F frobs: dep.Frobber's method.
type F struct{}

func (F) Frob() int { return 0 }

// Q has a length: an unexported interface of dep's asks for Len.
type Q struct{}

func (Q) Len() int { return 0 }

// Z has a size, which an interface of dep's internal package asks for: dep hands one out.
type Z struct{}

func (Z) Size() int { return 0 }

// G has a status, as dep's FromError asks; H another's.
type G struct{}

func (G) Status() *dep.Status { return nil }

type H struct{}

func (H) Status() *int { return nil }

// C has a cause, as an interface dep.Cause declares asks.
type C struct{}

func (C) Cause() error { return nil }
`,
		"main/app/main.go": `package main

import (
	"example.com/dep"
	"example.com/main/kinds"
)

func main() { _, _, _, _ = dep.Unexported(), dep.Internal(), dep.Frobber(nil), kinds.F{} }
`,
		"dep/go.mod": "module example.com/dep\n\ngo 1.22\n",
		"dep/dep.go": `package dep

import "example.com/dep/internal/isize"

type lenner interface{ Len() int }

// Unexported returns an unexported interface: its export data carries it.
func Unexported() lenner { return nil }

// Internal returns an internal package's interface.
func Internal() isize.Sizer { return nil }

// Frobber frobs.
type Frobber interface{ Frob() int }

type Status struct{}

func FromError(err error) *Status {
	if s, ok := err.(interface{ Status() *Status }); ok {
		return s.Status()
	}
	return nil
}

func Cause(err error) error {
	type causer interface{ Cause() error }
	if c, ok := err.(causer); ok {
		return c.Cause()
	}
	return err
}
`,
		"dep/internal/isize/isize.go": "package isize\n\n// Sizer has a size.\ntype Sizer interface{ Size() int }\n",
	}
	var files []string
	for p, body := range tree {
		if err := writeTo(base, p, body); err != nil {
			t.Fatal(err)
		}
		if rel, ok := strings.CutPrefix(p, "main/"); ok && strings.HasSuffix(p, ".go") {
			files = append(files, rel)
		}
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{}}
	kinds := "go gomod example.com/main . `example.com/main/kinds`/"
	extract := func() map[string][]string {
		t.Helper()
		res, err := m.Extract(context.Background(), files)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range res.Diagnostics {
			t.Errorf("diagnostic: %+v", d)
		}
		out := map[string][]string{}
		for _, f := range res.Fragments {
			for _, r := range f.Refs {
				if r.Rel == graph.RelOverrides {
					out[strings.TrimPrefix(r.From, kinds)] = append(out[strings.TrimPrefix(r.From, kinds)], r.To)
				}
			}
		}
		return out
	}
	frob := "`example.com/dep`/Frobber#Frob()."
	got := extract()
	tests := []struct {
		name, method string
		want         string // the one method it overrides, of dep's; "": none
	}{
		{"an exported interface of a dependency", "F#Frob().", frob},
		{"an unexported interface of a dependency", "Q#Len().", "`example.com/dep`/lenner#Len()."},
		{"an interface of a dependency's internal package", "Z#Size().", "`example.com/dep/internal/isize`/Sizer#Size()."},
		{"one a function of a dependency writes", "G#Status().", "`example.com/dep`/FromError().interface#Status()."},
		{"the same name with another type", "H#Status().", ""},
		{"one a function of a dependency declares", "C#Cause().", "`example.com/dep`/Cause().causer#Cause()."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			to := got[tc.method]
			if tc.want != "" {
				if len(to) != 1 || to[0] != "go gomod example.com/dep . "+tc.want {
					t.Errorf("%s overrides %v, want %s alone, the replaced module named by its source (version .)", tc.method, to, tc.want)
				}
			} else if len(to) > 0 {
				t.Errorf("%s overrides %v, want nothing", tc.method, to)
			}
		})
	}

	// The dependency changes behind the replace: Frob no longer matches.
	if err := writeTo(base, "dep/dep.go", strings.Replace(tree["dep/dep.go"], "Frob() int", "Frob() string", 1)); err != nil {
		t.Fatal(err)
	}
	if to := extract()["F#Frob()."]; len(to) > 0 {
		t.Errorf("after the dependency changed, F.Frob overrides %v, want nothing", to)
	}
}
