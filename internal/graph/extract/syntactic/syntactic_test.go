package syntactic

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// testOptions are the options every fixture is extracted with: one Go
// module at the root, a Maven-style Java source root and an npm package
// under web/.
var testOptions = Options{
	GoModules: []GoModule{{Root: "", Path: "example.com/m"}},
	Java:      []JavaRoot{{Root: "src/main/java", Package: ids.Package{Manager: "maven", Name: "com.acme:shapes", Version: "1.0"}}},
	TS:        []TSRoot{{Root: "web", Package: ids.Package{Manager: "npm", Name: "shop-web", Version: "1.0.0"}}},
	Deadline:  10 * time.Second,
}

// fixture is a testdata file and the workspace path it is extracted at.
type fixture struct{ file, path string }

var fixtures = []fixture{
	{"go/shop/cart.go", "shop/cart.go"},
	{"go/shop/item.go", "shop/item.go"},
	{"go/cmd/main.go", "cmd/main.go"},
	{"java/com/acme/shapes/Shapes.java", "src/main/java/com/acme/shapes/Shapes.java"},
	{"java/com/acme/app/Main.java", "src/main/java/com/acme/app/Main.java"},
	{"java/com/acme/app/Helper.java", "src/main/java/com/acme/app/Helper.java"},
	{"ts/src/lib/cart.ts", "web/src/lib/cart.ts"},
	{"ts/src/lib/money.ts", "web/src/lib/money.ts"},
	{"ts/src/ui/view.tsx", "web/src/ui/view.tsx"},
	{"ts/src/ui/legacy.jsx", "web/src/ui/legacy.jsx"},
}

func readFixture(t testing.TB, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// extractorFor picks the registered extractor for a path.
func extractorFor(t testing.TB, o Options, p string) graph.Extractor {
	t.Helper()
	var r graph.Registry
	if err := Register(&r, o); err != nil {
		t.Fatal(err)
	}
	xs := r.For(p)
	if len(xs) != 1 {
		t.Fatalf("%s: %d extractors", p, len(xs))
	}
	return xs[0]
}

func extract(t testing.TB, o Options, p string, src []byte) *graph.Fragment {
	t.Helper()
	f, err := extractorFor(t, o, p).Extract(p, src)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return f
}

func extractFixture(t testing.TB, fx fixture) *graph.Fragment {
	return extract(t, testOptions, fx.path, readFixture(t, fx.file))
}

// short is a symbol without its scheme, package fields and leading
// package or module namespace(s): "Cart#Add()." for a Go method,
// "Shapes#add(+1)." for a Java one. A package itself is "<pkg>".
func short(sym string) string {
	if sym == "" || strings.HasPrefix(sym, "local ") {
		return sym
	}
	s, err := graph.ParseSymbol(sym)
	if err != nil {
		return "!" + sym
	}
	i := 0
	for i < len(s.Descriptors) && s.Descriptors[i].Kind == graph.Namespace {
		i++
	}
	if s.Scheme == ids.SchemeTS && i > 1 {
		i = 1 // a namespace inside a module stays
	}
	if i == len(s.Descriptors) {
		return "<pkg>"
	}
	full := s.String()
	rest := graph.Symbol{Scheme: "x", Descriptors: s.Descriptors[i:]}.String()
	_ = full
	return strings.TrimPrefix(rest, "x . . . ")
}

func declString(d graph.Decl) string {
	kind := string(d.Kind)
	if d.Subkind != "" {
		kind += "/" + d.Subkind
	}
	return fmt.Sprintf("%s %s %s %s %s ^%s", short(d.Symbol), kind, d.Name, d.Visibility, d.Span, short(d.Parent))
}

// globalDecls is every non-local declaration as a declString.
func globalDecls(f *graph.Fragment) []string {
	var out []string
	for _, d := range f.Decls {
		if !strings.HasPrefix(d.Symbol, "local ") {
			out = append(out, declString(d))
		}
	}
	return out
}

func mentionString(m graph.Mention) string {
	s := fmt.Sprintf("%s %s %s %s %s", short(m.From), m.Kind, m.Text, m.Rel, m.Span)
	if m.Unique {
		s += " unique"
	}
	return s
}

func refString(r graph.Ref) string {
	return fmt.Sprintf("%s -> %s %s %s", short(r.From), short(r.To), r.Rel, r.Span)
}

func contains(t *testing.T, what string, got, want []string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%s: missing %q\n got:\n  %s", what, w, strings.Join(got, "\n  "))
			return
		}
	}
}

