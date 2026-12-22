package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
)

func TestOpen(t *testing.T) {
	top := t.TempDir()
	writeTree(t, top, map[string]string{
		"jk.toml":                    "[workspaces]\nmembers = [\"repo\", \"solo\"]\n",
		"repo/jk.toml":               "name = \"repo\"\n[workspace]\nmembers = [\"libs/*\", \"app\"]\n[java]\nversion = 25\n",
		"repo/libs/core/jk.toml":     "name = \"core\"\n",
		"repo/libs/core/src/main/x/": "",
		"repo/app/go.mod":            "module app\n",
		"repo/app/internal/pkg/":     "",
		"repo/stray/jk.toml":         "name = \"stray\"\n",
		"repo/stray/src/":            "",
		"repo/docs/":                 "",
		"solo/package.json":          "{}",
		"solo/src/":                  "",
		"unlisted/jk.toml":           "name = \"unlisted\"\n",
		"examples/":                  "",
	})
	// The climb stops above the fixture: a manifest above the temporary directory (a Windows test host's
	// C:\Users\<user>\package.json) made "examples" and "." members of a project there (JK-JX8T4).
	if err := os.WriteFile(filepath.Join(filepath.Dir(top), "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// testClaims has a glob that places a project (*.csproj), so the climb lists each directory;
	// without it the climb stats plain names.
	plain, err := NewClaims([]string{"lint"}, slices.DeleteFunc(testClaims(t).Packs(), func(p PackClaim) bool { return p.Pack == "dotnet" })...)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		start               string
		root, member, group string
		wantWorkspace       bool
	}{
		{"repo/libs/core/src/main/x", "repo", "libs/core", ".", true},
		{"repo/app/internal/pkg", "repo", "app", ".", true},
		{"repo", "repo", "", ".", true},
		{"repo/docs", "repo", "", ".", true},
		{"repo/stray/src", "repo/stray", ".", "", true},
		{"solo/src", "solo", ".", ".", true},
		{"unlisted", "unlisted", ".", "", true},
		{"examples", "", "", ".", false},
		{".", "", "", ".", false},
	}
	for _, claims := range []struct {
		name string
		c    *Claims
	}{{"listing", testClaims(t)}, {"stats", plain}} {
		opts := LocateOptions{Load: LoadOptions{Claims: claims.c}, Ceilings: []string{filepath.Dir(top)}}
		for _, c := range cases {
			t.Run(claims.name+"/"+c.start, func(t *testing.T) {
				w, loc, err := Open(filepath.Join(top, c.start), opts)
				if err != nil {
					t.Fatal(err)
				}
				rel := func(p string) string {
					if p == "" {
						return ""
					}
					r, _ := filepath.Rel(top, p)
					return filepath.ToSlash(r)
				}
				if rel(loc.Root) != c.root || loc.Member != c.member || rel(loc.Group) != c.group || (w != nil) != c.wantWorkspace {
					t.Fatalf("got root %q member %q group %q ws %v; want %q %q %q %v", rel(loc.Root), loc.Member, rel(loc.Group), w != nil, c.root, c.member, c.group, c.wantWorkspace)
				}
			})
		}
	}
}

// A group root bounds the search of what lies in none of its members: a project above it, which it
// is in by chance, is not theirs.
func TestOpenStopsAtAGroupRoot(t *testing.T) {
	for name, outer := range map[string]map[string]string{
		"a native project":  {"package.json": "{}"},
		"a jk.toml project": {"jk.toml": "name = \"outer\"\n"},
		"a workspace":       {"jk.toml": "name = \"outer\"\n[workspace]\nmembers = [\"lib\"]\n", "lib/jk.toml": "name = \"lib\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			writeTree(t, top, outer)
			writeTree(t, top, map[string]string{
				"work/group/jk.toml":     "[workspaces]\nmembers = [\"a\"]\n",
				"work/group/a/go.mod":    "module a\n",
				"work/group/docs/x.md":   "",
				"work/group/loose/a.txt": "",
			})
			group := filepath.Join(top, "work", "group")
			for start, root := range map[string]string{".": "", "docs": "", "a": filepath.Join(group, "a")} {
				_, loc, err := Open(filepath.Join(group, start), LocateOptions{Load: LoadOptions{Claims: testClaims(t)}, Ceilings: []string{filepath.Dir(top)}})
				if err != nil {
					t.Fatal(err)
				}
				if loc.Root != root || loc.Group != group {
					t.Errorf("%s: root %q group %q, want %q %q", start, loc.Root, loc.Group, root, group)
				}
			}
		})
	}
}

