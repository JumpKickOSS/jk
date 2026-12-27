package javapack_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A new project's jk image works on every system without a container engine: no template asks for
// the startup cache, which off Linux only an engine can train.
func TestTemplatesImageWithoutAnEngine(t *testing.T) {
	seen := 0
	for _, top := range []string{"jvm/plugins", "jvm/server/engine/templates"} {
		err := filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "target" {
				return filepath.SkipDir
			}
			if d.Name() != "jk.toml" || !strings.Contains(filepath.ToSlash(p), ".g8/src/main/g8/") {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			_, table, has := strings.Cut(string(b), "\n[java.image]\n")
			if !has {
				return nil
			}
			seen++
			table, _, _ = strings.Cut(table, "\n[")
			if !strings.Contains(table, "aot-cache = false") {
				t.Errorf("%s: want aot-cache = false in [java.image]", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen == 0 {
		t.Error("no template has a [java.image] table: is the tree elsewhere?")
	}
}
