package tui

import (
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// ProgressMode is how a ProgressView shows a fetch to a person.
type ProgressMode uint8

// The progress modes.
const (
	// ProgressSilent shows nothing: -q, agent mode, -O jsonl (whose record the caller emits).
	ProgressSilent ProgressMode = iota
	// ProgressPlain prints terse jk: milestones: the start, a heartbeat when a download is slow,
	// the settle line.
	ProgressPlain
	// ProgressLive paints one row with a bar in a live region, reports the terminal's progress
	// (OSC 9;4 or 7501), and settles to one line.
	ProgressLive
)

// ProgressModeFor is the mode for an invocation's decision: silent for machine output, agent mode
// or -q; live on a live terminal unless --no-progress; plain otherwise.
func ProgressModeFor(d output.Decision, quiet bool) ProgressMode {
	switch {
	case d.Machine || d.Agent || quiet:
		return ProgressSilent
	case d.Out.Live && !d.NoProgress:
		return ProgressLive
	}
	return ProgressPlain
}

// PlainBudget is the columns a plain milestone may take.
const PlainBudget = 80

// ProgressHeartbeat is how long a plain download goes without a line before it says how far it is.
const ProgressHeartbeat = 30 * time.Second

// progressTitle is the chip every fetch's line carries.
const progressTitle = "Download"

// ProgressView shows one fetch at a time (a pack's files, a runtime, a release) from its
// protocol.ProgressParams, the sibling of DrainView for work outside a job:
//
//	● Download ██████████▍          26% 28.0/107.6 MiB demo pack 1.2.0
//	✓ Download  demo pack 1.2.0 107.6 MiB took 5.2s
//
// and on plain output
//
//	jk: * Download > demo pack 1.2.0: 107.6 MiB from jumpkick.build
//	jk: + Download > demo pack 1.2.0 107.6 MiB - took 5.2s
//
// A failed fetch lifts its row and says nothing: the verb's error says why. With verbose, the
// settle line is followed by where the thing was installed. Safe for concurrent use.
type ProgressView struct {
	mu      sync.Mutex
	con     *Console
	mode    ProgressMode
	verbose bool
	status  *TerminalStatus
	now     func() time.Time
	size    func() term.Window

	region      *term.Region
	id, title   string
	phase       string
	done, total int64
	start, said time.Time
	frame       int
	active      bool
}

// NewProgressView shows fetches on con in mode; status (nil: none) reports a live row's
// percentage to the terminal; now and size default to the clock and the terminal's size.
func NewProgressView(con *Console, mode ProgressMode, verbose bool, status *TerminalStatus, now func() time.Time, size func() term.Window) *ProgressView {
	if now == nil {
		now = time.Now
	}
	if size == nil {
		size = term.CurrentSize
	}
	return &ProgressView{con: con, mode: mode, verbose: verbose, status: status, now: now, size: size}
}

// Update shows p: a new ID starts a fetch (one still shown is lifted first), download steps move
// its bar, verify and unpack name the step, done settles it, failed lifts it.
func (v *ProgressView) Update(p protocol.ProgressParams) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.mode == ProgressSilent {
		return
	}
	if !v.active || p.ID != v.id {
		v.lift()
		if p.Phase == protocol.PhaseDone || p.Phase == protocol.PhaseFailed {
			return // the end of a fetch this view never saw begin
		}
		v.begin(p)
	}
	v.phase = p.Phase
	if p.Total > 0 {
		v.total = p.Total
	}
	if p.Done > 0 {
		v.done = p.Done
	}
	switch p.Phase {
	case protocol.PhaseDone:
		v.settle(p.Detail)
	case protocol.PhaseFailed:
		v.lift()
	default:
		v.frame++
		v.paint()
	}
}

// Close lifts a fetch still shown (the verb ended without its done) and gives the cursor back.
func (v *ProgressView) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lift()
}

