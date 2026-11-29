package daemon

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Settled jobs are kept for late attachers only while their event logs together stay within
// RetainBytes: a daemon that ran a few large jobs forgets the oldest instead of holding every
// log (it grew by tens of MiB per whole-tree test run). The newest is always kept.
func TestSettledJobsAreForgottenPastTheirByteBudget(t *testing.T) {
	h := startDaemon(t, func(c *Config) { c.RetainBytes = 64 << 10 })
	c := h.dial()
	line := strings.Repeat("x", 1000)
	var ids []int64
	for i := 0; i < 4; i++ {
		out := call[protocol.JobOutcome](t, c, "job/submit",
			selftest("x", SelftestArgs{Steps: 1, Output: []string{line, line, line, line, line, line, line, line, line, line,
				line, line, line, line, line, line, line, line, line, line, line, line, line, line, line, line, line, line, line, line}}, false))
		ids = append(ids, out.Job)
	}
	if h.d.Job(ids[len(ids)-1]) == nil {
		t.Fatal("the newest settled job was forgotten")
	}
	if h.d.Job(ids[0]) != nil {
		t.Fatalf("job %d (about 30 KiB of events) is still held under a 64 KiB budget after three more", ids[0])
	}
	held := int64(0)
	for _, id := range ids {
		if j := h.d.Job(id); j != nil {
			held += j.heldBytes()
		}
	}
	if held > 64<<10+40<<10 {
		t.Fatalf("settled jobs hold %d bytes", held)
	}
}
