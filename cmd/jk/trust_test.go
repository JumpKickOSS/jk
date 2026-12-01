package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jk trust plugin records consent for a jar's bytes in the user's trust list (the Java engine's
// trusted-plugins.toml under the jk home's state directory, which the Java pack's host reads before
// it runs a declared plugin); jk trust list shows it, jk trust remove revokes it. A path alias or a
// malformed digest is a usage error and writes nothing. No daemon is asked.
func TestTrustPlugin(t *testing.T) {
	home := t.TempDir()
	env := map[string]string{}
	sha := "sha256:" + strings.Repeat("ab", 32)
	file := filepath.Join(home, "state", "trusted-plugins.toml")

	for _, bad := range []string{"path:hello", "sha256:abc", "hello"} {
		h := trustHarness(t, env, home)
		if code := h.run("trust", "plugin", bad); code != 64 {
			t.Errorf("trust plugin %s: exit %d %q", bad, code, h.err.String())
		}
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("a refused key wrote the trust list")
	}

	h := trustHarness(t, env, home)
	if code := h.run("trust", "plugin", strings.ToUpper(sha)); code != 0 || !strings.Contains(h.out.String(), "Trusted plugin "+sha) {
		t.Fatalf("trust plugin: exit %d %q %q", code, h.out.String(), h.err.String())
	}
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), `"`+sha+`"`) {
		t.Fatalf("trust list %q %v", b, err)
	}
	h = trustHarness(t, env, home)
	if code := h.run("trust", "plugin", sha); code != 0 || !strings.Contains(h.out.String(), "Already trusted") {
		t.Errorf("again: exit %d %q", code, h.out.String())
	}
	h = trustHarness(t, env, home)
	if code := h.run("trust", "list"); code != 0 || !strings.Contains(h.out.String(), "plugin "+sha) {
		t.Errorf("list: exit %d %q", code, h.out.String())
	}
	h = trustHarness(t, env, home)
	if code := h.run("-O", "jsonl", "trust", "list"); code != 0 || !strings.Contains(h.out.String(), `"kind":"plugin"`) {
		t.Errorf("list jsonl: exit %d %q", code, h.out.String())
	}
	h = trustHarness(t, env, home)
	if code := h.run("trust", "remove", sha); code != 0 || !strings.Contains(h.out.String(), "No longer trusted: plugin "+sha) {
		t.Errorf("remove: exit %d %q", code, h.out.String())
	}
	if b, _ := os.ReadFile(file); strings.Contains(string(b), sha) {
		t.Errorf("revoked, still listed: %q", b)
	}
	if h.d.dials != 0 {
		t.Error("jk trust dialled the daemon")
	}
}

func trustHarness(t *testing.T, env map[string]string, home string) *harness {
	h := newHarness(t, env)
	h.c.homeDir = home
	return h
}
