//go:build !windows

package e2e

import (
	"os"
	"testing"
)

// othersPrincipal is how a refusal names who else may write a file openToOthers opened.
const othersPrincipal = "its group or others"

// openToOthers lets every account write path (mode 0666).
func openToOthers(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
}

// privateAgain makes path owner-only (mode 0600).
func privateAgain(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
}
