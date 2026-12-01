package pipeline

import (
	"os"
	"path/filepath"
	"testing"
)

// A home of jk 0.60 or earlier: its action records are set aside once (never deleted, never read
// as junk by the prune); this jk's own cache/actions and a home without the old engine stay put.
func TestSetAsideOldActions(t *testing.T) {
	mk := func(t *testing.T, home string, dirs ...string) {
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(d)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := t.TempDir()
	mk(t, old, "lib/jk-engine", "cache/actions/synced", "cache/actions/keys")
	rec := filepath.Join(old, "cache", "actions", "keys", "00ab")
	if err := os.WriteFile(rec, []byte("old record"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := setAsideOldActions(old); got != filepath.Join(old, "cache", OldActionsDir) {
		t.Fatalf("set aside to %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(old, "cache", OldActionsDir, "keys", "00ab")); err != nil || string(b) != "old record" {
		t.Fatalf("the old record is gone: %v", err)
	}
	mk(t, old, "cache/actions/keys")
	if got := setAsideOldActions(old); got != "" {
		t.Errorf("this jk's cache/actions moved too: %q", got)
	}
	plain := t.TempDir()
	mk(t, plain, "cache/actions/synced")
	if got := setAsideOldActions(plain); got != "" {
		t.Errorf("moved without the old engine beside it: %q", got)
	}
}
