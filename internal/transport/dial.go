package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// ErrNoDaemon is returned by Dial when no daemon serves the home and Spawn is not set.
var ErrNoDaemon = errors.New("transport: no jkd is running for this home")

// DialOptions configure Dial.
type DialOptions struct {
	Home    string // the jk home, required
	Purpose string // protocol.PurposeConnect (default) or protocol.PurposeProbe
	// Spawn starts a daemon when none answers, and on version skew (connect only) drains the old
	// one and starts a successor.
	Spawn bool
	// Handler serves the daemon's calls to the client (env/ask) and its notifications (job/event).
	// A daemon "ping" is answered by the transport whatever Handler does.
	Handler rpc.Handler
	// Version is this client's version, sent in hello. Required for a connect.
	Version string

	// Optional.
	Client       *protocol.ClientInfo         // sent in hello
	Capabilities *protocol.ClientCapabilities // sent in hello
	UpdatesOff   string                       // sent in hello (protocol.HelloParams.UpdatesOff)
	Exe          string                       // the jk to spawn the daemon with; else this executable (DaemonExe)
	SpawnArgs    []string                     // extra arguments for a spawned daemon, after DaemonArgs
	Transport    string                       // "unix" or "tcp"; else $JK_DAEMON_TRANSPORT, else the platform's
	ReadyTimeout time.Duration                // how long a spawned daemon may take to accept; default 15s
	HelloTimeout time.Duration                // how long hello may take; default 10s

	// Start, when set, is tried before a spawn when no daemon answers: it starts the daemon some
	// other way (the service manager of an installed unit) and says how long Dial waits for the
	// endpoint before it spawns one after all; 0 or an error spawns at once. A takeover (version
	// skew, a draining daemon) always spawns: the old daemon still runs in the manager's unit
	// while it drains.
	Start func(ctx context.Context) (time.Duration, error)
}

const (
	defaultReadyTimeout = 15 * time.Second
	defaultHelloTimeout = 10 * time.Second
	maxTakeovers        = 2
)

// errNoAnswer: nothing serves the endpoint (no socket, refused, no endpoint file, a stale endpoint).
var errNoAnswer = errors.New("no daemon answers")

// Dial connects to the home's daemon, authenticates, and performs hello. See the package
// documentation for spawn and takeover.
func Dial(ctx context.Context, o DialOptions) (*rpc.Conn, *protocol.HelloResult, error) {
	if o.Purpose == "" {
		o.Purpose = protocol.PurposeConnect
	}
	if o.Purpose != protocol.PurposeConnect && o.Purpose != protocol.PurposeProbe {
		return nil, nil, fmt.Errorf("transport: unknown hello purpose %q", o.Purpose)
	}
	if o.Purpose == protocol.PurposeConnect && o.Version == "" {
		return nil, nil, errors.New("transport: a connect needs the client's version")
	}
	if o.ReadyTimeout <= 0 {
		o.ReadyTimeout = defaultReadyTimeout
	}
	if o.HelloTimeout <= 0 {
		o.HelloTimeout = defaultHelloTimeout
	}
	if o.Home == "" {
		return nil, nil, errors.New("transport: no jk home named")
	}
	p := Paths(o.Home)
	kind := resolveTransport(o.Transport)
	takeovers, spawned := 0, false
	// The jkds this Dial spawned. One that answered a hello is a daemon (it may be draining with
	// other clients' jobs) and is never dismissed; the rest are, once the daemon that answers is
	// known.
	var mine []*child
	answered := map[int]bool{}
	spawn := func(start func(context.Context, DialOptions, DaemonPaths, string) (*child, error)) error {
		c, err := start(ctx, o, p, kind)
		if c != nil {
			mine = append(mine, c)
		}
		return err
	}
	for {
		conn, hr, err := connectHello(ctx, o, p, kind)
		if hr != nil {
			answered[hr.PID] = true
		}
		switch {
		case err == nil && hr.Draining && o.Spawn && o.Purpose == protocol.PurposeConnect && takeovers < maxTakeovers:
			// Caught a daemon in the moment it began to drain: it no longer listens, start a successor.
			conn.Close()
			takeovers++
			if err := spawn(spawnAndWait); err != nil {
				return nil, nil, err
			}
			continue
		case err == nil:
			for _, c := range mine {
				if !answered[c.proc.Pid] {
					c.dismiss(hr.PID)
				}
			}
			return conn, hr, nil
		case errors.Is(err, errNoAnswer):
			if !o.Spawn || spawned {
				if spawned {
					return nil, nil, fmt.Errorf("transport: spawned jkd stopped answering: %w", err)
				}
				return nil, nil, fmt.Errorf("%w (%s)", ErrNoDaemon, p.Home)
			}
			spawned = true
			if err := spawn(startAndWait); err != nil {
				return nil, nil, err
			}
		case rpc.IsCode(err, rpc.CodeVersionSkew):
			if !o.Spawn || takeovers >= maxTakeovers {
				if conn != nil {
					conn.Close()
				}
				return nil, nil, err
			}
			takeovers++
			if err := askToDrain(ctx, conn, o); err != nil {
				return nil, nil, fmt.Errorf("transport: asking the jkd of another version to drain: %w", err)
			}
			if err := spawn(spawnAndWait); err != nil {
				return nil, nil, err
			}
		default:
			if conn != nil {
				conn.Close()
			}
			return nil, nil, err
		}
	}
}

