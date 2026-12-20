package syntactic

import (
	"strings"
	"testing"
)

func TestNameBinder(t *testing.T) {
	for _, tc := range []struct {
		path, src, fn, name string
		at, what            string // the text the binder's name starts; "" for none
	}{
		// Java: a field of the class or an enclosing one, a static import, an enclosing method's
		// local (an anonymous class's method sees it); a supertype's is not in the file.
		{"A.java", "class A {\n  String reason;\n  void reserve(int n) { log(reason); }\n}\n", "reserve", "reason", "reason;", "field"},
		{"A.java", "class O {\n  int reason;\n  class A {\n    void reserve(int n) { log(reason); }\n  }\n}\n", "reserve", "reason", "reason;", "field"},
		{"A.java", "import static q.W.reason;\nclass A {\n  void reserve(int n) { log(reason); }\n}\n", "reserve", "reason", "reason;", "import"},
		{"A.java", "import static q.W.*;\nclass A {\n  void reserve(int n) { log(reason); }\n}\n", "reserve", "reason", "", ""},
		{"A.java", "class A {\n  void run(String reason) {\n    new Runnable() { public void reserve(int n) { log(reason); } };\n  }\n}\n", "reserve", "reason", "reason) {\n    new", "enclosing function's local"},
		{"A.java", "class A extends B {\n  void reserve(int n) { log(reason); }\n  void reason() {}\n}\n", "reserve", "reason", "", ""},
		// TypeScript: an import, a module's variable or function, an enclosing function's local or
		// parameter; a class's field is not named bare.
		{"a.ts", "import { reason } from \"./r\"\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "reason }", "import"},
		{"a.ts", "import { x as reason } from \"./r\"\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "reason }", "import"},
		{"a.ts", "import reason from \"./r\"\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "reason from", "import"},
		{"a.ts", "const reason = 1\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "reason = 1", "top-level declaration"},
		{"a.ts", "function reserve(n: number) { log(reason) }\nfunction reason() {}\n", "reserve", "reason", "reason() {}", "top-level declaration"},
		{"a.ts", "function outer(reason: string) {\n  function reserve(n: number) { log(reason) }\n}\n", "reserve", "reason", "reason: string", "enclosing function's local"},
		{"a.ts", "function outer() {\n  const reason = 1\n  return class { reserve(n: number) { log(reason) } }\n}\n", "reserve", "reason", "reason = 1", "enclosing function's local"},
		{"a.ts", "class A {\n  reason = 1\n  reserve(n: number) { log(reason) }\n}\n", "reserve", "reason", "", ""},
		{"a.ts", "function other() { const reason = 1 }\nfunction reserve(n: number) { log(reason) }\n", "reserve", "reason", "", ""},
		{"a.ts", "function reserve(n: number) { log(reason) }\n", "reserve", "reason", "", ""},
		// Go: an import, a top-level declaration; a method's receiver field is never bare.
		{"a.go", "package a\n\nimport reason \"strings\"\n\nfunc Reserve(n int) { log(reason.ToUpper) }\n", "Reserve", "reason", "reason \"", "import"},
		{"a.go", "package a\n\nimport \"example.com/reason\"\n\nfunc Reserve(n int) { log(reason.X) }\n", "Reserve", "reason", "\"example.com/reason\"", "import"},
		{"a.go", "package a\n\nvar reason = 1\n\nfunc Reserve(n int) { log(reason) }\n", "Reserve", "reason", "reason = 1", "top-level declaration"},
		{"a.go", "package a\n\nfunc Reserve(n int) { log(reason) }\n\nfunc reason() {}\n", "Reserve", "reason", "reason() {}", "top-level declaration"},
		{"a.go", "package a\n\nfunc Reserve(n int) { log(reason) }\n", "Reserve", "reason", "", ""},
	} {
		off := strings.Index(tc.src, tc.fn+"(")
		b, found := NameBinder(tc.path, []byte(tc.src), off, tc.name)
		want := -1
		if tc.at != "" {
			want = strings.Index(tc.src, tc.at)
		}
		if found != (want >= 0) || found && (b.At != want || b.What != tc.what) {
			t.Errorf("NameBinder(%s, %s) in %q = %+v %v, want %d %q", tc.fn, tc.name, tc.src, b, found, want, tc.what)
		}
	}
}

func TestTopLevel(t *testing.T) {
	src := "package inv\n\nconst reason = 1\n\nfunc (Inv) why() {}\n"
	if at, pkg, ok := TopLevel("inv/v.go", []byte(src), "reason"); !ok || pkg != "inv" || at != strings.Index(src, "reason") {
		t.Errorf("TopLevel(reason) = %d %q %v", at, pkg, ok)
	}
	if _, _, ok := TopLevel("inv/v.go", []byte(src), "why"); ok {
		t.Error("a method is no top-level name")
	}
	if _, _, ok := TopLevel("a.ts", []byte("const reason = 1\n"), "reason"); ok {
		t.Error("a module's files do not share their names")
	}
}
