package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
)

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

// index writes and signs the release index: a first one from none, then changes to the served one
// (a release, a withdrawal, a tombstone), each verified against the signing key; a served index
// under another key is refused.
func TestIndexCommand(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "release.key")
	if err := cmdKeygen([]string{"-out", key, "-pub", filepath.Join(dir, "release.pub")}); err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(dir, "site")
	run := func(args ...string) error {
		stdout := os.Stdout
		os.Stdout, _ = os.Open(os.DevNull)
		defer func() { os.Stdout = stdout }()
		return cmdIndex(context.Background(), append([]string{"-site", site, "-key-file", key}, args...))
	}
	if err := run("-from", "none", "-version", "0.74.0"); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, err := os.ReadFile(filepath.Join(site, "latest", "INDEX"))
		if err != nil {
			t.Fatal(err)
		}
		_, rest, _ := strings.Cut(string(b), "\n")
		if p, r, ok := strings.Cut(rest, "\n"); ok && strings.HasPrefix(p, "previous ") {
			rest = r
		}
		return rest
	}
	form := strconv.Itoa(release.Form)
	rs := " " + strconv.Itoa(release.ReadsSince)
	if got, want := read(), "form "+form+" 0.74.0 live\nrelease 0.74.0 "+form+rs+"\n"; got != want {
		t.Fatalf("first index: %q, want %q", got, want)
	}
	time.Sleep(1100 * time.Millisecond) // a new index is issued a second after the served one
	if err := run("-from", site, "-version", "0.74.1"); err != nil {
		t.Fatal(err)
	}
	// A successor that is not served and signed is refused.
	time.Sleep(1100 * time.Millisecond)
	if err := run("-from", site, "-withdraw", "v0.74.0=0.74.1"); err == nil || !strings.Contains(err.Error(), "served and signed") {
		t.Fatalf("a withdrawal onto an unpublished successor: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(site, "0.74.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(site, "0.74.1", "SHA256SUMS"), []byte(strings.Repeat("0", 64)+"  x.tar.gz\n"), 0o644)
	if err := cmdSign([]string{"-site", site, "-version", "0.74.1", "-key-file", key}); err != nil {
		t.Fatal(err)
	}
	if err := run("-from", site, "-withdraw", "v0.74.0=0.74.1", "-defunct", "7=2027-01-14"); err == nil || !strings.Contains(err.Error(), "no form 7") {
		t.Fatalf("a tombstone of no form: %v", err)
	}
	if err := run("-from", site, "-withdraw", "v0.74.0=0.74.1"); err != nil {
		t.Fatal(err)
	}
	if got, want := read(), "form "+form+" 0.74.1 live\nrelease 0.74.0 "+form+rs+"\nrelease 0.74.1 "+form+rs+"\nwithdrawn 0.74.0 0.74.1\n"; got != want {
		t.Fatalf("changed index: %q, want %q", got, want)
	}
	if err := run("-from", site, "-withdraw", "0.74.0"); err == nil || !strings.Contains(err.Error(), "VERSION=SUCCESSOR") {
		t.Errorf("a withdrawal without a successor: %v", err)
	}
	other := filepath.Join(dir, "other.key")
	if err := cmdKeygen([]string{"-out", other, "-pub", filepath.Join(dir, "other.pub")}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_RELEASE_KEYS", "")
	if err := cmdIndex(context.Background(), []string{"-site", t.TempDir(), "-key-file", other, "-keys", "", "-from", site}); err == nil || !strings.Contains(err.Error(), "trusted") {
		t.Errorf("a served index under another key: %v", err)
	}
}

// verify -served refuses a site whose served pair does not verify and names --repair; with
// -repair-from the kept copy of the last served index that verified, an index made from it is
// accepted, one made from another is not, and a repair over a site that verifies is refused.
func TestVerifyRepairFrom(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	ks := release.Keys{pub}
	ctx := context.Background()
	first, err := dist.UpdateIndex(nil, "", dist.IndexChange{Version: "0.74.0", Form: 1}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	keptDir := t.TempDir()
	kept := filepath.Join(keptDir, "INDEX")
	if err := os.WriteFile(kept, first.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kept+".sig", release.Sign(priv, first.Bytes()), 0o644); err != nil {
		t.Fatal(err)
	}
	next, err := dist.UpdateIndex(first, release.IndexDigest(first.Bytes()), dist.IndexChange{Version: "0.74.1", Form: 1}, time.Unix(101, 0))
	if err != nil {
		t.Fatal(err)
	}
	other, err := dist.UpdateIndex(nil, "", dist.IndexChange{Version: "0.74.2", Form: 1}, time.Unix(102, 0))
	if err != nil {
		t.Fatal(err)
	}
	// A half-finished upload: the new INDEX served beside the old signature.
	broken := t.TempDir()
	if err := dist.WriteIndex(broken, first, priv); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "latest", "INDEX"), next.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	good := t.TempDir()
	if err := dist.WriteIndex(good, first, priv); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, served, repair string
		ix                   *release.Index
		err                  string
	}{
		{"broken, no repair", broken, "", next, "--repair"},
		{"broken, repaired from the kept copy", broken, kept, next, ""},
		{"broken, an index not made from the kept copy", broken, kept, other, "another index"},
		{"broken, no kept signature", broken, filepath.Join(t.TempDir(), "INDEX"), next, "-repair-from"},
		{"verifies, no repair", good, "", next, ""},
		{"verifies, repair refused", good, kept, next, "nothing to repair"},
	} {
		err := followsServed(ctx, tc.served, tc.repair, ks, tc.ix)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}
