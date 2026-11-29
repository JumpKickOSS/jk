package nerdfont

import "testing"

func TestIdentify(t *testing.T) {
	cases := []struct {
		name string
		env  func(string) (string, bool)
		want identity
	}{
		{"term program and version", kv("TERM_PROGRAM", "iTerm.app", "TERM_PROGRAM_VERSION", "3.5.1"), identity{terminal: ITerm2, version: "3.5.1"}},
		{"ghostty under tmux", kv("TMUX", "/tmp/tmux-1/default,1,0", "TERM_PROGRAM", "tmux", "GHOSTTY_RESOURCES_DIR", "/x"), identity{terminal: Ghostty, multiplexed: true}},
		{"kitty under tmux", kv("TERM_PROGRAM", "tmux", "KITTY_WINDOW_ID", "3"), identity{terminal: Kitty, multiplexed: true}},
		{"wezterm under tmux", kv("TERM_PROGRAM", "tmux", "WEZTERM_PANE", "0"), identity{terminal: WezTerm, multiplexed: true}},
		{"iterm under tmux", kv("TERM_PROGRAM", "tmux", "ITERM_SESSION_ID", "w0t0p0"), identity{terminal: ITerm2, multiplexed: true}},
		{"alacritty under tmux", kv("TERM_PROGRAM", "tmux", "ALACRITTY_SOCKET", "/s"), identity{terminal: Alacritty, multiplexed: true}},
		{"screen by STY", kv("STY", "123.pts-0.host"), identity{terminal: UnknownTerminal, multiplexed: true}},
		{"zellij", kv("ZELLIJ", "0"), identity{terminal: UnknownTerminal, multiplexed: true}},
		{"screen by TERM", kv("TERM", "screen-256color"), identity{terminal: UnknownTerminal, multiplexed: true}},
		{"plain xterm", kv("TERM", "xterm-256color"), identity{terminal: UnknownTerminal}},
		{"term program outranks inherited markers", kv("TERM_PROGRAM", "vscode", "GHOSTTY_RESOURCES_DIR", "/x"), identity{terminal: VSCode}},
		{"konsole", kv("KONSOLE_VERSION", "230804"), identity{terminal: Konsole, version: "230804"}},
		{"vte", kv("VTE_VERSION", "7402"), identity{terminal: VTE, version: "7402"}},
		{"foot", kv("TERM", "foot"), identity{terminal: Foot}},
		{"foot direct", kv("TERM", "foot-direct"), identity{terminal: Foot}},
		{"blank exports are no signal", kv("KONSOLE_VERSION", " ", "WT_SESSION", ""), identity{terminal: UnknownTerminal}},
		{"remote ignores local markers", kv("SSH_TTY", "/dev/pts/1", "TERM_PROGRAM", "iTerm.app", "KITTY_WINDOW_ID", "1"), identity{terminal: UnknownTerminal, remote: true}},
		{"remote trusts TERM", kv("SSH_CONNECTION", "1 2 3 4", "TERM", "xterm-ghostty"), identity{terminal: Ghostty, remote: true}},
		{"remote trusts LC_TERMINAL", kv("SSH_TTY", "x", "LC_TERMINAL", "iTerm2", "LC_TERMINAL_VERSION", "3.5.1"), identity{terminal: ITerm2, remote: true, version: "3.5.1"}},
		{"windows terminal", kv("WT_SESSION", "abc"), identity{terminal: WindowsTerminal}},
		{"warp", kv("TERM_PROGRAM", "WarpTerminal"), identity{terminal: Warp}},
		{"nothing", kv(), identity{terminal: UnknownTerminal}},
	}
	for _, c := range cases {
		if got := identify(env(c.env)); got != c.want {
			t.Errorf("%s: identify = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestSlot(t *testing.T) {
	cases := []struct {
		env  func(string) (string, bool)
		want string
	}{
		{kv("SSH_CONNECTION", "10.0.0.7 5000 10.0.0.1 22", "TERM", "xterm-256color"), "unknown-ssh-10_0_0_7"},
		{kv("SSH_CONNECTION", "fe80::1%eth0 5000 fe80::2 22"), "unknown-ssh-fe80__1_eth0"},
		{kv("SSH_TTY", "/dev/pts/1"), "unknown-ssh-"},
		{kv("TERM_PROGRAM", "iTerm.app"), "iterm2"},
		{kv("WT_SESSION", "x"), "windows-terminal"},
	}
	for _, c := range cases {
		e := env(c.env)
		if got := slotOf(identify(e), e); got != c.want {
			t.Errorf("slot = %q, want %q", got, c.want)
		}
	}
}
