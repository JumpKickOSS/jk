package action

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFoldCollision(t *testing.T) {
	for _, tc := range []struct {
		names []string
		clash bool
	}{
		{[]string{"a/x", "a/y", "b"}, false},
		{[]string{"a/", "a/x", "a/"}, false},
		{[]string{"Readme", "README"}, true},
		{[]string{"a", "a/x"}, true},      // a file with an entry under it
		{[]string{"A/x", "a/y"}, true},    // one directory, written two ways
		{[]string{"a/x", "A"}, true},      // a file in a directory's place
		{[]string{"café", "café"}, true}, // NFC and NFD
		{[]string{"x.", "x"}, true},       // Windows drops the trailing dot
		{[]string{"d /x", "d/y"}, true},   // and the trailing space
		{[]string{"a/b/c", "a/B/d"}, true},
		{[]string{"\u212Aey", "key"}, true}, // the Kelvin sign is a K
		{[]string{"\u017Fet", "Set"}, true}, // the long s is an s
		{[]string{"\u00c9t\u00e9", "\u00e9t\u00e9"}, true},
		{[]string{"\u65e5\u672c", "\u4e2d\u56fd"}, false}, // names in other scripts stay apart
		{[]string{"@member/x", "@member/y"}, false},
	} {
		a, b := FoldCollision(tc.names)
		if got := a != "" || b != ""; got != tc.clash {
			t.Errorf("FoldCollision(%q) = %q, %q; want a clash %v", tc.names, a, b, tc.clash)
		}
	}
}

// A record whose outputs are one path on a case-insensitive file system is not restored, on any
// platform: the action runs instead of one file landing over another.
func TestRestoreRefusesOutputsThatCollideByCase(t *testing.T) {
	f := newFixture(t)
	base := f.tree(filepath.Join(f.dir, "target"), map[string]string{"Foo.class": "a", "foo.class": "b", "ok/x": "x"})
	spec := mustBuild(t, NewKey("package:jar").Task("p@1").Producer("p"))
	r, err := f.cache.StoreFiles(ctx, spec, base, []string{filepath.Join(base, "Foo.class"), filepath.Join(base, "foo.class")})
	if err != nil {
		t.Skip("this file system folds case:", err)
	}
	dst := filepath.Join(f.dir, "dst")
	if ok, _ := f.cache.RestoreFiles(ctx, r, dst, false); ok {
		t.Fatal("restored a record whose outputs collide by case")
	}
	if ok, _ := f.cache.RestoreMapped(ctx, r, func(rel string) string { return filepath.Join(dst, rel) }); ok {
		t.Fatal("restored (mapped) a record whose outputs collide by case")
	}
	if ok, _ := f.cache.RestoreTree(ctx, r, dst, RestoreOptions{}); ok {
		t.Fatal("restored (tree) a record whose outputs collide by case")
	}
}

// The same refusal where it matters, on a file system that folds case (macOS, Windows), where the
// test above cannot write its two outputs and skips: a record made elsewhere (a case-sensitive
// machine, a remote cache) is given here by renaming one output of a stored record. Nothing of it
// lands in the destination.
func TestRestoreRefusesCaseCollidingRecordFromElsewhere(t *testing.T) {
	f := newFixture(t)
	base := f.tree(filepath.Join(f.dir, "target"), map[string]string{"Foo.class": "a", "bar.class": "b"})
	spec := mustBuild(t, NewKey("package:jar").Task("p@2").Producer("p"))
	r, err := f.cache.StoreFiles(ctx, spec, base, []string{filepath.Join(base, "Foo.class"), filepath.Join(base, "bar.class")})
	if err != nil {
		t.Fatal(err)
	}
	r.Outputs["foo.class"] = r.Outputs["bar.class"]
	delete(r.Outputs, "bar.class")
	dst := filepath.Join(f.dir, "dst")
	if ok, _ := f.cache.RestoreFiles(ctx, r, dst, false); ok {
		t.Fatal("restored a record whose outputs collide by case")
	}
	if ok, _ := f.cache.RestoreMapped(ctx, r, func(rel string) string { return filepath.Join(dst, rel) }); ok {
		t.Fatal("restored (mapped) a record whose outputs collide by case")
	}
	if ok, _ := f.cache.RestoreTree(ctx, r, dst, RestoreOptions{}); ok {
		t.Fatal("restored (tree) a record whose outputs collide by case")
	}
	if ents, _ := os.ReadDir(dst); len(ents) != 0 {
		t.Fatalf("a refused restore wrote %d entries", len(ents))
	}
	// The control: the same record with the renamed output not colliding is restored.
	r.Outputs["baz.class"] = r.Outputs["foo.class"]
	delete(r.Outputs, "foo.class")
	if ok, err := f.cache.RestoreFiles(ctx, r, dst, false); !ok {
		t.Fatalf("the record without a collision was not restored: %v", err)
	}
}
