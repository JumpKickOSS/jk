package tui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// The slowest-tests ranking (the earlier client's SlowestTests).
const (
	// SlowMs is the wall a container or case must reach to rank; a suite with nothing this slow
	// ranks nothing and prints nothing.
	SlowMs = 1000
	// SlowTop is how many rows each list keeps.
	SlowTop = 5
)

// SlowRow is one ranked container (Case empty) or case.
type SlowRow struct {
	Member     string `json:"member"`
	Container  string `json:"container"`
	Case       string `json:"case,omitempty"`
	Tier       string `json:"tier,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// Slowest is a run's slowest containers and cases, longest first. Only what ran this time ranks: a
// container replayed from another run spent its walls there.
type Slowest struct {
	Containers []SlowRow `json:"containers,omitempty"`
	Cases      []SlowRow `json:"cases,omitempty"`
}

// Empty reports whether nothing ranked.
func (s *Slowest) Empty() bool { return s == nil || len(s.Containers) == 0 && len(s.Cases) == 0 }

// Add folds one finished container in; member is how the member is named. A container cut at its
// run's bound ranks nothing: its wall is the bound, not what its tests take (its cut case says so).
func (s *Slowest) Add(member string, r protocol.TestContainerResult) {
	if r.ReplayedFrom != 0 || r.Cut {
		return
	}
	container := strings.Join(r.Container, " ")
	if r.DurationMs >= SlowMs {
		s.Containers = trimSlow(append(s.Containers, SlowRow{Member: member, Container: container, Tier: r.Tier, DurationMs: r.DurationMs}))
	}
	for _, c := range r.Slow {
		if c.DurationMs >= SlowMs {
			s.Cases = append(s.Cases, SlowRow{Member: member, Container: container, Case: c.Case, Tier: r.Tier, DurationMs: c.DurationMs})
		}
	}
	s.Cases = trimSlow(s.Cases)
}

func trimSlow(rows []SlowRow) []SlowRow {
	slices.SortStableFunc(rows, func(a, b SlowRow) int {
		if c := cmp.Compare(b.DurationMs, a.DurationMs); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Container, b.Container); c != 0 {
			return c
		}
		return cmp.Compare(a.Case, b.Case)
	})
	if len(rows) > SlowTop {
		rows = rows[:SlowTop]
	}
	return rows
}

// SlowDuration is a test's wall as every slowest surface spells it: 640ms, 1.4s, 2m 05s.
func SlowDuration(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", max(0, ms))
	}
	if ms < 60_000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	s := (ms + 500) / 1000
	return fmt.Sprintf("%dm %02ds", s/60, s%60)
}

// caseName is a case without its parameter list, any invocation index kept:
// "build(java.nio.file.Path)[#2]" is "build[#2]".
func caseName(c string) string {
	open := strings.IndexByte(c, '(')
	if open < 0 {
		return c
	}
	if end := strings.IndexByte(c[open:], ')'); end >= 0 {
		return c[:open] + c[open+end+1:]
	}
	return c[:open]
}

// Lines is the block jk test prints above its result line:
//
//	Slowest tests
//	  containers  12.3s  OrderFlowTest                  orders · fast
//	  cases        9.8s  OrderFlowTest#ships_overnight  orders · fast
//
// A container is named within its member (a Go package by its path below the module, a class
// by its simple name); the last column names the member only when the rows span several, and
// the tier when there is one. Empty when nothing ranked.
func (s *Slowest) Lines(t Theme) []string {
	if s.Empty() {
		return nil
	}
	members := map[string]bool{}
	for _, r := range append(slices.Clone(s.Containers), s.Cases...) {
		members[r.Member] = true
	}
	var rows [][4]string
	add := func(kind string, ranked []SlowRow) {
		for i, r := range ranked {
			test := containerName(r.Member, r.Container)
			if r.Case != "" {
				test += "#" + caseName(r.Case)
			}
			var where []string
			if len(members) > 1 {
				where = append(where, r.Member)
			}
			if r.Tier != "" {
				where = append(where, r.Tier)
			}
			k := ""
			if i == 0 {
				k = kind
			}
			rows = append(rows, [4]string{k, SlowDuration(r.DurationMs), test, strings.Join(where, " · ")})
		}
	}
	add("containers", s.Containers)
	add("cases", s.Cases)
	var w [3]int
	for _, r := range rows {
		for i := range w {
			w[i] = max(w[i], len([]rune(r[i])))
		}
	}
	out := []string{t.Paint("Slowest tests", t.focused())}
	for _, r := range rows {
		kind := strings.Repeat(" ", w[0])
		if r[0] != "" {
			kind = t.Paint(padRight(r[0], w[0]), t.darkGray())
		}
		line := "  " + kind + "  " + strings.Repeat(" ", w[1]-len([]rune(r[1]))) + r[1] + "  "
		if r[3] == "" {
			out = append(out, strings.TrimRight(line+r[2], " "))
			continue
		}
		out = append(out, line+padRight(r[2], w[2])+"  "+t.Paint(r[3], t.darkGray()))
	}
	return out
}

// containerName is a container as a row names it within its member: below the member's name
// when it starts with it ("jumpkick.build/jk/internal/cas" of member "jumpkick.build/jk" is
// "internal/cas"), else its last dotted or slashed part ("com.acme.OrderFlowTest" is
// "OrderFlowTest").
func containerName(member, container string) string {
	if rest, ok := strings.CutPrefix(container, member+"/"); ok && member != "" && rest != "" {
		return rest
	}
	return simpleName(container)
}

func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-len([]rune(s))))
}
