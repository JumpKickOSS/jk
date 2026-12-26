package clientcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadLayers(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	ws := filepath.Join(root, "ws")
	member := filepath.Join(ws, "app", "src")
	write(t, filepath.Join(home, UserFile), "nerd-font = \"wedge\"\n[config]\ncolor = \"never\"\nno-osc = true\nnotify = \"always\"\nheap = 3\n")
	write(t, filepath.Join(ws, Manifest), "[workspace]\n[config]\ncolor = \"always\"\nquiet = \"yes\"\nnerd-font = \"on\"\n")
	if err := os.MkdirAll(member, 0o755); err != nil {
		t.Fatal(err)
	}
	explicit := filepath.Join(root, "other.toml")
	write(t, explicit, "[config]\noffline = true\n")
	broken := filepath.Join(root, "broken.toml")
	write(t, broken, "[config\ncolor = 1\n")

	tests := []struct {
		name    string
		opts    Options
		want    map[string]Value
		absent  []string
		errs    int
		unknown int
	}{
		{
			name: "project over user", opts: Options{Home: home, Start: member},
			want: map[string]Value{
				"color":     {Raw: "always", Origin: OriginProject},
				"no-osc":    {Raw: "true", Origin: OriginUser},
				"quiet":     {Raw: "yes", Origin: OriginProject},
				"nerd-font": {Raw: "wedge", Origin: OriginUser},
			},
			unknown: 2, // heap in the user file, nerd-font inside a project's [config]
		},
		{
			name: "config file replaces the project", opts: Options{Home: home, Start: member, ConfigFile: explicit},
			want:   map[string]Value{"color": {Raw: "never", Origin: OriginUser}, "offline": {Raw: "true", Origin: OriginProject}},
			absent: []string{"quiet"}, unknown: 1,
		},
		{name: "no config", opts: Options{Home: home, Start: member, NoConfig: true}, absent: []string{"color", "nerd-font"}},
		{
			name: "ceiling stops the search", opts: Options{Home: home, Start: member, Ceilings: filepath.Join(ws, "app")},
			want: map[string]Value{"color": {Raw: "never", Origin: OriginUser}}, unknown: 1,
		},
		{name: "broken file is empty with an error", opts: Options{Start: member, ConfigFile: broken}, absent: []string{"color"}, errs: 1},
		{name: "missing explicit file", opts: Options{Start: member, ConfigFile: filepath.Join(root, "nope.toml")}, errs: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := Load(tc.opts)
			for k, w := range tc.want {
				got, ok := f.Value(k)
				if !ok || got.Raw != w.Raw || got.Origin != w.Origin {
					t.Errorf("%s = %+v, %v; want %+v", k, got, ok, w)
				}
			}
			for _, k := range tc.absent {
				if v, ok := f.Value(k); ok {
					t.Errorf("%s present: %+v", k, v)
				}
			}
			if len(f.Errors) != tc.errs {
				t.Errorf("errors %v, want %d", f.Errors, tc.errs)
			}
			if len(f.Unknown) != tc.unknown {
				t.Errorf("unknown %v, want %d", f.Unknown, tc.unknown)
			}
		})
	}
	if f := Load(Options{Start: member, ConfigFile: broken}); !strings.Contains(f.Errors[0].Error(), "broken.toml:1:") {
		t.Errorf("error does not name file and line: %v", f.Errors[0])
	}
}

