package osfile

import (
	"io/fs"
	"os"
	"runtime"
	"testing"
)

func TestVolumeSpace(t *testing.T) {
	cases := []struct {
		name string
		path string
		ok   bool
	}{
		{"a directory", t.TempDir(), true},
		{"a path that does not exist", t.TempDir() + "/no/such/dir", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := VolumeSpace(c.path)
			if (err == nil) != c.ok {
				t.Fatalf("VolumeSpace(%s) err = %v, want ok %v", c.path, err, c.ok)
			}
			if c.ok && (s.Total <= 0 || s.Free < 0 || s.Free > s.Total) {
				t.Errorf("VolumeSpace(%s) = %+v: want 0 <= free <= total, total > 0", c.path, s)
			}
		})
	}
}

func TestHardLinkID(t *testing.T) {
	dir := t.TempDir()
	a, b, c := dir+"/a", dir+"/b", dir+"/c"
	if err := os.WriteFile(a, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(c, []byte("y"), 0o600)
	linked := os.Link(a, b) == nil
	stat := func(p string) fs.FileInfo {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	ia, oka := HardLinkID(stat(a))
	ib, okb := HardLinkID(stat(b))
	_, okc := HardLinkID(stat(c))
	if okc {
		t.Error("a file with one name has a link id")
	}
	if runtime.GOOS == "windows" || !linked {
		if oka || okb {
			t.Error("a link id where jk never links")
		}
		return
	}
	if !oka || !okb || ia != ib {
		t.Errorf("two names of one file: %v %v, %v %v", ia, oka, ib, okb)
	}
}
