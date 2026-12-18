// Package releasetest lays out installed versions and trusted keys for tests of homes. No product
// binary imports it.
package releasetest

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/release"
)

// SealInstalled is release.WriteInstalled for a version a test lays out by hand: its SHA256SUMS lists
// archive with digest, signed by priv, whose public half the test's home must trust (TrustKey).
// Every release ships a FORM: one is written (this jk's form) when the test laid out none.
func SealInstalled(dir, archive, digest string, priv ed25519.PrivateKey) error {
	if _, err := os.Lstat(filepath.Join(dir, release.FormFile)); os.IsNotExist(err) {
		if err := os.WriteFile(filepath.Join(dir, release.FormFile), []byte(strconv.Itoa(release.Form)+"\n"), 0o644); err != nil {
			return err
		}
	}
	sums := []byte(digest + "  " + archive + "\n")
	return release.WriteInstalled(dir, archive, digest, sums, release.Sign(priv, sums))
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
