package cas

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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
