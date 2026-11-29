package nerdfont

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConfigFonts(t *testing.T) {
	vscodeDir := func(home, app string) string {
		switch runtime.GOOS {
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", app, "User")
		case "windows":
			return filepath.Join(home, "AppData", "Roaming", app, "User")
		}
		return filepath.Join(home, ".config", app, "User")
	}
	cases := []struct {
		name     string
		terminal Terminal
		env      []string // extra variables; HOME is the fake home
		files    func(home string) map[string]string
		font     string
		stamped  []string // substrings of the stamp
	}{
		{
			name: "konsole follows the default profile", terminal: Konsole,
			files: func(h string) map[string]string {
				return map[string]string{
					filepath.Join(h, ".config", "konsolerc"):                      "[Desktop Entry]\nDefaultProfile=Dev.profile\n",
					filepath.Join(h, ".local", "share", "konsole", "Dev.profile"): "[General]\nName=Dev\n\n[Appearance]\nFont=Hack Nerd Font,12,-1,5,50,0,0,0,0,0\n",
				}
			},
			font: "Hack Nerd Font", stamped: []string{"konsolerc", "Dev.profile"},
		},
		{
			name: "foot drops attributes and keeps the stack", terminal: Foot,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "foot", "foot.ini"): "# comment\nfont=MesloLGS NF:size=12, Noto Color Emoji:size=11\n[colors]\nfont=ignored\n"}
			},
			font: "MesloLGS NF, Noto Color Emoji", stamped: []string{"foot.ini"},
		},
		{
			name: "foot reads [main]", terminal: Foot,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "foot", "foot.ini"): "[main]\nfont = Fira Code:size=10\n"}
			},
			font: "Fira Code",
		},
		{
			name: "rio reads its fonts table", terminal: Rio,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "rio", "config.toml"): "[fonts]\nfamily = \"Cascadia Code NF\"\n"}
			},
			font: "Cascadia Code NF",
		},
		{
			name: "hyper reads a literal fontFamily", terminal: Hyper,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".hyper.js"): `module.exports = { config: { fontSize: 12, fontFamily: '"FiraCode Nerd Font", Menlo', } };`}
			},
			font: "FiraCode Nerd Font, Menlo",
		},
		{
			name: "alacritty under XDG_CONFIG_HOME", terminal: Alacritty, env: []string{"XDG_CONFIG_HOME", "@/xdg"},
			files: func(h string) map[string]string {
				return map[string]string{
					filepath.Join(h, "xdg", "alacritty", "alacritty.toml"): "[font]\nnormal = { family = \"JetBrainsMono Nerd Font\", style = \"Regular\" }\nsize = 12\n",
					filepath.Join(h, ".alacritty.toml"):                    "[font.normal]\nfamily = \"Menlo\"\n",
				}
			},
			font: "JetBrainsMono Nerd Font", stamped: []string{filepath.Join("xdg", "alacritty", "alacritty.toml")},
		},
		{
			name: "alacritty in the home", terminal: Alacritty,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".alacritty.toml"): "[font.normal]\nfamily = \"MesloLGS NF\"\n"}
			},
			font: "MesloLGS NF",
		},
		{
			name: "vscode terminal font over the editor's", terminal: VSCode,
			env: []string{"VSCODE_GIT_ASKPASS_NODE", "/usr/share/code/code", "APPDATA", "@/AppData/Roaming"},
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(vscodeDir(h, "Code"), "settings.json"): `{
  // comments and trailing commas
  "editor.fontFamily": "Menlo",
  /* block */ "terminal.integrated.fontFamily": "Hack Nerd Font Mono, // not a comment",
}`}
			},
			font: "Hack Nerd Font Mono, // not a comment", stamped: []string{"settings.json"},
		},
		{
			name: "vscodium falls back to the editor font", terminal: VSCode,
			env: []string{"VSCODE_GIT_ASKPASS_NODE", "/opt/vscodium/codium", "APPDATA", "@/AppData/Roaming"},
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(vscodeDir(h, "VSCodium"), "settings.json"): `{"editor.fontFamily": "MesloLGS NF",}`}
			},
			font: "MesloLGS NF",
		},
		{
			name: "an unrecognised editor reads as absent", terminal: VSCode,
			env: []string{"VSCODE_GIT_ASKPASS_NODE", "/opt/cursor/cursor"},
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(vscodeDir(h, "Code"), "settings.json"): `{"editor.fontFamily": "MesloLGS NF"}`}
			},
		},
		{
			name: "zed nested terminal font", terminal: Zed,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "zed", "settings.json"): `{"buffer_font_family": "Menlo", "terminal": {"font_family": "Zed Mono NF"}}`}
			},
			font: "Zed Mono NF",
		},
		{
			name: "zed buffer font", terminal: Zed,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "zed", "settings.json"): `{"buffer_font_family": "Menlo"}`}
			},
			font: "Menlo",
		},
		{name: "konsole absent", terminal: Konsole},
		{name: "foot absent", terminal: Foot},
		{name: "rio absent", terminal: Rio},
		{name: "hyper absent", terminal: Hyper},
		{
			name: "foot malformed", terminal: Foot,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "foot", "foot.ini"): "\x00\x01 = = [["}
			},
		},
		{
			name: "rio malformed", terminal: Rio,
			files: func(h string) map[string]string {
				return map[string]string{filepath.Join(h, ".config", "rio", "config.toml"): "[[[["}
			},
		},
		{name: "ghostty needs no reader", terminal: Ghostty},
		{name: "vte needs no reader", terminal: VTE},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if c.files != nil {
				for p, text := range c.files(home) {
					write(t, p, text)
				}
			}
			vars := []string{"HOME", home}
			for i := 0; i+1 < len(c.env); i += 2 {
				v := c.env[i+1]
				if strings.HasPrefix(v, "@") {
					v = filepath.Join(home, filepath.FromSlash(v[1:]))
				}
				vars = append(vars, c.env[i], v)
			}
			l := ConfigFonts(kv(vars...), home)(c.terminal)
			if l.Font != c.font {
				t.Errorf("font = %q, want %q", l.Font, c.font)
			}
			for _, s := range c.stamped {
				if !strings.Contains(l.Stamp, s) {
					t.Errorf("stamp %q lacks %q", l.Stamp, s)
				}
			}
			if c.font == "" && c.files == nil && l != (Lookup{}) {
				t.Errorf("absent source gave %+v", l)
			}
		})
	}
}

