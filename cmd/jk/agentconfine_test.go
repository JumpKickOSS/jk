package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentArgumentsStayInTheWorkspace(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	member := filepath.Join(ws, "api")
	other := filepath.Join(base, "other")
	for _, d := range []string{member, other, filepath.Join(ws, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		env     map[string]string
		argv    []string
		config  string
		refused bool
	}{
		{"an agent, no paths", map[string]string{"CLAUDECODE": "1"}, []string{"version"}, "", false},
		{"an agent, a member", map[string]string{"CLAUDECODE": "1"}, []string{"-C", "api", "version"}, "", false},
		{"an agent, another project", map[string]string{"CLAUDECODE": "1"}, []string{"-C", other, "version"}, "", true},
		{"an agent, up and out", map[string]string{"CODEX_SANDBOX": "seatbelt"}, []string{"--dir", "../other", "version"}, "", true},
		{"an agent, a config file outside", map[string]string{"GEMINI_CLI": "1"}, []string{"-D", filepath.Join(other, "jk.toml"), "version"}, "", true},
		{"an agent, a config file inside", map[string]string{"GEMINI_CLI": "1"}, []string{"-D", "api/jk.toml", "version"}, "", false},
		{"a person", nil, []string{"-C", other, "version"}, "", false},
		{"the operator turned it off", map[string]string{"CLAUDECODE": "1"}, []string{"-C", other, "version"}, "[agent]\nconfine = false\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.env)
			h.c.getwd = func() (string, error) { return ws, nil }
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(h.c.homeDir, "config.toml"), []byte(tc.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			code := h.run(tc.argv...)
			got := strings.Contains(h.err.String(), "jk: refused: ")
			if got != tc.refused || tc.refused && (code != 64 || !strings.Contains(h.err.String(), "ask the person") ||
				strings.Contains(h.err.String(), "confine = false") || strings.Contains(h.err.String(), "config.toml")) {
				t.Errorf("exit %d, stderr %q; want refused %v", code, h.err.String(), tc.refused)
			}
		})
	}
}
