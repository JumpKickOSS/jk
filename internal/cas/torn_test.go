package cas

import (
	"os"
	"testing"
)

// tear leaves blob d the way a power loss after an unsynced rename can: its name, short bytes.
func tear(t *testing.T, s *Store, d Digest, keep int) {
	t.Helper()
	p := s.Path(d)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b[:keep], 0o600); err != nil {
		t.Fatal(err)
	}
}

// A torn blob keeps its correct name; a writer that knows the size must not take it as stored,
// and a put of the right bytes must replace it (review C11).
func TestTornBlobIsReplacedNotReused(t *testing.T) {
	for _, put := range []struct {
		name string
		put  func(s *Store, b []byte) (Info, error)
	}{
		{"PutBytes", func(s *Store, b []byte) (Info, error) { return s.PutBytes(b) }},
		{"PutFileTrusted", func(s *Store, b []byte) (Info, error) {
			src := s.Root() + "-src"
			if err := os.WriteFile(src, b, 0o600); err != nil {
				return Info{}, err
			}
			return s.PutFileTrusted(src, Sum(b))
		}},
	} {
		t.Run(put.name, func(t *testing.T) {
			s, err := Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			body := []byte("a blob that a crash will tear in two")
			info, err := s.PutBytes(body)
			if err != nil {
				t.Fatal(err)
			}
			tear(t, s, info.Digest, 5)
			if _, ok := s.ReuseSize(info.Digest, int64(len(body))); ok {
				t.Fatal("a short blob was reused as stored")
			}
			if _, err := put.put(s, body); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(s.Path(info.Digest)); err != nil || string(got) != string(body) {
				t.Fatalf("after the put the blob reads %q, %v", got, err)
			}
			if _, ok := s.ReuseSize(info.Digest, int64(len(body))); !ok {
				t.Fatal("the repaired blob is not reused")
			}
		})
	}
}

func TestWriteFileDurable(t *testing.T) {
	p := t.TempDir() + "/f"
	if err := WriteFileDurable(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileDurable(p, []byte("y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "y\n" {
		t.Fatalf("%q", b)
	}
}

func TestSyncTree(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(root+"/a/b", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/a/b/f", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SyncTree(root); err != nil {
		t.Fatal(err)
	}
}
