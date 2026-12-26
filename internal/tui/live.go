package tui

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// The live region's limits (the earlier client's JkManager).
const (
	maxRows        = 8
	maxCompletions = 5
	frameInterval  = 80 * time.Millisecond
	// peekLines is the process-output window Ctrl-O reveals.
	peekLines = 200
)

// HoldLine stands in for the work rows while the build is on hold for memory.
const HoldLine = "JumpKick is waiting for system memory to become available…"

// liveRenderer paints the run as a live region on a terminal: the wedge header with the bar,
// ETA and clock; the running and failed work rows, newest first; the last finished members.
// Member blocks (diagnostics, failed tests) and the notes a person sees (AGENTS.md, "Output: three
// audiences") print above the settle line. Process output goes to a window Ctrl-O shows above the
// region.
type liveRenderer struct {
	mu     sync.Mutex
	o      Options
	run    *Run
	t      Theme
	region *term.Region
	blocks *blocks
	frame  int
	done   bool
	stop   func()

	deferred []string
	held     heldNotes

	ring       []string
	uncommit   int // ring lines not yet in scrollback
	peekOpen   bool
	shownAbove int
	keysDone   chan struct{}
	title      windowTitle
	suspended  bool
}

type consoleRaw struct{ c *Console }

func (w consoleRaw) Write(p []byte) (int, error) { w.c.Raw(string(p)); return len(p), nil }

func newLive(o Options) *liveRenderer {
	l := &liveRenderer{o: o, run: NewRun(o.Title, o.Now), t: o.Console.OutTheme(), blocks: newBlocks()}
	o.Console.Begin()
	l.region = term.NewRegion(consoleRaw{o.Console}, term.ParkBelow, true).WithSize(o.Size)
	o.Console.Raw(term.HideCursor)
	if o.WindowTitle != "" {
		l.title.set(o.WindowTitle, o.Now(), o.Console.Raw)
	}
	l.peekOpen = o.PeekOpen
	l.paint()
	if !o.NoTicker {
		l.stop = startTicker(frameInterval, l.Tick)
	}
	return l
}

// ListenKeys reads keys from s for the life of the region: Ctrl-O toggles the process-output
// window. The terminal stays in plan-keys mode (Ctrl-C still raises SIGINT).
func (l *liveRenderer) ListenKeys(s term.Session) {
	if s == nil || !s.Live() {
		return
	}
	l.keysDone = make(chan struct{})
	guard := s.Enter(term.ModePlanKeys)
	go func() {
		defer guard.Close()
		for {
			select {
			case <-l.keysDone:
				return
			default:
			}
			k, ok := s.ReadKey(100 * time.Millisecond)
			if !ok {
				if !s.Live() {
					return
				}
				continue
			}
			if k == term.CtrlO {
				l.TogglePeek()
			}
		}
	}()
}

// Tick implements Ticker: one animator frame.
func (l *liveRenderer) Tick() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done || l.suspended {
		return
	}
	l.frame++
	l.title.tick(l.o.Now())
	l.paint()
}

// Suspend implements Suspender: the region is lifted and the cursor shown, so the shell gets a
// clean screen while jk is stopped. Events still fold into the run.
func (l *liveRenderer) Suspend() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done || l.suspended {
		return
	}
	l.suspended = true
	_ = l.region.Lift(0)
	l.o.Console.Raw(term.ShowCursor)
}

// Resume implements Suspender: the region paints again from scratch.
func (l *liveRenderer) Resume() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done || !l.suspended {
		return
	}
	l.suspended = false
	l.region.Invalidate()
	l.o.Console.Raw(term.HideCursor)
	l.paint()
}

