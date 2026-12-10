package nerdfont

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/cli/output"
)

// capsFile holds what the user confirmed per terminal, written by `jk self setup-terminal`:
//
//	[terminal.<slot>]
//	caps = "all" | "wedge" | "pill" | "none"
//	source = "confirmed"
//	at = "2026-11-26"
//	version = "<terminal version>"
//	font = "<configured font>"
//	config = "<sha of the font's file stamp>"
//	fonts = "<sha of the installed-font stamp>"
//	hinted = "<digest of a fingerprint already reported stale>"
//
// The format is the one the Java client writes, kept because it was already neutral.
const capsFile = "terminal-caps.toml"

// Fingerprint is the facts a confirmation is valid under. Empty parts are facts that could not be
// determined.
type Fingerprint struct{ Version, Font, Config, Fonts string }

// differences names the parts of f that differ from stored, in a fixed order.
func (f Fingerprint) differences(stored Fingerprint) []string {
	var out []string
	if f.Version != stored.Version {
		out = append(out, "terminal version")
	}
	if f.Font != stored.Font {
		out = append(out, "terminal font")
	}
	if f.Config != stored.Config {
		out = append(out, "terminal config file")
	}
	if f.Fonts != stored.Fonts {
		out = append(out, "installed fonts")
	}
	return out
}

func fingerprintOf(id identity, font Lookup, scan Scan) Fingerprint {
	return Fingerprint{Version: id.version, Font: font.Font, Config: shortSHA(font.Stamp), Fonts: shortSHA(scan.Stamp)}
}

// shortSHA is the first 12 hex digits of the SHA-256 of s, "" for "".
func shortSHA(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

var slotUnsafe = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[^a-z0-9_-]`) })

// slotOf keys the terminal in front of the user: its id, plus over SSH the client address, since a
// different client is a different screen.
func slotOf(id identity, e env) string {
	slot := string(id.terminal)
	if id.remote {
		client := ""
		if f := strings.Fields(e.get("SSH_CONNECTION")); len(f) > 0 {
			client = f[0]
		}
		slot += "-ssh-" + client
	}
	return slotUnsafe().ReplaceAllString(strings.ToLower(slot), "_")
}

type confirmation struct {
	caps        output.NerdCaps
	at          string
	fingerprint Fingerprint
}

// readConfirmation is the entry stored for slot under the jk home. An absent, unreadable or
// malformed file, or an entry without valid caps, reads as nothing stored.
func readConfirmation(home, slot string) (confirmation, bool) {
	if home == "" {
		return confirmation{}, false
	}
	data, err := os.ReadFile(filepath.Join(home, capsFile))
	if err != nil {
		return confirmation{}, false
	}
	var doc struct {
		Terminal map[string]map[string]any `toml:"terminal"`
	}
	if toml.Unmarshal(data, &doc) != nil {
		return confirmation{}, false
	}
	t, ok := doc.Terminal[slot]
	if !ok {
		return confirmation{}, false
	}
	str := func(k string) string {
		s, _ := t[k].(string)
		return s
	}
	var c confirmation
	switch str("caps") {
	case "all":
		c.caps = output.NerdAll
	case "wedge":
		c.caps = output.WedgeOnly
	case "pill":
		c.caps = output.PillOnly
	case "none":
		c.caps = output.NerdNone
	default:
		return confirmation{}, false
	}
	c.at = str("at")
	c.fingerprint = Fingerprint{Version: str("version"), Font: str("font"), Config: str("config"), Fonts: str("fonts")}
	return c, true
}
