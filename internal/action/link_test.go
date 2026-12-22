package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/osfile/osfiletest"
)

// An output directory that is a link (a junction on Windows) is stored, pruned and restored as the
// directory it leads to.
func TestAnOutputDirectoryThatIsALink(t *testing.T) {
	f := newFixture(t)
	c := f.cache
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "out")
	osfiletest.DirLink(t, real, link)
	put := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(real, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a")
	r, err := c.StoreTree(context.Background(), f.spec("app:compile"), link, StoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(real, "a")); err != nil {
		t.Fatal(err)
	}
	put("stale")
	if ok, err := c.RestoreTree(context.Background(), r, link, RestoreOptions{}); err != nil || !ok {
		t.Fatalf("restore: %v %v", ok, err)
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "a" {
		t.Errorf("the directory holds %v, want a alone", ents)
	}
}
