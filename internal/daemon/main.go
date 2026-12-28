package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/term"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// Options configure Main, the jkd process.
type Options struct {
	Home          string                  // the jk home, required
	Version       string                  // this jkd's version
	BuildID       string                  // optional build identity
	IdleTimeout   time.Duration           // see Config.IdleTimeout
	MaintainAfter time.Duration           // see Config.MaintainAfter
	Transport     string                  // "unix" or "tcp"; "" reads the environment
	Runner        JobRunner               // see Config.Runner
	Project       ProjectReader           // see Config.Project
	Deps          DepsService             // see Config.Deps
	Ops           OpsService              // see Config.Ops
	Projects      ProjectService          // see Config.Projects
	Ide           IdeService              // see Config.Ide
	Journal       JobJournal              // see Config.Journal
	Secrets       func(*Job) *secrets.Set // see Config.Secrets
	StatusExtra   func(*protocol.StatusResult)
	Holds         func() []string // see Config.Holds
	History       HistoryReader   // see Config.History
	Packs         []string
	// Held, when set, is what every job and question declared secret so far (pipeline.Config.Held):
	// jkd's log is written with it masked, a pack host's stderr and a warning's text among it.
	Held *secrets.Set
	// Services, when set, is called once this process has won the election (so a jkd that loses
	// never opens the stores another daemon owns) to supply the fields above; its Close runs
	// after Serve returns, as the drain's last step.
	Services func(log *slog.Logger) (Services, error)
	// Front, when set, is called once the daemon exists (after Services) to start the surfaces
	// beside the socket: the HTTP API, the dashboard, MCP. Its Status fills daemon/status's
	// endpoints; it is closed after Serve returns and before Services' Close.
	Front func(d *Daemon, log *slog.Logger) (Front, error)
	// SignalGrace is how long the first SIGINT/SIGTERM lets running jobs drain before forcing;
	// zero means 10s. A second signal forces at once.
	SignalGrace time.Duration
	// Stderr receives a human copy of the log when it is a terminal; nil means os.Stderr.
	Stderr io.Writer
}

// Services are what the build pipeline supplies the daemon.
type Services struct {
	Runner      JobRunner
	Project     ProjectReader
	Deps        DepsService
	Ops         OpsService
	Projects    ProjectService
	Ide         IdeService
	Journal     JobJournal
	Secrets     func(*Job) *secrets.Set
	History     HistoryReader
	StatusExtra func(*protocol.StatusResult)
	Packs       []string
	// Holds names what the pipeline keeps running between jobs (Config.Holds).
	Holds func() []string
	// Maintain runs housekeeping at an idle boundary (Config.Maintain).
	Maintain func(ctx context.Context)
	// AtIdle runs while no job runs and none can start (Config.AtIdle).
	AtIdle func() bool
	// UpdateNow and UpdateOff answer daemon/update (Config.UpdateNow).
	UpdateNow func(ctx context.Context, p protocol.UpdateParams) protocol.UpdateResult
	UpdateOff string
	Close     func()
}

// Front is a surface the daemon serves beside its socket (internal/front: HTTP and MCP).
type Front interface {
	// Status adds the front's endpoints to daemon/status.
	Status(*protocol.StatusResult)
	// Holds names what the front keeps that an idle daemon should not stop under (Config.Holds).
	Holds() []string
	// Close stops it, waiting for its requests until ctx ends.
	Close(ctx context.Context) error
}

// logRollBytes rolls the log to jkd.log.1 once it is this large, at start and while running.
var logRollBytes int64 = 8 << 20

// ErrAlreadyRunning is returned by Main when another jkd serves the home.
var ErrAlreadyRunning = transport.ErrAlreadyRunning

