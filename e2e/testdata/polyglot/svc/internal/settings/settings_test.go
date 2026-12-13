package settings

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("INV_REQUEST_TIMEOUT_MS", "250")
	s, err := Load()
	if err != nil || s.Timeout.Milliseconds() != 250 {
		t.Fatalf("Load() = %+v, %v", s, err)
	}
}
