package transport

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

const (
	transportUnix = "unix"
	transportTCP  = "tcp"
)

// ErrAlreadyRunning is returned by Listen when another daemon holds the home's election lock.
var ErrAlreadyRunning = errors.New("transport: another jkd serves this home")

// resolveTransport picks the transport: an explicit choice, else $JK_DAEMON_TRANSPORT, else the
// platform's default.
func resolveTransport(explicit string) string {
	v := explicit
	if v == "" {
		v = os.Getenv(EnvTransport)
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case transportTCP:
		return transportTCP
	case transportUnix:
		return transportUnix
	}
	return defaultTransport
}

// ListenOptions configure Listen.
type ListenOptions struct {
	Home string // the jk home, required
	// Transport is "unix" or "tcp"; "" reads $JK_DAEMON_TRANSPORT, else the platform default.
	Transport string
	// AuthTimeout bounds a TCP client's handshake; zero means AuthTimeout.
	AuthTimeout time.Duration
}

// Listener is the daemon's end: it hands out connections that are already authenticated.
type Listener interface {
	// Accept waits for the next client. After Close it returns an error wrapping net.ErrClosed.
	Accept() (net.Conn, error)
	// Close stops accepting, removes the socket, endpoint, token and pid files, and releases the
	// election, in that order. Connections already accepted stay open. Safe to call twice.
	Close() error
	// Addr is the socket path or the loopback address.
	Addr() string
	// Transport is "unix" or "tcp".
	Transport() string
	// Paths are the files of the home this listener serves.
	Paths() DaemonPaths
}

// Listen wins the home's election and binds the daemon's endpoint. It returns ErrAlreadyRunning
// when another daemon serves the home.
func Listen(o ListenOptions) (Listener, error) {
	if o.Home == "" {
		return nil, errors.New("transport: no jk home named")
	}
	p := Paths(o.Home)
	kind := resolveTransport(o.Transport)
	if err := elevatedTransport(kind); err != nil {
		return nil, err
	}
	lockFile, ok, err := elect(p)
	if err != nil {
		return nil, fmt.Errorf("transport: daemon directory %s: %w", p.Dir, err)
	}
	if !ok {
		return nil, ErrAlreadyRunning
	}
	l := &listener{paths: p, kind: kind, lock: lockFile, conns: make(chan net.Conn), closed: make(chan struct{})}
	l.authTimeout = o.AuthTimeout
	if l.authTimeout <= 0 {
		l.authTimeout = AuthTimeout
	}
	if err := l.bind(); err != nil {
		l.release()
		return nil, err
	}
	go l.acceptLoop()
	return l, nil
}

type listener struct {
	paths       DaemonPaths
	kind        string
	lock        *os.File
	ln          net.Listener
	token       string
	authTimeout time.Duration

	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
	acceptErr error
	mu        sync.Mutex
}

func (l *listener) bind() error {
	p := l.paths
	// Holding the lock proves no live daemon owns these files: whatever is left is a crashed
	// predecessor's.
	for _, f := range []string{p.Endpoint, p.Token, p.PID} {
		_ = os.Remove(f)
	}
	switch l.kind {
	case transportUnix:
		if err := checkSocketPath(p); err != nil {
			return err
		}
		if filepath.Dir(p.Socket) != p.Dir {
			if err := ensurePrivateDir(filepath.Dir(p.Socket)); err != nil {
				return socketDirError(p, err)
			}
		}
		if fi, err := os.Lstat(p.Socket); err == nil {
			if fi.Mode()&fs.ModeSocket == 0 {
				return fmt.Errorf("transport: %s exists and is not a socket", p.Socket)
			}
			if err := os.Remove(p.Socket); err != nil {
				return fmt.Errorf("transport: stale socket: %w", err)
			}
		}
		ln, err := net.Listen("unix", p.Socket)
		if err != nil {
			return fmt.Errorf("transport: bind %s: %w", p.Socket, err)
		}
		if err := restrictSocket(p.Socket); err != nil {
			ln.Close()
			return fmt.Errorf("transport: socket permissions: %w", err)
		}
		l.ln = ln
	default:
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return fmt.Errorf("transport: bind loopback: %w", err)
		}
		l.ln = ln
		l.token = NewToken()
		// The token before the endpoint: a client that sees the endpoint finds the token.
		if err := writeFileAtomicWith(p.Token, bytesOf([]byte(l.token+"\n")), restrictDaemonSecret); err != nil {
			ln.Close()
			return fmt.Errorf("transport: token: %w", err)
		}
		if err := writeFileAtomic(p.Endpoint, []byte(ln.Addr().String()+"\n")); err != nil {
			ln.Close()
			return fmt.Errorf("transport: endpoint: %w", err)
		}
	}
	if err := writeFileAtomic(p.PID, []byte(strconv.Itoa(os.Getpid())+"\n")); err != nil {
		l.ln.Close()
		return fmt.Errorf("transport: pid file: %w", err)
	}
	if err := l.record(); err != nil {
		l.ln.Close()
		return fmt.Errorf("transport: environment file: %w", err)
	}
	return nil
}

