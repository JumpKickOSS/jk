package cas

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// WriteFileFunc replaces the file with what its function wrote, or leaves it as it was and no staged
// file; it makes no directory.
func TestWriteFileFunc(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	put := func(text string, fail error) error {
		return WriteFileFunc(p, 0o600, func(f *os.File) error {
			if !IsStagingName(filepath.Base(f.Name())) || filepath.Dir(f.Name()) != dir {
				t.Errorf("staged at %s", f.Name())
			}
			if _, err := f.WriteString(text); err != nil {
				return err
			}
			return fail
		})
	}
	if err := put("old", nil); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	if err := put("half", stop); !errors.Is(err, stop) {
		t.Errorf("a failed write answered %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("a failed write left %q", b)
	}
	if err := put("new", nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Errorf("the file holds %q", b)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("%d files left", len(ents))
	}
	if err := WriteFileFunc(filepath.Join(dir, "gone", "f"), 0o600, func(*os.File) error { return nil }); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("into a missing directory: %v", err)
	}
}

// SweepStagedIn takes the staged files of a writer long dead, and nothing else.
func TestSweepStagedIn(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for name, age := range map[string]time.Duration{".put-w-1-x-1.tmp": 2 * MinAgeForSweep, ".put-w-1-x-2.tmp": 0, "kept": 2 * MinAgeForSweep} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	SweepStagedIn(dir, now)
	for name, want := range map[string]bool{".put-w-1-x-1.tmp": false, ".put-w-1-x-2.tmp": true, "kept": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", name, err == nil, want)
		}
	}
}
