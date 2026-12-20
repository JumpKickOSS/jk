package syntactic

import (
	"slices"
	"strings"
	"testing"
)

// What a call sees inside the functions around it: their parameters and receiver, the variables
// declared before it in its blocks (Go: before it everywhere; TypeScript: before it in its own
// function, anywhere outside), the function it is in, and whether a literal inside that holds it.
func TestCallScope(t *testing.T) {
	tests := []struct {
		name, path, src string
		use             [2]any   // the called name and its occurrence
		scope           []string // "name:type", outermost first
		encl            string   // the word the enclosing declaration's name is ("" for none)
		inLit           bool
	}{
		{name: "go method: receiver, parameters, results, variables before the call", path: "a.go",
			src:   "package p\n\nfunc (s *S) Run(c context.Context, n int) (err error) {\n\tx := 1\n\tvar y Y\n\tf(x)\n\tz := 2\n\t_ = z\n}\n",
			use:   [2]any{"f", 0},
			scope: []string{"s:*S", "c:context.Context", "n:int", "err:error", "x:", "y:Y"}, encl: "Run"},
		{name: "go: a range's variables and an if's init are seen inside them only", path: "a.go",
			src:   "package p\n\nfunc F(xs []int) {\n\tfor i, v := range xs {\n\t\tif ok := v > 0; ok {\n\t\t\tg(i)\n\t\t}\n\t}\n}\n",
			use:   [2]any{"g", 0},
			scope: []string{"xs:[]int", "i:", "v:", "ok:"}, encl: "F"},
		{name: "go: a goroutine's literal sees the function's names and says so", path: "a.go",
			src:   "package p\n\nfunc F(ctx context.Context) {\n\tgo func(n int) { h(n) }(1)\n}\n",
			use:   [2]any{"h", 0},
			scope: []string{"ctx:context.Context", "n:int"}, encl: "F", inLit: true},
		{name: "go: a package-level literal has no enclosing declaration", path: "a.go",
			src:   "package p\n\nvar f = func(a int) { g(a) }\n",
			use:   [2]any{"g", 0},
			scope: []string{"a:int"}},
		{name: "ts: parameters with their types, a const before, a function declared after, imports", path: "a.ts",
			src:   "import { A, B as C } from './m'\nimport * as ns from './n'\nexport function run(ctx: Ctx, n = 1) {\n  const x: number = 2\n  go(x)\n  let later = 3\n  function helper() {}\n}\n",
			use:   [2]any{"go", 0},
			scope: []string{"A:", "C:", "ns:", "run:", "ctx:Ctx", "n:", "x:number", "helper:"}, encl: "run"},
		{name: "ts: an arrow function bound to a variable is its name; a callback inside is a literal", path: "a.ts",
			src:   "const handler = (req: Req) => {\n  items.forEach((it) => { send(it) })\n}\n",
			use:   [2]any{"send", 0},
			scope: []string{"handler:", "req:Req", "it:"}, encl: "handler", inLit: true},
		{name: "java method: fields of its class, parameters, locals before the call, a for and a catch", path: "A.java",
			src: "class A {\n  static int count;\n  private final Locale locale = Locale.ROOT;\n  void run(Sku sku, String... tags) {\n" +
				"    int k = 0;\n    for (String t : tags) {\n      try (var in = open()) {\n        go(k);\n      } catch (IOException e) {}\n    }\n    int later = 1;\n  }\n}\n",
			use:   [2]any{"go", 0},
			scope: []string{"count:int", "locale:Locale", "sku:Sku", "tags:String[]", "k:int", "t:String", "in:"}, encl: "run"},
		{name: "java static method sees its class's static fields only; a lambda is a literal", path: "A.java",
			src:   "class A {\n  int inst;\n  static String NAME = \"a\";\n  static void run(int n) {\n    list.forEach((String s) -> go(s, n));\n  }\n}\n",
			use:   [2]any{"go", 0},
			scope: []string{"NAME:String", "n:int", "s:String"}, encl: "run", inLit: true},
		{name: "java anonymous class's method is a literal of the method around it; enum constants", path: "E.java",
			src:   "enum E {\n  X, Y;\n  void run(int n) {\n    new Thread() {\n      public void run() { go(n); }\n    };\n  }\n}\n",
			use:   [2]any{"go", 0},
			scope: []string{"X:E", "Y:E", "n:int"}, encl: "run", inLit: true},
		{name: "ts: a method", path: "a.ts",
			src:   "class S {\n  find(step: Step) {\n    const { a, b: c } = step\n    this.go(a)\n  }\n}\n",
			use:   [2]any{"go", 0},
			scope: []string{"S:", "step:Step", "a:", "c:"}, encl: "find"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, cs, err := SignatureSyntax(tc.path, []byte(tc.src), nil, []int{at(tc.src, tc.use[0].(string), tc.use[1].(int))})
			if err != nil {
				t.Fatal(err)
			}
			c := cs[0]
			if c.Kind != UseCall || !c.Scoped {
				t.Fatalf("not a scoped call: %+v", c)
			}
			var got []string
			for _, l := range c.Scope {
				got = append(got, l.Name+":"+l.Type)
			}
			if !slices.Equal(got, tc.scope) {
				t.Errorf("scope %q, want %q", got, tc.scope)
			}
			wantEncl := -1
			if tc.encl != "" {
				wantEncl = at(tc.src, tc.encl, 0)
			}
			if c.Encl != wantEncl || c.InLiteral != tc.inLit {
				t.Errorf("encl %d in literal %v, want %d %v", c.Encl, c.InLiteral, wantEncl, tc.inLit)
			}
		})
	}
}

