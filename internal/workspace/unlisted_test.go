package workspace

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestUnlistedAbove(t *testing.T) {
	claims, err := NewClaims(nil,
		PackClaim{Pack: "a", NativeFiles: []NativeFile{{Pattern: "a.mod", Role: RoleTruth}, {Pattern: "a.lock", Role: RoleLock}}},
		PackClaim{Pack: "b", NativeFiles: []NativeFile{{Pattern: "b.json", Role: RoleMarker}, {Pattern: "b.lock", Role: RoleLock}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, manifest, dir string
		want                []string
	}{
		{"a project below the member", "", "web/dist/assets", []string{"web"}},
		{"the project itself", "", "web", []string{"web"}},
		{"one in another, outermost first", "", "site/apps/one/dist", []string{"site", "site/apps/one"}},
		{"none", "", "lib/files", nil},
		{"a lock file makes none", "", "locked/x", nil},
		{"the member itself", "", ".", nil},
		{"a listed member", "[workspace]\nmembers = [\".\", \"web\"]\n", "web/dist", nil},
		{"an excluded one", "[workspace]\nmembers = [\".\"]\nexclude = [\"web\"]\n", "web/dist", nil},
		{"below a listed member", "[workspace]\nmembers = [\".\", \"site\"]\n", "site/apps/one/dist", []string{"site/apps/one"}},
		{"in no member", "[workspace]\nmembers = [\"site\"]\n", "web/dist", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{"a.mod": "", "web/b.json": "{}", "web/dist/assets/x.js": "x", "site/b.json": "{}",
				"site/apps/one/b.json": "{}", "site/apps/one/dist/x.js": "x", "lib/files/x": "x", "locked/b.lock": "x", "locked/x/y": "x"}
			if c.manifest != "" {
				files[ManifestName] = c.manifest
			}
			writeTree(t, root, files)
			w, err := Load(root, LoadOptions{Claims: claims})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, u := range w.UnlistedAbove(filepath.Join(w.Root, filepath.FromSlash(c.dir))) {
				got = append(got, u.ID)
				ws := u.Read.Workspace
				if u.Pack != "b" || u.Read.Member != u.ID || !slices.Equal(u.Read.NativeFiles, []string{"b.json"}) || ws[len(ws)-1].Member != u.ID {
					t.Errorf("%+v", u)
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
