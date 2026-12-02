package fstamp

import (
	"os"
	"path/filepath"
	"testing"
)

// The one-call stamp (GetFileInformationByName) is the handle route's stamp of the same file, and
// its FileInfo is os.Stat's: records stamped one way are checked the other way across releases and
// Windows builds. A link takes the ordinary route (os.Stat follows it).
func TestStatByNameMatchesHandleRoute(t *testing.T) {
	if !haveByName {
		t.Skip("GetFileInformationByName is not on this Windows (before build 26100)")
	}
	dir := t.TempDir()
	file, ro, sub := filepath.Join(dir, "a.txt"), filepath.Join(dir, "ro.txt"), filepath.Join(dir, "sub")
	for _, f := range []string{file, ro} {
		if err := os.WriteFile(f, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(ro, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o644) })
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{file, ro, sub} {
		fast, fi, ok := statFast(p)
		if !ok {
			t.Fatalf("%s: no one-call stamp", p)
		}
		ofi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		haveByName = false
		slow := Of(p, ofi)
		haveByName = true
		if fast != slow {
			t.Errorf("%s: by name %+v, by handle %+v", p, fast, slow)
		}
		if fast.Ino == 0 || fast.Dev == 0 || fast.Ctime == 0 {
			t.Errorf("%s: identity or change time missing: %+v", p, fast)
		}
		if fi.Name() != ofi.Name() || fi.Mode() != ofi.Mode() || fi.IsDir() != ofi.IsDir() || !fi.ModTime().Equal(ofi.ModTime()) || (!fi.IsDir() && fi.Size() != ofi.Size()) {
			t.Errorf("%s: FileInfo %v %v %v %d, os.Stat's %v %v %v %d", p, fi.Name(), fi.Mode(), fi.ModTime(), fi.Size(), ofi.Name(), ofi.Mode(), ofi.ModTime(), ofi.Size())
		}
		if both, _, err := Stat(p); err != nil || both != fast {
			t.Errorf("%s: Stat %+v %v", p, both, err)
		}
	}
	if _, _, err := Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Errorf("a missing file: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(file, link); err == nil {
		if _, _, ok := statFast(link); ok {
			t.Error("a link was stamped by name, not followed")
		}
		st, _, err := Stat(link)
		target, _, _ := Stat(file)
		if err != nil || st != target {
			t.Errorf("a link's stamp %+v (%v), its target's %+v", st, err, target)
		}
	}
}
