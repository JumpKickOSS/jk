// Package retry retries a delivery that failed on the subscriber's side, with exponential backoff.
package retry

import (
	"fmt"
	"time"
)

// Options says how often and how patiently to retry.
type Options struct {
	Attempts int           // calls in all, the first included
	Base     time.Duration // the wait after the first failure
	Max      time.Duration // no wait is longer than this
	// RetryOn says whether an error is worth another attempt; nil retries every error.
	RetryOn func(error) bool
	// Sleep waits; nil is time.Sleep.
	Sleep func(time.Duration)
}

// Error is the last attempt's error, after Do gave up.
type Error struct {
	Attempts int
	Err      error
}

func (e *Error) Error() string {
	return fmt.Sprintf("gave up after %d attempts: %v", e.Attempts, e.Err)
}
func (e *Error) Unwrap() error { return e.Err }

// Backoff is the wait before the next call after attempt calls failed (1 for the first): the base
// delay, doubled for each failure after the first, never above max.
func Backoff(attempt int, base, max time.Duration) time.Duration {
	d := base << (attempt - 1)
	if d > max || d <= 0 {
		return max
	}
	return d
}

// Do calls fn until it succeeds, an error is not worth retrying, or the attempts run out.
func Do(fn func(attempt int) error, o Options) error {
	sleep := o.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for attempt := 1; ; attempt++ {
		err := fn(attempt)
		if err == nil {
			return nil
		}
		if attempt >= o.Attempts || (o.RetryOn != nil && !o.RetryOn(err)) {
			return &Error{Attempts: attempt, Err: err}
		}
		sleep(Backoff(attempt, o.Base, o.Max))
	}
}
