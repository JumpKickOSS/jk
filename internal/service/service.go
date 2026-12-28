// Package service installs the daemon of one jk home as a user-level service: a systemd --user
// unit on Linux, a launchd LaunchAgent on macOS, a Task Scheduler task at logon on Windows. The
// manager starts jkd at login and starts it again when it crashes (a non-zero exit); a clean exit
// (jk daemon stop, an idle timeout, a jkd that found another serving the home) is not restarted.
//
// What a unit says and the commands run to install, start, stop, restart and remove it are pure
// functions of the unit's Spec (the backends in systemd.go, launchd.go, schtasks.go, compiled on
// every OS and tested on any host); the platform files pick the host's backend and directory.
// Every manager call goes through a Runner, so tests drive a fake.
//
// The unit's name encodes the home (jkd-<12 hex of sha256 of its absolute path>), so two homes
// have two units.
//
// Test hook: JK_SERVICE_DRY_RUN=<dir> writes the unit files into <dir> instead of the manager's
// directory and appends each manager command to <dir>/commands.log instead of running it; state
// queries answer "unknown". Nothing touches the user's session.
package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/proc"
)

// EnvDryRun is the test hook (see the package documentation).
const EnvDryRun = "JK_SERVICE_DRY_RUN"

// The service managers.
const (
	Systemd       = "systemd"
	Launchd       = "launchd"
	TaskScheduler = "schtasks"
)

// States a manager reports, normalised.
const (
	StateActive   = "active"   // the daemon runs under the manager
	StateInactive = "inactive" // installed, not running
	StateFailed   = "failed"   // the manager gave up, or the last run failed
	StateStarting = "starting" // starting, or waiting to restart after a crash
	StateUnknown  = "unknown"  // the manager did not say
)

// Spec is what a unit runs.
type Spec struct {
	Home string   // the jk home, absolute
	Exe  string   // the jk executable
	Args []string // Exe's arguments that run the daemon (jk daemon run …): systemd and launchd
	// Supervise are Exe's arguments that run the daemon under a supervisor (jk daemon supervise
	// …), for Task Scheduler, which restarts nothing that dies once started.
	Supervise []string
	Env       []string // KEY=VALUE set for the daemon (systemd and launchd; Task Scheduler has none)
	Log       string   // where the manager sends the daemon's stdout and stderr, when it takes a path
	User      string   // Windows: DOMAIN\user, the logon the task starts at ("" any)
}

// Command is one service-manager invocation. MayFail commands are allowed to fail (a bootout of
// a job not loaded, an end of a task not running).
type Command struct {
	Args    []string
	MayFail bool
}

func (c Command) String() string { return strings.Join(c.Args, " ") }

// Runner runs one command and returns its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecRunner runs commands for real.
func ExecRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return proc.CommandContext(ctx, name, args...).CombinedOutput()
}

// Unit is one home's installed (or installable) service.
type Unit struct {
	Manager string `json:"manager"` // Systemd, Launchd, TaskScheduler
	Name    string `json:"name"`    // the unit name, launchd label or task name
	File    string `json:"file"`    // the unit file this package writes
}

// backend is one service manager: what its unit says and the commands that drive it.
type backend interface {
	manager() string
	name(id string) string
	file(dir, name string) string
	render(s Spec, name string) string
	encode(text string) []byte
	install(u Unit) []Command
	// uninstall returns the commands run before the unit file is removed and those after.
	uninstall(u Unit) (before, after []Command)
	start(u Unit) []Command
	stop(u Unit) []Command
	restart(u Unit) []Command
	state(u Unit) Command
	parseState(out []byte, err error) string
}

// Manager installs and drives the units of one service manager.
type Manager struct {
	b   backend
	dir string
	run Runner
}

// New is a Manager of the named manager ("" is the host's), writing unit files into dir ("" is
// the manager's own user directory) and running commands with run (nil: ExecRunner). getenv
// supplies the environment (the dry-run hook, the directories); nil is os.Getenv.
func New(managerName, dir string, run Runner, getenv func(string) string) (*Manager, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if managerName == "" {
		managerName = hostManager
	}
	b, err := backendFor(managerName, getenv)
	if err != nil {
		return nil, err
	}
	if dry := getenv(EnvDryRun); dry != "" {
		if dir == "" {
			dir = dry
		}
		if run == nil {
			run = DryRunner(filepath.Join(dry, "commands.log"))
		}
	}
	if dir == "" {
		dir, err = defaultDir(managerName, getenv)
		if err != nil {
			return nil, err
		}
	}
	if run == nil {
		run = ExecRunner
	}
	return &Manager{b: b, dir: dir, run: run}, nil
}

// ForHost is the host's Manager, with the dry-run hook honoured.
func ForHost() (*Manager, error) { return New("", "", nil, nil) }

func backendFor(name string, getenv func(string) string) (backend, error) {
	switch name {
	case Systemd:
		return systemd{}, nil
	case Launchd:
		return launchd{uid: os.Getuid()}, nil
	case TaskScheduler:
		return schtasks{}, nil
	case "":
		return nil, ErrUnsupported
	}
	return nil, fmt.Errorf("service: unknown service manager %q", name)
}

// ErrUnsupported: this OS has no service manager this package drives.
var ErrUnsupported = errors.New("service: no supported service manager on this system")

