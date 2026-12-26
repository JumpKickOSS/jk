// Package clientcfg reads the client's own settings: the [config] table of the user's
// <jk home>/config.toml and of the project's jk.toml, the user file's root-level nerd-font, and
// lays them under the environment and the command line with the provenance of every value.
//
// It reads nothing else from either file: the rest of a jk.toml (members, toolchains, packs) is
// the daemon's. Startup cost is the point: a file is read only when a command asks (never for
// --version or --help), each at most once, and a file that is missing, unreadable or malformed is
// an empty layer whose error is kept for `jk doctor`, never a failed command (as the earlier
// client's JkConfigLoader: local preferences fall back to their defaults).
//
// Precedence, highest first: flag, environment, project file, user file, default. The project
// file is the jk.toml nearest the start directory (climbing no higher than a
// JK_CEILING_DIRECTORIES entry), or the file --config-file names; --no-config reads neither file.
package clientcfg

import (
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/osfile"
)

// The files.
const (
	// UserFile is the user's file under the jk home.
	UserFile = "config.toml"
	// Manifest is a project's file.
	Manifest = "jk.toml"
	// CeilingEnv lists directories an upward search never climbs into (as GIT_CEILING_DIRECTORIES).
	CeilingEnv = "JK_CEILING_DIRECTORIES"
)

// Key is one client setting: its name in [config], the environment variables that set it, and the
// global option that sets it ("" for none).
type Key struct {
	Name string
	// Env are the variables, highest first. NO_COLOR is special: any non-empty value means never.
	Env []string
	// Flag is the canonical global option name; Negation is the option that turns it off.
	Flag, Negation string
	// Choices are the values a string key takes; nil means a boolean.
	Choices []string
	// Default is the value when no layer sets it.
	Default string
	// Root keys live at the top of the user file, not in [config], and no project sets them.
	Root bool
	// Machine keys are in the user file's [config] only: a project's is not taken (the daemon
	// refuses it at its line).
	Machine bool
	Help    string
}

// Keys are every setting the client reads, in the order `jk config` lists them.
var Keys = []Key{
	{Name: "color", Env: []string{"JK_COLOR", "NO_COLOR"}, Flag: "color", Choices: []string{"auto", "always", "never"}, Default: "auto", Help: "When to colorize output"},
	{Name: "no-ansi", Env: []string{"JK_NO_ANSI"}, Flag: "no-ansi", Default: "false", Help: "ASCII-only output; implies no-progress"},
	{Name: "force-ansi", Env: []string{"JK_FORCE_ANSI"}, Default: "false", Help: "Emit ANSI into a file, under TERM=dumb or CI"},
	{Name: "no-osc", Env: []string{"JK_NO_OSC"}, Flag: "no-osc", Default: "false", Help: "No title, taskbar, notification or link sequences"},
	{Name: "no-progress", Env: []string{"JK_NO_PROGRESS"}, Flag: "no-progress", Default: "false", Help: "No progress bars or spinners"},
	{Name: "notify", Env: []string{"JK_NOTIFY"}, Flag: "notify", Negation: "no-notify", Choices: []string{"auto", "always", "never"}, Default: "auto", Help: "Desktop notification when a build ends"},
	{Name: "build-output", Env: []string{"JK_BUILD_OUTPUT"}, Default: "false", Help: "Open the process-output window (Ctrl-O) from the start"},
	{Name: "quiet", Env: []string{"JK_QUIET"}, Flag: "quiet", Default: "false", Help: "Suppress informational output"},
	{Name: "verbose", Env: []string{"JK_VERBOSE"}, Flag: "verbose", Default: "false", Help: "Print additional diagnostic output"},
	{Name: "offline", Env: []string{"JK_OFFLINE"}, Flag: "offline", Default: "false", Help: "No network access"},
	{Name: "force", Env: []string{"JK_FORCE"}, Flag: "force", Default: "false", Help: "Redo work and re-fetch deps"},
	{Name: "toolchain-download", Env: []string{"JK_TOOLCHAIN_DOWNLOAD"}, Default: "true", Help: "Download a toolchain a harness's host needs on first use"},
	{Name: "dir", Flag: "dir", Default: "", Help: "Default for -C/--dir"},
	{Name: "auto-update", Env: []string{"JK_AUTO_UPDATE"}, Default: "true", Machine: true, Help: "Update jk in the background (false for CI and offline machines)"},
	{Name: "nerd-font", Env: []string{"JK_NERD_FONT", "NERD_FONT"}, Choices: []string{"auto", "on", "off", "wedge", "pill"}, Default: "auto", Root: true, Help: "Nerd Font glyphs"},
}

// KeyNamed is the key called name.
func KeyNamed(name string) (Key, bool) {
	for _, k := range Keys {
		if k.Name == name {
			return k, true
		}
	}
	return Key{}, false
}