// connectHello opens a connection and says hello. On version skew the open conn is returned with
// the error, for the takeover.
func connectHello(ctx context.Context, o DialOptions, p DaemonPaths, kind string) (*rpc.Conn, *protocol.HelloResult, error) {
	nc, err := rawConnect(ctx, p, kind)
	if err != nil {
		return nil, nil, err
	}
	conn := rpc.NewConn(nc, nc, rpc.Options{Handler: clientHandler(o.Handler), Closer: nc})
	params := protocol.HelloParams{Version: o.Version, Purpose: o.Purpose, Client: o.Client, Capabilities: o.Capabilities, UpdatesOff: o.UpdatesOff}
	hctx, cancel := context.WithTimeout(ctx, o.HelloTimeout)
	defer cancel()
	var hr protocol.HelloResult
	if err := conn.Call(hctx, "hello", params, &hr); err != nil {
		if rpc.IsCode(err, rpc.CodeVersionSkew) {
			return conn, nil, err
		}
		conn.Close()
		if errors.Is(err, rpc.ErrClosed) {
			// Accepted and closed at once: a daemon that is exiting.
			return nil, nil, fmt.Errorf("%w: %w", errNoAnswer, err)
		}
		return nil, nil, fmt.Errorf("transport: hello: %w", err)
	}
	return conn, &hr, nil
}

// rawConnect opens and (on TCP) authenticates a connection, or returns errNoAnswer.
// Connect opens a raw connection to the daemon of home over transport ("" for the platform's:
// a Unix socket, loopback TCP with the token handshake on Windows), before any hello: for tests
// and tools that speak the protocol themselves. It starts no daemon.
func Connect(ctx context.Context, home, transport string) (net.Conn, error) {
	return rawConnect(ctx, Paths(home), resolveTransport(transport))
}

