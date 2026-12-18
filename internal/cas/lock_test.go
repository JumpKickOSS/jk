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
