package mcptest

import "testing"

// Ceiling is a byte ceiling on text every agent turn pays for (a card, the instructions, a skill
// page, the AGENTS.md section), and the headroom it keeps: the text must stay Headroom bytes
// under Limit. A ceiling with no headroom is a tripwire, not a budget: the next true sentence
// would have to choose between being cut and moving the ceiling. Both numbers are literals where
// they are declared, so raising either is a line a reviewer reads, never a side effect.
type Ceiling struct {
	Limit, Headroom int
}

// Max is the most the text may hold: Limit less Headroom.
func (c Ceiling) Max() int { return c.Limit - c.Headroom }

// Check fails t when n bytes break the ceiling's headroom.
func (c Ceiling) Check(t testing.TB, what string, n int) {
	t.Helper()
	if n > c.Max() {
		t.Errorf("%s is %d bytes: ceiling %d keeping %d bytes of headroom, so at most %d. Cut words; "+
			"raise the ceiling only when a bench or transcripts show the words save a turn", what, n, c.Limit, c.Headroom, c.Max())
	}
}

// SkillTopic is one skill topic page as served, a pack's part included: the earlier system's
// 1,664 bytes. Shared by the MCP tools' and the agents' tests, which hold the core pages and the
// packs' pages to it.
var SkillTopic = Ceiling{Limit: 1_664, Headroom: 16}
