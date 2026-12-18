package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/fswatch"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/tui"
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
		changes := make(chan []string, 1)
		go func() {
			if ch, err := l.w.Wait(wctx); err == nil {
				changes <- ch
			}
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
			// A change the watcher caught as the run ended is not lost.
			select {
			case ch := <-changes:
				changed = ch
			default:
				ch, err := l.w.Wait(ctx)
				if err != nil {
					cancelRun()
					return r.code
				}
				changed = ch
			}
		case ch := <-changes:
			cancelWatch()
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
			return tui.ExitInterrupted
		}
		l.note(fswatch.Describe(all) + " changed: running " + l.verb)
	}
}

func (c *client) watch(ctx context.Context, inv *args.Invocation, verb, title string) int {
	d := c.decide(inv, true)
	con := c.console(d)
	dir, err := c.jobDir(inv)
	if err != nil {
		defer con.Close()
		return c.fail(con, "Watch", err.Error())
	}
	root := c.watchRoot(ctx, dir)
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
	var prog *exec.Cmd
	stopProgram := func() {
		if prog != nil && prog.Process != nil {
			_ = prog.Process.Signal(os.Interrupt)
			done := make(chan struct{})
			go func() { _, _ = prog.Process.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(programGrace):
				_ = prog.Process.Kill()
				<-done
			}
		}
		prog = nil
	}
	defer stopProgram()
	poller := fswatch.NewPoller(root, fswatch.DefaultInterval)
	home := c.jkHome()
	poller.Own = func(path string) bool { return ownwrite.Mine(home, path) } // jkd's own writes: the lock, the wiring
	l := &watchLoop{w: poller, debounce: debounce, note: note, stop: stop, verb: verb,
		run: func(ctx context.Context) (int, bool) {
			stopProgram()
			restore := c.handleSignals(func(os.Signal) { stopOnce() })
			defer restore()
			code := c.runJob(ctx, inv, verb, title)
			if code == tui.ExitInterrupted && ctx.Err() == nil {
				return code, true
			}
			if verb == "run" && code == tui.ExitOK && c.program != nil && ctx.Err() == nil {
				argv := append(append([]string{}, c.program.Argv...), inv.Positionals()...)
				prog = proc.Command(argv[0], argv[1:]...)
				prog.Env = programEnv(nil)
				prog.Stdout, prog.Stderr = c.stdout, c.stderr
				if err := prog.Start(); err != nil {
					note("start " + c.program.Program + ": " + err.Error())
					prog = nil
					return tui.ExitFailure, false
				}
				note("started " + c.program.Program + " (pid " + strconv.Itoa(prog.Process.Pid) + ")")
			}
			return code, false
		}}
	restore := c.handleSignals(func(os.Signal) { stopOnce() })
	defer restore()
	con.Close()
	return l.loop(ctx)
}

// watchRoot is the workspace root holding dir (the daemon's answer), else dir.
func (c *client) watchRoot(ctx context.Context, dir string) string {
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return dir
	}
	defer conn.Close()
	var info protocol.ProjectInfo
	if err := conn.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: dir}, &info); err != nil || info.WorkspaceRoot == "" {
		return dir
	}
	return info.WorkspaceRoot
}
