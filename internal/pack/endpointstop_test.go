package pack

import (
	"os"
	"testing"
	"time"
)

// A stop ends a process peer even when closing its stdin blocks until the peer is gone, as it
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
			testHookStdinClose.Store(&hook)
			t.Cleanup(func() { testHookStdinClose.Store(nil); ep.p.Kill(); <-gone })

			stopped := make(chan struct{})
			go func() { tc.stop(ep); close(stopped) }()
			select {
			case <-stopped:
			case <-time.After(quick):
				t.Fatal("the stop waited on closing the peer's stdin, which waits on the peer" + loadNote())
			}
			select {
			case <-gone:
			default:
				t.Fatal("the stop returned with the peer still running")
			}
		})
	}
}
