package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRepoLogin stores, lists and removes repository logins through the real jk, in jkd's
// credential store of a private home, with made-up secrets: the secret comes from stdin, the file
// is the owner's alone, no output shows the secret, and a login needs a URL to be bound to.
func TestRepoLogin(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	const token = "made-up-token-0000"
	e.stdin = token + "\n"
	r := e.jk(dir, "repo", "login", "packages.corp.example")
	if r.code != 0 || !strings.Contains(r.stdout, "sent only to https://packages.corp.example") {
		t.Fatalf("jk repo login <host>: %s", r)
	}
	e.stdin = "made-up-password"
	if r = e.jk(dir, "repo", "login", "corp", "-s", "alice", "--url", "https://nexus.corp.example/repository/maven", "--url", "https://publish.corp.example:8443/"); r.code != 0 {
		t.Fatalf("jk repo login corp: %s", r)
	}
	e.stdin = ""
	file := filepath.Join(e.home, "creds", "repo", "corp")
	b := read(t, file)
	if b != "basic https://nexus.corp.example https://publish.corp.example:8443\nalice\nmade-up-password\n" {
		t.Fatalf("the stored record:\n%s", b)
	}
	if fi, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("the stored login's mode: %v %v", fi.Mode(), err)
	}
	r = e.jk(dir, "repo", "list")
	if r.code != 0 || !strings.Contains(r.stdout, "corp") || !strings.Contains(r.stdout, "packages.corp.example") ||
		strings.Contains(r.stdout+r.stderr, token) || strings.Contains(r.stdout+r.stderr, "made-up-password") {
		t.Fatalf("jk repo list: %s", r)
	}
	if r = e.jk(dir, "repo", "login", "corp"); r.code == 0 {
		t.Fatalf("a login with no secret and no URL was stored: %s", r)
	}
	if r = e.jk(dir, "repo", "logout", "corp"); r.code != 0 || !strings.Contains(r.stdout, "Removed") {
		t.Fatalf("jk repo logout: %s", r)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("jk repo logout left the login")
	}
}
