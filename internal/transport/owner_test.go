package transport

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The client trusts an endpoint and token only from files this user owns (review C15: on
// Windows a planted endpoint let another user answer env/ask).
func TestOwnedByMe(t *testing.T) {
	f := filepath.Join(t.TempDir(), "endpoint")
	if err := os.WriteFile(f, []byte("127.0.0.1:1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ownedByMe(f); err != nil {
		t.Fatalf("own file: %v", err)
	}
	if err := ownedByMe(f + ".missing"); !os.IsNotExist(err) {
		t.Errorf("missing file: %v", err)
	}
	// /usr, not /: a sandbox's root (bwrap's, the merge gate's) is a directory of the caller's own.
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		if err := ownedByMe("/usr"); err == nil || !strings.Contains(err.Error(), "another user") {
			t.Errorf("root's directory: %v", err)
		}
	}
}
