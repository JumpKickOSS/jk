package nerdfont

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
)

// kv is an environment of alternating names and values.
func kv(pairs ...string) func(string) (string, bool) {
	m := map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// fontsFor answers font for terminal t and nothing for any other.
func fontsFor(t Terminal, font string) TerminalFonts {
	return func(x Terminal) Lookup {
		if x == t {
			return Lookup{Font: font}
		}
		return Lookup{}
	}
}

// anyFont answers font for every terminal.
func anyFont(font string) TerminalFonts { return func(Terminal) Lookup { return Lookup{Font: font} } }

var (
	noFonts   TerminalFonts  = func(Terminal) Lookup { return Lookup{} }
	plain     InstalledFonts = func() Scan { return Scan{Caps: output.NerdNone, Stamp: "plain"} }
	nerd      InstalledFonts = func() Scan { return Scan{Caps: output.NerdAll, Stamp: "nerd"} }
	panicking InstalledFonts = func() Scan { panic("boom") }
)

// hermetic is Sources with nothing real: an empty jk home and user home, and stubbed fonts.
func hermetic(t *testing.T, e func(string) (string, bool), fonts TerminalFonts, installed InstalledFonts) Sources {
	t.Helper()
	dir := t.TempDir()
	return Sources{Env: e, Home: dir, UserHome: dir, Fonts: fonts, Installed: installed}
}

func TestDetectTiers(t *testing.T) {
	cases := []struct {
		name      string
		env       func(string) (string, bool)
		fonts     TerminalFonts
		installed InstalledFonts
		caps      output.NerdCaps
		source    string     // "" means not checked
		reason    string     // a substring; "" means not checked
		conf      Confidence // checked when checkConf
		checkConf bool
	}{
		// Gates.
		{name: "ci true", env: kv("CI", "true"), caps: output.NerdNone, source: "ci"},
		{name: "ci 1", env: kv("CI", "1"), caps: output.NerdNone, source: "ci"},
		{name: "ci beats ghostty", env: kv("CI", "true", "TERM_PROGRAM", "ghostty"), caps: output.NerdNone, source: "ci"},
		{name: "ci false is no gate", env: kv("CI", "false", "TERM_PROGRAM", "ghostty"), caps: output.NerdAll},
		{name: "ci no is no gate", env: kv("CI", "no", "TERM_PROGRAM", "ghostty"), caps: output.NerdAll},
		{name: "a CI's own variable alone is no gate", env: kv("JENKINS_URL", "http://ci/", "TERM_PROGRAM", "ghostty"), caps: output.NerdAll},
		{name: "dumb", env: kv("TERM", "dumb"), caps: output.NerdNone, source: "term-dumb"},

		// Terminals that bundle or draw the glyphs.
		{name: "ghostty", env: kv("TERM_PROGRAM", "ghostty"), caps: output.NerdAll, source: "bundled-terminal", reason: "Ghostty"},
		{name: "kitty", env: kv("TERM_PROGRAM", "kitty"), caps: output.NerdAll, source: "bundled-terminal"},
		{name: "wezterm any case", env: kv("TERM_PROGRAM", "WezTerm"), caps: output.NerdAll, source: "bundled-terminal"},
		{name: "ghostty by TERM", env: kv("TERM", "xterm-ghostty"), caps: output.NerdAll},
		{name: "kitty by TERM", env: kv("TERM", "xterm-kitty"), caps: output.NerdAll},
		{name: "windows terminal", env: kv("WT_SESSION", "d3adb33f"), caps: output.NerdAll, source: "builtin-glyphs"},
		{name: "windows terminal from wsl", env: kv("WT_SESSION", "abc", "WSL_DISTRO_NAME", "Ubuntu", "TERM", "xterm-256color"), caps: output.NerdAll},
		{
			name: "ghostty inside tmux",
			env:  kv("TMUX", "x", "TERM_PROGRAM", "tmux", "TERM", "tmux-256color", "GHOSTTY_RESOURCES_DIR", "/g"),
			caps: output.NerdAll, conf: Known, checkConf: true,
		},

		// SSH.
		{name: "ssh tty", env: kv("SSH_TTY", "/dev/ttys001"), caps: output.NerdNone, source: "remote-session"},
		{name: "ssh connection", env: kv("SSH_CONNECTION", "10.0.0.1 22 10.0.0.2 22"), caps: output.NerdNone},
		{name: "forwarded capable TERM beats ssh", env: kv("SSH_TTY", "/dev/ttys001", "TERM", "xterm-ghostty"), caps: output.NerdAll},
		{
			name: "ssh beats a local config file", env: kv("SSH_TTY", "/dev/ttys001", "TERM_PROGRAM", "iTerm.app"),
			fonts: anyFont("MesloLGS NF"), caps: output.NerdNone, source: "remote-session",
		},

		// Identified terminals.
		{name: "apple terminal pinned off", env: kv("TERM_PROGRAM", "Apple_Terminal"), caps: output.NerdNone, source: "apple-terminal"},
		{name: "iterm nerd postscript", env: kv("TERM_PROGRAM", "iTerm.app"), fonts: fontsFor(ITerm2, "JetBrainsMonoNFM-Regular 12"), caps: output.NerdAll, source: "iterm2", reason: "iTerm2 font JetBrainsMonoNFM-Regular 12"},
		{name: "iterm nerd", env: kv("TERM_PROGRAM", "iTerm.app"), fonts: fontsFor(ITerm2, "MesloLGS NF 13"), caps: output.NerdAll},
		{name: "iterm plain", env: kv("TERM_PROGRAM", "iTerm.app"), fonts: fontsFor(ITerm2, "Monaco 12"), caps: output.NerdNone},
		{name: "iterm powerline", env: kv("TERM_PROGRAM", "iTerm.app"), fonts: fontsFor(ITerm2, "Cascadia Mono PL 12"), caps: output.WedgeOnly},
		{name: "iterm font unreadable", env: kv("TERM_PROGRAM", "iTerm.app"), caps: output.NerdNone, reason: "not determined", conf: Unknown, checkConf: true},
		{name: "iterm inside tmux", env: kv("TMUX", "x", "TERM_PROGRAM", "tmux", "ITERM_SESSION_ID", "w0t0p0"), fonts: fontsFor(ITerm2, "MesloLGS NF 13"), caps: output.NerdAll},
		{name: "font-driven ignores installed fonts", env: kv("TERM_PROGRAM", "iTerm.app"), fonts: fontsFor(ITerm2, "Monaco 12"), installed: nerd, caps: output.NerdNone},
		{name: "alacritty log", env: kv("ALACRITTY_LOG", "x"), fonts: fontsFor(Alacritty, "FiraCode Nerd Font"), caps: output.NerdAll, source: "alacritty"},
		{name: "alacritty window id", env: kv("ALACRITTY_WINDOW_ID", "x"), fonts: fontsFor(Alacritty, "FiraCode Nerd Font"), caps: output.NerdAll, source: "alacritty"},
		{name: "alacritty socket", env: kv("ALACRITTY_SOCKET", "x"), fonts: fontsFor(Alacritty, "FiraCode Nerd Font"), caps: output.NerdAll, source: "alacritty"},
		{name: "alacritty floor plain font", env: kv("ALACRITTY_LOG", "x"), fonts: fontsFor(Alacritty, "JetBrains Mono"), caps: output.WedgeOnly},
		{name: "alacritty floor powerline", env: kv("ALACRITTY_LOG", "x"), fonts: fontsFor(Alacritty, "Cascadia Mono PL"), caps: output.WedgeOnly},
		{name: "alacritty floor no font", env: kv("ALACRITTY_LOG", "x"), caps: output.WedgeOnly, conf: Inferred, checkConf: true},
		{name: "alacritty upgrades", env: kv("ALACRITTY_LOG", "x"), fonts: fontsFor(Alacritty, "MesloLGS NF"), caps: output.NerdAll},
		{name: "alacritty upgrades postscript", env: kv("ALACRITTY_LOG", "x"), fonts: fontsFor(Alacritty, "JetBrainsMonoNFM-Regular"), caps: output.NerdAll},
		{name: "alacritty pills from installed", env: kv("ALACRITTY_LOG", "x"), installed: nerd, caps: output.NerdAll, source: "installed-fonts"},
		{name: "vscode", env: kv("TERM_PROGRAM", "vscode"), fonts: fontsFor(VSCode, "Hack Nerd Font Mono"), caps: output.NerdAll},
		{name: "zed", env: kv("TERM_PROGRAM", "zed"), fonts: fontsFor(Zed, "Menlo"), caps: output.NerdNone},
		{
			name: "fallback terminal uses an installed nerd font", env: kv("KONSOLE_VERSION", "230804"),
			fonts: fontsFor(Konsole, "DejaVu Sans Mono"), installed: nerd,
			caps: output.NerdAll, source: "installed-fonts", reason: "Konsole falls back", conf: Inferred, checkConf: true,
		},
		{name: "fallback terminal without a nerd font", env: kv("VTE_VERSION", "7402"), caps: output.NerdNone},
		{name: "broken scan costs only the upgrade", env: kv("VTE_VERSION", "7"), installed: panicking, caps: output.NerdNone},
		{
			name: "known terminal, nothing found", env: kv("TERM_PROGRAM", "Hyper"),
			caps: output.NerdNone, source: "hyper", reason: "Hyper", conf: Unknown, checkConf: true,
		},

		// Unidentified.
		{name: "unknown", env: kv(), caps: output.NerdNone, source: "unknown-terminal", conf: Unknown, checkConf: true},
		{name: "unknown with nerd font installed", env: kv(), installed: nerd, caps: output.WedgeOnly, source: "installed-fonts", conf: Inferred, checkConf: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fonts, installed := c.fonts, c.installed
			if fonts == nil {
				fonts = noFonts
			}
			if installed == nil {
				installed = plain
			}
			r := Detect(hermetic(t, c.env, fonts, installed))
			if r.Caps != c.caps {
				t.Errorf("caps = %+v, want %+v (%+v)", r.Caps, c.caps, r)
			}
			if c.source != "" && r.Source != c.source {
				t.Errorf("source = %q, want %q", r.Source, c.source)
			}
			if c.reason != "" && !strings.Contains(r.Reason, c.reason) {
				t.Errorf("reason = %q, want it to contain %q", r.Reason, c.reason)
			}
			if c.checkConf && r.Confidence != c.conf {
				t.Errorf("confidence = %v, want %v", r.Confidence, c.conf)
			}
			if r.Source == "" || r.Reason == "" || r.Cache == "" {
				t.Errorf("every result carries a source, a reason and a cache state: %+v", r)
			}
		})
	}
}

