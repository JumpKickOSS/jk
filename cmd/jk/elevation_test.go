package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
)

// On Windows a home has a daemon per elevation, and an elevated jk uses its own (internal/
// transport). Status, start and stop act on the caller's and name the other when it runs, as a
// note a person sees and a record or field an agent reads; the elevated one's status says it is
// elevated. An elevated jk does not take the unelevated daemon's service unit for its daemon's,
// and jk cache nuke refuses while the other runs, since it may not stop it.
func TestOtherElevationsDaemon(t *testing.T) {
	other := func(elevated bool) func(string) []transport.Other {
		return func(string) []transport.Other { return []transport.Other{{PID: 777, Elevated: elevated}} }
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
			h.c.elevated, h.c.otherDaemons, h.d.running = tc.elevated, other(!tc.elevated), tc.running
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
		h.c.elevated, h.c.otherDaemons, h.d.running = true, other(false), running
		h.run("daemon", "status", "-O", "jsonl")
		var row struct {
			Running, Elevated bool
			Others            []transport.Other `json:"otherDaemons"`
		}
		line := strings.TrimSpace(h.out.String())
		if i := strings.LastIndex(line, "\n"); i >= 0 {
			line = line[i+1:]
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Running != running || !row.Elevated || len(row.Others) != 1 ||
			row.Others[0].PID != 777 || row.Others[0].Elevated {
			t.Errorf("running %v: jsonl %q", running, h.out.String())
		}
	}

	// None runs: nothing is said of it, and an unelevated status has no elevated field.
	h := newHarness(t, nil)
	h.c.otherDaemons = func(string) []transport.Other { return nil }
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
	h.c.otherDaemons = other(true)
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

// An elevated update leaves the unelevated daemon, which the service runs, on the version it has: it says so.
func TestAnElevatedUpdateNamesTheDaemonItLeaves(t *testing.T) {
	const want = "an unelevated jkd (pid 777) serves this home for unelevated jk and stays on its version: `jk daemon restart` there"
	for _, d := range []output.Decision{{}, {Machine: true}} {
		h := newHarness(t, nil)
		h.c.elevated, h.d.running = true, true
		h.c.otherDaemons = func(string) []transport.Other { return []transport.Other{{PID: 777}} }
		con := h.c.console(d)
		h.c.handOver(t.Context(), con, "Update")
		con.Close()
		if got := h.out.String() + h.err.String(); !strings.Contains(got, want) {
			t.Errorf("machine %v lacks %q:\n%s", d.Machine, want, got)
		}
	}
}

// A home that containers share has a daemon for each environment. Status, start and doctor name the
// container their own serves and the home's others, for a person and in the records, and neither
// the host's service unit nor the caches the others have open are this jk's to change.
func TestOtherContainersDaemons(t *testing.T) {
	const host = "the host's jkd (pid 777) serves this home for jk on the host"
	const box = "container dev has a jkd of its own on this home"
	inside := func(h *harness) {
		h.c.container = func(string) string { return "build" }
		h.c.otherDaemons = func(string) []transport.Other {
			return []transport.Other{{PID: 777, Host: true}, {PID: 9, Container: "dev"}}
		}
	}
	for _, running := range []bool{true, false} {
		h := newHarness(t, nil)
		inside(h)
		h.d.running = running
		h.run("daemon", "status", "--no-ansi")
		got := h.out.String() + h.err.String()
		want := []string{"note: " + host, "note: " + box}
		if running {
			want = append(want, "Container..: build: it serves jk in this container only")
		}
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("status, running %v, lacks %q:\n%s", running, w, got)
			}
		}

		h.out.b.Reset()
		h.run("daemon", "status", "-O", "jsonl")
		var row struct {
			Container string            `json:"container"`
			Others    []transport.Other `json:"otherDaemons"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(h.out.String())), &row); err != nil || row.Container != "build" ||
			len(row.Others) != 2 || !row.Others[0].Host || row.Others[1].Container != "dev" {
			t.Errorf("status, running %v, jsonl %q %v", running, h.out.String(), err)
		}

		h.out.b.Reset()
		h.run("doctor", "-O", "jsonl")
		for _, w := range []string{"of container build", host, box} {
			if !strings.Contains(h.out.String(), w) {
				t.Errorf("doctor, running %v, lacks %q:\n%s", running, w, h.out.String())
			}
		}
	}

	h := newHarness(t, nil)
	withFakeManager(t, h)
	h.run("daemon", "install-service")
	inside(h)
	for _, verb := range []string{"install-service", "uninstall-service"} {
		h.out.b.Reset()
		if code := h.run("daemon", verb, "--no-ansi"); code == 0 || !strings.Contains(h.out.String()+h.err.String(), "a service runs the host's jkd") {
			t.Errorf("%s from a container: %d %s%s", verb, code, h.out.String(), h.err.String())
		}
	}
	if _, _, ok := h.c.installedUnit(); ok {
		t.Error("the host's unit is taken for the container's daemon's")
	}
	h.c.container = func(string) string { return "" }
	if _, _, ok := h.c.installedUnit(); !ok {
		t.Error("the host's unit went")
	}
}

// The notes fit a hint line, with any pid and however long a container's name.
func TestOtherDaemonHintFits(t *testing.T) {
	for _, o := range []transport.Other{{PID: 4_294_967, Elevated: true}, {PID: 4_294_967}, {PID: 4_194_304, Host: true},
		{PID: 1, Container: strings.Repeat("n", 64)}} {
		if !tui.HintFits(o.String()) {
			t.Errorf("%q does not fit a hint", o)
		}
	}
	if !tui.HintFits(moreOthersHint(100)) {
		t.Errorf("%q does not fit a hint", moreOthersHint(100))
	}
}
