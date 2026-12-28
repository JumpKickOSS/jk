package pipeline

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A file jk clean may not delete is named with the system's reason, without the call that met it.
func TestCleanNamesTheFileItCannotDelete(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "target", "lib")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "jk.toml"), []byte("name = \"w\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(dir, "a.jar")
	f, err := os.Create(jar) // on Windows, held: opened without sharing its deletion
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if runtime.GOOS != "windows" {
		if os.Geteuid() == 0 {
			t.Skip("root deletes from a read-only directory")
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o755)
	}
	p, err := New(Config{Home: t.TempDir(), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(t.Context())
	_, err = p.Clean(t.Context(), protocol.CleanParams{Dir: root})
	if err == nil {
		t.Fatal("cleaned a file it may not delete")
	}
	if !strings.Contains(err.Error(), "lib"+string(filepath.Separator)+"a.jar: ") || strings.Contains(err.Error(), "unlinkat") {
		t.Errorf("said %q", err)
	}
}
