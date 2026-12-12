//go:build windows

package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A file held open under a directory blocks its rename on Windows: MoveAside waits out a holder
// that lets go within its wait, and names one that does not.
func TestMoveAsideHeld(t *testing.T) {
	tests := []struct {
		name    string
		release time.Duration // when the holder closes its file; 0 never
		wait    time.Duration
		moved   bool
	}{
		{"a holder that lets go is waited out", 300 * time.Millisecond, 10 * time.Second, true},
		{"a holder that keeps it is named", 0, 400 * time.Millisecond, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir, aside := filepath.Join(root, "cache"), filepath.Join(root, "cache.aside")
			if err := os.MkdirAll(filepath.Join(dir, "plan"), 0o700); err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, "plan", "bindings.tmp1"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if tt.release > 0 {
				time.AfterFunc(tt.release, func() { f.Close() })
			}
			err = MoveAside(dir, aside, tt.wait)
			if tt.moved {
				if err != nil {
					t.Fatalf("the holder let go, the move failed: %v", err)
				}
				return
			}
			var held *HeldError
			if !errors.As(err, &held) {
				t.Fatalf("err %v, want a HeldError", err)
			}
			if !slices.ContainsFunc(held.Holders, func(h Holder) bool { return h.PID == os.Getpid() }) {
				t.Fatalf("holders %v do not name this process (pid %d): %v", held.Holders, os.Getpid(), err)
			}
			if _, serr := os.Stat(dir); serr != nil {
				t.Fatalf("the directory moved after all: %v", serr)
			}
		})
	}
}
