package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// TestSelfHostVerbs runs the verbs a person would try on jk's Java tree through jkd, after one
// build -S, in the test's private home, and logs what each printed (-v): jk format --check,
// jk deps -m shared/host, jk test -m shared/host -S <one class>, and one graph question about an
// overload. Opt-in like TestSelfHostJavaTree: JK_E2E_SELFHOST_VERBS=1 (the tree JK_E2E_SELFHOST
// names, default packs/java/jvm). It fails only when a verb cannot run at all; what
// the output says is for the reader (format reports what is unformatted and exits 1).
func TestSelfHostVerbs(t *testing.T) {
	if os.Getenv("JK_E2E_SELFHOST_VERBS") != "1" {
		t.Skip("set JK_E2E_SELFHOST_VERBS=1 to run jk's verbs on its own tree through jkd")
	}
	src := os.Getenv("JK_E2E_SELFHOST")
	src = selfHostTree(t, src)
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine; set JK_E2E_NETWORK=1", len(missing))
		}
		if m := javatest.SeedPackages(t, s, javatest.FormatterPackages); len(m) > 0 {
			t.Logf("formatter packages on no store here (the first format fetches them): %v", m)
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(tree, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	for _, c := range []struct {
		name string
		args []string
		ok   []int
	}{
		{"format --check", []string{"format", "--check"}, []int{0, 1}},
		// Again: the formatters' warm stamps (their jars are seeded; one on no store here is fetched).
		{"format --check again", []string{"format", "--check"}, []int{0, 1}},
		{"deps", []string{"deps", "-m", "shared/host"}, []int{0}},
		{"test -S", []string{"test", "-m", "shared/host", "-S", "cc.jumpkick.host.AtomicWritesTest"}, []int{0}},
		{"graph question", []string{"code", "usages", "Hashing.sha256Hex(Path)"}, []int{0}},
	} {
		r := e.jk(tree, c.args...)
		t.Logf("jk %s: exit %d after %v\n%s\n--- stderr\n%s", strings.Join(c.args, " "), r.code, r.wall.Round(1e6),
			tail(r.stdout, 25), tail(r.stderr, 10))
		ok := false
		for _, code := range c.ok {
			ok = ok || r.code == code
		}
		if !ok {
			t.Errorf("jk %s exited %d", c.name, r.code)
		}
	}
	stopAndWait(t, e)
}
