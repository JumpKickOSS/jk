package nerdfont

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// Lookup is one terminal's configured font: the raw family (possibly a comma-separated stack, ""
// when not found) and a stamp of the file it came from (path:mtime-ms:size, "" when the source is
// not a file or was not found).
type Lookup struct{ Font, Stamp string }

// TerminalFonts looks up a terminal's configured font. It must not block on anything but local
// file reads; detection asks only for the identified terminal, at most once.
type TerminalFonts func(Terminal) Lookup

// ConfigFonts reads the terminals' own preferences and config files under env and the user's
// home. Terminals that bundle or draw the glyphs need no reader; GNOME Terminal and the other VTE
// terminals keep their font in a binary dconf database that is deliberately not decoded.
func ConfigFonts(lookup func(string) (string, bool), userHome string) TerminalFonts {
	r := configReader{env: env(lookup), home: userHome}
	return func(t Terminal) Lookup {
		switch t {
		case ITerm2:
			return r.iterm()
		case Alacritty:
			return r.alacritty()
		case VSCode:
			return r.vscode()
		case Zed:
			return r.zed()
		case Konsole:
			return r.konsole()
		case Foot:
			return r.foot()
		case Rio:
			return r.rio()
		case Hyper:
			return r.hyper()
		}
		return Lookup{}
	}
}

type configReader struct {
	env  env
	home string
}

// xdgConfigHome is honoured only when set and absolute.
func (r configReader) xdgConfigHome() string {
	if x := r.env.get("XDG_CONFIG_HOME"); strings.TrimSpace(x) != "" && filepath.IsAbs(x) {
		return x
	}
	return ""
}

func (r configReader) configHome() string {
	if x := r.xdgConfigHome(); x != "" {
		return x
	}
	return r.under(".config")
}

func (r configReader) dataHome() string {
	if x := r.env.get("XDG_DATA_HOME"); strings.TrimSpace(x) != "" && filepath.IsAbs(x) {
		return x
	}
	return r.under(".local", "share")
}

// under is a path in the user's home, "" when there is no home.
func (r configReader) under(parts ...string) string {
	if r.home == "" {
		return ""
	}
	return filepath.Join(append([]string{r.home}, parts...)...)
}

// iterm reads the Normal Font of the profile this session runs: ITERM_PROFILE matched against the
// profile names, else the default profile. No stamp: the font itself is the fingerprint part.
func (r configReader) iterm() Lookup {
	path := itermPrefs(r.home)
	if path == "" {
		return Lookup{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Lookup{}
	}
	return Lookup{Font: itermFont(data, strings.TrimSpace(r.env.get("ITERM_PROFILE")))}
}

// alacritty takes the first existing candidate, in Alacritty's own order. Imports are not
// followed, so a font set only in an imported file reads as absent.
func (r configReader) alacritty() Lookup {
	var candidates []string
	if x := r.xdgConfigHome(); x != "" {
		candidates = append(candidates, filepath.Join(x, "alacritty", "alacritty.toml"), filepath.Join(x, "alacritty.toml"))
	}
	if r.home != "" {
		candidates = append(candidates, r.under(".config", "alacritty", "alacritty.toml"), r.under(".alacritty.toml"))
	}
	candidates = append(candidates, "/etc/alacritty/alacritty.toml")
	for _, p := range candidates {
		if regular(p) {
			var c struct {
				Font struct {
					Normal struct {
						Family string `toml:"family"`
					} `toml:"normal"`
				} `toml:"font"`
			}
			readTOML(p, &c)
			return Lookup{Font: strings.TrimSpace(c.Font.Normal.Family), Stamp: stamp(p)}
		}
	}
	return Lookup{}
}

// vscode tells VS Code from VSCodium by VSCODE_GIT_ASKPASS_NODE, which points into the running
// app. Insiders, Cursor and Windsurf are out of scope: an unrecognised value reads as absent.
func (r configReader) vscode() Lookup {
	if r.home == "" {
		return Lookup{}
	}
	askpass := strings.ToLower(r.env.get("VSCODE_GIT_ASKPASS_NODE"))
	var app string
	switch {
	case strings.Contains(askpass, "codium"):
		app = "VSCodium"
	case strings.Contains(askpass, "code"):
		app = "Code"
	default:
		return Lookup{}
	}
	settings := vscodeSettings(r.env, r.home, app)
	font := jsonString(settings, "terminal.integrated.fontFamily")
	if font == "" {
		font = jsonString(settings, "editor.fontFamily")
	}
	return Lookup{Font: font, Stamp: stamp(settings)}
}

// zed uses ~/.config/zed on every platform, macOS included.
func (r configReader) zed() Lookup {
	if r.home == "" {
		return Lookup{}
	}
	settings := r.under(".config", "zed", "settings.json")
	font := jsonString(settings, "terminal", "font_family")
	if font == "" {
		font = jsonString(settings, "buffer_font_family")
	}
	return Lookup{Font: font, Stamp: stamp(settings)}
}

// konsole reads the default profile named in konsolerc, then that profile's [Appearance] Font.
func (r configReader) konsole() Lookup {
	configHome, dataHome := r.configHome(), r.dataHome()
	if configHome == "" || dataHome == "" {
		return Lookup{}
	}
	rc := filepath.Join(configHome, "konsolerc")
	profile := iniValue(rc, "Desktop Entry", "DefaultProfile")
	if profile == "" {
		return Lookup{}
	}
	file := filepath.Join(dataHome, "konsole", profile)
	// "Font=Hack Nerd Font,12,-1,5,50,0,0,0,0,0": the family is the first field.
	font, _, _ := strings.Cut(iniValue(file, "Appearance", "Font"), ",")
	return Lookup{Font: strings.TrimSpace(font), Stamp: stamp(rc) + "|" + stamp(file)}
}

// foot reads font=Family:size=12, Fallback:size=12, attributes dropped.
func (r configReader) foot() Lookup {
	configHome := r.configHome()
	if configHome == "" {
		return Lookup{}
	}
	file := filepath.Join(configHome, "foot", "foot.ini")
	font := iniValue(file, "main", "font")
	if font == "" {
		font = iniValue(file, "", "font")
	}
	var families []string
	for _, entry := range strings.Split(font, ",") {
		family, _, _ := strings.Cut(entry, ":")
		if family = strings.TrimSpace(family); family != "" {
			families = append(families, family)
		}
	}
	return Lookup{Font: strings.Join(families, ", "), Stamp: stamp(file)}
}

// rio reads [fonts] family.
func (r configReader) rio() Lookup {
	configHome := r.configHome()
	if configHome == "" {
		return Lookup{}
	}
	file := filepath.Join(configHome, "rio", "config.toml")
	if !regular(file) {
		return Lookup{}
	}
	var c struct {
		Fonts struct {
			Family string `toml:"family"`
		} `toml:"fonts"`
	}
	readTOML(file, &c)
	return Lookup{Font: strings.TrimSpace(c.Fonts.Family), Stamp: stamp(file)}
}

var hyperFont = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`fontFamily\s*:\s*(?:'([^']*)'|"([^"]*)")`) })

