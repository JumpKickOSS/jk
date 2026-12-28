package gograph

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// extractTree extracts the module (or modules) of tree, by workspace-relative path.
func extractTree(t *testing.T, tree map[string]string, platforms ...string) (*Member, []string, *Result) {
	t.Helper()
	goBin := needGo(t)
	root := t.TempDir()
	var files []string
	for p, body := range tree {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, ".go") {
			files = append(files, p)
		}
	}
	slices.Sort(files)
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: append([]string{}, platforms...)}
	res, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	return m, files, res
}

// overridesOf is, by method, what each overrides, both without their module's prefix.
func overridesOf(res *Result) map[string][]string {
	short := func(id string) string {
		s, err := graph.ParseSymbol(id)
		if err != nil {
			return id
		}
		return s.Qualified()
	}
	out := map[string][]string{}
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelOverrides {
				out[short(r.From)] = append(out[short(r.From)], short(r.To))
			}
		}
	}
	return out
}

const satisfyHeader = "package p\n\n"

// A method that satisfies an interface is related to it however the interface is written, and one
// that cannot is not.
func TestSatisfiedInterfaces(t *testing.T) {
	tests := []struct {
		name, src string
		method    string   // of package p
		want      []string // among what it overrides
		none      bool     // it overrides nothing
	}{
		{name: "a generic interface a type assertion names", src: `
type Copier[T any] interface{ Copy() T }
type Lid struct{ N int }
func (l Lid) Copy() Lid { return l }
func Dyn[T any](x T) T {
	if c, ok := any(x).(Copier[T]); ok { return c.Copy() }
	return x
}
var _ = Dyn(Lid{})`, method: "Lid.Copy", want: []string{"p.Copier.Copy"}},
		{name: "through a pointer receiver", src: `
type Copier[T any] interface{ Copy() T }
type Lid struct{ N int }
func (l *Lid) Copy() *Lid { return l }`, method: "Lid.Copy", want: []string{"p.Copier.Copy"}},
		{name: "a constraint that names its own parameter", src: `
type Ordered[T any] interface{ Compare(T) int }
type V struct{}
func (V) Compare(o V) int { return 0 }
func Max[T Ordered[T]](a, b T) T { return a }`, method: "V.Compare", want: []string{"p.Ordered.Compare"}},
		{name: "one parameter is one type in every method", src: `
type Codec[T any] interface{ Enc(T) []byte; Dec([]byte) T }
type Good struct{}
func (Good) Enc(int) []byte { return nil }
func (Good) Dec([]byte) int { return 0 }
type Bad struct{}
func (Bad) Enc(int) []byte { return nil }
func (Bad) Dec([]byte) string { return "" }`, method: "Bad.Enc", none: true},
		{name: "and is found where it is", src: `
type Codec[T any] interface{ Enc(T) []byte; Dec([]byte) T }
type Good struct{}
func (Good) Enc(int) []byte { return nil }
func (Good) Dec([]byte) int { return 0 }`, method: "Good.Dec", want: []string{"p.Codec.Dec"}},
		{name: "another shape", src: `
type Lister[T any] interface{ List() []T }
type L struct{}
func (L) List() map[string]int { return nil }`, method: "L.List", none: true},
		{name: "a generic interface embedded in another", src: `
type Copier[T any] interface{ Copy() T }
type Both[K comparable, V any] interface{ Copier[V]; Key() K }
type B struct{}
func (B) Copy() B { return B{} }
func (B) Key() string { return "" }`, method: "B.Copy", want: []string{"p.Copier.Copy"}},
		{name: "an instance embedded in a plain one", src: `
type Copier[T any] interface{ Copy() T }
type BC interface{ Copier[B]; Key() string }
type B struct{}
func (B) Copy() B { return B{} }
func (B) Key() string { return "" }`, method: "B.Key", want: []string{"p.BC.Key"}},
		{name: "an alias of an instance", src: `
type Copier[T any] interface{ Copy() T }
type BoxCopier = Copier[Box]
type Box struct{}
func (Box) Copy() Box { return Box{} }
func Use(c BoxCopier) Box { return c.Copy() }`, method: "Box.Copy", want: []string{"p.Copier.Copy"}},
		{name: "a constraint with a type set and a method", src: `
type IDs interface{ ~int | ~string; ID() string }
type N int
func (N) ID() string { return "" }`, method: "N.ID", want: []string{"p.IDs.ID"}},
		{name: "a type outside the set", src: `
type IDs interface{ ~int | ~string; ID() string }
type S struct{}
func (S) ID() string { return "" }`, method: "S.ID", none: true},
		{name: "a constraint for a pointer to its parameter", src: `
type Setter[T any] interface{ *T; Set(string) }
type S struct{}
func (*S) Set(string) {}
func New[T any, P Setter[T]](s string) T { var t T; P(&t).Set(s); return t }
var _ = New[S]("")`, method: "S.Set", want: []string{"p.Setter.Set"}},
		{name: "comparable with a method", src: `
type Key interface{ comparable; Hash() int }
type S struct{}
func (S) Hash() int { return 0 }`, method: "S.Hash", want: []string{"p.Key.Hash"}},
		{name: "a generic type and a plain interface", src: `
type Lener interface{ Len2() int }
type Stack[T any] struct{ s []T }
func (s *Stack[T]) Len2() int { return len(s.s) }`, method: "Stack.Len2", want: []string{"p.Lener.Len2"}},
		{name: "a generic type and a generic interface", src: `
type Getter[T any] interface{ Get() T }
type Box[V any] struct{ v V }
func (b Box[V]) Get() V { return b.v }`, method: "Box.Get", want: []string{"p.Getter.Get"}},
		{name: "an interface written in an assertion", src: `
type Lid struct{}
func (Lid) Label() string { return "" }
func Name(x any) string {
	if n, ok := x.(interface{ Label() string }); ok { return n.Label() }
	return ""
}`, method: "Lid.Label", want: []string{"p.Name.interface.Label"}},
		{name: "a generic one written in an assertion", src: `
type Lid struct{}
func (Lid) Copy() Lid { return Lid{} }
func Dyn[T any](x T) T {
	if n, ok := any(x).(interface{ Copy() T }); ok { return n.Copy() }
	return x
}`, method: "Lid.Copy", want: []string{"p.Dyn.interface.Copy"}},
		{name: "one a function declares", src: `
type Lid struct{}
func (Lid) Label() string { return "" }
func Name(x any) string {
	type namer interface{ Label() string }
	if n, ok := x.(namer); ok { return n.Label() }
	return ""
}`, method: "Lid.Label", want: []string{"p.Name.namer.Label"}},
		{name: "the second a switch writes, in a function of no name", src: `
type Lid struct{}
func (Lid) Label() string { return "" }
func init() {
	switch x := any(Lid{}).(type) {
	case interface{ Other() }: x.Other()
	case interface{ Label() string }: _ = x.Label()
	}
}`, method: "Lid.Label", want: []string{"p.p.go interface2.Label"}},
		{name: "a parameter's, a field's, a constraint's", src: `
type Lid struct{}
func (Lid) Label() string { return "" }
type H struct{ L interface{ Label() string } }
func F(l interface{ Label() string }) {}
func G[T interface{ Label() string }](t T) string { return t.Label() }`, method: "Lid.Label",
			want: []string{"p.F.interface.Label", "p.G.interface.Label", "p.H.L.interface.Label"}},
		{name: "an unexported method", src: `
type sealed interface{ seal() }
type T struct{}
func (T) seal() {}`, method: "T.seal", want: []string{"p.sealed.seal"}},
		{name: "error, of no package", src: `
type E struct{}
func (E) Error() string { return "" }`, method: "E.Error", want: []string{"builtin.error.Error"}},
		{name: "byte and uint8 are one type", src: `
type W interface{ Put([]byte, rune) }
type T struct{}
func (T) Put([]uint8, int32) {}`, method: "T.Put", want: []string{"p.W.Put"}},
	}
	tree := map[string]string{"go.mod": "module example.com/s\n\ngo 1.24\n"}
	for i, tc := range tests {
		tree["c"+string(rune('a'+i))+"/p.go"] = satisfyHeader + strings.TrimPrefix(tc.src, "\n") + "\n"
	}
	_, _, res := extractTree(t, tree)
	got := overridesOf(res)
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pkg := "example.com/s/c" + string(rune('a'+i)) + "."
			var in []string // of its own package, and the universe
			for _, to := range got[pkg+tc.method] {
				if s, ok := strings.CutPrefix(to, pkg); ok {
					in = append(in, "p."+s)
				} else if strings.HasPrefix(to, "builtin.") {
					in = append(in, to)
				}
			}
			if tc.none && len(in) > 0 {
				t.Errorf("%s overrides %v, want nothing", tc.method, in)
			}
			for _, w := range tc.want {
				if !slices.Contains(in, w) {
					t.Errorf("%s overrides %v, want %s among them", tc.method, in, w)
				}
			}
		})
	}
	// A call through an interface written in place is a use of its method.
	calls := 0
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelCall && strings.HasSuffix(r.To, "/Name().interface#Label().") {
				calls++
			}
		}
	}
	if calls != 1 {
		t.Errorf("%d calls of Name's interface's Label, want 1", calls)
	}
}

