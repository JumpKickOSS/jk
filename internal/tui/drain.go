package tui

import (
	"strconv"
	"sync"
	"time"

	"jumpkick.build/jk/internal/term"
)

// DrainView is the two-line live region `jk daemon stop` shows while the daemon finishes its
// running jobs (the earlier client's DrainView):
//
//	● Daemon  Draining 2 jobs… +14s
//	Wait for jobs to finish, or press Ctrl-X to stop the daemon now
//
// The caller polls the daemon, feeds SetJobs, reads Ctrl-X itself, and settles with Settle (the
// stopped line) or Abandon (Ctrl-C: the daemon keeps draining). Safe for concurrent use.
type DrainView struct {
	mu     sync.Mutex
	con    *Console
	t      Theme
	region *term.Region
	now    func() time.Time
	start  time.Time
	jobs   int
	frame  int
	done   bool
}

// NewDrainView starts the region on con's stdout (a live terminal) with jobs running.
func NewDrainView(con *Console, jobs int, now func() time.Time, size func() term.Window) *DrainView {
	if now == nil {
		now = time.Now
	}
	if size == nil {
		size = term.CurrentSize
	}
	v := &DrainView{con: con, t: con.OutTheme(), now: now, start: now(), jobs: jobs}
	con.Begin()
	// Two rows: the cursor rests under them (term.ParkInRow holds one row only).
	v.region = term.NewRegion(consoleRaw{con}, term.ParkBelow, true).WithSize(size)
	con.Raw(term.HideCursor)
	v.paint()
	return v
}

// SetJobs updates the count of running jobs.
func (v *DrainView) SetJobs(n int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.jobs = max(0, n)
}

// Tick repaints one animator frame.
func (v *DrainView) Tick() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done {
		return
	}
	v.frame++
	v.paint()
}

// Lines is what the region shows now.
func (v *DrainView) Lines() []string {
	t := v.t
	jobs := "Draining " + plural(v.jobs, "job") + GlyphEllipsis + " " +
		t.Paint("+"+ClockMillis(v.now().Sub(v.start).Milliseconds()), t.midGray())
	head := Wedge{Icon: IconPulse, Title: "Daemon", Message: jobs, Variant: Work}.Line(t, v.frame)
	hint := t.Paint("Wait for jobs to finish, or press ", t.darkGray()) + t.Paint("Ctrl-X", term.Plain.Bold()) +
		t.Paint(" to stop the daemon now", t.darkGray())
	return []string{head, hint}
}

func (v *DrainView) paint() { _ = v.region.Paint(v.Lines(), 0) }

// Settle erases the region and prints line (the stopped wedge).
func (v *DrainView) Settle(line string) { v.end(line) }

// Abandon erases the region and says the daemon drains on without the client.
func (v *DrainView) Abandon() { v.end("jk daemon: still draining in the background") }

func (v *DrainView) end(line string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.done {
		return
	}
	v.done = true
	_ = v.region.Lift(0)
	v.con.Raw(term.ShowCursor)
	v.con.Out(line)
}

// DrainingMessage is what a stop that left jobs running says when it does not watch them: how
// many, when the daemon exits at the latest, and how to stop it now.
func DrainingMessage(jobs int, deadline time.Time) string {
	s := "Daemon is stopping after " + strconv.Itoa(jobs) + " running job"
	if jobs != 1 {
		s += "s"
	}
	if !deadline.IsZero() {
		s += ", by " + deadline.Format("15:04:05")
	}
	return s + "; `jk daemon stop -n` stops it now"
}
