package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/devloop"
	"jumpkick.build/jk/internal/fswatch"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// jk watch build|test|run: run the verb, then again whenever a file of the workspace changes. A
// change while a job runs cancels it and starts over; changes are gathered until the tree has
// been quiet for the debounce. watch run builds, starts the program, and on a change stops it,
// builds and starts it again. The watcher polls file stamps (internal/fswatch).

const (
	defaultDebounce = 150 * time.Millisecond
	programGrace    = 2 * time.Second
)

func (c *client) watchCommand() *args.Command {
	debounce := args.Value("<MS>", "Quiet time after a change before running (default 150)", "--debounce-ms").Validate(func(v string) string {
		if n, err := strconv.Atoi(v); err != nil || n < 0 || n > 60000 {
			return "--debounce-ms takes 0 to 60000"
		}
		return ""
	})
	sub := func(verb, title, help string) *args.Command {
		cmd := c.jobCommand(verb, title, help)
		cmd.Options = append(cmd.Options, debounce)
		cmd.Run = func(ctx context.Context, inv *args.Invocation) int { return c.watch(ctx, inv, verb, title) }
		return cmd
	}
	build := sub("build", "Build", "Build, and build again on every change (skips tests: -S is implied)")
	return &args.Command{
		Name: "watch", Help: "Build, test or run, and again on every change (cancels a run in flight)",
		Subcommands: []*args.Command{
			build,
			sub("test", "Test", "Test, and test again on every change"),
			sub("run", "Run", "Build and start the program; on a change stop it, build and start it again"),
		},
		Default: build,
	}
}

// watchLoop runs once, then again on each settled change; a change while a run is in flight
// cancels it. It returns when stop is closed or a run says the user interrupted it.
type watchLoop struct {
	w        fswatch.Watcher
	debounce time.Duration
	// run runs the verb once under ctx (cancelled by a change); interrupted says the user
	// stopped it.
	run    func(ctx context.Context) (code int, interrupted bool)
	note   func(string)
	stop   <-chan struct{}
	verb   string
	inPass func() // test hook: a pass began
}

func (l *watchLoop) loop(ctx context.Context) int {
	ctx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	go func() {
		select {
		case <-l.stop:
			cancelAll()
		case <-ctx.Done():
		}
	}()
	first := true
	for {
		runCtx, cancelRun := context.WithCancel(ctx)
		type result struct {
			code        int
			interrupted bool
		}
		done := make(chan result, 1)
		if l.inPass != nil {
			l.inPass()
		}
		go func() {
			code, intr := l.run(runCtx)
			done <- result{code, intr}
		}()
		// While it runs, a change cancels it.
		wctx, cancelWatch := context.WithCancel(ctx)
		changes := make(chan []string, 1) // what the wait found; empty when it ended with nothing
		go func() {
			ch, _ := l.w.Wait(wctx)
			changes <- ch
		}()
		var changed []string
		select {
		case r := <-done:
			cancelWatch()
			if r.interrupted || ctx.Err() != nil {
				cancelRun()
				return r.code
			}
			if first && r.code != 0 {
				l.note(fmt.Sprintf("initial %s failed; watching anyway", l.verb))
			}
			l.note(fmt.Sprintf("watching: %s again when a file changes (Ctrl-C stops)", l.verb))
			// The wait begun with the run ends before the next begins: a change it caught as the
			// run ended counts, and one goroutine uses the watcher at a time.
			changed = <-changes
			if len(changed) == 0 {
				ch, err := l.w.Wait(ctx)
				if err != nil {
					cancelRun()
					return l.stopped(ctx, err, r.code)
				}
				changed = ch
			}
		case ch := <-changes:
			cancelWatch()
			if len(ch) == 0 { // the watcher failed: the run ends as it will, and the next wait says why
				r := <-done
				cancelRun()
				if r.interrupted || ctx.Err() != nil {
					return r.code
				}
				_, err := l.w.Wait(ctx)
				return l.stopped(ctx, err, r.code)
			}
			l.note(fmt.Sprintf("%s changed: cancelling the %s in flight", fswatch.Describe(ch), l.verb))
			cancelRun()
			<-done
			changed = ch
		case <-ctx.Done():
			cancelWatch()
			cancelRun()
			<-done
			return tui.ExitInterrupted
		}
		cancelRun()
		first = false
		all, err := fswatch.Settle(ctx, l.w, changed, l.debounce, 0)
		if err != nil {
			return l.stopped(ctx, err, tui.ExitInterrupted)
		}
		l.note(fswatch.Describe(all) + " changed: running " + l.verb)
	}
}

