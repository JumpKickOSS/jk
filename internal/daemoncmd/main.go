// Package daemoncmd is jkd, the JumpKick daemon (everything no language owns), as the roles of
// the one jk executable under `jk daemon`:
//
//	jk daemon run [--home DIR] [--idle-timeout D] [--no-http] [--http-addr HOST:PORT] [--packs DIRS] [--memory-limit auto|off|SIZE]
//	jk daemon supervise <the arguments of jk daemon run>
//	jk daemon graph-parse [HOME]
//
// `jk daemon run` is the daemon, in the foreground of its process: what a client spawns (with
// --home) and what a service manager runs. When a daemon already serves the home it says so and
// exits 0. `jk daemon supervise` runs it as its child and starts it again when it fails (the Task
// Scheduler unit; supervise.go). `jk daemon graph-parse` is the graph service's parse helper.
// cmd/jk hands these to Main before anything of the client runs; `jk daemon start` is how a person
// starts a detached daemon.
//
// Beside its socket the daemon serves HTTP on loopback (the REST API, the dashboard and MCP at
// /mcp, behind a bearer token kept owner-only in <home>/daemon/jkd.http-token); --no-http turns
// that off and --http-addr picks the address. Both override the [daemon] table of
// <home>/config.toml (see internal/front).
//
// Language packs other than Go are loaded from <dir>/<pack>/pack.json under --packs (a path
// list), then $JK_PACKS (a path list: how a development tree's packs reach a daemon a client
// spawned), then the packs of the release this jk came from (packs/ beside its bin/ directory),
// then <home>/packs; a pack found twice is taken from the first.
//
// The daemon runs with a soft memory limit (see memlimit.go): GOMEMLIMIT if set, else
// --memory-limit, else a sixteenth of the host's memory within 768 MiB..2 GiB.
package daemoncmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"jumpkick.build/jk/protocol"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/front"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
)

// defaultIdleTimeout is how long the daemon stays once no client is connected, no job runs and
// it holds nothing a successor could not read back from disk (daemon.Config.Holds: pack hosts,
// workers, graphs in memory, open HTTP requests). A new daemon starts in tens of milliseconds
// and plans from what the last one kept (internal/pack), so staying longer buys nothing.
const defaultIdleTimeout = 10 * time.Minute

// IsRole reports whether role, the word after `jk daemon`, is one of the daemon's own: run,
// supervise or graph-parse.
func IsRole(role string) bool {
	switch role {
	case transport.DaemonRun, transport.DaemonSupervise, transport.DaemonGraphParse:
		return true
	}
	return false
}

// Main is `jk daemon <role> <args>` for a role IsRole accepts, by the jk of version; its exit
// code.
func Main(role string, args []string, version string) int {
	// First: a descriptor inherited from whatever started the daemon (a flock wrapper's lock, a
	// CI step's pipe) would stay open for as long as it runs.
	transport.CloseInheritedFiles()
	phases.SetWho("jkd")
	proc.OwnConsoles() // what it starts is on no console it shares, and opens no window (Windows)
	switch role {
	case transport.DaemonSupervise:
		return supervise(args, os.Stderr)
	case transport.DaemonGraphParse:
		return graphParse(args, os.Stdout, os.Stderr)
	}
	return run(args, version, os.Stderr)
}

// graphParse is `jk daemon graph-parse HOME`, the graph service's parse helper
// (graphsvc.Config.ParseCommand): a first index's parsing in a process of its own, whose memory
// goes back when it exits. Its argument is the daemon's home, where the harnesses keep their
// caches.
func graphParse(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(stderr, "jk daemon graph-parse: want one argument, the daemon's home")
		return 2
	}
	h := args[0]
	if err := graphsvc.ServeParse(os.Stdin, stdout, graphExtractors(h)); err != nil {
		fmt.Fprintln(stderr, "jk daemon graph-parse:", err)
		return 1
	}
	return 0
}

