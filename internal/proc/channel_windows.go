package proc

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pipeEnd is this process's end of a named pipe: usable once the child opened the other. A read or
// a write before that waits for it.
type pipeEnd struct {
	h    windows.Handle
	stop windows.Handle // an event: nobody will open the pipe, or this end is closed

	ready chan struct{} // closed once f or err is set
	f     *os.File
	err   error

	mu     sync.Mutex
	closed bool
}

// NewChannel makes a channel for one child.
func NewChannel() (*Channel, error) {
	name := `\\.\pipe\jk-` + rand.Text()
	w, err := newPipeEnd(name+"-in", windows.PIPE_ACCESS_OUTBOUND)
	if err != nil {
		return nil, err
	}
	r, err := newPipeEnd(name+"-out", windows.PIPE_ACCESS_INBOUND)
	if err != nil {
		w.Close()
		return nil, err
	}
	return &Channel{r: r, w: w, in: name + "-in", out: name + "-out"}, nil
}

func newPipeEnd(name string, access uint32) (*pipeEnd, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + tu.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	const size = 64 << 10
	h, err := windows.CreateNamedPipe(path, access|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, size, size, 0, &sa)
	if err != nil {
		return nil, fmt.Errorf("create pipe: %w", err)
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	e := &pipeEnd{h: h, stop: stop, ready: make(chan struct{})}
	go e.accept()
	return e, nil
}

// accept waits for the child to open the pipe, or for stop.
func (e *pipeEnd) accept() {
	defer close(e.ready)
	if err := e.connect(); err != nil {
		windows.CloseHandle(e.h)
		e.err = err
		return
	}
	e.f = os.NewFile(uintptr(e.h), "pipe")
}

func (e *pipeEnd) connect() error {
	opened, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(opened)
	ov := &windows.Overlapped{HEvent: opened}
	switch err := windows.ConnectNamedPipe(e.h, ov); {
	case err == nil, errors.Is(err, windows.ERROR_PIPE_CONNECTED):
		return nil
	case !errors.Is(err, windows.ERROR_IO_PENDING):
		return err
	}
	which, err := windows.WaitForMultipleObjects([]windows.Handle{opened, e.stop}, false, windows.INFINITE)
	var n uint32
	if err != nil || which != windows.WAIT_OBJECT_0 {
		// The wait for a client may have ended meanwhile: then the pipe is as good as any.
		_ = windows.CancelIoEx(e.h, ov)
		if windows.GetOverlappedResult(e.h, ov, &n, true) == nil {
			return nil
		}
		return io.EOF
	}
	return windows.GetOverlappedResult(e.h, ov, &n, true)
}

func (e *pipeEnd) Read(p []byte) (int, error) {
	<-e.ready
	if e.err != nil {
		return 0, e.err
	}
	return e.f.Read(p)
}

func (e *pipeEnd) Write(p []byte) (int, error) {
	<-e.ready
	if e.err != nil {
		return 0, io.ErrClosedPipe
	}
	return e.f.Write(p)
}

func (e *pipeEnd) childEnded() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		_ = windows.SetEvent(e.stop)
	}
}

func (e *pipeEnd) Close() error {
	e.childEnded()
	<-e.ready
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	windows.CloseHandle(e.stop)
	if e.f == nil {
		return nil
	}
	return e.f.Close()
}
