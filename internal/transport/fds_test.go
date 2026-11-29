//go:build unix

package transport

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const fdHelperEnv = "JKD_TRANSPORT_FD_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(fdHelperEnv) {
	case "":
		os.Exit(m.Run())
	case "probe":
		// Says whether descriptor JKD_FD is open.
		fd, _ := strconv.Atoi(os.Getenv("JKD_FD"))
		_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		fmt.Print(err == nil)
	case "close":
		// Closes what it inherited, then says whether descriptor JKD_FD is still open.
		n := CloseInheritedFiles()
		fd, _ := strconv.Atoi(os.Getenv("JKD_FD"))
		_, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		fmt.Printf("%d %v", n, err == nil)
	}
	os.Exit(0)
}

// strayFD opens a descriptor the way one is inherited: not close-on-exec.
func strayFD(t *testing.T) int {
	t.Helper()
	f, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if flags, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); flags&unix.FD_CLOEXEC != 0 {
		t.Fatal("dup set close-on-exec")
	}
	return fd
}

// jk spawning jkd must not hand it the descriptors jk inherited (review C14): a jkd started
// under `flock lock jk ...` held the lock for as long as it ran.
func TestSpawnPassesNoStrayDescriptor(t *testing.T) {
	fd := strayFD(t)
	probe := func(start func(func() error) error) string {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), fdHelperEnv+"=probe", "JKD_FD="+strconv.Itoa(fd))
		var out strings.Builder
		cmd.Stdout = &out
		if err := start(cmd.Start); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := probe(func(f func() error) error { return f() }); got != "true" {
		t.Fatalf("control: a plain start passed the descriptor: %q", got)
	}
	if got := probe(withoutStrays); got != "false" {
		t.Fatalf("the spawned process inherited descriptor %d", fd)
	}
	if flags, _ := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); flags&unix.FD_CLOEXEC != 0 {
		t.Error("the descriptor stays close-on-exec after the spawn")
	}
}

// jkd closes what it inherited however it was started (review C14).
func TestDaemonClosesInheritedDescriptors(t *testing.T) {
	f, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command(os.Args[0])
	cmd.ExtraFiles = []*os.File{f} // descriptor 3 in the child, not close-on-exec
	cmd.Env = append(os.Environ(), fdHelperEnv+"=close", "JKD_FD=3")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var open bool
	if _, err := fmt.Sscanf(string(out), "%d %v", &n, &open); err != nil || n < 1 || open {
		t.Fatalf("helper said %q: closed %d, descriptor 3 still open %v", out, n, open)
	}
}
