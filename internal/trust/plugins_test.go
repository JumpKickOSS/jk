package trust

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const hexA = "9da3d922464f60cb041c644c7226b6a8d26a16e84507e67bdaf2138300fcb7c1"

// The plugin trust list: a jar pinned by path is trusted by its bytes, a changed jar is not, a
// name or a group is not written, and the file is the format the Java pack's host reads.
func TestPluginsTrustByDigest(t *testing.T) {
	dir := privateDir(t)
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
	if ok, err := p.Add("com.example:"); ok || err == nil {
		t.Fatalf("add group: %v %v", ok, err)
	}
	q, err := LoadPlugins(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := q.List(); !slices.Equal(got, []string{"sha256:" + hexA}) {
		t.Fatalf("reloaded %q", got)
	}
	other := "sha256:" + strings.Repeat("0", 64)
	for key, want := range map[string]bool{"sha256:" + hexA: true, other: false, "com.example:hello": false} {
		if q.Trusted(key) != want {
			t.Errorf("Trusted(%s) = %v", key, !want)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, PluginsFileName))
	if !strings.Contains(string(b), "plugins = [\n  \"sha256:"+hexA+"\",\n]\n") {
		t.Errorf("file %q", b)
	}
	if ok, err := q.Remove("sha256:" + hexA); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if r, _ := LoadPlugins(dir); r.Trusted("sha256:" + hexA) {
		t.Error("revoked digest still trusted")
	}
}

// A hand-written entry that is not a jar's digest (a group, a coordinate, a bare "sha256:") trusts
// no jar.
func TestPluginsOnlyDigestsTrust(t *testing.T) {
	dir := privateDir(t)
	list := "plugins = [\"sha256:\", \"\", \"com.example:\", \"com.example:hello\"]\n"
	if err := os.WriteFile(filepath.Join(dir, PluginsFileName), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := LoadPlugins(dir)
	for _, key := range []string{"sha256:" + hexA, "com.example:hello", "com.example:"} {
		if p.Trusted(key) {
			t.Errorf("%s trusted", key)
		}
	}
}

func TestPluginKey(t *testing.T) {
	for _, bad := range []string{"path:hello", "sha256:abc", "sha256:" + hexA + "0", "https://x/y", "hello", "a:b:c", ":x", "sha256:" + strings.Repeat("g", 64), "com.example:hello", "com.example:"} {
		if _, err := PluginKey(bad); err == nil {
			t.Errorf("PluginKey(%q) accepted", bad)
		}
	}
	for in, want := range map[string]string{"sha256:" + strings.ToUpper(hexA): "sha256:" + hexA} {
		if got, err := PluginKey(in); err != nil || got != want {
			t.Errorf("PluginKey(%q) = %q, %v", in, got, err)
		}
	}
	if !IsPluginKey("sha256:x") || !IsPluginKey("g:a") || IsPluginKey("https://github.com/acme/") {
		t.Error("IsPluginKey")
	}
}

// A trust list another account could have written trusts nothing: it is refused, saying why.
func TestTrustListsOthersCouldWriteAreRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes mean nothing on Windows: TestTrustListsOthersCouldWriteAreRefusedWindows")
	}
	dir := privateDir(t)
	for _, name := range []string{PluginsFileName, FileName} {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte("plugins = [\"sha256:"+hexA+"\"]\nsources = [\"https://example.com/\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadPlugins(dir); err == nil || !strings.Contains(err.Error(), "chmod go-w") {
		t.Errorf("a plugin list others may write: %v", err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "chmod go-w") {
		t.Errorf("a source list others may write: %v", err)
	}
	link := filepath.Join(privateDir(t), PluginsFileName)
	if err := os.Symlink(filepath.Join(dir, PluginsFileName), link); err == nil {
		if _, err := LoadPlugins(filepath.Dir(link)); err == nil {
			t.Error("a plugin list that is a link")
		}
	}
	for _, name := range []string{PluginsFileName, FileName} {
		_ = os.Chmod(filepath.Join(dir, name), 0o600)
	}
	if p, err := LoadPlugins(dir); err != nil || !p.Trusted("sha256:"+hexA) {
		t.Errorf("a private list: %v", err)
	}
}
