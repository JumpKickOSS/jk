package front

import (
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
)

// The status's tier is exact only when every code file has exact facts: a pass that landed with none
// (its checker failed on the project, JK-1X0FS) leaves the workspace syntactic, one that reached
// some of the files mixed. Files only the outline tier reads are no code.
func TestStatusTier(t *testing.T) {
	landed := time.Unix(1_800_000_000, 0)
	exact := func(files int) graphsvc.MemberStatus {
		return graphsvc.MemberStatus{Dir: ".", ExactPacks: []string{"p"}, ExactAt: landed, Files: 10, ExactFiles: files}
	}
	for _, c := range []struct {
		name    string
		members []graphsvc.MemberStatus
		want    string
	}{
		{"every file exact", []graphsvc.MemberStatus{exact(10)}, "exact"},
		{"some files exact", []graphsvc.MemberStatus{exact(4)}, "mixed"},
		{"all but one exact", []graphsvc.MemberStatus{exact(9)}, "mixed"},
		{"a pass landed with no facts", []graphsvc.MemberStatus{exact(0)}, "syntactic"},
		{"no pass yet", []graphsvc.MemberStatus{{Dir: ".", ExactPacks: []string{"p"}, Files: 10}}, "syntactic"},
		{"pending over facts", []graphsvc.MemberStatus{func() graphsvc.MemberStatus { m := exact(10); m.Pending = true; return m }()}, "mixed"},
		{"failed over facts", []graphsvc.MemberStatus{func() graphsvc.MemberStatus { m := exact(10); m.ExactErr = "boom"; return m }()}, "mixed"},
		{"failed, no facts", []graphsvc.MemberStatus{func() graphsvc.MemberStatus { m := exact(0); m.ExactErr = "boom"; return m }()}, "syntactic"},
		{"no pack offers it", []graphsvc.MemberStatus{{Dir: ".", Files: 10}}, "syntactic"},
	} {
		if got := statusTier(graphsvc.Status{Files: 13, OutlineFiles: 3, Members: c.members}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A member's status line says why it is not exact: the failure, the pass's progress, or, for a
// pass that landed, what it reported (cut to one line of at most 200 characters).
func TestMemberStatusNote(t *testing.T) {
	landed := time.Unix(1_800_000_000, 0)
	base := graphsvc.MemberStatus{Dir: "web", ExactPacks: []string{"node"}, ExactAt: landed, Files: 15003}
	long := "TS2322: " + strings.Repeat("x", 300)
	for _, c := range []struct {
		name  string
		edit  func(*graphsvc.MemberStatus)
		exact bool
		note  string
	}{
		{"failed", func(m *graphsvc.MemberStatus) {
			m.ExactErr = "the checker failed on web (stack overflow in parse)\nat …"
		}, false, "exact pass failed: the checker failed on web (stack overflow in parse)"},
		{"failed on these inputs", func(m *graphsvc.MemberStatus) {
			m.ExactErr, m.Again = "the checker failed on web", "it runs again when the files or settings change or a build passes"
		}, false, "exact pass failed: the checker failed on web; it runs again when the files or settings change or a build passes"},
		{"failed, running again", func(m *graphsvc.MemberStatus) {
			m.ExactErr, m.Again, m.Pending, m.Progress = "the checker failed on web", "running again on what changed since", true, "exact pass running 2.0 s"
		}, false, "exact pass failed: the checker failed on web; running again on what changed since (exact pass running 2.0 s)"},
		{"exact", func(m *graphsvc.MemberStatus) { m.ExactFiles = 15003 }, true, "15003 of 15003 files exact"},
		{"problems", func(m *graphsvc.MemberStatus) {
			m.ExactFiles, m.Diagnostics, m.FirstDiag = 15000, 2, "src/a.ts: TS2304: Cannot find name 'x'"
		},
			true, "15000 of 15003 files exact; the exact pass reported 2 problems, first: src/a.ts: TS2304: Cannot find name 'x'"},
		{"a long problem", func(m *graphsvc.MemberStatus) { m.Diagnostics, m.FirstDiag = 1, long+"\nsecond line" },
			false, "0 of 15003 files exact; the exact pass reported 1 problem, first: " + long[:200] + "…"},
		{"no pack", func(m *graphsvc.MemberStatus) { m.ExactPacks = nil }, false, "no pack offers exact facts"},
	} {
		m := base
		c.edit(&m)
		got := memberStatus(m)
		if got.Exact != c.exact || got.Note != c.note {
			t.Errorf("%s: exact %v, note %q; want %v, %q", c.name, got.Exact, got.Note, c.exact, c.note)
		}
	}
}
