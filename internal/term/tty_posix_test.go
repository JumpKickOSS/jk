//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package term

import (
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The poll/read loop over a pipe: the states a pty shows — readable, idle, hung up — without a
// terminal. A pipe whose writer closed is what a closed pty master looks like to poll (POLLHUP)
// and to read (0 bytes).

func pipeTTY(t *testing.T, selectWait bool) (*posixTTY, int) {
	t.Helper()
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fds[0], true); err != nil {
		t.Fatal(err)
	}
	tty := newPosixTTY(fds[0], unix.Termios{})
	tty.selectWait.Store(selectWait)
	t.Cleanup(func() {
		tty.open.Store(false)
		unix.Close(fds[0])
	})
	return tty, fds[1]
}

func always() bool { return true }

// within fails the test if f does not return in d: a hang is the bug these tests guard.
func within(t *testing.T, d time.Duration, f func() int) int {
	t.Helper()
	done := make(chan int, 1)
	go func() { done <- f() }()
	select {
	case v := <-done:
		return v
	case <-time.After(d):
		t.Fatalf("did not return within %v", d)
		return 0
	}
}

func TestReadLoopOverAPipe(t *testing.T) {
	for _, selectWait := range []bool{false, true} {
		name := "poll"
		if selectWait {
			name = "select"
		}
		t.Run(name+"/a gone writer is dead, not a spin", func(t *testing.T) {
			tty, w := pipeTTY(t, selectWait)
			unix.Close(w)
			if got := within(t, 3*time.Second, func() int { return tty.readByte(0, always) }); got != readDead {
				t.Errorf("got %d, want dead", got)
			}
		})
		t.Run(name+"/buffered bytes arrive before the hang-up", func(t *testing.T) {
			tty, w := pipeTTY(t, selectWait)
			unix.Write(w, []byte{'q'})
			unix.Close(w)
			if got := within(t, 3*time.Second, func() int { return tty.readByte(time.Second, always) }); got != 'q' {
				t.Errorf("first %d, want 'q'", got)
			}
			start := time.Now()
			if got := within(t, 3*time.Second, func() int { return tty.readByte(time.Second, always) }); got != readDead {
				t.Errorf("then %d, want dead", got)
			}
			if time.Since(start) > 500*time.Millisecond {
				t.Error("a drained, hung-up descriptor waited out the timeout")
			}
		})
		t.Run(name+"/an idle descriptor times out", func(t *testing.T) {
			tty, w := pipeTTY(t, selectWait)
			defer unix.Close(w)
			start := time.Now()
			if got := within(t, 3*time.Second, func() int { return tty.readByte(60*time.Millisecond, always) }); got != readTimeout {
				t.Errorf("got %d, want timeout", got)
			}
			if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
				t.Errorf("returned after %v", elapsed)
			}
		})
		t.Run(name+"/a byte written mid-wait arrives", func(t *testing.T) {
			tty, w := pipeTTY(t, selectWait)
			defer unix.Close(w)
			time.AfterFunc(20*time.Millisecond, func() { unix.Write(w, []byte{0x0F}) })
			if got := within(t, 3*time.Second, func() int { return tty.readByte(0, always) }); got != 0x0F {
				t.Errorf("got %d", got)
			}
		})
	}
}

func TestReadStopsWhenNoLongerLive(t *testing.T) {
	tty, w := pipeTTY(t, false)
	defer unix.Close(w)
	if got := tty.readByte(time.Second, func() bool { return false }); got != readTimeout {
		t.Errorf("got %d", got)
	}
}

func TestWriteFullyOverAPipe(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	unix.SetNonblock(fds[1], true)
	tty := newPosixTTY(fds[1], unix.Termios{})
	// More than a pipe buffer: the writer must wait on EAGAIN, not drop the tail.
	payload := make([]byte, 256*1024)
	for i := range payload {
		payload[i] = byte('a' + i%26)
	}
	got := make(chan int)
	go func() {
		buf := make([]byte, 64*1024)
		total := 0
		for total < len(payload) {
			n, err := unix.Read(fds[0], buf)
			if err == unix.EAGAIN || err == unix.EINTR {
				time.Sleep(time.Millisecond)
				continue
			}
			if n <= 0 {
				break
			}
			total += n
		}
		got <- total
	}()
	tty.write(payload, always)
	select {
	case n := <-got:
		if n != len(payload) {
			t.Errorf("read %d of %d bytes", n, len(payload))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("write stalled")
	}
}

func TestOnlyTheForegroundGroupOwnsTheTerminal(t *testing.T) {
	tests := []struct {
		terminal, own int
		want          bool
	}{
		{4242, 4242, true},
		{4242, 4243, false}, // a background job
		{-1, 4242, false},   // unknown
		{0, 0, false},
	}
	for _, tt := range tests {
		if got := isForeground(tt.terminal, tt.own); got != tt.want {
			t.Errorf("isForeground(%d, %d) = %v", tt.terminal, tt.own, got)
		}
	}
}

func TestTermiosModeBits(t *testing.T) {
	var original unix.Termios
	original.Lflag = unix.ICANON | unix.ECHO | unix.IEXTEN | unix.ISIG
	original.Iflag = unix.IXON | unix.IXOFF | unix.ICRNL | unix.INLCR | unix.BRKINT
	original.Oflag = unix.OPOST | unix.ONLCR
	original.Cc[unix.VMIN] = 0
	original.Cc[unix.VTIME] = 5

	for _, tt := range []struct {
		mode Mode
		isig bool
	}{{ModePrompt, false}, {ModePlanKeys, true}} {
		tio := original
		applyTermiosMode(&tio, tt.mode)
		if tio.Lflag&(unix.ICANON|unix.ECHO|unix.IEXTEN) != 0 {
			t.Errorf("%v: canonical, echo or IEXTEN left on", tt.mode)
		}
		if (tio.Lflag&unix.ISIG != 0) != tt.isig {
			t.Errorf("%v: ISIG %v, want %v", tt.mode, tio.Lflag&unix.ISIG != 0, tt.isig)
		}
		if tio.Iflag&(unix.IXON|unix.IXOFF|unix.ICRNL|unix.INLCR) != 0 {
			t.Errorf("%v: flow control or CR mapping left on", tt.mode)
		}
		if tio.Iflag&unix.BRKINT == 0 || tio.Oflag != original.Oflag {
			t.Errorf("%v: touched bits it does not own", tt.mode)
		}
		if tio.Cc[unix.VMIN] != 1 || tio.Cc[unix.VTIME] != 0 {
			t.Errorf("%v: VMIN %d VTIME %d", tt.mode, tio.Cc[unix.VMIN], tio.Cc[unix.VTIME])
		}
	}
	for _, m := range []Mode{ModeCooked, ModeInheritChild} {
		tio := original
		applyTermiosMode(&tio, m)
		if tio != original {
			t.Errorf("%v changed the original settings", m)
		}
	}
	// ISIG off in the original: plan keys still turns it on.
	tio := original
	tio.Lflag &^= unix.ISIG
	applyTermiosMode(&tio, ModePlanKeys)
	if tio.Lflag&unix.ISIG == 0 {
		t.Error("plan keys must turn ISIG on")
	}
}
