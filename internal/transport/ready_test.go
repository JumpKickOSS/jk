package transport

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A daemon of ours that is still running at the ready timeout is still starting: it is waited for
// up to startingCap. One a service manager started, or one that exited, is not.
func TestWaitReadyWaitsForALiveChild(t *testing.T) {
	old := startingCap
	startingCap = 200 * time.Millisecond // four ready timeouts: a live child outwaits the others
	t.Cleanup(func() { startingCap = old })
	p := Paths(t.TempDir())
	for _, tc := range []struct {
		name     string
		exited   func() <-chan error
		min, max time.Duration
	}{
		{"a live child", func() <-chan error { return make(chan error) }, 200 * time.Millisecond, 10 * time.Second},
		{"no child", func() <-chan error { return nil }, 50 * time.Millisecond, 2500 * time.Millisecond},
		{"a child that lost the election", func() <-chan error { c := make(chan error, 1); c <- nil; return c }, 50 * time.Millisecond, 2500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t0 := time.Now()
			err := waitReady(context.Background(), p, transportTCP, tc.exited(), 0, 50*time.Millisecond)
			took := time.Since(t0)
			if err == nil || !strings.Contains(err.Error(), "did not become ready") {
				t.Fatalf("err %v", err)
			}
			if took < tc.min || took > tc.max {
				t.Errorf("gave up after %v, want %v..%v", took, tc.min, tc.max)
			}
		})
	}
	failed := make(chan error, 1)
	failed <- errors.New("exit status 2")
	if err := waitReady(context.Background(), p, transportTCP, failed, 0, time.Second); err == nil || !strings.Contains(err.Error(), "exited before it was ready") {
		t.Errorf("a child that failed: %v", err)
	}
}