func TestTopNamesAndFuncBody(t *testing.T) {
	goSrc := "package p\n\nimport \"context\"\n\nvar V, W = 1, 2\n\nconst K = 3\n\ntype T struct{}\n\nfunc F() { x := context.TODO(); go func() { _ = context.TODO() }(); _ = x }\n\nfunc (T) M() {}\n"
	got := TopNames("a.go", []byte(goSrc))
	for _, n := range []string{"V", "W", "K", "T", "F"} {
		if !got[n] {
			t.Errorf("go top names lack %s: %v", n, got)
		}
	}
	if got["M"] || got["context"] || got["x"] {
		t.Errorf("go top names: %v", got)
	}
	tsSrc := "import { A } from './a'\nexport const x = 1\nfunction f() { const y = 2 }\nclass C {}\n"
	got = TopNames("a.ts", []byte(tsSrc))
	for _, n := range []string{"A", "x", "f", "C"} {
		if !got[n] {
			t.Errorf("ts top names lack %s: %v", n, got)
		}
	}
	if got["y"] {
		t.Errorf("ts top names: %v", got)
	}
	javaSrc := "import java.util.List;\nimport static p.U.help;\nclass A {\n  int f;\n  void m(int a) { int y = 1; }\n  record R(int x) {}\n}\n"
	got = TopNames("A.java", []byte(javaSrc))
	for _, n := range []string{"List", "help", "A", "m", "R"} {
		if !got[n] {
			t.Errorf("java top names lack %s: %v", n, got)
		}
	}
	if got["y"] || got["a"] || got["java"] {
		t.Errorf("java top names: %v", got)
	}
	body, lits, ok := FuncBody("a.go", []byte(goSrc), at(goSrc, "F", 0))
	text := goSrc[body.Start:body.End]
	if !ok || !strings.HasPrefix(text, "{ x := context.TODO()") || !strings.HasSuffix(text, "}") || len(lits) != 1 ||
		!strings.HasPrefix(goSrc[lits[0].Start:lits[0].End], "func() { _ = context.TODO() }") {
		t.Errorf("FuncBody = %q, %v, %v", text, lits, ok)
	}
	if _, _, ok := FuncBody("a.go", []byte(goSrc), at(goSrc, "V", 0)); ok {
		t.Errorf("a variable has a body")
	}
	tsF := "function f(a) {\n  g(() => a)\n  return a\n}\n"
	body, lits, ok = FuncBody("a.ts", []byte(tsF), at(tsF, "f", 0))
	if !ok || !strings.HasPrefix(tsF[body.Start:body.End], "{\n  g(") || len(lits) != 1 || tsF[lits[0].Start:lits[0].End] != "() => a" {
		t.Errorf("ts FuncBody = %q, %v, %v", tsF[body.Start:body.End], lits, ok)
	}
	// Java's method body, its lambdas and anonymous classes the code that may run after it returns.
	javaF := "class A {\n  int reason;\n  void m(int a) {\n    run(() -> a);\n    new Runnable() { public void run() {} };\n    use(reason);\n  }\n}\n"
	body, lits, ok = FuncBody("A.java", []byte(javaF), at(javaF, "m", 0))
	if text := javaF[body.Start:body.End]; !ok || !strings.HasPrefix(text, "{\n    run(") || !strings.Contains(text, "use(reason)") || len(lits) != 2 ||
		javaF[lits[0].Start:lits[0].End] != "() -> a" || !strings.HasPrefix(javaF[lits[1].Start:lits[1].End], "{ public void run()") {
		t.Errorf("java FuncBody = %q, %v, %v", text, lits, ok)
	}
}