func rawConnect(ctx context.Context, p DaemonPaths, kind string) (net.Conn, error) {
	var d net.Dialer
	if kind == transportUnix {
		if err := checkSocketPath(p); err != nil {
			return nil, err
		}
		// A socket outside the home (a long home's short link under $XDG_RUNTIME_DIR, the temp
		// directory or /tmp) lies in a directory another user may have made first: answering this
		// client would hand them its environment and its questions. The daemon refuses such a
		// directory when it binds; the client refuses it before it connects.
		if dir := filepath.Dir(p.Socket); dir != p.Dir {
			if err := checkPrivateDir(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, socketDirError(p, err)
			}
			if err := ownedByMe(p.Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("transport: socket: %w", err)
			}
		}
		c, err := d.DialContext(ctx, "unix", p.Socket)
		if err != nil {
			if isRefused(err) {
				return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
			}
			return nil, fmt.Errorf("transport: connect %s: %w", p.Socket, err)
		}
		return c, nil
	}
	// An endpoint and token another user wrote would let them answer this client (and its
	// env/ask questions): the directory is checked, then each file's owner on the handle it is
	// read through, and on Windows the elevated daemon's token's integrity label (checkSecret).
	if err := ownedByMe(p.Dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("transport: %w", err)
	}
	addrB, err := readOwned(p.Endpoint, nil)
	if err != nil {
		if nm := (*notMine)(nil); errors.As(err, &nm) {
			return nil, fmt.Errorf("transport: %w", err)
		}
		return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	addr := strings.TrimSpace(string(addrB))
	tokB, err := readOwned(p.Token, func(f *os.File) error { return checkSecret(p, f) })
	if err != nil {
		if nm := (*notMine)(nil); errors.As(err, &nm) {
			return nil, fmt.Errorf("transport: %w", err)
		}
		return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	token := strings.TrimSpace(string(tokB))
	if !isLoopback(addr) {
		return nil, fmt.Errorf("transport: endpoint %q is not a loopback address", addr)
	}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		if isRefused(err) {
			return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
		}
		return nil, fmt.Errorf("transport: connect %s: %w", addr, err)
	}
	if err := clientHandshake(c, token, AuthTimeout); err != nil {
		c.Close()
		if errors.Is(err, errNotDaemon) {
			return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
		}
		return nil, fmt.Errorf("transport: handshake: %w", err)
	}
	return c, nil
}

// notMine is a daemon file that is not this user's (readOwned); its text is the cause's.
type notMine struct{ err error }

func (e *notMine) Error() string { return e.err.Error() }
func (e *notMine) Unwrap() error { return e.err }

// deletingWithin bounds how long a daemon file may stay in the middle of its deletion (readOwned).
// A deletion that outlasts it reads as no daemon, as the file once gone does: Dial then spawns or
// keeps polling, so the bound only saves a round. A var so a test can take the clock out.
var deletingWithin = 100 * time.Millisecond

// waitingOutDelete, when set (tests), is called each time readOwned finds path being deleted and
// is about to try it again: the moment a test can end the deletion without racing the bound.
var waitingOutDelete func(path string)

// readOwned reads a daemon file through one handle (openDaemonFile: it shares delete and
// follows no link), failing with a notMine unless this user owns the file it is open on and check
// (when set) passes on it. An open refused because the file is being deleted at that moment
// (deleting) is tried again for up to deletingWithin: on Windows such a file denies every open of
// its name until the last handle to it closes, a daemon starting or stopping removes its endpoint,
// token and pid files, and a client waiting for the daemon reads them in a loop. It read "Access
// is denied" and failed where the file was a moment from gone. A denial that lasts is returned as
// it was, deletingWithin later.
func readOwned(path string, check func(*os.File) error) ([]byte, error) {
	deadline := time.Now().Add(deletingWithin)
	for {
		f, err := openDaemonFile(path)
		if err != nil {
			if deleting(err) && time.Now().Before(deadline) {
				if waitingOutDelete != nil {
					waitingOutDelete(path)
				}
				time.Sleep(time.Millisecond)
				continue
			}
			return nil, err
		}
		defer f.Close()
		if err := openedByMe(f); err != nil {
			return nil, &notMine{err}
		}
		if check != nil {
			if err := check(f); err != nil {
				return nil, &notMine{err}
			}
		}
		return io.ReadAll(f)
	}
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// askToDrain says hello again as a probe (always answered) and asks the daemon to drain. The
// daemon releases its endpoint before it answers.
func askToDrain(ctx context.Context, conn *rpc.Conn, o DialOptions) error {
	defer conn.Close()
	cctx, cancel := context.WithTimeout(ctx, o.HelloTimeout)
	defer cancel()
	if err := conn.Call(cctx, "hello", protocol.HelloParams{Version: o.Version, Purpose: protocol.PurposeProbe, Client: o.Client}, nil); err != nil {
		return err
	}
	return conn.Call(cctx, "daemon/shutdown", protocol.ShutdownParams{Mode: "drain"}, nil)
}

// clientHandler answers the daemon's ping and passes everything else to h.
func clientHandler(h rpc.Handler) rpc.Handler {
	return rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		if req.Method == "ping" && !req.IsNotification() {
			return protocol.PingResult{}, nil
		}
		if h == nil {
			if req.IsNotification() {
				return nil, nil
			}
			return nil, rpc.Errorf(rpc.CodeMethodNotFound, "method not found: %s", req.Method)
		}
		return h.Handle(ctx, req)
	})
}

// Other is the live daemon of a home's other elevation (OtherPaths).
type Other struct {
	PID      int  `json:"pid"`
	Elevated bool `json:"elevated"`
}

// OtherDaemon reports the daemon of home's other elevation when one runs: its endpoint, which
// this user owns, takes a connection. Its token is not read (an unelevated process may not read
// an elevated jkd's), so nothing is said to it; the connection is closed unauthenticated. ok is
// false outside Windows, and when none runs.
func OtherDaemon(home string) (o Other, ok bool) {
	p, ok := OtherPaths(home)
	if !ok {
		return Other{}, false
	}
	b, err := readOwned(p.Endpoint, nil)
	if err != nil {
		return Other{}, false
	}
	addr := strings.TrimSpace(string(b))
	if !isLoopback(addr) {
		return Other{}, false
	}
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return Other{}, false
	}
	c.Close()
	return Other{PID: ReadPID(p), Elevated: p.Elevated}, true
}