// Event implements Renderer.
func (l *liveRenderer) Event(e protocol.JobEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return
	}
	l.run.Apply(e)
	switch ev := e.(type) {
	case *protocol.DiagnosticEvent:
		if !humanSees(ev.Diagnostic.Severity, l.o.Verbose) {
			break
		}
		if ev.Member == "" {
			l.deferred = append(l.deferred, RenderDiagnostic(l.t, "", ev.Step, ev.Diagnostic)...)
		} else {
			l.blocks.diagnostic(l.t, l.run.memberName(ev.Member), ev.Member, ev.Step, ev.Diagnostic)
		}
	case *protocol.TestCase:
		l.blocks.testCase(ev.Member, ev.Result)
	case *protocol.Output:
		l.processLine(ev.Line)
	case *protocol.Note:
		l.deferred = append(l.deferred, l.held.note(ev, l.o.Verbose)...)
	case *protocol.MemberFinished:
		m := l.run.members[ev.Member]
		l.deferred = append(l.deferred, l.blocks.take(l.t, l.run.memberName(ev.Member), ev.Member)...)
		if !l.run.standalone() {
			l.run.completedCount++
			l.run.completions = append(l.run.completions, l.run.completionLine(l.t, m, l.run.completedCount))
		}
		if m.status == "failed" && l.run.toolEvidence(ev.Member) != nil && !l.peekOpen {
			// A failed tool's output is its evidence: open the window (test failures have their own).
			l.openPeek()
		}
	}
	if !l.suspended {
		l.paint()
	}
}

func (l *liveRenderer) processLine(line string) {
	if len(l.ring) == peekLines {
		l.ring = l.ring[1:]
	}
	l.ring = append(l.ring, line)
	l.uncommit = min(l.uncommit+1, len(l.ring))
	if !l.peekOpen || l.suspended {
		return
	}
	l.region.Lift(0)
	l.emitAbove([]string{line})
	l.uncommit = 0
}

func (l *liveRenderer) emitAbove(lines []string) {
	cols := l.o.Size().Cols
	var b strings.Builder
	for _, s := range lines {
		b.WriteString("\r" + term.Truncate(s, term.RowColumnBudget(cols), GlyphEllipsis) + term.EraseLineToEnd + "\n")
	}
	l.o.Console.Raw(b.String())
	l.shownAbove += len(lines)
}

// TogglePeek opens or closes the process-output window.
func (l *liveRenderer) TogglePeek() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done || l.suspended {
		return
	}
	if l.peekOpen {
		l.peekOpen = false
		l.region.Lift(0)
		l.region.Invalidate()
		l.paint()
		return
	}
	l.openPeek()
	l.paint()
}

func (l *liveRenderer) openPeek() {
	l.peekOpen = true
	l.region.Lift(0)
	budget := max(1, l.o.Size().Rows/2)
	n := min(l.uncommit, budget)
	if n > 0 {
		l.emitAbove(l.ring[len(l.ring)-n:])
	}
	l.uncommit = 0
	l.region.Invalidate()
}

// paint repaints the region and tells the terminal the bar's percent.
func (l *liveRenderer) paint() {
	win := l.o.Size()
	lines := l.frameLines(win)
	_ = l.region.Paint(lines, 0)
	pct := -1
	if l.run.haveTotal {
		pct = Percent(l.run.done, l.run.total)
	}
	if seq := l.o.Status.Working(pct); seq != "" {
		_ = l.region.Status(seq)
	}
}

// ruleLine is the full-width braille rule over the region while the output window is open.
func (l *liveRenderer) ruleLine(cols int) string {
	caption := " " + GlyphUp + " output " + GlyphUp + " "
	width := term.RowColumnBudget(cols)
	side := max(0, (width-term.Columns(caption))/2)
	rest := max(0, width-side-term.Columns(caption))
	return l.t.Paint(strings.Repeat("⠒", side)+caption+strings.Repeat("⠒", rest), l.t.darkGray())
}

// frameLines is the region: the separator (rule or blank) when output was shown, the header, then
// the hold line or the work tree and the completed tail.
func (l *liveRenderer) frameLines(win term.Window) []string {
	var live []string
	if l.peekOpen {
		live = append(live, l.ruleLine(win.Cols))
	} else if l.shownAbove > 0 {
		live = append(live, "")
	}
	chrome := l.chrome(win)
	maxRegion := max(1, win.Rows-1)
	if len(live)+len(chrome) > maxRegion {
		keep := append([]string(nil), live...)
		keep = append(keep, chrome[0])
		room := maxRegion - len(keep)
		if room > 0 && len(chrome) > 1 {
			keep = append(keep, chrome[max(1, len(chrome)-room):]...)
		}
		return keep
	}
	return append(live, chrome...)
}

