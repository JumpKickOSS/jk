package release

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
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
