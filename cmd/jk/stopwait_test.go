package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/tui"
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
