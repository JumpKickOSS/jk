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
		if got := ZeroOf(tc.path, tc.typ); got != tc.zero {
			t.Errorf("ZeroOf(%q, %q) = %q, want %q", tc.path, tc.typ, got, tc.zero)
		}
	}
	for _, tc := range []struct{ path, expr string }{
		{"a.go", "x"}, {"a.go", "f()"}, {"a.go", "'c'"}, {"A.java", "'c'"}, {"a.ts", "[]"}, {"a.js", `"x"`}, {"a.txt", "1"},
	} {
		if got := LiteralType(tc.path, tc.expr); got != "" {
			t.Errorf("LiteralType(%q, %q) = %q, want none", tc.path, tc.expr, got)
		}
	}
	for _, tc := range []struct{ path, typ, zero string }{
		{"a.go", "*model.Step", "nil"}, {"a.go", "[]string", "nil"}, {"a.go", "map[string]int", "nil"},
		{"a.go", "error", "nil"}, {"a.go", "context.Context", ""}, {"a.go", "uint8", "0"}, {"a.go", "Point", ""},
		{"A.java", "List<String>", "null"}, {"A.java", "char", `'\0'`}, {"A.java", "long", "0"},
		{"a.ts", "string[]", "[]"}, {"a.ts", "Driver | undefined", "undefined"}, {"a.ts", "Foo | null", "null"},
		{"a.ts", "Driver", ""}, {"a.ts", "bigint", "0n"}, {"a.js", "string", ""},
	} {
		if got := ZeroOf(tc.path, tc.typ); got != tc.zero {
			t.Errorf("ZeroOf(%q, %q) = %q, want %q", tc.path, tc.typ, got, tc.zero)
		}
	}
	if got := ParamOf("a.js", "x", "string"); got != "" {
		t.Errorf("ParamOf in JavaScript = %q, want none", got)
	}
}
