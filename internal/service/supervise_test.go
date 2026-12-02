package service

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// Supervise restarts a daemon that dies, backing off while it keeps dying and starting the
// back-off over after a healthy run, and stops at the first successful end (a stop asked through
// the daemon stays a stop).
func TestSupervise(t *testing.T) {
	var clock time.Time
	var pauses []time.Duration
	// Each run: how long it lasts and whether it ends successfully.
	runs := []struct {
		d  time.Duration
		ok bool
	}{{time.Second, false}, {time.Second, false}, {time.Second, false}, {20 * time.Minute, false}, {time.Second, false}, {time.Hour, true}, {0, false}}
	n := 0
	run := func(context.Context) (bool, error) {
		r := runs[n]
		n++
		clock = clock.Add(r.d)
		if r.ok {
			return true, nil
		}
		return false, errors.New("killed")
	}
	sleep := func(_ context.Context, d time.Duration) bool {
		pauses = append(pauses, d)
		clock = clock.Add(d)
		return true
	}
	Supervise(context.Background(), Supervision{First: time.Second, Max: 3 * time.Second, Settled: 10 * time.Minute}, run,
		func() time.Time { return clock }, sleep, func(string, ...any) {})
	if n != 6 {
		t.Fatalf("%d runs, want 6 (the sixth ended successfully)", n)
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, time.Second, 2 * time.Second}; !slices.Equal(pauses, want) {
		t.Fatalf("pauses %v, want %v", pauses, want)
	}
	// Cancelled (the task ended): no restart.
	ctx, cancel := context.WithCancel(context.Background())
	n = 0
	Supervise(ctx, DefaultSupervision, func(context.Context) (bool, error) { n++; cancel(); return false, errors.New("ended") },
		time.Now, SleepCtx, func(string, ...any) {})
	if n != 1 {
		t.Fatalf("%d runs after cancel", n)
	}
}
