package workspace

import (
	"path/filepath"
	"strings"
	"testing"
)

func envOf(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	user := filepath.Join(dir, "config.toml")
	writeTree(t, dir, map[string]string{
		"config.toml": "[config]\ncolor = \"never\"\nquiet = true\nverbose = \"yes\"\nnotify = false\nengine-heap = \"2g\"\n\n[engine]\nheap = 1\n",
	})
	ws := parse(t, "name = \"ws\"\n[config]\nquiet = false\noffline = true\ndir = \"sub\"\n[workspace]\nmembers = [\"a\"]\n")
	member := parse(t, "name = \"a\"\n[config]\noffline = false\nno-osc = true\n")
	c, err := LoadConfig(ConfigOptions{
		UserFile:  user,
		Workspace: ws,
		Project:   member,
		Env:       envOf(map[string]string{"JK_NO_OSC": "0", "NO_COLOR": "1", "JK_FORCE": "maybe"}),
		Flags:     map[string]string{"verbose": "false"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Setting{
		"color":       {Key: "color", Value: "never", Layer: LayerEnv, Source: "NO_COLOR"},
		"quiet":       {Key: "quiet", Value: "false", Layer: LayerWorkspace, Source: "jk.toml:3:1"},
		"offline":     {Key: "offline", Value: "false", Layer: LayerProject, Source: "jk.toml:3:1"},
		"verbose":     {Key: "verbose", Value: "false", Layer: LayerFlag, Source: "--verbose"},
		"notify":      {Key: "notify", Value: "never", Layer: LayerUser, Source: user + ":5:1"},
		"no-osc":      {Key: "no-osc", Value: "false", Layer: LayerEnv, Source: "JK_NO_OSC"},
		"force":       {Key: "force", Value: "false", Layer: LayerDefault},
		"no-progress": {Key: "no-progress", Value: "false", Layer: LayerDefault},
		"dir":         {Key: "dir", Value: "sub", Layer: LayerWorkspace, Source: "jk.toml:5:1"},
	}
	for k, w := range want {
		got, _ := c.Lookup(k)
		if got != w {
			t.Errorf("%s = %+v, want %+v", k, got, w)
		}
	}
	if c.Bool("quiet") || c.Bool("offline") || c.String("color") != "never" {
		t.Fatal("typed accessors")
	}
	probs := strings.Join(c.Problems, "\n")
	if !strings.Contains(probs, "config.engine-heap: unknown key in "+user+", ignored") || !strings.Contains(probs, "JK_FORCE=maybe is not a boolean") {
		t.Fatalf("problems %q", probs)
	}
	settings := c.Settings()
	if len(settings) != len(CoreKeys) || settings[0].Key != "color" {
		t.Fatalf("settings %+v", settings)
	}
}

func TestConfigLayersSwitchedOff(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"config.toml": "[config]\nquiet = true\n",
		"other.toml":  "[config]\nverbose = true\ndir = \"x\"\n",
	})
	ws := parse(t, "name = \"ws\"\n[config]\noffline = true\n")
	c, err := LoadConfig(ConfigOptions{UserFile: filepath.Join(dir, "config.toml"), Workspace: ws, ConfigFile: filepath.Join(dir, "other.toml")})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Bool("quiet") || !c.Bool("verbose") || c.Bool("offline") {
		t.Fatalf("-D replaces the manifest layers: %+v", c.Settings())
	}
	if s, _ := c.Lookup("dir"); s.Value != filepath.Join(dir, "x") || s.Layer != LayerProject {
		t.Fatalf("a relative dir resolves against its file: %+v", s)
	}
	c, err = LoadConfig(ConfigOptions{UserFile: filepath.Join(dir, "config.toml"), Workspace: ws, NoFiles: true, Env: envOf(map[string]string{"JK_QUIET": "on"})})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Lookup("quiet"); !c.Bool("quiet") || s.Layer != LayerEnv || c.Bool("offline") {
		t.Fatalf("-H reads no file: %+v", c.Settings())
	}
}

func TestConfigErrors(t *testing.T) {
	ws := parse(t, "name = \"ws\"\n[config]\nofline = true\n")
	if _, err := LoadConfig(ConfigOptions{Workspace: ws}); err == nil || err.Error() != "jk.toml:3:1: [config] unknown key `ofline`; did you mean `offline`?" {
		t.Fatalf("manifest unknown key: %v", err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"config.toml": "[config\nquiet = true\n"})
	c, err := LoadConfig(ConfigOptions{UserFile: filepath.Join(dir, "config.toml")})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Problems) != 1 || !strings.HasPrefix(c.Problems[0], filepath.Join(dir, "config.toml")+":1:") || c.Bool("quiet") {
		t.Fatalf("a broken user file is reported with its position and skipped: %q", c.Problems)
	}
	if _, err := LoadConfig(ConfigOptions{Flags: map[string]string{"color": "purple"}}); err == nil || err.Error() != "--color purple: expected one of auto, always, never" {
		t.Fatalf("bad flag: %v", err)
	}
	if c, _ := LoadConfig(ConfigOptions{Env: envOf(map[string]string{"JK_COLOR": "ALWAYS", "NO_COLOR": "1"})}); c.String("color") != "always" {
		t.Fatalf("JK_COLOR beats NO_COLOR: %q", c.String("color"))
	}
	// A setting of the machine is refused in a manifest, read from the user file.
	ws = parse(t, "name = \"ws\"\n[config]\nauto-update = false\n")
	if _, err := LoadConfig(ConfigOptions{Workspace: ws}); err == nil || !strings.Contains(err.Error(), "jk.toml:3:1: [config] auto-update is a setting of the machine") {
		t.Fatalf("a machine key in a manifest: %v", err)
	}
	writeTree(t, dir, map[string]string{"config.toml": "[config]\nauto-update = false\n"})
	if c, err := LoadConfig(ConfigOptions{UserFile: filepath.Join(dir, "config.toml")}); err != nil || c.Bool("auto-update") {
		t.Fatalf("a machine key in the user file: %v", err)
	}
}

func TestParseBool(t *testing.T) {
	for in, want := range map[string][2]bool{
		"1": {true, true}, " TRUE ": {true, true}, "yes": {true, true}, "On": {true, true},
		"0": {false, true}, "false": {false, true}, "NO": {false, true}, "off": {false, true},
		"": {false, false}, "maybe": {false, false}, "2": {false, false},
	} {
		v, ok := ParseBool(in)
		if v != want[0] || ok != want[1] {
			t.Errorf("ParseBool(%q) = %v %v", in, v, ok)
		}
	}
}
