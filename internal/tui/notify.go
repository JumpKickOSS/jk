package tui

import (
	"io"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// NotifyPolicy is when a finished build sends a desktop notification (the earlier client's
// BuildNotify policy).
type NotifyPolicy uint8

// The policies.
const (
	// NotifyAuto notifies when the run's estimate or its elapsed time reaches NotifyThreshold.
	NotifyAuto NotifyPolicy = iota
	NotifyAlways
	NotifyNever
)

// NotifyThreshold is the estimate or elapsed time from which NotifyAuto notifies.
const NotifyThreshold = time.Minute

// NotifyTitle is every build notification's title.
const NotifyTitle = "JumpKick Build"

// Notifier sends the notification when a run settles. The caller has already applied the
// suppressors (--no-progress, --no-osc, machine output) and picked Out: the stream that is a live
// terminal (stdout, else stderr when only stdout is redirected); nil sends nothing.
type Notifier struct {
	Policy NotifyPolicy
	Out    io.Writer
	// Subject names the project when the run never said (the job did not start).
	Subject string
}

// ShouldNotify applies the policy to a run's estimate and elapsed time.
func ShouldNotify(p NotifyPolicy, estimate, elapsed time.Duration) bool {
	switch p {
	case NotifyNever:
		return false
	case NotifyAlways:
		return true
	}
	return estimate >= NotifyThreshold || elapsed >= NotifyThreshold
}

// NotifyMessage is the body: "Build complete for shop (took 1m 30s)", "failed", "cancelled".
func NotifyMessage(word, subject string, elapsed time.Duration) string {
	if strings.TrimSpace(subject) == "" {
		subject = "project"
	}
	return "Build " + word + " for " + subject + " (took " + notifyTook(elapsed) + ")"
}

// notifyTook is whole components: 712ms, 18s, 1m 30s, 1h 2m 5s.
func notifyTook(d time.Duration) string {
	ms := max(0, d.Milliseconds())
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + "ms"
	}
	return OmitZero(ms)
}

// finished sends the notification for a run that settled with outcome (nil: the submit failed).
func (n *Notifier) finished(r *Run, outcome *protocol.JobOutcome) {
	if n == nil || n.Out == nil {
		return
	}
	elapsed := r.elapsed()
	if outcome != nil && outcome.DurationMs > 0 {
		elapsed = time.Duration(outcome.DurationMs) * time.Millisecond
	}
	if !ShouldNotify(n.Policy, time.Duration(r.estimateMs)*time.Millisecond, elapsed) {
		return
	}
	word := "failed"
	if outcome != nil {
		switch outcome.Status {
		case protocol.JobSucceeded, protocol.JobDetached:
			word = "complete"
		case protocol.JobCancelled:
			word = "cancelled"
		}
	}
	if seq := term.DesktopNotify(NotifyTitle, NotifyMessage(word, firstNonBlank(r.workspace(), n.Subject), elapsed)); seq != "" {
		_, _ = io.WriteString(n.Out, seq)
	}
}

// The window title's spinner: two half circles swapped every titleSwap, independent of the frame
// clock (the earlier client's WindowTitle).
const (
	titleGlyphA = "◐"
	titleGlyphB = "◑"
	titleSwap   = 500 * time.Millisecond
)

// windowTitle keeps the terminal's title (OSC 0) for the life of a live region: "◐ base". Callers
// hold the renderer's lock.
type windowTitle struct {
	base     string
	glyph    string
	swapped  time.Time
	active   bool
	emitting func(string)
}

// set starts the title and emits it now.
func (w *windowTitle) set(base string, now time.Time, emit func(string)) {
	w.base, w.emitting, w.active, w.glyph = base, emit, base != "", ""
	w.swapped = now
	w.tick(now)
}

// tick emits the title when the glyph is due to swap.
func (w *windowTitle) tick(now time.Time) {
	if !w.active {
		return
	}
	if w.glyph != "" && now.Sub(w.swapped) < titleSwap {
		return
	}
	if w.glyph == titleGlyphA {
		w.glyph = titleGlyphB
	} else {
		w.glyph = titleGlyphA
	}
	w.swapped = now
	w.emitting(term.WindowTitle(w.glyph + " " + w.base))
}

// clear resets a title that was set.
func (w *windowTitle) clear() {
	if !w.active {
		return
	}
	w.active = false
	w.emitting(term.WindowTitleClear)
}

// VerbTitle is the window title's base for a build-shaped verb: "JumpKick - Building shop...".
func VerbTitle(verb, subject string) string {
	gerund := map[string]string{"build": "Building", "test": "Testing", "run": "Running", "selftest": "Testing"}[verb]
	if gerund == "" {
		gerund = capitalize(verb)
	}
	if subject == "" {
		return "JumpKick - " + gerund + "..."
	}
	return "JumpKick - " + gerund + " " + subject + "..."
}

func firstNonBlank(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
