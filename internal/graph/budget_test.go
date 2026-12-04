package graph

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCutLines(t *testing.T) {
	lines := []string{"aaaa", "bbbb", "cccc", "dddd"} // 19 bytes joined
	tests := []struct {
		name   string
		tokens int
		want   string
	}{
		{"fits", 7, "aaaa\nbbbb\ncccc\ndddd"},
		{"cut", 4, "[!] TRUNCATED: showing 2 of 4 lines (~4-token budget). Raise the token budget to 7 to get all 4. narrow it\n\naaaa\nbbbb\n... (truncated: 2 more lines. narrow it)"},
		{"tiny", 1, "[!] TRUNCATED: showing 1 of 4 lines (~1-token budget). Raise the token budget to 7 to get all 4. narrow it\n\naaa\n... (truncated: 3 more lines. narrow it)"},
	}
	for _, tt := range tests {
		if got := CutLines(lines, tt.tokens, "narrow it"); got != tt.want {
			t.Errorf("%s:\n%q\nwant\n%q", tt.name, got, tt.want)
		}
	}
}

func TestCutAnswer(t *testing.T) {
	nodes := []string{"Seed  a.go:1", "Other  b.go:2", "Third  c.go:3"}
	edges := []string{"Seed -calls-> Other  a.go:4", "Other -calls-> Third  b.go:5"}
	full := strings.Join(append(append([]string{}, nodes...), edges...), "\n")
	if got := CutAnswer(nodes, edges, 1, 1000); got != full {
		t.Errorf("fits: %q", got)
	}
	got := CutAnswer(nodes, edges, 1, 10) // 30 bytes: the first two node lines
	if !strings.HasPrefix(got, "[!] TRUNCATED: showing 2 of 3 symbols (~10 tokens).") || !strings.HasSuffix(got, "Seed  a.go:1\nOther  b.go:2\n... 1 more symbols cut") {
		t.Errorf("symbols cut:\n%s", got)
	}
	got = CutAnswer(nodes, edges, 3, 2) // the seeds are never cut
	if !strings.HasPrefix(got, "[i] All 3 symbols; 0 of 2 connections shown") {
		t.Errorf("seeds kept:\n%s", got)
	}
	got = CutAnswer(nodes, edges, 1, 23) // 69 bytes: every node and one edge
	if !strings.HasPrefix(got, "[i] All 3 symbols; 1 of 2 connections shown (~23 tokens)") || !strings.HasSuffix(got, "... 1 more connections cut") {
		t.Errorf("edges cut:\n%s", got)
	}
	// The hint names a real verb (the command table holds it: cmd/jk TestTextsNameRealVerbs).
	if !strings.Contains(got, "or ask about one symbol: jk code usages <Type.method> (MCP usages).") {
		t.Errorf("hint:\n%s", got)
	}
}

func TestCutKeepsCharacters(t *testing.T) {
	got := CutLines([]string{strings.Repeat("é", 20)}, 3, "")
	if !utf8.ValidString(got) {
		t.Errorf("cut inside a character: %q", got)
	}
}

func TestFit(t *testing.T) {
	items := []string{"aaaa", "bbbb", "cccc"}
	size := func(s string) int { return len(s) }
	tests := []struct {
		max, keep, n int
	}{
		{0, 0, 3},
		{14, 0, 3},
		{13, 0, 2},
		{9, 0, 2},
		{8, 0, 1},
		{3, 0, 0},
		{3, 2, 2},
	}
	for _, tt := range tests {
		p := Fit(items, tt.max, tt.keep, size)
		if len(p.Items) != tt.n || p.Total != 3 || p.More() != 3-tt.n {
			t.Errorf("Fit(max %d, keep %d) = %d items, more %d", tt.max, tt.keep, len(p.Items), p.More())
		}
	}
	p := Fit(items, 8, 0, size)
	if got := p.MoreLine("callers"); got != "... 2 more callers" {
		t.Errorf("MoreLine = %q", got)
	}
	if got := Fit(items, 0, 0, size).MoreLine("x"); got != "" {
		t.Errorf("uncut MoreLine = %q", got)
	}
}
