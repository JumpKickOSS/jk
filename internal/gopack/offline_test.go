package gopack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A module that an offline build lacks is said as jk's answer, the go command's own after it; the
// same line of an online build (GOPROXY=off is then the person's own) stays the go command's.
func TestOfflineModule(t *testing.T) {
	const line = "main.go:3:8: module lookup disabled by GOPROXY=off"
	dir := t.TempDir()
	report := filepath.Join(dir, "report.json")
	if err := os.WriteFile(report, []byte(`{"ImportPath":"app","Action":"build-output","Output":"`+line+`\n"}`+"\n"+`{"ImportPath":"app","Action":"build-fail"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, offline := range []bool{true, false} {
		p := New(Options{})
		p.planOffline = map[string]bool{".": offline}
		res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Member: ".", Format: FormatBuildJSON, Reports: []string{report}})
		if err != nil || len(res.Diagnostics) != 1 {
			t.Fatalf("%+v, %v", res, err)
		}
		m := res.Diagnostics[0].Message
		if got := strings.HasPrefix(m, protocol.NotHere("a module the go command needs")); got != offline || !strings.Contains(m, "GOPROXY=off") {
			t.Errorf("offline %v: %q", offline, m)
		}
	}
}
