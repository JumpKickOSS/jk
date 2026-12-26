package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func readImage(t *testing.T, table string) (Image, bool, error) {
	t.Helper()
	f := filepath.Join(t.TempDir(), ManifestName)
	if err := os.WriteFile(f, []byte("name = \"x\"\n"+table), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := ReadManifest(f, testClaims(t))
	if err != nil {
		t.Fatal(err)
	}
	return m.Image()
}

func TestImageTable(t *testing.T) {
	for _, c := range []struct {
		name, table string
		want        Image
		says        string
	}{
		{name: "none"},
		{name: "empty", table: "[image]\n"},
		{name: "all", table: `[image]
base = "a/b:1"
name = "shop"
registry = "ghcr.io/acme"
tag = "v1"
user = 1000
engine = "podman"
ports = [80, 443]
platforms = ["linux/arm64", "linux/amd64", "linux/arm64"]
env = { A = "1", B = 2, C = true }
labels = { "org.x" = "y" }
referrers = false
[image.files]
"conf/a.conf" = "/etc/a.conf"
"web" = "/srv"
`, want: Image{Base: "a/b:1", Name: "shop", Registry: "ghcr.io/acme", Tag: "v1", User: "1000", Engine: "podman", Ports: []int{80, 443},
			Platforms: []string{"linux/arm64", "linux/amd64"}, Env: map[string]string{"A": "1", "B": "2", "C": "true"}, Labels: map[string]string{"org.x": "y"},
			Files: []ImageFile{{"conf/a.conf", "/etc/a.conf"}, {"web", "/srv"}}, Referrers: new(bool)}},
		{name: "referrers that are neither", table: "[image]\nreferrers = \"no\"\n", says: "[image] referrers: want true or false"},
		{name: "no ports", table: "[image]\nports = []\n", want: Image{Ports: []int{}}},
		{name: "a port that is none", table: "[image]\nports = [70000]\n", says: "[image] ports: 70000 is not a port number"},
		{name: "another system", table: "[image]\nplatforms = [\"windows/amd64\"]\n", says: "is not a platform of an image"},
		{name: "a base that is no string", table: "[image]\nbase = 1\n", says: "[image] base: want a string"},
		{name: "a variable that is no string", table: "[image]\nenv = { A = [1] }\n", says: "[image] env: A: want a string"},
		{name: "a file to nowhere", table: "[image.files]\na = \"etc\"\n", says: "want an absolute path in the image"},
		{name: "a file over the root", table: "[image.files]\na = \"/etc/../..\"\n", says: "want an absolute path in the image"},
		{name: "a file from outside", table: "[image.files]\n\"../a\" = \"/etc/a\"\n", says: "a path below this directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, has, err := readImage(t, c.table)
			if c.says != "" {
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Fatalf("got %v, want %q", err, c.says)
				}
				return
			}
			if err != nil || has != (c.table != "") || !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v, %v, %v", got, has, err)
			}
		})
	}
}

// A member takes from the root what is every image's: where it goes, for what platforms, and
// variables by name; a base and a user only where the root's are of its language; never a name, ports
// or files.
func TestImageOverTheRoots(t *testing.T) {
	off := new(bool)
	root := Image{Referrers: off, Base: "rb", Name: "rn", Registry: "rr", Tag: "rt", User: "ru", Engine: "re", Ports: []int{1}, Platforms: []string{"linux/arm64"},
		Env: map[string]string{"A": "root", "B": "root"}, Files: []ImageFile{{"x", "/x"}}}
	m := Image{Tag: "mt", Env: map[string]string{"A": "member"}}
	want := Image{Referrers: off, Registry: "rr", Tag: "mt", Engine: "re", Platforms: []string{"linux/arm64"}, Env: map[string]string{"A": "member", "B": "root"}}
	if got := m.Over(root, false); !reflect.DeepEqual(got, want) {
		t.Errorf("without the base: %+v", got)
	}
	want.Base, want.User = "rb", "ru"
	if got := m.Over(root, true); !reflect.DeepEqual(got, want) {
		t.Errorf("with it: %+v", got)
	}
	if root.Env["A"] != "root" || len(m.Env) != 1 {
		t.Error("merging changed its operands")
	}
}

func TestUserImage(t *testing.T) {
	for _, c := range []struct {
		file string // "" for none
		want Image
		says string
	}{
		{"", Image{}, ""},
		{"[cache]\nremote = \"x\"\n", Image{}, ""},
		{"[image]\nregistry = \"ghcr.io/ann\"\nengine = \"podman\"\n", Image{Registry: "ghcr.io/ann", Engine: "podman"}, ""},
		{"[image]\nengine = 1\n", Image{}, "[image] engine: want a string"},
	} {
		f := filepath.Join(t.TempDir(), "config.toml")
		if c.file != "" {
			if err := os.WriteFile(f, []byte(c.file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := UserImage(f)
		if c.says != "" {
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("%q: got %v, want %q", c.file, err, c.says)
			}
		} else if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %+v, %v", c.file, got, err)
		}
	}
}
