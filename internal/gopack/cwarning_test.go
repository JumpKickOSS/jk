package gopack

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// What a C compiler warns of in a build that passes is no error: a warning in the project's own code, and
// for the record alone in a library's, whose files the output names from the library's directory.
func TestACCompilersWarning(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "report.json")
	const out = `{"ImportPath":"x/sqlite","Action":"build-output","Output":"# x/sqlite\nsqlite3.c: In function 'f':\nsqlite3.c:4:40: warning: discards 'const'\n    4 | return s;\n"}
{"ImportPath":"app","Action":"build-output","Output":"# app\n./a.go:5:8: warning: unused\n"}
`
	for p, body := range map[string]string{report: out, filepath.Join(dir, "a.go"): "package app\n"} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res, err := New(Options{}).collect(context.Background(), protocol.CollectParams{Root: dir, Member: ".", Format: FormatBuildJSON, Reports: []string{report}})
	if err != nil || len(res.Diagnostics) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
	if lib, own := res.Diagnostics[0], res.Diagnostics[1]; lib.Severity != protocol.SeverityInfo || own.Severity != protocol.SeverityWarning || own.Message != "unused" {
		t.Errorf("the library's %+v, the project's %+v", lib, own)
	}
}