// ID is the part of a unit name that names the home: 12 hex digits of its absolute path's sha256.
func ID(home string) string {
	if abs, err := filepath.Abs(home); err == nil {
		home = abs
	}
	sum := sha256.Sum256([]byte(home))
	return hex.EncodeToString(sum[:])[:12]
}

// Unit is the home's unit (installed or not).
func (m *Manager) Unit(home string) Unit {
	name := m.b.name(ID(home))
	return Unit{Manager: m.b.manager(), Name: name, File: m.b.file(m.dir, name)}
}

// Installed reports whether the home's unit file exists: a stat, no manager call.
func (m *Manager) Installed(home string) (Unit, bool) {
	u := m.Unit(home)
	_, err := os.Stat(u.File)
	return u, err == nil
}

// Render is the unit text for s, as Install writes it (before the file's encoding).
func (m *Manager) Render(s Spec) string { return m.b.render(s, m.Unit(s.Home).Name) }

// undoTimeout bounds what a failed Install asks the manager to take back.
const undoTimeout = 20 * time.Second

// Install writes the unit file and has the manager load, enable and start it. One that fails leaves
// what was there before: no unit, or the earlier install's.
func (m *Manager) Install(ctx context.Context, s Spec) (Unit, error) {
	u := m.Unit(s.Home)
	was, err := os.ReadFile(u.File)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return u, fmt.Errorf("service: the unit installed before: %w", err)
	}
	before := err == nil
	if err := os.MkdirAll(filepath.Dir(u.File), 0o755); err != nil {
		return u, fmt.Errorf("service: %w", err)
	}
	// Owner-only: the environment it holds may carry a proxy's login.
	if err := cas.WriteFileAtomic(u.File, m.b.encode(m.b.render(s, u.Name)), 0o600); err != nil {
		return u, fmt.Errorf("service: writing %s: %w", u.File, err)
	}
	if err := m.runAll(ctx, m.b.install(u)); err != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
		defer cancel()
		if undo := m.undoInstall(ctx, u, was, before); undo != nil {
			err = fmt.Errorf("%w; and it is not undone: %w", err, undo)
		}
		return u, err
	}
	return u, nil
}

// undoInstall takes a failed install of u back: to the unit file was, when there was one before, else
// to none. The manager may know nothing of the unit, so what it refuses is no error.
func (m *Manager) undoInstall(ctx context.Context, u Unit, was []byte, before bool) error {
	try := func(cmds []Command) {
		for _, c := range cmds {
			_, _ = m.run(ctx, c.Args[0], c.Args[1:]...)
		}
	}
	if before {
		if err := cas.WriteFileAtomic(u.File, was, 0o600); err != nil {
			return err
		}
		try(m.b.install(u))
		return nil
	}
	stop, reload := m.b.uninstall(u)
	try(stop)
	if err := os.Remove(u.File); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	try(reload)
	return nil
}

// Uninstall stops and unloads the home's unit and removes its file. A unit not installed is not
// an error.
func (m *Manager) Uninstall(ctx context.Context, home string) (Unit, error) {
	u, ok := m.Installed(home)
	if !ok {
		return u, nil
	}
	before, after := m.b.uninstall(u)
	if err := m.runAll(ctx, before); err != nil {
		return u, err
	}
	if err := os.Remove(u.File); err != nil && !errors.Is(err, os.ErrNotExist) {
		return u, fmt.Errorf("service: %w", err)
	}
	return u, m.runAll(ctx, after)
}

// Start has the manager start the home's unit.
func (m *Manager) Start(ctx context.Context, home string) error {
	return m.runAll(ctx, m.b.start(m.Unit(home)))
}

// Stop has the manager stop the home's unit and keep it stopped (no restart pending).
func (m *Manager) Stop(ctx context.Context, home string) error {
	return m.runAll(ctx, m.b.stop(m.Unit(home)))
}

// Restart has the manager stop the unit's daemon (it drains for its signal grace) and start it.
func (m *Manager) Restart(ctx context.Context, home string) error {
	return m.runAll(ctx, m.b.restart(m.Unit(home)))
}

// State asks the manager about the home's unit.
func (m *Manager) State(ctx context.Context, home string) string {
	c := m.b.state(m.Unit(home))
	out, err := m.run(ctx, c.Args[0], c.Args[1:]...)
	return m.b.parseState(out, err)
}

// Commands are what Install, Uninstall, Start, Stop and Restart run for the home, in order (the
// unit file is removed between uninstall's before and after), for tests and for showing.
func (m *Manager) Commands(home string) map[string][]Command {
	u := m.Unit(home)
	before, after := m.b.uninstall(u)
	return map[string][]Command{
		"install": m.b.install(u), "uninstall": append(before, after...),
		"start": m.b.start(u), "stop": m.b.stop(u), "restart": m.b.restart(u),
	}
}

func (m *Manager) runAll(ctx context.Context, cmds []Command) error {
	for _, c := range cmds {
		out, err := m.run(ctx, c.Args[0], c.Args[1:]...)
		if err != nil && !c.MayFail {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				msg = ": " + msg
			}
			return fmt.Errorf("service: %s: %v%s", c, err, msg)
		}
	}
	return nil
}

// DryRunner appends each command to log, one line, and succeeds with no output.
func DryRunner(log string) Runner {
	var mu sync.Mutex
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		var b bytes.Buffer
		b.WriteString(name)
		for _, a := range args {
			b.WriteByte(' ')
			b.WriteString(a)
		}
		b.WriteByte('\n')
		_, err = f.Write(b.Bytes())
		return nil, err
	}
}
