package config

import (
	"reflect"
	"testing"
	"time"
)

// The timeout comes from SHOP_HTTP_TIMEOUT_MS, and the old name is not read.
func TestHiddenTimeoutVariable(t *testing.T) {
	durations := func(c any) []time.Duration {
		var out []time.Duration
		v := reflect.ValueOf(c)
		for i := range v.NumField() {
			if d, ok := v.Field(i).Interface().(time.Duration); ok {
				out = append(out, d)
			}
		}
		return out
	}
	t.Setenv("SHOP_REQUEST_TIMEOUT_MS", "")
	t.Setenv("SHOP_HTTP_TIMEOUT_MS", "1234")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range durations(c) {
		found = found || d == 1234*time.Millisecond
	}
	if !found {
		t.Fatalf("SHOP_HTTP_TIMEOUT_MS=1234 is not read: %+v", c)
	}
	t.Setenv("SHOP_HTTP_TIMEOUT_MS", "")
	t.Setenv("SHOP_REQUEST_TIMEOUT_MS", "77")
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range durations(c) {
		if d == 77*time.Millisecond {
			t.Fatalf("the old name is still read: %+v", c)
		}
	}
}
