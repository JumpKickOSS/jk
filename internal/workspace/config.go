package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
)

// Layer names where a configuration value came from, lowest precedence first.
type Layer string

// Layers, lowest precedence first.
const (
	LayerDefault   Layer = "default"
	LayerUser      Layer = "user"      // [config] in ~/.jk/config.toml
	LayerWorkspace Layer = "workspace" // [config] in the workspace root's jk.toml
	LayerProject   Layer = "project"   // [config] in the member's jk.toml, or the -D file
	LayerEnv       Layer = "env"       // JK_* variables
	LayerFlag      Layer = "flag"      // command-line flags
)

// KeyKind is a configuration value's type.
type KeyKind int

// Kinds of configuration values.
const (
	KindBool KeyKind = iota
	KindString
	KindEnum
	KindPath
)

// EnvSource is one variable a key reads. Map turns the variable's value into the key's value;
// nil reads it as the key's kind. A false second result means unset.
type EnvSource struct {
	Name string
	Map  func(string) (string, bool)
}

// Key describes one [config] key.
type Key struct {
	Name string
	Kind KeyKind
	// Values are an enum's values; Synonyms map other spellings onto them.
	Values   []string
	Synonyms map[string]string
	// Env is the variables that set the key, first set wins.
	Env []EnvSource
	// Default is the value when no layer sets it, as text ("" for unset strings).
	Default string
	Doc     string
	// Machine keys are settings of the machine, not of a project: read from the user file and the
	// environment only, and refused at their line in a manifest.
	Machine bool
}

// CoreKeys is the [config] table's keys, with the names, variables and defaults Java's [config]
// uses.
var CoreKeys = []Key{
	{Name: "color", Kind: KindEnum, Values: []string{"auto", "always", "never"}, Default: "auto",
		Env: []EnvSource{{Name: "JK_COLOR"}, {Name: "NO_COLOR", Map: func(v string) (string, bool) { return "never", v != "" }}},
		Doc: "colour: auto, always or never"},
	{Name: "offline", Kind: KindBool, Env: []EnvSource{{Name: "JK_OFFLINE"}}, Default: "false", Doc: "no network"},
	{Name: "quiet", Kind: KindBool, Env: []EnvSource{{Name: "JK_QUIET"}}, Default: "false", Doc: "less output"},
	{Name: "verbose", Kind: KindBool, Env: []EnvSource{{Name: "JK_VERBOSE"}}, Default: "false", Doc: "more output"},
	{Name: "no-progress", Kind: KindBool, Env: []EnvSource{{Name: "JK_NO_PROGRESS"}}, Default: "false", Doc: "no live progress"},
	{Name: "no-ansi", Kind: KindBool, Env: []EnvSource{{Name: "JK_NO_ANSI"}}, Default: "false", Doc: "ASCII only; implies no-progress"},
	{Name: "force-ansi", Kind: KindBool, Env: []EnvSource{{Name: "JK_FORCE_ANSI"}}, Default: "false", Doc: "ANSI even into a file, or under TERM=dumb or CI"},
	{Name: "no-osc", Kind: KindBool, Env: []EnvSource{{Name: "JK_NO_OSC"}}, Default: "false", Doc: "no terminal title, progress or notifications"},
	{Name: "notify", Kind: KindEnum, Values: []string{"auto", "always", "never"}, Default: "auto",
		Synonyms: map[string]string{"true": "always", "yes": "always", "on": "always", "1": "always", "false": "never", "no": "never", "off": "never", "0": "never"},
		Env:      []EnvSource{{Name: "JK_NOTIFY"}}, Doc: "desktop notifications: auto, always or never"},
	{Name: "build-output", Kind: KindBool, Env: []EnvSource{{Name: "JK_BUILD_OUTPUT"}}, Default: "false", Doc: "open the process-output peek"},
	{Name: "force", Kind: KindBool, Env: []EnvSource{{Name: "JK_FORCE"}}, Default: "false", Doc: "bypass every cache"},
	{Name: "toolchain-download", Kind: KindBool, Env: []EnvSource{{Name: "JK_TOOLCHAIN_DOWNLOAD"}}, Default: "true",
		Doc: "download a toolchain a harness's host needs on first use (false: say what to install)"},
	{Name: "dir", Kind: KindPath, Doc: "default -C directory"},
	{Name: "auto-update", Kind: KindBool, Env: []EnvSource{{Name: "JK_AUTO_UPDATE"}}, Default: "true", Machine: true,
		Doc: "update jk in the background (false: only jk self update; for CI and offline machines)"},
}

// ToolchainDownloadFrom is the variable a client sends beside JK_TOOLCHAIN_DOWNLOAD when it read
// the setting from a file: the file and line a refusal names, since the user set no variable.
const ToolchainDownloadFrom = "JK_TOOLCHAIN_DOWNLOAD_FROM"