func (l *liveRenderer) chrome(win term.Window) []string {
	t := l.t
	r := l.run
	out := []string{l.header(win.Cols)}
	if r.held() >= 0 {
		return append(out, "  "+t.Paint(HoldLine, t.midGray()))
	}
	rowsAfter := max(1, win.Rows-2)
	slots := 0
	if r.completedCount > 0 && rowsAfter > 1 {
		slots = min(maxCompletions+1, max(1, rowsAfter/2))
	}
	budget := max(1, rowsAfter-slots)
	type entry struct{ label, brief string }
	var entries []entry
	var active, failed []*row
	for _, w := range r.rows {
		switch w.state {
		case rowActive:
			active = append(active, w)
		case rowFailed:
			failed = append(failed, w)
		}
	}
	if len(active)+len(failed) > 0 {
		for i := len(active) - 1; i >= 0; i-- {
			w := active[i]
			wait := waitingDetail(w.waiting)
			detail := wait
			if detail == "" {
				detail = stripLabel(r.memberName(w.member), w.message)
			}
			entries = append(entries, entry{l.workRow(r.memberName(w.member), capitalize(w.phaseKey()), false, wait != "", detail), ""})
		}
		sortBySeqDesc(failed)
		for _, w := range failed {
			entries = append(entries, entry{l.workRow(r.memberName(w.member), capitalize(w.phaseKey()), true, false, ""), w.brief})
		}
	} else {
		for i := len(r.phases) - 1; i >= 0; i-- {
			n := r.phases[i]
			if n.status != "started" && n.status != "failed" {
				continue
			}
			failed := n.status == "failed"
			detail := ""
			if !failed {
				detail = n.label
			}
			entries = append(entries, entry{l.workRow("", capitalize(n.name), failed, false, detail), ""})
		}
	}
	type node struct {
		label, brief string
		children     []string
	}
	var tree []node
	shown := 0
	// The run's downloads lead the tree while bytes move, whichever step asked for them; one row
	// stays for the work they serve, so a burst of transfers never hides what the run is doing.
	if d := r.downloads; d != nil && downloading(d) {
		reserve := 0
		if len(entries) > 0 {
			reserve = 1
		}
		if room := min(budget, maxRows) - reserve; room > 0 {
			n := node{label: l.workRow("", "Download", false, false, downloadDetail(d)), children: l.downloadRows(d, room-1)}
			tree = append(tree, n)
			shown += 1 + len(n.children)
			budget -= 1 + len(n.children)
		}
	}
	for _, e := range entries {
		if budget <= 0 || shown >= maxRows {
			break
		}
		n := node{label: e.label}
		budget--
		shown++
		if e.brief != "" && budget > 0 {
			n.brief = e.brief
			budget--
		}
		tree = append(tree, n)
	}
	for i, n := range tree {
		last := i == len(tree)-1
		conn, rail := "├─", t.Paint("│", t.darkGray())+"  "
		if last {
			conn, rail = "╰─", "   "
		}
		out = append(out, " "+t.Paint(conn, t.darkGray())+" "+n.label)
		for j, c := range n.children {
			cc := "├─"
			if j == len(n.children)-1 {
				cc = "╰─"
			}
			out = append(out, " "+rail+t.Paint(cc, t.darkGray())+" "+c)
		}
		if n.brief != "" {
			out = append(out, " "+rail+t.Paint(n.brief, t.errorStyle()))
		}
	}
	if r.completedCount > 0 {
		room := max(0, rowsAfter-(len(out)-1))
		if room > 0 {
			overflow := r.completedCount > min(maxCompletions, room)
			limit := min(maxCompletions, room)
			if overflow {
				limit = min(maxCompletions, room-1)
			}
			limit = max(0, limit)
			have := len(r.completions)
			n := min(have, limit)
			for i := range n {
				out = append(out, "    "+r.completions[have-1-i])
			}
			if more := r.completedCount - n; more > 0 {
				out = append(out, t.Paint("      … plus "+itoa(more)+" more …", t.darkGray().Italic()))
			}
		}
	}
	return out
}

func sortBySeqDesc(rows []*row) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].seq > rows[j-1].seq; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func downloading(d *protocol.Downloads) bool {
	return d.Files > 0 && d.Settled < d.Files
}

// downloadDetail is "120/183 · 143.8 MiB".
func downloadDetail(d *protocol.Downloads) string {
	return itoa(d.Settled) + "/" + itoa(d.Files) + " · " + Size(d.Bytes)
}

// fetchBarWidth is a transfer's gauge: ten cells, then " NNN%".
const fetchBarWidth = 10

