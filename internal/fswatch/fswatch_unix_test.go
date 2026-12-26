//go:build unix

package fswatch

import (
	"os"
	"slices"
	"testing"
	"time"
)

// A directory that cannot be read for a moment has not lost its files, nor gained them once it can.
func TestUnreadableDirectoryIsAsItWas(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	dir := t.TempDir()
	write(t, dir+"/sub/a.go", "a")
	w := NewPoller(dir, time.Hour)
	sub := dir + "/sub"
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	for _, mode := range []os.FileMode{0, 0o755} {
		if err := os.Chmod(sub, mode); err != nil {
			t.Fatal(err)
		}
		if got, _ := w.Changed(); len(got) > 0 {
			t.Fatalf("mode %o: %q changed", mode, got)
		}
	}
	write(t, sub+"/a.go", "edited")
	if got, _ := w.Changed(); !slices.Equal(got, []string{"sub/a.go"}) {
		t.Fatalf("the edit after it: %q", got)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.Changed(); !slices.Equal(got, []string{"sub/a.go"}) {
		t.Fatalf("the removal: %q", got)
	}
}
