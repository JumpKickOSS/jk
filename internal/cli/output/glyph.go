package output

import "strings"

// NerdCaps is which Nerd Font glyph families may be painted. Two axes, because the powerline
// triangles (wedge) are in essentially every patched font and the half-circles (pill) only in
// Nerd Font v2+.
type NerdCaps struct{ Wedge, Pill bool }

// The fixed capability sets.
var (
	NerdNone  = NerdCaps{}
	NerdAll   = NerdCaps{true, true}
	WedgeOnly = NerdCaps{Wedge: true}
	PillOnly  = NerdCaps{Pill: true}
)

// Any reports whether any private-use glyph is allowed.
func (c NerdCaps) Any() bool { return c.Wedge || c.Pill }

// NerdMode is the declared Nerd Font intent, before detection.
type NerdMode int

// Nerd Font modes.
const (
	NerdAuto NerdMode = iota
	NerdOff
	NerdOn
	NerdWedge
	NerdPill
)

// ParseNerdMode reads JK_NERD_FONT or the config's nerd-font: a boolean, or auto, wedge, pill
// (TOML quotes stripped). ok is false for anything else, blank included, so the caller falls to
// the next layer.
func ParseNerdMode(raw string) (NerdMode, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		v = strings.TrimSpace(v[1 : len(v)-1])
	}
	switch v {
	case "":
		return NerdAuto, false
	case "auto":
		return NerdAuto, true
	case "wedge":
		return NerdWedge, true
	case "pill":
		return NerdPill, true
	}
	return nerdBool(v)
}

// parseNerdBoolOnly reads the host-wide NERD_FONT, which has no notion of jk's axes: booleans
// only.
func parseNerdBoolOnly(raw string) (NerdMode, bool) { return nerdBool(raw) }

func nerdBool(raw string) (NerdMode, bool) {
	b, ok := parseBool(raw)
	switch {
	case !ok:
		return NerdAuto, false
	case b:
		return NerdOn, true
	default:
		return NerdOff, true
	}
}

// Caps is the fixed capability set of every mode but NerdAuto.
func (m NerdMode) Caps() NerdCaps {
	switch m {
	case NerdOn:
		return NerdAll
	case NerdWedge:
		return WedgeOnly
	case NerdPill:
		return PillOnly
	}
	return NerdNone
}

// GlyphMode is the coarse chrome mode of a stream: private-use glyphs, Unicode without them, or
// ASCII.
type GlyphMode int

// Glyph modes.
const (
	GlyphPlain GlyphMode = iota
	GlyphANSI
	GlyphNerd
)

func (g GlyphMode) String() string {
	switch g {
	case GlyphNerd:
		return "nerd"
	case GlyphANSI:
		return "ansi"
	}
	return "plain"
}

// glyphs is the glyph mode for a stream that may (or may not) carry ANSI.
func glyphs(ansi bool, caps NerdCaps) GlyphMode {
	switch {
	case !ansi:
		return GlyphPlain
	case caps.Any():
		return GlyphNerd
	}
	return GlyphANSI
}
