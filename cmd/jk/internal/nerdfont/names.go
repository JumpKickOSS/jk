package nerdfont

import (
	"strings"

	"jumpkick.build/jk/internal/cli/output"
)

// FontCaps is the glyph families a font setting can be trusted to render. The setting may be a
// comma-separated stack; the answer is the union across entries, because a terminal finds the
// glyph in a later family (a stack ending in Symbols Nerd Font is nerd-capable).
//
// A Nerd Font carries both the triangles and the half-circles; a classic Powerline patch only the
// triangles. "Nerd Font" matches in any case, and the NF/NFM/NFP/PL suffixes match at a right-hand
// delimiter or the end, uppercase, with nothing asked of the character before: the PostScript names
// macOS stores concatenate them (JetBrainsMonoNFM-Regular, MesloLGSNF-Regular).
func FontCaps(setting string) output.NerdCaps {
	var caps output.NerdCaps
	for _, entry := range strings.Split(setting, ",") {
		caps = union(caps, singleFontCaps(entry))
		if caps == output.NerdAll {
			break
		}
	}
	return caps
}

// nerdSuffixes are the Nerd Font family suffixes: bare, Mono and Propo.
var nerdSuffixes = []string{"NFM", "NFP", "NF"}

func singleFontCaps(font string) output.NerdCaps {
	// Quotes dropped; a trailing point size ("Menlo-Regular 13") is harmless to every test below.
	s := strings.TrimSpace(strings.NewReplacer(`"`, " ", "'", " ").Replace(font))
	if s == "" {
		return output.NerdNone
	}
	l := strings.ToLower(s)
	if strings.Contains(l, "nerd font") || strings.Contains(l, "nerdfont") {
		return output.NerdAll
	}
	for _, t := range nerdSuffixes {
		if hasSuffixToken(s, t) {
			return output.NerdAll
		}
	}
	if strings.Contains(l, "powerline") || hasSuffixToken(s, "PL") {
		return output.WedgeOnly
	}
	return output.NerdNone
}

// hasSuffixToken reports whether token occurs in s followed by a delimiter or the end. The right
// edge and the case carry the discrimination: CONFLUENCE and "NFL Team" have a letter after NF,
// and Inconsolata or Info never spell it in capitals.
func hasSuffixToken(s, token string) bool {
	for from := 0; ; {
		i := strings.Index(s[from:], token)
		if i < 0 {
			return false
		}
		end := from + i + len(token)
		if end == len(s) || strings.IndexByte(" -_.", s[end]) >= 0 {
			return true
		}
		from += i + 1
	}
}
