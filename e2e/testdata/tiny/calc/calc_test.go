package calc

import (
	"os"
	"testing"
	"time"
)

func TestAdd(t *testing.T) {
	if Add(2, 3) != 5 {
		t.Fatal("2+3")
	}
}

func TestMul(t *testing.T) {
	for _, c := range []struct {
		name    string
		a, b, w int
	}{{"small", 2, 3, 6}, {"zero", 0, 9, 0}} {
		t.Run(c.name, func(t *testing.T) {
			if got := Mul(c.a, c.b); got != c.w {
				t.Errorf("Mul(%d, %d) = %d, want %d", c.a, c.b, got, c.w)
			}
		})
	}
}

// TestSlow sleeps when asked, so a build can be cancelled while it runs.
func TestSlow(t *testing.T) {
	if os.Getenv("JK_E2E_SLOW") == "" {
		t.Skip("JK_E2E_SLOW not set")
	}
	time.Sleep(60 * time.Second)
}