// downloadRows are the transfers in flight under the Download row, at most room of them: each
// "◎ ▰▰▰▱▱▱▱▱▱▱  30% name" (or the size so far, right-aligned, when the total is unknown), and
// "… N more in flight" in the last slot when they do not all fit.
func (l *liveRenderer) downloadRows(d *protocol.Downloads, room int) []string {
	if room <= 0 {
		return nil
	}
	t := l.t
	fit := len(d.Rows)
	more := max(0, d.Files-d.Settled-fit)
	if more > 0 && fit+1 > room || fit > room {
		keep := max(0, room-1)
		more += fit - keep
		fit = keep
	}
	var out []string
	for _, r := range d.Rows[:fit] {
		var b strings.Builder
		b.WriteString(t.Paint(fillGlyph(l.frame), t.blue()) + " ")
		if r.TotalBytes > 0 {
			pct := int(min(100, max(0, r.Bytes)*100/r.TotalBytes))
			fill := min(fetchBarWidth, (fetchBarWidth*pct+50)/100)
			b.WriteString(t.Paint(strings.Repeat("▰", fill), t.blue()) + t.Paint(strings.Repeat("▱", fetchBarWidth-fill), t.darkGray()))
			b.WriteString(t.Paint(fmt.Sprintf(" %3d%%", pct), t.midGray()))
		} else {
			size := Size(r.Bytes)
			b.WriteString(strings.Repeat(" ", max(0, fetchBarWidth+5-len(size))) + t.Paint(size, t.midGray()))
		}
		b.WriteString(" " + colorDetail(t, r.Name))
		out = append(out, b.String())
	}
	if more > 0 {
		out = append(out, t.Paint(GlyphEllipsis+" "+itoa(more)+" more in flight", t.darkGray().Italic()))
	}
	return out
}

// workRow is "● member › Phase › detail": a blue filling circle while running, a red cross when
// failed, a dim circle while waiting.
func (l *liveRenderer) workRow(member, phase string, failed, waiting bool, detail string) string {
	t := l.t
	var icon string
	var phaseStyle term.Style
	switch {
	case failed:
		icon, phaseStyle = t.Paint(GlyphCross, t.errorStyle()), t.errorStyle()
	case waiting:
		icon, phaseStyle = t.Paint(GlyphWaiting, t.darkGray()), t.darkGray()
	default:
		icon, phaseStyle = t.Paint(fillGlyph(l.frame), t.blue()), t.blue().Bold()
	}
	if phase == "" {
		phase = "?"
	}
	sep := t.Paint("›", t.darkGray())
	var b strings.Builder
	b.WriteString(icon + " ")
	if member != "" {
		b.WriteString(t.Paint(member, t.settled()) + " " + sep + " ")
	}
	b.WriteString(t.Paint(phase, phaseStyle))
	if strings.TrimSpace(detail) != "" {
		shown := t.Paint(detail, t.darkGray())
		if !waiting {
			shown = colorDetail(t, detail)
		}
		b.WriteString(" " + sep + " " + shown)
	}
	return b.String()
}

// colorDetail paints a step's label: prose mid-gray, numbers yellow (a size unit after one stays
// gray), paths and file names in the path colour.
func colorDetail(t Theme, s string) string {
	var b strings.Builder
	for _, tok := range strings.SplitAfter(s, " ") {
		word := strings.TrimRight(tok, " ")
		space := tok[len(word):]
		switch {
		case word == "":
		case isNumber(word):
			b.WriteString(t.Paint(word, t.warning()))
		case looksLikePath(word):
			b.WriteString(t.Paint(word, t.path()))
		default:
			b.WriteString(t.Paint(word, t.midGray()))
		}
		if space != "" {
			b.WriteString(t.Paint(space, t.midGray()))
		}
	}
	return b.String()
}

func isNumber(s string) bool {
	seenDigit := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			seenDigit = true
		case r == '.' || r == ',':
		default:
			return false
		}
	}
	return seenDigit
}

func looksLikePath(s string) bool {
	if strings.ContainsAny(s, "/\\") || strings.HasPrefix(s, "~") {
		return true
	}
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 || dot == len(s)-1 {
		return false
	}
	switch strings.ToLower(s[dot+1:]) {
	case "jar", "zip", "tar", "gz", "tgz", "toml", "xml", "json", "so", "dylib", "dll", "exe", "go", "mod", "sum":
		return true
	}
	return false
}

