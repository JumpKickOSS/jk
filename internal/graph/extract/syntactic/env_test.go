package syntactic

import (
	"fmt"
	"slices"
	"strings"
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
		{"go test", "p/config_test.go", "package p\n\nimport \"testing\"\n\nfunc TestLoad(t *testing.T) {\n\tt.Setenv(\"SHOP_ADDR\", \":9000\")\n\tt.Setenv(k, \"x\")\n\tm.Setenv(\"NOPE\")\n}\n",
			[]string{"defines SHOP_ADDR 6:12"}},
		{"go setenv without testing", "p/b.go", "package p\n\nfunc f(c C) { c.Setenv(\"NOPE\", \"1\") }\n", nil},
		// A flag of urfave/cli takes its value from each variable cli.EnvVars names.
		{"go cli flag sources", "cmd/flags.go", "package cmd\n\nimport \"github.com/urfave/cli/v3\"\n\nvar f = &cli.BoolFlag{Sources: cli.EnvVars(\"CI_NEW\", \"CI_OLD\")}\n",
			[]string{"uses CI_NEW 5:45", "uses CI_OLD 5:55"}},
		{"go look-alike EnvVars", "cmd/b.go", "package cmd\n\nimport \"example.com/cli\"\n\nvar f = cli.EnvVars(\"NOPE\")\n", nil},
		// A field read from a variable by its tag (the env and kong packages).
		{"go env tag", "cfg/c.go", "package cfg\n\ntype C struct {\n\tAddr string `env:\"SHOP_ADDR,required\"`\n}\n",
			[]string{"uses SHOP_ADDR 4:20"}},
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

// A name written as an environment variable (upper case with an underscore) in a Go string is an
// inferred mention: an error message, a test's table, a loop over names. It links only to a
// variable some file sets or reads; a read already anchored at the string is not doubled.
func TestGoEnvMentions(t *testing.T) {
	src := "package p\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc f(v string) error {\n\t_ = os.Getenv(\"SHOP_TIMEOUT_MS\")\n\t_ = map[string]string{\"SHOP_ADDR\": \":9000\", \"USD\": \"x\"}\n\treturn fmt.Errorf(\"SHOP_TIMEOUT_MS: %q is not a number; see `SHOP_DOCS_URL`\", v)\n}\n"
	got := anchorLines(extract(t, testOptions, "p/config.go", []byte(src)), graph.AnchorEnv)
	want := []string{"mentions SHOP_ADDR 10:25", "mentions SHOP_DOCS_URL 11:63", "mentions SHOP_TIMEOUT_MS 11:21", "uses SHOP_TIMEOUT_MS 9:17 declared from=f()."}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A Go field's JSON tag defines the anchor json:<Type>.<property> from the field: the name another
// language's type gives the same property on the wire. "-", an empty name and a field of several
// names define none.
func TestGoJSONTags(t *testing.T) {
	src := "package model\n\ntype Forge struct {\n\tOAuthHost string `json:\"oauth_host,omitempty\" xorm:\"'oauth_host'\"`\n\tSecret string `json:\"-\"`\n\tKeep string `json:\",omitempty\"`\n\tA, B int `json:\"ab\"`\n\tURL string `xorm:\"url\"`\n}\n"
	f := extract(t, testOptions, "server/model/forge.go", []byte(src))
	var got []string
	for _, a := range f.Anchors {
		got = append(got, fmt.Sprintf("%s %s %s %d:%d from=%s", a.Kind, a.Rel, a.Name, a.Span.Start.Line, a.Span.Start.Col, a.From[strings.LastIndexByte(a.From, '/')+1:]))
	}
	want := []string{"json defines Forge.oauth_host 4:26 from=Forge#OAuthHost."}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
