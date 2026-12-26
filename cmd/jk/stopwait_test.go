package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk cache nuke touches the cache only once the daemon's process has exited: jkd writes its plan
// bindings and digests there on its way out, after it answered the stop (on Windows a file it
// held there refused the rename; elsewhere the rename went through and jkd wrote a new cache
// beside the one being deleted).
func TestCacheNukeWaitsOutTheDaemon(t *testing.T) {
	tests := []struct {
		name      string
		linger    int // -1: the process never exits
		drainJobs int
		wait      time.Duration
		code      int
		deleted   bool
		say       string
	}{
		{"the daemon exits a moment after it answered", 3, 0, time.Minute, tui.ExitOK, true, "Nuked 1 files"},
		{"a draining daemon finishes its jobs, then exits", 3, 1, time.Minute, tui.ExitOK, true, nukeDrainHint},
		{"a daemon that does not exit is said, the cache kept", -1, 0, 100 * time.Millisecond, tui.ExitFailure, false, "answered the stop but was still running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func(w time.Duration) { daemonExitWait = w }(daemonExitWait)
			daemonExitWait = tt.wait
			h := newHarness(t, nil)
			h.d.running = true
			h.d.drainJobs = tt.drainJobs
			h.d.linger = tt.linger
			blob := filepath.Join(h.c.homeDir, "cache", "cas", "blob")
			writeFile(t, blob, "x")
			lingered := 0
			h.d.lingering = func() {
				lingered++
				if !fileExists(blob) {
					t.Errorf("the cache was moved while the daemon's process still ran (look %d)", lingered)
				}
			}
			code := h.run("cache", "nuke", "-y", "--no-ansi")
			said := h.out.String() + h.err.String()
			if code != tt.code || !strings.Contains(said, tt.say) {
				t.Fatalf("exit %d, want %d, saying %q:\n%s", code, tt.code, tt.say, said)
			}
			if tt.linger > 0 && lingered != tt.linger {
				t.Errorf("the process was looked at %d times after it answered, want %d", lingered, tt.linger)
			}
			if fileExists(blob) == tt.deleted {
				t.Errorf("cache deleted %v, want %v", !fileExists(blob), tt.deleted)
			}
		})
	}
}

// jk daemon stop says the daemon stopped once its process has exited, and says so when it did not.
func TestDaemonStopWaitsForTheProcess(t *testing.T) {
	tests := []struct {
		name   string
		linger int
		code   int
		say    string
	}{
		{"it exits a moment after it answered", 3, tui.ExitOK, "Daemon stopped"},
		{"it does not exit", -1, tui.ExitFailure, "jkd (pid 4242) answered the stop but was still running"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func(w time.Duration) { daemonExitWait = w }(daemonExitWait)
			daemonExitWait = 100 * time.Millisecond
			h := newHarness(t, nil)
			h.d.running = true
			h.d.linger = tt.linger
			code := h.run("daemon", "stop", "--no-ansi")
			said := h.out.String() + h.err.String()
			if code != tt.code || !strings.Contains(said, tt.say) {
				t.Fatalf("exit %d, want %d, saying %q:\n%s", code, tt.code, tt.say, said)
			}
			if tt.linger > 0 && h.d.linger != 0 {
				t.Errorf("returned with the process still alive (%d looks left)", h.d.linger)
			}
		})
	}
}

// jk jobs and jk cancel say that no daemon runs only when none does: one that does not answer is a
// failure, the job perhaps still running.
func TestJobsAndCancelTellSilenceFromAbsence(t *testing.T) {
	for _, verb := range []string{"jobs", "cancel"} {
		for _, machine := range []bool{false, true} {
			for _, absent := range []bool{true, false} {
				argv := []string{verb, "--no-ansi"}
				if machine {
					argv = append(argv, "-O", "jsonl")
				}
				h := newHarness(t, nil)
				if !absent {
					h.c.dial = func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) {
						return nil, nil, errors.New("handshake: made-up timeout")
					}
				}
				code := h.run(argv...)
				said := h.out.String() + h.err.String()
				if (code == tui.ExitOK) != absent || strings.Contains(said, "made-up timeout") == absent {
					t.Errorf("jk %s, absent %v: exit %d %q", strings.Join(argv, " "), absent, code, said)
				}
			}
		}
	}
}

// slowDaemon answers daemon/status too late for its first late calls, as a loaded machine's does,
// then closes.
type slowDaemon struct {
	Daemon
	late int
	gone func()
}

func (s *slowDaemon) Call(ctx context.Context, method string, params, result any) error {
	if method != "daemon/status" {
		return s.Daemon.Call(ctx, method, params, result)
	}
	if s.late--; s.late >= 0 {
		<-ctx.Done()
		return ctx.Err()
	}
	s.gone()
	return rpc.ErrClosed
}

// A draining daemon that is slow to answer is still watched, for as long as it runs.
func TestDrainOutlastsASlowAnswer(t *testing.T) {
	defer func(w, a time.Duration) { daemonExitWait, drainAnswerWait = w, a }(daemonExitWait, drainAnswerWait)
	daemonExitWait, drainAnswerWait = 50*time.Millisecond, 20*time.Millisecond
	h := newHarness(t, nil)
	var running atomic.Bool
	running.Store(true)
	h.c.daemonAlive = func(proc.Owner) bool { return running.Load() }
	h.d.running, h.d.drainJobs = true, 1
	slow := &slowDaemon{late: 3, gone: func() { running.Store(false) }}
	h.c.dial = func(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
		d, hello, err := h.d.dial(ctx, r)
		slow.Daemon = d
		return slow, hello, err
	}
	d := output.Decision{}
	con := h.c.console(d)
	defer con.Close()
	r := h.c.stop(t.Context(), false, con, true)
	if !r.ok || !r.stopped || slow.late >= 0 {
		t.Errorf("%+v, %d late answers left", r, slow.late)
	}
}