// Origin is where a value came from.
type Origin int

// The origins, lowest first.
const (
	OriginDefault Origin = iota
	OriginUser
	OriginProject
	OriginEnv
	OriginFlag
)

func (o Origin) String() string {
	return [...]string{"default", "user", "project", "env", "flag"}[o]
}

// Value is one setting's value as a layer wrote it, with where.
type Value struct {
	Raw    string
	Origin Origin
	// Where is the file, the variable or the option that set it; "" for a default.
	Where string
}

// Options say which files to read.
type Options struct {
	// Home is the jk home holding config.toml.
	Home string
	// Start is where the project search begins (the -C directory, else the working directory).
	Start string
	// ConfigFile replaces the project search with this file (--config-file).
	ConfigFile string
	// NoConfig reads neither file (--no-config).
	NoConfig bool
	// Ceilings is JK_CEILING_DIRECTORIES as given.
	Ceilings string
}

// Files is the two file layers, read.
type Files struct {
	// User and Project are the files read ("" when none was found or --no-config).
	User, Project string
	// values holds the file settings, project over user.
	values map[string]Value
	// Errors are the files that could not be read or parsed, each naming the file.
	Errors []error
	// Unknown are the [config] keys no setting reads, as "file: key".
	Unknown []string
}

// Load reads the file layers. It never fails: a bad file is an empty layer plus an entry in Errors.
func Load(o Options) Files {
	f := Files{values: map[string]Value{}}
	if o.NoConfig {
		return f
	}
	if o.Home != "" {
		p := filepath.Join(o.Home, UserFile)
		if f.read(p, OriginUser) {
			f.User = p
		}
	}
	project := o.ConfigFile
	if project == "" {
		project = FindProject(o.Start, o.Ceilings)
	} else if !filepath.IsAbs(project) && o.Start != "" {
		project = filepath.Join(o.Start, project)
	}
	if project != "" {
		if f.read(project, OriginProject) || o.ConfigFile != "" {
			f.Project = project
		}
	}
	return f
}

// Value is the file layers' value of key, project over user.
func (f Files) Value(key string) (Value, bool) {
	v, ok := f.values[key]
	return v, ok
}

// document is what is decoded from either file.
type document struct {
	Config   map[string]any `toml:"config"`
	NerdFont any            `toml:"nerd-font"`
}

// read lays the file at path into f. It reports whether the file exists.
func (f *Files) read(path string, origin Origin) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			f.Errors = append(f.Errors, err)
		} else if origin == OriginProject {
			// Only an explicit --config-file reaches here missing.
			f.Errors = append(f.Errors, fmt.Errorf("%s: %w", path, fs.ErrNotExist))
		}
		return false
	}
	var doc document
	if err := toml.Unmarshal(data, &doc); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			line, col := de.Position()
			err = fmt.Errorf("%s:%d:%d: %s", path, line, col, de.Error())
		} else {
			err = fmt.Errorf("%s: %w", path, err)
		}
		f.Errors = append(f.Errors, err)
		return true
	}
	for name, raw := range doc.Config {
		k, ok := KeyNamed(name)
		if !ok || k.Root || k.Machine && origin != OriginUser {
			f.Unknown = append(f.Unknown, path+": config."+name)
			continue
		}
		f.values[name] = Value{Raw: scalar(raw), Origin: origin, Where: path}
	}
	if doc.NerdFont != nil && origin == OriginUser {
		f.values["nerd-font"] = Value{Raw: scalar(doc.NerdFont), Origin: origin, Where: path}
	}
	slices.Sort(f.Unknown)
	return true
}

// scalar is a TOML value as the earlier client's flat scan read it: its text.
func scalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case nil:
		return ""
	}
	return fmt.Sprint(v)
}

// FindProject is the jk.toml nearest start: start itself, then each parent until the next would be
// a ceiling. "" when there is none.
func FindProject(start, ceilings string) string { return first(Projects(start, ceilings)) }

// FindProjectAbove is the jk.toml nearest above dir, not dir's own; "" when there is none.
func FindProjectAbove(dir, ceilings string) string {
	return first(func(yield func(string) bool) {
		for p := range Projects(dir, ceilings) {
			if filepath.Dir(p) != filepath.Clean(dir) && !yield(p) {
				return
			}
		}
	})
}

func first(seq iter.Seq[string]) string {
	for p := range seq {
		return p
	}
	return ""
}