// remoteCacheVars name the remote cache a command's results come from and go to, with its credential
// and its key seed.
var remoteCacheVars = []string{"JK_CACHE_REMOTE", "JK_CACHE_REMOTE_WRITE", "JK_CACHE_REMOTE_TOKEN", "JK_CACHE_KEY_SEED"}

// CommandVar reports whether name is a variable that sets how one command runs (JK_OFFLINE,
// JK_TOOLCHAIN_DOWNLOAD, JK_FORCE…): every one of CoreKeys' own but the machine keys', and the
// remote cache's. A command sends its own to jkd, so a daemon that command starts is not started
// with them.
func CommandVar(name string) bool {
	if strings.EqualFold(name, ToolchainDownloadFrom) || slices.ContainsFunc(remoteCacheVars, func(v string) bool { return strings.EqualFold(v, name) }) {
		return true
	}
	for _, k := range CoreKeys {
		for _, src := range k.Env {
			if !k.Machine && strings.EqualFold(name, src.Name) {
				return true
			}
		}
	}
	return false
}

// ParseBool reads jk's one truth set, trimmed and case-insensitive: 1 true yes on, 0 false no
// off. Anything else is unset (ok false).
func ParseBool(s string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// Setting is a key's value and where it came from.
type Setting struct {
	Key   string
	Value string
	Layer Layer
	// Source names the place: file:line:col, an environment variable, or --flag.
	Source string
}

// ConfigOptions say where the layers come from.
type ConfigOptions struct {
	// Keys is the key registry; nil is CoreKeys.
	Keys []Key
	// UserFile is ~/.jk/config.toml; "" skips the layer.
	UserFile string
	// Workspace is the workspace root's manifest and Project the member's; either may be nil,
	// and Project is skipped when it is Workspace.
	Workspace, Project *Manifest
	// ConfigFile (-D) replaces both manifest layers with the [config] table of this file.
	ConfigFile string
	// NoFiles (-H) reads no file layer.
	NoFiles bool
	// Env looks up a variable; nil reads nothing.
	Env func(string) (string, bool)
	// Flags are the command line's values by key name, as text.
	Flags map[string]string
}

// Config is the merged configuration: defaults < user file < workspace jk.toml < member jk.toml
// (or the -D file) < environment < flags.
type Config struct {
	keys []Key
	set  map[string]Setting
	// Problems are warnings that did not stop the load: an unknown key in the user file (ignored),
	// a value that is not one of the key's (unset), a user file that does not parse (skipped).
	Problems []string
}

// LoadConfig merges the layers. A manifest's [config] key that is not in the registry is an
// error with its position; the user file's is a problem and ignored, since the file outlives
// versions. A flag value of the wrong kind is an error.
func LoadConfig(opts ConfigOptions) (*Config, error) {
	keys := opts.Keys
	if keys == nil {
		keys = CoreKeys
	}
	c := &Config{keys: keys, set: map[string]Setting{}}
	byName := map[string]*Key{}
	for i := range keys {
		byName[keys[i].Name] = &keys[i]
		if keys[i].Default != "" || keys[i].Kind != KindString && keys[i].Kind != KindPath {
			c.set[keys[i].Name] = Setting{Key: keys[i].Name, Value: keys[i].Default, Layer: LayerDefault}
		}
	}
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.Name
	}
	apply := func(entries []ConfigEntry, layer Layer, strict bool, file string) error {
		for _, e := range entries {
			k := byName[e.Key]
			if k == nil {
				if strict {
					msg := fmt.Sprintf("[config] unknown key `%s` — expected one of: %s", e.Key, strings.Join(names, ", "))
					if best, ok := args.Closest(e.Key, names); ok {
						msg = fmt.Sprintf("[config] unknown key `%s`; did you mean `%s`?", e.Key, best)
					}
					return &Error{Pos: e.Pos, Msg: msg}
				}
				c.Problems = append(c.Problems, fmt.Sprintf("config.%s: unknown key in %s, ignored", e.Key, file))
				continue
			}
			if k.Machine && layer != LayerUser {
				return &Error{Pos: e.Pos, Msg: fmt.Sprintf("[config] %s is a setting of the machine, not of a project: set it in the jk home's config.toml or with %s", e.Key, k.Env[0].Name)}
			}
			v, ok := k.canon(fileText(e.Value))
			if !ok {
				c.Problems = append(c.Problems, fmt.Sprintf("%s: [config] %s = %v is not %s; ignored", e.Pos, e.Key, e.Value, k.expect()))
				continue
			}
			if k.Kind == KindPath && v != "" && !filepath.IsAbs(v) && file != "" {
				v = filepath.Join(filepath.Dir(file), v)
			}
			c.set[k.Name] = Setting{Key: k.Name, Value: v, Layer: layer, Source: e.Pos.String()}
		}
		return nil
	}
	if !opts.NoFiles {
		if opts.UserFile != "" {
			entries, err := readConfigTable(opts.UserFile)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				c.Problems = append(c.Problems, err.Error()+"; its [config] is not read")
			default:
				if err := apply(entries, LayerUser, false, opts.UserFile); err != nil {
					return nil, err
				}
			}
		}
		if opts.ConfigFile != "" {
			entries, err := readConfigTable(opts.ConfigFile)
			if err != nil {
				return nil, err
			}
			if err := apply(entries, LayerProject, true, opts.ConfigFile); err != nil {
				return nil, err
			}
		} else {
			if opts.Workspace != nil {
				if err := apply(opts.Workspace.Config, LayerWorkspace, true, opts.Workspace.File); err != nil {
					return nil, err
				}
			}
			if opts.Project != nil && opts.Project != opts.Workspace {
				if err := apply(opts.Project.Config, LayerProject, true, opts.Project.File); err != nil {
					return nil, err
				}
			}
		}
	}
	if opts.Env != nil {
		for _, k := range keys {
			for _, src := range k.Env {
				raw, ok := opts.Env(src.Name)
				if !ok {
					continue
				}
				var v string
				if src.Map != nil {
					v, ok = src.Map(raw)
					if ok {
						v, ok = k.canon(v)
					}
				} else {
					v, ok = k.canon(raw)
				}
				if !ok {
					if strings.TrimSpace(raw) != "" && src.Map == nil {
						c.Problems = append(c.Problems, fmt.Sprintf("%s=%s is not %s; ignored", src.Name, raw, k.expect()))
					}
					continue
				}
				c.set[k.Name] = Setting{Key: k.Name, Value: v, Layer: LayerEnv, Source: src.Name}
				break
			}
		}
	}
	for name, raw := range opts.Flags {
		k := byName[name]
		if k == nil {
			return nil, fmt.Errorf("unknown configuration key %q", name)
		}
		v, ok := k.canon(raw)
		if !ok {
			return nil, fmt.Errorf("--%s %s: expected %s", name, raw, k.expect())
		}
		c.set[name] = Setting{Key: name, Value: v, Layer: LayerFlag, Source: "--" + name}
	}
	return c, nil
}

