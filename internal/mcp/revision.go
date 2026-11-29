package mcp

import "strings"

// Revision is an MCP protocol revision. initialize answers the revision the
// client asked for when the server speaks it, else [Latest]; what a session
// may use follows from the revision it negotiated.
type Revision string

// The revisions this server speaks, oldest first.
const (
	Rev20241105 Revision = "2024-11-05"
	Rev20250326 Revision = "2025-03-26"
	Rev20250618 Revision = "2025-06-18"
	Rev20251125 Revision = "2025-11-25"
)

// Revisions is every revision spoken, oldest first.
var Revisions = []Revision{Rev20241105, Rev20250326, Rev20250618, Rev20251125}

// Latest is the newest revision spoken.
const Latest = Rev20251125

// HTTPDefault is what an HTTP request that names no revision and rides on no
// known session speaks: the Streamable HTTP transport's own default.
const HTTPDefault = Rev20250326

// ParseRevision is the revision s names, if the server speaks it.
func ParseRevision(s string) (Revision, bool) {
	s = strings.TrimSpace(s)
	for _, r := range Revisions {
		if string(r) == s {
			return r, true
		}
	}
	return "", false
}

// Negotiate is the answer to an initialize that asked for requested.
func Negotiate(requested string) Revision {
	if r, ok := ParseRevision(requested); ok {
		return r
	}
	return Latest
}

// Batches reports whether JSON-RPC batches are accepted: removed in 2025-06-18.
func (r Revision) Batches() bool { return r < Rev20250618 }

// FormElicitation reports whether form-mode elicitation exists: from 2025-06-18.
func (r Revision) FormElicitation() bool { return r >= Rev20250618 }

// URLElicitation reports whether URL-mode elicitation and the mode field
// exist: from 2025-11-25.
func (r Revision) URLElicitation() bool { return r >= Rev20251125 }

// ElicitModes are the elicitation/create modes a client declared at
// initialize, as far as the negotiated revision carries them.
type ElicitModes struct {
	Form bool `json:"form"`
	URL  bool `json:"url"`
}

// None reports whether the client can be asked nothing.
func (m ElicitModes) None() bool { return !m.Form && !m.URL }

// declaredModes reads initialize's params.capabilities under r. "elicitation": {}
// is form mode alone; URL mode needs "url": {} and 2025-11-25.
func declaredModes(capabilities any, r Revision) ElicitModes {
	if !r.FormElicitation() {
		return ElicitModes{}
	}
	caps, _ := capabilities.(map[string]any)
	e, ok := caps["elicitation"].(map[string]any)
	if !ok {
		return ElicitModes{}
	}
	if !r.URLElicitation() {
		return ElicitModes{Form: true}
	}
	_, form := e["form"]
	_, url := e["url"]
	if !form && !url {
		return ElicitModes{Form: true}
	}
	return ElicitModes{Form: form, URL: url}
}