// What a type satisfies does not depend on where the two are declared: another package neither
// imports, another module of the member, a file of another platform; and a method a type of
// another package gains by embedding is the one called.
func TestSatisfiedAcrossPackages(t *testing.T) {
	other := "windows"
	if runtime.GOOS == other {
		other = "linux"
	}
	m, files, res := extractTree(t, map[string]string{
		"go.mod":                   "module example.com/m\n\ngo 1.24\n",
		"kinds/k.go":               "package kinds\n\ntype K struct{}\n\nfunc (K) Copy() K { return K{} }\nfunc (K) Label() string { return \"\" }\nfunc (K) Plat() int { return 0 }\nfunc (K) Far() int8 { return 0 }\n\ntype Base struct{}\n\nfunc (Base) Run2(int) {}\n",
		"copier/c.go":              "package copier\n\ntype Copier[T any] interface{ Copy() T }\n",
		"label/l.go":               "package label\n\nvar V interface{ Label() string }\n",
		"label/use.go":             "package label\n\nfunc Of(x any) string { return x.(interface{ Label() string }).Label() }\n",
		"app/a.go":                 "package app\n\nimport (\n\t\"example.com/m/kinds\"\n\t\"example.com/m/label\"\n)\n\ntype D struct{ kinds.Base }\n\ntype runner interface{ Run2(int) }\n\nvar _ runner = D{}\n\nfunc L() string { return label.V.Label() }\n",
		"kinds/p_" + other + ".go": "package kinds\n\ntype plat interface{ Plat() int }\n\ntype W struct{}\n\nfunc (W) Copy() W { return W{} }\nfunc (W) String() string { return \"\" }\n\nfunc F(x any) int { return x.(plat).Plat() }\n",
		"sub/go.mod":               "module example.com/sub\n\ngo 1.24\n\nrequire example.com/m v0.0.0\n\nreplace example.com/m => ../\n",
		"sub/s.go":                 "package sub\n\nimport \"example.com/m/kinds\"\n\ntype far interface{ Far() int8 }\n\nfunc F(x any) int8 { return x.(far).Far() }\n\nvar _ = F(kinds.K{})\n",
		"apart/go.mod":             "module example.com/apart\n\ngo 1.24\n",
		"apart/a.go":               "package apart\n\ntype label interface{ Label() string }\n\nvar _ label\n",
	}, other)
	got := overridesOf(res)
	for _, tc := range []struct{ method, to string }{
		{"example.com/m/kinds.K.Copy", "example.com/m/copier.Copier.Copy"},
		{"example.com/m/kinds.K.Label", "example.com/m/label.Of.interface.Label"},
		{"example.com/m/kinds.K.Label", "example.com/m/label.V.interface.Label"},
		{"example.com/m/kinds.K.Plat", "example.com/m/kinds.plat.Plat"},
		{"example.com/m/kinds.K.Far", "example.com/sub.far.Far"},
		{"example.com/m/kinds.Base.Run2", "example.com/m/app.runner.Run2"},
		{"example.com/m/kinds.W.Copy", "example.com/m/copier.Copier.Copy"},
	} {
		if !slices.Contains(got[tc.method], tc.to) {
			t.Errorf("%s overrides %v, want %s among them", tc.method, got[tc.method], tc.to)
		}
	}
	for _, to := range got["example.com/m/kinds.K.Label"] {
		if strings.HasPrefix(to, "example.com/apart.") {
			t.Errorf("K.Label overrides %s, of a module no program has with it", to)
		}
	}
	// A call through a variable of another package whose type is written in place.
	calls := 0
	for _, f := range res.Fragments {
		calls += countRefs(f, "go gomod example.com/m . `example.com/m/app`/L().", "go gomod example.com/m . `example.com/m/label`/V.interface#Label().", graph.RelCall)
	}
	if calls != 1 {
		t.Errorf("%d calls of V's Label from another package, want 1", calls)
	}
	again, err := m.Extract(context.Background(), files)
	if err != nil {
		t.Fatal(err)
	}
	if !equalFacts(byFile(t, res.Fragments), byFile(t, again.Fragments)) {
		t.Error("a cached answer differs")
	}
}

