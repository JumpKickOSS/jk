package anchors

import (
	"strings"
	"testing"
	"time"
)

// The old engine's SessionOverlapTest, on jkd's attribution: the files a refresh saw change go to
// the session whose passing build comes next.
func TestOverlaps(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	const root = "/w"
	defs := map[string]map[string]bool{ // file -> anchors it names, to whether it defines them
		"app.properties":   {"config hotel.rate.weekend": true},
		"src/Weekend.java": {"config hotel.rate.weekend": false},
		"src/Reader.java":  {"config hotel.rate.weekend": false},
		"src/Other.java":   {"config hotel.rate.weekend": false},
	}
	anchorsOf := func(files []string) map[string]bool {
		out := map[string]bool{}
		for _, f := range files {
			for a, d := range defs[f] {
				out[a] = out[a] || d
			}
		}
		return out
	}
	edit := func(o *Overlaps, files ...string) { o.Changed(root, files) }
	line := func(o *Overlaps, s, who string, at time.Duration) string {
		return o.Line(root, s, who, t0.Add(at), anchorsOf)
	}

	t.Run("each of two sessions editing one type hears of it once", func(t *testing.T) {
		o := &Overlaps{}
		edit(o, "src/Pricing.java")
		if got := line(o, "a", "claude-code 3f9a", 0); got != "" {
			t.Errorf("nobody else edits Pricing yet: %q", got)
		}
		edit(o, "src/Pricing.java")
		if got := line(o, "b", "codex 91be", time.Minute); got != "W claude-code 3f9a is also editing Pricing" {
			t.Errorf("b: %q", got)
		}
		if got := line(o, "b", "codex 91be", 2*time.Minute); got != "" {
			t.Errorf("told once: %q", got)
		}
		if got := line(o, "a", "claude-code 3f9a", 3*time.Minute); got != "W codex 91be is also editing Pricing" {
			t.Errorf("a: %q", got)
		}
		edit(o, "src/QuoteTest.java")
		line(o, "b", "codex 91be", 4*time.Minute)
		edit(o, "src/QuoteTest.java")
		if got := line(o, "a", "claude-code 3f9a", 5*time.Minute); got != "W codex 91be is also editing QuoteTest" {
			t.Errorf("a, a second shared file: %q", got)
		}
	})
	t.Run("no line when the files differ, or for no session", func(t *testing.T) {
		o := &Overlaps{}
		edit(o, "src/A.java")
		line(o, "a", "a", 0)
		edit(o, "src/B.java")
		if got := line(o, "b", "b", time.Minute); got != "" {
			t.Errorf("%q", got)
		}
		if got := line(o, "", "", time.Minute); got != "" {
			t.Errorf("no session: %q", got)
		}
	})
	t.Run("two files meeting at an anchor one defines overlap", func(t *testing.T) {
		o := &Overlaps{}
		edit(o, "app.properties")
		line(o, "a", "claude-code 3f9a", 0)
		edit(o, "src/Weekend.java")
		if got := line(o, "b", "codex 91be", time.Minute); got != "W claude-code 3f9a is also editing config hotel.rate.weekend" {
			t.Errorf("b: %q", got)
		}
		if got := line(o, "b", "codex 91be", 2*time.Minute); got != "" {
			t.Errorf("told once: %q", got)
		}
		if got := line(o, "a", "claude-code 3f9a", 3*time.Minute); got != "W codex 91be is also editing config hotel.rate.weekend" {
			t.Errorf("a: %q", got)
		}
	})
	t.Run("two files that only read one key do not meet", func(t *testing.T) {
		o := &Overlaps{}
		edit(o, "src/Reader.java")
		line(o, "a", "a", 0)
		edit(o, "src/Other.java")
		if got := line(o, "b", "b", time.Minute); got != "" {
			t.Errorf("%q", got)
		}
	})
	t.Run("a session idle past Active overlaps nobody", func(t *testing.T) {
		o := &Overlaps{Active: 10 * time.Minute}
		edit(o, "src/Pricing.java")
		line(o, "a", "a", 0)
		edit(o, "src/Pricing.java")
		if got := line(o, "b", "b", 11*time.Minute); got != "" {
			t.Errorf("%q", got)
		}
	})
	t.Run("a session that ended edits nothing more", func(t *testing.T) {
		o := &Overlaps{}
		o.SetOpen(func(s string) bool { return s != "shell" })
		edit(o, "src/Pricing.java")
		line(o, "shell", "jk 0d70", 0)
		edit(o, "src/Pricing.java")
		line(o, "a", "codex 91be", time.Second)
		edit(o, "src/Pricing.java")
		if got := line(o, "b", "b", time.Minute); got != "W codex 91be is also editing Pricing" {
			t.Errorf("%q", got)
		}
	})
	t.Run("a long list is cut to one line", func(t *testing.T) {
		o := &Overlaps{}
		var fs []string
		for _, n := range []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo", "Foxtrot", "Golf", "Hotel", "India", "Juliet", "Kilo"} {
			fs = append(fs, "src/"+n+"Service.java")
		}
		edit(o, fs...)
		line(o, "a", "claude-code 3f9a", 0)
		edit(o, fs...)
		line(o, "c", "cursor 1", time.Second)
		edit(o, fs...)
		got := line(o, "b", "codex 91be", time.Minute)
		if len(got) > overlapWidth || !strings.HasPrefix(got, "W claude-code 3f9a and 1 more session are also editing AlphaService") || !strings.HasSuffix(got, " more)") {
			t.Errorf("%d: %q", len(got), got)
		}
	})
}
