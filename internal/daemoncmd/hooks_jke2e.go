//go:build jke2e

package daemoncmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// A test release (build tag jke2e) reads its update interval from JKD_UPDATE_EVERY, and runs only
// inside the test that started it. Every role of the one executable imports this package, so the
// check below holds for the client as for the daemon.
func init() {
	if why := e2eRefusal(); why != "" {
		fmt.Fprintf(os.Stderr, "jk (a test build): %s: refusing to run\n", why)
		os.Exit(2)
	}
	updateEveryFixed = func() time.Duration {
		d, _ := time.ParseDuration(strings.TrimSpace(os.Getenv("JKD_UPDATE_EVERY")))
		return d
	}
}

// e2eRefusal says why this test build must not run: JK_E2E_TMP names the test's temporary
// directory (the e2e harness sets it), and JK_HOME and the user's home must both lie under it.
// Started any other way (a test that forgot the environment, a person running a test home's
// bin/jk) it refuses before it reads or writes a home: never the owner's ~/.jk.
func e2eRefusal() string {
	root := os.Getenv("JK_E2E_TMP")
	if root == "" || !filepath.IsAbs(root) {
		return "JK_E2E_TMP does not name the test's temporary directory"
	}
	// Compared by their real paths: a home a jk names by its real path (an entry point's, a link
	// resolved, a Windows 8.3 short name spelled long) is under the directory the harness spelled
	// another way, and one whose links lead out of it is not.
	realRoot := osfile.RealPath(root)
	under := func(p string) bool {
		if !filepath.IsAbs(p) {
			return false
		}
		rel, err := filepath.Rel(realRoot, osfile.RealPath(p))
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	if h := os.Getenv("JK_HOME"); !under(h) {
		return fmt.Sprintf("JK_HOME=%q is not under %s", h, root)
	}
	if u, err := os.UserHomeDir(); err != nil || !under(u) {
		return fmt.Sprintf("the user's home %q is not under %s", u, root)
	}
	return ""
}