// FuncNames reads names from the syntax tree: a regular expression or a string holding a quote
// hides none, a template's substitution and an object's shorthand read one, a member after a dot
// does not, and a Go receiver is one of the function's names (JK-KMJDM, the second review).
func TestLiteral(t *testing.T) {
	for _, tc := range []struct {
		path, text string
		want       bool
	}{
		{"a.ts", `"auto"`, true},
		{"a.ts", `'auto'`, true},
		{"a.ts", "`auto`", true},
		{"a.ts", "`${site}`", false},
		{"a.ts", "42", true},
		{"a.ts", "-1.5", true},
		{"a.ts", "true", true},
		{"a.ts", "null", true},
		{"a.ts", "undefined", false},
		{"a.ts", "this.tag", false},
		{"a.ts", "super.x()", false},
		{"a.ts", "arguments", false},
		{"a.ts", "[]", false},
		{"a.ts", "{}", false},
		{"a.ts", "Date.now()", false},
		{"a.ts", "Kind.A", false},
		{"a.ts", "LIMIT", false},
		{"a.ts", "-x", false},
		{"a.ts", `"a", "b"`, false},
		{"a.js", `"auto"`, true},
		{"A.java", `"auto"`, true},
		{"A.java", `'c'`, true},
		{"A.java", "-3L", true},
		{"A.java", "null", true},
		{"A.java", "false", true},
		{"A.java", "this.name", false},
		{"A.java", "new Object()", false},
		{"A.java", "super.toString()", false},
		{"A.java", "Kind.A", false},
		{"a.go", `"auto"`, true},
		{"a.go", "`raw ${x}`", true},
		{"a.go", "'c'", true},
		{"a.go", "-7", true},
		{"a.go", "nil", true},
		{"a.go", "new(int)", false},
		{"a.go", "map[int]bool{}", false},
		{"a.go", "struct{}{}", false},
		{"a.go", "func() {}", false},
		{"a.go", "time.Now()", false},
		{"a.go", `-"x"`, false},
		{"a.py", `"auto"`, false},
	} {
		if got := Literal(tc.path, tc.text); got != tc.want {
			t.Errorf("Literal(%s, %s) = %v, want %v", tc.path, tc.text, got, tc.want)
		}
	}
}