func TestResolvePrecedence(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, UserFile), "[config]\ncolor = \"always\"\nnotify = \"never\"\nverbose = \"maybe\"\n")
	files := Load(Options{Home: root})
	tests := []struct {
		name   string
		env    map[string]string
		flags  map[string]string
		key    string
		raw    string
		origin Origin
		valid  bool
	}{
		{name: "file", key: "color", raw: "always", origin: OriginUser, valid: true},
		{name: "env over file", env: map[string]string{"JK_COLOR": "auto"}, key: "color", raw: "auto", origin: OriginEnv, valid: true},
		{name: "NO_COLOR", env: map[string]string{"NO_COLOR": "1"}, key: "color", raw: "never", origin: OriginEnv, valid: true},
		{name: "JK_COLOR beats NO_COLOR", env: map[string]string{"NO_COLOR": "1", "JK_COLOR": "always"}, key: "color", raw: "always", origin: OriginEnv, valid: true},
		{name: "flag over env", env: map[string]string{"JK_COLOR": "auto"}, flags: map[string]string{"color": "never"}, key: "color", raw: "never", origin: OriginFlag, valid: true},
		{name: "bad env falls through", env: map[string]string{"JK_NO_OSC": "sometimes"}, key: "no-osc", raw: "false", origin: OriginDefault, valid: true},
		{name: "--notify", flags: map[string]string{"notify": "true"}, key: "notify", raw: "always", origin: OriginFlag, valid: true},
		{name: "--no-notify", flags: map[string]string{"no-notify": "true", "notify": "true"}, key: "notify", raw: "never", origin: OriginFlag, valid: true},
		{name: "file notify", key: "notify", raw: "never", origin: OriginUser, valid: true},
		{name: "invalid file value", key: "verbose", raw: "maybe", origin: OriginUser, valid: false},
		{name: "NERD_FONT boolean", env: map[string]string{"NERD_FONT": "yes"}, key: "nerd-font", raw: "on", origin: OriginEnv, valid: true},
		{name: "NERD_FONT not boolean", env: map[string]string{"NERD_FONT": "wedge"}, key: "nerd-font", raw: "auto", origin: OriginDefault, valid: true},
		{name: "default", key: "offline", raw: "false", origin: OriginDefault, valid: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok }
			flags := func(k string) (string, bool) { v, ok := tc.flags[k]; return v, ok }
			for _, s := range Resolve(files, env, flags) {
				if s.Key.Name != tc.key {
					continue
				}
				if s.Value.Raw != tc.raw || s.Value.Origin != tc.origin || s.Valid != tc.valid {
					t.Errorf("got %+v valid=%v; want %q from %v valid=%v", s.Value, s.Valid, tc.raw, tc.origin, tc.valid)
				}
				return
			}
			t.Fatalf("key %s not resolved", tc.key)
		})
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Notify
		ok   bool
	}{{"auto", NotifyAuto, true}, {"TRUE", NotifyAlways, true}, {"off", NotifyNever, true}, {"x", NotifyAuto, false}} {
		if got, ok := ParseNotify(tc.in); got != tc.want || ok != tc.ok {
			t.Errorf("ParseNotify(%q) = %v %v", tc.in, got, ok)
		}
	}
}

// A ceiling spelled through a link (a junction on Windows) stops a search from the real path.
func TestFindProjectCeilingThroughALink(t *testing.T) {
	real := osfile.RealPath(t.TempDir())
	write(t, filepath.Join(real, Manifest), "")
	start := filepath.Join(real, "ws")
	if err := os.Mkdir(start, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, real, link)
	if got := FindProject(start, link); got != "" {
		t.Errorf("found %s above the ceiling", got)
	}
}

// A jk.toml above the start that belongs to another user is no project of what is below it.
func TestFindProjectLeavesForeignManifests(t *testing.T) {
	top := t.TempDir()
	deep := filepath.Join(top, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	theirs, own := filepath.Join(top, "a", Manifest), filepath.Join(top, Manifest)
	for _, p := range []string{theirs, own} {
		if err := os.WriteFile(p, []byte("[config]\nquiet = true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	was := foreignOwner
	defer func() { foreignOwner = was }()
	foreignOwner = func(p, _ string) string {
		if p == theirs {
			return "mallory"
		}
		return ""
	}
	if got := FindProject(deep, ""); got != own {
		t.Errorf("found %q, want the user's own %q", got, own)
	}
	if got := FindProject(deep, top); got != "" {
		t.Errorf("found %q below the ceiling, want none", got)
	}
	if got := FindProject(filepath.Dir(theirs), ""); got != theirs {
		t.Errorf("started in the directory itself: %q, want %q", got, theirs)
	}
	if got := FindProjectAbove(filepath.Dir(theirs), ""); got != own {
		t.Errorf("above: %q, want %q", got, own)
	}
}
