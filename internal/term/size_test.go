package term

import (
	"testing"
)

// withProbe swaps the size probe for the test and counts calls.
func withProbe(t *testing.T, w *Window) *int {
	t.Helper()
	saved := sizeProbe
	calls := new(int)
	sizeProbe = func() Window { *calls++; return *w }
	cachedSize.Store(nil)
	t.Cleanup(func() {
		sizeProbe = saved
		cachedSize.Store(nil)
	})
	return calls
}

func TestRepeatedReadsProbeOnce(t *testing.T) {
	w := Window{24, 120}
	calls := withProbe(t, &w)
	for range 25 {
		if CurrentSize().Cols != 120 {
			t.Fatal("wrong size")
		}
	}
	if *calls != 1 {
		t.Errorf("probed %d times", *calls)
	}
}

func TestAResizeDropsTheCache(t *testing.T) {
	w := Window{24, 120}
	withProbe(t, &w)
	CurrentSize()
	gen := SizeGeneration()
	w = Window{40, 66}
	OnResize()
	if CurrentSize() != w || SizeGeneration() != gen+1 {
		t.Errorf("after resize %v gen %d", CurrentSize(), SizeGeneration())
	}
}

func TestAResizeDuringAProbeIsNeverLost(t *testing.T) {
	saved := sizeProbe
	t.Cleanup(func() { sizeProbe = saved; cachedSize.Store(nil) })
	cachedSize.Store(nil)
	sizeProbe = func() Window {
		OnResize() // lands between the ioctl and the cache store
		return Window{24, 80}
	}
	if CurrentSize() != (Window{24, 80}) {
		t.Fatal("best effort for this frame")
	}
	calls := 0
	sizeProbe = func() Window { calls++; return Window{50, 100} }
	CurrentSize()
	CurrentSize()
	if CurrentSize() != (Window{50, 100}) || calls != 1 {
		t.Errorf("the pre-resize answer was cached: %v after %d probes", CurrentSize(), calls)
	}
}

func TestEnvSize(t *testing.T) {
	tests := []struct {
		env  map[string]string
		want Window
	}{
		{map[string]string{}, DefaultWindow},
		{map[string]string{"LINES": "50", "COLUMNS": " 132 "}, Window{50, 132}},
		{map[string]string{"LINES": "x", "COLUMNS": "-3"}, DefaultWindow},
		{map[string]string{"COLUMNS": "0"}, DefaultWindow},
	}
	for _, tt := range tests {
		if got := EnvSize(func(k string) string { return tt.env[k] }); got != tt.want {
			t.Errorf("EnvSize(%v) = %v, want %v", tt.env, got, tt.want)
		}
	}
}

func TestTheRealProbeAnswersSomethingPositive(t *testing.T) {
	cachedSize.Store(nil)
	w := CurrentSize()
	if w.Rows <= 0 || w.Cols <= 0 || CurrentSize() != w {
		t.Errorf("size %v", w)
	}
}
