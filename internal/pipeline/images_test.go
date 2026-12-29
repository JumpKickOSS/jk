package pipeline

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/image"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

func TestImageReference(t *testing.T) {
	for _, c := range []struct {
		name    string
		member  pack.Member
		program string
		several bool
		set     workspace.Image
		req     protocol.ImageRequest
		release bool
		want    string
		says    string
	}{
		{name: "the member's name and version", member: pack.Member{Name: "@acme/Web App", Version: "1.2.0"}, want: "web-app:1.2.0-snap"},
		{name: "at a release", member: pack.Member{Name: "web", Version: "1.2.0+build"}, release: true, want: "web:1.2.0-build"},
		{name: "no name, no version", member: pack.Member{Dir: "/x/shop"}, want: "shop:latest"},
		{name: "the settings'", member: pack.Member{Name: "web", Version: "1"}, set: workspace.Image{Name: "team/web", Tag: "t", Registry: "ghcr.io/acme/"}, want: "ghcr.io/acme/team/web:t"},
		{name: "the request's over them", member: pack.Member{Name: "web"}, set: workspace.Image{Tag: "t", Registry: "ghcr.io/acme"}, req: protocol.ImageRequest{Registry: "https://quay.io/x", Tag: "u"}, want: "quay.io/x/web:u"},
		{name: "a registry here", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Registry: "localhost:5000", Tag: "u"}, want: "localhost:5000/web:u"},
		{name: "Docker Hub", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Registry: "docker.io/acme", Tag: "u"}, want: "acme/web:u"},
		{name: "a program of several", member: pack.Member{Name: "tools"}, program: "Migrate", several: true, req: protocol.ImageRequest{Tag: "u"}, want: "migrate:u"},
		{name: "one name for several", member: pack.Member{Name: "tools"}, program: "a", several: true, set: workspace.Image{Name: "x"}, says: "each of its programs"},
		{name: "a registry that names no host", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Registry: "acme"}, says: "write docker.io/acme for Docker Hub"},
		{name: "plain HTTP", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Registry: "http://r.example"}, says: "over HTTPS"},
		{name: "a tag with a login", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Tag: "bob:zqxlogin@r.example/x/web:1"}, says: "tag r.example/x/web:1 is given with a login"},
		{name: "a name with a login", member: pack.Member{Name: "web"}, set: workspace.Image{Name: "bob:zqxlogin@r.example/x"}, several: true, says: "[image] name r.example/x is given with a login"},
		{name: "a registry with a login", member: pack.Member{Name: "web"}, set: workspace.Image{Registry: "bob:zqxlogin@r.example:5000/x"}, says: "registry r.example:5000/x is given with a login: name it without one, and run docker login r.example:5000 or"},
		{name: "a tag that is none", member: pack.Member{Name: "web"}, req: protocol.ImageRequest{Tag: "a b"}, says: "is not an image's name"},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.member.ID, c.member.Pack = "m", "p"
			c.member.Dir = filepath.FromSlash(c.member.Dir)
			g := &images{req: c.req, release: c.release, suffix: func(string) string { return "-snap" }}
			plan := &pack.Plan{Members: map[string]pack.PlannedMember{"m": {Member: c.member}}}
			ref, err := g.reference(plan, protocol.ImagePlan{Member: "m", Program: c.program}, c.set, c.several)
			if c.says != "" {
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Fatalf("got %v, want %q", err, c.says)
				}
				return
			}
			if err != nil || image.Familiar(ref) != c.want {
				t.Errorf("got %v %v, want %s", ref, err, c.want)
			}
		})
	}
}

func TestImageBase(t *testing.T) {
	p := protocol.ImagePlan{Base: "r.example/run-{major}:nonroot", Vars: map[string]string{"major": "24"}}
	for set, want := range map[string]string{"": "r.example/run-24:nonroot", "x/run:{major}-alpine": "x/run:24-alpine"} {
		if got, err := baseOf(p, workspace.Image{Base: set}); err != nil || got != want {
			t.Errorf("%q: %q %v", set, got, err)
		}
	}
	for set, says := range map[string]string{"x:{minor}": "{minor} stands for nothing", "A B": "is not an image's name", "bob:zqxlogin@r.example/x": "[image] base r.example/x is given with a login"} {
		if _, err := baseOf(p, workspace.Image{Base: set}); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v", set, err)
		}
	}
}

// Whose a root's [image] base and user are: its members' where they are of its one language.
func TestImageSettingsInherit(t *testing.T) {
	load := func(root string, packs map[string]string) *images {
		dir := t.TempDir()
		files := map[string]string{"jk.toml": root}
		for m := range packs {
			files[m+"/jk.toml"] = "name = \"" + m + "\"\n"
		}
		writeFiles(t, dir, files)
		w, _, err := workspace.Open(dir, workspace.LocateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for m, p := range packs {
			w.Member(m).Primary = p
		}
		return &images{w: w, user: func() (workspace.Image, error) { return workspace.Image{Base: "person", Engine: "podman"}, nil }}
	}
	const root = "[workspace]\nmembers = [\"a\", \"b\"]\n\n[image]\nregistry = \"r.example\"\n"
	one := load(root+"base = \"b:1\"\n", map[string]string{"a": "x", "b": "x"})
	if s, asked, err := one.settings("a"); err != nil || s.Base != "b:1" || s.Registry != "r.example" || asked {
		t.Errorf("one language: %+v %v %v", s, asked, err)
	}
	// The person's own lies under both; their base, which no core knows the language of, is not taken.
	if s, _, err := load(root, map[string]string{"a": "x", "b": "x"}).settings("a"); err != nil || s.Engine != "podman" || s.Base != "" {
		t.Errorf("the person's own: %+v %v", s, err)
	}
	two := load(root+"base = \"b:1\"\n", map[string]string{"a": "x", "b": "y"})
	if _, _, err := two.settings("a"); err == nil || !strings.Contains(err.Error(), "several languages; write them in a/jk.toml") {
		t.Errorf("two languages: %v", err)
	}
	two = load(root, map[string]string{"a": "x", "b": "y"})
	if s, _, err := two.settings("a"); err != nil || s.Registry != "r.example" {
		t.Errorf("two languages, no base: %+v %v", s, err)
	}
}
