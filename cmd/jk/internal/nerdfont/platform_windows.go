package nerdfont

import (
	"path/filepath"
	"strings"
)

// itermPrefs: iTerm2 is macOS only.
func itermPrefs(string) string { return "" }

// vscodeSettings is under %APPDATA%, else the roaming profile under the home.
func vscodeSettings(e env, home, app string) string {
	base := e.get("APPDATA")
	if strings.TrimSpace(base) == "" {
		base = filepath.Join(home, "AppData", "Roaming")
	}
	return filepath.Join(base, app, "User", "settings.json")
}

// fontRoots are the per-user and the system font directories.
func fontRoots(e env, _ string) []string {
	var roots []string
	if local := e.get("LOCALAPPDATA"); strings.TrimSpace(local) != "" {
		roots = append(roots, filepath.Join(local, "Microsoft", "Windows", "Fonts"))
	}
	root := e.get("SystemRoot")
	if strings.TrimSpace(root) == "" {
		root = `C:\Windows`
	}
	return append(roots, filepath.Join(root, "Fonts"))
}
