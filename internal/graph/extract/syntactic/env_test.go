package syntactic

import (
	"fmt"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// A program's read of an environment variable by a literal name is a declared use of its anchor
// (a set, a definition), so a manifest or workflow that sets the variable links to the code that
// reads it. A computed name, a shadowed package or a look-alike call is not one.
func TestEnvReads(t *testing.T) {
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"go", "p/main.go", "package main\n\nimport \"os\"\n\nfunc main() {\n\t_ = os.Getenv(\"SHOP_DB_URL\")\n\t_, _ = os.LookupEnv(`SHOP_MODE`)\n\tos.Setenv(\"SHOP_SET\", \"1\")\n\tk := \"X\"\n\t_ = os.Getenv(k)\n}\n",
			[]string{"uses SHOP_DB_URL 6:17", "uses SHOP_MODE 7:23", "defines SHOP_SET 8:13"}},
		{"go renamed import", "p/a.go", "package p\n\nimport sys \"os\"\n\nvar v = sys.Getenv(\"A_B\")\n", []string{"uses A_B 5:21"}},
		{"go other package", "p/b.go", "package p\n\nimport \"example.com/os\"\n\nvar v = os.Getenv(\"NOPE\")\n", nil},
		{"typescript", "web/a.ts", "export const url = process.env.API_URL;\nconst p = process.env['X'];\n", []string{"uses API_URL 1:32", "uses X 2:24"}},
		{"javascript shadowed", "web/b.js", "function f(process) { return process.env.NOPE; }\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := extract(t, testOptions, tt.path, []byte(tt.src))
			var got []string
			for _, a := range f.Anchors {
				if a.Kind != graph.AnchorEnv || a.Grade != graph.Declared {
					t.Errorf("anchor %+v", a)
				}
				got = append(got, fmt.Sprintf("%s %s %d:%d", a.Rel, a.Name, a.Span.Start.Line, a.Span.Start.Col))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
