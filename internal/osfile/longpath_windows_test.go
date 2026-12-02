//go:build windows

package osfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// LongPath spells out 8.3 short names, in the existing part of a path, and keeps the rest as
// written. A runner's TEMP is one (C:\Users\RUNNER~1\...); elsewhere a short name is made when
// the volume makes them.
func TestLongPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), "a directory with a long name")
	if err := os.Mkdir(long, 0o755); err != nil {
		t.Fatal(err)
	}
	want := RealPath(long) // the long spelling, by handle
	short := shortName(t, long)
	if !strings.Contains(short, "~") {
		t.Skip("no 8.3 short names on this volume (fsutil 8dot3name query): ", short)
	}
	t.Logf("short %s, long %s", short, want)
	if got := LongPath(short); !strings.EqualFold(got, want) {
		t.Errorf("LongPath(%s) = %s, want %s", short, got, want)
	}
	if got, w := LongPath(filepath.Join(short, "not", "yet")), filepath.Join(want, "not", "yet"); !strings.EqualFold(got, w) {
		t.Errorf("a path partly made: %s, want %s", got, w)
	}
	if got := LongPath(want); got != want {
		t.Errorf("a long path changed: %s", got)
	}
}

func shortName(t *testing.T, p string) string {
	t.Helper()
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_PATH)
	n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(buf[:n])
}
