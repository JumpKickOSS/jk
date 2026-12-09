// Command jkd is the JumpKick daemon: everything no language owns.
//
//	jkd [--home DIR] [--foreground] [--idle-timeout D] [--no-http] [--http-addr HOST:PORT] [--packs DIRS] [--memory-limit auto|off|SIZE] [--version]
//
// Without --foreground, jkd starts a detached daemon for the home (as jk does on first use), waits
// until it answers, prints its pid and exits. With --foreground it is the daemon. Either way, when
// a daemon already serves the home it says so and exits 0.
//
// Beside its socket the daemon serves HTTP on loopback (the REST API, the dashboard and MCP at
// /mcp, behind a bearer token kept owner-only in <home>/daemon/jkd.http-token); --no-http turns
// that off and --http-addr picks the address. Both override the [daemon] table of
// <home>/config.toml (see internal/front).
//
// Language packs other than Go are loaded from <dir>/<pack>/pack.json under --packs (a path
// list), then $JK_PACKS (a path list: how a development tree's packs reach a jkd a client
// spawned), then the packs of the release this jkd came from (packs/ beside its bin/ directory:
// how a package manager's install, which owns those files, reaches its packs), then
// <home>/packs; a pack found twice is taken from the first.
//
// The daemon runs with a soft memory limit (see memlimit.go): GOMEMLIMIT if set, else
// --memory-limit, else a sixteenth of the host's memory within 768 MiB..2 GiB.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// version is set at link time: -ldflags "-X main.version=1.2.3".
var version = "0.0.0-dev"

const defaultIdleTimeout = 3 * time.Hour

func main() {
	// First: a descriptor inherited from whatever started jkd (a flock wrapper's lock, a CI
	// step's pipe) would stay open for as long as the daemon runs.
	transport.CloseInheritedFiles()
	phases.SetWho("jkd")
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "graph-parse" {
		// The graph service's parse helper (graphsvc.Config.ParseCommand): a first index's
		// parsing in a process of its own, whose memory goes back when it exits.
		// Its argument is the daemon's home, where the harnesses keep their caches.
		h := transport.DefaultHome()
		if len(args) > 1 {
			h = args[1]
		}
		if err := graphsvc.ServeParse(os.Stdin, stdout, graphExtractors(h)); err != nil {
			fmt.Fprintln(stderr, "jkd graph-parse:", err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == service.SuperviseFlag {
		return supervise(args[1:], stderr)
	}
	fs := flag.NewFlagSet("jkd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	home := fs.String("home", "", "the jk home (default $JK_HOME, else ~/.jk)")
	foreground := fs.Bool("foreground", false, "run the daemon in this process")
	idle := fs.Duration("idle-timeout", defaultIdleTimeout, "stop after this long with no clients and no jobs (0: never)")
	showVersion := fs.Bool("version", false, "print the version and exit")
	noHTTP := fs.Bool("no-http", false, "serve no HTTP: no REST API, dashboard or MCP over HTTP")
	httpAddr := fs.String("http-addr", "", "serve HTTP on this loopback host:port (default: the last port, else any)")
	packs := fs.String("packs", "", "directories holding language packs (a path list), searched before $JK_PACKS and <home>/packs")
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
	if *packs != "" {
		var abs []string
		for _, d := range filepath.SplitList(*packs) {
			if a, err := filepath.Abs(d); err == nil && d != "" {
				abs = append(abs, a)
			}
		}
		*packs = strings.Join(abs, string(os.PathListSeparator))
	}
	if *showVersion {
		fmt.Fprintf(stdout, "jkd %s\n", version)
		return 0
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
	h := *home
	if h == "" {
		h = transport.DefaultHome()
	}

	if !*foreground {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "jkd: %v\n", err)
			return 1
		}
		var extra []string
		if *idle != defaultIdleTimeout {
			extra = []string{"--idle-timeout", idle.String()}
		}
		if *noHTTP {
			extra = append(extra, "--no-http")
		}
		if *httpAddr != "" {
			extra = append(extra, "--http-addr", *httpAddr)
		}
		if *packs != "" {
			extra = append(extra, "--packs", *packs)
		}
		if *memLimit != "auto" {
			extra = append(extra, "--memory-limit", *memLimit)
		}
		conn, hr, err := transport.Dial(context.Background(), transport.DialOptions{
			Home: h, Purpose: protocol.PurposeProbe, Spawn: true, Exe: exe, SpawnArgs: extra,
		})
		if err != nil {
			fmt.Fprintf(stderr, "jkd: %v\n", err)
			return 1
		}
		conn.Close()
		fmt.Fprintf(stdout, "jkd %s serving %s (pid %d)\n", hr.Version, transport.Paths(h).Home, hr.PID)
		return 0
	}

	if limit > 0 {
		debug.SetMemoryLimit(limit)
	}
	var pl *pipeline.Pipeline
	err = daemon.Main(context.Background(), daemon.Options{
		Home: h, Version: version, BuildID: buildID(), IdleTimeout: *idle, MaintainAfter: maintainAfter,
		Services: func(log *slog.Logger) (daemon.Services, error) {
			var err error
			startDiagnostics(log, h)
			// Children a killed predecessor left running are stopped before this daemon starts
			// its own; this daemon's are recorded for its successor in turn.
			if n, err := proc.TrackChildren(filepath.Join(transport.Paths(h).Dir, "children")); err != nil {
				log.Warn("child registry", "err", err)
			} else if n > 0 {
				log.Warn("stopped process groups a dead jkd left running", "groups", n)
			}
			if limit > 0 {
				log.Info("soft memory limit", "mib", limit>>20, "from", limitWhy)
			} else {
				log.Info("soft memory limit", "from", limitWhy)
			}
			dirs := withReleasePacks(pipeline.PackDirs(h, os.Getenv), filepath.Join(h, "packs"))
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
			return daemon.Services{
				Runner: pl, Project: pl, Deps: pl, Ops: pl, Projects: pl, Ide: pl, Journal: pl, Secrets: pl.Secrets, StatusExtra: pl.Status, Packs: pl.Packs(),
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
						log.Info("cache retention", "tookMs", rep.Took.Milliseconds(),
							"records", a.DeletedRecords, "blobs", a.DeletedBlobs+a.SweptBlobs,
							"freedMiB", (a.FreedBytes+a.SweptBytes)>>20, "actionMiB", a.FinalBytes>>20,
							"budgetMiB", rep.BudgetByte>>20, "goEntries", rep.GoTrimmed, "packages", rep.Packages,
							"temps", a.SweptTemps)
					}
					returnFreed(ctx, log)
				},
				Close: func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = pl.Close(ctx)
					proc.StopTracking()
				},
			}, nil
		},
		Front: func(d *daemon.Daemon, log *slog.Logger) (daemon.Front, error) {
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
			cfg := front.Config{Home: h, Daemon: d, Settings: st, Logger: log, StateDir: h, GraphExtractors: graphExtractors(h)}
			if exe, err := os.Executable(); err == nil {
				cfg.GraphParse = []string{exe, "graph-parse", h}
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
