package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"jumpkick.build/jk/internal/minenv"
)

// DaemonExe is the jkd executable Dial spawns: explicit, else $JK_DAEMON_EXE, else jkd beside the
// running executable.
func DaemonExe(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if e := os.Getenv(EnvDaemonExe); e != "" {
		return e, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("transport: locating jkd: %w", err)
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	name := "jkd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(self), name), nil
}

// DaemonArgs are the arguments a client starts jkd with for the home: the daemon itself, in the
// foreground of its process (a service manager runs it the same way).
func DaemonArgs(home string) []string {
	return []string{"--home", Paths(home).Home, "--foreground"}
}

// DaemonEnv is the environment a client starts jkd with, from the client's own: the minimal one
// (internal/minenv), the transport both sides agree on, and the absolute home.
func DaemonEnv(environ []string, home string) []string {
	env := daemonEnv(environ, resolveTransport(""))
	return append(env, EnvHome+"="+Paths(home).Home)
}

// daemonEnv: jkd runs with a minimal environment: each job brings its client's, and nothing of
// the first client's shell (its tool flags, its secrets) may reach later jobs or the pack hosts.
func daemonEnv(environ []string, kind string) []string {
	return append(minenv.Of(environ), EnvTransport+"="+kind)
}

// startAndWait asks o.Start (when set) to start the daemon some other way and waits as long as it
// says for the endpoint; when Start declines, fails, or the endpoint stays silent that long, it
// spawns a detached jkd and waits for that. The election keeps one daemon either way.
func startAndWait(ctx context.Context, o DialOptions, p DaemonPaths, kind string) error {
	if o.Start != nil {
		if wait, err := o.Start(ctx); err == nil && wait > 0 {
			if err := waitReady(ctx, p, kind, nil, -1, wait); err == nil || ctx.Err() != nil {
				return err
			}
		}
	}
	return spawnAndWait(ctx, o, p, kind)
}

// spawnAndWait starts a detached daemon for the home and waits until its endpoint accepts.
func spawnAndWait(ctx context.Context, o DialOptions, p DaemonPaths, kind string) error {
	exe, err := DaemonExe(o.Exe)
	if err != nil {
		return err
	}
	if err := ensurePrivateDir(p.Dir); err != nil {
		return fmt.Errorf("transport: daemon directory: %w", err)
	}
	logf, err := os.OpenFile(p.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("transport: daemon log: %w", err)
	}
	logStart, _ := logf.Seek(0, 2)
	cmd := exec.Command(exe, append(DaemonArgs(p.Home), o.SpawnArgs...)...)
	cmd.Env = daemonEnv(os.Environ(), kind)
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.Dir = p.Dir
	detach(cmd)
	if err := withoutStrays(cmd.Start); err != nil {
		logf.Close()
		return fmt.Errorf("transport: starting %s: %w", exe, err)
	}
	logf.Close() // the child has its own handle
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	return waitReady(ctx, p, kind, exited, logStart, o.ReadyTimeout)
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
