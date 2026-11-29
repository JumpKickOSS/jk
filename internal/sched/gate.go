package sched

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// ErrDraining refuses a job while the daemon drains.
var ErrDraining = errors.New("the daemon is stopping and takes no new jobs")

// ErrDuplicateJob refuses a job whose id is already in flight.
var ErrDuplicateJob = errors.New("a job with this id is already running")

// Gate admits jobs and implements a graceful stop: Drain refuses new jobs and waits for the ones in
// flight; Force cancels them now.
type Gate struct {
	mu       sync.Mutex
	draining bool
	jobs     map[string]context.CancelCauseFunc
	idle     chan struct{} // closed and replaced whenever the last job leaves
}

// NewGate returns an open gate.
func NewGate() *Gate {
	return &Gate{jobs: map[string]context.CancelCauseFunc{}, idle: make(chan struct{})}
}

// ErrForced is the cancel cause of a job a forced stop ended.
var ErrForced = errors.New("the daemon was stopped")

// Enter admits job id. Its context ends when parent does or a forced stop ends it; call leave when
// the job is done.
func (g *Gate) Enter(parent context.Context, id string) (context.Context, func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining {
		return nil, nil, ErrDraining
	}
	if _, dup := g.jobs[id]; dup {
		return nil, nil, ErrDuplicateJob
	}
	ctx, cancel := context.WithCancelCause(parent)
	g.jobs[id] = cancel
	var once sync.Once
	leave := func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			delete(g.jobs, id)
			cancel(nil)
			if len(g.jobs) == 0 {
				close(g.idle)
				g.idle = make(chan struct{})
			}
		})
	}
	return ctx, leave, nil
}

// Drain refuses new jobs from now on and waits until none is in flight or ctx ends; then it
// returns ctx's error and the caller may Force.
func (g *Gate) Drain(ctx context.Context) error {
	for {
		g.mu.Lock()
		g.draining = true
		if len(g.jobs) == 0 {
			g.mu.Unlock()
			return nil
		}
		idle := g.idle
		g.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Force refuses new jobs and cancels every job in flight now.
func (g *Gate) Force() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.draining = true
	for _, cancel := range g.jobs {
		cancel(ErrForced)
	}
}

// Stop drains for at most grace, then forces, and waits up to grace again for the cancelled jobs
// to leave. It reports whether every job had left.
func (g *Gate) Stop(grace time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if g.Drain(ctx) == nil {
		return true
	}
	g.Force()
	ctx2, cancel2 := context.WithTimeout(context.Background(), grace)
	defer cancel2()
	return g.Drain(ctx2) == nil
}

// Draining reports whether new jobs are refused.
func (g *Gate) Draining() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.draining
}

// InFlight lists the jobs in flight, sorted.
func (g *Gate) InFlight() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, 0, len(g.jobs))
	for id := range g.jobs {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}
