// Package osfiletest makes the links and the shared folders that tests of files need.
package osfiletest

import (
	"errors"
	"os"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// DirLink makes link lead to the directory target (absolute): a junction on Windows, which needs
// no privilege and which filepath.EvalSymlinks does not resolve, a symbolic link elsewhere.
func DirLink(t testing.TB, target, link string) {
	t.Helper()
	err := osfile.MakeJunction(target, link)
	if errors.Is(err, errors.ErrUnsupported) {
		err = os.Symlink(target, link)
	}
	if err != nil {
		t.Fatalf("a link to %s: %v", target, err)
	}
}
