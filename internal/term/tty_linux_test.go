package term

import (
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPty opens a pseudo-terminal pair: the master (what a terminal emulator holds) and the slave
// (what jk would see as /dev/tty).
func openPty(t *testing.T) (master, slave int) {
	t.Helper()
	m, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no /dev/ptmx: %v", err)
	}
	if err := unix.IoctlSetPointerInt(m, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(m)
		t.Skipf("unlockpt: %v", err)
	}
	n, err := unix.IoctlGetInt(m, unix.TIOCGPTN)
	if err != nil {
		unix.Close(m)
		t.Skipf("ptsname: %v", err)
	}
	s, err := unix.Open("/dev/pts/"+strconv.Itoa(n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(m)
		t.Skipf("open slave: %v", err)
	}
	t.Cleanup(func() { unix.Close(m) })
	return m, s
}

func termios(t *testing.T, fd int) unix.Termios {
	t.Helper()
	tio, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		t.Fatal(err)
	}
	return *tio
}

func TestModesOnARealPty(t *testing.T) {
	master, slave := openPty(t)
	_ = master
	unix.SetNonblock(slave, true)
	original := termios(t, slave)
	if original.Lflag&unix.ICANON == 0 || original.Lflag&unix.ECHO == 0 {
		t.Skip("pty did not start cooked")
	}
	s := newNativeSession(newPosixTTY(slave, original))

	g := s.Enter(ModePlanKeys)
	got := termios(t, slave)
	if got.Lflag&(unix.ICANON|unix.ECHO|unix.IEXTEN) != 0 || got.Lflag&unix.ISIG == 0 || got.Iflag&unix.IXON != 0 {
		t.Errorf("plan keys: lflag %#x iflag %#x", got.Lflag, got.Iflag)
	}
	inner := s.Enter(ModePrompt)
	if got := termios(t, slave); got.Lflag&unix.ISIG != 0 {
		t.Error("prompt left ISIG on")
	}
	inner.Close()
	if got := termios(t, slave); got.Lflag&unix.ISIG == 0 {
		t.Error("popping prompt did not return to plan keys")
	}
	g.Close()
	if got := termios(t, slave); got != original {
		t.Errorf("popping the last mode did not restore the original:\n got %+v\nwant %+v", got, original)
	}

	s.Enter(ModePrompt)
	s.shutdown()
	// The descriptor is closed now; the settings live on the pty, read them through a new one.
	again, err := unix.Open("/dev/pts/"+strconv.Itoa(ptyNumber(t, master)), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(again)
	if got := termios(t, again); got != original {
		t.Error("shutdown did not restore the original settings")
	}
}

func ptyNumber(t *testing.T, master int) int {
	n, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestKeysTypedIntoARealPty(t *testing.T) {
	master, slave := openPty(t)
	unix.SetNonblock(slave, true)
	s := newNativeSession(newPosixTTY(slave, termios(t, slave)))
	defer s.shutdown()
	defer s.Enter(ModePrompt).Close()

	if _, ok := s.ReadKey(30 * time.Millisecond); ok || !s.Live() {
		t.Fatal("an idle pty must time out and stay live")
	}
	unix.Write(master, []byte("\x1b[1;5Ca\x03\x0f"))
	for _, want := range []Key{Right, Char('a'), CtrlC, CtrlO} {
		if k, ok := s.ReadKey(time.Second); !ok || k != want {
			t.Fatalf("ReadKey = %v, %v; want %v", k, ok, want)
		}
	}
	// Output reaches the master with the newline still mapped to CRLF (OPOST untouched).
	if _, err := s.Out().Write([]byte("hi\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	deadline := time.Now().Add(time.Second)
	var got []byte
	for time.Now().Before(deadline) && len(got) < 4 {
		n, _ := unix.Read(master, buf)
		if n > 0 {
			got = append(got, buf[:n]...)
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if string(got) != "hi\r\n" {
		t.Errorf("master read %q, want %q", got, "hi\r\n")
	}
}

func TestAHungUpPtyEndsTheSession(t *testing.T) {
	master, slave := openPty(t)
	unix.SetNonblock(slave, true)
	s := newNativeSession(newPosixTTY(slave, termios(t, slave)))
	defer s.shutdown()
	unix.Close(master)
	done := make(chan bool, 1)
	go func() {
		_, ok := s.ReadKey(0)
		done <- ok
	}()
	select {
	case ok := <-done:
		if ok || s.Live() {
			t.Error("a hung-up terminal must read as dead")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a forever read on a hung-up pty never returned")
	}
}
