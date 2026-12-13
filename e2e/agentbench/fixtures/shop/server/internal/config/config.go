// Package config reads the server's settings from the environment.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config is the server's settings.
type Config struct {
	Addr           string
	RequestTimeout time.Duration
	Currency       string
}

// Load reads the settings, with their defaults for variables that are not set.
func Load() (Config, error) {
	c := Config{Addr: ":8080", RequestTimeout: 5 * time.Second, Currency: "USD"}
	if v := os.Getenv("SHOP_ADDR"); v != "" {
		c.Addr = v
	}
	if v := os.Getenv("SHOP_REQUEST_TIMEOUT_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms <= 0 {
			return Config{}, fmt.Errorf("SHOP_REQUEST_TIMEOUT_MS: %q is not a positive number of milliseconds", v)
		}
		c.RequestTimeout = time.Duration(ms) * time.Millisecond
	}
	if v := os.Getenv("SHOP_CURRENCY"); v != "" {
		c.Currency = v
	}
	return c, nil
}
