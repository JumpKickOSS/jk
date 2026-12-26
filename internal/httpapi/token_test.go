package httpapi

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadOrMintToken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state", "http.token")
	first, err := LoadOrMintToken(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 43 || strings.ContainsAny(first, "+/=") {
		t.Fatalf("token %q is not 32 bytes of base64url", first)
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("token file mode %v %v", fi.Mode(), err)
		}
		di, _ := os.Stat(filepath.Dir(path))
		if di.Mode().Perm() != 0o700 {
			t.Fatalf("token dir mode %v", di.Mode())
		}
	}
	again, err := LoadOrMintToken(path, nil)
	if err != nil || again != first {
		t.Fatalf("a restart keeps the token: %q %q %v", again, first, err)
	}
	// A blank file is minted over; one others could read is replaced.
	if err := os.WriteFile(path, []byte("  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	minted, err := LoadOrMintToken(path, nil)
	if err != nil || minted == first || minted == "" {
		t.Fatalf("blank file: %q %v", minted, err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		fresh, err := LoadOrMintToken(path, nil)
		if err != nil || fresh == minted || fresh == "" {
			t.Fatalf("a token others could read is still used: %q %v", fresh, err)
		}
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Fatalf("its file is %v", fi.Mode())
		}
		if kept, err := LoadOrMintToken(path, nil); err != nil || kept != fresh {
			t.Fatalf("the new one is kept: %q %q %v", kept, fresh, err)
		}
	}
	// The daemon's own owner-only writer is used when given.
	var wrote string
	other := filepath.Join(dir, "other.token")
	tok, err := LoadOrMintToken(other, func(p string, data []byte) error {
		wrote = p
		return os.WriteFile(p, data, 0o600)
	})
	if err != nil || wrote != other || tok == "" {
		t.Fatalf("custom writer: %q %q %v", wrote, tok, err)
	}
	a, _ := NewToken()
	b, _ := NewToken()
	if a == b {
		t.Fatal("two tokens alike")
	}
}