func strs[T any](xs []T, f func(T) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

// localDeclAt is the span of the local declaration a ref at sp points to.
func localDeclAt(f *graph.Fragment, sp string) string {
	for _, r := range f.Refs {
		if r.Span.String() != sp || !strings.HasPrefix(r.To, "local ") {
			continue
		}
		for _, d := range f.Decls {
			if d.Symbol == r.To {
				return d.Span.String()
			}
		}
	}
	return ""
}

func TestGoPackagePath(t *testing.T) {
	o := Options{GoModules: []GoModule{{Root: "", Path: "example.com/root"}, {Root: "tools/gen", Path: "example.com/gen"}, {Root: "./lib/", Path: "example.com/lib"}}}
	for _, tc := range []struct{ path, mod, ip string }{
		{"main.go", "example.com/root", "example.com/root"},
		{"a/b/c.go", "example.com/root", "example.com/root/a/b"},
		{"tools/gen/main.go", "example.com/gen", "example.com/gen"},
		{"tools/gen/x/y.go", "example.com/gen", "example.com/gen/x"},
		{"tools/generator/z.go", "example.com/root", "example.com/root/tools/generator"},
		{"lib/q.go", "example.com/lib", "example.com/lib"},
	} {
		mod, ip := o.goPackage(tc.path)
		if mod != tc.mod || ip != tc.ip {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.path, mod, ip, tc.mod, tc.ip)
		}
	}
	var none Options
	for _, tc := range []struct{ path, ip string }{{"x.go", "."}, {"a/b.go", "a"}} {
		if mod, ip := none.goPackage(tc.path); mod != "" || ip != tc.ip {
			t.Errorf("no modules, %s: got (%q, %q)", tc.path, mod, ip)
		}
	}
}

