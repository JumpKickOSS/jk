package toolchain

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

// queuedOnLock reports whether a caller sits blocked in the kernel on the flock of path: Linux
// lists each blocked waiter in /proc/locks as a "->" line naming the file's inode. A
// waiter that polls with a non-blocking try never appears there.
func queuedOnLock(t *testing.T, path string) (queued, known bool) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	// By inode alone: the device /proc/locks names is the superblock's, which is not stat's on
	// btrfs, and the file is fresh in the test's own directory.
	id := fmt.Sprintf(":%d ", st.Ino)
	b, err := os.ReadFile("/proc/locks")
	if err != nil {
		t.Fatalf("read /proc/locks: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) > 2 && f[1] == "->" && f[2] == "FLOCK" && strings.Contains(line+" ", id) {
			return true, true
		}
	}
	return false, true
}
