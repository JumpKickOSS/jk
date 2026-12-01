package trust

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const hexA = "9da3d922464f60cb041c644c7226b6a8d26a16e84507e67bdaf2138300fcb7c1"

// The plugin trust list: a jar pinned by path is trusted by its bytes, a changed jar is not, a
// group prefix covers its group only, and the file is the Java engine's format.
func TestPluginsTrustByDigest(t *testing.T) {
	dir := t.TempDir()
	p, err := LoadPlugins(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.Trusted("sha256:" + hexA) {
		t.Fatal("an empty list trusts nothing")
	}
	if ok, err := p.Add("SHA256:" + strings.ToUpper(hexA)); !ok || err != nil {
		t.Fatalf("add: %v %v", ok, err)
	}
	if ok, _ := p.Add("sha256:" + hexA); ok {
		t.Error("the same digest twice")
	}
	if ok, err := p.Add("com.example:"); !ok || err != nil {
		t.Fatalf("add group: %v %v", ok, err)
	}
	q, err := LoadPlugins(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := q.List(); !slices.Equal(got, []string{"sha256:" + hexA, "com.example:"}) {
		t.Fatalf("reloaded %q", got)
	}
	other := "sha256:" + strings.Repeat("0", 64)
	for key, want := range map[string]bool{"sha256:" + hexA: true, other: false, "com.example:hello": true, "com.examplex:hello": false, "org.other:hello": false} {
		if q.Trusted(key) != want {
			t.Errorf("Trusted(%s) = %v", key, !want)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, PluginsFileName))
	if !strings.Contains(string(b), "plugins = [\n  \"sha256:"+hexA+"\",\n  \"com.example:\",\n]\n") {
		t.Errorf("file %q", b)
	}
	if ok, err := q.Remove("sha256:" + hexA); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if r, _ := LoadPlugins(dir); r.Trusted("sha256:" + hexA) {
		t.Error("revoked digest still trusted")
	}
}

// A hand-written "sha256:" entry is no group prefix: it trusts no jar.
func TestPluginsBareShaPrefixTrustsNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, PluginsFileName), []byte("plugins = [\"sha256:\", \"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := LoadPlugins(dir)
	if p.Trusted("sha256:" + hexA) {
		t.Error(`"sha256:" trusted a jar`)
	}
}

func TestPluginKey(t *testing.T) {
	for _, bad := range []string{"path:hello", "sha256:abc", "sha256:" + hexA + "0", "https://x/y", "hello", "a:b:c", ":x", "sha256:" + strings.Repeat("g", 64)} {
		if _, err := PluginKey(bad); err == nil {
			t.Errorf("PluginKey(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{"sha256:" + strings.ToUpper(hexA): "sha256:" + hexA, "com.example:hello": "com.example:hello", "com.example:": "com.example:"} {
		if got, err := PluginKey(in); err != nil || got != want {
			t.Errorf("PluginKey(%q) = %q, %v", in, got, err)
		}
	}
	if !IsPluginKey("sha256:x") || !IsPluginKey("g:a") || IsPluginKey("https://github.com/acme/") {
		t.Error("IsPluginKey")
	}
}