func TestRegisterRulesAndVersions(t *testing.T) {
	var r graph.Registry
	if err := Register(&r, Options{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, name string }{
		{"a/b.go", "go-syntax"}, {"A.java", "java-syntax"}, {"x.ts", "ts-syntax"}, {"x.mts", "ts-syntax"},
		{"x.cts", "ts-syntax"}, {"x.d.ts", "ts-syntax"}, {"x.tsx", "tsx-syntax"}, {"x.js", "js-syntax"},
		{"x.jsx", "js-syntax"}, {"x.mjs", "js-syntax"}, {"x.cjs", "js-syntax"}, {"a/X.vue", "vue-syntax"}, {"x.py", ""},
	} {
		xs := r.For(tc.path)
		got := ""
		if len(xs) == 1 {
			got = xs[0].Name()
		}
		if got != tc.name || len(xs) > 1 {
			t.Errorf("%s: got %q (%d), want %q", tc.path, got, len(xs), tc.name)
		}
		if len(xs) == 1 && xs[0].Tier() != graph.Syntactic {
			t.Errorf("%s: tier %v", tc.path, xs[0].Tier())
		}
	}
	// Options a language reads change its version; others do not.
	base := NewGo(Options{}).Version()
	if v := NewGo(Options{GoModules: []GoModule{{Path: "x"}}}).Version(); v == base {
		t.Error("go version ignores modules")
	}
	if v := NewGo(Options{Java: []JavaRoot{{Package: ids.Package{Name: "x"}}}}).Version(); v != base {
		t.Error("go version depends on java options")
	}
	if v := NewGo(Options{Deadline: time.Second}).Version(); v == base {
		t.Error("go version ignores the deadline")
	}
	if NewJava(Options{}).Version() == NewJava(Options{Java: []JavaRoot{{Root: "src"}}}).Version() {
		t.Error("java version ignores roots")
	}
	if NewTypeScript(Options{}).Version() == NewTypeScript(Options{TS: []TSRoot{{Root: "web"}}}).Version() {
		t.Error("ts version ignores roots")
	}
}

func TestValidDeterministic(t *testing.T) {
	for _, fx := range fixtures {
		t.Run(fx.path, func(t *testing.T) {
			src := readFixture(t, fx.file)
			a := extract(t, testOptions, fx.path, src)
			b := extract(t, testOptions, fx.path, bytes.Clone(src))
			ja, err := json.Marshal(a)
			if err != nil {
				t.Fatal(err)
			}
			jb, _ := json.Marshal(b)
			if !bytes.Equal(ja, jb) {
				t.Fatal("two extractions differ")
			}
			var back graph.Fragment
			if err := json.Unmarshal(ja, &back); err != nil {
				t.Fatalf("round trip: %v", err)
			}
			if a.Files[0].Partial {
				t.Error("valid fixture marked partial")
			}
			if len(a.Decls) == 0 {
				t.Error("no declarations")
			}
		})
	}
}

func TestGoFixture(t *testing.T) {
	f := extractFixture(t, fixtures[0])
	want := []string{
		"<pkg> module/package shop  2:9-13 ^",
		"Cart# type/struct Cart public 10:6-10 ^",
		"Cart#base. field/embedded base package 11:2-6 ^Cart#",
		"Cart#Items. field Items public 12:2-7 ^Cart#",
		"Cart#owner. field owner package 13:2-7 ^Cart#",
		"Pricer# interface/interface Pricer public 17:6-12 ^",
		"Pricer#Price(). method Price public 18:2-7 ^Pricer#",
		"Limit. constant Limit public 23:7-12 ^",
		"defaultCart. variable defaultCart package 25:5-16 ^",
		"NewCart(). function NewCart public 28:6-13 ^",
		"Cart#Add(). method Add public 33:16-19 ^Cart#",
		"Cart#Total(). method Total public 42:16-21 ^Cart#",
		"helper(). function helper package 52:6-12 ^",
	}
	if got := globalDecls(f); !slices.Equal(got, want) {
		t.Errorf("declarations:\n got:\n  %s\n want:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	for _, d := range f.Decls {
		switch short(d.Symbol) {
		case "Cart#":
			if d.Doc != "Cart holds items." || d.Signature != "type Cart struct" {
				t.Errorf("Cart doc/signature: %q %q", d.Doc, d.Signature)
			}
		case "Cart#Add().":
			if d.Signature != "func (c *Cart) Add(it Item) error" {
				t.Errorf("Add signature: %q", d.Signature)
			}
		}
	}
	contains(t, "mentions", strs(f.Mentions, mentionString), []string{
		" qualified fmt import 5:3-6",
		" qualified strings import 6:7-14",
		"Cart# qualified example.com/m/shop.base inherits 11:2-6",
		"Pricer# qualified fmt.Stringer inherits 19:6-14",
		"Cart#Items. qualified example.com/m/shop.Item type 12:10-14",
		"Cart#Add(). member example.com/m/shop.Cart#Items read 34:11-16",
		"Cart#Add(). qualified fmt.Errorf call 35:14-20",
		"Cart#Add(). qualified strings.ToUpper call 35:37-44",
		"Cart#Add(). member example.com/m/shop.Cart#Items write 37:4-9",
		// it ranges over c.Items ([]Item): its type is known.
		"Cart#Total(). member example.com/m/shop.Item#Price call 45:13-18",
		"Cart#Total(). member example.com/m/shop.Item#Name write 47:12-16",
		"Cart#Total(). member example.com/m/shop.Item#Price call 48:11-16",
	})
	contains(t, "refs", strs(f.Refs, refString), []string{
		"defaultCart. -> NewCart(). call 25:19-26",
		"NewCart(). -> Cart# type 28:29-33",
		"Cart#Add(). -> Limit. read 34:21-26",
		"Cart#Total(). -> helper(). call 48:21-27",
	})
	// Lexical scope: the inner x shadows the parameter inside the block only.
	for _, tc := range []struct{ use, decl string }{
		{"53:5-6", "52:13-14"}, {"54:8-9", "52:13-14"}, {"55:10-11", "54:3-4"}, {"57:9-10", "52:13-14"},
	} {
		if got := localDeclAt(f, tc.use); got != tc.decl {
			t.Errorf("use at %s resolves to the local at %q, want %s", tc.use, got, tc.decl)
		}
	}
	// No mention for a predeclared name (len, append, nil, int).
	for _, m := range f.Mentions {
		if strings.HasSuffix(m.Text, ".len") || strings.HasSuffix(m.Text, ".append") || strings.HasSuffix(m.Text, ".int") {
			t.Errorf("mention of a predeclared name: %s", mentionString(m))
		}
	}
	main := extractFixture(t, fixtures[2])
	contains(t, "main mentions", strs(main.Mentions, mentionString), []string{
		" qualified example.com/m/shop import 6:3-21",
		"main(). qualified example.com/m/shop.Cart type 10:13-17",
		"main(). member example.com/m/shop.Cart#Add call 11:8-11",
		"main(). member example.com/m/shop.Item#Name write 11:22-26",
		"main(). member example.com/m/shop.Cart#ID call 12:27-29",
		"main(). qualified example.com/m/shop.NewCart call 13:12-19",
		"main(). name Total call 14:8-13 unique",
	})
}

func TestJavaFixture(t *testing.T) {
	f := extractFixture(t, fixtures[3])
	// Hand-checked against the ids rules: overloads numbered in source order
	// per name, constructors as `<init>`, nested types after their owner,
	// enum constants and record components as terms.
	want := []string{
		"<pkg> module/package com.acme.shapes  1:9-24 ^",
		"Shapes# type/class Shapes public 7:20-26 ^",
		"Shapes#EPSILON. constant EPSILON public 8:30-37 ^Shapes#",
		"Shapes#all. field all private 9:29-32 ^Shapes#",
		"Shapes#`<init>`(). constructor Shapes public 11:10-16 ^Shapes#",
		"Shapes#`<init>`(+1). constructor Shapes package 13:3-9 ^Shapes#",
		"Shapes#add(). method add public 19:15-18 ^Shapes#",
		"Shapes#add(+1). method add public 23:15-18 ^Shapes#",
		"Shapes#largest(). method largest public 28:30-37 ^Shapes#",
		"Shapes#Shape# interface/interface Shape public 38:20-25 ^Shapes#",
		"Shapes#Shape#area(). method area public 39:12-16 ^Shapes#Shape#",
		"Shapes#Shape#label(). method label public 41:20-25 ^Shapes#Shape#",
		"Shapes#Circle# type/record Circle public 46:17-23 ^Shapes#",
		"Shapes#Circle#r. field/component r private 46:31-32 ^Shapes#Circle#",
		"Shapes#Circle#`<init>`(). constructor/compact Circle public 47:12-18 ^Shapes#Circle#",
		"Shapes#Circle#area(). method area public 52:19-23 ^Shapes#Circle#",
		"Shapes#Square# type/class Square package 57:16-22 ^Shapes#",
		"Shapes#Square#side. field side private 58:26-30 ^Shapes#Square#",
		"Shapes#Square#`<init>`(). constructor Square package 60:5-11 ^Shapes#Square#",
		"Shapes#Square#area(). method area public 65:19-23 ^Shapes#Square#",
		"Shapes#Square#Builder# type/class Builder package 69:18-25 ^Shapes#Square#",
		"Shapes#Square#Builder#side. field side private 70:22-26 ^Shapes#Square#Builder#",
		"Shapes#Square#Builder#side(). method side package 72:15-19 ^Shapes#Square#Builder#",
		"Shapes#Square#Builder#build(). method build package 77:14-19 ^Shapes#Square#Builder#",
		"Shapes#Color# enum/enum Color package 83:8-13 ^Shapes#",
		"Shapes#Color#RED. constant/enum-constant RED public 84:5-8 ^Shapes#Color#",
		"Shapes#Color#GREEN. constant/enum-constant GREEN public 85:5-10 ^Shapes#Color#",
		"Shapes#Color#c. field c private 92:26-27 ^Shapes#Color#",
		"Shapes#Color#`<init>`(). constructor Color private 94:5-10 ^Shapes#Color#",
		"Shapes#Color#`<init>`(+1). constructor Color private 98:5-10 ^Shapes#Color#",
		"Shapes#Color#code(). method code package 102:12-16 ^Shapes#Color#",
		"Shapes#Tag# interface/annotation Tag package 107:14-17 ^Shapes#",
		"Shapes#Tag#value(). method/element value public 108:12-17 ^Shapes#Tag#",
		"Shapes#Tag#weight(). method/element weight public 110:9-15 ^Shapes#Tag#",
	}
	if got := globalDecls(f); !slices.Equal(got, want) {
		t.Errorf("declarations:\n got:\n  %s\n want:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	// The package fields come from the options.
	if !strings.HasPrefix(f.Decls[0].Symbol, "java maven com.acme:shapes 1.0 com/acme/shapes/") {
		t.Errorf("symbol %q lacks the configured package fields", f.Decls[0].Symbol)
	}
	for _, d := range f.Decls {
		switch short(d.Symbol) {
		case "Shapes#":
			if d.Doc != "Shapes groups the shape types." || !slices.Equal(d.Tags, []string{"final", "public"}) ||
				d.Signature != "public final class Shapes" {
				t.Errorf("Shapes: doc %q tags %v sig %q", d.Doc, d.Tags, d.Signature)
			}
		case "Shapes#Circle#area().":
			if !slices.Contains(d.Tags, "@Override") {
				t.Errorf("Circle.area tags %v", d.Tags)
			}
		}
	}
	contains(t, "refs", strs(f.Refs, refString), []string{
		// this() and add(first): the one overload whose arity fits.
		"Shapes#`<init>`(+1). -> Shapes#`<init>`(). call 14:5-9",
		"Shapes#`<init>`(+1). -> Shapes#add(). call 15:5-8",
		"Shapes#add(+1). -> Shapes#add(). call 25:10-13",
		// x is a T extends Shape: the call resolves on the bound.
		"Shapes#largest(). -> Shapes#Shape#area(). call 31:29-33",
		"Shapes#Circle# -> Shapes#Shape# implements 46:45-50",
		"Shapes#Square#`<init>`(). -> Shapes#Square#side. write 61:12-16",
		"Shapes#Square#Builder#build(). -> Shapes#Square#`<init>`(). call 78:20-26",
		"Shapes#Color#`<init>`(). -> Shapes#Color#`<init>`(+1). call 95:7-11",
	})
	contains(t, "mentions", strs(f.Mentions, mentionString), []string{
		" qualified java.util.ArrayList import 3:18-27",
		"Shapes#all. qualified java.util.List type 9:17-21",
		"Shapes#add(). member java.util.List#add call 20:9-12",
	})
	main := extractFixture(t, fixtures[4])
	contains(t, "main mentions", strs(main.Mentions, mentionString), []string{
		" qualified com.acme.shapes.Shapes.Circle import 4:31-37",
		"Main#main(). member com.acme.shapes.Shapes#<init> call 8:25-31",
		"Main#main(). member com.acme.shapes.Shapes.Circle#<init> call 9:20-26",
		"Main#main(). member com.acme.shapes.Shapes#add call 10:12-15",
		"Main#main(). member com.acme.shapes.Shapes.Circle#area call 11:18-22",
		"Main#main(). qualified com.acme.app.Helper reference 12:5-11",
		"Main#main(). name Helper reference 12:5-11 unique",
		"Main#main(). member com.acme.app.Helper#run call 12:12-15",
		"Main#main(). member com.acme.app.Main#greet call 13:16-21",
		"Main#main(). member com.acme.app.Main#hello call 14:5-10",
	})
	contains(t, "main refs", strs(main.Refs, refString), []string{"Main# -> Base# inherits 6:27-31"})
	// java.lang types produce nothing.
	for _, m := range main.Mentions {
		if strings.Contains(m.Text, "String") {
			t.Errorf("mention of java.lang.String: %s", mentionString(m))
		}
	}
}

func TestTSFixture(t *testing.T) {
	f := extractFixture(t, fixtures[6])
	contains(t, "declarations", globalDecls(f), []string{
		"Cart# type/class Cart public 6:14-18 ^",
		"Cart#`#secret`. property #secret private 7:3-10 ^Cart#",
		"Cart#count. property count public 8:10-15 ^Cart#",
		"Cart#items. property items private 9:11-16 ^Cart#",
		"Cart#constructor(). constructor constructor public 11:3-14 ^Cart#",
		"Cart#owner. property/parameter-property owner public 11:31-36 ^Cart#",
		"Cart#add(). method add public 15:3-6 ^Cart#",
		"Cart#total(). method total public 21:3-8 ^Cart#",
		"Cart#label. property/getter label public 29:7-12 ^Cart#",
		"Totalled# interface/interface Totalled public 34:18-26 ^",
		"Totalled#total(). method total public 35:3-8 ^Totalled#",
		"Item#price. property price public 40:3-8 ^Item#",
		"Pair# type/alias Pair public 43:13-17 ^",
		"Status# enum/enum Status public 45:13-19 ^",
		"Status#Closed. constant/enum-member Closed public 47:3-9 ^Status#",
		"Carts/ module/namespace Carts public 50:18-23 ^",
		"Carts/empty(). function empty public 51:19-24 ^Carts/",
		"makeCart. function/arrow makeCart public 56:14-22 ^",
		"internal(). function internal private 58:10-18 ^",
		"default(). function default public 66:8-15 ^",
	})
	if !strings.HasPrefix(f.Decls[0].Symbol, "ts npm shop-web 1.0.0 `src/lib/cart`/") {
		t.Errorf("symbol %q: want the package fields and the module relative to web/", f.Decls[0].Symbol)
	}
	contains(t, "mentions", strs(f.Mentions, mentionString), []string{
		" module web/src/lib/money import 2:37-44",
		" qualified src/lib/money.format import 2:10-16",
		" qualified src/lib/money.Money import 2:18-23",
		"Cart#add(). member src/lib/cart.Cart#items read 16:10-15",
		"Cart#add(). member src/lib/cart.Cart#emit call 17:10-14",
		"Cart#total(). qualified src/util.round call 26:17-22",
		// new M(…): the renamed import resolves by its exported name.
		"Cart#label. qualified src/lib/money.Money call 30:23-24",
		"Cart#label. name Money call 30:23-24 unique",
		"makeCart. member src/lib/cart.Carts#empty call 56:56-61",
		"internal(). member src/lib/cart.Cart#total call 59:15-20",
	})
	contains(t, "refs", strs(f.Refs, refString), []string{
		"Cart# -> Totalled# implements 6:51-59",
		"Carts/empty(). -> Cart# call 52:16-20",
		"default(). -> internal(). call 67:10-18",
	})
	// Bare package imports (events) anchor nothing.
	for _, m := range f.Mentions {
		if strings.Contains(m.Text, "events") || m.Text == "EventEmitter" {
			t.Errorf("mention of a bare package import: %s", mentionString(m))
		}
	}
	// Block scope: the inner n shadows the outer one.
	if got := localDeclAt(f, "62:12-13"); got != "61:11-12" {
		t.Errorf("inner n resolves to %q", got)
	}
}

func TestTSXAndJSX(t *testing.T) {
	view := extractFixture(t, fixtures[8])
	contains(t, "tsx declarations", globalDecls(view), []string{
		"CartView(). function CartView public 3:17-25 ^",
		"Panel(). function Panel private 13:10-15 ^",
		"Row. function/arrow Row private 17:7-10 ^",
	})
	contains(t, "tsx refs", strs(view.Refs, refString), []string{
		"CartView(). -> Panel(). call 6:6-11",
		"CartView(). -> Row. call 8:8-11",
	})
	contains(t, "tsx mentions", strs(view.Mentions, mentionString), []string{
		// ESM style: "./cart.js" names cart.ts.
		" module web/src/lib/cart import 1:33-47",
		" module web/src/lib/cart.js import 1:33-47",
		" qualified src/lib/cart.makeCart import 1:16-24",
		"CartView(). qualified src/lib/cart.Cart type 3:41-45",
	})
	for _, r := range view.Refs {
		if r.Span.Start.Line == 7 && r.Span.Start.Col == 8 {
			t.Errorf("an intrinsic element produced a ref: %s", refString(r))
		}
	}
	legacy := extractFixture(t, fixtures[9])
	contains(t, "jsx declarations", globalDecls(legacy), []string{
		"Legacy# type/class Legacy public 4:14-20 ^",
		"Legacy#count. property count public 5:3-8 ^Legacy#",
		"Legacy#render(). method render public 6:3-9 ^Legacy#",
		"Badge(). function Badge private 13:10-15 ^",
	})
	contains(t, "jsx mentions", strs(legacy.Mentions, mentionString), []string{
		" module web/src/ui/helpers import 2:26-35",
		"Legacy#render(). qualified src/ui/helpers.log call 8:13-16",
		"Legacy#render(). member src/ui/legacy.Legacy#count read 9:27-32",
	})
	contains(t, "jsx refs", strs(legacy.Refs, refString), []string{"Legacy#render(). -> Badge(). call 9:13-18"})
}

// damage is one way to break a file: delete the first "{" after a marker,
// insert garbage after it, or cut the file there.
type damage struct {
	name   string
	marker string
	apply  func(src []byte, at int) []byte
}

func deleteBrace(src []byte, at int) []byte {
	i := at + bytes.IndexByte(src[at:], '{')
	return append(bytes.Clone(src[:i]), src[i+1:]...)
}

func insertGarbage(src []byte, at int) []byte {
	return append(append(bytes.Clone(src[:at]), []byte(" @@ %% ]] )) \"\n")...), src[at:]...)
}

func truncate(src []byte, at int) []byte { return bytes.Clone(src[:at]) }

func TestBrokenCode(t *testing.T) {
	for _, tc := range []struct {
		fx     fixture
		dmg    string
		marker string
		want   []string // declarations (short symbols) that must survive
	}{
		{fixtures[0], "delete-brace", "func (c *Cart) Total", []string{"Cart#", "Cart#Items.", "NewCart().", "Cart#Add().", "Cart#Total().", "helper()."}},
		{fixtures[0], "garbage", "return fmt.Errorf", []string{"Cart#", "Pricer#", "NewCart().", "Cart#Add().", "Cart#Total().", "helper()."}},
		{fixtures[0], "truncate", "n := Item", []string{"Cart#", "Pricer#", "Limit.", "NewCart().", "Cart#Add().", "Cart#Total()."}},
		{fixtures[3], "delete-brace", "public void add(Shape s)", []string{"Shapes#", "Shapes#all.", "Shapes#`<init>`().", "Shapes#Shape#", "Shapes#Circle#", "Shapes#Square#Builder#build()."}},
		{fixtures[3], "garbage", "for (T x : xs)", []string{"Shapes#", "Shapes#add(+1).", "Shapes#largest().", "Shapes#Circle#area().", "Shapes#Color#"}},
		{fixtures[3], "truncate", "return Math.PI", []string{"Shapes#", "Shapes#EPSILON.", "Shapes#add().", "Shapes#add(+1).", "Shapes#Shape#", "Shapes#Circle#"}},
		{fixtures[6], "delete-brace", "add(item: Item)", []string{"Cart#", "Cart#items.", "Cart#constructor()."}},
		{fixtures[6], "garbage", "let sum = 0", []string{"Cart#", "Cart#add().", "Totalled#", "Item#", "Status#", "makeCart."}},
		{fixtures[6], "truncate", "sum += it.price", []string{"Cart#", "Cart#items.", "Cart#add()."}},
		{fixtures[9], "delete-brace", "render()", []string{"Legacy#", "Legacy#count."}},
		{fixtures[9], "truncate", "helpers.log", []string{"helpers.", "Legacy#", "Legacy#render()."}},
	} {
		t.Run(tc.fx.path+"/"+tc.dmg, func(t *testing.T) {
			src := readFixture(t, tc.fx.file)
			at := bytes.Index(src, []byte(tc.marker))
			if at < 0 {
				t.Fatalf("marker %q not found", tc.marker)
			}
			var broken []byte
			switch tc.dmg {
			case "delete-brace":
				broken = deleteBrace(src, at)
			case "garbage":
				broken = insertGarbage(src, at)
			default:
				broken = truncate(src, at)
			}
			f := extract(t, testOptions, tc.fx.path, broken)
			var got []string
			for _, d := range f.Decls {
				got = append(got, short(d.Symbol))
			}
			for _, w := range tc.want {
				if !slices.Contains(got, w) {
					t.Errorf("lost %s; have %v", w, got)
				}
			}
		})
	}
}

// brokenGo is a large Go file with a deleted brace in the middle.
func brokenGo(funcs int) []byte {
	src := wholeGo(funcs)
	mid := bytes.Index(src[len(src)/2:], []byte("{\n\tif")) + len(src)/2
	return append(bytes.Clone(src[:mid]), src[mid+1:]...)
}

// wholeGo is brokenGo's file with the brace in place.
func wholeGo(funcs int) []byte {
	var b bytes.Buffer
	b.WriteString("package big\n\nimport \"fmt\"\n\n")
	for i := range funcs {
		fmt.Fprintf(&b, "type T%d struct{ a, b int }\n\nfunc (t *T%d) M%d(x int) int {\n\tif x > %d {\n\t\tfmt.Println(t.a, x)\n\t}\n\tfor i := 0; i < x; i++ {\n\t\tt.b += i * %d\n\t}\n\treturn t.a + t.b\n}\n\n", i, i, i, i, i)
	}
	return b.Bytes()
}

// bigJava is a large valid Java class: one of 3,000 methods (490 KB) takes some 300 ms to parse
// on a 2026 desktop core, one of 1,000 some 90 ms. Valid, because a tree with a syntax error is
// partial whatever the clock (TestBrokenTreeIsPartial): only a valid file shows the deadline.
func bigJava(methods int) []byte {
	var b bytes.Buffer
	b.WriteString("package big;\n\nclass Big {\n")
	for i := range methods {
		fmt.Fprintf(&b, "  int m%d(int x) {\n    if (x > %d) {\n      System.out.println(a + x);\n    }\n    for (int i = 0; i < x; i++) {\n      b += i * %d;\n    }\n    return a + b;\n  }\n\n", i, i, i)
	}
	b.WriteString("}\n")
	return b.Bytes()
}

// The deadline bounds a tree-sitter parse (Java here; Go parses with
// go/parser, which needs none): a file too slow to parse is stopped within
// about its limit of CPU, and within its runs' wall time however busy the
// machine (maxParseRuns).
func TestDeadline(t *testing.T) {
	src := bigJava(3000)
	deadline := 20 * time.Millisecond
	o := Options{Deadline: deadline}
	x := NewJava(o)
	x.Extract("Warm.java", []byte("class W {}\n")) // load the grammar off the clock
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	start := time.Now()
	c0, cpuOK := threadCPU()
	f, err := x.Extract("big/Big.java", src)
	c1, cpuOK1 := threadCPU()
	took, used := time.Since(start), c1-c0
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	if !f.Files[0].Partial || !f.Files[0].Stopped {
		t.Errorf("a %d-byte file parsed within %v: partial %v, stopped %v", len(src), deadline, f.Files[0].Partial, f.Files[0].Stopped)
	}
	// The bounds: the limit (which covers the retry passes; the run that crosses it overshoots by
	// at most its own), the walk of the partial tree, and slack for the race detector.
	slack := 400 * time.Millisecond
	if raceEnabled {
		slack = 3 * time.Second
	}
	if cpuOK && cpuOK1 && used > 2*deadline+slack {
		t.Errorf("extract used %v of CPU, bound %v", used, 2*deadline+slack)
	}
	if bound := time.Duration(1<<maxParseRuns-1)*deadline + slack; took > bound {
		t.Errorf("extract took %v, bound %v", took, bound)
	}
	t.Logf("%d bytes, deadline %v: %v, %v of CPU, partial=%v, %d declarations", len(src), deadline, took, used, f.Files[0].Partial, len(f.Decls))
}

func TestEmptyAndOddInput(t *testing.T) {
	for _, p := range []string{"a.go", "A.java", "a.ts", "a.tsx", "a.js"} {
		for _, src := range []string{"", "\x00\xff\xfe", "}}}}", strings.Repeat("(", 2000)} {
			f := extract(t, testOptions, p, []byte(src))
			if f.Files[0].Path != p {
				t.Errorf("%s: path %q", p, f.Files[0].Path)
			}
		}
	}
}

func TestDeadlineFor(t *testing.T) {
	ms := time.Millisecond
	tests := []struct {
		name string
		o    Options
		size int
		want time.Duration
	}{
		{"default, empty", Options{}, 0, DefaultDeadline},
		{"default, 1 KiB", Options{}, 1024, DefaultDeadline + DefaultDeadlinePerKiB},
		{"default, 52 KiB", Options{}, 52 * 1024, 300*ms + 520*ms},
		{"default, capped", Options{}, 10 << 20, DefaultDeadlineMax},
		{"fixed", Options{Deadline: 20 * ms}, 1 << 20, 20 * ms},
		{"scaled", Options{Deadline: 20 * ms, DeadlinePerKiB: ms}, 10 * 1024, 30 * ms},
		{"scaled, capped", Options{Deadline: 20 * ms, DeadlinePerKiB: ms, DeadlineMax: 25 * ms}, 10 * 1024, 25 * ms},
		{"cap below base", Options{Deadline: 20 * ms, DeadlinePerKiB: ms, DeadlineMax: 5 * ms}, 10 * 1024, 20 * ms},
		{"negative step", Options{Deadline: 20 * ms, DeadlinePerKiB: -ms}, 10 * 1024, 20 * ms},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.o.DeadlineFor(tt.size); got != tt.want {
				t.Errorf("DeadlineFor(%d) = %v, want %v", tt.size, got, tt.want)
			}
		})
	}
	// The deadline options are part of the version (the cache key).
	base := NewGo(Options{Deadline: 20 * ms}).Version()
	for _, o := range []Options{{Deadline: 20 * ms, DeadlinePerKiB: ms}, {Deadline: 20 * ms, DeadlineMax: time.Second}} {
		if NewGo(o).Version() == base {
			t.Errorf("version ignores %+v", o)
		}
	}
}

// A large file that parses slowly gets more time than a small one: with a
// scaled deadline a file a fixed one cuts short completes.
func TestDeadlineScalesWithSize(t *testing.T) {
	src := bigJava(1000) // ~160 KB, ~90 ms to parse on a 2026 desktop core
	for _, tt := range []struct {
		o       Options
		partial bool
	}{
		{Options{Deadline: 20 * time.Millisecond}, true},
		{Options{Deadline: 20 * time.Millisecond, DeadlinePerKiB: time.Second}, false},
	} {
		f, err := NewJava(tt.o).Extract("big/Big.java", src)
		if err != nil {
			t.Fatal(err)
		}
		if f.Files[0].Partial != tt.partial {
			t.Errorf("%d bytes, deadline %v: partial %v, want %v", len(src), tt.o.DeadlineFor(len(src)), f.Files[0].Partial, tt.partial)
		}
	}
}

// A tree with a syntax error is partial, as a Go file with one is: error recovery can swallow
// declarations whole, and a tree whose root stops short of the source (gotreesitter's Truncated,
// which ParseStoppedEarly does not count) loses everything after it. Both fixtures are a body
// edit of A that leaves run(int)'s declaration in the text and out of the facts: unmarked, an
// edited file's declarations other files' compiler facts name were gone, not unknown (JK-FZT5Y).
func TestBrokenTreeIsPartial(t *testing.T) {
	const head = "package p;\nclass A {\n  void run() {\n    while (i < s.length()) {\n"
	const tail = "    }\n  }\n  void run(int n) {}\n}\n"
	for _, tt := range []struct {
		name, src          string
		partial, truncated bool
		runInt             bool // run(int) among the facts (run(+1) to this tier)
	}{
		{"valid", head + "      throw new E(dex, token, \"x\");\n" + tail, false, false, true},
		{"members swallowed", head + "      throw new Ex, token, \"x\");\n" + tail, true, false, false},
		{"truncated", head + "      throw new ParseExceptiondex, token, \"expected #RGB or #RRGGBB\");\n" + tail, true, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x := NewJava(Options{})
			tree, err := ts.NewParser(x.(*extractor).language()).Parse([]byte(tt.src))
			if err != nil || tree == nil {
				t.Fatalf("parse: %v", err)
			}
			truncated, stopped := tree.ParseRuntime().Truncated, tree.ParseStoppedEarly()
			tree.Release()
			if truncated != tt.truncated || stopped {
				t.Fatalf("the fixture no longer shows it: truncated %v (want %v), stopped early %v", truncated, tt.truncated, stopped)
			}
			f, err := x.Extract("p/A.java", []byte(tt.src))
			if err != nil {
				t.Fatal(err)
			}
			runInt := slices.ContainsFunc(f.Decls, func(d graph.Decl) bool { return d.Symbol == "java . . . p/A#run(+1)." })
			if runInt != tt.runInt {
				t.Fatalf("the fixture no longer shows it: run(int) among the facts %v, want %v", runInt, tt.runInt)
			}
			if f.Files[0].Partial != tt.partial {
				t.Errorf("partial %v, want %v", f.Files[0].Partial, tt.partial)
			}
		})
	}
}

// Parses never run more at once than ParseSlots, however many callers.
func TestParseSlotsBoundConcurrency(t *testing.T) {
	n := ParseSlots()
	if n < 1 || n > max(1, runtime.GOMAXPROCS(0)) {
		t.Fatalf("ParseSlots() = %d with GOMAXPROCS %d", n, runtime.GOMAXPROCS(0))
	}
	peakInFlight.Store(0)
	src := []byte(strings.Repeat("package p\n\nfunc f(x int) int { for i := 0; i < x; i++ { x += i * 2 }; return x }\n", 20))
	xs := []graph.Extractor{NewGo(Options{}), NewJava(Options{}), NewTypeScript(Options{})}
	var wg sync.WaitGroup
	for i := range 4 * n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 5 {
				xs[(i+j)%len(xs)].Extract(fmt.Sprintf("f%d.go", i), src)
			}
		}()
	}
	wg.Wait()
	if peak := peakInFlight.Load(); peak > int64(n) || peak < 1 {
		t.Errorf("peak concurrent parses %d, slots %d", peak, n)
	}
	if inFlight.Load() != 0 {
		t.Errorf("%d parses still counted in flight", inFlight.Load())
	}
}

