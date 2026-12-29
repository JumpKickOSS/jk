package syntactic

import (
	"slices"
	"strings"
	"testing"

	ts "github.com/odvcencio/gotreesitter"
)

// at is the offset of the n-th (from 0) occurrence of word in src as a whole word.
func at(src, word string, n int) int {
	for o := 0; o+len(word) <= len(src); o++ {
		if src[o:o+len(word)] != word || o > 0 && isIdentByte(src[o-1]) || o+len(word) < len(src) && isIdentByte(src[o+len(word)]) {
			continue
		}
		if n == 0 {
			return o
		}
		n--
	}
	return -1
}

func TestSignatureSyntax(t *testing.T) {
	type want struct {
		params []string // each parameter's text, name and flags: "text|name|v|o"
		bad    bool
	}
	tests := []struct {
		name, path, src string
		decl            [2]any // word, occurrence
		params          []string
		whole, bare     bool
		uses            [][2]any
		calls           []string // per use: kind and its args' texts ("call: a | b", "value: why", "named", "doc: int")
		modifiers       string
		why             string // the declaration's refusal, when it is one
		unnamed         bool
	}{
		{name: "java one abstract method of an interface", path: "Op.java",
			src:    "interface Op {\n  int apply(int x);\n  default int twice(int x) { return apply(apply(x)); }\n  boolean equals(Object o);\n}\n",
			decl:   [2]any{"apply", 0},
			params: []string{"int x|x|-|-"}, unnamed: true,
			uses:  [][2]any{{"apply", 1}, {"apply", 2}},
			calls: []string{"call: apply(x)", "call: x"}},
		{name: "java interface of two abstract methods", path: "Two.java",
			src:    "interface Two {\n  int apply(int x);\n  int other();\n  default int z(int y) { return y; }\n}\n",
			decl:   [2]any{"apply", 0},
			params: []string{"int x|x|-|-"}, unnamed: true},
		{name: "java interface's default method", path: "Two.java",
			src:    "interface Two {\n  int apply(int x);\n  int other();\n  default int z(int y) { return y; }\n}\n",
			decl:   [2]any{"z", 0},
			params: []string{"int y|y|-|-"}},
		{name: "java method: final, annotated and varargs parameters; calls through this, super, an object, type arguments", path: "A.java",
			src: "class A extends B {\n  /** Like {@link #m(int, String...)}; see {@link A#m} and {@link #m( int ,String... )}. */\n" +
				"  public <U> void m(final int a, @Nullable final String... rest) {\n    m(a, \"x\", \"y\");\n    this.m(1);\n    super.m(2, xs);\n" +
				"    A.<Integer>m(3);\n    Outer.this.m(\n      4, // four\n      \"z\");\n    F g = A::m;\n    String s = \"m(1)\";\n  }\n}\n",
			decl:      [2]any{"m", 3},
			params:    []string{"final int a|a|-|-", "@Nullable final String... rest|rest|v|-"},
			modifiers: "final",
			uses:      [][2]any{{"m", 0}, {"m", 1}, {"m", 2}, {"m", 4}, {"m", 5}, {"m", 6}, {"m", 7}, {"m", 8}, {"m", 9}, {"m", 10}},
			calls: []string{"doc: int | String...", "named", "doc: int | String...", "call: a | \"x\" | \"y\"", "call: 1", "call: 2 | xs", "call: 3",
				"call: 4 | \"z\"", "value!: a method reference, whose functional interface fixes its parameters", "named"}},
		{name: "java interface method, a receiver parameter, a static import", path: "I.java",
			src:    "import static p.I.run;\ninterface I {\n  void run(I this, String q, int n);\n}\n",
			decl:   [2]any{"run", 1},
			params: []string{"String q|q|-|-", "int n|n|-|-"}, unnamed: true,
			uses:  [][2]any{{"run", 0}},
			calls: []string{"named"}},
		{name: "java toString overrides Object's", path: "A.java",
			src:  "class A {\n  public String toString() { return \"\"; }\n}\n",
			decl: [2]any{"toString", 0},
			why:  "it overrides java.lang.Object's toString, which is outside the workspace; its parameters cannot change with it"},
		{name: "java equals of another type is no override", path: "A.java",
			src:    "class A {\n  boolean equals(A other) { return true; }\n}\n",
			decl:   [2]any{"equals", 0},
			params: []string{"A other|other|-|-"}},
		{name: "java record's compact constructor", path: "R.java",
			src:  "record R(int a) {\n  R {\n  }\n}\n",
			decl: [2]any{"R", 1},
			why:  "it is a record's compact constructor, whose parameters are the record's components (its fields and accessors)"},
		{name: "java generated source", path: "target/generated-sources/annotations/G.java",
			src:  "class G {\n  void m(int a) {}\n}\n",
			decl: [2]any{"m", 0},
			why:  "it is declared in a generated source; change what generates it"},
		{name: "java @Generated class", path: "G.java",
			src:  "@javax.annotation.processing.Generated(\"x\")\nclass G {\n  void m(int a) {}\n}\n",
			decl: [2]any{"m", 0},
			why:  "it is declared in a generated source; change what generates it"},
		{name: "ts static method with a pattern and a rest parameter", path: "a.ts",
			src:    "class D {\n  static f(\n    { m }: Drv,\n    o: { a?: boolean; b?: string } | undefined,\n    ...xs: string[]\n  ): string { return '' }\n}\nD.f(d, undefined, a, b)\nD.f(d, { b: \"_\" }, ...parts)\nconst g = D.f\nD.f.call(null, d, undefined)\n",
			decl:   [2]any{"f", 0},
			params: []string{"{ m }: Drv||-|-", "o: { a?: boolean; b?: string } | undefined|o|-|-", "...xs: string[]|xs|v|-"},
			uses:   [][2]any{{"f", 1}, {"f", 2}, {"f", 3}, {"f", 4}},
			calls:  []string{"call: d | undefined | a | b", "call: d | { b: \"_\" } | ...parts*", "value: used as a value", "value: called through .call"}},
		{name: "ts this parameter, optional and default", path: "a.ts",
			src:    "function f(this: X, a?: number, b = 2) {}\nf(1)\nf<number>(1, 2)\nexport { f }\n",
			decl:   [2]any{"f", 0},
			params: []string{"a?: number|a|-|o", "b = 2|b|-|o"},
			uses:   [][2]any{{"f", 1}, {"f", 2}, {"f", 3}},
			calls:  []string{"call: 1", "call: 1 | 2", "named"}},
		{name: "ts overload signatures and their implementation", path: "a.ts",
			src:    "export function f(a: string): string;\nexport function f(a: number): number;\nexport function f(a: any): any { return a }\nclass C {\n  m(x: string): void;\n  m(x: any) {}\n}\nf(1)\n",
			decl:   [2]any{"f", 1},
			params: []string{"a: number|a|-|-"},
			uses:   [][2]any{{"f", 3}, {"m", 0}, {"m", 1}},
			calls:  []string{"call: 1", "named", "named"}},
		{name: "js arrow function, bare parameter", path: "a.js",
			src:    "const f = x => x\nf(1)\n",
			decl:   [2]any{"f", 0},
			params: []string{"x|x|-|-"}, whole: true, bare: true,
			uses:  [][2]any{{"f", 1}},
			calls: []string{"call: 1"}},
		{name: "ts interface method", path: "a.ts",
			src:    "interface I {\n  run(a: string, b: number): void\n}\nfunction use(i: I) { i.run('x', 1) }\n",
			decl:   [2]any{"run", 0},
			params: []string{"a: string|a|-|-", "b: number|b|-|-"},
			uses:   [][2]any{{"run", 1}},
			calls:  []string{"call: 'x' | 1"}},
		{name: "ts property of a function type; its type asked for, its call by a string", path: "a.ts",
			src:    "interface I {\n  run: (a: string, b: number) => void\n}\ntype P = Parameters<I['run']>\ntype R = ReturnType<I['run']>\ndeclare const i: I\ni['run']('x', 1)\nconst o = { 'run': go, get run() { return go } }\n",
			decl:   [2]any{"run", 0},
			params: []string{"a: string|a|-|-", "b: number|b|-|-"},
			uses:   [][2]any{{"run", 1}, {"run", 2}, {"run", 3}, {"run", 4}, {"run", 5}},
			calls:  []string{"type", "named", "call: 'x' | 1", "value: used as a value", "value: an object gives its own"}},
		{name: "go function, grouped and variadic", path: "a.go",
			src:    "package p\n\nfunc F(a, b int, xs ...string) {}\n\nfunc g() {\n\tF(1, 2, \"x\", \"y\")\n\tF(1, 2, ys...)\n\th := F\n\t_ = h\n}\n",
			decl:   [2]any{"F", 0},
			params: []string{"a int|a|-|-", "b int|b|-|-", "xs ...string|xs|v|-"}, whole: true,
			uses:  [][2]any{{"F", 1}, {"F", 2}, {"F", 3}},
			calls: []string{"call: 1 | 2 | \"x\" | \"y\"", "call: 1 | 2 | ys...*", "value: used as a value"}},
		{name: "go method and interface method", path: "a.go",
			src:    "package p\n\ntype I interface {\n\tRun(n int) error\n}\n\ntype T struct{}\n\nfunc (T) Run(n int) error { return nil }\n\nfunc g(t T) { _ = t.Run(3) }\n",
			decl:   [2]any{"Run", 0},
			params: []string{"n int|n|-|-"},
			uses:   [][2]any{{"Run", 2}},
			calls:  []string{"call: 3"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := at(tc.src, tc.decl[0].(string), tc.decl[1].(int))
			var uses []int
			for _, u := range tc.uses {
				uses = append(uses, at(tc.src, u[0].(string), u[1].(int)))
			}
			ps, cs, err := SignatureSyntax(tc.path, []byte(tc.src), []int{d}, uses)
			if err != nil {
				t.Fatal(err)
			}
			pl := ps[0]
			if tc.why != "" {
				if pl.Found || pl.Why != tc.why {
					t.Fatalf("found %v, why %q; want %q", pl.Found, pl.Why, tc.why)
				}
				return
			}
			if !pl.Found {
				t.Fatalf("no list: %s", pl.Why)
			}
			if pl.Modifiers != tc.modifiers {
				t.Errorf("modifiers %q, want %q", pl.Modifiers, tc.modifiers)
			}
			if (pl.Unnamed != "") != tc.unnamed {
				t.Errorf("unnamed %q, want %v", pl.Unnamed, tc.unnamed)
			}
			var got []string
			for _, p := range pl.Items {
				text := tc.src[p.Start:p.End]
				if p.Decl != "" {
					text = p.Decl
				}
				f := func(b bool, s string) string {
					if b {
						return s
					}
					return "-"
				}
				got = append(got, text+"|"+p.Name+"|"+f(p.Variadic, "v")+"|"+f(p.Optional, "o"))
			}
			if strings.Join(got, "\n") != strings.Join(tc.params, "\n") {
				t.Errorf("params:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.params, "\n"))
			}
			if pl.Whole != tc.whole || pl.Bare != tc.bare {
				t.Errorf("whole, bare = %v, %v", pl.Whole, pl.Bare)
			}
			if !pl.Bare && (tc.src[pl.Open-1] != '(' || tc.src[pl.Close] != ')') {
				t.Errorf("list at %d..%d: %q", pl.Open, pl.Close, tc.src[pl.Open:pl.Close])
			}
			for i, c := range cs {
				var s string
				switch c.Kind {
				case UseCall:
					var args []string
					for _, a := range c.Args {
						x := tc.src[a.Start:a.End]
						if a.Spread {
							x += "*"
						}
						args = append(args, x)
					}
					s = "call: " + strings.Join(args, " | ")
					if tc.src[c.Open-1] != '(' || tc.src[c.Close] != ')' {
						t.Errorf("use %d: argument list at %d..%d", i, c.Open, c.Close)
					}
				case UseValue:
					s = "value: " + c.Why
					if c.Fixed {
						s = "value!: " + c.Why
					}
				case UseType:
					s = "type"
				case UseDoc:
					var args []string
					for _, a := range c.Args {
						args = append(args, tc.src[a.Start:a.End])
					}
					s = "doc: " + strings.Join(args, " | ")
					if tc.src[c.Open-1] != '(' || tc.src[c.Close] != ')' {
						t.Errorf("use %d: link's list at %d..%d", i, c.Open, c.Close)
					}
				default:
					s = "named"
				}
				if s != tc.calls[i] {
					t.Errorf("use %d: %s, want %s", i, s, tc.calls[i])
				}
			}
		})
	}
}

func TestReadParam(t *testing.T) {
	tests := []struct {
		path, text string
		want       ParamDecl
		ok         bool
	}{
		{"a.ts", "alias: string[]", ParamDecl{Name: "alias", Pattern: "alias", Type: "string[]"}, true},
		{"a.ts", "buildOptions?: { shorten?: boolean; joiner?: string }", ParamDecl{Name: "buildOptions", Pattern: "buildOptions", Type: "{ shorten?: boolean; joiner?: string }"}, true},
		{"a.ts", "...xs: string[]", ParamDecl{Name: "xs", Pattern: "...xs", Type: "string[]", Variadic: true}, true},
		{"a.ts", "{ maxAliasLength }: Driver", ParamDecl{Pattern: "{ maxAliasLength }", Type: "Driver"}, true},
		{"a.js", "n = 1", ParamDecl{Name: "n", Pattern: "n"}, true},
		{"a.ts", "a: number, b: number", ParamDecl{}, false},
		{"a.go", "ctx context.Context", ParamDecl{Name: "ctx", Pattern: "ctx", Type: "context.Context"}, true},
		{"a.go", "xs ...string", ParamDecl{Name: "xs", Pattern: "xs", Type: "...string", Variadic: true}, true},
		{"a.go", "a, b int", ParamDecl{}, false},
		{"a.go", "context.Context", ParamDecl{}, false},
		{"a.java", "int x", ParamDecl{Name: "x", Pattern: "x", Type: "int"}, true},
		{"a.java", "final List<String> xs", ParamDecl{Name: "xs", Pattern: "xs", Type: "List<String>"}, true},
		{"a.java", "@Nullable String... rest", ParamDecl{Name: "rest", Pattern: "rest", Type: "String", Variadic: true}, true},
		{"a.java", "int", ParamDecl{}, false},
		{"a.java", "int a, int b", ParamDecl{}, false},
		{"a.java", "x", ParamDecl{}, false},
	}
	for _, tc := range tests {
		got, ok, err := ReadParam(tc.path, tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want || ok != tc.ok {
			t.Errorf("ReadParam(%s, %q) = %+v, %v; want %+v, %v", tc.path, tc.text, got, ok, tc.want, tc.ok)
		}
	}
}

// A stated argument is one expression of the file's language, or the spread of one: an elision
// meaning "as it is" is none, nor are two arguments.
func TestArgExpr(t *testing.T) {
	tests := []struct {
		path, text string
		want       bool
	}{
		{"a.ts", `"auto"`, true},
		{"a.ts", "[...xs]", true},
		{"a.ts", "...xs", true},
		{"a.ts", "{ a: 1 }", true},
		{"a.ts", "[]", true},
		{"a.ts", "n * 2", true},
		{"a.ts", "[...]", false},
		{"a.ts", "{...}", false},
		{"a.ts", "(...)", false},
		{"a.ts", "/* same */", false},
		{"a.ts", "a, b", false},
		{"a.ts", "...", false},
		{"a.js", "x ?? 1", true},
		{"a.go", "context.TODO()", true},
		{"a.go", "xs...", true},
		{"a.go", "...xs", true},
		{"a.go", "[]string{}", true},
		{"a.go", "[...]", false},
		{"a.go", "{...}", false},
		{"a.go", "/* same */", false},
		{"a.go", "a, b", false},
		{"a.java", `"auto"`, true},
		{"a.java", "List.of()", true},
		{"a.java", "new int[] {1}", true},
		{"a.java", "[...]", false},
		{"a.java", "{...}", false},
		{"a.java", "(...)", false},
		{"a.java", "/* same */", false},
		{"a.java", "a, b", false},
		{"a.py", "[...]", true},
		// The second review's (JK-KMJDM): every expression form is one argument, and a text that
		// closes the call and opens another is not.
		// valid, must be accepted
		{"a.go", "[]int{1, 2}", true},
		{"a.go", "map[string]int{\"a\": 1}", true},
		{"a.go", "Point{X: 1}", true},
		{"a.go", "func() int { return 1 }", true},
		{"a.go", "f[int](x)", true},
		{"a.go", "x.(string)", true},
		{"a.go", "&T{}", true},
		{"a.go", "<-ch", true},
		{"a.go", "xs...", true},
		{"a.go", "`raw ${x}`", true},
		{"a.ts", "<T>x", true},
		{"a.ts", "x as Foo<Bar>", true},
		{"a.ts", "(a, b) => a + b", true},
		{"a.ts", "`t ${x}`", true},
		{"a.ts", "{ a: 1, b }", true},
		{"a.ts", "{reason}", true},
		{"a.ts", "[1, 2]", true},
		{"a.ts", "[]", true},
		{"a.ts", "{}", true},
		{"a.ts", "c ? 1 : 2", true},
		{"a.ts", "...args", true},
		{"a.ts", "new Map<string, number>()", true},
		{"a.ts", "x!", true},
		{"a.ts", "x satisfies Foo", true},
		{"a.ts", "await f()", true},
		{"a.ts", "function () {}", true},
		{"a.tsx", "<div />", true},
		{"a.js", "{ ...o }", true},
		{"A.java", "(String) o", true},
		{"A.java", "x -> x + 1", true},
		{"A.java", "String::valueOf", true},
		{"A.java", "new int[] {1, 2}", true},
		{"A.java", "List.<String>of()", true},
		{"A.java", "c ? 1 : 2", true},
		{"A.java", "switch (k) { case 1 -> \"a\"; default -> \"b\"; }", true},
		{"A.java", "\"\"\"\n  text\n  \"\"\"", true},
		{"A.java", "new Runnable() { public void run() {} }", true},
		{"A.java", "Map.Entry.class", true},
		// invalid, must be refused
		{"a.go", "a, b", false},
		{"a.ts", "a, b", false},
		{"A.java", "a, b", false},
		{"a.ts", "a); g(b", false},
		{"A.java", "a); g(b", false},
		{"a.go", "x)(y", false},
		{"a.ts", "x)(y", false},
		{"A.java", "{1, 2}", false},
		{"a.go", "[...]", false},
		{"a.ts", "/* same */", false},
		{"a.ts", "[...]", false},
		{"a.go", "", false},
	}
	for _, tc := range tests {
		got, err := ArgExpr(tc.path, tc.text)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("ArgExpr(%s, %q) = %v; want %v", tc.path, tc.text, got, tc.want)
		}
	}
}

// A parameter written in another language's declaration form reads in the file's language's form,
// each language pair: TypeScript's and Go's on Java, Java's and TypeScript's on Go, Java's and Go's
// on TypeScript. A form that reads two ways there gives both; one that reads none, or a rest
// parameter, gives none.
func TestParamSpellings(t *testing.T) {
	tests := []struct {
		path, text string
		want       []string
	}{
		// On Go: TypeScript's "name: Type", Java's "Type name".
		{"a.go", "ctx: context.Context", []string{"ctx context.Context"}},
		{"a.go", "opts: *Options", []string{"opts *Options"}},
		{"a.go", "context.Context ctx", []string{"ctx context.Context"}},
		{"a.go", "[]string names", []string{"names []string"}},
		{"a.go", "map[string]int counts", []string{"counts map[string]int"}},
		{"a.go", "int count", []string{"count int"}}, // Go reads it too, as a parameter named int
		{"a.go", "ctx context.Context", nil},         // Go's own
		{"a.go", "List<String> xs", nil},
		{"a.go", "xs: ...string", nil},
		// On Java: TypeScript's "name: Type", Go's "name Type".
		{"a.java", "ctx: Context", []string{"Context ctx"}},
		{"a.java", "names: List<String>", []string{"List<String> names"}},
		{"a.java", "names List<String>", []string{"List<String> names"}},
		{"a.java", "ctx context.Context", []string{"context.Context ctx"}},
		{"a.java", "names: string[]", []string{"string[] names"}},
		{"a.java", "count int", []string{"int count"}},
		{"a.java", "names []string", nil},
		{"a.java", "Context ctx", []string{"ctx Context"}}, // reads both ways: the caller chooses
		// On TypeScript: Go's "name Type", Java's "Type name".
		{"a.ts", "ctx context.Context", []string{"ctx: context.Context"}},
		{"a.ts", "names string[]", []string{"names: string[]"}},
		{"a.ts", "Map<string, number> counts", []string{"counts: Map<string, number>"}},
		{"a.ts", "context.Context ctx", []string{"ctx: context.Context"}},
		{"a.ts", "Context ctx", []string{"ctx: Context", "Context: ctx"}}, // two readings
		{"a.ts", "count number", []string{"count: number"}},               // not a parameter named number
		{"a.ts", "string s", []string{"s: string"}},
		{"a.ts", "ctx: Context", nil}, // TypeScript's own
		{"a.ts", "String... xs", nil},
		// No types to spell.
		{"a.js", "ctx: Context", nil},
		{"a.txt", "ctx: Context", nil},
	}
	for _, tc := range tests {
		if got := ParamSpellings(tc.path, tc.text); !slices.Equal(got, tc.want) {
			t.Errorf("ParamSpellings(%s, %q) = %q; want %q", tc.path, tc.text, got, tc.want)
		}
	}
}

// A parse a limit cut short is an error that says so, never a list read off the partial tree
// ("no function is declared"); the seam stops every parse at once, whatever the machine's load
// (the gate's checks at load 60 cut the indexing limit's parse short).
func TestSignatureSyntaxStoppedParse(t *testing.T) {
	src := "class U {\n  static build(a: string) { return a }\n}\nU.build('x')\n"
	flag := uint32(1)
	sigParser = func(p *ts.Parser) { p.SetCancellationFlag(&flag) }
	t.Cleanup(func() { sigParser = nil })
	for _, p := range []string{"a.ts", "a.tsx", "a.js"} {
		ps, cs, err := SignatureSyntax(p, []byte(src), []int{at(src, "build", 0)}, []int{at(src, "build", 1)})
		if err == nil || !strings.Contains(err.Error(), "its parse stopped before the end of the file") || ps != nil || cs != nil {
			t.Errorf("%s: %v %v %v", p, ps, cs, err)
		}
	}
	// A parameter's name is not read off a stopped parse either.
	if _, ok, err := ReadParam("a.ts", "x: number"); ok || err == nil || !strings.Contains(err.Error(), "its parse stopped") {
		t.Errorf("ReadParam read a stopped parse: %v %v", ok, err)
	}
	// Go reads with go/parser, which no limit stops.
	if _, _, err := SignatureSyntax("a.go", []byte("package p\n\nfunc F(a int) {}\n"), []int{at("package p\n\nfunc F(a int) {}\n", "F", 0)}, nil); err != nil {
		t.Errorf("go: %v", err)
	}
}

func TestRestLists(t *testing.T) {
	lists := []struct {
		path, typ string
		args      []string
		want      string
	}{
		{"a.ts", "string[]", []string{`"a"`, "b"}, `["a", b]`},
		{"a.js", "", nil, "[]"},
		{"a.ts", "string[]", []string{"...xs"}, "[...xs]"},
		{"a.go", "...string", []string{`"a"`, "b"}, `[]string{"a", b}`},
		{"a.go", "...string", nil, "[]string{}"},
		{"a.go", "...string", []string{"xs..."}, "xs"},
		{"a.go", "...string", []string{"a", "xs..."}, ""},
		{"a.go", "[]string", []string{"a"}, ""},
		{"a.txt", "x", []string{"a"}, ""},
		{"A.java", "String", []string{`"a"`, "b"}, `new String[] {"a", b}`},
		{"A.java", "String...", nil, "new String[0]"},
		{"A.java", "int", []string{"n"}, "new int[] {n}"},
		{"A.java", "Object", []string{`"a"`}, `new Object[] {"a"}`},
		{"A.java", "Object", []string{"args"}, ""}, // args may be the Object[] itself
		{"A.java", "String", []string{"null"}, ""}, // a null array, or one null
		{"A.java", "T", []string{"a", "b"}, ""},    // no array of a type variable is written
		{"A.java", "List<String>", []string{"a", "b"}, ""},
	}
	for _, tc := range lists {
		if got := ListOf(tc.path, tc.typ, tc.args); got != tc.want {
			t.Errorf("ListOf(%q, %q, %q) = %q, want %q", tc.path, tc.typ, tc.args, got, tc.want)
		}
	}
	params := []struct{ path, decl, want string }{
		{"a.ts", "...alias: string[]", "alias: string[]"},
		{"a.js", "...alias", "alias"},
		{"a.go", "parts ...string", "parts []string"},
		{"a.ts", "alias: string[]", ""},
		{"a.txt", "...x", ""},
		{"A.java", "final String... parts", "final String[] parts"},
	}
	for _, tc := range params {
		if got := ListParam(tc.path, tc.decl); got != tc.want {
			t.Errorf("ListParam(%q, %q) = %q, want %q", tc.path, tc.decl, got, tc.want)
		}
	}
	for path, want := range map[string]string{"a.ts": "...xs", "a.go": "xs...", "A.java": "xs", "a.txt": ""} {
		if got := SpreadOf(path, "xs"); got != want {
			t.Errorf("SpreadOf(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestDocType(t *testing.T) {
	tests := []struct {
		path, typ string
		variadic  bool
		want      string
	}{
		{"A.java", "Map<String, List<Integer>>", false, "Map"},
		{"A.java", "int[]", false, "int[]"},
		{"A.java", "String", true, "String..."},
		{"A.java", "java.util.List<T>", false, "java.util.List"},
		{"a.go", "string", false, ""},
	}
	for _, tc := range tests {
		if got := DocType(tc.path, tc.typ, tc.variadic); got != tc.want {
			t.Errorf("DocType(%q, %q, %v) = %q, want %q", tc.path, tc.typ, tc.variadic, got, tc.want)
		}
	}
}
