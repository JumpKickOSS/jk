//go:build !windows

package proc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A child started in a directory reached through a symbolic link (every path under macOS's
// /var/tmp is) sees that directory as named, not resolved: its PWD is Dir.
func TestChildSeesDirAsNamed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	var got string
	_, err := Run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", "echo \"$PWD\""}, Dir: link,
		Env: []string{"PATH=/usr/bin:/bin", "PWD=" + root}, Stdout: func(l string) { got = l }})
	if err != nil {
		t.Fatal(err)
	}
	if got != link {
		t.Fatalf("PWD %q, want %q", got, link)
	}
}
