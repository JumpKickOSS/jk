package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One reading of a version: major.minor.patch with an optional pre-release and build, never a
// path.
func TestValidVersion(t *testing.T) {
	for _, tc := range []struct {
		v  string
		ok bool
	}{
		{"0.73.1", true},
		{"1.0.0-rc.1", true},
		{"1.0.0+build.5", true},
		{"0.0.0-dev", true},
		{"../../outside", false},
		{"1.0.0/..", false},
		{"1.0.0-..", false},
		{"1.0.0-a..b", false},
		{"01.0.0", false},
		{"1.0", false},
		{"", false},
		{"1.0.0 ", false},
		{"1.0.0-" + strings.Repeat("a", 64), false},
	} {
		if got := ValidVersion(tc.v); got != tc.ok {
			t.Errorf("ValidVersion(%q) = %v, want %v", tc.v, got, tc.ok)
		}
	}
}

// The home an update belongs to is the binary's: the home named must resolve to it, and its bin,
// versions and packs must be its own directories. A link to the true home is the same home; a
// relative name is resolved; a home whose bin, versions or packs is a link anywhere is refused.
func TestSameHome(t *testing.T) {
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.Symlink(target, at); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	mkHome := func(t *testing.T) (home, exe string) {
		t.Helper()
		home = t.TempDir()
		for _, d := range []string{"bin", "versions", "packs"} {
			if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		exe = filepath.Join(home, "bin", exeName("jk"))
		if err := os.WriteFile(exe, []byte("jk"), 0o755); err != nil {
			t.Fatal(err)
		}
		return home, exe
	}
	t.Run("the binary's own home", func(t *testing.T) {
		home, exe := mkHome(t)
		if why := SameHome(home, exe); why != "" {
			t.Error(why)
		}
	})
	t.Run("an unpacked version's binary belongs to the home", func(t *testing.T) {
		home, _ := mkHome(t)
		exe := filepath.Join(home, "versions", "1.0.0", "bin", exeName("jk"))
		if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, []byte("jk"), 0o755); err != nil {
			t.Fatal(err)
		}
		if why := SameHome(home, exe); why != "" {
			t.Error(why)
		}
	})
	t.Run("JK_HOME a link to the true home", func(t *testing.T) {
		home, exe := mkHome(t)
		alias := filepath.Join(t.TempDir(), "alias")
		link(t, home, alias)
		if why := SameHome(alias, exe); why != "" {
			t.Error(why)
		}
	})
	t.Run("a relative JK_HOME", func(t *testing.T) {
		home, exe := mkHome(t)
		t.Chdir(filepath.Dir(home))
		if why := SameHome(filepath.Base(home), exe); why != "" {
			t.Error(why)
		}
		if why := SameHome(".", exe); why == "" {
			t.Error("the parent directory was taken for the home")
		}
	})
	t.Run("another home whose bin links to the binary's", func(t *testing.T) {
		home, exe := mkHome(t)
		other := t.TempDir()
		link(t, filepath.Join(home, "bin"), filepath.Join(other, "bin"))
		if why := SameHome(other, exe); !strings.Contains(why, "not the one this jk is installed in") {
			t.Errorf("SameHome: %q", why)
		}
	})
	for _, d := range []string{"bin", "versions", "packs"} {
		t.Run("a linked "+d, func(t *testing.T) {
			home, exe := mkHome(t)
			o := own(t, home) // owned before the swap: the lock checks again
			_ = exe
			elsewhere := t.TempDir()
			if err := os.RemoveAll(filepath.Join(home, d)); err != nil {
				t.Fatal(err)
			}
			link(t, elsewhere, filepath.Join(home, d))
			if err := CheckLayout(home); err == nil || !strings.Contains(err.Error(), "a link to") {
				t.Errorf("CheckLayout: %v", err)
			}
			// No activation writes through it.
			if _, unlock, err := lockHome(o, nil); err == nil {
				unlock()
				t.Error("the lock was taken in a home whose " + d + " is a link")
			}
		})
	}
	t.Run("a binary in no home", func(t *testing.T) {
		exe := filepath.Join(t.TempDir(), exeName("jk"))
		if err := os.WriteFile(exe, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if InstalledHome(exe) != "" || SameHome(t.TempDir(), exe) == "" {
			t.Error("a binary outside any home's bin was given a home")
		}
	})
}

// A version is made current only when its record is tied to a signed release: a directory laid
// out by hand, with a record written by hand, is never made current.
func TestVerifyInstalledSigned(t *testing.T) {
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	lay := func(t *testing.T, seal func(dir string) error) string {
		t.Helper()
		home := t.TempDir()
		dir := filepath.Join(home, "versions", "1.0.0")
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", exeName("jk")), []byte("jk"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(home, testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
		if err := seal(dir); err != nil {
			t.Fatal(err)
		}
		return home
	}
	zero := strings.Repeat("0", 64)
	for _, tc := range []struct {
		name string
		seal func(dir string) error
		err  string
	}{
		{"signed by a trusted key", func(d string) error { return SealInstalled(d, "jk-1.0.0.tar.gz", zero, testReleaseKey) }, ""},
		{"signed by another key", func(d string) error { return SealInstalled(d, "jk-1.0.0.tar.gz", zero, other) }, "no trusted release key"},
		{"no SHA256SUMS kept", func(d string) error {
			if err := SealInstalled(d, "jk-1.0.0.tar.gz", zero, testReleaseKey); err != nil {
				return err
			}
			return os.Remove(filepath.Join(d, sumsFile))
		}, "no signed SHA256SUMS"},
		{"a record naming another archive", func(d string) error {
			if err := SealInstalled(d, "jk-1.0.0.tar.gz", zero, testReleaseKey); err != nil {
				return err
			}
			b, _ := os.ReadFile(filepath.Join(d, installedRecord))
			return os.WriteFile(filepath.Join(d, installedRecord), []byte(strings.Replace(string(b), "jk-1.0.0.tar.gz", "jk-hand.tar.gz", 1)), 0o644)
		}, "does not list"},
		{"a record written by hand, no signature", func(d string) error {
			return os.WriteFile(filepath.Join(d, installedRecord), []byte("archive x "+zero+"\n"), 0o644)
		}, "no signed SHA256SUMS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := lay(t, tc.seal)
			err := VerifyInstalled(home, "1.0.0", nil)
			if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("VerifyInstalled: %v, want %q", err, tc.err)
			}
			err = Activate(own(t, home), "1.0.0", nil, nil)
			if (err == nil) != (tc.err == "") || tc.err != "" && State(home).Current != "" {
				t.Errorf("Activate: %v, current %q", err, State(home).Current)
			}
		})
	}
	if err := VerifyInstalled(t.TempDir(), "../../outside", nil); err == nil {
		t.Error("a path was taken for a version")
	}
}