// Projects is every jk.toml at and above start, nearest first, below any ceiling. One above start
// that belongs to another user is none (osfile.ForeignOwner): its settings and its workspace are
// not this project's.
func Projects(start, ceilings string) iter.Seq[string] {
	return func(yield func(string) bool) {
		if start == "" {
			return
		}
		from, err := filepath.Abs(start)
		if err != nil {
			return
		}
		stops := ceilingSet(ceilings)
		for dir := from; ; {
			p := filepath.Join(dir, Manifest)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && (dir == from || foreignOwner(p, from) == "") {
				if !yield(p) {
					return
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir || stops[parent] {
				return
			}
			dir = parent
		}
	}
}

// foreignOwner is osfile.ForeignOwner; a variable for the tests, which own every file they make.
var foreignOwner = osfile.ForeignOwner

// ceilingSet is the absolute entries of a JK_CEILING_DIRECTORIES value, each also by its real path.
func ceilingSet(raw string) map[string]bool {
	out := map[string]bool{}
	for _, e := range filepath.SplitList(raw) {
		e = strings.TrimSpace(e)
		if e == "" || !filepath.IsAbs(e) {
			continue
		}
		out[filepath.Clean(e)] = true
		if real, err := osfile.EvalLinks(e); err == nil {
			out[real] = true
		}
	}
	return out
}

// Setting is one key's effective value and where it came from.
type Setting struct {
	Key   Key
	Value Value
	// Valid is false when the winning layer's text is not one the key takes (it is then ignored by
	// the readers, which fall through to the default).
	Valid bool
}

// Lookup answers an environment variable.
type Lookup func(string) (string, bool)

// Resolve is every key's effective value: flag (flagValue answers a global option's value, "true"
// for a flag that is set), environment, files, default.
func Resolve(f Files, env Lookup, flagValue func(name string) (string, bool)) []Setting {
	out := make([]Setting, 0, len(Keys))
	for _, k := range Keys {
		out = append(out, resolveKey(k, f, env, flagValue))
	}
	return out
}

func resolveKey(k Key, f Files, env Lookup, flagValue func(string) (string, bool)) Setting {
	if flagValue != nil {
		if k.Negation != "" {
			if v, ok := flagValue(k.Negation); ok && v == "true" {
				return Setting{Key: k, Value: Value{Raw: negated(k), Origin: OriginFlag, Where: "--" + k.Negation}, Valid: true}
			}
		}
		if k.Flag != "" {
			if v, ok := flagValue(k.Flag); ok && v != "" {
				if k.Choices != nil && k.Negation != "" && v == "true" {
					v = "always"
				}
				return Setting{Key: k, Value: Value{Raw: v, Origin: OriginFlag, Where: "--" + k.Flag}, Valid: valid(k, v)}
			}
		}
	}
	if env != nil {
		for _, name := range k.Env {
			v, ok := env(name)
			if !ok {
				continue
			}
			if name == "NO_COLOR" {
				if v != "" {
					return Setting{Key: k, Value: Value{Raw: "never", Origin: OriginEnv, Where: name}, Valid: true}
				}
				continue
			}
			if name == "NERD_FONT" {
				if b, ok := ParseBool(v); ok {
					raw := "off"
					if b {
						raw = "on"
					}
					return Setting{Key: k, Value: Value{Raw: raw, Origin: OriginEnv, Where: name}, Valid: true}
				}
				continue
			}
			if valid(k, v) {
				return Setting{Key: k, Value: Value{Raw: v, Origin: OriginEnv, Where: name}, Valid: true}
			}
		}
	}
	if v, ok := f.Value(k.Name); ok {
		return Setting{Key: k, Value: v, Valid: valid(k, v.Raw)}
	}
	return Setting{Key: k, Value: Value{Raw: k.Default}, Valid: true}
}

func negated(k Key) string {
	if k.Choices != nil {
		return "never"
	}
	return "false"
}

// valid reports whether raw is a value k takes.
func valid(k Key, raw string) bool {
	if k.Name == "dir" {
		return true
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	if k.Choices == nil {
		_, ok := ParseBool(s)
		return ok
	}
	if k.Name == "notify" {
		_, ok := ParseNotify(s)
		return ok
	}
	if k.Name == "nerd-font" {
		if _, ok := ParseBool(s); ok {
			return true
		}
	}
	return slices.Contains(k.Choices, s)
}

// ParseBool reads a boolean as jk reads every boolean: true/false, yes/no, on/off, 1/0.
func ParseBool(raw string) (value, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// Notify is the desktop-notification policy.
type Notify int

// The policies; NotifyAuto notifies when the estimate or the elapsed time reaches a minute.
const (
	NotifyAuto Notify = iota
	NotifyAlways
	NotifyNever
)

// ParseNotify reads auto, always or never, and the booleans (true is always, false never).
func ParseNotify(raw string) (Notify, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto":
		return NotifyAuto, true
	case "always", "true", "yes", "on", "1":
		return NotifyAlways, true
	case "never", "false", "no", "off", "0":
		return NotifyNever, true
	}
	return NotifyAuto, false
}
