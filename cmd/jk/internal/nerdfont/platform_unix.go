//go:build !darwin && !windows

package nerdfont

import (
	"path/filepath"
	"strings"
)

// itermPrefs: iTerm2 is macOS only.
func itermPrefs(string) string { return "" }

func vscodeSettings(_ env, home, app string) string {
	return filepath.Join(home, ".config", app, "User", "settings.json")
}

// fontRoots are the XDG user font directory, the legacy ~/.fonts, and the system directories.
func fontRoots(e env, home string) []string {
	var roots []string
	if x := e.get("XDG_DATA_HOME"); strings.TrimSpace(x) != "" && filepath.IsAbs(x) {
		roots = append(roots, filepath.Join(x, "fonts"))
	} else if home != "" {
		roots = append(roots, filepath.Join(home, ".local", "share", "fonts"))
	}
	if home != "" {
		roots = append(roots, filepath.Join(home, ".fonts"))
	}
	return append(roots, "/usr/local/share/fonts", "/usr/share/fonts")
}
