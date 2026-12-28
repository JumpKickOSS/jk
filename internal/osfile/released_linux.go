package osfile

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// releasedWait bounds the wait for a writer that is no child of ours: a person may hold the file.
const releasedWait = 2 * time.Second

// Released waits until the program just written at path can be started: until nothing has it open to
// write. A process this one started meanwhile on another goroutine holds a copy of the writer's
// descriptor from its fork until its exec has closed it, and for as long the program is refused as
// "text file busy", to jk and to whoever finds it. Call it after the writer is closed and before the
// program is where someone looks for it.
func Released(path string) { released(os.Open(path)) }

// ReleasedIn is Released of name under root.
func ReleasedIn(root *os.Root, name string) { released(root.Open(name)) }

// released asks for a read lease, which the kernel refuses with EAGAIN for exactly as long as it
// refuses to start the file; the lease goes with f. (That no fork is under way, syscall.ForkLock, is
// not enough: the kernel lets the parent go on before the child's exec has closed what it inherited.)
// It says nothing where it cannot tell, a file it may not read or a file system without leases: the
// start then says what is wrong.
func released(f *os.File, err error) {
	if err != nil {
		return
	}
	defer f.Close()
	pause := 20 * time.Microsecond
	for deadline := time.Now().Add(releasedWait); time.Now().Before(deadline); {
		if _, err := unix.FcntlInt(f.Fd(), unix.F_SETLEASE, unix.F_RDLCK); !errors.Is(err, unix.EAGAIN) {
			return
		}
		time.Sleep(pause)
		pause = min(2*pause, 5*time.Millisecond)
	}
}
