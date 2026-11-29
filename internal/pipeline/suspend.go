package pipeline

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"jumpkick.build/jk/internal/proc"
)

// procGroup is the processes a job's exec actions are running, for job/suspend and job/resume:
// suspending stops each one's process tree (SIGSTOP to its group on Unix; its threads suspended on
// Windows) as well as starting no new step; resuming continues them. A process that starts while
// the job is suspended (its step was already past the wait) is stopped at once. Actions running
// on a shared worker are not stopped: the worker serves other jobs; they finish, and nothing new
// starts until the job resumes.
type procGroup struct {
	mu     sync.Mutex
	pids   map[int]bool
	paused bool
	pause  func(pid int) error // proc.Pause, replaced in tests
	resume func(pid int) error
}

func newProcGroup() *procGroup {
	return &procGroup{pids: map[int]bool{}, pause: proc.Pause, resume: proc.Continue}
}

// add records a started process; the returned func forgets it once it ended.
func (g *procGroup) add(pid int) func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pids[pid] = true
	if g.paused {
		_ = g.pause(pid)
	}
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.pids, pid)
	}
}

// control is the job's suspend (true) and resume (false) hook.
func (g *procGroup) control(suspend bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.paused = suspend
	f := g.resume
	if suspend {
		f = g.pause
	}
	var errs []error
	pids := make([]int, 0, len(g.pids))
	for pid := range g.pids {
		pids = append(pids, pid)
	}
	slices.Sort(pids)
	for _, pid := range pids {
		if err := f(pid); err != nil {
			errs = append(errs, fmt.Errorf("process %d: %w", pid, err))
		}
	}
	if suspend && len(errs) > 0 && len(errs) == len(pids) {
		// Nothing could be stopped: refuse, and continue what may have stopped.
		for _, pid := range pids {
			_ = g.resume(pid)
		}
		g.paused = false
		return errors.Join(errs...)
	}
	return nil
}
