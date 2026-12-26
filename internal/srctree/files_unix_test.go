//go:build !windows

package srctree

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// A named pipe, a socket and a device are refused without being opened: a pipe's open would wait
// for a writer.
func TestSpecialFiles(t *testing.T) {
	tr, dir := tree(t, map[string]string{"a.txt": "a\n"})
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Bound by a short relative name: a socket's path has a length limit.
	t.Chdir(dir)
	l, err := net.Listen("unix", "sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		refused(t, tr, "pipe", ReasonNotFile)
		refused(t, tr, "sock", ReasonNotFile)
		if l, err := tr.List(""); err != nil || !slices.Equal(names(l), []string{"a.txt"}) {
			t.Errorf("List = %v, %v", names(l), err)
		}
		dev, err := Open("/dev")
		if err != nil {
			t.Error(err)
			return
		}
		defer dev.Close()
		refused(t, dev, "null", ReasonNotFile)
		refused(t, dev, "zero", ReasonNotFile)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a special file was opened, and waited on")
	}
}

// An ignore file that is a pipe is no ignore file, and holds nothing up.
func TestIgnoreFileIsAPipe(t *testing.T) {
	tr, dir := tree(t, map[string]string{"a.txt": "a\n"})
	if err := syscall.Mkfifo(filepath.Join(dir, IgnoreFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Text("a.txt"); err != nil {
		t.Error(err)
	}
}

// A file this user may not read is as one not there.
func TestUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	tr, dir := tree(t, map[string]string{"a.txt": "a\n"})
	if err := os.Chmod(filepath.Join(dir, "a.txt"), 0); err != nil {
		t.Fatal(err)
	}
	refused(t, tr, "a.txt", ReasonNotFound)
}