func TestStampFormat(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	write(t, p, "12345")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	want := p + ":" + strconv.FormatInt(fi.ModTime().UnixMilli(), 10) + ":5"
	if got := stamp(p); got != want {
		t.Errorf("stamp = %q, want %q", got, want)
	}
	if got := stamp(filepath.Dir(p)); got != "" {
		t.Errorf("a directory stamped %q", got)
	}
}

func TestRelaxJSON(t *testing.T) {
	cases := []struct{ in, key, want string }{
		{`{"a": "x",}`, "a", "x"},
		{"{\n// c\n\"a\": \"x\" // trailing\n}", "a", "x"},
		{`{"a": "/* not */ x", /* c */}`, "a", "/* not */ x"},
		{`{"a": "q\"//", "b": [1, 2,],}`, "a", `q"//`},
		{`{"a": "x"`, "a", ""},
		{`/* unterminated`, "a", ""},
	}
	for _, c := range cases {
		p := filepath.Join(t.TempDir(), "s.json")
		write(t, p, c.in)
		if got := jsonString(p, c.key); got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}

// plistDict is a dictionary for the test encoder, as alternating keys and values. Values are
// strings, []any, plistDict, or anything else for true.
type plistDict []any

// encodeBplist writes a bplist00 document whose top object is top. Strings are ASCII unless they
// hold a non-ASCII rune, then UTF-16.
func encodeBplist(top any) []byte {
	var objs [][]byte
	var add func(v any) int
	add = func(v any) int {
		i := len(objs)
		objs = append(objs, nil)
		var b []byte
		header := func(kind byte, n int) {
			if n < 15 {
				b = append(b, kind<<4|byte(n))
				return
			}
			b = append(b, kind<<4|0xf, 0x11, byte(n>>8), byte(n))
		}
		switch x := v.(type) {
		case string:
			ascii := true
			for _, r := range x {
				ascii = ascii && r < 0x80
			}
			if ascii {
				header(0x5, len(x))
				b = append(b, x...)
			} else {
				u := []rune(x)
				header(0x6, len(u))
				for _, r := range u {
					b = binary.BigEndian.AppendUint16(b, uint16(r))
				}
			}
		case []any:
			refs := make([]int, len(x))
			for j, e := range x {
				refs[j] = add(e)
			}
			header(0xa, len(x))
			for _, r := range refs {
				b = binary.BigEndian.AppendUint16(b, uint16(r))
			}
		case plistDict:
			n := len(x) / 2
			refs := make([]int, len(x))
			for j := 0; j < n; j++ {
				refs[j] = add(x[2*j])
				refs[n+j] = add(x[2*j+1])
			}
			header(0xd, n)
			for _, r := range refs {
				b = binary.BigEndian.AppendUint16(b, uint16(r))
			}
		default:
			b = append(b, 0x09) // true
		}
		objs[i] = b
		return i
	}
	root := add(top)
	out := []byte("bplist00")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = len(out)
		out = append(out, o...)
	}
	table := len(out)
	for _, off := range offsets {
		out = binary.BigEndian.AppendUint32(out, uint32(off))
	}
	out = append(out, 0, 0, 0, 0, 0, 0, 4, 2)
	out = binary.BigEndian.AppendUint64(out, uint64(len(objs)))
	out = binary.BigEndian.AppendUint64(out, uint64(root))
	return binary.BigEndian.AppendUint64(out, uint64(table))
}