func (v *ProgressView) begin(p protocol.ProgressParams) {
	v.id, v.title, v.active = p.ID, p.Title, true
	v.done, v.total = 0, 0
	v.start, v.said = v.now(), v.now()
	switch v.mode {
	case ProgressLive:
		v.con.Begin()
		v.region = term.NewRegion(consoleRaw{v.con}, term.ParkInRow, true).WithSize(v.size)
		v.con.Raw(term.HideCursor)
	case ProgressPlain:
		msg := p.Title
		if p.Total > 0 {
			msg += ": " + Size(p.Total)
		}
		if from := hostOf(p.Detail); from != "" {
			msg += " from " + from
		}
		v.milestone(msg)
	}
}

// milestone is a plain line: jk:, the chip, msg, within PlainBudget columns.
func (v *ProgressView) milestone(msg string) {
	line := Wedge{Icon: IconPulse, Title: progressTitle, Message: msg, Variant: Work}.Line(v.con.OutTheme(), 0)
	v.con.Out(clipPlain(line, PlainBudget))
}

// Lines is what a live row shows now (one line).
func (v *ProgressView) Lines() []string {
	t := v.con.OutTheme()
	w := Wedge{Icon: IconSpinner, Title: progressTitle, Variant: Work}
	switch v.phase {
	case protocol.PhaseVerify:
		w.Message = v.title + ": verifying" + GlyphEllipsis
	case protocol.PhaseUnpack:
		w.Message = v.title + ": unpacking" + GlyphEllipsis
	default:
		if v.total > 0 {
			w.Progress = &WedgeProgress{Num: v.done, Den: v.total, Width: 20,
				Suffix: t.Paint(sizeOf(v.done, v.total), t.midGray())}
		} else {
			w.Message = t.Paint(Size(v.done), t.midGray()) + " "
		}
		w.Message += v.title
	}
	return []string{w.LiveLine(t, v.frame, v.size().Cols)}
}

func (v *ProgressView) paint() {
	switch v.mode {
	case ProgressLive:
		_ = v.region.Paint(v.Lines(), 0)
		pct := -1
		if v.phase == protocol.PhaseDownload && v.total > 0 {
			pct = Percent(v.done, v.total)
		}
		if seq := v.status.Working(pct); seq != "" {
			_ = v.region.Status(seq)
		}
	case ProgressPlain:
		if v.phase == protocol.PhaseDownload && v.total > 0 && v.now().Sub(v.said) >= ProgressHeartbeat {
			v.said = v.now()
			v.milestone(v.title + ": " + strconv.Itoa(Percent(v.done, v.total)) + "% of " + Size(v.total))
		}
	}
}

func (v *ProgressView) settle(dir string) {
	took := v.now().Sub(v.start)
	v.lift()
	t := v.con.OutTheme()
	msg := v.title
	if v.total > 0 {
		msg += " " + Size(v.total)
	}
	w := OKWedge(progressTitle, msg+" "+t.Took(took, 0))
	line := clipPlain(w.Line(t, 0), PlainBudget)
	if v.mode == ProgressLive {
		line = w.LiveLine(t, 0, v.size().Cols)
	}
	lines := []string{line}
	if v.verbose && dir != "" {
		lines = append(lines, t.Dim("  installed in "+dir))
	}
	v.con.Out(lines...)
}

// lift erases a live row and forgets the fetch.
func (v *ProgressView) lift() {
	if !v.active {
		return
	}
	v.active = false
	if v.region != nil {
		_ = v.region.Lift(0)
		if seq := v.status.Encode(term.Idle()); seq != "" {
			v.con.Raw(seq)
		}
		v.con.Raw(term.ShowCursor)
		v.region = nil
	}
}

// clipPlain cuts a milestone line to n columns, ending it with "..." (plain) or "…" when it cuts.
func clipPlain(s string, n int) string {
	if term.Columns(s) <= n {
		return s
	}
	if strings.ContainsRune(s, 0x1b) {
		return term.Truncate(s, n, GlyphEllipsis)
	}
	r := []rune(s)
	return string(r[:n-3]) + "..."
}

// sizeOf is "28.0/107.6 MiB".
func sizeOf(done, total int64) string {
	d, t := Size(done), Size(total)
	if len(d) > 4 && len(t) > 4 && d[len(d)-4:] == t[len(t)-4:] {
		d = d[:len(d)-4]
	}
	return d + "/" + t
}

// hostOf is a URL's host (a release site, a mirror), or "" for anything else.
func hostOf(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Host
}