// Main runs the daemon in this process until it stops: it opens the log, wins the election, serves,
// and handles signals. It returns ErrAlreadyRunning (having written nothing) when another jkd
// serves the home.
func Main(ctx context.Context, o Options) (err error) {
	paths := transport.Paths(o.Home)
	ln, err := transport.Listen(transport.ListenOptions{Home: paths.Home, Transport: o.Transport})
	if err != nil {
		return err
	}
	defer ln.Close()
	// Held past the services' close: until then this daemon's runs, leases and children are its
	// own to settle, which a daemon of another container can tell by nothing else.
	endLife, err := proc.HoldLife(paths.Alive)
	if err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	defer endLife()

	logFile, err := newRollingLog(paths.Log)
	if err != nil {
		return err
	}
	defer logFile.Close()
	var h slog.Handler = slog.NewJSONHandler(o.Held.Writer(logFile), &slog.HandlerOptions{Level: slog.LevelInfo})
	stderr := o.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	if f, ok := stderr.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		h = teeHandler{h, slog.NewTextHandler(o.Held.Writer(stderr), nil)}
	}
	log := slog.New(h)
	defer func() {
		if p := recover(); p != nil {
			log.Error("jkd panic", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			err = fmt.Errorf("jkd panic: %v", p)
		}
	}()

	if gone := transport.SweepGone(paths.Home, time.Now()); len(gone) > 0 {
		log.Info("removed the daemon files of containers that are gone", "dirs", gone)
	}

	var maintain func(context.Context)
	var atIdle func() bool
	var updateNow func(context.Context, protocol.UpdateParams) protocol.UpdateResult
	var updateOff string
	if o.Services != nil {
		sv, err := o.Services(log)
		if err != nil {
			log.Error("jkd services", "err", err)
			return err
		}
		o.Runner, o.Project, o.Journal, o.StatusExtra, o.History, o.Packs = sv.Runner, sv.Project, sv.Journal, sv.StatusExtra, sv.History, sv.Packs
		o.Deps, o.Ops = sv.Deps, sv.Ops
		o.Projects, o.Ide = sv.Projects, sv.Ide
		o.Secrets = sv.Secrets
		maintain = sv.Maintain
		atIdle = sv.AtIdle
		updateNow, updateOff = sv.UpdateNow, sv.UpdateOff
		o.Holds = sv.Holds
		if sv.Close != nil {
			defer sv.Close()
		}
	}
	// The front serves, and so may ask for the status, before o.Front returns it.
	var front atomic.Pointer[Front]
	extra, holds := o.StatusExtra, o.Holds
	d, err := New(Config{
		Listener: ln, Version: o.Version, BuildID: o.BuildID, Packs: o.Packs,
		Runner: o.Runner, Project: o.Project, Deps: o.Deps, Ops: o.Ops, Projects: o.Projects, Ide: o.Ide, Journal: o.Journal, Secrets: o.Secrets, History: o.History,
		StatusExtra: func(r *protocol.StatusResult) {
			if extra != nil {
				extra(r)
			}
			if f := front.Load(); f != nil {
				(*f).Status(r)
			}
		},
		Holds: func() []string {
			var held []string
			if holds != nil {
				held = holds()
			}
			if f := front.Load(); f != nil {
				held = append(held, (*f).Holds()...)
			}
			return held
		},
		IdleTimeout: o.IdleTimeout, Maintain: maintain, MaintainAfter: o.MaintainAfter, AtIdle: atIdle,
		UpdateNow: updateNow, UpdateOff: updateOff,
		Logger: log, LogPath: paths.Log,
	})
	if err != nil {
		return err
	}
	if o.Front != nil {
		f, err := o.Front(d, log)
		if err != nil {
			// The socket still serves; the surfaces beside it say why they are missing.
			log.Error("jkd front", "err", err)
		} else if f != nil {
			front.Store(&f)
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = f.Close(ctx)
			}()
		}
	}

	grace := o.SignalGrace
	if grace <= 0 {
		grace = 10 * time.Second
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	if hup := hangup(); hup != nil {
		signal.Ignore(hup)
	}
	go func() {
		n := 0
		for {
			select {
			case s := <-sigs:
				n++
				if n == 1 {
					log.Info("signal; draining", "signal", s.String(), "grace", grace.String())
					d.Shutdown(ModeDrain, grace)
				} else {
					log.Warn("second signal; stopping now", "signal", s.String())
					d.Shutdown(ModeNow, 0)
				}
			case <-d.Done():
				return
			}
		}
	}()
	return d.Serve(ctx)
}

// rollingLog is the daemon's log file, rolled to <path>.1 whenever it passes logRollBytes, not
// only at start: a daemon that runs for weeks would otherwise grow it without bound. When this
// process's stdout and stderr are the log (as jk starts jkd), they follow it to the new file.
type rollingLog struct {
	mu    sync.Mutex
	path  string
	f     *os.File
	size  int64
	stdio bool // stdout and stderr write to the log
}

// newRollingLog opens the log at path for appending, owner-only, rolled first when it is large.
func newRollingLog(path string) (*rollingLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("daemon: log: %w", err)
	}
	l := &rollingLog{path: path, f: f}
	if fi, err := f.Stat(); err == nil {
		l.size = fi.Size()
		// Before it is rolled: after, the standard streams are the old file's.
		if so, err := os.Stdout.Stat(); err == nil && os.SameFile(fi, so) {
			l.stdio = true
		}
	}
	if l.size > logRollBytes {
		l.roll()
	}
	return l, nil
}

func (l *rollingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(p)) > logRollBytes {
		l.roll()
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// roll moves the log to <path>.1 and starts a new one; on any failure it keeps writing where it was.
func (l *rollingLog) roll() {
	l.f.Close()
	_ = os.Rename(l.path, l.path+".1")
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		if f, err = os.OpenFile(l.path+".1", os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			return
		}
	}
	l.f, l.size = f, 0
	if l.stdio {
		redirectStdio(f)
	}
}

func (l *rollingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

// teeHandler writes each record to both handlers.
type teeHandler struct{ a, b slog.Handler }

func (t teeHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return t.a.Enabled(ctx, l) || t.b.Enabled(ctx, l)
}

func (t teeHandler) Handle(ctx context.Context, r slog.Record) error {
	return errors.Join(t.a.Handle(ctx, r.Clone()), t.b.Handle(ctx, r))
}

func (t teeHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return teeHandler{t.a.WithAttrs(as), t.b.WithAttrs(as)}
}

func (t teeHandler) WithGroup(name string) slog.Handler {
	return teeHandler{t.a.WithGroup(name), t.b.WithGroup(name)}
}
