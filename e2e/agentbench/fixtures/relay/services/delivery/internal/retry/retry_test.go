package retry

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// recording sleeps for real and remembers how long it was asked to wait.
func recording() (*[]time.Duration, func(time.Duration)) {
	var waits []time.Duration
	return &waits, func(d time.Duration) {
		waits = append(waits, d)
		time.Sleep(d)
	}
}

func failing(times int) func(int) error {
	return func(attempt int) error {
		if attempt <= times {
			return fmt.Errorf("attempt %d failed", attempt)
		}
		return nil
	}
}

func TestRetriesUntilSuccess(t *testing.T) {
	calls := 0
	err := Do(func(n int) error { calls++; return failing(2)(n) }, Options{Attempts: 5, Base: 150 * time.Millisecond, Max: 5 * time.Second})
	if err != nil || calls != 3 {
		t.Fatalf("Do: %v after %d calls, want success after 3", err, calls)
	}
}

func TestBacksOffExponentially(t *testing.T) {
	waits, sleep := recording()
	if err := Do(failing(3), Options{Attempts: 4, Base: 100 * time.Millisecond, Max: 10 * time.Second, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}
	if !reflect.DeepEqual(*waits, want) {
		t.Errorf("waits %v, want %v", *waits, want)
	}
}

func TestNeverWaitsLongerThanMax(t *testing.T) {
	waits, sleep := recording()
	if err := Do(failing(4), Options{Attempts: 5, Base: 100 * time.Millisecond, Max: 250 * time.Millisecond, Sleep: sleep}); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 4 {
		t.Fatalf("waits %v, want 4", *waits)
	}
	for _, w := range *waits {
		if w > 250*time.Millisecond {
			t.Errorf("waited %v, over the maximum", w)
		}
	}
}

func TestGivesUpAfterTheLastAttempt(t *testing.T) {
	start := time.Now()
	err := Do(failing(10), Options{Attempts: 3, Base: 200 * time.Millisecond, Max: time.Second})
	var re *Error
	if !errors.As(err, &re) || re.Attempts != 3 || re.Err.Error() != "attempt 3 failed" {
		t.Fatalf("Do: %v, want the third attempt's error", err)
	}
	if time.Since(start) < 550*time.Millisecond {
		t.Errorf("gave up after %v: did not wait between attempts", time.Since(start))
	}
}

func TestDoesNotRetryARefusedError(t *testing.T) {
	calls := 0
	bad := errors.New("bad request")
	err := Do(func(int) error { calls++; return bad }, Options{Attempts: 5, Base: time.Second, Max: time.Second,
		RetryOn: func(err error) bool { return !errors.Is(err, bad) }})
	if !errors.Is(err, bad) || calls != 1 {
		t.Errorf("Do: %v after %d calls, want bad request after 1", err, calls)
	}
}
