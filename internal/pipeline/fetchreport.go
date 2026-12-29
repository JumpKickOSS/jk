package pipeline

import (
	"context"
	"sync"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// fetchReport is how one fetch jkd makes on a caller's behalf (a pack's files on first use, a
// runtime for a pack's host, a toolchain) is reported, to whichever of three sinks ctx carries:
// a job's live Downloads row, a job's notes (the start and the install, for the agent channels),
// and a request's progress notifications (daemon/progress, which jk draws as a progress row).
// Only a caller that actually downloads starts it; one that finds the thing installed says
// nothing.
type fetchReport struct {
	id, title string
	note      func(string)
	row       func(toolchain.Progress)
	progress  func(protocol.ProgressParams)

	mu          sync.Mutex
	started     bool
	settled     bool
	last        time.Time
	done, total int64
}

// progressEvery is how often a request's progress is sent while bytes arrive (the last byte is
// always sent).
const progressEvery = 100 * time.Millisecond

func newFetchReport(ctx context.Context, id, title string) *fetchReport {
	return &fetchReport{id: id, title: title, note: pack.NotesOf(ctx),
		row: downloadProgress(pack.EventsOf(ctx), title), progress: pack.ProgressOf(ctx)}
}

// start says the download begins: from (a URL) and its size, the note a job's agents read, and
// done when it resumes.
func (r *fetchReport) start(from string, done, total int64, note string) {
	r.mu.Lock()
	r.started, r.done, r.total = true, done, total
	r.mu.Unlock()
	if note != "" {
		r.note(note)
	}
	r.row(toolchain.Progress{Phase: protocol.PhaseDownload, Done: done, Total: total})
	r.send(protocol.ProgressParams{Phase: protocol.PhaseDownload, Done: done, Total: total, Detail: secrets.WithoutLogins(from)})
}

// begun says whether the download started (this caller fetched).
func (r *fetchReport) begun() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started
}

// bytes is the download's progress.
func (r *fetchReport) bytes(done, total int64) {
	r.mu.Lock()
	if !r.started || r.settled {
		r.mu.Unlock()
		return
	}
	r.done, r.total = done, total
	now := time.Now()
	send := now.Sub(r.last) >= progressEvery || (total > 0 && done >= total)
	if send {
		r.last = now
	}
	r.mu.Unlock()
	r.row(toolchain.Progress{Phase: protocol.PhaseDownload, Done: done, Total: total})
	if send {
		r.send(protocol.ProgressParams{Phase: protocol.PhaseDownload, Done: done, Total: total})
	}
}

// phase is a step after the download (verify, unpack): the job's row settles.
func (r *fetchReport) phase(ph string) {
	r.mu.Lock()
	if !r.started || r.settled {
		r.mu.Unlock()
		return
	}
	done, total := r.done, r.total
	r.mu.Unlock()
	r.row(toolchain.Progress{Phase: ph})
	r.send(protocol.ProgressParams{Phase: ph, Done: done, Total: total})
}

// toolchain is r fed by a toolchain install's progress.
func (r *fetchReport) toolchain(p toolchain.Progress) {
	switch p.Phase {
	case protocol.PhaseDownload:
		r.bytes(p.Done, p.Total)
	case protocol.PhaseVerify, protocol.PhaseUnpack:
		r.phase(p.Phase)
	}
}

// finish settles a started report: installed in dir (the note a job's agents read), or failed.
func (r *fetchReport) finish(dir, note string, err error) {
	r.mu.Lock()
	if !r.started || r.settled {
		r.mu.Unlock()
		return
	}
	r.settled = true
	done, total := r.done, r.total
	r.mu.Unlock()
	r.row(toolchain.Progress{Phase: protocol.PhaseDone})
	if err != nil {
		r.send(protocol.ProgressParams{Phase: protocol.PhaseFailed, Done: done, Total: total, Detail: err.Error()})
		return
	}
	if note != "" {
		r.note(note)
	}
	r.send(protocol.ProgressParams{Phase: protocol.PhaseDone, Done: max(done, total), Total: total, Detail: dir})
}

func (r *fetchReport) send(p protocol.ProgressParams) {
	if r.progress == nil {
		return
	}
	p.ID, p.Title = r.id, r.title
	r.progress(p)
}
