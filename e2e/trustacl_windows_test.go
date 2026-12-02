//go:build windows

package e2e

import (
	"os/exec"
	"testing"
)

// othersPrincipal is how a refusal names who else may write a file openToOthers opened: Everyone.
const othersPrincipal = "S-1-1-0"

// openToOthers grants Everyone Modify on path, as `icacls … /grant *S-1-1-0:(M)` does.
func openToOthers(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-1-0:(M)").CombinedOutput(); err != nil {
		t.Fatalf("icacls grant: %v\n%s", err, out)
	}
}

// privateAgain drops path's own entries: it inherits its directory's owner-only ACL again (jk
// makes the state directory owner-only).
func privateAgain(t *testing.T, path string) {
	t.Helper()
	if out, err := exec.Command("icacls", path, "/reset").CombinedOutput(); err != nil {
		t.Fatalf("icacls reset: %v\n%s", err, out)
	}
}
