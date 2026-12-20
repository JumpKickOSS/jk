// Package nerdfont answers nerd-font = "auto": which Nerd Font glyph families the terminal in
// front of the user can draw.
//
// Deny by default. Detection runs on the startup path of every command that prints colour, so it
// starts no process and queries no terminal, and it reads a file only when its tier is reached.
// The tiers short-circuit in order:
//
//  1. environments that never want private-use glyphs: CI, TERM=dumb;
//  2. terminals that bundle or draw the glyphs (Ghostty, kitty, WezTerm, Windows Terminal),
//     recognised from the environment alone, inside tmux, screen and zellij too;
//  3. what the user confirmed in `jk self setup-terminal`, stored in <jk home>/terminal-caps.toml,
//     while the terminal's fingerprint still matches (read only: the client never writes it);
//  4. over SSH nothing, since the font lives on the client; on Terminal.app nothing;
//  5. the terminal's configured font (iTerm2, VS Code, Zed, Alacritty, Konsole, foot, Rio, Hyper)
//     and, for terminals that fall back per glyph, the Nerd Fonts installed on the machine.
//
// Every failure degrades: an absent, unreadable or malformed source yields its tier's default.
// Detection cannot fail a command.
package nerdfont

import (
	"os"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/cli/output"
)

// Confidence is how much a Result can be trusted.
type Confidence int

// Confidence levels, most trusted first.
const (
	// Confirmed: the user confirmed it for this terminal and nothing has changed since.
	Confirmed Confidence = iota
	// Known: the terminal or its configured font states it.
	Known
	// Inferred: from the fonts installed on the machine, or a floor the terminal guarantees.
	Inferred
	// Unknown: nothing identified the terminal or its font; glyphs are off.
	Unknown
)

func (c Confidence) String() string {
	switch c {
	case Confirmed:
		return "confirmed"
	case Known:
		return "known"
	case Inferred:
		return "inferred"
	}
	return "unknown"
}

// Stale is a stored confirmation that no longer matches this terminal: its slot, the fingerprint
// now, and the names of the parts that changed.
type Stale struct {
	Slot    string
	Current Fingerprint
	Changed []string
}

// Result is the outcome with its provenance. Source is a short stable token, Reason prose; both
// are shown by jk doctor. Cache describes the state of the stored confirmation. Stale is set when
// a stored confirmation was rejected.
type Result struct {
	Caps       output.NerdCaps
	Source     string
	Reason     string
	Confidence Confidence
	Cache      string
	Stale      *Stale
}

// Sources are what detection reads. A zero field means the real one.
type Sources struct {
	Env       func(string) (string, bool) // the environment; nil is os.LookupEnv
	Home      string                      // the jk home holding terminal-caps.toml; "" is $JK_HOME, else <UserHome>/.jk
	UserHome  string                      // the user's home; "" is $HOME, else os.UserHomeDir
	Fonts     TerminalFonts               // the terminal's configured font; nil reads its config files
	Installed InstalledFonts              // the installed-font scan; nil scans this OS's font directories
}

// env is a nil-safe lookup returning "" for an unset variable.
type env func(string) (string, bool)

func (e env) get(k string) string {
	v, _ := e(k)
	return v
}

// resolve fills the zero fields of s with the real sources.
func (s Sources) resolve() Sources {
	if s.Env == nil {
		s.Env = os.LookupEnv
	}
	e := env(s.Env)
	if s.UserHome == "" {
		s.UserHome = strings.TrimSpace(e.get("HOME"))
		if s.UserHome == "" {
			s.UserHome, _ = os.UserHomeDir()
		}
	}
	if s.Home == "" {
		if h := e.get("JK_HOME"); h != "" {
			s.Home = h
		} else if s.UserHome != "" {
			s.Home = filepath.Join(s.UserHome, ".jk")
		}
	}
	if s.Fonts == nil {
		s.Fonts = ConfigFonts(s.Env, s.UserHome)
	}
	if s.Installed == nil {
		roots := fontRoots(e, s.UserHome)
		s.Installed = func() Scan { return ScanFonts(roots) }
	}
	return s
}