// A use of a type as an annotation is marked so (context "annotation"), as the exact tier marks
// it; a use of the same type in a body (Tag.class, a variable's type) is not.
func TestJavaAnnotationContext(t *testing.T) {
	src := []byte(`package com.acme;

class C {
  @Tag
  void on() {}

  void body(java.lang.reflect.Method m) {
    Tag t = m.getAnnotation(Tag.class);
  }

  @interface Tag {}
}
`)
	f := extract(t, testOptions, "src/com/acme/C.java", src)
	var got []string
	for _, r := range f.Refs {
		if strings.HasSuffix(r.To, "Tag#") {
			got = append(got, fmt.Sprintf("%s %s %q", short(r.From), r.Span, r.Context))
		}
	}
	for _, m := range f.Mentions {
		if strings.HasSuffix(m.Text, "Tag") {
			got = append(got, fmt.Sprintf("%s %s %q", short(m.From), m.Span, m.Context))
		}
	}
	slices.Sort(got)
	want := []string{`C#body(). 8:29-32 ""`, `C#body(). 8:5-8 ""`, `C#on(). 4:4-7 "annotation"`}
	if !slices.Equal(got, want) {
		t.Errorf("uses of Tag:\n %s\nwant:\n %s", strings.Join(got, "\n "), strings.Join(want, "\n "))
	}
}
