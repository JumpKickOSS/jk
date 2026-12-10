package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// jk auth stores a forge token from stdin in the home's forge store, owner-only, reports where a
// token comes from without printing it, prints it only for `jk auth token`, and refuses what it
// cannot do (the device flow, a Gitea without a host). The verbs read the client's environment
// only: a gh on the process's PATH, and the process's token variables, are never consulted, while
// a gh on the client's PATH answers for GitHub.
func TestAuthVerbs(t *testing.T) {
	const token = "made-up-forge-token"
	procRan := ""
	if runtime.GOOS != "windows" {
		var procDir string
		procDir, procRan = ghStub(t, "process-made-up")
		t.Setenv("PATH", procDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		t.Setenv("JK_FORGE_CLI", "")
		t.Setenv("GITEA_TOKEN", "process-made-up")
	}
	h := newHarness(t, nil)
	h.c.environ = func() []string { return []string{"HOME=" + t.TempDir()} }
	run := func(stdin string, argv ...string) (int, string) {
		h.out.b.Reset()
		h.err.b.Reset()
		h.c.stdin = strings.NewReader(stdin)
		code := h.run(argv...)
		return code, h.out.String() + h.err.String()
	}
	if code, out := run(token+"\n", "auth", "login", "gitea", "-s", "git.example", "--with-token"); code != 0 || !strings.Contains(out, "Stored the Gitea/Forgejo token for git.example") {
		t.Fatalf("login: exit %d %s", code, out)
	}
	file := filepath.Join(h.c.homeDir, "creds", "forge", "git.example")
	b, err := os.ReadFile(file)
	if err != nil || string(b) != token+"\n" {
		t.Fatalf("the stored token: %q %v", b, err)
	}
	if st, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Errorf("token file mode %v %v", st.Mode(), err)
	}
	if code, out := run("", "-O", "jsonl", "auth", "status", "gitea", "-s", "git.example"); code != 0 || !strings.Contains(out, `"source":"store"`) || strings.Contains(out, token) {
		t.Errorf("status: exit %d %s", code, out)
	}
	if code, out := run("", "auth", "token", "gitea", "-s", "git.example"); code != 0 || strings.TrimSpace(h.out.String()) != token {
		t.Errorf("token: exit %d %s", code, out)
	}
	if code, out := run("", "auth", "login", "github"); code == 0 || !strings.Contains(out, "not available in this jk") {
		t.Errorf("device flow: exit %d %s", code, out)
	}
	if code, out := run(token+"\n", "auth", "login", "gitea", "--with-token"); code == 0 || !strings.Contains(out, "--host") {
		t.Errorf("gitea without a host: exit %d %s", code, out)
	}
	if code, out := run("", "auth", "login", "gitea", "-s", "git.example", "--with-token"); code == 0 || !strings.Contains(out, "no token on stdin") {
		t.Errorf("an empty stdin: exit %d %s", code, out)
	}
	if code, out := run("", "auth", "logout", "gitea", "-s", "git.example"); code != 0 {
		t.Errorf("logout: exit %d %s", code, out)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("logout left the token")
	}
	if code, out := run("", "auth", "status", "gitea", "-s", "git.example"); code != 1 || !strings.Contains(out, "not authenticated") {
		t.Errorf("status after logout (want exit 1): exit %d %s", code, out)
	}
	if code, out := run("", "-O", "jsonl", "auth", "status"); code != 1 || strings.Contains(out, `"source"`) {
		t.Errorf("status of every forge, nothing in the client's environment (want exit 1): exit %d %s", code, out)
	}
	if code, out := run("", "auth", "token", "github"); code == 0 || strings.Contains(out, "made-up") {
		t.Errorf("token for GitHub, nothing in the client's environment: exit %d %s", code, out)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if b, err := os.ReadFile(procRan); err == nil {
		t.Errorf("the gh on the process's PATH ran: %q", b)
	}
	clientDir, clientRan := ghStub(t, "client-made-up")
	h.c.environ = func() []string { return []string{"HOME=" + t.TempDir(), "PATH=" + clientDir} }
	if code, out := run("", "-O", "jsonl", "auth", "status", "github"); code != 0 || !strings.Contains(out, `"source":"native_cli"`) || strings.Contains(out, "made-up") {
		t.Errorf("status with gh on the client's PATH: exit %d %s", code, out)
	}
	if b, err := os.ReadFile(clientRan); err != nil || string(b) != "auth token\n" {
		t.Errorf("the gh on the client's PATH: %q %v", b, err)
	}
	if b, err := os.ReadFile(procRan); err == nil {
		t.Errorf("the gh on the process's PATH ran: %q", b)
	}
}

// ghStub is a gh that records each run in ran and prints a made-up token.
func ghStub(t *testing.T, token string) (dir, ran string) {
	dir, ran = t.TempDir(), filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\necho \"$*\" >> '" + ran + "'\necho " + token + "\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, ran
}

// jk repo stores, lists and removes repository logins in the home's credential store: the secret
// from stdin, the file the owner's alone, no output showing the secret, and a login bound to a URL.
func TestRepoVerbs(t *testing.T) {
	const token, password = "made-up-token-0000", "made-up-password"
	h := newHarness(t, nil)
	run := func(stdin string, argv ...string) (int, string) {
		h.out.b.Reset()
		h.err.b.Reset()
		h.c.stdin = strings.NewReader(stdin)
		code := h.run(argv...)
		return code, h.out.String() + h.err.String()
	}
	if code, out := run(token+"\n", "repo", "login", "packages.corp.example"); code != 0 || !strings.Contains(out, "sent only to https://packages.corp.example") {
		t.Fatalf("jk repo login <host>: exit %d %s", code, out)
	}
	if code, out := run(password, "repo", "login", "corp", "-s", "alice", "--url", "https://nexus.corp.example/repository/maven", "--url", "https://publish.corp.example:8443/"); code != 0 {
		t.Fatalf("jk repo login corp: exit %d %s", code, out)
	}
	file := filepath.Join(h.c.homeDir, "creds", "repo", "corp")
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "basic https://nexus.corp.example https://publish.corp.example:8443\nalice\n"+password+"\n" {
		t.Fatalf("the stored record: %q %v", b, err)
	}
	if fi, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("the stored login's mode: %v %v", fi.Mode(), err)
	}
	if code, out := run("", "repo", "list"); code != 0 || !strings.Contains(out, "corp") || !strings.Contains(out, "packages.corp.example") ||
		strings.Contains(out, token) || strings.Contains(out, password) {
		t.Fatalf("jk repo list: exit %d %s", code, out)
	}
	if code, out := run("", "repo", "login", "corp"); code == 0 || !strings.Contains(out, "--url") {
		t.Fatalf("a login with no URL was stored: exit %d %s", code, out)
	}
	if code, out := run("", "repo", "login", "packages.corp.example"); code == 0 || !strings.Contains(out, "no token on stdin") {
		t.Fatalf("a login with no secret was stored: exit %d %s", code, out)
	}
	if code, out := run("", "repo", "logout", "corp"); code != 0 || !strings.Contains(out, "Removed") {
		t.Fatalf("jk repo logout: exit %d %s", code, out)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("jk repo logout left the login")
	}
}
