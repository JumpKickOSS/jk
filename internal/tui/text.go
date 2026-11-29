package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Durations, as jk spells them: four faces, each deliberate (the earlier client's DurationText).

// Clock is a ticking face from whole seconds: 14s, 1m 02s, 1h 05m 09s.
func Clock(totalSec int64) string {
	s := max(0, totalSec)
	h, m, sec := s/3600, (s%3600)/60, s%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh %02dm %02ds", h, m, sec)
	case m > 0:
		return fmt.Sprintf("%dm %02ds", m, sec)
	}
	return strconv.FormatInt(sec, 10) + "s"
}

// ClockMillis is Clock from milliseconds: negatives clamp to zero, the remainder floors away.
func ClockMillis(ms int64) string { return Clock(max(0, ms) / 1000) }

// Human is a settled duration: 712ms, 3.1s, 2m 4s, 1h 3m 2s, 1d 12h 13m 5s.
func Human(d time.Duration) string {
	ms := d.Milliseconds()
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	total := ms / 1000
	if total < 60 {
		tenths := (ms + 50) / 100 // half up, as the earlier client's %.1f
		return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
	}
	days, hours, mins, secs := total/86400, (total%86400)/3600, (total%3600)/60, total%60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd %dh %dm %ds", days, hours, mins, secs)
	case hours > 0:
		return fmt.Sprintf("%dh %dm %ds", hours, mins, secs)
	}
	return fmt.Sprintf("%dm %ds", mins, secs)
}

// CoarseFloor is a prediction, floored so it never over-states: <1s, 8s, 1m 20s.
func CoarseFloor(ms int64) string {
	s := ms / 1000
	if ms <= 0 || s == 0 {
		return "<1s"
	}
	if s >= 60 {
		return fmt.Sprintf("%dm %ds", s/60, s%60)
	}
	return strconv.FormatInt(s, 10) + "s"
}

// OmitZero is the status-table face: 1d 4h 12s, 22s, 38ms, and "—" when negative.
func OmitZero(ms int64) string {
	if ms < 0 {
		return "—"
	}
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	t := ms / 1000
	parts := make([]string, 0, 4)
	if d := t / 86400; d > 0 {
		parts = append(parts, strconv.FormatInt(d, 10)+"d")
	}
	if h := t % 86400 / 3600; h > 0 {
		parts = append(parts, strconv.FormatInt(h, 10)+"h")
	}
	if m := t % 3600 / 60; m > 0 {
		parts = append(parts, strconv.FormatInt(m, 10)+"m")
	}
	if s := t % 60; s > 0 || len(parts) == 0 {
		parts = append(parts, strconv.FormatInt(s, 10)+"s")
	}
	return strings.Join(parts, " ")
}

// Uptime is the daemon's age: 4s, 3m 4s, 2h 0m 4s, 1d 2h 3m 4s.
func Uptime(ms int64) string {
	s := max(0, ms) / 1000
	d, h, m, sec := s/86400, (s%86400)/3600, (s%3600)/60, s%60
	var b strings.Builder
	if d > 0 {
		fmt.Fprintf(&b, "%dd ", d)
	}
	if d > 0 || h > 0 {
		fmt.Fprintf(&b, "%dh ", h)
	}
	if d > 0 || h > 0 || m > 0 {
		fmt.Fprintf(&b, "%dm ", m)
	}
	fmt.Fprintf(&b, "%ds", sec)
	return b.String()
}

// Took is a settle line's duration suffix: "took 3.1s" in dark-gray italic, or "- took 3.1s" on
// a plain theme, where the dash stands in for the colour. suspendedMs > 0 adds
// ", suspended 4m 34s".
func (t Theme) Took(d time.Duration, suspendedMs int64) string {
	body := "took " + Human(d)
	if suspendedMs > 0 {
		body += ", suspended " + Human(time.Duration(suspendedMs)*time.Millisecond)
	}
	return t.tookLine(body)
}

// TookWaiting is Took for a unit that spent waitedMs of it blocked: "took 15.4s, 14.9s waiting".
func (t Theme) TookWaiting(d time.Duration, waitedMs int64) string {
	body := "took " + Human(d)
	if waitedMs > 0 {
		body += ", " + Human(time.Duration(waitedMs)*time.Millisecond) + " waiting"
	}
	return t.tookLine(body)
}

func (t Theme) tookLine(body string) string {
	if !t.ANSI {
		return "- " + body
	}
	return t.Paint(body, t.darkGray().Italic())
}

// Size is a byte count as the live rows show it: 812 KiB below a mebibyte, 3.4 MiB above.
func Size(bytes int64) string {
	b := max(0, bytes)
	if b < 1024*1024 {
		return strconv.FormatInt(b/1024, 10) + " KiB"
	}
	return fmt.Sprintf("%.1f MiB", float64(b)/(1024*1024))
}

// GiB is a byte count in gibibytes with one decimal: 31.2 GiB (memory figures).
func GiB(bytes int64) string {
	return fmt.Sprintf("%.1f GiB", float64(max(0, bytes))/(1024*1024*1024))
}

// labelSep joins a subject to its text: "app :: running 3 tests".
const labelSep = " :: "

// joinLabel is subject + " :: " + text, or text alone when subject is blank.
func joinLabel(subject, text string) string {
	if strings.TrimSpace(subject) == "" {
		return text
	}
	return subject + labelSep + text
}

// stripLabel drops a leading "subject :: " (the first one when subject is empty).
func stripLabel(subject, label string) string {
	s := strings.TrimSpace(label)
	if s == "" {
		return ""
	}
	if subject == "" {
		if i := strings.Index(s, labelSep); i > 0 {
			return strings.TrimSpace(s[i+len(labelSep):])
		}
		return s
	}
	if p := strings.TrimSpace(subject) + labelSep; strings.HasPrefix(s, p) {
		return strings.TrimSpace(s[len(p):])
	}
	return s
}

// titleCase capitalises each whitespace-separated word and lowers the rest: "parse build" is
// "Parse Build".
func titleCase(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// capitalize upper-cases the first rune: "compile" is "Compile".
func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// plural is n and noun, with an s unless n is 1: "1 member", "3 members".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
