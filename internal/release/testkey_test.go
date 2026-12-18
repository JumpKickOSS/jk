package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// testReleaseKey signs the SHA256SUMS of the versions the tests lay out by hand.
var testReleaseKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))

// own is the test's home as a jk installed in it owns it (its bin made when absent).
func own(t testing.TB, home string) Owned {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	o, err := Own(home, filepath.Join(home, "bin", exeName("jk")))
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// SealInstalled is WriteInstalled for a version a test lays out by hand: its SHA256SUMS lists
// archive with digest, signed by priv, whose public half the test's home must trust (TrustKey).
// Every release ships a FORM: one is written (this jk's form) when the test laid out none.
func SealInstalled(dir, archive, digest string, priv ed25519.PrivateKey) error {
	if _, err := os.Lstat(filepath.Join(dir, FormFile)); os.IsNotExist(err) {
		if err := os.WriteFile(filepath.Join(dir, FormFile), []byte(strconv.Itoa(Form)+"\n"), 0o644); err != nil {
			return err
		}
	}
	sums := []byte(digest + "  " + archive + "\n")
	return WriteInstalled(dir, archive, digest, sums, Sign(priv, sums))
}

// TrustKey adds pub to [release] trusted-keys in home's config.toml (a test's home).
func TrustKey(home string, pub ed25519.PublicKey) error {
	p := filepath.Join(home, "config.toml")
	b, _ := os.ReadFile(p)
	k := base64.StdEncoding.EncodeToString(pub)
	if strings.Contains(string(b), k) {
		return nil
	}
	if strings.Contains(string(b), "trusted-keys") {
		return fmt.Errorf("%s names trusted keys already: add %s there", p, k)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return err
	}
	add := "trusted-keys = [\"" + k + "\"]\n"
	if i := strings.Index(string(b), "[release]\n"); i >= 0 {
		j := i + len("[release]\n")
		return os.WriteFile(p, []byte(string(b[:j])+add+string(b[j:])), 0o644)
	}
	return os.WriteFile(p, []byte("[release]\n"+add+"\n"+string(b)), 0o644)
}
