package pack

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// A stop ends a process peer even when closing its channel blocks until the peer is gone, as it
// does on Windows while a write to a peer that does not read is pending and the cancel that is
// to end it misses (JK-KKGTF): the stop that closed the connection first and stopped the
// process second waited there for ever. Each way of stopping is bounded alike.
func TestEndpointStopDoesNotWaitOnItsConnection(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		stop func(*endpoint)
	}{
		{"close", (*endpoint).close},
		{"shutdown", func(e *endpoint) { e.shutdown("worker/shutdown", 200*time.Millisecond) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := append(os.Environ(), "JK_TOY_ROLE=worker", "JK_TOY_PACK=toy", "JK_TOY_MIB=64")
			ep, err := startEndpoint(peerSpec{label: "worker toy/compile", argv: []string{exe}, env: env}, nil, t.Logf)
			if err != nil {
				t.Fatal(err)
			}
			gone := ep.p.Done()
			hook := func() { <-gone }
			testHookChannelClose.Store(&hook)
			t.Cleanup(func() { testHookChannelClose.Store(nil); ep.p.Kill(); <-gone })

			stopped := make(chan struct{})
			go func() { tc.stop(ep); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(quick):
				t.Fatal("the stop waited on closing the peer's channel, which waits on the peer" + loadNote())
			}
			select {
			case <-gone:
			default:
				t.Fatal("the stop returned with the peer still running")
			}
		})
	}
}

// What a process peer prints is its log: half a line before every answer takes none of it, and
// something shaped like a message is not one.
func TestAPeersPrintsAreItsLog(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "JK_TOY_ROLE=worker", "JK_TOY_PACK=toy", "JK_TOY_MIB=64", "JK_TOY_NOISE=1")
	ep, err := startEndpoint(peerSpec{label: "worker toy/compile", argv: []string{exe}, env: env}, nil, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ep.close)
	ctx, cancel := context.WithTimeout(context.Background(), quick)
	defer cancel()
	for range 20 {
		var r protocol.WorkerReport
		if err := ep.conn.Call(ctx, "worker/trim", protocol.TrimParams{}, &r); err != nil {
			t.Fatalf("%v%s", err, loadNote())
		}
	}
	ep.close()
	if said := ep.gone(); !strings.Contains(said, "half a line") {
		t.Errorf("its log says %q", said)
	}
}