// stopped is the exit of a loop whose watcher ended with err: code when the user stopped it, else a
// failure that says why.
func (l *watchLoop) stopped(ctx context.Context, err error, code int) int {
	if ctx.Err() != nil || err == nil {
		return code
	}
	l.note("watching stopped: " + err.Error())
	return tui.ExitFailure
}

func (c *client) watch(ctx context.Context, inv *args.Invocation, verb, title string) int {
	d := c.decide(inv, true)
	con := c.console(d)
	dir, err := c.jobDir(inv)
	if err != nil {
		defer con.Close()
		return c.fail(con, "Watch", err.Error())
	}
	root, projects := c.watchRoot(ctx, dir)
	debounce := defaultDebounce
	if v, ok := inv.Value("debounce-ms"); ok {
		n, _ := strconv.Atoi(v)
		debounce = time.Duration(n) * time.Millisecond
	}
	if verb == "build" {
		c.skipTests = true
	}
	note := func(s string) {
		con.Err(con.ErrTheme().Dim("jk watch: " + s))
	}
	stop := make(chan struct{})
	var stopOnce func()
	{
		closed := false
		stopOnce = func() {
			if !closed {
				closed = true
				close(stop)
			}
		}
	}
	prog := &watchedProgram{note: note}
	defer prog.stop()
	poller := fswatch.NewPoller(root, fswatch.DefaultInterval, projects...)
	home := c.jkHome()
	poller.Own = func(path string) bool { return ownwrite.Mine(home, path) } // jkd's own writes: the lock, the wiring
	l := &watchLoop{w: poller, debounce: debounce, note: note, stop: stop, verb: verb,
		run: func(ctx context.Context) (int, bool) {
			prog.stop()
			restore := c.handleSignals(func(os.Signal) { stopOnce() })
			defer restore()
			code := c.runJob(ctx, inv, verb, title)
			if code == tui.ExitInterrupted && ctx.Err() == nil {
				return code, true
			}
			if verb == "run" && code == tui.ExitOK && c.program != nil && ctx.Err() == nil {
				argv := append(append([]string{}, c.program.Argv...), inv.Positionals()...)
				if err := prog.start(c.program.Program, argv, programEnv(argv, nil), c.stdout, c.stderr); err != nil {
					note("start " + c.program.Program + ": " + err.Error())
					return tui.ExitFailure, false
				}
			}
			return code, false
		}}
	restore := c.handleSignals(func(os.Signal) { stopOnce() })
	defer restore()
	con.Close()
	return l.loop(ctx)
}

// watchedProgram is the program jk watch run keeps running: one at a time, its whole process tree
// stopped before the next starts (a wrapper's server would hold the port).
type watchedProgram struct {
	note func(string)
	p    devloop.Process
	// stopping is closed as stop begins: an exit after it is not the program's own.
	stopping chan struct{}
	noted    chan struct{} // the goroutine that says an exit has ended
}

func (w *watchedProgram) start(name string, argv, env []string, out, errOut io.Writer) error {
	var mu sync.Mutex // the two streams may be one terminal or one buffer
	p, err := devloop.ProcLauncher(devloop.ProcSpec{Argv: argv, Env: env, Label: name, Out: func(stream, line string) {
		mu.Lock()
		defer mu.Unlock()
		to := out
		if stream == "stderr" {
			to = errOut
		}
		_, _ = fmt.Fprintln(to, line)
	}})
	if err != nil {
		return err
	}
	w.p, w.stopping, w.noted = p, make(chan struct{}), make(chan struct{})
	w.note(fmt.Sprintf("started %s (pid %d)", name, p.PID()))
	go func(stopping, noted chan struct{}) {
		defer close(noted)
		<-p.Done()
		select {
		case <-stopping:
		default:
			w.note(fmt.Sprintf("%s exited (%d); it starts again after the next change", name, p.ExitCode()))
		}
	}(w.stopping, w.noted)
	return nil
}

func (w *watchedProgram) stop() {
	if w.p == nil {
		return
	}
	close(w.stopping)
	w.p.Stop(programGrace)
	<-w.noted
	w.p = nil
}

// watchRoot is the workspace root holding dir (the daemon's answer), else dir, and the names of the
// files that mark a project's directory in it.
func (c *client) watchRoot(ctx context.Context, dir string) (string, []string) {
	only := []string{workspace.ManifestName}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return dir, only
	}
	defer conn.Close()
	var info protocol.ProjectInfo
	if err := conn.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: dir}, &info); err != nil || info.WorkspaceRoot == "" {
		return dir, only
	}
	return info.WorkspaceRoot, info.ProjectFiles
}
