package main

import (
	"os"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// With neither JK_HOME nor a user's home every verb that uses a home is refused before it reads a
// file or dials the daemon; help and the version answer.
func TestNoHomeIsRefused(t *testing.T) {
	ws := t.TempDir()
	t.Chdir(ws)
	for _, tt := range []struct {
		name string
		argv []string
		env  map[string]string
		code int
		out  string // in stdout
	}{
		{"build", []string{"build"}, nil, tui.ExitConfig, ""},
		{"an empty HOME", []string{"status"}, map[string]string{transport.UserHomeVar(): "", "JK_HOME": ""}, tui.ExitConfig, ""},
		{"the daemon group", []string{"daemon", "start"}, nil, tui.ExitConfig, ""},
		{"a pack's verb", []string{"publish"}, nil, tui.ExitConfig, ""},
		{"JSON lines", []string{"build", "-O", "jsonl"}, nil, tui.ExitConfig, transport.UserHomeVar() + " is not set"},
		{"--version", []string{"--version"}, nil, 0, "jk " + version},
		{"version", []string{"version"}, nil, 0, "jk " + version},
		{"--help", []string{"--help"}, nil, 0, "build"},
		{"a verb's help", []string{"build", "--help"}, nil, 0, "build"},
		{"bare", nil, nil, 0, "build"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, tt.env)
			h.c.homeDir = ""
			if code := h.run(tt.argv...); code != tt.code {
				t.Errorf("exit %d, want %d: %q %q", code, tt.code, h.out.String(), h.err.String())
			}
			if !strings.Contains(h.out.String(), tt.out) {
				t.Errorf("stdout %q", h.out.String())
			}
			if said := h.out.String() + h.err.String(); tt.code != 0 && !(strings.Contains(said, transport.UserHomeVar()) && strings.Contains(said, "JK_HOME")) {
				t.Errorf("the refusal names no remedy: %q", said)
			}
			if h.d.dials != 0 {
				t.Error("it dialled the daemon")
			}
			if ents, _ := os.ReadDir(ws); len(ents) != 0 {
				t.Errorf("it wrote %v", ents)
			}
		})
	}
}
