package action

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

// RestoreNew lays a record's files down where nothing is, each directory made once, the files
// copied (never the blobs themselves, even under a cache that may link), only those place maps;
// a record missing a blob restores nothing and leaves none of what it laid.
func TestRestoreNew(t *testing.T) {
	f := newFixture(t, WithMaterializeMode(cas.CloneLinkOrCopy))
	files := map[string]string{"a/b/c.js": "c", "a/d.js": "d", "e/f/g/h.js": "h", "skip.txt": "s"}
	base := f.tree(filepath.Join(f.dir, "src"), files)
	var paths []string
	for rel := range files {
		paths = append(paths, filepath.Join(base, filepath.FromSlash(rel)))
	}
	r, err := f.cache.StoreFiles(ctx, f.spec("restore-new"), base, filesAt(paths...))
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(f.dir, "dst")
	place := func(rel string) string {
		if rel == "skip.txt" {
			return ""
		}
		return filepath.Join(dst, filepath.FromSlash(rel))
	}
	if ok, err := f.cache.RestoreNew(ctx, r, place); !ok || err != nil {
		t.Fatalf("not restored: %v", err)
	}
	for rel, body := range files {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(rel)))
		if rel == "skip.txt" {
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s was laid down though place left it out", rel)
			}
			continue
		}
		if err != nil || string(got) != body {
			t.Errorf("%s: %q %v", rel, got, err)
		}
		fi, _ := os.Stat(filepath.Join(dst, filepath.FromSlash(rel)))
		bi, _ := os.Stat(f.store.Path(r.Outputs[rel].Blob))
		if os.SameFile(fi, bi) {
			t.Errorf("%s is the blob itself", rel)
		}
	}

	// A blob rotten in the store, found while laying the tree down: nothing restored, none of what
	// was laid left.
	bp := f.store.Path(r.Outputs["e/f/g/h.js"].Blob)
	_ = os.Chmod(bp, 0o600)
	if err := os.WriteFile(bp, []byte("rotted"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.dir, "other")
	if ok, _ := f.cache.RestoreNew(ctx, r, func(rel string) string { return filepath.Join(other, filepath.FromSlash(rel)) }); ok {
		t.Fatal("a record with a corrupt blob was restored")
	}
	_ = filepath.WalkDir(other, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			t.Errorf("a restore cut short left %s", p)
		}
		return nil
	})
}
