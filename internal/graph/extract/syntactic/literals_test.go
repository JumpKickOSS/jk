package syntactic

import (
	"slices"
	"strings"
	"testing"
)

// The string literals each language writes, as the texts StringRanges finds: plain, raw, text
// blocks and templates (their substitutions left out, a string inside one its own), format
// strings; never a comment, an identifier, a rune or character literal, or a regular expression.
func TestStringRanges(t *testing.T) {
	cases := []struct {
		name, path, src string
		want            []string
	}{
		{"go plain, format, raw; comments and runes are not strings", "p/a.go",
			"package p\n\n// \"Reserve\" in a comment\nfunc f() {\n\t_ = 'R' /* \"x\" */\n\tt.Fatalf(\"Reserve(%d) = %v\", 1, nil)\n\t_ = `raw\nReserve`\n}\n",
			[]string{`"Reserve(%d) = %v"`, "`raw\nReserve`"}},
		{"go raw string with a carriage return", "p/a.go", "package p\n\nvar s = `a\r\nb`\nvar u = \"c\"\n",
			[]string{"`a\r\nb`", `"c"`}},
		{"go struct tag and import path", "p/a.go", "package p\n\nimport \"fmt\"\n\ntype T struct {\n\tA int `json:\"a\"`\n}\n",
			[]string{`"fmt"`, "`json:\"a\"`"}},
		{"java string, text block, format; comment and char are not", "p/A.java",
			"class A {\n  // \"Ledger.post\"\n  String s = \"Ledger.post(%s)\";\n  char c = '\"';\n  String b = \"\"\"\n    Ledger.post\n    \"\"\";\n  String f = String.format(\"%s\", s);\n}\n",
			[]string{`"Ledger.post(%s)"`, "\"\"\"\n    Ledger.post\n    \"\"\"", `"%s"`}},
		{"typescript quotes, template and its substitution's string; regex and comment are not", "src/a.ts",
			"// 'total'\nconst a = 'total(';\nconst b = \"x\";\nconst c = `sum ${f(\"total\")} done`;\nconst r = /total\"/;\n",
			[]string{`'total('`, `"x"`, "`sum ", `"total"`, " done`"}},
		{"javascript", "src/a.js", "const a = \"total\"; // \"no\"\n", []string{`"total"`}},
		{"tsx attribute", "src/a.tsx", "export const A = () => <a title=\"total\">total</a>;\n", []string{`"total"`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rs, known, err := StringRanges(c.path, []byte(c.src))
			if err != nil || !known {
				t.Fatalf("known %v, err %v", known, err)
			}
			var got []string
			for _, r := range rs {
				got = append(got, c.src[r.Start:r.End])
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %q\nwant %q", got, c.want)
			}
		})
	}
	if _, known, err := StringRanges("big.ts", []byte(strings.Repeat("const a = 'x';\n", maxStringParse/15+1))); !known || err == nil {
		t.Errorf("a file past the parse bound: known %v, err %v", known, err)
	}
	if _, known, _ := StringRanges("a.py", []byte("x = 'a'\n")); known {
		t.Error("a language it does not read is known")
	}
}
