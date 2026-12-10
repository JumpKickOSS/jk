package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// On Windows a home has a daemon per elevation, and an elevated jk uses its own (internal/
// transport). Status, start and stop act on the caller's and name the other when it runs, as a
// note a person sees and a record or field an agent reads; the elevated one's status says it is
// elevated. An elevated jk does not take the unelevated daemon's service unit for its daemon's,
// and jk cache nuke refuses while the other runs, since it may not stop it.
func TestOtherElevationsDaemon(t *testing.T) {
	other := func(elevated bool) func(string) (transport.Other, bool) {
		return func(string) (transport.Other, bool) { return transport.Other{PID: 777, Elevated: elevated}, true }
	}
	const toElevated = "note: an unelevated jkd (pid 777) serves this home for unelevated jk"
	const toPlain = "note: an elevated jkd (pid 777) serves this home for elevated jk"
	for _, tc := range []struct {
		name     string
		elevated bool
		argv     []string
		running  bool
		want     []string
	}{
		{"status of a running elevated daemon", true, []string{"daemon", "status", "--no-ansi"}, true,
			[]string{"Daemon is running (pid 4242)", "Elevated...: yes: it serves elevated jk only", toElevated}},
		{"status with none of its own", false, []string{"daemon", "status", "--no-ansi"}, false,
			[]string{"Daemon is not running", toPlain}},
		{"start", false, []string{"daemon", "start", "--no-ansi"}, false, []string{"daemon started (pid 4242)", toPlain}},
		{"stop", true, []string{"daemon", "stop", "-n", "--no-ansi"}, true, []string{"Daemon stopped.", toElevated}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.elevated, h.c.otherDaemon, h.d.running = tc.elevated, other(!tc.elevated), tc.running
			h.run(tc.argv...)
			got := h.out.String() + h.err.String()
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("lacks %q:\n%s", w, got)
				}
			}
		})
	}

	// The agents' fields: elevated, and the other daemon, running or not.
	for _, running := range []bool{true, false} {
		h := newHarness(t, nil)
		h.c.elevated, h.c.otherDaemon, h.d.running = true, other(false), running
		h.run("daemon", "status", "-O", "jsonl")
		var row struct {
			Running, Elevated bool
			Other             *transport.Other `json:"otherDaemon"`
		}
		line := strings.TrimSpace(h.out.String())
		if i := strings.LastIndex(line, "\n"); i >= 0 {
			line = line[i+1:]
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Running != running || !row.Elevated || row.Other == nil ||
			row.Other.PID != 777 || row.Other.Elevated {
			t.Errorf("running %v: jsonl %q", running, h.out.String())
		}
	}

	// None runs: nothing is said of it, and an unelevated status has no elevated field.
	h := newHarness(t, nil)
	h.c.otherDaemon = func(string) (transport.Other, bool) { return transport.Other{}, false }
	h.d.running = true
	h.run("daemon", "status", "-O", "jsonl")
	if s := h.out.String(); strings.Contains(s, "otherDaemon") || strings.Contains(s, "elevated") {
		t.Errorf("no other daemon: %q", s)
	}

	// An elevated jk's status names no unit: the service runs the unelevated daemon.
	h = newHarness(t, nil)
	withFakeManager(t, h)
	h.run("daemon", "install-service")
	h.out.b.Reset()
	h.c.elevated = true
	h.run("daemon", "status", "--no-ansi")
	if strings.Contains(h.out.String(), "Service") {
		t.Errorf("an elevated jk's status names the unit:\n%s", h.out.String())
	}

	// jk cache nuke leaves the caches the other daemon has open.
	h = newHarness(t, nil)
	h.c.otherDaemon = other(true)
	h.d.running = true
	writeFile(t, filepath.Join(h.c.homeDir, "cache", "cas", "blob"), "x")
	if code := h.run("cache", "nuke", "-y", "--no-ansi"); code != tui.ExitFailure || !strings.Contains(h.out.String()+h.err.String(), "an elevated jkd (pid 777) serves this home") {
		t.Errorf("cache nuke beside the other daemon: %d %s %s", code, h.out.String(), h.err.String())
	}
	if len(h.d.shutdowns) != 0 {
		t.Errorf("cache nuke stopped this daemon though it deletes nothing: %+v", h.d.shutdowns)
	}
	if !fileExists(filepath.Join(h.c.homeDir, "cache", "cas", "blob")) {
		t.Error("cache nuke deleted the caches the other daemon has open")
	}
}

// The note fits a hint line with any pid Windows hands out.
func TestOtherDaemonHintFits(t *testing.T) {
	for _, elevated := range []bool{true, false} {
		if s := otherDaemonHint(transport.Other{PID: 4_294_967, Elevated: elevated}); !tui.HintFits(s) {
			t.Errorf("%q does not fit a hint", s)
		}
	}
}
