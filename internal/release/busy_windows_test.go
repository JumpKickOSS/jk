package release

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRenameHeldWaitsForAReader holds a file open the way a scanner does (os.Open shares no
// delete on Windows) and releases it after a moment: the rename waits for it; one never released
// fails once the wait is over.
func TestRenameHeldWaitsForAReader(t *testing.T) {
	for _, tc := range []struct {
		name    string
		release time.Duration // 0: never
		wantErr bool
	}{
		{"released after a moment", 300 * time.Millisecond, false},
		{"never released", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "tool.exe"), filepath.Join(dir, "tool.exe.old")
			if err := os.WriteFile(src, []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
			held, err := os.Open(src)
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			if err := os.Rename(src, dst); !heldOpen(err) {
				t.Fatalf("rename of a held file: %v, want a refusal heldOpen knows", err)
			}
			if tc.release > 0 {
				time.AfterFunc(tc.release, func() { held.Close() })
			}
			err = renameHeld(src, dst)
			if (err != nil) != tc.wantErr {
				t.Fatalf("renameHeld: %v, want an error: %v", err, tc.wantErr)
			}
		})
	}
}

// renameHeld (a test's, of plain paths) renames src to dst, trying again for up to two seconds while another process holds
// the file open ([heldOpen]).
func renameHeld(src, dst string) error {
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Rename(src, dst)
		if err == nil || !heldOpen(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
		if delay < 160*time.Millisecond {
			delay *= 2
		}
	}
}
