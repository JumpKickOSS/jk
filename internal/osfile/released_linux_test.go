package osfile

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Released returns once the last writer is gone, and not before.
func TestReleasedAwaitsTheWriter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "program")
	w, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { Released(p); close(done) }()
	select {
	case <-done:
		t.Fatal("released while it was open to write")
	case <-time.After(50 * time.Millisecond):
	}
	w.Close()
	select {
	case <-done:
	case <-time.After(releasedWait):
		t.Fatal("not released once the writer was gone")
	}
}