func TestUndeclaredUse(t *testing.T) {
	for _, tc := range []struct {
		path, src, fn, name string
		use                 string // the text the first undeclared use starts, "" for none
	}{
		{"A.java", "class A extends B {\n  void reserve(int n) { log(reason); }\n}\n", "reserve", "reason", "reason); }"},
		{"A.java", "class A {\n  void reserve(int n) { String reason = \"x\"; log(reason); }\n}\n", "reserve", "reason", ""},
		{"A.java", "class A {\n  void reserve(int n) { this.reason = 1; }\n}\n", "reserve", "reason", ""},
		{"A.java", "class A {\n  void reserve(int n) { for (String reason : xs) { log(reason); } }\n}\n", "reserve", "reason", ""},
		{"A.java", "class A {\n  void reserve(int n) { xs.forEach(reason -> log(reason)); }\n}\n", "reserve", "reason", ""},
		{"a.ts", "import { reason } from \"./r\"\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "reason) }"},
		{"a.ts", "function reserve(n: number) { const reason = 1; log(reason) }\n", "reserve", "reason", ""},
		{"a.ts", "function reserve(n: number) { const { reason } = o; log(reason) }\n", "reserve", "reason", ""},
		{"a.ts", "function reserve(n: number) { for (reason of xs) log(reason) }\n", "reserve", "reason", "reason of"},
		{"a.ts", "function reserve(n: number) { for (const reason of xs) log(reason) }\n", "reserve", "reason", ""},
		{"a.ts", "function reserve(n: number) { log(`${reason}`) }\n", "reserve", "reason", "reason}"},
		{"a.ts", "function reserve(n: number) { log(\"reason\"); this.reason = 2 }\n", "reserve", "reason", ""},
		{"a.go", "package a\n\nvar reason = 1\n\nfunc Reserve(n int) { log(reason) }\n", "Reserve", "reason", "reason) }"},
		{"a.go", "package a\n\nfunc Reserve(n int) { reason := 1; log(reason) }\n", "Reserve", "reason", ""},
		{"a.go", "package a\n\nfunc (reason S) Reserve(n int) { log(reason) }\n", "Reserve", "reason", ""},
		{"a.go", "package a\n\nfunc Reserve(n int) { x.reason = 1; log(\"reason\") }\n", "Reserve", "reason", ""},
		// A declaration counts only where its scope holds the use: one in a nested block, closure
		// or class leaves a use outside it undeclared; a closure's or a nested class's own use of
		// its name is not.
		{"a.ts", "import { version } from \"node:process\"\nfunction reserve(n: number) { const f = (version: string) => version; log(version + f(\"x\")) }\n", "reserve", "version", "version + f"},
		{"a.ts", "function reserve(n: number) { const f = (version: string) => version; return f }\n", "reserve", "version", ""},
		{"a.ts", "function reserve(n: number) { if (n) { const reason = 1; log(reason) } log(reason) }\n", "reserve", "reason", "reason) }\n"},
		{"a.ts", "function reserve(n: number) { log(reason); function reason() {} }\n", "reserve", "reason", ""},
		{"a.ts", "function reserve(n: number) { log(reason); const reason = 1 }\n", "reserve", "reason", "reason); const"},
		{"a.ts", "function reserve(n: number) { log({ n, origin }) }\n", "reserve", "origin", "origin })"},
		{"a.go", "package a\n\nimport . \"strings\"\n\nfunc Reserve(n int) string { if n > 0 { ToUpper := 1; _ = ToUpper }; return ToUpper(\"x\") }\n", "Reserve", "ToUpper", "ToUpper(\"x"},
		{"a.go", "package a\n\nfunc Reserve(n int) func(int) int { return func(ToUpper int) int { return ToUpper } }\n", "Reserve", "ToUpper", ""},
		{"a.go", "package a\n\nfunc Reserve(n int) { log(reason); reason := 1; _ = reason }\n", "Reserve", "reason", "reason); reason"},
		{"a.go", "package a\n\nfunc Reserve(n int) { for _, reason := range xs { log(reason) }; log(reason) }\n", "Reserve", "reason", "reason) }\n"},
		{"a.go", "package a\n\nfunc Reserve(n int) { type t struct{ reason int }; log(reason) }\n", "Reserve", "reason", "reason) }"},
		{"A.java", "class A {\n  void reserve(int n) { Runnable r = new Runnable() { int reason = 1; public void run() { log(reason); } }; log(reason); }\n}\n", "reserve", "reason", "reason); }\n}"},
		{"A.java", "class A {\n  void reserve(int n) { Runnable r = new Runnable() { public void run() { int reason = 1; log(reason); } }; }\n}\n", "reserve", "reason", ""},
		{"A.java", "class A {\n  void reserve(int n) { class L { int f(int reason) { return reason; } } log(reason); }\n}\n", "reserve", "reason", "reason); }\n}"},
		// An assignment through a pattern, and a loop's variable it does not declare, assign a name
		// declared elsewhere: uses, never declarations.
		{"a.js", "let x = 0\nfunction reserve(arr) { [x] = arr }\n", "reserve", "x", "x] = arr"},
		{"a.js", "let x = 0\nfunction reserve(o) { ({ x } = o) }\n", "reserve", "x", "x } = o"},
		{"a.js", "let x = 0\nfunction reserve(o) { ({ a: x } = o) }\n", "reserve", "x", "x } = o"},
		{"a.js", "let x = 0\nfunction reserve(arr) { [x = 1] = arr }\n", "reserve", "x", "x = 1"},
		{"a.js", "let x = 0\nfunction reserve(arr) { [...x] = arr }\n", "reserve", "x", "x] = arr"},
		{"a.ts", "let x = 0\nfunction reserve(xs: number[][]) { for ([x] of xs) {} }\n", "reserve", "x", "x] of"},
		{"a.ts", "let x = 0\nfunction reserve(xs: { x: number }[]) { for ({ x } of xs) { log(x) } }\n", "reserve", "x", "x } of"},
		{"a.ts", "function reserve(xs: { x: number }[]) { for (const { x } of xs) { log(x) } }\n", "reserve", "x", ""},
		// A nested function's plain parameter covers its function.
		{"a.js", "function reserve(n) { function g(x) { return x } return g(n) }\n", "reserve", "x", ""},
		{"a.ts", "function reserve(n: number) { const g = function (x) { return x }; return g(n) }\n", "reserve", "x", ""},
		{"a.js", "function reserve(n) { function g(x) { return x } return x }\n", "reserve", "x", "x }\n"},
		// A resource is seen by the try's body, not its catch or finally.
		{"A.java", "class A {\n  void reserve(int n) { try (Res reason = open()) { log(reason); } }\n}\n", "reserve", "reason", ""},
		{"A.java", "class A {\n  void reserve(int n) { try (Res reason = open()) { log(1); } finally { log(reason); } }\n}\n", "reserve", "reason", "reason); } }"},
		{"A.java", "class A {\n  void reserve(int n) { try (Res reason = open()) { log(1); } catch (E e) { log(reason); } }\n}\n", "reserve", "reason", "reason); } }"},
	} {
		off := strings.Index(tc.src, tc.fn+"(")
		u, found, ok := UndeclaredUse(tc.path, []byte(tc.src), off, tc.name)
		at := u.At
		if !ok {
			t.Errorf("UndeclaredUse(%s) in %q: not read", tc.fn, tc.src)
			continue
		}
		want := -1
		if tc.use != "" {
			want = strings.Index(tc.src, tc.use)
		}
		if found != (want >= 0) || found && at != want {
			t.Errorf("UndeclaredUse(%s, %s) in %q = %d %v, want %d", tc.fn, tc.name, tc.src, at, found, want)
		}
		if shorthand := strings.Contains(tc.src, "{ n, origin }"); found && u.Shorthand != shorthand {
			t.Errorf("UndeclaredUse(%s, %s) in %q: shorthand %v", tc.fn, tc.name, tc.src, u.Shorthand)
		}
	}
}

