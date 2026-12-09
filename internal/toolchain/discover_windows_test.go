package toolchain

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// An install reached through a junction (mklink /J, as the hosted Windows runners' tool cache
// links C:\hostedtoolcache\windows\go\<version>\x64 to another drive) is discovered on PATH, in a
// directory glob and by Inspect. filepath.EvalSymlinks fails on such a path, and discovery skipped
// it: every first build on the runner downloaded a Go the machine already had.
func TestDiscoverThroughAJunction(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "D", "go", "1.27.3", "x64")
	writeFile(t, filepath.Join(real, "bin", "go.exe"), "")
	writeFile(t, filepath.Join(real, "VERSION"), "go1.27.3\n")
	link := filepath.Join(root, "C", "x64")
	writeFile(t, filepath.Join(root, "C", "README"), "")
	if b, err := exec.Command("cmd", "/c", "mklink", "/J", link, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, b)
	}
	win := Platform{OS: "windows", Arch: "amd64"}
	d := Descriptor{Kind: "go", Identity: "{version}-{os}-{arch}",
		Inspect: Inspection{Markers: []string{"bin/go{exe}"}, VersionFile: &Extract{Path: "VERSION", Version: `^go(\d\S*)`}}}
	for _, tc := range []struct {
		name string
		disc Discovery
		env  map[string]string
		want string
	}{
		{"on PATH", Discovery{OnPath: []PathProbe{{Name: "go", Up: 1}}}, map[string]string{"PATH": filepath.Join(link, "bin")}, "path:go"},
		{"a directory glob", Discovery{Dirs: []string{filepath.Join(root, "C", "x*")}}, nil, "dir:" + filepath.Join(root, "C", "x*")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClock()
			s, err := New(Config{Sync: noSync, Root: filepath.Join(t.TempDir(), "store"), Platform: win, Now: c.now, Sleep: c.sleep,
				Getenv: func(k string) string { return tc.env[k] }, HomeDir: filepath.Join(root, "home")})
			if err != nil {
				t.Fatal(err)
			}
			kd := d
			kd.Discover = tc.disc
			if err := s.Register(kd); err != nil {
				t.Fatal(err)
			}
			found, err := s.Discover(context.Background(), "go")
			if err != nil {
				t.Fatal(err)
			}
			if got := identities(found); !slices.Equal(got, []string{"1.27.3-windows-amd64@" + tc.want}) {
				t.Fatalf("found %v", got)
			}
			inst, err := s.Inspect(context.Background(), "go", link)
			if err != nil || inst.Identity != "1.27.3-windows-amd64" {
				t.Errorf("inspect %+v %v", inst, err)
			}
		})
	}
}