// The environment tiers read nothing; a font-driven terminal asks for exactly one font.
func TestDetectReadsLazily(t *testing.T) {
	cases := []struct {
		name         string
		env          func(string) (string, bool)
		lookups      int
		scans        int
		cacheTouched bool
	}{
		{name: "ci", env: kv("CI", "true")},
		{name: "dumb", env: kv("TERM", "dumb")},
		{name: "ghostty", env: kv("TERM_PROGRAM", "ghostty")},
		{name: "kitty via TERM", env: kv("TERM", "xterm-kitty")},
		{name: "wezterm", env: kv("TERM_PROGRAM", "WezTerm")},
		{name: "windows terminal", env: kv("WT_SESSION", "x")},
		{name: "ssh", env: kv("SSH_TTY", "/dev/ttys001"), cacheTouched: true},
		{name: "apple terminal", env: kv("TERM_PROGRAM", "Apple_Terminal"), cacheTouched: true},
		{name: "unknown", env: kv(), scans: 1, cacheTouched: true},
		{name: "iterm", env: kv("TERM_PROGRAM", "iTerm.app"), lookups: 1, cacheTouched: true},
		{name: "konsole", env: kv("KONSOLE_VERSION", "1"), lookups: 1, scans: 1, cacheTouched: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var lookups, scans int
			fonts := func(Terminal) Lookup { lookups++; return Lookup{} }
			installed := func() Scan { scans++; return Scan{} }
			s := hermetic(t, c.env, fonts, installed)
			// The cache-state string says whether the confirmation tier was reached.
			r := Detect(s)
			if lookups != c.lookups || scans != c.scans {
				t.Errorf("lookups=%d scans=%d, want %d and %d", lookups, scans, c.lookups, c.scans)
			}
			if touched := r.Cache != "not consulted"; touched != c.cacheTouched {
				t.Errorf("cache = %q, consulted=%v want %v", r.Cache, touched, c.cacheTouched)
			}
		})
	}
}