// hyper reads ~/.hyper.js, which is JavaScript: only a literal fontFamily: '...' counts.
func (r configReader) hyper() Lookup {
	if r.home == "" {
		return Lookup{}
	}
	file := r.under(".hyper.js")
	if !regular(file) {
		return Lookup{}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Lookup{}
	}
	m := hyperFont().FindSubmatch(data)
	if m == nil {
		return Lookup{Stamp: stamp(file)}
	}
	raw := m[1]
	if raw == nil {
		raw = m[2]
	}
	family := strings.TrimSpace(strings.NewReplacer(`"`, "", "'", "").Replace(string(raw)))
	return Lookup{Font: family, Stamp: stamp(file)}
}

func regular(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// stamp is path:mtime-ms:size of a regular file, "" otherwise. The format matches what the stored
// confirmations were fingerprinted with.
func stamp(path string) string {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return path + ":" + strconv.FormatInt(fi.ModTime().UnixMilli(), 10) + ":" + strconv.FormatInt(fi.Size(), 10)
}

// readTOML decodes the keys v asks for; a malformed file leaves v zero.
func readTOML(path string, v any) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = toml.Unmarshal(data, v)
}

// iniValue is one key=value of an INI file; section "" means before the first header. Comment
// lines (#, ;) are skipped. "" when absent.
func iniValue(path, section, key string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	current := ""
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
			continue
		case line[0] == '[' && line[len(line)-1] == ']':
			current = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" || current != section {
			continue
		}
		if strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// jsonString plucks a string from a JSONC settings file by walking path. A flat key containing
// dots (VS Code's "editor.fontFamily") is one segment.
func jsonString(path string, keys ...string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var node any
	if json.Unmarshal(relaxJSON(data), &node) != nil {
		return ""
	}
	for _, k := range keys {
		m, ok := node.(map[string]any)
		if !ok {
			return ""
		}
		node = m[k]
	}
	s, _ := node.(string)
	return strings.TrimSpace(s)
}

// relaxJSON turns the JSONC editors write into JSON: comments become spaces and trailing commas
// before } or ] are dropped. Strings are left alone.
func relaxJSON(in []byte) []byte {
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c == '"':
			j := i + 1
			for j < len(in) && in[j] != '"' {
				if in[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j, len(in)-1)
			out = append(out, in[i:j+1]...)
			i = j
		case c == '/' && i+1 < len(in) && in[i+1] == '/':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			end := bytes.Index(in[i+2:], []byte("*/"))
			if end < 0 {
				return out
			}
			i += 2 + end + 1
			out = append(out, ' ')
		case c == '}' || c == ']':
			// Drop a comma that only whitespace separates from this closer.
			k := len(out) - 1
			for k >= 0 && isJSONSpace(out[k]) {
				k--
			}
			if k >= 0 && out[k] == ',' {
				out = append(out[:k], out[k+1:]...)
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

func isJSONSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
