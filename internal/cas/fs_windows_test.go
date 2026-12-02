//go:build windows

package cas

import (
	"os"
	"path/filepath"
	"testing"
)

// A file being synced after the fact (SyncWritten) can still be removed, with its directory: the
// journal prunes a run whose record a background sync may hold open.
func TestSyncHandleLetsTheFileGo(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "record.json")
	if err := WriteFileAtomic(p, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := openForSync(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("removing a run while its record is synced: %v", err)
	}
	if err := f.Sync(); err != nil {
		t.Logf("sync after the removal: %v", err)
	}
}
