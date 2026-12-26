package workspace

import (
	"path/filepath"
	"slices"
	"testing"
)

// theirs makes files belong to another user for the test.
func theirs(t *testing.T, files ...string) {
	t.Helper()
	was := foreignOwner
	foreignOwner = func(path, _ string) string {
		if slices.Contains(files, path) {
			return "mallory"
		}
		return ""
	}
	t.Cleanup(func() { foreignOwner = was })
}

// A manifest above the project that belongs to another user places nothing: not a workspace whose
// glob lists it, not a group, not a native workspace file, not a project a directory with no file
// of its own would fall into. One's own nested project joins as ever, and a manifest at the start
// itself is the user's choice whoever owns it.
func TestOpenLeavesForeignManifests(t *testing.T) {
	native := func(pack, dir, file string) ([]string, error) { return []string{"p"}, nil }
	claims, err := NewClaims(nil, PackClaim{Pack: "go", Toolchain: "go",
		NativeFiles: []NativeFile{{Pattern: "go.mod", Role: RoleTruth}, {Pattern: "go.work", Role: RoleWorkspace}}})
	if err != nil {
		t.Fatal(err)
	}
	const ws, group, mine = "[workspace]\nmembers = [\"p\"]\n", "[workspaces]\nmembers = [\"*\"]\n", "name = \"p\"\n"
	for _, c := range []struct {
		name, start string
		files       map[string]string
		foreign     []string
		root, grp   string // relative to the top; "" none
		left        []string
	}{
		{"a workspace of one's own", "p", map[string]string{"jk.toml": ws, "p/jk.toml": mine}, nil, ".", "", nil},
		{"another's workspace", "p", map[string]string{"jk.toml": ws, "p/jk.toml": mine}, []string{"jk.toml"}, "p", "", []string{"jk.toml"}},
		{"another's group", "p", map[string]string{"jk.toml": group, "p/jk.toml": mine}, []string{"jk.toml"}, "p", "", []string{"jk.toml"}},
		{"another's native workspace", "p", map[string]string{"go.work": "go 1", "p/go.mod": "module p"}, []string{"go.work"}, "p", "", []string{"go.work"}},
		{"another's lone project above one's own", "a/p", map[string]string{"jk.toml": "name = \"x\"\n", "a/p/jk.toml": mine}, []string{"jk.toml"}, "a/p", "", nil},
		{"another's project over a bare directory", "a/b", map[string]string{"jk.toml": "name = \"x\"\n", "a/b/": ""}, []string{"jk.toml"}, "", "", []string{"jk.toml"}},
		{"one's own workspace above another's", "a/p", map[string]string{"jk.toml": "[workspace]\nmembers = [\"a/p\"]\n", "a/jk.toml": ws, "a/p/jk.toml": mine}, []string{"a/jk.toml"}, ".", "", []string{"a/jk.toml"}},
		{"started in another's workspace", ".", map[string]string{"jk.toml": ws, "p/jk.toml": mine}, []string{"jk.toml"}, ".", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			top := t.TempDir()
			writeTree(t, top, c.files)
			abs := func(rels []string) (out []string) {
				for _, r := range rels {
					out = append(out, filepath.Join(top, filepath.FromSlash(r)))
				}
				return out
			}
			theirs(t, abs(c.foreign)...)
			w, loc, err := Open(filepath.Join(top, filepath.FromSlash(c.start)), LocateOptions{
				Load: LoadOptions{Claims: claims, NativeMembers: native}, Ceilings: []string{filepath.Dir(top)}})
			if err != nil {
				t.Fatal(err)
			}
			want := func(rel string) string {
				if rel == "" {
					return ""
				}
				return filepath.Join(top, filepath.FromSlash(rel))
			}
			if loc.Root != want(c.root) || loc.Group != want(c.grp) {
				t.Errorf("root %q group %q, want %q and %q", loc.Root, loc.Group, want(c.root), want(c.grp))
			}
			var left []string
			for _, f := range loc.Foreign {
				left = append(left, f.File)
			}
			if !slices.Equal(left, abs(c.left)) {
				t.Errorf("left aside %q, want %q", left, abs(c.left))
			}
			if w != nil && !slices.Equal(w.Foreign, loc.Foreign) {
				t.Errorf("the workspace says %v, the location %v", w.Foreign, loc.Foreign)
			}
		})
	}
}
