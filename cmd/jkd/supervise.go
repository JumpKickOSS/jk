package main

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
)

// supervise is `jkd --supervise <jkd arguments>`: the daemon runs as this process's child and is
// started again whenever it ends other than successfully (service.Supervise). The child is in a
// job object (proc), so it dies with this process: a service manager that ends the supervisor
// ends the daemon too.
func supervise(args []string, stderr io.Writer) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "jkd: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	say := func(line string) { fmt.Fprintln(stderr, line) }
	run := func(ctx context.Context) (bool, error) {
		ex, err := proc.Run(ctx, proc.Spec{Argv: append([]string{exe}, args...), Label: "jkd", Stdout: say, Stderr: say,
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
		func(f string, a ...any) { fmt.Fprintf(stderr, "jkd: "+f+"\n", a...) })
	return 0
}