func TestItermFont(t *testing.T) {
	long := strings.Repeat("x", 40)
	prefs := encodeBplist(plistDict{
		"Default Bookmark Guid", "G2",
		"Other", true,
		"New Bookmarks", []any{
			plistDict{"Name", "Default", "Guid", "G1", "Normal Font", "Monaco 12"},
			plistDict{"Name", "Dev", "Guid", "G2", "Normal Font", " JetBrainsMonoNFM-Regular 12 "},
			plistDict{"Name", "Ünïcode " + long, "Guid", "G3", "Normal Font", "MesloLGS NF 13"},
			"not a dict",
		},
	})
	cases := []struct {
		name, profile string
		data          []byte
		want          string
	}{
		{"default profile by guid", "", prefs, "JetBrainsMonoNFM-Regular 12"},
		{"session profile by name", "Default", prefs, "Monaco 12"},
		{"utf-16 and long names", "Ünïcode " + long, prefs, "MesloLGS NF 13"},
		{"unknown profile", "Nope", prefs, ""},
		{"no default guid", "", encodeBplist(plistDict{"New Bookmarks", []any{plistDict{"Guid", "G1", "Normal Font", "X"}}}), ""},
		{"not a plist", "", []byte("<?xml version=\"1.0\"?><plist/>"), ""},
		{"truncated", "", prefs[:len(prefs)-5], ""},
		{"empty", "", nil, ""},
	}
	for _, c := range cases {
		if got := itermFont(c.data, c.profile); got != c.want {
			t.Errorf("%s: itermFont = %q, want %q", c.name, got, c.want)
		}
	}
}

// Every truncation and every single-byte corruption of a valid document reads without panicking.
func TestItermFontSurvivesCorruption(t *testing.T) {
	prefs := encodeBplist(plistDict{
		"Default Bookmark Guid", "G1",
		"New Bookmarks", []any{plistDict{"Name", "Default", "Guid", "G1", "Normal Font", "Monaco 12"}},
	})
	for n := range len(prefs) {
		itermFont(prefs[:n], "")
	}
	for i := range len(prefs) {
		for _, v := range []byte{0x00, 0xff, 0x7f, 0x0f} {
			b := append([]byte(nil), prefs...)
			b[i] = v
			itermFont(b, "")
			itermFont(b, "Default")
		}
	}
}

func TestConfirmationFile(t *testing.T) {
	fp := Fingerprint{Version: "1.0", Font: `Weird "Font" \ Name`, Config: "cfg1", Fonts: "fonts1"}
	cases := []struct {
		name, text string
		ok         bool
	}{
		{"absent", "", false},
		{"corrupt", "[terminal.t]\ncaps = \"bogus\"\n\x00garbage [[[", false},
		{"bad caps", "[terminal.t]\ncaps = \"bogus\"\n", false},
		{"other slot", "[terminal.u]\ncaps = \"all\"\n", false},
	}
	for _, c := range cases {
		home := t.TempDir()
		if c.text != "" {
			write(t, filepath.Join(home, capsFile), c.text)
		}
		if _, ok := readConfirmation(home, "t"); ok != c.ok {
			t.Errorf("%s: ok = %v", c.name, ok)
		}
	}

	home := t.TempDir()
	writeConfirmation(t, home, "t", "wedge", fp)
	got, ok := readConfirmation(home, "t")
	if !ok || got.fingerprint != fp || got.at != "2026-11-20" || got.caps.Pill || !got.caps.Wedge {
		t.Errorf("round trip: %+v %v", got, ok)
	}
	if _, ok := readConfirmation("", "t"); ok {
		t.Error("no jk home must read as nothing stored")
	}
}

func TestFingerprintDifferences(t *testing.T) {
	base := Fingerprint{"1.0", "Hack Nerd Font", "cfg1", "fonts1"}
	cases := []struct {
		now  Fingerprint
		want string
	}{
		{base, ""},
		{Fingerprint{"2.0", base.Font, base.Config, base.Fonts}, "terminal version"},
		{Fingerprint{base.Version, "Menlo", base.Config, base.Fonts}, "terminal font"},
		{Fingerprint{base.Version, base.Font, "cfg2", base.Fonts}, "terminal config file"},
		{Fingerprint{base.Version, base.Font, base.Config, "fonts2"}, "installed fonts"},
		{Fingerprint{"2.0", "Menlo", base.Config, base.Fonts}, "terminal version,terminal font"},
	}
	for _, c := range cases {
		if got := strings.Join(c.now.differences(base), ","); got != c.want {
			t.Errorf("differences = %q, want %q", got, c.want)
		}
	}
	if shortSHA("") != "" || len(shortSHA("x")) != 12 {
		t.Error("shortSHA: empty stays empty, else 12 hex digits")
	}
	// Same digest the Java client stored: SHA-256 hex, first 12.
	if got := shortSHA("abc"); got != "ba7816bf8f01" {
		t.Errorf("shortSHA(abc) = %q", got)
	}
}
