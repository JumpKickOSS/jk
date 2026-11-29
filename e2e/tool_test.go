package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// jk tool, jkx and jk trust through the real jk, jkd and Java pack: the trust gate on a URL, a
// spec no pack knows, and (with JK_E2E_NETWORK=1, which fetches the tool from Maven Central into
// the test's private store) jkx running a tool by coordinate, then install, list, the launcher,
// dir and uninstall.
func TestJavaToolRun(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	if r := e.jk(dir, "tool", "run", "https://tools.example/acme/x.jar"); r.code != 2 || !strings.Contains(r.stderr, "jk trust add https://tools.example/acme/") {
		t.Errorf("an untrusted URL: %s", r)
	}
	if r := e.jk(dir, "trust", "add", "https://tools.example/acme"); r.code != 0 {
		t.Fatalf("trust add: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "trust", "list"); !strings.Contains(r.stdout, `"value":"https://tools.example/acme"`) {
		t.Errorf("trust list: %s", r)
	}
	if r := e.jk(dir, "tool", "run", "https://tools.example/acme/x.jar"); r.code == 0 || !strings.Contains(r.stderr, "not built in this jk") {
		t.Errorf("a trusted URL: %s", r)
	}
	if r := e.jk(dir, "tool", "run", "https://tools.example/acme-evil/x.jar"); r.code != 2 {
		t.Errorf("a sibling of the trusted prefix: %s", r)
	}
	if r := e.jk(dir, "trust", "remove", "https://tools.example/acme"); r.code != 0 {
		t.Errorf("trust remove: %s", r)
	}
	if r := e.jk(dir, "tool", "run", "nosuchtool"); r.code == 0 || !strings.Contains(r.stderr, "no pack knows the tool 'nosuchtool' (asked: java)") {
		t.Errorf("a name no pack knows: %s", r)
	}
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("running a tool by coordinate fetches it from Maven Central (set JK_E2E_NETWORK=1)")
	}
	const gjf = "com.google.googlejavaformat:google-java-format:1.28.0"
	jkx := filepath.Join(t.TempDir(), exe("jkx"))
	if err := os.Symlink(filepath.Join(bin, exe("jk")), jkx); err != nil {
		t.Skip("no symlinks here:", err)
	}
	r := e.run(dir, nil, jkx, gjf, "--version")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "google-java-format: Version 1.28.0") {
		t.Fatalf("jkx: %s", r)
	}
	if r := e.jk(dir, "tool", "install", gjf, "--name", "gjf"); r.code != 0 {
		t.Fatalf("install: %s", r)
	}
	if r := e.jk(dir, "tool", "list"); !strings.Contains(r.stdout, "gjf") || !strings.Contains(r.stdout, "maven:"+gjf) {
		t.Errorf("list: %s", r)
	}
	launcher := filepath.Join(e.home, "bin", "gjf")
	if runtime.GOOS == "windows" {
		launcher += ".cmd"
	}
	if r := e.run(dir, nil, launcher, "--version"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Version 1.28.0") {
		t.Errorf("the launcher: %s", r)
	}
	if r := e.jk(dir, "tool", "dir", "gjf"); strings.TrimSpace(r.stdout) != filepath.Join(e.home, "tools", "gjf") {
		t.Errorf("dir: %s", r)
	}
	if r := e.jk(dir, "tool", "uninstall", "gjf"); r.code != 0 {
		t.Errorf("uninstall: %s", r)
	}
	if _, err := os.Stat(launcher); err == nil {
		t.Error("the launcher is still there")
	}
}
