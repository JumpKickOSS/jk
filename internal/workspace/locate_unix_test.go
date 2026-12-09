//go:build unix

package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

// The climb stats the names it asks about rather than listing each ancestor (an ancestor such as
// /var/tmp may hold tens of thousands of entries): it finds a group root in an ancestor it may
// search but not list. A glob among the names makes it list, and then such an ancestor is missed.
func TestOpenClimbStatsPlainNames(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root lists any directory")
	}
	none, err := NewClaims(nil)
	if err != nil {
		t.Fatal(err)
	}
	literal, err := NewClaims(nil, PackClaim{Pack: "node", Toolchain: "node",
		NativeFiles: []NativeFile{{Pattern: "package.json", Role: RoleMarker}, {Pattern: "*.lock", Role: RoleLock}}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		claims    *Claims
		wantGroup bool
	}{
		{"no packs", none, true},
		{"plain names, a glob only for a lock", literal, true},
		{"a glob that places a project lists", testClaims(t), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			top := t.TempDir()
			grp := filepath.Join(top, "grp")
			writeTree(t, top, map[string]string{"grp/" + ManifestName: "[workspaces]\nmembers = []\n", "grp/scratch/": ""})
			if err := os.Chmod(grp, 0o311); err != nil { // search, no read
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(grp, 0o755) })
			loc, err := Locate(filepath.Join(grp, "scratch"), LocateOptions{Load: LoadOptions{Claims: c.claims}, Ceilings: []string{filepath.Dir(top)}})
			if err != nil {
				t.Fatal(err)
			}
			if got := loc.Group == grp; got != c.wantGroup || loc.Root != "" {
				t.Errorf("root %q group %q, want the unlistable group: %v", loc.Root, loc.Group, c.wantGroup)
			}
		})
	}
}
