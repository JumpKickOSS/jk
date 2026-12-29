package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk daemon install-service / uninstall-service: the home's daemon as a user service
// (internal/service). Once installed the manager owns the daemon: it starts it at login and again
// after a crash; jk daemon start, stop and restart go through it, and a client that finds no
// daemon starts the unit rather than spawning one (dialDaemon), unless the unit's process still
// runs (a draining daemon), when the client spawns a successor as it does on a takeover.

// serviceIdleTimeout: a service's daemon never stops for want of clients.
const serviceIdleTimeout = "0"

func (c *client) serviceCommands() []*args.Command {
	return []*args.Command{
		{Name: "install-service", Help: "Run the daemon as a user service: started at login, restarted when it crashes",
			OutputFormats: machineFormats, Run: c.cmdInstallService},
		{Name: "uninstall-service", Help: "Remove the daemon's user service (and stop its daemon)",
			OutputFormats: machineFormats, Run: c.cmdUninstallService},
	}
}

// serviceManager is the host's service manager (c.services in tests).
func (c *client) serviceManager() (*service.Manager, error) {
	if c.services != nil {
		return c.services()
	}
	return service.New("", "", nil, c.envLookup())
}

// installedUnit is the home's unit when one is installed and its daemon is this jk's: on Windows
// the unit runs unelevated (internal/service), so an elevated jk, which uses the home's elevated
// daemon, neither starts, stops, restarts nor reports it as its daemon's; nor does one in a
// container that shares the home, for the unit is the host's.
func (c *client) installedUnit() (*service.Manager, service.Unit, bool) {
	if c.elevated || c.containerName() != "" {
		return nil, service.Unit{}, false
	}
	m, err := c.serviceManager()
	if err != nil {
		return nil, service.Unit{}, false
	}
	u, ok := m.Installed(c.serviceHome())
	return m, u, ok
}

// hostsService refuses a service change from the container name: the unit is the home's, which
// the host reads too, and its manager runs the host's daemon.
func hostsService(name string) string {
	return "this jk runs in container " + name + ", which shares its home: a service runs the host's jkd; run this on the host"
}

func (c *client) serviceHome() string { return transport.Paths(c.jkHome()).Home }

