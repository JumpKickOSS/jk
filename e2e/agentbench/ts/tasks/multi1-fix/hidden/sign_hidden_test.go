package sign

import "testing"

func TestHiddenToleranceBothWays(t *testing.T) {
	h := Header("k", []byte("b"), 2_000_000_000)
	for now, want := range map[int64]bool{1_999_999_901: true, 1_999_999_899: false, 2_000_000_099: true, 2_000_000_101: false} {
		if got := Verify("k", []byte("b"), h, now, 100); got != want {
			t.Errorf("Verify at %d = %v, want %v", now, got, want)
		}
	}
}
