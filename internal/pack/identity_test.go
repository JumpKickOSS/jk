package pack

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A pack whose directory also holds its sources (more files than the identity walk takes) keeps
// an identity when pack.json names what identifies it; an edit inside those paths changes it, one
// outside does not.
func TestPackIdentityPaths(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, text string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pack.json", "{}")
	write("lib/host.jar", "jar")
	for i := 0; i <= packDirMaxFiles; i++ {
		write(fmt.Sprintf("src/m%d/A.java", i), "class A {}")
	}
	m := New(Config{WorkspaceRoot: t.TempDir()})
	whole := &Host{m: m, name: "x", disk: &Descriptor{Pack: "x", Dir: dir}}
	if id := m.packIdentity(whole, protocol.Descriptor{}); id != "" {
		t.Fatalf("the whole directory past the bound gave an identity %q", id)
	}
	d := &Descriptor{Pack: "x", Dir: dir, Identity: []string{"pack.json", "lib", "describe.json"}}
	h := &Host{m: m, name: "x", disk: d}
	id := m.packIdentity(h, protocol.Descriptor{})
	if id == "" {
		t.Fatal("no identity with identity paths")
	}
	write("src/m1/A.java", "class A { int x; }")
	if got := m.packIdentity(h, protocol.Descriptor{}); got != id {
		t.Error("a source edit outside the identity paths changed it")
	}
	write("lib/host.jar", "jar, rebuilt in place")
	if got := m.packIdentity(h, protocol.Descriptor{}); got == id {
		t.Error("a rebuilt jar did not change it")
	}
	for _, bad := range []string{"../x", "/abs", ""} {
		if err := (Descriptor{Pack: "x", Host: HostLaunch{Argv: []string{"x"}}, Identity: []string{bad}}).Validate(); err == nil {
			t.Errorf("identity %q accepted", bad)
		}
	}
}
