package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/minenv"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/workspace"
)

// The daemon's own roles of the jk executable, the words of `jk daemon <role>` that cmd/jk hands
// to the daemon (internal/daemoncmd) before anything of the client runs.
const (
	DaemonCommand    = "daemon"      // the verb group
	DaemonRun        = "run"         // the daemon, in the foreground of its process
	DaemonSupervise  = "supervise"   // the daemon as a child, started again when it fails
	DaemonGraphParse = "graph-parse" // the graph service's parse helper
)

// DaemonExe is the executable Dial spawns the daemon with: explicit, else the running one, links
// resolved.
func DaemonExe(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("transport: locating jk: %w", err)
	}
	if r, err := osfile.EvalLinks(self); err == nil {
		self = r
	}
	return besideJkx(self), nil
}

// ServiceExe is DaemonExe for what outlives this process, a service's definition: the running
// executable by the path it was started with, no link resolved. A link a person keeps to jk
// stays as they made it. Windows' 8.3 short names are spelled out.
func ServiceExe(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("transport: locating jk: %w", err)
	}
	return besideJkx(osfile.LongPath(self)), nil
}

// besideJkx is jk beside exe when exe is jkx (Windows' hard link, or a copy, which no link
// resolves): run as jkx the executable is jk tool run and never a daemon.
func besideJkx(exe string) string {
	base := filepath.Base(exe)
	ext := filepath.Ext(base)
	if !strings.EqualFold(strings.TrimSuffix(base, ext), "jkx") {
		return exe
	}
	jk := filepath.Join(filepath.Dir(exe), "jk"+ext)
	if _, err := os.Stat(jk); err != nil {
		return exe
	}
	return jk
}

// DaemonArgs are the arguments of DaemonExe that run the daemon for the home: `jk daemon run`, in
// the foreground of its process (a service manager runs it the same way).
func DaemonArgs(home string) []string {
	return []string{DaemonCommand, DaemonRun, "--home", Paths(home).Home}
}

// SuperviseArgs are DaemonArgs with the daemon under a supervisor (`jk daemon supervise`), for a
// service manager that restarts nothing by itself.
func SuperviseArgs(home string) []string {
	return []string{DaemonCommand, DaemonSupervise, "--home", Paths(home).Home}
}

// DaemonEnv is the environment a client starts jkd with, from the client's own: the minimal one
// (internal/minenv), the transport both sides agree on, and the absolute home.
func DaemonEnv(environ []string, home string) []string {
	env := daemonEnv(environ, resolveTransport(""))
	return append(env, EnvHome+"="+Paths(home).Home)
}

// daemonEnv: jkd runs with a minimal environment: each job brings its client's, and nothing of
// the first client's shell (its tool flags, its secrets) may reach later jobs or the pack hosts.
// Nor may its settings of one command (workspace.CommandVar: JK_OFFLINE=1 jk build) or its proxies
// (netproxy; one's URL may hold a password, which a service would keep on disk), which each
// command sends for itself: they would decide for every later one that sends no environment, and
// a service would keep them for good. What jkd has of them was given to it on purpose: a line added
// to its unit, or the shell of a `jk daemon run`.
func daemonEnv(environ []string, kind string) []string {
	env := slices.DeleteFunc(netproxy.Without(minenv.Of(environ)), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return workspace.CommandVar(name)
	})
	return append(env, EnvTransport+"="+kind)
}

// startAndWait asks o.Start (when set) to start the daemon some other way and waits as long as it
// says for the endpoint; when Start declines, fails, or the endpoint stays silent that long, it
// spawns a detached jkd and waits for that. The election keeps one daemon either way. The child it
// spawned, if any, is returned for Dial to dismiss once it knows who answered.
func startAndWait(ctx context.Context, o DialOptions, p DaemonPaths, kind string) (*child, error) {
	if o.Start != nil {
		if wait, err := o.Start(ctx); err == nil && wait > 0 {
			if err := waitReady(ctx, p, kind, nil, -1, wait); err == nil || ctx.Err() != nil {
				return nil, err
			}
		}
	}
	return spawnAndWait(ctx, o, p, kind)
}

