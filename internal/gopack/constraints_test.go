package gopack

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"jumpkick.build/jk/protocol"
)

// An "undefined: name" error names the file of the package that declares name when its build
// constraint excludes it and custom tags would build it, and [go] tags; nothing is guessed for an
// error no such file explains.
func TestExcludedNames(t *testing.T) {
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	dir := t.TempDir()
	files := map[string]string{
		"store/helpers_test.go":       "//go:build test\n\npackage store\n\nfunc newTestStore() {}\n\ntype fixture struct{}\n",
		"store/it_test.go":            "//go:build integration && test\n\npackage store\n\nvar dsn = \"x\"\n",
		"store/plat_" + other + ".go": "package store\n\nfunc platOnly() {}\n",
		"store/old.go":                "//go:build ignore\n\npackage store\n\nfunc ignored() {}\n",
		"store/store_test.go":         "package store\n\nfunc TestX() { newTestStore() }\n",
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	undefined := func(name string) protocol.Diagnostic {
		return protocol.Diagnostic{Severity: protocol.SeverityError, Message: "undefined: " + name,
			Location: &protocol.Location{File: "store/store_test.go", Line: 3, Col: 17}}
	}
	for _, tc := range []struct {
		name, undefined string
		tags            []string
		want            string
	}{
		{"a helper behind a tag", "newTestStore", nil,
			"undefined: newTestStore (store/helpers_test.go declares it, but its build constraint needs -tags test; [go] tags in jk.toml sets the member's tags)"},
		{"a type behind a tag", "fixture", nil,
			"undefined: fixture (store/helpers_test.go declares it, but its build constraint needs -tags test; [go] tags in jk.toml sets the member's tags)"},
		{"the tags the member lacks", "dsn", []string{"test"},
			"undefined: dsn (store/it_test.go declares it, but its build constraint needs -tags integration; [go] tags in jk.toml sets the member's tags)"},
		// Look-alikes: a file another platform builds, one no tag builds (ignore is a tag, but
		// only the go command's convention), a name no file declares, and a name the member's
		// tags already build.
		{"another platform's file", "platOnly", nil, "undefined: platOnly"},
		{"a name no file declares", "nowhere", nil, "undefined: nowhere"},
		{"a file never built", "ignored", nil, "undefined: ignored"},
		{"tags already set", "newTestStore", []string{"test"}, "undefined: newTestStore"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := excludedNames(dir, tc.tags, []protocol.Diagnostic{undefined(tc.undefined)})
			if got[0].Message != tc.want {
				t.Errorf("got  %q\nwant %q", got[0].Message, tc.want)
			}
		})
	}
}
