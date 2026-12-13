// Package settings reads the service's settings from the environment.
package settings

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Settings are the service's settings.
type Settings struct {
	Addr    string
	Timeout time.Duration
}

// Load reads the settings; INV_REQUEST_TIMEOUT_MS bounds each request.
func Load() (Settings, error) {
	s := Settings{Addr: ":8090", Timeout: 3 * time.Second}
	if v, ok := os.LookupEnv("INV_ADDR"); ok {
		s.Addr = v
	}
	if v := os.Getenv("INV_REQUEST_TIMEOUT_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil {
			return Settings{}, fmt.Errorf("INV_REQUEST_TIMEOUT_MS: %q is not a number", v)
		}
		s.Timeout = time.Duration(ms) * time.Millisecond
	}
	return s, nil
}
