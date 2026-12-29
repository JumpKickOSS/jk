package nodepack

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// A script of the person's runs in the environment the person ran jk in, and what of it the script
// reads nobody sees: process.env is copied to child processes and read by native code, and Bun has
// its own. So the key of each action that runs one (build, type-check, test) holds every variable, by a digest
// of its value, but those of sessionEnv: one that is set, changed or gone runs the script again.
// A type-check that jk's TypeScript host answers runs no script and is keyed on none.

// sessionEnv are the variables that differ between two terminals, logins or agent sessions of one
// person and say nothing but which one it is: keyed, a new terminal would run every test again. A name that ends
// in * is a prefix. Each has its reason; docs/user/workbench.md lists them (TestSessionEnvIsDocumented).
// What a program may act on is not among them, though a terminal sets it: TERM, COLORTERM, TERM_PROGRAM,
// NO_COLOR, FORCE_COLOR.
var sessionEnv = map[string]string{
	"_":      "the command the shell started last",
	"PWD":    "the shell's directory; a script is given its package's (ofScripts)",
	"OLDPWD": "the directory before that",
	"SHLVL":  "how many shells are around this one",

	"COLUMNS": "the window's width", "LINES": "the window's height",
	"WINDOWID": "the window", "WINDOW": "screen's window",
	"TERM_SESSION_ID": "the tab", "ITERM_SESSION_ID": "the tab", "WT_SESSION": "the tab", "WT_PROFILE_ID": "the tab's settings",
	"TMUX": "the multiplexer's socket", "TMUX_PANE": "its pane", "STY": "screen's session", "ZELLIJ*": "its session and pane",
	"KITTY_*": "the window and its socket", "WEZTERM_*": "the pane and its socket", "ALACRITTY_*": "the window and its socket",
	"KONSOLE_DBUS_*": "the tab's address", "GNOME_TERMINAL_*": "the tab's address", "VSCODE_*": "the editor window's sockets",
	"STARSHIP_SESSION_KEY": "the prompt's own", "MOTD_SHOWN": "that the login greeted", "__JK_*": "jk's own shell hook",
	"FNM_MULTISHELL_PATH": "the shell's own link to its Node, which jk's stands before",

	"SSH_*": "the connection, its terminal and its agent's socket", "GPG_TTY": "the terminal",
	"XDG_SESSION_ID": "the login", "XDG_VTNR": "the login's console", "XDG_ACTIVATION_TOKEN": "how the window was opened",
	"DESKTOP_STARTUP_ID": "how the window was opened", "SESSION_MANAGER": "the desktop session's socket",
	"DBUS_SESSION_BUS_ADDRESS": "the login's bus", "SECURITYSESSIONID": "macOS's login", "XPC_*": "macOS's launch of the program",
	"INVOCATION_ID": "systemd's start of the program", "JOURNAL_STREAM": "where that writes", "SYSTEMD_EXEC_PID": "its process",
	"MANAGERPID": "the service manager's process", "WSL_INTEROP": "the session's socket to Windows", "SESSIONNAME": "Windows' login",
	"CLIENTNAME": "the remote desktop's client",

	"CLAUDE_CODE_*": "the agent's session, its sockets and folders", "CLAUDE_PID": "the agent's process",
}

// ofSession reports whether the variable is one of sessionEnv.
func ofSession(name string) bool {
	if _, ok := sessionEnv[name]; ok {
		return true
	}
	for p := range sessionEnv {
		if prefix, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return name == "" || name[0] == '=' // Windows' directory of each drive (=C:)
}

// scriptKeys are the key's items for the environment a script gets: one a variable, by a digest of its
// value (jkd seals that: protocol.KeyItem.Env). jk's own secrets and secrets.OfCommand, whose
// values no script gets, are not among them.
func scriptKeys(env map[string]string, windows bool) []protocol.KeyItem {
	var out []protocol.KeyItem
	seen := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		name := k
		if windows {
			name = strings.ToUpper(k) // Path is PATH, and may be here under both names
		}
		if seen[name] || ofSession(name) || secrets.Own(name) || secrets.IsOfCommand(name) {
			continue
		}
		seen[name] = true
		v := env[k]
		if name == "PATH" {
			v = lastingPath(v)
		}
		sum := sha256.Sum256([]byte(v))
		out = append(out, protocol.KeyItem{Name: "env " + name, Digest: "sha256:" + hex.EncodeToString(sum[:]), Env: []string{k}})
	}
	return out
}

// lastingPath is a PATH without the directory fnm makes for each shell (FNM_MULTISHELL_PATH), which holds a
// link to a Node that jk's stands before.
func lastingPath(v string) string {
	dirs := slices.DeleteFunc(filepath.SplitList(v), func(d string) bool {
		return slices.Contains(strings.Split(filepath.ToSlash(d), "/"), "fnm_multishells")
	})
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// ofScripts puts into a script's environment what it has otherwise than the caller, whose own is keyed
// nowhere: the directory it runs in as PWD, as a shell started there would, and nothing in the
// variables of the jk command (secrets.OfCommand).
func ofScripts(env map[string]string, dir string, windows bool) {
	for _, k := range secrets.OfCommand {
		env[k] = ""
	}
	if !windows {
		env["PWD"] = cmp.Or(dir, ".")
	}
}
