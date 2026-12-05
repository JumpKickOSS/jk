package graph

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestSymbolRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		display   string
		qualified string
	}{
		{"type", "jvm maven com.acme:shop 1.0 com/acme/Shop#", "Shop", "com.acme.Shop"},
		{"nested type", "jvm maven com.acme:shop 1.0 com/acme/Shop#Cart#", "Shop.Cart", "com.acme.Shop.Cart"},
		{"method", "jvm maven com.acme:shop 1.0 com/acme/Shop#total().", "Shop.total()", "com.acme.Shop.total"},
		{"overload", "jvm maven com.acme:shop 1.0 com/acme/Shop#total(+1).", "Shop.total(+1)", "com.acme.Shop.total"},
		{"escaped disambiguator", "jvm maven com.acme:shop 1.0 com/acme/Shop#total(`(Ljava/lang/String;)I`).", "Shop.total((Ljava/lang/String;)I)", "com.acme.Shop.total"},
		{"field", "jvm . . . com/acme/Shop#items.", "Shop.items", "com.acme.Shop.items"},
		{"function in namespace", "go gomod std . fmt/Println().", "fmt.Println()", "fmt.Println"},
		{"escaped namespace", "go gomod example.com/m v1.2.0 `example.com/m/pkg`/Foo#Bar().", "Foo.Bar()", "example.com/m/pkg.Foo.Bar"},
		{"space in package", "npm npm @scope/my  pkg 1.0.0 src/`index.ts`/greet().", "index.ts.greet()", "src.index.ts.greet"},
		{"type parameter and parameter", "ts npm p 1 m/f().[T](x)", "m.f()[T](x)", "m.f"},
		{"meta and macro", "rust cargo c 1 a/b:m!", "a.b.m", "a.b.m"},
		{"backtick in name", "x . . . `a``b`#", "a`b", "a`b"},
		{"local", "local 12", "local 12", "12"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := ParseSymbol(tt.text)
			if err != nil {
				t.Fatalf("ParseSymbol(%q): %v", tt.text, err)
			}
			if got := s.String(); got != tt.text {
				t.Errorf("String() = %q, want %q", got, tt.text)
			}
			if err := s.Validate(); err != nil {
				t.Errorf("Validate: %v", err)
			}
			if got := s.Display(); got != tt.display {
				t.Errorf("Display() = %q, want %q", got, tt.display)
			}
			if got := s.Qualified(); got != tt.qualified {
				t.Errorf("Qualified() = %q, want %q", got, tt.qualified)
			}
			if TypeOf(tt.text) != SymbolNode {
				t.Errorf("TypeOf(%q) = %v", tt.text, TypeOf(tt.text))
			}
		})
	}
}

func TestSymbolFields(t *testing.T) {
	s := MustParseSymbol("npm npm @scope/my  pkg . src/`index.ts`/greet(+2).")
	if s.Scheme != "npm" || s.Manager != "npm" || s.Package != "@scope/my pkg" || s.Version != "" {
		t.Fatalf("package fields: %+v", s)
	}
	if len(s.Descriptors) != 3 || s.Descriptors[1].Name != "index.ts" || s.Descriptors[2].Disambiguator != "+2" {
		t.Fatalf("descriptors: %+v", s.Descriptors)
	}
	owner, ok := s.Owner()
	if !ok || owner.String() != "npm npm @scope/my  pkg . src/`index.ts`/" {
		t.Errorf("Owner() = %q, %v", owner, ok)
	}
	if s.Name() != "greet" {
		t.Errorf("Name() = %q", s.Name())
	}
	child := owner.Child(Descriptor{Kind: Method, Name: "greet", Disambiguator: "+2"})
	if child.String() != s.String() {
		t.Errorf("Child = %q", child)
	}
	if &child.Descriptors[0] == &owner.Descriptors[0] {
		t.Error("Child shares its owner's descriptors")
	}
}

// Two languages declaring one name, and two overloads, are distinct ids.
func TestSymbolsDistinguishLanguagesAndOverloads(t *testing.T) {
	a := Symbol{Scheme: "java", Descriptors: []Descriptor{{Namespace, "shop", ""}, {Type, "Cart", ""}}}
	b := a
	b.Scheme = "kotlin"
	if a.String() == b.String() {
		t.Error("schemes collapse")
	}
	m1 := a.Child(Descriptor{Kind: Method, Name: "add", Disambiguator: "+1"})
	m2 := a.Child(Descriptor{Kind: Method, Name: "add", Disambiguator: "+2"})
	if m1.String() == m2.String() || m1.Qualified() != m2.Qualified() {
		t.Errorf("overloads: %q %q", m1, m2)
	}
}

