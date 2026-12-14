package retry

import (
	"testing"
	"time"
)

func TestHiddenBackoff(t *testing.T) {
	ms := time.Millisecond
	for n, want := range []time.Duration{50 * ms, 100 * ms, 200 * ms, 400 * ms, 800 * ms, 1000 * ms} {
		if got := Backoff(n+1, 50*ms, 1000*ms); got != want {
			t.Errorf("Backoff(%d) = %v, want %v", n+1, got, want)
		}
	}
}