// passes reports whether an accept that failed with err may succeed a moment later, as the
// connections to come will: the process or the system is short of descriptors or memory, or the
// client left before it was accepted.
func passes(err error) bool {
	var ne net.Error
	return errors.Is(err, syscall.ENOBUFS) || errors.Is(err, syscall.ENOMEM) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.As(err, &ne) && (ne.Timeout() || ne.Temporary()) // Temporary as net/http's Serve reads it
}

// maxAcceptWait bounds the wait between accepts that fail; it doubles from acceptWait.
const (
	acceptWait    = 5 * time.Millisecond
	maxAcceptWait = time.Second
)

func (l *listener) acceptLoop() {
	wait := acceptWait
	for {
		c, err := l.ln.Accept()
		if err == nil {
			wait = acceptWait
		}
		if err != nil {
			if passes(err) {
				// A daemon that stopped here would lose its warm hosts and graphs to one moment's
				// shortage.
				t := time.NewTimer(wait)
				select {
				case <-t.C:
				case <-l.closed:
					t.Stop()
				}
				wait = min(2*wait, maxAcceptWait)
				continue
			}
			l.mu.Lock()
			l.acceptErr = err
			l.mu.Unlock()
			l.Close()
			return
		}
		if l.kind == transportUnix {
			l.deliver(c)
			continue
		}
		go func() {
			if err := serverHandshake(c, l.token, l.authTimeout); err != nil {
				c.Close()
				return
			}
			l.deliver(c)
		}()
	}
}

func (l *listener) deliver(c net.Conn) {
	select {
	case l.conns <- c:
	case <-l.closed:
		c.Close()
	}
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		l.mu.Lock()
		err := l.acceptErr
		l.mu.Unlock()
		if err != nil && !errors.Is(err, net.ErrClosed) {
			return nil, fmt.Errorf("%w: %w", net.ErrClosed, err)
		}
		return nil, net.ErrClosed
	}
}

func (l *listener) Close() error {
	l.closeOnce.Do(func() {
		close(l.closed)
		if l.ln != nil {
			l.ln.Close()
		}
		if l.kind == transportUnix {
			_ = os.Remove(l.paths.Socket)
		}
		l.release()
	})
	return nil
}

// release removes the endpoint files and then gives up the election.
func (l *listener) release() {
	for _, f := range []string{l.paths.Endpoint, l.paths.Token, l.paths.PID} {
		_ = os.Remove(f)
	}
	if now := time.Now(); l.paths.ContainerID != "" {
		_ = os.Chtimes(l.paths.Record, now, now) // SweepGone counts from here
	}
	if l.lock != nil {
		unlock(l.lock)
		l.lock = nil
	}
}

func (l *listener) Addr() string {
	if l.kind == transportUnix {
		return l.paths.Socket
	}
	return l.ln.Addr().String()
}

func (l *listener) Transport() string  { return l.kind }
func (l *listener) Paths() DaemonPaths { return l.paths }

// WriteOwnerOnly writes a secret to path so only the current user can read it: through a
// temporary file beside it and a rename. On POSIX the file is 0600; on Windows, where mode bits
// mean nothing, the file is owned by the current user and gets a protected DACL granting the
// current user alone full access (inheriting nothing) before any byte is written.
func WriteOwnerOnly(path string, data []byte) error {
	return WriteOwnerOnlyFunc(path, bytesOf(data))
}

// WriteOwnerOnlyFunc is WriteOwnerOnly of what write writes, streamed to the file: a large file
// is never held whole in memory. An error from write leaves the old file in place.
func WriteOwnerOnlyFunc(path string, write func(io.Writer) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomicWith(path, write, restrictFile)
}

// WriteDaemonSecret writes a daemon authentication secret (e.g., jkd.http-token) owner-only, and
// on Windows when the daemon itself runs elevated also adds a High Mandatory Integrity Label with
// NO_READ_UP so unelevated processes of the same user cannot read the secret and escalate through
// the daemon.
func WriteDaemonSecret(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomicWith(path, bytesOf(data), restrictDaemonSecret)
}

// writeFileAtomic writes data owner-only beside path and renames it into place.
func writeFileAtomic(path string, data []byte) error {
	return writeFileAtomicWith(path, bytesOf(data), restrictFile)
}

// bytesOf is a write of data, for writeFileAtomicWith.
func bytesOf(data []byte) func(io.Writer) error {
	return func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}
}

func writeFileAtomicWith(path string, write func(io.Writer) error, restrict func(string) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Chmod(0o600)
	if err := restrict(tmp); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := write(f); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// readShared reads a file the daemon writes through a handle that shares delete (osfile.Open): on
// Windows one package os opens would make a daemon starting or stopping at that moment fail to
// remove the file, and then to replace it.
func readShared(path string) ([]byte, error) {
	f, err := osfile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// ReadPID returns the pid in the home's pid file, or 0.
func ReadPID(p DaemonPaths) int {
	b, err := readShared(p.PID)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}
