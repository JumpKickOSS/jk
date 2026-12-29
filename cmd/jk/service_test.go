package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/service"
)

// fakeManager is a systemd manager writing units into a temp directory, with a runner that
// records every command and answers is-active with state.
type fakeManager struct {
	mu    sync.Mutex
	ran   []string
	state string
	dir   string
}

func (f *fakeManager) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(append([]string{name}, args...), " ")
	f.ran = append(f.ran, line)
	if strings.Contains(line, " is-active ") {
		return []byte(f.state + "\n"), nil
	}
	return nil, nil
}

func (f *fakeManager) commands() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := strings.Join(f.ran, "\n")
	f.ran = nil
	return s
}

func (f *fakeManager) manager() (*service.Manager, error) {
	return service.New(service.Systemd, f.dir, f.run, func(string) string { return "" })
}

func withFakeManager(t *testing.T, h *harness) *fakeManager {
	t.Helper()
	f := &fakeManager{state: "inactive", dir: t.TempDir()}
	h.c.services = f.manager
	jk := filepath.Join(t.TempDir(), "jk tools", "jk")
	if err := os.MkdirAll(filepath.Dir(jk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jk, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.c.daemonExe = jk
	return f
}

func TestInstallService(t *testing.T) {
	h := newHarness(t, nil)
	f := withFakeManager(t, h)
	h.c.environ = func() []string {
		return []string{"PATH=/bin", "JK_PACKS=/packs", "SECRET=x", "JK_HOME=/elsewhere", service.EnvDryRun + "=/d"}
	}
	if code := h.run("daemon", "install-service"); code != 0 {
		t.Fatalf("exit %d: %s %s", code, h.out.String(), h.err.String())
	}
	name := "jkd-" + service.ID(h.c.serviceHome()) + ".service"
	if got := f.commands(); got != "systemctl --user daemon-reload\nsystemctl --user enable --now "+name {
		t.Fatalf("commands:\n%s", got)
	}
	unit, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	// systemd's quoting doubles a backslash (a Windows path, when this runs there).
	sd := func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }
	for _, want := range []string{
		// The home by its real path, as the daemon and every client name it (transport.Paths).
		`ExecStart="` + sd(h.c.daemonExe) + `" "daemon" "run" "--home" "` + sd(h.c.serviceHome()) + `" "--idle-timeout" "0"`,
		`Environment="JK_HOME=` + sd(h.c.serviceHome()) + `"`,
		`Environment="JK_PACKS=/packs"`,
		"Restart=on-failure",
	} {
		if !strings.Contains(string(unit), want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	for _, not := range []string{"SECRET", "/elsewhere", service.EnvDryRun} {
		if strings.Contains(string(unit), not) {
			t.Errorf("unit holds %q:\n%s", not, unit)
		}
	}
	if !strings.Contains(h.out.String(), "Installed "+name) {
		t.Errorf("output %q", h.out.String())
	}

	// Status names the unit and its state, running or not, in text and jsonl.
	h.out.b.Reset()
	h.run("daemon", "status")
	if !strings.Contains(h.out.String(), "Service....: "+name+" (systemd, inactive)") {
		t.Errorf("status when stopped:\n%s", h.out.String())
	}
	if !strings.Contains(h.out.String(), "Daemon is not running") {
		t.Errorf("status when stopped:\n%s", h.out.String())
	}

	// The service runs and its daemon does not answer yet, as in the seconds after install-service.
	for _, f.state = range []string{"active", "activating"} {
		h.out.b.Reset()
		h.run("daemon", "status")
		if !strings.Contains(h.out.String(), "Daemon is starting") {
			t.Errorf("status when %s, no answer yet:\n%s", f.state, h.out.String())
		}
		h.out.b.Reset()
		h.run("daemon", "status", "-O", "jsonl")
		if !strings.Contains(h.out.String(), `"running":false,"starting":true`) {
			t.Errorf("jsonl status when %s, no answer yet: %s", f.state, h.out.String())
		}
	}
	f.state = "active"
	h.d.running = true
	h.out.b.Reset()
	h.run("daemon", "status", "-O", "jsonl")
	var row struct {
		Running bool
		Service *struct{ Manager, Name, State string }
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(h.out.String())), &row); err != nil || !row.Running || row.Service == nil ||
		row.Service.Name != name || row.Service.State != "active" {
		t.Errorf("jsonl status %q", h.out.String())
	}
	f.commands()

	// Uninstall stops and removes it; a second one says there is none.
	h.out.b.Reset()
	if code := h.run("daemon", "uninstall-service"); code != 0 {
		t.Fatalf("uninstall exit %d", code)
	}
	if got := f.commands(); got != "systemctl --user disable --now "+name+"\nsystemctl --user daemon-reload" {
		t.Fatalf("uninstall commands:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(f.dir, name)); !os.IsNotExist(err) {
		t.Fatalf("unit file left: %v", err)
	}
	h.out.b.Reset()
	h.run("daemon", "uninstall-service")
	if !strings.Contains(h.out.String(), "No service is installed") || f.commands() != "" {
		t.Errorf("second uninstall %q", h.out.String())
	}
}

// With a unit installed, stop and restart go through the manager.
func TestServiceRoutesStopAndRestart(t *testing.T) {
	cases := []struct {
		name      string
		argv      []string
		running   bool
		drainJobs int
		want      string // the manager commands after the run (the unit name is <unit>)
	}{
		{"stop", []string{"daemon", "stop"}, true, 0, "systemctl --user stop <unit>"},
		{"stop now", []string{"daemon", "stop", "-n"}, true, 3, "systemctl --user stop <unit>"},
		// A crash a moment ago leaves a restart pending: stop cancels it.
		{"stop not running", []string{"daemon", "stop"}, false, 0, "systemctl --user stop <unit>"},
		// Still draining: no stop signal to cut its drain short; its clean exit is not restarted.
		{"stop draining", []string{"daemon", "stop"}, true, 2, ""},
		{"restart", []string{"daemon", "restart"}, true, 0, "systemctl --user restart <unit>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			f := withFakeManager(t, h)
			if code := h.run("daemon", "install-service"); code != 0 {
				t.Fatalf("install %d", code)
			}
			f.commands()
			h.d.running, h.d.drainJobs = c.running, c.drainJobs
			if code := h.run(c.argv...); code != 0 {
				t.Fatalf("exit %d: %s %s", code, h.out.String(), h.err.String())
			}
			want := strings.ReplaceAll(c.want, "<unit>", "jkd-"+service.ID(h.c.serviceHome())+".service")
			if got := f.commands(); got != want {
				t.Fatalf("commands %q, want %q", got, want)
			}
		})
	}
	// Without a unit nothing reaches a manager.
	h := newHarness(t, nil)
	f := withFakeManager(t, h)
	h.d.running = true
	h.run("daemon", "restart")
	h.run("daemon", "stop")
	if got := f.commands(); got != "" {
		t.Fatalf("no unit, yet %q", got)
	}
}

// jk self rollback (and update, which ends the daemon the same way) has an installed service run the
// version now current, at once or when the daemon's jobs finish; it starts none that was down.
func TestRollbackKeepsTheServiceRunning(t *testing.T) {
	for _, tt := range []struct {
		name      string
		running   bool
		drainJobs int
		state     string
		want      string // the manager's commands (the unit's name is <unit>)
		service   bool   // the record names the service
	}{
		{"idle", true, 0, "active", "systemctl --user restart <unit>", true},
		// The daemon was asked to end as a failed one: the manager starts the next.
		{"its jobs run", true, 2, "active", "systemctl --user is-active <unit>", true},
		{"jobs of a daemon outside the service", true, 2, "inactive", "systemctl --user is-active <unit>\nsystemctl --user start <unit>", true},
		{"stopped", false, 0, "inactive", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.homeDir = trialHome(t)
			h.c.own = ownT(t, h.c.homeDir)
			f := withFakeManager(t, h)
			if code := h.run("daemon", "install-service"); code != 0 {
				t.Fatalf("install %d", code)
			}
			f.commands()
			h.out.b.Reset()
			h.d.running, h.d.drainJobs, f.state = tt.running, tt.drainJobs, tt.state
			if code := h.run("self", "rollback", "-O", "jsonl"); code != 0 {
				t.Fatalf("exit %d: %s %s", code, h.out.String(), h.err.String())
			}
			unit := "jkd-" + service.ID(h.c.serviceHome()) + ".service"
			if got, want := f.commands(), strings.ReplaceAll(tt.want, "<unit>", unit); got != want {
				t.Errorf("commands %q, want %q", got, want)
			}
			if tt.running && (len(h.d.shutdowns) != 1 || !h.d.shutdowns[0].Restart) {
				t.Errorf("stops %+v, want one that asks for a restart", h.d.shutdowns)
			}
			if tt.service != strings.Contains(h.out.String(), `"service":"`+unit+`"`) {
				t.Errorf("record %s", h.out.String())
			}
		})
	}
}

// startUnit: a dial that finds no daemon starts an installed unit, unless the unit's process
// still runs (draining), or none is installed.
func TestStartUnit(t *testing.T) {
	t.Setenv(service.EnvDryRun, "")
	home := t.TempDir()
	f := &fakeManager{dir: t.TempDir()}
	m, _ := f.manager()
	start := startUnit(m, home)
	if wait, err := start(context.Background()); wait != 0 || err != nil || f.commands() != "" {
		t.Fatalf("not installed: %v %v", wait, err)
	}
	if err := os.WriteFile(m.Unit(home).File, []byte("[Unit]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := m.Unit(home).Name
	for _, c := range []struct {
		state string
		wait  time.Duration
		want  string
	}{
		{"inactive", unitStartWait, "systemctl --user is-active " + name + "\nsystemctl --user start " + name},
		{"failed", unitStartWait, "systemctl --user is-active " + name + "\nsystemctl --user start " + name},
		// Running and silent: just started by another client, or draining; a short wait, then a spawn.
		{"active", unitActiveWait, "systemctl --user is-active " + name},
	} {
		f.state = c.state
		wait, err := start(context.Background())
		if wait != c.wait || err != nil {
			t.Errorf("%s: %v %v", c.state, wait, err)
		}
		if got := f.commands(); got != c.want {
			t.Errorf("%s: ran %q, want %q", c.state, got, c.want)
		}
	}
	if wait, _ := startUnit(nil, home)(context.Background()); wait != 0 {
		t.Error("no manager started something")
	}
}
