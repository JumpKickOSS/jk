package pack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A peer that never started for a path its system's encoding lacks letters of says which path, and
// what to do; one that failed otherwise says nothing of it.
func TestAPeerThatCannotReadItsPathSaysSo(t *testing.T) {
	if acp := windows.GetACP(); acp != 1252 {
		t.Skipf("the cases are code page 1252's; this Windows has %d", acp)
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	tool, err := os.ReadFile(filepath.Join(sys, "where.exe"))
	if err != nil {
		t.Fatal(err)
	}
	for name, hinted := range map[string]bool{"Jörg": false, "日本": true} {
		exe := filepath.Join(t.TempDir(), name, "where.exe")
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, tool, 0o755); err != nil {
			t.Fatal(err)
		}
		ep, err := startEndpoint(peerSpec{label: "host toy", argv: []string{exe, "/nothing"}}, nil, t.Logf)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(ep.close)
		if how := ep.gone(); strings.Contains(how, "it cannot read "+exe) != hinted || strings.Contains(how, "set JK_HOME") != hinted {
			t.Errorf("under %s: %s; want the hint %v", name, how, hinted)
		}
	}
}
