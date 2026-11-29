package nerdfont

import "strings"

// Terminal is a terminal jk tells apart, as its stable lowercase id (used in cache slots and shown
// by jk doctor).
type Terminal string

// Terminals. Unknown is anything else.
const (
	Ghostty         Terminal = "ghostty"
	Kitty           Terminal = "kitty"
	WezTerm         Terminal = "wezterm"
	WindowsTerminal Terminal = "windows-terminal"
	ITerm2          Terminal = "iterm2"
	AppleTerminal   Terminal = "apple-terminal"
	Alacritty       Terminal = "alacritty"
	VSCode          Terminal = "vscode"
	Zed             Terminal = "zed"
	Konsole         Terminal = "konsole"
	VTE             Terminal = "vte"
	Foot            Terminal = "foot"
	Rio             Terminal = "rio"
	Warp            Terminal = "warp"
	Tabby           Terminal = "tabby"
	Hyper           Terminal = "hyper"
	UnknownTerminal Terminal = "unknown"
)

// label is the terminal's name in prose.
func (t Terminal) label() string {
	switch t {
	case ITerm2:
		return "iTerm2"
	case VSCode:
		return "VS Code"
	case Zed:
		return "Zed"
	case Alacritty:
		return "Alacritty"
	case Konsole:
		return "Konsole"
	case VTE:
		return "VTE terminal"
	case Foot:
		return "foot"
	case Rio:
		return "Rio"
	case Warp:
		return "Warp"
	case Tabby:
		return "Tabby"
	case Hyper:
		return "Hyper"
	}
	return string(t)
}

// fallsBack reports whether the terminal draws a missing glyph from any installed font.
func (t Terminal) fallsBack() bool {
	switch t {
	case Alacritty, Konsole, VTE, Foot, Rio, Warp, Tabby, Hyper:
		return true
	}
	return false
}

// identity is which terminal is drawing this session, from the environment alone.
type identity struct {
	terminal    Terminal
	multiplexed bool
	remote      bool
	version     string
}

// identify reads the signals in order of how reliably they name the outermost terminal.
// TERM_PROGRAM wins when it names a terminal; multiplexers overwrite it, so the variables their
// panes inherit come next, then TERM. Over SSH only TERM and LC_TERMINAL count: the other
// variables describe the server, not the client.
func identify(e env) identity {
	termProgram := lower(e.get("TERM_PROGRAM"))
	term := lower(e.get("TERM"))
	id := identity{
		multiplexed: set(e, "TMUX") || set(e, "STY") || set(e, "ZELLIJ") || termProgram == "tmux" ||
			strings.HasPrefix(term, "screen") || strings.HasPrefix(term, "tmux"),
		remote: set(e, "SSH_TTY") || set(e, "SSH_CONNECTION"),
	}
	if id.remote {
		id.terminal = fromTerm(term)
		if id.terminal == UnknownTerminal && lower(e.get("LC_TERMINAL")) == "iterm2" {
			id.terminal = ITerm2
		}
		if id.terminal == ITerm2 {
			id.version = strings.TrimSpace(e.get("LC_TERMINAL_VERSION"))
		}
		return id
	}
	if id.terminal = fromTermProgram(termProgram); id.terminal != UnknownTerminal {
		id.version = strings.TrimSpace(e.get("TERM_PROGRAM_VERSION"))
		return id
	}
	if id.terminal = fromMarkers(e); id.terminal == UnknownTerminal {
		id.terminal = fromTerm(term)
	}
	switch id.terminal {
	case Konsole:
		id.version = strings.TrimSpace(e.get("KONSOLE_VERSION"))
	case VTE:
		id.version = strings.TrimSpace(e.get("VTE_VERSION"))
	}
	return id
}

func fromTermProgram(p string) Terminal {
	switch p {
	case "ghostty":
		return Ghostty
	case "kitty":
		return Kitty
	case "wezterm":
		return WezTerm
	case "iterm.app":
		return ITerm2
	case "apple_terminal":
		return AppleTerminal
	case "alacritty":
		return Alacritty
	case "vscode":
		return VSCode
	case "zed":
		return Zed
	case "rio":
		return Rio
	case "warpterminal":
		return Warp
	case "tabby":
		return Tabby
	case "hyper":
		return Hyper
	}
	return UnknownTerminal
}

// fromMarkers reads the variables a terminal exports to its children; they survive a
// multiplexer in the pane.
func fromMarkers(e env) Terminal {
	has := func(names ...string) bool {
		for _, n := range names {
			if set(e, n) {
				return true
			}
		}
		return false
	}
	switch {
	case has("GHOSTTY_RESOURCES_DIR", "GHOSTTY_BIN_DIR"):
		return Ghostty
	case has("KITTY_WINDOW_ID", "KITTY_PID"):
		return Kitty
	case has("WEZTERM_EXECUTABLE", "WEZTERM_PANE"):
		return WezTerm
	case has("WT_SESSION"):
		return WindowsTerminal
	case has("ITERM_SESSION_ID"):
		return ITerm2
	case has("ALACRITTY_LOG", "ALACRITTY_WINDOW_ID", "ALACRITTY_SOCKET"):
		return Alacritty
	case has("KONSOLE_VERSION"):
		return Konsole
	case has("VTE_VERSION"):
		return VTE
	}
	return UnknownTerminal
}

func fromTerm(term string) Terminal {
	switch {
	case term == "xterm-ghostty":
		return Ghostty
	case term == "xterm-kitty":
		return Kitty
	case strings.HasPrefix(term, "alacritty"):
		return Alacritty
	case strings.HasPrefix(term, "foot"):
		return Foot
	case strings.HasPrefix(term, "wezterm"):
		return WezTerm
	}
	return UnknownTerminal
}

func set(e env, name string) bool { return strings.TrimSpace(e.get(name)) != "" }

func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
