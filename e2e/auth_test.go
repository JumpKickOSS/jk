package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// jk auth with made-up tokens in the test's private home: login from stdin, status by source,
// token for scripts, the variables' precedence, logout; the device flow is refused loudly.
func TestForgeAuth(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	e.stdin = "made-up-forge-token\n"
	if r := e.jk(dir, "auth", "login", "github", "--with-token"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Stored the GitHub token for github.com") {
		t.Fatalf("login: %s", r)
	}
	e.stdin = ""
	file := filepath.Join(e.home, "creds", "forge", "github.com")
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", st.Mode())
	}
	r := e.jk(dir, "-O", "jsonl", "auth", "status")
	if r.code != 0 || !strings.Contains(r.stdout, `"provider":"github","source":"store"`) && !strings.Contains(r.stdout, `"source":"store"`) {
		t.Errorf("status: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, "made-up-forge-token") {
		t.Errorf("status printed the token: %s", r)
	}
	if r := e.jk(dir, "auth", "token", "github"); r.code != 0 || strings.TrimSpace(r.stdout) != "made-up-forge-token" {
		t.Errorf("token: %s", r)
	}
	over := e.run(dir, []string{"GH_TOKEN=made-up-env-token"}, filepath.Join(bin, exe("jk")), "auth", "token", "github")
	if strings.TrimSpace(over.stdout) != "made-up-env-token" {
		t.Errorf("GH_TOKEN does not win: %s", over)
	}
	if r := e.jk(dir, "auth", "login", "github"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "not available in this jk") {
		t.Errorf("device flow: %s", r)
	}
	if r := e.jk(dir, "auth", "login", "gitea", "--with-token"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "--host") {
		t.Errorf("gitea without a host: %s", r)
	}
	if r := e.jk(dir, "auth", "logout", "github"); r.code != 0 {
		t.Errorf("logout: %s", r)
	}
	if r := e.jk(dir, "auth", "status", "github"); r.code != 1 || !strings.Contains(r.stdout, "not authenticated") {
		t.Errorf("status after logout (want exit 1): %s", r)
	}
}
