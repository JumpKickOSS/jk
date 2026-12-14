package settings

import (
	"testing"
	"time"
)

func TestTimeout(t *testing.T) {
	for _, name := range []string{"APP_TIMEOUT_MS"} {
		t.Setenv(name, "250")
	}
	if got := Timeout(); got != 250*time.Millisecond {
		t.Fatalf("Timeout() = %v, want 250ms", got)
	}
}
