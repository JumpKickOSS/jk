package action

import (
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A last run replaces the one before it while a program that shares no delete holds that file open
// for a moment (a scanner, a backup): a red run is never forgotten for it.
func TestLastRunReplacesAFileHeldOpen(t *testing.T) {
	c := newLastRunCache(t)
	var k Key
	k[0] = 1
	if err := c.SetLastRun(k, LastRun{Kept: true}); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(c.local.lastRunPath(k))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		time.Sleep(50 * time.Millisecond)
		windows.CloseHandle(h)
	}()
	err = c.SetLastRun(k, LastRun{Red: true})
	<-closed
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := c.LastRun(k); !ok || !got.Red {
		t.Errorf("last run %+v (%v), want the red one", got, ok)
	}
}