// serviceSpec is the unit for this home: the daemon this client would spawn (this jk's `daemon
// run`), its arguments (never idle) and the environment it would pass.
func (c *client) serviceSpec() (service.Spec, error) {
	home := c.serviceHome()
	exe, err := transport.ServiceExe(c.daemonExe)
	if err != nil {
		return service.Spec{}, err
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	if _, err := os.Stat(exe); err != nil {
		return service.Spec{}, fmt.Errorf("no jk at %s: %w", exe, err)
	}
	var environ []string
	for _, kv := range c.environ() {
		// The test hook steers this client, never the daemon it installs.
		if !strings.HasPrefix(kv, service.EnvDryRun+"=") && !strings.HasPrefix(kv, transport.EnvHome+"=") {
			environ = append(environ, kv)
		}
	}
	// The account from the process token where the manager needs one (Windows), else the
	// environment's.
	user := service.CurrentUser()
	if env := c.envLookup(); user == "" && env("USERNAME") != "" {
		user = env("USERNAME")
		if d := env("USERDOMAIN"); d != "" {
			user = d + `\` + user
		}
	}
	return service.Spec{
		Home:      home,
		Exe:       exe,
		Args:      append(transport.DaemonArgs(home), "--idle-timeout", serviceIdleTimeout),
		Supervise: append(transport.SuperviseArgs(home), "--idle-timeout", serviceIdleTimeout),
		Env:       transport.DaemonEnv(environ, home),
		Log:       transport.Paths(home).Log,
		User:      user,
	}, nil
}

func (c *client) cmdInstallService(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	if name := c.containerName(); name != "" {
		return c.fail(con, "Service", hostsService(name))
	}
	m, err := c.serviceManager()
	if err != nil {
		return c.fail(con, "Service", err.Error())
	}
	spec, err := c.serviceSpec()
	if err != nil {
		return c.fail(con, "Service", err.Error())
	}
	// A daemon already serving the home keeps it: the unit's jkd finds it and exits 0.
	runningPID := 0
	if conn, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeProbe}); err == nil {
		runningPID = hello.PID
		conn.Close()
	}
	u, err := m.Install(ctx, spec)
	if err != nil {
		return c.fail(con, "Service", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("daemon-service", output.F("installed", true), output.F("manager", u.Manager),
			output.F("name", u.Name), output.F("file", u.File), output.F("exe", spec.Exe), output.F("home", spec.Home))
		return tui.ExitOK
	}
	t := con.OutTheme()
	lines := []string{
		tui.Chip(t, tui.IconCheck, tui.OK, "Service", "Installed "+t.Bright(u.Name)+": jkd starts at login and again when it crashes"),
		tui.DetailRow(t, "Manager", u.Manager),
		tui.DetailRow(t, "Unit", u.File),
		tui.DetailRow(t, "Daemon", spec.Exe),
		tui.DetailRow(t, "Home", spec.Home),
	}
	if runningPID > 0 {
		defer con.Hint("pid " + strconv.Itoa(runningPID) + " runs outside the service; `jk daemon restart` hands it over")
	}
	con.Out(lines...)
	return tui.ExitOK
}

func (c *client) cmdUninstallService(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	if name := c.containerName(); name != "" {
		return c.fail(con, "Service", hostsService(name))
	}
	m, err := c.serviceManager()
	if err != nil {
		return c.fail(con, "Service", err.Error())
	}
	u, was := m.Installed(c.serviceHome())
	if was {
		if _, err := m.Uninstall(ctx, c.serviceHome()); err != nil {
			return c.fail(con, "Service", err.Error())
		}
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("daemon-service", output.F("installed", false), output.F("removed", was),
			output.F("manager", u.Manager), output.F("name", u.Name), output.F("file", u.File))
		return tui.ExitOK
	}
	msg := "No service is installed for " + c.serviceHome()
	if was {
		msg = "Removed " + con.OutTheme().Bright(u.Name) + " (" + u.File + ")"
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Service", msg))
	return tui.ExitOK
}

// serviceStatus is daemon-status's service field.
type serviceStatus struct {
	Manager string `json:"manager"`
	Name    string `json:"name"`
	File    string `json:"file"`
	State   string `json:"state"`
}

// unitStatus is the home's service, when one is installed.
func (c *client) unitStatus(ctx context.Context) *serviceStatus {
	m, u, ok := c.installedUnit()
	if !ok {
		return nil
	}
	return &serviceStatus{Manager: u.Manager, Name: u.Name, File: u.File, State: m.State(ctx, c.serviceHome())}
}

// starts reports whether the service runs a daemon, or is about to: one that no client finds yet is on its
// way (seconds, after install-service or a login).
func (s *serviceStatus) starts() bool {
	return s != nil && (s.State == service.StateActive || s.State == service.StateStarting)
}

func (s *serviceStatus) text() string { return s.Name + " (" + s.Manager + ", " + s.State + ")" }

// stopUnit has the manager stop an installed unit once its daemon is gone, so that no restart
// is pending (a crash a moment ago) and its state says stopped. A daemon still draining is left
// alone: a stop signal would cut its drain short, and its clean exit is not restarted.
func (c *client) stopUnit(ctx context.Context, con *tui.Console, r stopOutcome) {
	if !r.ok || !(r.stopped || r.notRunning) {
		return
	}
	m, u, ok := c.installedUnit()
	if !ok {
		return
	}
	if err := m.Stop(ctx, c.serviceHome()); err != nil {
		con.Warn("Service", "the service "+u.Name+" did not stop: "+err.Error())
	}
}

// restartUnit restarts an installed unit through its manager; false when none is installed.
func (c *client) restartUnit(ctx context.Context) (bool, error) {
	m, _, ok := c.installedUnit()
	if !ok {
		return false, nil
	}
	return true, m.Restart(ctx, c.serviceHome())
}

// handOver ends the daemon of the version a jk self update or rollback (verb) just left, once its
// jobs finish, and has the installed service run the current version's: its name, or "" when no
// service ran. Without one the next command starts the daemon. A daemon the person stopped stays
// stopped. The home's other daemons (the unelevated one, which the service runs, to an elevated jk) are
// not this jk's to end: it says that they stay on the version they run.
func (c *client) handOver(ctx context.Context, con *tui.Console, verb string) string {
	for i, o := range c.others() {
		if i == maxOtherHints {
			break // containers: the point is made
		}
		con.Warn(verb, o.String()+" and stays on its version: `jk daemon restart` there")
	}
	m, u, unit := c.installedUnit()
	// Asked to restart, a daemon that drains ends as a failed one does, and its manager starts the
	// next: no signal cuts its jobs short, and nothing here has to wait for them.
	r := c.stopAs(ctx, protocol.ShutdownParams{Mode: "drain", Restart: unit}, con, false)
	if !r.ok {
		con.Warn(verb, "the daemon did not stop: "+r.msg+"; `jk daemon restart` before the next build")
		return ""
	}
	if !unit || r.notRunning {
		return ""
	}
	var err error
	switch {
	case r.stopped:
		err = m.Restart(ctx, c.serviceHome())
	case m.State(ctx, c.serviceHome()) != service.StateActive:
		err = m.Start(ctx, c.serviceHome()) // the daemon that drains is not the service's
	default:
		con.Hint(serviceDrainHint)
	}
	if err != nil {
		con.Warn(verb, "the service "+u.Name+" did not start again: "+err.Error()+"; `jk daemon restart` starts it")
		return ""
	}
	return u.Name
}

// serviceDrainHint is what an update or a rollback says while the service's daemon finishes its jobs.
const serviceDrainHint = "the service starts again when the daemon's jobs finish"

// How long a dial waits for an installed unit's daemon before it spawns one after all: one the
// manager has just been asked to start, and one whose process already runs without answering
// (just started by another client, or draining: then the spawn is its successor).
const (
	unitStartWait  = 15 * time.Second
	unitActiveWait = 2 * time.Second
)

// startUnit is transport.DialOptions.Start for the home: the manager starts an installed unit and
// the dial waits for it. Under the dry-run hook the start is only recorded and the client spawns.
func startUnit(m *service.Manager, home string) func(context.Context) (time.Duration, error) {
	return func(ctx context.Context) (time.Duration, error) {
		if m == nil {
			return 0, nil
		}
		if _, ok := m.Installed(home); !ok {
			return 0, nil
		}
		if os.Getenv(service.EnvDryRun) != "" {
			_ = m.Start(ctx, home) // recorded, not run
			return 0, nil
		}
		if m.State(ctx, home) == service.StateActive {
			return unitActiveWait, nil
		}
		if err := m.Start(ctx, home); err != nil {
			return 0, err
		}
		return unitStartWait, nil
	}
}
