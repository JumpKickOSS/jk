//go:build !windows

package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// On Unix an installed home runs only when the home, bin and bin/jk are the effective user's and
// writable by no one else, bin/jk is a regular file, and root never runs another user's home; a
// home named through a link is the directory it leads to.
func TestRunnableUnix(t *testing.T) {
	me := os.Geteuid()
	for _, tc := range []struct {
		name    string
		lay     func(t *testing.T, home string) string
		euid    int
		wantErr string
	}{
		{"own home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, me, ""},
		{"through a link", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(home, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, me, ""},
		{"another user's home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, me + 1, "not to this user"},
		{"root and a user's home", func(t *testing.T, home string) string { layHome(t, home, "1.0.0"); return home }, 0, "runs as root"},
		{"group-writable bin", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			if err := os.Chmod(filepath.Join(home, "bin"), 0o775); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "chmod go-w"},
		{"other-writable home", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			if err := os.Chmod(home, 0o757); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "writable by its group or by others"},
		{"group-writable jk", func(t *testing.T, home string) string {
			exe := layHome(t, home, "1.0.0")
			if err := os.Chmod(exe, 0o775); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "writable by its group or by others"},
		{"bin/jk a link", func(t *testing.T, home string) string {
			exe := layHome(t, home, "1.0.0")
			other := filepath.Join(t.TempDir(), "jk")
			_ = os.WriteFile(other, nil, 0o755)
			_ = os.Remove(exe)
			if err := os.Symlink(other, exe); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "is a link to"},
		{"bin a link", func(t *testing.T, home string) string {
			layHome(t, home, "1.0.0")
			other := t.TempDir()
			_ = os.RemoveAll(filepath.Join(home, "bin"))
			if err := os.Symlink(other, filepath.Join(home, "bin")); err != nil {
				t.Fatal(err)
			}
			return home
		}, me, "a link to"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if me == 0 && tc.euid == 0 {
				t.Skip("runs as root")
			}
			home := filepath.Join(t.TempDir(), "home")
			if err := os.Mkdir(home, 0o755); err != nil {
				t.Fatal(err)
			}
			named := tc.lay(t, home)
			was := euid
			euid = func() int { return tc.euid }
			defer func() { euid = was }()
			got, err := Runnable(named)
			if tc.wantErr == "" {
				real, _ := RealHome(home)
				if err != nil || got != filepath.Join(real, "bin", "jk") {
					t.Fatalf("Runnable = %q, %v", got, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != "" {
				t.Fatalf("Runnable = %q, %v; want an error with %q", got, err, tc.wantErr)
			}
		})
	}
}

// PrepareInstall refuses a home another user owns, or that root would install into for a user,
// and writes nothing into it.
func TestPrepareInstallRefusesAnotherOwner(t *testing.T) {
	me := os.Geteuid()
	for _, id := range []int{me + 1, 0} {
		if id == me {
			continue
		}
		home := filepath.Join(t.TempDir(), "home")
		if err := os.Mkdir(home, 0o755); err != nil {
			t.Fatal(err)
		}
		was := euid
		euid = func() int { return id }
		_, err := PrepareInstall(home)
		euid = was
		if err == nil || !strings.Contains(err.Error(), "belongs to user") {
			t.Errorf("euid %d: PrepareInstall of another's home: %v", id, err)
		}
		if ents, _ := os.ReadDir(home); len(ents) != 0 {
			t.Errorf("euid %d: wrote into another's home: %v", id, ents)
		}
	}
}
