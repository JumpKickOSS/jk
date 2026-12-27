package main

import (
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// progressSink is where the running command shows a fetch's progress: its console in the mode its
// output decision and -q give (tui.ProgressView), and on -O jsonl a download record per fetch
// that ends, for the agent reading the stream.
type progressSink struct {
	view    *tui.ProgressView
	machine *output.Printer
	fetches map[string]*fetchSeen
}

// fetchSeen is what a fetch said before it ended: its first download step's source and when it
// began.
type fetchSeen struct {
	from  string
	start time.Time
}

// progressFor makes the command's sink for decision d and console con: c.console calls it, so
// every verb's progress follows its own flags.
func (c *client) progressFor(d output.Decision, con *tui.Console) {
	quiet, verbose := false, false
	if c.inv != nil {
		quiet, verbose = c.boolSetting(c.inv, "quiet"), c.boolSetting(c.inv, "verbose")
	}
	s := &progressSink{fetches: map[string]*fetchSeen{}}
	mode := tui.ProgressModeFor(d, quiet)
	var status *tui.TerminalStatus
	if mode == tui.ProgressLive {
		status = c.status
		if status == nil && !d.NoOsc {
			// No probe here: the fetch starts in the middle of a request, with the terminal's
			// input not ours to read; OSC 9;4 is what every other terminal understands.
			status = tui.NewTerminalStatus(tui.StatusOSC94)
		}
	}
	if c.payload && !d.Machine && !d.Out.Terminal {
		con = tui.NewConsole(c.stderr, c.stderr, tui.ThemeFor(d.Err, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
	}
	s.view = tui.NewProgressView(con, mode, verbose, status, c.clock(), c.termSize())
	if d.Machine {
		s.machine = output.NewPrinter(c.stdout)
	}
	c.progressMu.Lock()
	old := c.progress
	c.progress = s
	c.progressMu.Unlock()
	if old != nil {
		old.view.Close()
	}
}

// showProgress shows one daemon/progress notification, or a client-side fetch's step, on the
// running command's sink; before any command made one, as plain milestones on stderr.
func (c *client) showProgress(p protocol.ProgressParams) {
	c.progressMu.Lock()
	s := c.progress
	if s == nil {
		con := tui.NewConsole(c.stderr, c.stderr, tui.Plain, tui.Plain)
		s = &progressSink{view: tui.NewProgressView(con, tui.ProgressPlain, false, nil, c.clock(), nil), fetches: map[string]*fetchSeen{}}
		c.progress = s
	}
	c.progressMu.Unlock()
	s.view.Update(p)
	if s.machine == nil {
		return
	}
	switch p.Phase {
	case protocol.PhaseDone, protocol.PhaseFailed:
		seen := s.fetches[p.ID]
		delete(s.fetches, p.ID)
		f := []output.Field{output.F("id", p.ID), output.F("title", p.Title), output.F("phase", p.Phase), output.F("bytes", max(p.Done, p.Total))}
		if seen != nil {
			f = append(f, output.F("from", seen.from), output.F("tookMs", c.clock()().Sub(seen.start).Milliseconds()))
		}
		if p.Phase == protocol.PhaseDone {
			f = append(f, output.F("dir", p.Detail))
		} else {
			f = append(f, output.F("error", p.Detail))
		}
		_ = s.machine.Emit("download", f...)
	default:
		if _, ok := s.fetches[p.ID]; !ok {
			s.fetches[p.ID] = &fetchSeen{from: p.Detail, start: c.clock()()}
		}
	}
}

// liftProgress lifts the fetch the running command shows, saying nothing of it: a done that
// follows is then the end of a fetch the view no longer shows, and settles no line.
func (c *client) liftProgress() {
	c.progressMu.Lock()
	s := c.progress
	c.progressMu.Unlock()
	if s != nil {
		s.view.Close()
	}
}

// closeProgress lifts a fetch still shown when the command ends.
func (c *client) closeProgress() {
	c.progressMu.Lock()
	s := c.progress
	c.progress = nil
	c.progressMu.Unlock()
	if s != nil {
		s.view.Close()
	}
}

// releaseProgress turns a client-side install's steps (jk pack install, jk self update) into
// progress for the command's sink: one fetch named id and title, ended by the returned func with
// where it was installed, or the error. settle says whether a person sees the Download line it
// ends with; false when the verb's own line says what was installed (the -O jsonl download
// record is emitted either way).
func (c *client) releaseProgress(id, title string, settle bool) (func(release.Step), func(dir string, err error)) {
	var done, total int64
	begun := false
	step := func(s release.Step) {
		if s.Phase == protocol.PhaseDownload {
			begun = true
		}
		if !begun {
			return // an install from a file: nothing fetched, nothing to show
		}
		done, total = s.Done, max(total, s.Total)
		c.showProgress(protocol.ProgressParams{ID: id, Title: title, Phase: s.Phase, Done: s.Done, Total: s.Total, Detail: s.From})
	}
	end := func(dir string, err error) {
		if !begun {
			return
		}
		if err != nil {
			c.showProgress(protocol.ProgressParams{ID: id, Title: title, Phase: protocol.PhaseFailed, Done: done, Total: total, Detail: err.Error()})
			return
		}
		if !settle {
			c.liftProgress()
		}
		c.showProgress(protocol.ProgressParams{ID: id, Title: title, Phase: protocol.PhaseDone, Done: max(done, total), Total: total, Detail: dir})
	}
	return step, end
}
