package release

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestRenameHeldWaitsForAReader holds a file open the way a scanner does (os.Open shares no
// delete on Windows) and releases it after a moment: the rename waits for it; one never released
// fails once the wait is over, naming the file held by its whole path and nothing of how jk moves it.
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
			h, err := openHome(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer h.close()
			err = h.renameHeld("tool.exe", "tool.exe.old", "tool.exe")
			if (err != nil) != tc.wantErr {
				t.Fatalf("renameHeld: %v, want an error: %v", err, tc.wantErr)
			}
			if want := src + ": " + windows.ERROR_SHARING_VIOLATION.Error(); tc.wantErr && err.Error() != want {
				t.Errorf("said %q, want %q", err, want)
			}
		})
	}
}
