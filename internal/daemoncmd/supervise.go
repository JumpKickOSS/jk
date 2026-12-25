package daemoncmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
)

// supervise is `jk daemon supervise <the arguments of jk daemon run>`: the daemon (jk daemon run)
// runs as this process's child and is started again whenever it ends other than successfully
// (service.Supervise). The child is in a job object (proc), so it dies with this process: a
// service manager that ends the supervisor ends the daemon too.
func supervise(args []string, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 1
	}
	// A service manager gives the supervisor no console and no stderr (Task Scheduler): what it
	// says, and what its daemon prints before its own log is open, goes to <home>/daemon too.
	if home := argValue(args, "--home"); home != "" {
		p := transport.Paths(home)
		if os.MkdirAll(p.Dir, 0o700) == nil {
			if f, err := os.OpenFile(p.SuperviseLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				defer f.Close()
				stderr = io.MultiWriter(stderr, f)
			}
		}
	}
	if err := endWithParent(); err != nil {
		fmt.Fprintf(stderr, "jkd: what started this supervisor is gone (%v): not starting\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say := func(line string) { fmt.Fprintln(stderr, line) }
	fmt.Fprintf(stderr, "jkd: %s supervising %v (pid %d)\n", time.Now().Format(time.RFC3339), args, os.Getpid())
	run := func(ctx context.Context) (bool, error) {
		ex, err := proc.Run(ctx, proc.Spec{Argv: append([]string{exe, transport.DaemonCommand, transport.DaemonRun}, args...), Label: "jkd", Stdout: say, Stderr: say,
			StopGrace: 30 * time.Second})
		if err != nil {
			return false, err
		}
		if ex.Success() {
			return true, nil
		}
		return false, errors.New(ex.String())
	}
	service.Supervise(ctx, service.DefaultSupervision, run, time.Now, service.SleepCtx,
		func(f string, a ...any) {
			fmt.Fprintf(stderr, "jkd: "+time.Now().Format(time.RFC3339)+" "+f+"\n", a...)
		})
	return 0
}

// argValue is the value after name in args ("" when absent).
func argValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}
