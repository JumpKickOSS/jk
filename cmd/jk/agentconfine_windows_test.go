package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A jk an agent started refuses a -C or -D on a share, a device or a \\?\ path before anything
// opens it (192.0.2.1 routes nowhere: opening it would wait for SMB's timeout), naming why and
// not how to lift it; the operator's confine = false lets it through.
func TestAgentArgumentsOnRemoteVolumes(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{
		{"-C", `\\192.0.2.1\share\ws`, "version"},
		{"--dir", `\\?\UNC\192.0.2.1\share\ws`, "version"},
		{"-C", `//192.0.2.1/share/ws`, "version"},
		{"-D", `\\192.0.2.1\share\jk.toml`, "version"},
		{"-C", `\\.\pipe\jk-confine-test`, "version"},
	} {
		h := newHarness(t, map[string]string{"CLAUDECODE": "1"})
		h.c.getwd = func() (string, error) { return ws, nil }
		start := time.Now()
		code := h.run(argv...)
		d := time.Since(start)
		t.Logf("%v: exit %d in %s", argv, code, d)
		e := h.err.String()
		if code != 64 || !strings.Contains(e, "network share or a device") || !strings.Contains(e, "ask the person") ||
			strings.Contains(e, "confine = false") || strings.Contains(e, "config.toml") {
			t.Errorf("%v: exit %d, stderr %q", argv, code, e)
		}
		if d > 2*time.Second {
			t.Errorf("%v took %s: it tried to open the share", argv, d)
		}
	}
	h := newHarness(t, map[string]string{"CLAUDECODE": "1"})
	h.c.getwd = func() (string, error) { return ws, nil }
	if err := os.WriteFile(filepath.Join(h.c.homeDir, "config.toml"), []byte("[agent]\nconfine = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h.run("-C", `\\.\pipe\jk-confine-test`, "version"); strings.Contains(h.err.String(), "jk: refused: ") {
		t.Errorf("confine = false: %q", h.err.String())
	}
}
