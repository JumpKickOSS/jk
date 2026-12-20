package refactor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

const goKindsSrc = `package kinds

type J struct{}

func (J) MarshalJSON() ([]byte, error) { return nil, nil }

type S struct{}

func (S) String() string { return "s" }

type W struct{}

func (W) Write(s string) {}

type N struct{}

func (N) Frobnicate() {}

type B struct{}

func (B) Write(p []byte) (int, error) { return 0, nil }

func use() {
	J{}.MarshalJSON()
	_ = S{}.String()
	W{}.Write("x")
	N{}.Frobnicate()
	B{}.Write(nil)
}
`

const (
	goKinds        = "go gomod m . `m/kinds`/"
	goJSONMarshal  = "go gomod std . `encoding/json`/Marshaler#MarshalJSON()."
	goStringer     = "go gomod std . fmt/Stringer#String()."
	goIOWriter     = "go gomod std . io/Writer#Write()."
	goBisectWriter = "go gomod std . `internal/bisect`/Writer#Write()."
	goTLSHash      = "go gomod std . `crypto/tls`/transcriptHash#Write()."
)

// goKindsTree is a Go package whose methods satisfy interfaces of the standard library its
// package does not import, as the exact facts relate them (overrides edges to interface methods
// outside the workspace): MarshalJSON encoding/json's Marshaler, String fmt's Stringer, B's Write
// three writers; W's Write (another signature) and Frobnicate nothing.
func goKindsTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(tr.root, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := tr.file("kinds/kinds.go", goKindsSrc, graph.Exact)
	use := goKinds + "use()."
	for i, ty := range []struct {
		name, method string
		line         int
		overrides    []string
	}{
		{"J", "MarshalJSON", 3, []string{goJSONMarshal}},
		{"S", "String", 7, []string{goStringer}},
		{"W", "Write", 11, nil},
		{"N", "Frobnicate", 15, nil},
		{"B", "Write", 19, []string{goTLSHash, goBisectWriter, goIOWriter}},
	} {
		tsym, msym := goKinds+ty.name+"#", goKinds+ty.name+"#"+ty.method+"()."
		f.Decls = append(f.Decls,
			graph.Decl{Symbol: tsym, Kind: graph.KindType, Name: ty.name, Span: span(goKindsSrc, ty.line, ty.name, 0)},
			graph.Decl{Symbol: msym, Kind: graph.KindMethod, Name: ty.method, Parent: tsym, Span: span(goKindsSrc, ty.line+2, ty.method, 0)})
		for _, o := range ty.overrides {
			f.Refs = append(f.Refs, graph.Ref{From: msym, To: o, Rel: graph.RelOverrides, Span: span(goKindsSrc, ty.line+2, ty.method, 0)})
		}
		f.Refs = append(f.Refs, graph.Ref{From: use, To: msym, Rel: graph.RelCall, Span: span(goKindsSrc, 24+i, ty.method, 0)})
	}
	f.Decls = append(f.Decls, graph.Decl{Symbol: use, Kind: graph.KindFunction, Name: "use", Span: span(goKindsSrc, 23, "use", 0)})
	return tr, tr.graph()
}

// A method whose type satisfies an interface outside the workspace, which may call it only
// through a check at run time, is refused before any edit, the interfaces named; a method
// satisfying none (another of the same name with other parameters included) changes.
func TestPlanSignatureGoLibraryInterface(t *testing.T) {
	tests := []struct {
		name, address string
		params        []string
		refused       []string // in the refusal; nil: planned
		want          string   // a line of the file after
	}{
		{name: "MarshalJSON of a package not importing encoding/json", address: "J.MarshalJSON", params: []string{"indent string <- \"\""},
			refused: []string{"Nothing was edited: J.MarshalJSON() overrides or implements encoding/json.Marshaler.MarshalJSON(), which is outside the workspace; its parameters cannot change with it.",
				"Code there that calls it through that type would stop calling it", "\nTry: usages(address=\"J.MarshalJSON\")"}},
		{name: "String of a package not importing fmt", address: "S.String", params: []string{"verbose bool <- false"},
			refused: []string{"S.String() overrides or implements fmt.Stringer.String(), which is outside the workspace"}},
		{name: "several interfaces named, the shortest names first", address: "B.Write", params: []string{"p", "flush bool <- false"},
			refused: []string{"B.Write() overrides or implements io.Writer.Write(), internal/bisect.Writer.Write() and crypto/tls.transcriptHash.Write(), which are outside the workspace"}},
		{name: "a method matching nothing", address: "N.Frobnicate", params: []string{"n int <- 0"},
			want: "func (N) Frobnicate(n int) {}"},
		{name: "a method of the same name and other parameters", address: "W.Write", params: []string{"s", "n int <- 0"},
			want: "func (W) Write(s string, n int) {}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := goKindsTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil, callform.MCP)
			if tc.refused != nil {
				var ref *refusal
				if !errors.As(err, &ref) {
					t.Fatalf("got %v, want a refusal", err)
				}
				for _, w := range tc.refused {
					if !strings.Contains(ref.msg, w) {
						t.Errorf("refusal:\n%s\nwant it to say %q", ref.msg, w)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := sigApplied(t, tr.root, p)["kinds/kinds.go"]; !strings.Contains(got, tc.want) {
				t.Errorf("got:\n%s\nwant a line %q", got, tc.want)
			}
		})
	}
}
