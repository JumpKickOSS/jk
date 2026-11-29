package sched

import (
	"context"
	"time"
)

// WatchConfig configures one job's watchdog.
type WatchConfig struct {
	Clock Clock
	// Start is when the job was admitted: the deadline runs from there.
	Start time.Time
	// Deadline is the job's wall bound; zero is none.
	Deadline time.Duration
	// StallAfter is the silence after which OnStall is told, and again after every further
	// silence of that length. A stall is a note, never a cancel: one long quiet test is healthy.
	StallAfter time.Duration
	// LastActivity is when the job last did something (Activity.Last).
	LastActivity func() time.Time
	OnStall      func(silence time.Duration)
	// OnDeadline runs once when the deadline passes; it should cancel the job.
	OnDeadline func()
}

// Watch runs the watchdog until ctx ends or the deadline fires. With neither a deadline nor a stall
// bound it returns at once.
func Watch(ctx context.Context, cfg WatchConfig) {
	if cfg.Deadline <= 0 && cfg.StallAfter <= 0 {
		return
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	if cfg.LastActivity == nil {
		cfg.LastActivity = func() time.Time { return cfg.Start }
	}
	var noted time.Time // the activity instant the last note counted from
	notes := 0
	for {
		now := cfg.Clock.Now()
		if cfg.Deadline > 0 && now.Sub(cfg.Start) >= cfg.Deadline {
			if cfg.OnDeadline != nil {
				cfg.OnDeadline()
			}
			return
		}
		next := time.Duration(-1)
		if cfg.Deadline > 0 {
			next = cfg.Start.Add(cfg.Deadline).Sub(now)
		}
		if cfg.StallAfter > 0 {
			last := cfg.LastActivity()
			if last.Before(cfg.Start) {
				last = cfg.Start
			}
			if !last.Equal(noted) {
				noted, notes = last, 0
			}
			due := last.Add(time.Duration(notes+1) * cfg.StallAfter)
			if !now.Before(due) {
				notes++
				if cfg.OnStall != nil {
					cfg.OnStall(now.Sub(last))
				}
				due = last.Add(time.Duration(notes+1) * cfg.StallAfter)
			}
			if wait := due.Sub(now); next < 0 || wait < next {
				next = wait
			}
		}
		timer, stop := cfg.Clock.Timer(next)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-timer:
		}
	}
}
