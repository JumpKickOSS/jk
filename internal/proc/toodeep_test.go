package proc

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTooDeep(t *testing.T) {
	within := `C:\` + strings.Repeat("a", windowsDirMax-4) + "é"
	for _, tt := range []struct {
		dir     string
		windows bool
		want    string
	}{
		{"", true, ""},
		{within, true, ""},
		{within + "b", true, "longer than 258 characters, and this one has 259"},
		{within + "b", false, ""},
	} {
		err := tooDeep(tt.dir, tt.windows)
		if (err != nil) != (tt.want != "") || err != nil && (!strings.Contains(err.Error(), tt.want) || !strings.HasPrefix(err.Error(), tt.dir+": ")) {
			t.Errorf("%d characters, windows %v: %v, want %q", len(tt.dir), tt.windows, err, tt.want)
		}
	}
}

// The child is refused by the length, where the system would call the directory's name invalid.
func TestStartInADeepDirectory(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has the limit")
	}
	dir := filepath.Join(t.TempDir(), strings.Repeat("d", 120), strings.Repeat("e", 120))
	_, err := Run(t.Context(), Spec{Argv: []string{"cmd", "/c", "exit"}, Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "longer than 258 characters") {
		t.Errorf("started in %d characters: %v", len(dir), err)
	}
}