func TestOpenCeiling(t *testing.T) {
	top := t.TempDir()
	writeTree(t, top, map[string]string{
		"jk.toml":              "name = \"ws\"\n[workspace]\nmembers = [\"scratch/demo\"]\n[java]\nversion = 25\n",
		"scratch/demo/jk.toml": "name = \"demo\"\n",
	})
	start := filepath.Join(top, "scratch", "demo")
	opts := LocateOptions{Load: LoadOptions{Claims: testClaims(t)}, Ceilings: []string{filepath.Dir(top)}}
	loc, err := Locate(start, opts)
	if err != nil {
		t.Fatal(err)
	}
	if loc.Root != top || loc.Member != "scratch/demo" {
		t.Fatalf("with the ceiling above the fixture: %+v", loc)
	}
	opts.Ceilings = Ceilings("relative/ignored" + string(filepath.ListSeparator) + filepath.Join(top, "scratch"))
	if loc, err = Locate(start, opts); err != nil {
		t.Fatal(err)
	}
	if loc.Root != start || loc.Member != "." {
		t.Fatalf("under a ceiling the project stands alone: %+v", loc)
	}
}

func TestCeilings(t *testing.T) {
	abs := t.TempDir()
	got := Ceilings(" " + string(filepath.ListSeparator) + "rel" + string(filepath.ListSeparator) + abs)
	if len(got) == 0 || got[0] != abs {
		t.Fatalf("got %v", got)
	}
}

// A ceiling spelled through a link (a junction on Windows) counts by its real path too.
func TestCeilingsThroughALink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, real, link)
	if got, want := Ceilings(link), []string{link, osfile.RealPath(real)}; !slices.Equal(got, want) {
		t.Errorf("ceilings %q, want %q", got, want)
	}
}

func TestClimbFiles(t *testing.T) {
	c, err := NewClaims(nil, PackClaim{Pack: "node", Toolchain: "node", NativeFiles: []NativeFile{
		{Pattern: "package.json", Role: RoleMarker}, {Pattern: "*.lock", Role: RoleLock}, {Pattern: "build.*", Role: RoleBuild}}})
	if err != nil {
		t.Fatal(err)
	}
	names := ClimbNames(c)
	if want := []string{ManifestName, "package.json", "build.*"}; !slices.Equal(names, want) {
		t.Fatalf("ClimbNames = %q, want %q", names, want)
	}
	for _, tc := range []struct {
		name  string
		files []string
		names []string
		want  []string
	}{
		{"nothing", []string{"README"}, names, nil},
		{"the manifest and a marker", []string{ManifestName, "package.json", "x.lock"}, names, []string{ManifestName, "package.json"}},
		{"a glob", []string{"build.gradle", "README"}, names, []string{"build.gradle"}},
		{"plain names only", []string{ManifestName, "build.gradle"}, []string{ManifestName}, []string{ManifestName}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{}
			for _, f := range tc.files {
				files[f] = ""
			}
			writeTree(t, dir, files)
			var want []string
			for _, f := range tc.want {
				want = append(want, filepath.Join(dir, f))
			}
			got := ClimbFiles(dir, tc.names)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("ClimbFiles = %q, want %q", got, want)
			}
		})
	}
}