func TestFuncNames(t *testing.T) {
	for _, tc := range []struct {
		path, src, fn, name string
		want                bool
	}{
		{"a.ts", "function open(n: number): void { const o = {reason}; I.reserve(n) }\n", "open", "reason", true},
		{"a.ts", "function open(n: number): void { log(`${reason}`); I.reserve(n) }\n", "open", "reason", true},
		{"a.ts", "function open(n: number): void { log(\"reason\"); I.reserve(n) }\n", "open", "reason", false},
		{"a.ts", "function open(n: number): void { log(`reason`); this.reason = 1 }\n", "open", "reason", false},
		{"a.ts", "function open(n: number): void { const q = s.replace(/'/g, \"\"); log(reason); I.reserve(n) }\n", "open", "reason", true},
		{"a.ts", "function open(n: number): void { const q = s.split(/\"/); log(reason); I.reserve(n) }\n", "open", "reason", true},
		{"a.ts", "function open(n: number): void { const q = /reason/; // reason\n}\n", "open", "reason", false},
		{"a.ts", "class C {\n  open(n: number): void { const { reason } = o; }\n}\n", "open", "reason", true},
		{"a.ts", "function reason(n: number): void { I.reserve(n) }\n", "reason", "reason", false},
		{"a.tsx", "function open(n: number) { return <div>reason</div> }\n", "open", "reason", false},
		{"a.ts", "const open = (n: number): void => { use(reason) }\n", "open", "reason", true},
		{"A.java", "class A {\n  void open(int n) { this.reason = 1; inv.reserve(n); }\n}\n", "open", "reason", false},
		{"A.java", "class A {\n  void open(int n) { char c = '\\''; log(reason); inv.reserve(n); }\n}\n", "open", "reason", true},
		{"A.java", "class A {\n  void open(int n) { reason(); log(\"reason\"); }\n}\n", "open", "reason", false},
		{"a.go", "package a\n\nfunc Open(n int) { r := '\"'; log(reason); I.Reserve(n) }\n", "Open", "reason", true},
		{"a.go", "package a\n\nfunc Open(n int) { s := \"reason\"; x.reason = s }\n", "Open", "reason", false},
		{"a.go", "package a\n\nfunc (reason S) Open(n int) { I.Reserve(n) }\n", "Open", "reason", true},
		{"a.go", "package a\n\nfunc Open(n int) { f := func() { _ = reason }; f() }\n", "Open", "reason", true},
	} {
		off := strings.Index(tc.src, tc.fn+"(")
		if tc.path == "a.ts" && strings.HasPrefix(tc.src, "const") {
			off = strings.Index(tc.src, tc.fn)
		}
		names, ok := FuncNames(tc.path, []byte(tc.src), off)
		if !ok || names[tc.name] != tc.want {
			t.Errorf("FuncNames(%s) in %q: %v %v, want %s %v", tc.fn, tc.src, names, ok, tc.name, tc.want)
		}
	}
}