// spawnAndWait starts a detached daemon for the home and waits until its endpoint accepts. The
// endpoint may be another spawn's (a concurrent client's child won the election): the child is
// returned for Dial to dismiss.
func spawnAndWait(ctx context.Context, o DialOptions, p DaemonPaths, kind string) (*child, error) {
	exe, err := DaemonExe(o.Exe)
	if err != nil {
		return nil, err
	}
	if err := ensureHome(p.Home); err != nil {
		return nil, fmt.Errorf("transport: the jk home %s: %w", p.Home, err)
	}
	if err := ensurePrivateDir(p.Dir); err != nil {
		return nil, fmt.Errorf("transport: daemon directory: %w", err)
	}
	logf, err := os.OpenFile(p.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("transport: daemon log: %w", err)
	}
	_ = restrictFile(p.Log)
	logStart, _ := logf.Seek(0, 2)
	cmd := proc.Command(exe, append(DaemonArgs(p.Home), o.SpawnArgs...)...)
	cmd.Env = daemonEnv(os.Environ(), kind)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.Dir = p.Dir
	proc.Detach(cmd)
	if err := withoutStrays(cmd.Start); err != nil {
		logf.Close()
		return nil, fmt.Errorf("transport: starting %s: %w", exe, err)
	}
	logf.Close() // the child has its own handle
	exited := make(chan error, 1)
	done := make(chan struct{})
	go func() { exited <- cmd.Wait(); close(done) }()
	c := &child{proc: cmd.Process, done: done}
	return c, waitReady(ctx, p, kind, exited, logStart, o.ReadyTimeout)
}

// child is a jkd this client spawned.
type child struct {
	proc *os.Process
	done <-chan struct{} // closed once it has exited and been reaped
}

// dismissWithin bounds how long Dial waits for a dismissed child to be reaped.
const dismissWithin = 5 * time.Second

// dismiss stops the child unless it is the daemon that answered (pid): a child that lost the
// election exits by itself once it gets there, but one still starting when the winner answered (an
// exec slowed by a first-run code check on macOS) reaches the election later and, should the
// winner have stopped meanwhile, wins it and serves a home its client no longer uses. It is
// killed and reaped, so no process this Dial spawned outlives it unless it is the daemon.
func (c *child) dismiss(pid int) {
	if c == nil || c.proc.Pid == pid {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	_ = c.proc.Kill()
	select {
	case <-c.done:
	case <-time.After(dismissWithin):
	}
}

// startingCap is how long a spawned jkd that is still running may take to accept, past the
// ready timeout.
var startingCap = 2 * time.Minute

// waitReady polls until the endpoint accepts or timeout passes, failing early when exited (the
// spawned child; nil when a service manager started it) reports a non-zero exit. A spawned child
// still running at the timeout is waited for up to startingCap.
func waitReady(ctx context.Context, p DaemonPaths, kind string, exited <-chan error, logStart int64, timeout time.Duration) error {
	if logStart < 0 {
		logStart = 0
		if fi, err := os.Stat(p.Log); err == nil {
			logStart = fi.Size()
		}
	}
	deadline := time.Now().Add(timeout)
	wait := time.Millisecond
	childDone := false
	for {
		c, err := rawConnect(ctx, p, kind)
		if err == nil {
			c.Close()
			return nil
		}
		if !errors.Is(err, errNoAnswer) {
			return err
		}
		if !childDone && exited != nil {
			select {
			case werr := <-exited:
				childDone = true
				if werr != nil {
					return fmt.Errorf("transport: jkd exited before it was ready (%v)%s", werr, logTail(p.Log, logStart))
				}
				// Exit 0: it lost the election to a concurrent spawn; the winner will answer.
			default:
			}
		}
		if now := time.Now(); now.After(deadline) {
			// A child of ours that is still running is still starting (a loaded machine can take
			// longer than the deadline): it is waited for up to startingCap in all.
			if exited == nil || childDone || now.After(deadline.Add(-timeout).Add(max(startingCap, timeout))) {
				return fmt.Errorf("transport: jkd did not become ready within %s%s", time.Since(deadline.Add(-timeout)).Round(time.Second), logTail(p.Log, logStart))
			}
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
		if wait < 20*time.Millisecond {
			wait = wait * 3 / 2
		}
	}
}

// logTail is what the log gained since offset, at most its last 20 lines, for an error message.
func logTail(path string, offset int64) string {
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) <= offset {
		return ""
	}
	b = bytes.TrimSpace(b[offset:])
	lines := bytes.Split(b, []byte("\n"))
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return "; log " + path + ":\n" + string(bytes.Join(lines, []byte("\n")))
}