// run is `jk daemon run`: the daemon, in this process.
func run(args []string, version string, stderr io.Writer) int {
	fs := flag.NewFlagSet("jk daemon run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	home := fs.String("home", "", "the jk home (default $JK_HOME, else ~/.jk)")
	idle := fs.Duration("idle-timeout", defaultIdleTimeout, "stop after this long with no clients, no jobs and nothing held: hosts, workers, graphs, HTTP requests (0: never)")
	noHTTP := fs.Bool("no-http", false, "serve no HTTP: no REST API, dashboard or MCP over HTTP")
	httpAddr := fs.String("http-addr", "", "serve HTTP on this loopback host:port (default: the last port, else any)")
	packs := fs.String("packs", "", "directories holding language packs (a path list), searched before $JK_PACKS and <home>/packs")
	updatesOff := fs.String("updates-off", "", "the setting of the client that started this daemon which turns the background update off (CI=true, JK_AUTO_UPDATE=0): held for the daemon's life")
	memLimit := fs.String("memory-limit", "auto", "the daemon's soft memory limit: auto (a sixteenth of the host's memory, 768 MiB..2 GiB), off, or a size such as 1.5GiB; GOMEMLIMIT wins")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "jkd: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if refuseStart {
		fmt.Fprintln(stderr, "jkd: built to refuse to start (a test release)")
		return 1
	}
	if *packs != "" {
		var abs []string
		for _, d := range filepath.SplitList(*packs) {
			if a, err := filepath.Abs(d); err == nil && d != "" {
				abs = append(abs, a)
			}
		}
		*packs = strings.Join(abs, string(os.PathListSeparator))
	}
	limit, limitWhy, err := memoryLimit(os.Getenv, *memLimit, proc.ReadHostMemory().Total)
	if err != nil {
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 2
	}
	maintainAfter, err := maintainAfter(os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 2
	}
	// The home by its real path, as its clients name it (transport.Paths): every path jkd
	// reports under it (a run's transcript, an output tree) is real, as a workspace's are.
	h, err := settleHome(*home)
	if err != nil {
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 2
	}

	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
	graphBase := graphMemoryBase(limit, proc.ReadHostMemory().Total)
	var pl *pipeline.Pipeline
	var up *updates
	err = daemon.Main(context.Background(), daemon.Options{
		Home: h, Version: version, BuildID: buildID(), IdleTimeout: *idle, MaintainAfter: maintainAfter,
		Services: func(log *slog.Logger) (daemon.Services, error) {
			var err error
			startDiagnostics(log, h)
			paths := transport.Paths(h)
			// Children a killed predecessor left running are stopped before this daemon starts
			// its own; this daemon's are recorded for its successor in turn.
			if n, err := proc.TrackChildren(paths.Children, paths.Alive); err != nil {
				log.Warn("child registry", "err", err)
			} else if n > 0 {
				log.Warn("stopped process groups a dead jkd left running", "groups", n)
			}
			if limit > 0 {
				log.Info("soft memory limit", "mib", limit>>20, "from", limitWhy)
			} else {
				log.Info("soft memory limit", "from", limitWhy)
			}
			dirs := withReleasePacks(pipeline.PackDirs(h, os.Getenv), h, version)
			if *packs != "" {
				dirs = append(filepath.SplitList(*packs), dirs...)
			}
			// Hosts, workers and exec actions go where the kernel takes them first under memory
			// pressure, inside a capped cgroup where this host delegates one.
			contain := proc.InstallContainment(func(s string) { log.Info(s) })
			log.Info("containment", "mode", contain.Report().String())
			pl, err = pipeline.New(pipeline.Config{Home: h, Version: version, Logger: log, Packs: dirs,
				Containment: contain, HeapLimit: limit, InProcess: builtinPacks(version)})
			if err != nil {
				return daemon.Services{}, err
			}
			var noUpdate string
			up, noUpdate = newUpdates(h, version, log)
			var atIdle func() bool
			var updateNow func(context.Context, protocol.UpdateParams) protocol.UpdateResult
			if up != nil {
				up.startedOff = *updatesOff
				up.start()
				atIdle, updateNow = up.atIdle, up.updateNow
			}
			return daemon.Services{
				AtIdle: atIdle, UpdateNow: updateNow, UpdateOff: noUpdate,
				Runner: pl, Project: pl, Deps: pl, Ops: pl, Projects: pl, Ide: pl, Journal: pl, Secrets: pl.Secrets, StatusExtra: func(r *protocol.StatusResult) {
					pl.Status(r)
					if up != nil {
						r.Updates = up.inForce()
					} else {
						r.Updates = "off for this daemon (" + noUpdate + ")"
					}
				}, Holds: pl.Holds, Packs: pl.Packs(),
				History: &daemon.JournalHistory{J: pl.Journal(), Root: pl.Root, Policy: pl.QuarantinePolicy},
				Maintain: func(ctx context.Context) {
					rep, err := pl.Maintain(ctx, false)
					switch {
					case err != nil && ctx.Err() != nil:
						log.Info("cache retention yielded to a job", "tookMs", rep.Took.Milliseconds())
					case err != nil:
						log.Warn("cache retention", "err", err)
					case rep.Ran:
						a := rep.Actions
						log.Info("cache retention", "why", rep.Why, "tookMs", rep.Took.Milliseconds(),
							"records", a.DeletedRecords, "blobs", a.DeletedBlobs+a.SweptBlobs,
							"freedMiB", rep.FreedBytes>>20, "cacheMiB", rep.CacheBytes>>20,
							"limitMiB", rep.Limit.Bytes>>20, "targetMiB", rep.Target>>20, "limitFrom", rep.Limit.From,
							"goEntries", rep.GoTrimmed, "packages", rep.Packages, "images", rep.Images, "gitSources", rep.GitSources, "toolchains", rep.Toolchains,
							"temps", a.SweptTemps, "tiers", rep.Tiers, "unmanaged", rep.Unmanaged)
					}
					returnFreed(ctx, log)
				},
				Close: func() {
					if up != nil {
						up.stop()
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = pl.Close(ctx)
					proc.StopTracking()
				},
			}, nil
		},
		Front: func(d *daemon.Daemon, log *slog.Logger) (daemon.Front, error) {
			if up != nil {
				up.daemon.Store(d)
			}
			st, problem := front.ReadSettings(h, os.Getenv)
			if problem != nil {
				log.Warn("daemon settings", "err", problem)
			}
			if *noHTTP {
				st.Disabled = true
			}
			if *httpAddr != "" {
				st.Addr = *httpAddr
			}
			cfg := front.Config{Home: h, Daemon: d, Settings: st, Logger: log, StateDir: h, GraphExtractors: graphExtractors(h), MemoryLimit: graphBase}
			if exe, err := os.Executable(); err == nil {
				cfg.GraphParse = []string{exe, transport.DaemonCommand, transport.DaemonGraphParse, h}
			}
			if pl != nil {
				cfg.Pipeline = pl
				cfg.GraphSource, cfg.GraphStore = pl.GraphSource(), pl.Store()
			}
			return front.Start(cfg)
		},
	})
	switch {
	case errors.Is(err, daemon.ErrAlreadyRunning):
		p := transport.Paths(h)
		fmt.Fprintf(stderr, "jkd: another jkd already serves %s (pid %d)\n", p.Home, transport.ReadPID(p))
		return 0
	case err != nil:
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 1
	}
	return 0
}

// settleHome is the daemon's home by its real path: named (--home), else its environment's. It
// leaves both homes in this process's environment, which every pack host and worker starts in
// (minenv): JK_HOME, the home this daemon serves whatever named it, and the user's home. None of
// them then works out a home of its own.
func settleHome(named string) (string, error) {
	if named == "" {
		var err error
		if named, err = transport.DefaultHome(); err != nil {
			return "", err
		}
	}
	h := transport.Paths(named).Home
	if err := os.Setenv(transport.EnvHome, h); err != nil {
		return "", err
	}
	if err := transport.SettleUserHome(h); err != nil {
		return "", err
	}
	if u, err := os.UserHomeDir(); err == nil && u == filepath.Join(h, transport.StandInUserHome) {
		if err := os.MkdirAll(u, 0o700); err != nil {
			return "", err
		}
	}
	return h, nil
}

// buildID is the VCS revision the binary was built from, when recorded.
func buildID() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	rev, dirty := "", false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	if rev != "" && dirty {
		rev += "+dirty"
	}
	return rev
}

// maintainAfterEnv is the quiet after the last job before the daemon's idle pass (cache
// retention, the heap returned to the system) as a Go duration; unset, 10 s. Read from the
// environment, so a daemon a client spawns inherits it: a test that waits for the pass sets it
// short.
const maintainAfterEnv = "JKD_MAINTAIN_AFTER"

// maintainAfter is JKD_MAINTAIN_AFTER, zero (the daemon's default) when unset.
func maintainAfter(getenv func(string) string) (time.Duration, error) {
	v := strings.TrimSpace(getenv(maintainAfterEnv))
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s=%q: want a positive duration such as 500ms", maintainAfterEnv, v)
	}
	return d, nil
}
