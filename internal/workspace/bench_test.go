package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// realRepo is a large real workspace in the current manifest format, read-only: JKD_BENCH_REPO
// (for instance a copy of the Java implementation's tree, ~64 members, put through the test-only
// translator e2e/jktree/jktree-form). Skipped when it is unset.
func realRepo(tb testing.TB) string {
	dir := os.Getenv("JKD_BENCH_REPO")
	if dir == "" {
		tb.Skip("set JKD_BENCH_REPO to a large workspace in the current jk.toml format")
	}
	if _, err := os.Stat(filepath.Join(dir, ManifestName)); err != nil {
		tb.Skipf("no workspace at %s", dir)
	}
	return dir
}

// javaLikeClaims claims what the Java implementation's manifests write: the JVM pack and a Node
// pack, with an extra lane.
func javaLikeClaims(tb testing.TB) *Claims {
	c, err := NewClaims([]string{"lint"},
		PackClaim{Pack: "java", Toolchain: "jdk", NativeFiles: []NativeFile{{Pattern: "pom.xml", Role: RoleImport}}},
		PackClaim{Pack: "node", Toolchain: "node", NativeFiles: []NativeFile{{Pattern: "package.json", Role: RoleMarker}, {Pattern: "package-lock.json", Role: RoleLock}}},
	)
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

func realOptions(tb testing.TB) LoadOptions {
	return LoadOptions{Claims: javaLikeClaims(tb)}
}

func TestRealRepoLoads(t *testing.T) {
	root := realRepo(t)
	w, err := Load(root, realOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Members()) < 50 {
		t.Fatalf("only %d members", len(w.Members()))
	}
	packs := map[string]int{}
	for _, m := range w.Members() {
		packs[m.Primary]++
	}
	t.Logf("%d members, by primary pack %v, %d entries fingerprinted", len(w.Members()), packs, w.Fingerprint().Len())
	if changed, err := w.Fingerprint().Changed(); err != nil || changed {
		t.Fatalf("fresh fingerprint changed=%v err=%v", changed, err)
	}
}

func BenchmarkLoadRealRepo(b *testing.B) {
	root := realRepo(b)
	opts := realOptions(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Load(root, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOpenRealRepoFromMember(b *testing.B) {
	start := filepath.Join(realRepo(b), "shared", "core", "src")
	opts := LocateOptions{Load: realOptions(b)}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := Open(start, opts); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFingerprintChangedRealRepo(b *testing.B) {
	w, err := Load(realRepo(b), realOptions(b))
	if err != nil {
		b.Fatal(err)
	}
	f := w.Fingerprint()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := f.Changed(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLockInputsRealRepo(b *testing.B) {
	w, err := Load(realRepo(b), realOptions(b))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		w.LockInputs()
	}
}