func TestDetectSurvivesHostileSources(t *testing.T) {
	hostile := func(t Terminal) Lookup {
		switch t {
		case ITerm2, Alacritty:
			panic("boom")
		}
		return Lookup{}
	}
	cases := []struct {
		env   func(string) (string, bool)
		floor output.NerdCaps
	}{
		{kv("TERM_PROGRAM", "iTerm.app"), output.NerdNone},
		{kv("ALACRITTY_LOG", "x"), output.WedgeOnly},
		{kv("TERM_PROGRAM", "vscode"), output.NerdNone},
		{kv("TERM_PROGRAM", "zed"), output.NerdNone},
	}
	for _, c := range cases {
		if r := Detect(hermetic(t, c.env, hostile, panicking)); r.Caps != c.floor {
			t.Errorf("%+v: caps %+v, want the floor %+v", r, r.Caps, c.floor)
		}
	}
}

// writeConfirmation stores an entry as the Java client's `jk self setup-terminal` writes it.
func writeConfirmation(t *testing.T, home, slot, caps string, fp Fingerprint) {
	t.Helper()
	q := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
	}
	text := "# Written by `jk self setup-terminal`; safe to delete.\n\n[terminal." + slot + "]\n" +
		"caps = " + q(caps) + "\nsource = \"confirmed\"\nat = \"2026-11-20\"\n" +
		"version = " + q(fp.Version) + "\nfont = " + q(fp.Font) + "\nconfig = " + q(fp.Config) +
		"\nfonts = " + q(fp.Fonts) + "\n"
	if err := os.WriteFile(filepath.Join(home, capsFile), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDetectConfirmation(t *testing.T) {
	plainFP := Fingerprint{Fonts: shortSHA("plain")}
	cases := []struct {
		name      string
		slot      string
		storeCaps string
		stored    Fingerprint
		env       func(string) (string, bool)
		installed InstalledFonts
		caps      output.NerdCaps
		source    string
		cache     string
		changed   []string
	}{
		{
			name: "confirmation overrides the heuristics", slot: "apple-terminal", storeCaps: "wedge", stored: plainFP,
			env: kv("TERM_PROGRAM", "Apple_Terminal"), installed: plain,
			caps: output.WedgeOnly, source: "confirmed", cache: "valid (apple-terminal)",
		},
		{
			name: "an installed font makes it stale", slot: "apple-terminal", storeCaps: "wedge", stored: plainFP,
			env: kv("TERM_PROGRAM", "Apple_Terminal"), installed: nerd,
			caps: output.NerdNone, source: "apple-terminal",
			cache: "stale, installed fonts changed (apple-terminal)", changed: []string{"installed fonts"},
		},
		{
			name: "a new terminal version makes it stale", slot: "iterm2", storeCaps: "all",
			stored: Fingerprint{Version: "3.5.0", Font: "Monaco 12", Fonts: shortSHA("plain")},
			env:    kv("TERM_PROGRAM", "iTerm.app", "TERM_PROGRAM_VERSION", "3.5.1"), installed: plain,
			caps: output.NerdNone, source: "iterm2", changed: []string{"terminal version"},
		},
		{
			name: "one terminal does not answer for another", slot: "apple-terminal", storeCaps: "all", stored: plainFP,
			env: kv("TERM_PROGRAM", "Hyper"), installed: plain,
			caps: output.NerdNone, source: "hyper", cache: "no confirmation stored",
		},
		{
			name: "remote session confirmed for its client", slot: "unknown-ssh-10_0_0_7", storeCaps: "all", stored: plainFP,
			env: kv("SSH_CONNECTION", "10.0.0.7 5000 10.0.0.1 22"), installed: plain,
			caps: output.NerdAll, source: "confirmed",
		},
		{
			name: "another client is another screen", slot: "unknown-ssh-10_0_0_7", storeCaps: "all", stored: plainFP,
			env: kv("SSH_CONNECTION", "10.0.0.8 5000 10.0.0.1 22"), installed: plain,
			caps: output.NerdNone, source: "remote-session",
		},
		{
			name: "ci beats a confirmation", slot: "unknown", storeCaps: "all", stored: plainFP,
			env: kv("CI", "true"), installed: plain, caps: output.NerdNone, source: "ci", cache: "not consulted",
		},
		{
			name: "bogus caps reads as nothing stored", slot: "unknown", storeCaps: "bogus", stored: plainFP,
			env: kv(), installed: plain, caps: output.NerdNone, source: "unknown-terminal", cache: "no confirmation stored",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fonts := noFonts
			if c.stored.Font != "" {
				fonts = anyFont(c.stored.Font)
			}
			s := hermetic(t, c.env, fonts, c.installed)
			writeConfirmation(t, s.Home, c.slot, c.storeCaps, c.stored)
			r := Detect(s)
			if r.Caps != c.caps || r.Source != c.source {
				t.Errorf("got %+v, want caps %+v source %q", r, c.caps, c.source)
			}
			if c.cache != "" && r.Cache != c.cache {
				t.Errorf("cache = %q, want %q", r.Cache, c.cache)
			}
			if c.source == "confirmed" && (r.Confidence != Confirmed || r.Reason != "confirmed in setup-terminal on 2026-11-20") {
				t.Errorf("confirmed result: %+v", r)
			}
			switch {
			case c.changed == nil && r.Stale != nil:
				t.Errorf("unexpected stale: %+v", r.Stale)
			case c.changed != nil && (r.Stale == nil || strings.Join(r.Stale.Changed, ",") != strings.Join(c.changed, ",")):
				t.Errorf("stale = %+v, want changed %v", r.Stale, c.changed)
			}
		})
	}
}

func TestDetectRealHomesAreDerivedFromTheEnvironment(t *testing.T) {
	home := t.TempDir()
	jkHome := filepath.Join(home, "elsewhere")
	if err := os.MkdirAll(jkHome, 0o700); err != nil {
		t.Fatal(err)
	}
	writeConfirmation(t, jkHome, "unknown", "pill", Fingerprint{Fonts: shortSHA("plain")})
	r := Detect(Sources{Env: kv("HOME", home, "JK_HOME", jkHome), Fonts: noFonts, Installed: plain})
	if r.Caps != output.PillOnly || r.Source != "confirmed" {
		t.Errorf("JK_HOME not honoured: %+v", r)
	}
	if err := os.MkdirAll(filepath.Join(home, ".jk"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeConfirmation(t, filepath.Join(home, ".jk"), "unknown", "all", Fingerprint{Fonts: shortSHA("plain")})
	r = Detect(Sources{Env: kv("HOME", home), Fonts: noFonts, Installed: plain})
	if r.Caps != output.NerdAll {
		t.Errorf("~/.jk not derived from HOME: %+v", r)
	}
}
