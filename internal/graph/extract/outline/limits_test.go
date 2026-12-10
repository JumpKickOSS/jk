package outline

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func TestBudgets(t *testing.T) {
	big := strings.Repeat("key: value\n", MaxBytes/11+10)
	many := "root:\n"
	for i := range maxKids + 5 {
		many += "  k" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + ":\n"
	}
	tests := []struct {
		name, path, src string
		gap             string // the gap's why, a prefix
		decls           int    // at most
	}{
		{"past the byte budget", "big.yaml", big, "past the outline tier's 1024 KiB budget", maxDecls},
		{"past the entries of one key", "many.yaml", many, "more than 200 entries at one level", maxKids + 1},
		{"past the declarations of a file", "decls.toml", strings.Repeat("[t]\n"+strings.Repeat("a = 1\n", maxKids-1), maxDecls/maxKids+1), "more than 2000 declarations", maxDecls},
		{"no gap", "small.yaml", "a: 1\n", "", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, tt.path, tt.src)
			gaps := f.Files[0].Gaps
			if tt.gap == "" {
				if len(gaps) != 0 {
					t.Fatalf("gaps %v", gaps)
				}
			} else if !slices.ContainsFunc(gaps, func(g graph.Gap) bool { return strings.HasPrefix(g.Why, tt.gap) }) {
				t.Fatalf("gaps %v, want %q", gaps, tt.gap)
			}
			if len(f.Decls) > tt.decls || len(f.Decls) == 0 {
				t.Errorf("%d declarations, want 1..%d", len(f.Decls), tt.decls)
			}
		})
	}
}

// TestYAMLShapes holds the YAML reader to the shapes real files have.
func TestYAMLShapes(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"items at their key's column", "a:\n- x: 1\n- y\nb: 2\n", []string{"decl key a 1-3", "decl item a/y 3-3", "decl key b 4-4"}},
		{"block scalar", "a: |\n  one\n  two: x\nb: 1\n", []string{"decl key a 1-3", "decl key b 4-4"}},
		{"quoted key and comment", "\"a b\": 1 # c\n'c': d\n", []string{"decl key a b 1-1", "decl key c 2-2"}},
		{"documents", "a: 1\n---\nb: 2\n", []string{"decl key a 1-1", "decl key b 3-3"}},
		{"helm lines skipped", "{{- if .Values.x }}\na: 1\n{{- end }}\n", []string{"decl key a 2-2"}},
		{"url value is no key", "a: http://x:80/y\n", []string{"decl key a 1-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(facts(t, extract(t, "x.yaml", tt.src)), "\n")
			for _, w := range tt.want {
				if !strings.Contains(got+"\n", w+"\n") {
					t.Errorf("no %q in\n%s", w, got)
				}
			}
		})
	}
}

// TestTruncatedFixtures reads every fixture cut after each of its lines: a file being written
// reads without a panic and with a valid fragment.
func TestTruncatedFixtures(t *testing.T) {
	root := filepath.Join("testdata", "fx")
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel := filepath.ToSlash(p[len(root)+1:])
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		lines := strings.SplitAfter(string(src), "\n")
		for i := range lines {
			cut := strings.Join(lines[:i], "")
			for _, s := range []string{cut, cut + "  x", strings.TrimRight(cut, "\n") + " {"} {
				facts(t, extract(t, rel, s))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestJSONShapes holds the JSON reader to comments, trailing commas, minified files and errors.
func TestJSONShapes(t *testing.T) {
	tests := []struct {
		name, src string
		want      []string
	}{
		{"comments and a trailing comma", "{\n  // c\n  \"a\": 1, /* d */\n  \"b\": [2,],\n}\n", []string{"decl key a 3-3", "decl key b 4-4"}},
		{"a missing comma between members", "{\n  \"a\": 1\n  \"b\": 2\n}\n", []string{"decl key a 2-2", "gap 3 a syntax error: the rest is not outlined"}},
		{"a missing comma between elements", "[\n  1\n  2\n]\n", []string{"gap 3 a syntax error: the rest is not outlined"}},
		{"minified, values found by column", `{"apiVersion":"v1","kind":"Service","metadata":{"name":"shop"},"spec":{"ports":[{"port":80}]}}`,
			[]string{"decl service Service/shop 1-1", "anchor service defines shop 1:57 from Service/shop", "anchor port defines 80 1:89 from Service/shop/80"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(facts(t, extract(t, "x.json", tt.src)), "\n")
			for _, w := range tt.want {
				if !strings.Contains(got+"\n", w+"\n") {
					t.Errorf("no %q in\n%s", w, got)
				}
			}
		})
	}
}