func TestParseSymbolRejects(t *testing.T) {
	for _, text := range []string{
		"",
		"java",
		"java maven p 1",
		"java maven p 1 ",
		"Java maven p 1 a#",
		"local maven p 1 a#",
		"j:x maven p 1 a#",
		"java maven p 1 a",
		"java maven p 1 a#b",
		"java maven p 1 `unterminated#",
		"java maven p 1 ``#",
		"java maven p 1 a(b",
		"java maven p 1 a(b)",
		"java maven p 1 [T",
		"java maven p 1 a%#",
		"local ",
		"local a b",
	} {
		if s, err := ParseSymbol(text); err == nil {
			t.Errorf("ParseSymbol(%q) = %+v, want an error", text, s)
		}
	}
}

func TestEscapeName(t *testing.T) {
	for in, want := range map[string]string{
		"plain_1$+-": "plain_1$+-",
		"a b":        "`a b`",
		"a`b":        "`a``b`",
		"émile":      "`émile`",
		"<init>":     "`<init>`",
	} {
		if got := EscapeName(in); got != want {
			t.Errorf("EscapeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSymbolValidate(t *testing.T) {
	for name, s := range map[string]Symbol{
		"no scheme":     {Descriptors: []Descriptor{{Type, "A", ""}}},
		"no descriptor": {Scheme: "go"},
		"empty name":    {Scheme: "go", Descriptors: []Descriptor{{Type, "", ""}}},
		"no kind":       {Scheme: "go", Descriptors: []Descriptor{{0, "A", ""}}},
		"misplaced dis": {Scheme: "go", Descriptors: []Descriptor{{Type, "A", "x"}}},
		"bad local":     {Local: "a b"},
	} {
		if err := s.Validate(); err == nil {
			t.Errorf("%s: Validate passed %+v", name, s)
		}
	}
}

func TestTypeOf(t *testing.T) {
	for id, want := range map[string]NodeType{
		"file:src/a.go":              FileNode,
		"config:server.port":         AnchorNode,
		"ci.job:build":               AnchorNode,
		"route:GET /a b":             AnchorNode,
		"go gomod m v1 a/B#":         SymbolNode,
		"go gomod m v1 a/B#meta:x:y": SymbolNode,
		"Type:member":                0,
		"plain":                      0,
	} {
		if got := TypeOf(id); got != want {
			t.Errorf("TypeOf(%q) = %v, want %v", id, got, want)
		}
	}
	if p, ok := PathOfFileID(FileID("a/b c.txt")); !ok || p != "a/b c.txt" {
		t.Errorf("PathOfFileID = %q %v", p, ok)
	}
	if strings.Contains(FileID("x"), " ") {
		t.Error("file id has a space")
	}
}

// Checking a symbol (every fragment put is checked) allocates nothing, and agrees with ParseSymbol.
func TestCheckSymbol(t *testing.T) {
	for _, text := range []string{"java maven cc.jumpkick:jk-core 0.1 cc/jumpkick/core/Store#putBytes(`(Ljava/lang/String;[B)V`).",
		"go gomod std . fmt/Println().", "local 12", "ts npm p 1 m/f().[T](x)"} {
		if n := testing.AllocsPerRun(100, func() { _ = checkSymbol(text) }); n != 0 {
			t.Errorf("checking %q: %v allocations", text, n)
		}
	}
	for _, text := range []string{"jvm maven com.acme:shop 1.0 com/acme/Shop#total(+1).", "npm npm @scope/my  pkg 1.0.0 src/`index.ts`/greet().",
		"x . . . `a``b`#", "rust cargo c 1 a/b:m!", "", "java maven p 1 ", "java maven p 1  ", "java maven p 1 a", "Java maven p 1 a#",
		"java maven p 1 `unterminated#", "java maven p 1 a(b)", "local a b", "java maven  p  1 a#", "j  m p 1 a#", "x . . . ``#", "x . . . `a`", "x . . . `a`#", "x . . . `a``#"} {
		_, err := ParseSymbol(text)
		if got := checkSymbol(text); (got == nil) != (err == nil) {
			t.Errorf("checkSymbol(%q) = %v, ParseSymbol's error %v", text, got, err)
		}
	}
	if s := MustParseSymbol("npm npm @scope/my  pkg 1.0.0 src/`index.ts`/greet()."); s.Package != "@scope/my pkg" || s.Version != "1.0.0" {
		t.Errorf("a package field with a literal space: %+v", s)
	}
}

// Validating a fragment allocates nothing, though it names its symbols many times (a Put
// validates on the linker's one goroutine, the first index's critical path).
func TestValidateAllocatesNothing(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector drops pooled sets")
	}
	f := benchFragment(rand.New(rand.NewPCG(1, 2)), 7, 0)
	if n := testing.AllocsPerRun(50, func() {
		if err := f.Validate(); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Errorf("Validate: %v allocations", n)
	}
}
