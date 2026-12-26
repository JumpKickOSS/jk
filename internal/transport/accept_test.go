package transport

import (
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

// flaky is a listener whose accepts fail with errs before one succeeds.
type flaky struct {
	net.Listener
	errs []error
	conn net.Conn
}

func (f *flaky) Accept() (net.Conn, error) {
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return nil, err
	}
	if c := f.conn; c != nil {
		f.conn = nil
		return c, nil
	}
	return nil, net.ErrClosed
}

func (f *flaky) Close() error { return nil }

// A moment without descriptors does not cost the daemon: the accept is tried again. An accept
// that fails for good ends it.
func TestAcceptOutlastsAShortage(t *testing.T) {
	op := func(e syscall.Errno) error {
		return &net.OpError{Op: "accept", Net: "unix", Err: os.NewSyscallError("accept4", e)}
	}
	for _, tc := range []struct {
		name string
		errs []error
		ok   bool
	}{
		{"out of descriptors", []error{op(syscall.EMFILE), op(syscall.ENFILE), op(syscall.EMFILE)}, true},
		{"the client left", []error{op(syscall.ECONNABORTED)}, true},
		{"out of memory", []error{op(syscall.ENOBUFS), op(syscall.ENOMEM)}, true},
		{"the socket is gone", []error{op(syscall.EBADF)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ours, theirs := net.Pipe()
			defer ours.Close()
			defer theirs.Close()
			l := &listener{kind: transportUnix, ln: &flaky{errs: tc.errs, conn: theirs}, conns: make(chan net.Conn), closed: make(chan struct{})}
			go l.acceptLoop()
			c, err := l.Accept()
			if (err == nil) != tc.ok {
				t.Fatalf("accept: %v, want a connection: %v", err, tc.ok)
			}
			if tc.ok && c != theirs {
				t.Error("another connection")
			}
			if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
				t.Errorf("after the listener closed: %v", err)
			}
		})
	}
}
