package service

import (
	"context"
	"time"
)

// SuperviseFlag, first among jkd's arguments, makes it run the daemon as its child under
// Supervise (the Task Scheduler unit uses it).
const SuperviseFlag = "--supervise"

// Supervision is how Supervise restarts a daemon that died: the pause after a failed run starts at
// First and doubles up to Max; a run that lasted Settled or longer starts the doubling over.
type Supervision struct {
	First, Max, Settled time.Duration
}

// DefaultSupervision restarts at once (a second), backs off to a minute for a daemon that keeps
// dying at start, and treats ten minutes of running as healthy again.
var DefaultSupervision = Supervision{First: time.Second, Max: time.Minute, Settled: 10 * time.Minute}

// Supervise runs the daemon with run until a run ends successfully (a stop asked through the
// daemon, an idle-out, another daemon already serving the home: jkd exits 0 for each) or ctx ends,
// and starts it again after every other end (a crash, a kill). It is what a service manager that
// restarts only a task that fails to start (Windows' Task Scheduler: RestartOnFailure) lacks;
// launchd's KeepAlive (SuccessfulExit false) and systemd's Restart=on-failure do the same.
// run reports whether the daemon ended successfully; logf says why it restarts.
func Supervise(ctx context.Context, sv Supervision, run func(context.Context) (bool, error),
	now func() time.Time, sleep func(context.Context, time.Duration) bool, logf func(string, ...any)) {
	pause := sv.First
	for ctx.Err() == nil {
		t0 := now()
		ok, err := run(ctx)
		if ok || ctx.Err() != nil {
			return
		}
		if now().Sub(t0) >= sv.Settled {
			pause = sv.First
		}
		logf("jkd ended (%v) after %v; starting it again in %v", err, now().Sub(t0).Round(time.Millisecond), pause)
		if !sleep(ctx, pause) {
			return
		}
		pause = min(2*pause, sv.Max)
	}
}

// SleepCtx waits d or until ctx ends; false when ctx ended.
func SleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