// A pointer that names no release version is a corrupt home: an activation refuses it, but a
// person's install repairs it; a record naming one is unreadable.
func TestCorruptPointers(t *testing.T) {
	home := t.TempDir()
	installed(t, home, "1.0.0")
	if err := os.WriteFile(filepath.Join(home, "versions", "current"), []byte("../../outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckHome(home); err == nil || !strings.Contains(err.Error(), "installer") {
		t.Errorf("CheckHome: %v", err)
	}
	if State(home).Current != "" {
		t.Errorf("State read %q as a version", State(home).Current)
	}
	if err := DropStaged(own(t, home)); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("the daemon's activation in a corrupt home: %v", err)
	}
	if _, err := Rollback(own(t, home), nil, nil); err == nil {
		t.Error("a rollback in a corrupt home")
	}
	if err := Activate(own(t, home), "1.0.0", nil, nil); err != nil || CheckHome(home) != nil {
		t.Errorf("the install did not repair the home: %v / %v", err, CheckHome(home))
	}
	if _, _, st := parseIntent([]byte("before current ../x\n")); st != intentBroken {
		t.Error("a record naming a path is not broken")
	}
}

// One directory has more than one spelling (a link to it, ".." through a sibling, on Windows its
// 8.3 short name or another case): SameDir compares the directories, not the strings.
func TestSameDir(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	hasLink := os.Symlink(a, link) == nil
	for _, tc := range []struct {
		name, x, y string
		same       bool
	}{
		{"one string", a, a, true},
		{"through a sibling", a, filepath.Join(b, "..", "a"), true},
		{"a link to it", a, link, hasLink},
		{"another directory", a, b, false},
		{"missing", a, filepath.Join(root, "missing"), false},
		{"a file twice", file, file + string(filepath.Separator) + ".", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SameDir(tc.x, tc.y); got != tc.same {
				t.Errorf("SameDir(%q, %q) = %v, want %v", tc.x, tc.y, got, tc.same)
			}
		})
	}
}
