// Package settings reads the service's settings from the environment.
package settings

import (
	"os"
	"strconv"
	"time"
)

// Timeout is how long a request may take: APP_TIMEOUT_MS milliseconds, else 3 s.
func Timeout() time.Duration {
	if ms, err := strconv.Atoi(os.Getenv("APP_TIMEOUT_MS")); err == nil {
		return time.Duration(ms) * time.Millisecond
	}
	return 3 * time.Second
}
