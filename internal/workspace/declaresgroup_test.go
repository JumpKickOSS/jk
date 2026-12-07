package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeclaresGroup(t *testing.T) {
	for _, c := range []struct {
		name, manifest string
		want           bool
	}{
		{"group root", "[workspaces]\nmembers = [\"a\"]\n", true},
		{"workspace", "[workspace]\nmembers = [\"a\"]\n", false},
		{"project", "name = \"p\"\n", false},
		{"no manifest", "", false},
		{"unparsable", "[workspaces\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.manifest != "" {
				if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(c.manifest), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := DeclaresGroup(dir); got != c.want {
				t.Errorf("DeclaresGroup = %v, want %v", got, c.want)
			}
		})
	}
}
