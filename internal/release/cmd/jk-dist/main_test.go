package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
)

// TestNoticesUpToDate regenerates THIRD_PARTY_NOTICES.md and compares it with the checked-in
// file: a dependency or a vendored asset that changed without its notice fails here.
func TestNoticesUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("lists every platform's module graph")
	}
	root, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	want, err := RootNotices(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, NoticesFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date: run go run ./internal/release/cmd/jk-dist notices", NoticesFile)
	}
}

// keygen -out FILE -pub FILE prints nothing: the key is made by redirection, unseen, and only
// the public key is read. The private file is 0600, never overwritten, and signs what the public
// key verifies.
func TestKeygenPrintsNothing(t *testing.T) {
	dir := t.TempDir()
	priv, pub := filepath.Join(dir, "release.key"), filepath.Join(dir, "release.pub")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	err = cmdKeygen([]string{"-out", priv, "-pub", pub})
	os.Stdout = stdout
	w.Close()
	printed, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(printed) != 0 {
		t.Errorf("keygen printed %d bytes", len(printed))
	}
	fi, err := os.Stat(priv)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("the private key is %v, want 0600", fi.Mode().Perm())
	}
	seed, _ := os.ReadFile(priv)
	k, err := dist.ParsePrivateKey(string(seed))
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := os.ReadFile(pub)
	keys, err := release.ParseKeys(strings.TrimSpace(string(pk)))
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.Verify([]byte("x"), release.Sign(k, []byte("x"))); err != nil {
		t.Errorf("the public file does not verify the private key's signature: %v", err)
	}
	if err := cmdKeygen([]string{"-out", priv}); err == nil {
		t.Error("keygen overwrote a key")
	}
	if again, _ := os.ReadFile(priv); !bytes.Equal(again, seed) {
		t.Error("the key file changed")
	}
}
