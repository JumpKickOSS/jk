package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A removal that fails while a writer holds a file is tried again until it passes or the wait
// ends; the last error is the answer.
func TestRemoveHeld(t *testing.T) {
	held := errors.New("held")
	for _, c := range []struct {
		name     string
		failures int
		wait     time.Duration
		want     error
		calls    int
	}{
		{"free", 0, time.Second, nil, 1},
		{"held twice", 2, 5 * time.Second, nil, 3},
		{"held past the wait", 1 << 30, 120 * time.Millisecond, held, 0},
		{"no wait", 1, 0, held, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			err := removeHeld(context.Background(), func(string) error {
				n++
				if n <= c.failures {
					return held
				}
				return nil
			}, "p", c.wait)
			if !errors.Is(err, c.want) || (c.want == nil && err != nil) {
				t.Errorf("err %v, want %v", err, c.want)
			}
			if c.calls != 0 && n != c.calls {
				t.Errorf("%d calls, want %d", n, c.calls)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := removeHeld(ctx, func(string) error { return held }, "p", time.Minute); !errors.Is(err, held) {
		t.Errorf("cancelled: %v", err)
	}
}