// A go.work's modules are members of their own: a type of one satisfies an interface that a module
// depending on it declares, which only that module's facts can tell; what the type's own module
// depends on is told there alone.
func TestSatisfiedAcrossMembers(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	for p, src := range map[string]string{
		"go.work":      "go 1.24\n\nuse (\n\t./lib\n\t./app\n\t./far\n)\n",
		"far/go.mod":   "module example.com/far\n\ngo 1.24\n",
		"far/far.go":   "package far\n\ntype Shutter interface{ Shut() error }\n",
		"lib/go.mod":   "module example.com/lib\n\ngo 1.24\n",
		"lib/lib.go":   "package lib\n\ntype Box struct{}\n\nfunc (Box) Shut() error { return nil }\n\ntype pin struct{}\n\nfunc (*pin) Shut() error { return nil }\n\nfunc Pin() *pin { return &pin{} }\n\ntype own interface{ Shut() error }\n\nvar _ own = Box{}\n",
		"app/go.mod":   "module example.com/app\n\ngo 1.24\n\nrequire (\n\texample.com/far v0.0.0\n\texample.com/lib v0.0.0\n)\n",
		"app/app.go":   "package app\n\nimport (\n\t\"example.com/far\"\n\t\"example.com/lib\"\n)\n\nvar _ far.Shutter\n\ntype shutter interface{ Shut() error }\n\nfunc Shut(x any) error { return x.(shutter).Shut() }\n\nvar _ = Shut(lib.Pin())\n",
		"app/unmet.go": "package app\n\ntype unmet interface{ Shut() int }\n\nvar _ unmet\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &Member{GoBin: goBin, Env: []string{"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK="}, Root: root, Dir: filepath.Join(root, "app"), Platforms: []string{}}
	res, err := m.Extract(context.Background(), []string{"app/app.go", "app/unmet.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	got := overridesOf(res)
	want := []string{"example.com/app.shutter.Shut", "example.com/far.Shutter.Shut"}
	for _, to := range got {
		slices.Sort(to)
	}
	if len(got) != 2 || !slices.Equal(got["example.com/lib.Box.Shut"], want) || !slices.Equal(got["example.com/lib.pin.Shut"], want) {
		t.Errorf("overrides %v", got)
	}
	for _, f := range res.Fragments {
		if err := f.Validate(); err != nil {
			t.Error(err)
		}
	}
}

// A dependency go list could not compile has no export data: the diagnostic says why, in the go
// command's words.
func TestMissingExportDataSaysWhy(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	for p, src := range map[string]string{
		"go.work":      "go 1.24\n\nuse (\n\t./app\n\t./mid\n\t./far\n)\n",
		"far/go.mod":   "module example.com/far\n\ngo 1.24\n",
		"far/far.go":   "package far\n\nfunc F() { x := 1 }\n",
		"mid/go.mod":   "module example.com/mid\n\ngo 1.24\n",
		"mid/mid.go":   "package mid\n\nimport \"example.com/far\"\n\nvar M = far.F\n",
		"app/go.mod":   "module example.com/app\n\ngo 1.24\n",
		"app/app.go":   "package app\n\nimport \"example.com/far\"\n\nvar _ = far.F\n",
		"app/b/app.go": "package b\n\nimport \"example.com/mid\"\n\nvar _ = mid.M\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := &Member{GoBin: goBin, Env: []string{"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local", "GOWORK="}, Root: root, Dir: filepath.Join(root, "app"), Platforms: []string{}}
	res, err := m.Extract(context.Background(), []string{"app/app.go", "app/b/app.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"example.com/far", "example.com/mid"} {
		if !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool {
			return strings.Contains(d.Message, "no export data for "+pkg) && strings.Contains(d.Message, "declared and not used: x")
		}) {
			t.Errorf("no reason for %s in %+v", pkg, res.Diagnostics)
		}
	}
}

func TestUnify(t *testing.T) {
	tests := []struct {
		x, y string
		want bool
	}{
		{"int", "int", true},
		{"int", "string", false},
		{"$0", "(map string ([] int))", true},
		{"(map $0 $0)", "(map string int)", false},
		{"(map $0 $0)", "(map string string)", true},
		{"$0", "([] $0)", true}, // two parameters: each side numbers its own
		{`(struct A int "json:\"a) b\"")`, `(struct A $0 "json:\"a) b\"")`, true},
		{"(func (in $0) (out $0))", "(func (in $0) (out ([] $0)))", false}, // $0 would hold itself
	}
	for _, tc := range tests {
		x, restX := readTerm(tc.x, 0)
		y, restY := readTerm(tc.y, ifaceVars)
		if restX != "" || restY != "" {
			t.Errorf("%s, %s: unread %q %q", tc.x, tc.y, restX, restY)
		}
		if got := (binding{}).unify(x, y); got != tc.want {
			t.Errorf("unify(%s, %s) = %v, want %v", tc.x, tc.y, got, tc.want)
		}
	}
}
