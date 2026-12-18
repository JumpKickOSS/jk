package releasetest

import (
	"crypto/ed25519"
	crand "crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// A version sealed with a key the home trusts verifies; with another key, or none trusted, it does
// not.
func TestSealAndTrust(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(crand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(crand.Reader)
	for _, tc := range []struct {
		name  string
		trust ed25519.PublicKey
		ok    bool
	}{
		{"the sealing key", pub, true},
		{"another key", otherPub, false},
		{"none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := filepath.Join(home, "versions", "1.0.0")
			if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bin", "jk"), []byte("jk"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := SealInstalled(dir, "jk-1.0.0.tar.gz", strings.Repeat("0", 64), priv); err != nil {
				t.Fatal(err)
			}
			if tc.trust != nil {
				if err := TrustKey(home, tc.trust); err != nil {
					t.Fatal(err)
				}
				if err := TrustKey(home, tc.trust); err != nil {
					t.Errorf("a key trusted twice: %v", err)
				}
			}
			if err := release.VerifyInstalled(home, "1.0.0", nil); (err == nil) != tc.ok {
				t.Errorf("VerifyInstalled: %v, want ok %v", err, tc.ok)
			}
		})
	}
}