// Detect resolves nerd-font = "auto". It never panics, whatever the injected sources do.
func Detect(s Sources) Result {
	s = s.resolve()
	e := env(s.Env)
	if ci.Declared(e.get) { // the CI variable itself: what a person sees (package ci)
		return result(output.NerdNone, "ci", "CI environment", Known)
	}
	if e.get("TERM") == "dumb" {
		return result(output.NerdNone, "term-dumb", "TERM=dumb", Known)
	}

	id := identify(e)
	// Terminals that draw our four codepoints whatever the configured font, because they bundle
	// Nerd Font symbols or draw the glyphs themselves.
	switch id.terminal {
	case Ghostty:
		return result(output.NerdAll, "bundled-terminal", "Ghostty bundles Nerd Font symbols", Known)
	case Kitty:
		return result(output.NerdAll, "bundled-terminal", "kitty bundles Symbols Nerd Font", Known)
	case WezTerm:
		return result(output.NerdAll, "bundled-terminal", "WezTerm bundles Nerd Font Symbols", Known)
	case WindowsTerminal:
		// builtinGlyphs (default on since 1.21) draws U+E0B0-U+E0BF from an internal vector
		// table, ignoring the configured font; that range covers all four of our glyphs.
		return result(output.NerdAll, "builtin-glyphs", "Windows Terminal draws powerline glyphs itself", Known)
	}

	p := probe{id: id, fonts: s.Fonts, installed: s.Installed}
	cacheState := "no confirmation stored"
	var stale *Stale
	slot := slotOf(id, e)
	if entry, ok := readConfirmation(s.Home, slot); ok {
		fp := fingerprintOf(id, p.font(), p.scan())
		changed := fp.differences(entry.fingerprint)
		if len(changed) == 0 {
			return Result{
				Caps:       entry.caps,
				Source:     "confirmed",
				Reason:     "confirmed in setup-terminal on " + entry.at,
				Confidence: Confirmed,
				Cache:      "valid (" + slot + ")",
			}
		}
		stale = &Stale{Slot: slot, Current: fp, Changed: changed}
		cacheState = "stale, " + strings.Join(changed, ", ") + " changed (" + slot + ")"
	}
	r := p.heuristic()
	r.Cache, r.Stale = cacheState, stale
	return r
}

func result(caps output.NerdCaps, source, reason string, c Confidence) Result {
	return Result{Caps: caps, Source: source, Reason: reason, Confidence: c, Cache: "not consulted"}
}

// probe reads the font sources at most once each, and only when asked.
type probe struct {
	id        identity
	fonts     TerminalFonts
	installed InstalledFonts

	looked, scanned bool
	lookup          Lookup
	scanResult      Scan
}

func (p *probe) font() Lookup {
	if !p.looked {
		p.looked = true
		p.lookup = safeLookup(p.fonts, p.id.terminal)
	}
	return p.lookup
}

func (p *probe) scan() Scan {
	if !p.scanned {
		p.scanned = true
		p.scanResult = safeScan(p.installed)
	}
	return p.scanResult
}

// safeLookup reads one injected source without trusting it: a panic costs the glyphs only.
func safeLookup(f TerminalFonts, t Terminal) (l Lookup) {
	defer func() {
		if recover() != nil {
			l = Lookup{}
		}
	}()
	return f(t)
}

func safeScan(f InstalledFonts) (s Scan) {
	defer func() {
		if recover() != nil {
			s = Scan{}
		}
	}()
	return f()
}

// heuristic is the tiers that read the terminal's own font and the installed fonts.
func (p *probe) heuristic() Result {
	t := p.id.terminal
	if p.id.remote {
		// The font lives on the client, so any file readable here describes the wrong machine.
		return result(output.NerdNone, "remote-session", "SSH session; the client font is unknown", Unknown)
	}
	switch t {
	case AppleTerminal:
		// Pinned off, not to the wedge: Terminal.app draws no powerline glyph itself, and its font
		// is an NSKeyedArchiver blob deliberately not decoded.
		return result(output.NerdNone, "apple-terminal", "Terminal.app draws no powerline glyphs itself", Known)
	case ITerm2, VSCode, Zed:
		// These draw only from the configured font.
		return fromFont(p.font(), string(t), t.label(), output.NerdNone)
	}
	if t.fallsBack() {
		floor := output.NerdNone
		if t == Alacritty {
			floor = output.WedgeOnly // Alacritty draws the classic powerline set itself
		}
		byFont := fromFont(p.font(), string(t), t.label(), floor)
		if byFont.Caps == output.NerdAll {
			return byFont
		}
		merged := union(byFont.Caps, p.scan().Caps)
		if merged == byFont.Caps {
			return byFont
		}
		return result(merged, "installed-fonts", t.label()+" falls back to installed fonts; one is a Nerd Font", Inferred)
	}
	// Unidentified: a Nerd Font on disk is a weak signal, so grant only the triangles.
	if p.scan().Caps.Wedge {
		return result(output.WedgeOnly, "installed-fonts", "terminal not identified; Nerd Font installed, triangles only", Inferred)
	}
	return result(output.NerdNone, "unknown-terminal", "no terminal identified; glyphs stay off", Unknown)
}

// fromFont turns a configured font into caps. floor is granted unconditionally and the font can
// only add to it, so a font that cannot be read costs the upgrade, never the floor.
func fromFont(l Lookup, source, label string, floor output.NerdCaps) Result {
	if l.Font == "" {
		c := Unknown
		if floor.Any() {
			c = Inferred
		}
		return result(floor, source, label+" — font not determined", c)
	}
	return result(union(FontCaps(l.Font), floor), source, label+" font "+l.Font, Known)
}

func union(a, b output.NerdCaps) output.NerdCaps {
	return output.NerdCaps{Wedge: a.Wedge || b.Wedge, Pill: a.Pill || b.Pill}
}
