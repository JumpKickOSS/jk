package release

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestActivateLinksJkx(t *testing.T) {
	home := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	writeVer := func(v, body string) {
		t.Helper()
		dir := filepath.Join(home, "versions", v, "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "jk"+ext), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
	}

	writeVer("1.0.0", "jk-v1")
	if err := Activate(own(t, home), "1.0.0", nil, nil); err != nil {
		t.Fatalf("Activate 1.0.0: %v", err)
	}
	jkPath := filepath.Join(home, "bin", "jk"+ext)
	jkxPath := filepath.Join(home, "bin", "jkx"+ext)
	assertJkxMatches(t, jkPath, jkxPath, "jk-v1")

	// Updating to 2.0.0 must also update jkx (critical on Windows where an existing hardlink
	// would otherwise keep pointing at jk.exe.old).
	writeVer("2.0.0", "jk-v2")
	if err := Activate(own(t, home), "2.0.0", nil, nil); err != nil {
		t.Fatalf("Activate 2.0.0: %v", err)
	}
	assertJkxMatches(t, jkPath, jkxPath, "jk-v2")
}

func assertJkxMatches(t *testing.T, jkPath, jkxPath, wantBody string) {
	t.Helper()
	got, err := os.ReadFile(jkxPath)
	if err != nil {
		t.Fatalf("read %s: %v", jkxPath, err)
	}
	if string(got) != wantBody {
		t.Fatalf("jkx content = %q, want %q", got, wantBody)
	}
	if runtime.GOOS != "windows" {
		target, err := os.Readlink(jkxPath)
		if err != nil {
			t.Fatalf("expected symlink at %s: %v", jkxPath, err)
		}
		if target != "jk" {
			t.Fatalf("symlink target = %q, want relative %q", target, "jk")
		}
		return
	}
	fi1, err := os.Stat(jkPath)
	if err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(jkxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(fi1, fi2) {
		t.Errorf("expected Windows hardlink between %s and %s (SameFile=false)", jkPath, jkxPath)
	}
}
