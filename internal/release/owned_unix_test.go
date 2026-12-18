//go:build !windows

package release

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What the updater deletes or writes outside bin, packs and versions goes through the owned root
// too: a home whose pack-payloads, or a versions/<v>, is a link out of it has nothing written or
// deleted there; and a home whose binary is no longer the Owned's is not written at all.
func TestOwnedLinksOut(t *testing.T) {
	outside := func(t *testing.T) string {
		d := t.TempDir()
		if err := os.MkdirAll(filepath.Join(d, "fake", "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "fake", "1.0.0", "keep"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return d
	}
	untouched := func(t *testing.T, d string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(d, "fake", "1.0.0", "keep")); err != nil {
			t.Errorf("deleted outside the home: %v", err)
		}
		ents, _ := os.ReadDir(filepath.Join(d, "fake"))
		if len(ents) != 1 {
			t.Errorf("written outside the home: %v", ents)
		}
	}
	for _, tc := range []struct {
		name string
		run  func(t *testing.T, home string, o Owned) error
	}{
		{"prune payloads", func(t *testing.T, home string, o Owned) error {
			if gone := PrunePackPayloads(o, func(string) bool { return false }); len(gone) > 0 {
				t.Errorf("pruned %v", gone)
			}
			return nil
		}},
		{"retain", func(t *testing.T, home string, o Owned) error {
			_, err := Retain(o, RetainOptions{Running: []string{State(home).Current}}, false)
			return err
		}},
		{"the update's payload install", func(t *testing.T, home string, o Owned) error {
			s := newPayloadSite(t)
			_, err := InstallOwnedPackPayload(context.Background(), o, s.fetch(""))
			if err == nil {
				t.Error("installed through a linked pack-payloads")
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := twoVersions(t)
			o := own(t, home)
			out := outside(t)
			if err := os.Symlink(out, filepath.Join(home, payloadsDir)); err != nil {
				t.Fatal(err)
			}
			_ = tc.run(t, home, o)
			untouched(t, out)
		})
	}
	t.Run("last used of a linked version", func(t *testing.T) {
		home := twoVersions(t)
		out := t.TempDir()
		if err := os.Symlink(out, filepath.Join(home, "versions", "1.0.2")); err != nil {
			t.Fatal(err)
		}
		TouchUsed(own(t, home), "1.0.2", time.Now())
		if ents, _ := os.ReadDir(out); len(ents) != 0 {
			t.Errorf("written through a linked versions/1.0.2: %v", ents)
		}
		TouchUsed(own(t, home), "1.0.1", time.Now())
		if LastUsed(home, "1.0.1").IsZero() {
			t.Error("no last-used mark for a version of the home's own")
		}
	})
	t.Run("a binary no longer the home's", func(t *testing.T) {
		home := twoVersions(t)
		o := own(t, home)
		other := t.TempDir()
		if err := os.MkdirAll(filepath.Join(other, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, "bin", "jk"), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		jk := filepath.Join(home, "bin", "jk")
		if err := os.Remove(jk); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, "bin", "jk"), jk); err != nil {
			t.Fatal(err)
		}
		if err := Refuse(o, "1.0.1", "x", time.Now()); err == nil {
			t.Error("a write outside an activation went through")
		}
		if _, err := os.Stat(filepath.Join(home, "versions", refusedFile)); err == nil {
			t.Error("refused written")
		}
	})
	t.Run("a read-only home is found without a file made", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root writes a read-only directory")
		}
		home := twoVersions(t)
		bin := filepath.Join(home, "bin")
		before, _ := os.ReadDir(bin)
		if err := os.Chmod(bin, 0o555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(bin, 0o755)
		if err := writable(home); err == nil {
			t.Error("a read-only bin is writable")
		}
		if err := os.Chmod(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writable(home); err != nil {
			t.Error(err)
		}
		if after, _ := os.ReadDir(bin); len(after) != len(before) {
			t.Errorf("the probe left files: %v", after)
		}
	})
}

// A placement leaves a bin file that already holds the version's bytes and permissions where it
// is, and replaces one whose permissions differ.
func TestPlacementKeepsWhatIsThere(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mode     os.FileMode
		replaced bool
	}{
		{"the same bytes and mode", 0, false},
		{"the same bytes, not executable", 0o644, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := twoVersions(t)
			jk := filepath.Join(home, "bin", "jk")
			if tc.mode != 0 {
				if err := os.Chmod(jk, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := os.Stat(jk)
			h, unlock, err := lockHome(own(t, home), nil)
			if err != nil {
				t.Fatal(err)
			}
			want, err := h.verify("1.0.0", nil)
			if err == nil {
				err = h.placeVersion("1.0.0", want)
			}
			unlock()
			if err != nil {
				t.Fatal(err)
			}
			after, _ := os.Stat(jk)
			if os.SameFile(before, after) == tc.replaced {
				t.Errorf("replaced %v, want %v", !os.SameFile(before, after), tc.replaced)
			}
			if after.Mode().Perm()&0o100 == 0 {
				t.Errorf("bin/jk is %v", after.Mode())
			}
		})
	}
}
