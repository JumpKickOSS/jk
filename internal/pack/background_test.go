package pack

import (
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// The worker/trim calls a manager sends on goroutines of its own (an idle or run-ended trim, a
// give-back under memory pressure) end before its Shutdown returns: one that outlived it logged
// through a Logf whose owner was gone (a test's t.Logf, after the test ended).
func TestShutdownWaitsForItsTrims(t *testing.T) {
	for _, tc := range []struct {
		name  string
		line  string // what the goroutine logs once the worker answered
		start func(m *Manager, w *worker)
	}{
		{"run-ended trim", "trimmed", func(m *Manager, w *worker) {
			now := time.Now()
			m.trimIdleAfter(w, now, now, 0, protocol.TrimParams{RunEnded: true})
		}},
		{"give-back under pressure", "gave back", func(m *Manager, w *worker) {
			m.pools.live.Store(w, struct{}{})
			m.giveBackAll("memory pressure warn")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logging, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			var logged atomic.Bool
			m := New(Config{
				WorkspaceRoot: t.TempDir(), TrimAfter: time.Hour, ReapEvery: time.Hour,
				HostMemory: func() proc.HostMemory { return proc.HostMemory{Total: 64 << 30, Available: 48 << 30} },
				Logf: func(f string, a ...any) {
					if strings.Contains(f, tc.line) {
						once.Do(func() { close(logging) })
						<-release // the goroutine is still running here
						logged.Store(true)
					}
				},
			})
			ep, err := startEndpoint(peerSpec{label: "worker toy/compile", serve: answerTrims}, nil, func(string, ...any) {})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(ep.close)
			tc.start(m, &worker{label: "worker toy/compile", ep: ep})
			select {
			case <-logging:
			case <-time.After(10 * time.Second):
				close(release)
				t.Fatal("the worker's answer was never logged")
			}
			down := make(chan error, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				down <- m.Shutdown(ctx)
			}()
			select {
			case <-down:
				close(release)
				t.Fatal("Shutdown returned while a goroutine of the manager's still ran")
			case <-time.After(200 * time.Millisecond):
			}
			close(release)
			if err := <-down; err != nil {
				t.Fatalf("Shutdown: %v", err)
			}
			if !logged.Load() {
				t.Fatal("Shutdown returned before the goroutine it waited for ended")
			}
		})
	}
}

// answerTrims is an in-process worker that answers worker/trim.
func answerTrims(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := rpc.NewMux()
	mux.RegisterFunc("worker/trim", func(context.Context, *rpc.Request) (any, error) {
		return protocol.WorkerReport{RSSBytes: 64 << 20}, nil
	})
	conn := rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	select {
	case <-ctx.Done():
	case <-conn.Done():
	}
	return conn.Close()
}