func TestShadowable(t *testing.T) {
	for _, tc := range []struct{ path, text, want string }{
		{"a.go", "true", "true"},
		{"a.go", " false ", "false"},
		{"a.go", "nil", "nil"},
		{"a.go", `"true"`, ""},
		{"a.go", "1", ""},
		{"a.ts", "true", ""},
		{"a.ts", "undefined", ""},
		{"A.java", "null", ""},
	} {
		if got := Shadowable(tc.path, tc.text); got != tc.want {
			t.Errorf("Shadowable(%s, %q) = %q, want %q", tc.path, tc.text, got, tc.want)
		}
	}
}

func TestDeclaresName(t *testing.T) {
	const head = "package p\n\n"
	for _, tc := range []struct {
		name, path, src, id string
		want                bool
	}{
		{"short variable", "a.go", head + "func B(n int) {\n\ttrue := n > 5\n\t_ = true\n}\n", "true", true},
		{"package variable", "a.go", head + "var nil = &struct{}{}\n", "nil", true},
		{"constant", "a.go", head + "const false = 1\n", "false", true},
		{"type", "a.go", head + "type nil int\n", "nil", true},
		{"function", "a.go", head + "func true() {}\n", "true", true},
		{"parameter", "a.go", head + "func f(true bool) {}\n", "true", true},
		{"result", "a.go", head + "func f() (nil error) { return }\n", "nil", true},
		{"range", "a.go", head + "func f(xs []int) {\n\tfor _, true := range xs {\n\t\t_ = true\n\t}\n}\n", "true", true},
		{"import name", "a.go", head + "import true \"fmt\"\n", "true", true},
		{"a use only", "a.go", head + "func f() bool { return true }\n", "true", false},
		{"an assignment, no declaration", "a.go", head + "func f() {\n\tvar x bool\n\tx = true\n\t_ = x\n}\n", "true", false},
		{"another name", "a.go", head + "func f() {\n\tok := true\n\t_ = ok\n}\n", "true", false},
		{"unparsable", "a.go", "package p\n\nfunc (\n", "nil", true},
		{"other languages declare none of these", "a.ts", "var undefined = 1\n", "undefined", false},
	} {
		if got := DeclaresName(tc.path, []byte(tc.src), tc.id); got != tc.want {
			t.Errorf("%s: DeclaresName(%q) = %v, want %v", tc.name, tc.id, got, tc.want)
		}
	}
}
