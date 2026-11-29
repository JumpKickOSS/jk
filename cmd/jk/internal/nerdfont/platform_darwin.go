package nerdfont

import "path/filepath"

// itermPrefs is iTerm2's preferences file. cfprefsd owns the live value and flushes it lazily,
// so a settings change can take a moment to reach the file.
func itermPrefs(home string) string {
	if home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Preferences", "com.googlecode.iterm2.plist")
}

func vscodeSettings(_ env, home, app string) string {
	return filepath.Join(home, "Library", "Application Support", app, "User", "settings.json")
}

// fontRoots are the user's and the machine's font directories.
func fontRoots(_ env, home string) []string {
	var roots []string
	if home != "" {
		roots = append(roots, filepath.Join(home, "Library", "Fonts"))
	}
	return append(roots, "/Library/Fonts")
}
