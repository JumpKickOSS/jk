//go:build bench && linux

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// renameSteps are the renames the rename bench makes on jk's tree: a public method about 150 files
// call, and a small private overload (Hashing.fileHex(MessageDigest, Path), two calls and a doc
// link).
var renameSteps = []struct{ address, to string }{
	{"Hashing.sha256Hex(Path)", "sha256HexOf"},
	{"Hashing.fileHex(MessageDigest, Path)", "digestFileHex"},
}

// shipSteps are the release verbs the rename bench times after the cold build: not jk publish, which
// jk's own tree, whose jk.toml declares no version, is refused.
var shipSteps = [][]string{{"install", "-S"}}

// gitShortstat is `git diff --shortstat` of tree, then the change committed, so the next rename's
// count starts from it.
func gitShortstat(t *testing.T, tree string, vars []string) string {
	t.Helper()
	return gitShortstatAs(t, tree, vars, "")
}

// gitShortstatAs is gitShortstat that first, with JK_E2E_RENAME_DIFF=<dir> and a name, writes the
// change's whole `git diff` to <dir>/<name>.diff: the edits a rename made, to compare
// file by file with another run's.
func gitShortstatAs(t *testing.T, tree string, vars []string, name string) string {
	t.Helper()
	if dir := os.Getenv("JK_E2E_RENAME_DIFF"); dir != "" && name != "" {
		c := exec.Command("git", "diff")
		c.Dir, c.Env = tree, vars
		b, err := c.Output()
		if err != nil {
			t.Fatalf("git diff: %v", err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".diff"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command("git", "diff", "--shortstat")
	c.Dir, c.Env = tree, vars
	b, err := c.Output()
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=bench", "-c", "user.email=bench@localhost",
		"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "--allow-empty", "-m", "rename"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = tree, vars
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return strings.TrimSpace(string(b))
}