// header is the plan header: the breathing orb and title on the chip, then the bar and the clock
// (or, before there is a bar, the phase and the clock).
func (l *liveRenderer) header(cols int) string {
	t := l.t
	r := l.run
	held := r.held()
	elapsedSec := int64(r.elapsed() / time.Second)
	var clock string
	if held >= 0 {
		clock = t.Paint("·", t.darkGray()) + " " + t.Paint("On hold "+Clock(int64(held/time.Second)), t.midGray()) +
			" " + t.Paint("·", t.darkGray()) + " " + t.Paint(Clock(elapsedSec), t.darkGray())
	} else {
		clock = l.clockFace(elapsedSec)
	}
	icon := IconSpinner
	if held >= 0 {
		icon = IconHold
	}
	w := Wedge{Icon: icon, Title: r.Title, Variant: Work}
	if !r.haveTotal {
		label := r.phaseLabel
		if r.queued != nil {
			label = "Queued for memory"
			if r.queued.Ahead > 0 {
				label += " (" + itoa(r.queued.Ahead) + " ahead)"
			}
		}
		w.Message = clock
		if label != "" {
			w.Message = t.Paint(label, t.brightWhite()) + " " + clock
		}
		return w.LiveLine(t, l.frame, cols)
	}
	w.Progress = &WedgeProgress{Num: r.done, Den: max(1, r.total), Suffix: clock, Header: true, Held: held >= 0}
	return w.LiveLine(t, l.frame, cols)
}

func (l *liveRenderer) clockFace(elapsedSec int64) string {
	t := l.t
	r := l.run
	elapsed := Clock(elapsedSec)
	dot := t.Paint("·", t.darkGray())
	if !r.haveETA {
		return dot + " " + t.Paint(elapsed, t.midGray())
	}
	rem := r.remaining()
	var face string
	switch {
	case rem >= 1000:
		face = t.Paint(r.etaText(rem/1000*1000, "–"), t.midGray())
	case r.overrun() >= 1000:
		face = t.Paint("+"+ClockMillis(r.overrun()), t.midGray())
	default:
		face = t.Paint("0s", t.midGray())
	}
	return dot + " " + t.Paint("ETA ", t.darkGray().Italic()) + face + " " + dot + " " + t.Paint(elapsed, t.darkGray())
}

// overrun is how far the run has gone past its estimate, in ms.
func (r *Run) overrun() int64 {
	if !r.haveETA {
		return 0
	}
	since := r.now().Sub(r.remainingAt).Milliseconds()
	return max(0, since-r.remainingMs)
}

func itoa(n int) string { return strconv.Itoa(n) }

// Finish implements Renderer.
func (l *liveRenderer) Finish(outcome *protocol.JobOutcome, err error) int {
	if l.stop != nil {
		l.stop()
	}
	if l.keysDone != nil {
		close(l.keysDone)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return ExitSoftware
	}
	l.done = true
	if outcome != nil && l.run.outcome == nil {
		o := *outcome
		l.run.outcome = &o
	}
	for _, id := range l.run.order {
		if m := l.run.members[id]; m != nil && !m.finished {
			l.deferred = append(l.blocks.take(l.t, l.run.memberName(id), id), l.deferred...)
		}
	}
	if !l.suspended {
		_ = l.region.Lift(0)
	}
	l.title.clear()
	l.o.Console.Raw(l.o.Status.Working(-1) + term.ShowCursor)
	byUser := l.o.Interrupted != nil && l.o.Interrupted()
	s := l.run.settle(l.t, l.o.Verb, err, byUser)
	var lines []string
	for _, d := range l.deferred {
		if d != "" {
			lines = append(lines, d)
		}
	}
	lines = append(lines, l.held.settle(l.run.outcome)...)
	// No slowest-tests block: a person watching sees the result, not a ranking that pushes it off
	// the screen. The append renderer (plain output, and any terminal under -v) prints it.
	if len(lines) > 0 || l.shownAbove > 0 {
		lines = append(lines, "")
	}
	l.o.Console.Out(append(lines, s.wedge.Line(l.t, 0))...)
	if h := rerunHint(l.run.outcome); h != "" {
		l.o.Console.Hint(h)
	}
	l.o.Notify.finished(l.run, l.run.outcome)
	return s.code
}
