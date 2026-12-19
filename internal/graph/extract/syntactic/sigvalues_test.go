package syntactic

import "testing"

func TestParamOfLiteralTypeZeroOf(t *testing.T) {
	for _, tc := range []struct {
		path, name, lit string
		typ, decl, zero string
	}{
		{"a.go", "reason", `"auto"`, "string", "reason string", `""`},
		{"a.go", "n", "3", "int", "n int", "0"},
		{"a.go", "f", "1.5", "float64", "f float64", "0"},
		{"a.go", "ok", "true", "bool", "ok bool", "false"},
		{"a.go", "s", "`raw`", "string", "s string", `""`},
		{"A.java", "reason", `"auto"`, "String", "String reason", `""`},
		{"A.java", "n", "-2", "int", "int n", "0"},
		{"A.java", "x", "2.0e3", "double", "double x", "0"},
		{"A.java", "force", "false", "boolean", "boolean force", "false"},
		{"a.ts", "reason", `'auto'`, "string", "reason: string", `""`},
		{"a.ts", "n", "0x1F", "number", "n: number", "0"},
		{"a.tsx", "on", "true", "boolean", "on: boolean", "false"},
	} {
		if got := LiteralType(tc.path, tc.lit); got != tc.typ {
			t.Errorf("LiteralType(%q, %q) = %q, want %q", tc.path, tc.lit, got, tc.typ)
		}
		if got := ParamOf(tc.path, tc.name, tc.typ); got != tc.decl {
			t.Errorf("ParamOf(%q, %q, %q) = %q, want %q", tc.path, tc.name, tc.typ, got, tc.decl)
		}
		if got := ZeroOf(tc.path, ParamDecl{Type: tc.typ}); got != tc.zero {
			t.Errorf("ZeroOf(%q, %q) = %q, want %q", tc.path, tc.typ, got, tc.zero)
		}
	}
	// A literal's type as its language reads it (the review's cases, JK-8BDKN): Java's suffixes and
	// characters, a whole number no int holds, TypeScript's bigint, Go's rune.
	for _, tc := range []struct{ path, expr, typ string }{
		{"A.java", "1L", "long"}, {"A.java", "2.5f", "float"}, {"A.java", "2d", "double"}, {"A.java", "'c'", "char"},
		{"A.java", "2147483647", "int"}, {"A.java", "99999999999", ""}, {"A.java", "0x7f", "int"},
		{"a.ts", "1n", "bigint"}, {"a.ts", "1e3", "number"}, {"a.go", "1e3", "float64"}, {"a.go", "'c'", "rune"},
	} {
		if got := LiteralType(tc.path, tc.expr); got != tc.typ {
			t.Errorf("LiteralType(%q, %q) = %q, want %q", tc.path, tc.expr, got, tc.typ)
		}
	}
	for _, tc := range []struct{ path, expr string }{
		{"a.go", "x"}, {"a.go", "f()"}, {"a.ts", "[]"}, {"a.ts", "'c'.length"}, {"a.js", `"x"`}, {"a.txt", "1"},
	} {
		if got := LiteralType(tc.path, tc.expr); got != "" {
			t.Errorf("LiteralType(%q, %q) = %q, want none", tc.path, tc.expr, got)
		}
	}
	// A zero only where one is honest: none for a function type, a union without undefined or null,
	// a type variable, a parameter taking the rest of the arguments, Java's boxed numbers and its
	// references but String, Optional and arrays (null there crashes at its first use).
	for _, tc := range []struct {
		path, typ string
		variadic  bool
		zero      string
	}{
		{"a.go", "*model.Step", false, "nil"}, {"a.go", "[]string", false, "nil"}, {"a.go", "map[string]int", false, "nil"},
		{"a.go", "error", false, "nil"}, {"a.go", "context.Context", false, ""}, {"a.go", "uint8", false, "0"}, {"a.go", "Point", false, ""},
		{"a.go", "chan<- int", false, "nil"}, {"a.go", "func()", false, "nil"}, {"a.go", "[3]int", false, "[3]int{}"},
		{"a.go", "T", false, ""}, {"a.go", "complex128", false, "0"}, {"a.go", "...int", true, ""},
		{"A.java", "char", false, `'\0'`}, {"A.java", "long", false, "0"}, {"A.java", "final boolean", false, "false"},
		{"A.java", "Integer", false, ""}, {"A.java", "List<String>", false, ""}, {"A.java", "Optional<String>", false, "Optional.empty()"},
		{"A.java", "int[]", false, "new int[0]"}, {"A.java", "int", true, ""},
		{"a.ts", "string[]", false, "[]"}, {"a.ts", "Array<string>", false, "[]"}, {"a.ts", "Driver | undefined", false, "undefined"},
		{"a.ts", "Foo | null", false, "null"}, {"a.ts", "string | number[]", false, ""}, {"a.ts", "() => string[]", false, ""},
		{"a.ts", "() => Foo | undefined", false, ""}, {"a.ts", "(x: number) => void", false, ""}, {"a.ts", "Promise<void>", false, ""},
		{"a.ts", "number[]", true, ""}, {"a.ts", "Driver", false, ""}, {"a.ts", "bigint", false, "0n"}, {"a.js", "string", false, ""},
	} {
		if got := ZeroOf(tc.path, ParamDecl{Type: tc.typ, Variadic: tc.variadic}); got != tc.zero {
			t.Errorf("ZeroOf(%q, %q, variadic %v) = %q, want %q", tc.path, tc.typ, tc.variadic, got, tc.zero)
		}
	}
	// As a parameter's declaration reads: modifiers and annotations dropped, a rest parameter none.
	for _, tc := range []struct{ path, decl, zero string }{
		{"A.java", "final boolean force", "false"}, {"A.java", "@Nullable Integer n", ""}, {"A.java", "int... xs", ""},
		{"a.go", "xs ...int", ""}, {"a.go", "fn func() []int", "nil"}, {"a.ts", "cb: () => string[]", ""}, {"a.ts", "...xs: number[]", ""},
	} {
		d, ok, err := ReadParam(tc.path, tc.decl)
		if !ok || err != nil {
			t.Fatalf("ReadParam(%q): %v %v", tc.decl, ok, err)
		}
		if got := ZeroOf(tc.path, d); got != tc.zero {
			t.Errorf("ZeroOf(%q) = %q, want %q", tc.decl, got, tc.zero)
		}
	}
	if got := ParamOf("a.js", "x", "string"); got != "" {
		t.Errorf("ParamOf in JavaScript = %q, want none", got)
	}
}
