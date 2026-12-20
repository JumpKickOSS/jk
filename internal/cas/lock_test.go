package cas

import (
	"os"
	"path/filepath"
	"testing"
)

// TryLockOpen locks a file already open: a second holder (another open file, as another process
// would have) is refused until the first lets go, and the file stays open for its owner.
func TestTryLockOpen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lock")
	open := func() *os.File {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	a, b := open(), open()
	for _, tc := range []struct {
		name string
		f    *os.File
		ok   bool
	}{
		{"the first", a, true},
		{"a second while held", b, false},
	} {
		unlock, ok, err := TryLockOpen(tc.f)
		if err != nil || ok != tc.ok {
			t.Fatalf("%s: ok %v, err %v", tc.name, ok, err)
		}
		if ok {
			defer unlock()
		}
	}
	if _, ok, _ := TryLockFile(p); ok {
		t.Error("TryLockFile took a lock TryLockOpen holds")
	}
}

// RemoveLockFile removes a lock file only while nobody holds it, and a lock file removed between a
// locker's open and its lock is no lock: the locker takes the file at the path, so a second
// locker is refused, never handed a lock of its own on a new file (two holders of one lock).
func TestRemoveLockFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.lock")
	if removed, err := RemoveLockFile(p); removed || err != nil {
		t.Fatalf("a missing file: %v %v", removed, err)
	}
	unlock, ok, err := TryLockFile(p)
	if !ok || err != nil {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if removed, err := RemoveLockFile(p); removed || err != nil {
		t.Errorf("a held file: removed %v, err %v", removed, err)
	}
	unlock()
	if removed, err := RemoveLockFile(p); !removed || err != nil {
		t.Errorf("a free file: removed %v, err %v", removed, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("the free file is still there: %v", err)
	}

	// Removed (where the platform lets it) between the first locker's open and its lock.
	done := false
	testHookLockOpened = func(path string) {
		if !done {
			done = true
			if _, err := RemoveLockFile(path); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { testHookLockOpened = nil }()
	first, ok, err := TryLockFile(p)
	if !ok || err != nil {
		t.Fatalf("the first locker: %v %v", ok, err)
	}
	defer first()
	testHookLockOpened = nil
	if second, ok, err := TryLockFile(p); ok || err != nil {
		if ok {
			second()
		}
		t.Fatalf("a second locker took the lock the first holds: ok %v, err %v", ok, err)
	}
}

// A lock file removed again and again between a locker's opens and its locks: the blocking lock
// keeps trying until it has the file at the path, never failing for it, and then holds it.
func TestLockFileOutlastsRemovals(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	removals := 0
	testHookLockOpened = func(path string) {
		if removals < 300 { // past the try form's bound on Unix
			removals++
			if _, err := RemoveLockFile(path); err != nil {
				t.Error(err)
			}
		}
	}
	defer func() { testHookLockOpened = nil }()
	unlock, err := LockFile(p)
	if err != nil {
		t.Fatalf("LockFile after %d removals: %v", removals, err)
	}
	defer unlock()
	testHookLockOpened = nil
	if second, ok, err := TryLockFile(p); ok || err != nil {
		if ok {
			second()
		}
		t.Fatalf("a second locker took the lock LockFile holds: ok %v, err %v", ok, err)
	}
}
