package cas

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestMaterialize(t *testing.T) {
	small := []byte("small output")
	large := bytes.Repeat([]byte{0xab}, CloneMinBytes+17)
	tests := []struct {
		name       string
		data       []byte
		opt        MaterializeOptions
		wantMethod []Method // any of these, depending on the filesystem
		sameInode  bool
	}{
		{name: "a small blob is copied and hashed in one pass", data: small, wantMethod: []Method{Copied}},
		{name: "a large blob is cloned where it can be, else copied", data: large, opt: MaterializeOptions{Verify: true}, wantMethod: []Method{Cloned, Copied}},
		{name: "an executable is laid down 0755", data: small, opt: MaterializeOptions{Executable: true}, wantMethod: []Method{Copied}},
		{name: "link mode links a small blob", data: small, opt: MaterializeOptions{Mode: CloneLinkOrCopy, Verify: true}, wantMethod: []Method{Linked}, sameInode: true},
		{name: "link mode never links an executable", data: small, opt: MaterializeOptions{Mode: CloneLinkOrCopy, Executable: true}, wantMethod: []Method{Copied}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.opt.Mode == CloneLinkOrCopy && !linksAllowed {
				tt.wantMethod, tt.sameInode = []Method{Copied}, false
			}
			s := newStore(t)
			info, err := s.PutBytes(tt.data)
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(t.TempDir(), "out", "deep", "file")
			writeFile(t, dst, []byte("stale content to replace"))
			method, err := s.Materialize(info.Digest, dst, tt.opt)
			if err != nil {
				t.Fatal(err)
			}
			ok := false
			for _, m := range tt.wantMethod {
				ok = ok || m == method
			}
			if !ok {
				t.Fatalf("method = %v, want one of %v", method, tt.wantMethod)
			}
			got, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(got, tt.data) {
				t.Fatalf("content differs: %v", err)
			}
			a, _ := os.Stat(dst)
			b, _ := os.Stat(s.Path(info.Digest))
			if os.SameFile(a, b) != tt.sameInode {
				t.Fatalf("shares the blob's inode = %v, want %v", os.SameFile(a, b), tt.sameInode)
			}
			if runtime.GOOS == "windows" {
				return
			}
			want := os.FileMode(0o644)
			switch {
			case tt.sameInode:
				want = 0o400
			case tt.opt.Executable:
				want = 0o755
			}
			if a.Mode().Perm() != want {
				t.Fatalf("mode = %v, want %v", a.Mode().Perm(), want)
			}
			if tt.sameInode {
				// The read-only blob refuses a write through the link.
				if f, err := os.OpenFile(dst, os.O_WRONLY|os.O_TRUNC, 0); err == nil {
					f.Close()
					if os.Getuid() != 0 {
						t.Fatal("a write through a link reached the blob")
					}
				}
			}
		})
	}
}

func TestMaterializeOfACorruptBlobFailsAndDropsTheBlob(t *testing.T) {
	for _, size := range []int{12, CloneMinBytes + 3} {
		s := newStore(t)
		data := bytes.Repeat([]byte("z"), size)
		info, err := s.PutBytes(data)
		if err != nil {
			t.Fatal(err)
		}
		corrupt(t, s, info.Digest, bytes.Repeat([]byte("y"), size))
		dst := filepath.Join(t.TempDir(), "out")
		_, err = s.Materialize(info.Digest, dst, MaterializeOptions{Verify: true})
		if !errors.Is(err, ErrCorrupt) {
			t.Fatalf("size %d: err = %v, want ErrCorrupt", size, err)
		}
		if s.Has(info.Digest) {
			t.Fatal("the corrupt blob was kept")
		}
		if _, err := os.Stat(dst); err == nil {
			t.Fatal("a corrupt target was left behind")
		}
		if left := stagingFiles(t, filepath.Dir(dst)); len(left) != 0 {
			t.Fatalf("staging left behind: %v", left)
		}
	}
}

func TestMaterializeOfAnAbsentBlob(t *testing.T) {
	s := newStore(t)
	dst := filepath.Join(t.TempDir(), "out")
	_, err := s.Materialize(Sum([]byte("gone")), dst, MaterializeOptions{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestDefaultMaterializeNeverSharesTheBlobsInode(t *testing.T) {
	s := newStore(t)
	info, _ := s.PutBytes([]byte("compiled"))
	dst := filepath.Join(t.TempDir(), "Out.class")
	if _, err := s.Materialize(info.Digest, dst, MaterializeOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("rewritten in place"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(info.Digest); err != nil {
		t.Fatalf("an in-place rewrite of a restored file reached the blob: %v", err)
	}
}

// MaterializeNew creates the file where nothing is, without staging: a copy (or a clone at
// CloneMinBytes and over), never a hard link even when the mode asks for one, with the
// executable bit asked for; it refuses a place already taken and leaves it alone; a corrupt blob
// leaves nothing behind and is dropped.
func TestMaterializeNew(t *testing.T) {
	small := []byte("node_modules/x/index.js")
	large := bytes.Repeat([]byte{0xcd}, CloneMinBytes+3)
	cases := []struct {
		name string
		data []byte
		opt  MaterializeOptions
		want []Method
	}{
		{"small is copied", small, MaterializeOptions{}, []Method{Copied}},
		{"large is cloned where it can be", large, MaterializeOptions{Verify: true}, []Method{Cloned, Copied}},
		{"link mode still copies", small, MaterializeOptions{Mode: CloneLinkOrCopy}, []Method{Copied}},
		{"executable", small, MaterializeOptions{Executable: true}, []Method{Copied}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newStore(t)
			info, err := s.PutBytes(c.data)
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(t.TempDir(), "f")
			m, err := s.MaterializeNew(info.Digest, dst, c.opt)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(c.want, m) {
				t.Errorf("laid down %v, want one of %v", m, c.want)
			}
			if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, c.data) {
				t.Fatalf("content %d bytes, %v", len(got), err)
			}
			fi, _ := os.Stat(dst)
			bi, _ := os.Stat(s.Path(info.Digest))
			if os.SameFile(fi, bi) {
				t.Error("the file is the blob itself")
			}
			if runtime.GOOS != "windows" && (fi.Mode().Perm()&0o111 != 0) != c.opt.Executable {
				t.Errorf("mode %v, executable %v", fi.Mode(), c.opt.Executable)
			}
			if _, err := s.MaterializeNew(info.Digest, dst, c.opt); !errors.Is(err, fs.ErrExist) {
				t.Errorf("a second lay-down over it: %v, want it refused", err)
			}
			if got, _ := os.ReadFile(dst); !bytes.Equal(got, c.data) {
				t.Error("a refused lay-down touched the file there")
			}
		})
	}
	t.Run("corrupt", func(t *testing.T) {
		s := newStore(t)
		info, _ := s.PutBytes(small)
		p := s.Path(info.Digest)
		_ = os.Chmod(p, 0o600)
		if err := os.WriteFile(p, []byte("rotted"), 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(t.TempDir(), "f")
		if _, err := s.MaterializeNew(info.Digest, dst, MaterializeOptions{}); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("err %v, want ErrCorrupt", err)
		}
		if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a corrupt lay-down left %s (%v)", dst, err)
		}
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the corrupt blob was kept (%v)", err)
		}
	})
}
