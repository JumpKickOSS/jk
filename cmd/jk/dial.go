package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// dialDaemon is the one use of internal/transport: everything else talks to a Daemon. When the
// home's daemon is installed as a service, a dial that finds none starts the unit (startUnit),
// unless this jk uses another daemon than the unit's (transport.Paths): one that runs elevated on
// Windows, or in a container that shares the home.
func dialDaemon(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
	home, err := transport.DefaultHome()
	if err != nil {
		return nil, nil, err
	}
	paths := transport.Paths(home)
	home = paths.Home
	var units *service.Manager
	if r.Spawn && !osfile.IsElevated() && paths.ContainerID == "" {
		units, _ = service.ForHost()
	}
	var spawnArgs []string
	if r.UpdatesOff != "" {
		// A daemon this client starts holds its off switch for its life, not only while it is
		// connected (a CI's daemon between two of its commands).
		spawnArgs = []string{"--updates-off", r.UpdatesOff}
	}
	conn, hello, err := transport.Dial(ctx, transport.DialOptions{
		SpawnArgs:    spawnArgs,
		Home:         home,
		Start:        startUnit(units, home),
		Purpose:      r.Purpose,
		Spawn:        r.Spawn,
		Handler:      r.Handler,
		Version:      version,
		Client:       &protocol.ClientInfo{Name: "jk", PID: os.Getpid()},
		Capabilities: &protocol.ClientCapabilities{EnvAsk: true},
		UpdatesOff:   r.UpdatesOff,
		Exe:          r.Exe,
	})
	if err != nil {
		if errors.Is(err, transport.ErrNoDaemon) {
			return nil, nil, ErrNotRunning
		}
		return nil, nil, err
	}
	return lostDaemon{conn, paths.Log}, hello, nil
}

// progressDial is dial with the daemon's progress (protocol.MethodProgress: a pack's files
// fetched on first use, a runtime downloaded for a pack's host, a toolchain installed, while jkd
// serves a request that is not a job) shown as it arrives through the running command's console
// and output decision (c.showProgress), for every verb at once; a job's downloads come in its own
// stream instead. Every other message reaches the verb's own handler.
func (c *client) progressDial(dial Dialer) Dialer {
	return func(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
		inner := r.Handler
		r.Handler = rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
			if req.Method == protocol.MethodProgress && req.IsNotification() {
				var p protocol.ProgressParams
				if req.Decode(&p) == nil && p.ID != "" {
					c.showProgress(p)
				}
				return nil, nil
			}
			if inner == nil {
				if req.IsNotification() {
					return nil, nil
				}
				return nil, rpc.Errorf(rpc.CodeMethodNotFound, "method not found: %s", req.Method)
			}
			return inner.Handle(ctx, req)
		})
		return dial(ctx, r)
	}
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
