package release

import (
	"path/filepath"

	"jumpkick.build/jk/internal/workspace"
)

// ciWhy begins UpdatesOff's answer when CI is the cause: the remedies of a form refusal differ by
// cause.
const ciWhy = "CI="

// UpdatesOff is why jk may not update itself, "" when it may: the machine's off switch
// (JK_AUTO_UPDATE, [config] auto-update in home's config.toml: "auto-update is off (<where>)"),
// else CI set (CISet: "CI=<value>", ci true: a CI runs the release its project's form chooses,
// SelectForForm, and never moves the home's current version). A
// config.toml that does not load is its error. The one reading of the switch: the background
// update's (docs/design/release.md, "Updates without asking"), and the project form's, where it
// also means jk writes no project file by itself (docs/design/project-form.md).
func UpdatesOff(home string, lookup func(string) (string, bool)) (why string, ci bool) {
	cfg, err := workspace.LoadConfig(workspace.ConfigOptions{UserFile: filepath.Join(home, "config.toml"), Env: lookup})
	if err != nil {
		return err.Error(), false
	}
	if !cfg.Bool("auto-update") {
		s, _ := cfg.Lookup("auto-update")
		return "auto-update is off (" + SettingSource(s) + ")", false
	}
	if v, ci := CISet(func(k string) string { v, _ := lookup(k); return v }); ci {
		return ciWhy + v, true
	}
	return "", false
}

// SettingSource names where setting s was set: the environment variable or the file, else its
// layer.
func SettingSource(s workspace.Setting) string {
	if s.Source != "" {
		return s.Source
	}
	return string(s.Layer)
}
