package front

import (
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// An elevated daemon does not take the HTTP token on disk (an unelevated process may have read
// it): it mints its own, once per process, and the front removes it on Close.
func TestElevatedDaemonMintsAnEphemeralHTTPToken(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	path := filepath.Join(t.TempDir(), "daemon", "jkd.http-token")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("read-by-anyone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok, ephemeral, err := LoadHTTPToken(path)
	if err != nil || !ephemeral || tok == "" || tok == "read-by-anyone" {
		t.Fatalf("LoadHTTPToken = %q, %v, %v; want a fresh ephemeral token", tok, ephemeral, err)
	}
	again, _, err := LoadHTTPToken(path)
	if err != nil || again != tok {
		t.Fatalf("second LoadHTTPToken = %q, %v; want the same token", again, err)
	}
}
