package main

import (
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// TestRelUnder: a path jkd reported (real) relative to the working directory as the shell spells
// it (through a link): compared as written, then by their real paths.
func TestRelUnder(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "ws", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	realWs := osfile.RealPath(filepath.Join(real, "ws"))
	tests := []struct {
		name, base, p, want string
		ok                  bool
	}{
		{"the same text", filepath.Join(link, "ws"), filepath.Join(link, "ws"), ".", true},
		{"below, as written", filepath.Join(link, "ws"), filepath.Join(link, "ws", "app"), "app", true},
		{"jkd's real root from the link", filepath.Join(link, "ws"), realWs, ".", true},
		{"jkd's real member from the link", filepath.Join(link, "ws"), filepath.Join(realWs, "app"), "app", true},
		{"a file to be made below", filepath.Join(link, "ws"), filepath.Join(realWs, "app", "new.txt"), filepath.Join("app", "new.txt"), true},
		{"above", filepath.Join(link, "ws", "app"), realWs, "", false},
		{"beside", filepath.Join(link, "ws", "app"), filepath.Join(realWs, "other"), "", false},
		{"a name that starts with dots", filepath.Join(link, "ws"), filepath.Join(link, "ws", "..app"), "..app", true},
		{"elsewhere", filepath.Join(link, "ws"), filepath.Join(base, "x"), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := relUnder(tt.base, tt.p)
			if got != tt.want || ok != tt.ok {
				t.Errorf("relUnder(%s, %s) = %q, %v; want %q, %v", tt.base, tt.p, got, ok, tt.want, tt.ok)
			}
			want := tt.want
			if !tt.ok {
				want = tt.p
			}
			if got := relWithin(tt.base, tt.p); got != want {
				t.Errorf("relWithin = %q, want %q", got, want)
			}
		})
	}
}
