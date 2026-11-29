package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// dialDaemon is the one use of internal/transport: everything else talks to a Daemon. When the
// home's daemon is installed as a service, a dial that finds none starts the unit (startUnit).
func dialDaemon(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
	home := transport.Paths(transport.DefaultHome()).Home
	var units *service.Manager
	if r.Spawn {
		units, _ = service.ForHost()
	}
	conn, hello, err := transport.Dial(ctx, transport.DialOptions{
		Home:         home,
		Start:        startUnit(units, home),
		Purpose:      r.Purpose,
		Spawn:        r.Spawn,
		Handler:      r.Handler,
		Version:      version,
		Client:       &protocol.ClientInfo{Name: "jk", PID: os.Getpid()},
		Capabilities: &protocol.ClientCapabilities{EnvAsk: true},
	})
	if err != nil {
		if errors.Is(err, transport.ErrNoDaemon) {
			return nil, nil, ErrNotRunning
		}
		return nil, nil, err
	}
	return lostDaemon{conn, transport.Paths(transport.DefaultHome()).Log}, hello, nil
}

// lostDaemon says what a connection that closed under a request means: the daemon exited or
// was killed, and its log says why. The rpc error ("connection closed: peer closed") says
// neither.
type lostDaemon struct {
	Daemon
	log string
}

func (d lostDaemon) Call(ctx context.Context, method string, params, result any) error {
	return d.explain(d.Daemon.Call(ctx, method, params, result))
}

func (d lostDaemon) Notify(ctx context.Context, method string, params any) error {
	return d.explain(d.Daemon.Notify(ctx, method, params))
}

func (d lostDaemon) explain(err error) error {
	if err == nil || !errors.Is(err, rpc.ErrClosed) || ctxDone(err) {
		return err
	}
	return &daemonLostError{err: err, log: d.log}
}

func ctxDone(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

type daemonLostError struct {
	err error
	log string
}

func (e *daemonLostError) Error() string {
	return fmt.Sprintf("jkd exited before it answered (it crashed or was killed); its log is %s", e.log)
}

func (e *daemonLostError) Unwrap() error { return e.err }
