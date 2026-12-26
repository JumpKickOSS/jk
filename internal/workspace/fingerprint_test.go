package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

func TestFingerprint(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":           "name = \"ws\"\n[workspace]\nmembers = [\"libs/*\", \"cli\"]\n[java]\nversion = 25\n",
		"libs/a/jk.toml":    "name = \"a\"\n",
		"cli/go.mod":        "module cli\n",
		"cli/main.go":       "package main\n",
		"libs/a/src/x.java": "class X {}\n",
	})
	// Age every file past the racy window so an unchanged stat is trusted.
	old := time.Now().Add(-time.Hour)
	filepath.Walk(root, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })

	steps := []struct {
		name    string
		edit    func()
		changed bool
	}{
		{"nothing", func() {}, false},
		{"a source file", func() { writeTree(t, root, map[string]string{"cli/main.go": "package main // edited\n"}) }, false},
		{"a file touched but unchanged", func() {
			now := time.Now()
			os.Chtimes(filepath.Join(root, "libs/a/jk.toml"), now, now)
		}, false},
		{"a manifest edited to the same size, its mtime put back", func() {
			writeTree(t, root, map[string]string{"libs/a/jk.toml": "name = \"b\"\n"})
			os.Chtimes(filepath.Join(root, "libs/a/jk.toml"), old, old)
		}, true},
		{"a member manifest", func() { writeTree(t, root, map[string]string{"libs/a/jk.toml": "name = \"a2\"\n"}) }, true},
		{"a native truth file", func() { writeTree(t, root, map[string]string{"cli/go.mod": "module cli2\n"}) }, true},
		{"a new member under a glob", func() { writeTree(t, root, map[string]string{"libs/b/jk.toml": "name = \"b\"\n"}) }, true},
		{"a new native file in a member", func() { writeTree(t, root, map[string]string{"cli/package.json": "{}"}) }, true},
		{"the lock appearing", func() { writeTree(t, root, map[string]string{LockName: "# lock\n"}) }, true},
		{"a jk.toml appearing in a native member", func() { writeTree(t, root, map[string]string{"cli/jk.toml": "[config]\nquiet = true\n"}) }, true},
	}
	for _, s := range steps {
		w := load(t, root)
		filepath.Walk(root, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })
		w = load(t, root)
		s.edit()
		got, err := w.Fingerprint().Changed()
		if err != nil {
			t.Fatal(err)
		}
		if got != s.changed {
			t.Errorf("%s: Changed() = %v, want %v", s.name, got, s.changed)
		}
	}
}

func TestFingerprintString(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"jk.toml": "name = \"x\"\n[java]\nversion = 25\n"})
	a, b := load(t, root).Fingerprint(), load(t, root).Fingerprint()
	if a.String() != b.String() || a.Len() == 0 {
		t.Fatalf("same tree, different stamps: %s %s", a, b)
	}
	writeTree(t, root, map[string]string{"jk.toml": "name = \"y\"\n[java]\nversion = 25\n"})
	if load(t, root).Fingerprint().String() == a.String() {
		t.Fatal("an edit kept the stamp")
	}
}

// A member made while a load runs, after its directory was listed, is not in the workspace, and the
// load's fingerprint says so: the directory is stamped before it is listed. One made in the same
// clock tick as the stamp leaves the stamp as it was, and is found by the directory's names.
func TestFingerprintSeesAMemberMadeDuringTheLoad(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"libs/a/jk.toml": "name = \"a\"\n"})
	libs := filepath.Join(root, "libs")
	for _, sameTick := range []bool{false, true} {
		start := time.Now()
		if !sameTick {
			old := start.Add(-time.Hour)
			if err := os.Chtimes(libs, old, old); err != nil {
				t.Fatal(err)
			}
		}
		l := newDirLister()
		listed := len(l.list(libs))
		name := map[bool]string{false: "b", true: "c"}[sameTick]
		writeTree(t, root, map[string]string{"libs/" + name + "/jk.toml": "name = \"x\"\n"})
		print, err := stamp(start, l.listed(), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if sameTick {
			st, _, err := fstamp.Stat(libs)
			if err != nil {
				t.Fatal(err)
			}
			print.entries[0].stamp = st // as a coarse clock would have left it
		}
		if changed, err := print.Changed(); err != nil || !changed {
			t.Errorf("same tick %v: %d listed, then one more made: Changed() = %v %v", sameTick, listed, changed, err)
		}
	}
	// Close to the last write, and nothing made since: not changed.
	print, err := Stamp(nil, []string{libs})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := print.Changed(); err != nil || changed {
		t.Errorf("nothing made: Changed() = %v %v", changed, err)
	}
}