// fileText is a TOML scalar as configuration text.
func fileText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// canon is raw as the key's canonical text, or false when it is not a value of the key.
func (k *Key) canon(raw string) (string, bool) {
	switch k.Kind {
	case KindBool:
		b, ok := ParseBool(raw)
		if !ok {
			return "", false
		}
		return strconv.FormatBool(b), true
	case KindEnum:
		s := strings.ToLower(strings.TrimSpace(raw))
		for _, v := range k.Values {
			if v == s {
				return v, true
			}
		}
		if v, ok := k.Synonyms[s]; ok {
			return v, true
		}
		return "", false
	default:
		if strings.TrimSpace(raw) == "" {
			return "", false
		}
		return raw, true
	}
}

func (k *Key) expect() string {
	switch k.Kind {
	case KindBool:
		return "a boolean (true, false, 1, 0, yes, no, on, off)"
	case KindEnum:
		return "one of " + strings.Join(k.Values, ", ")
	case KindPath:
		return "a path"
	default:
		return "a string"
	}
}

// readConfigTable reads the [config] table of a TOML file.
func readConfigTable(file string) ([]ConfigEntry, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	doc, err := parseDocument(file, data)
	if err != nil {
		return nil, err
	}
	raw, ok := doc.root["config"]
	if !ok {
		return nil, nil
	}
	t, ok := raw.(map[string]any)
	if !ok {
		return nil, errorf(doc.at("config"), "`config` must be a table; use [config]")
	}
	var out []ConfigEntry
	for _, k := range doc.orderedKeys([]string{"config"}, t) {
		out = append(out, ConfigEntry{Key: k, Value: t[k], Pos: doc.at("config", k)})
	}
	return out, nil
}

// Lookup is the key's setting; false when the key is unknown or set by no layer and has no
// default.
func (c *Config) Lookup(name string) (Setting, bool) {
	s, ok := c.set[name]
	return s, ok
}

// String is the key's value, "" when unset.
func (c *Config) String(name string) string { return c.set[name].Value }

// Bool is a boolean key's value; false when unset.
func (c *Config) Bool(name string) bool {
	b, _ := ParseBool(c.set[name].Value)
	return b
}

// Settings is every key in registry order with its value and layer; a key no layer sets and
// without a default has Layer "" and Value "".
func (c *Config) Settings() []Setting {
	out := make([]Setting, len(c.keys))
	for i, k := range c.keys {
		s, ok := c.set[k.Name]
		if !ok {
			s = Setting{Key: k.Name}
		}
		out[i] = s
	}
	return out
}
