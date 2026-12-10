package pack

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// junctionRefused finds the first link in the input trees that may not be followed: in a
// directory input's tree, and in a file input's directory's (an install marker stands for the
// tree beside it), not walking into links, and not in a tree no input names. A link that may be
// followed, or whose error is not a refusal, is none.
func TestJunctionRefused(t *testing.T) {
	root := t.TempDir()
	mk := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	file := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	link := func(target, rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
		return p
	}
	// The refusal stands in for Windows' ERROR_UNTRUSTED_MOUNT_POINT: following a link into a
	// directory this user may not enter fails with a permission error, which refused counts.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("no mode bits lock a directory for this user (Windows' own refusal: e2e TestElevatedSSHJunctionWarning)")
	}
	locked := mk("locked")
	target := mk("locked/lib")
	lib := mk("ws/packages/lib")
	marker := file("ws/node_modules/.package-lock.json")
	bad := link(target, "ws/node_modules/@scope/lib")
	link(lib, "ws/node_modules/@scope/ok")
	dangling := link(filepath.Join(root, "gone"), "other/dangling")
	elsewhere := link(target, "elsewhere/bad")
	src := file("ws/packages/web/src/a.js")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	statRefused := func(err error) bool { return errors.Is(err, fs.ErrPermission) }
	follow := func(error) bool { return false }

	for _, tc := range []struct {
		name    string
		paths   []string
		refused func(error) bool
		want    string
	}{
		{name: "a file input's directory", paths: []string{marker, src}, refused: statRefused, want: bad},
		{name: "a directory input", paths: []string{filepath.Dir(marker)}, refused: statRefused, want: bad},
		{name: "nested inputs walk once", paths: []string{filepath.Join(root, "ws"), filepath.Dir(marker)}, refused: statRefused, want: bad},
		{name: "a tree no input names", paths: []string{src, lib}, refused: statRefused, want: ""},
		{name: "every link followed", paths: []string{marker}, refused: follow, want: ""},
		{name: "a dangling link is no refusal", paths: []string{dangling}, refused: statRefused, want: ""},
		{name: "missing inputs", paths: []string{filepath.Join(root, "nope")}, refused: statRefused, want: ""},
		{name: "no inputs", refused: statRefused, want: ""},
		{name: "another tree's link", paths: []string{elsewhere}, refused: statRefused, want: elsewhere},
		{name: "a link input itself", paths: []string{bad}, refused: statRefused, want: bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := junctionRefused(tc.paths, tc.refused); got != tc.want {
				t.Errorf("junctionRefused = %q, want %q", got, tc.want)
			}
		})
	}
}

// The warning names the junction, the cause (the unelevated jkd of an elevated ssh login, where
// only an administrator's junctions are followed) and the remedy, whole, on one line.
func TestUntrustedJunctionWarning(t *testing.T) {
	msg := untrustedJunctionWarning(`C:\w\node_modules\@m\lib`)
	for _, w := range []string{`C:\w\node_modules\@m\lib`, "elevated ssh login", "runs unelevated", "an administrator's junctions", "jk daemon stop", "desktop terminal"} {
		if !strings.Contains(msg, w) {
			t.Errorf("%q lacks %q", msg, w)
		}
	}
	if strings.Contains(msg, "\n") {
		t.Errorf("%q is more than one line", msg)
	}
	// An agent's verdict line holds 240 characters: with a workspace-relative junction of 40,
	// the remedy at the end is not cut.
	if n := len(untrustedJunctionWarning(strings.Repeat("x", 40))); n > 240 {
		t.Errorf("the warning is %d characters, over a verdict line's 240", n)
	}
}
