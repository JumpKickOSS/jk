package transport

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

func TestPaths(t *testing.T) {
	short := t.TempDir()
	if runtime.GOOS != "windows" && len(short) > 40 { // a runner's long temp directory: a home whose own socket path fits
		d, err := os.MkdirTemp("/tmp", "jk-paths-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		short = d
	}
	short = osfile.RealPath(short) // macOS's /tmp and /var are links
	long := filepath.Join(short, strings.Repeat("deep-directory-name/", 6))
	// A home reached through a link is named by its real path, so a client that spells it
	// through the link and one (or the daemon) that does not find the same socket.
	link := filepath.Join(short, "link")
	if err := os.Mkdir(filepath.Join(short, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := os.Symlink(filepath.Join(short, "real"), link)
	if err != nil && runtime.GOOS == "windows" {
		err = osfile.MakeJunction(filepath.Join(short, "real"), link) // a symbolic link takes a privilege there
	}
	linked := err == nil
	tests := []struct {
		name        string
		home        string
		wantHome    string
		wantInHome  bool // the socket sits in <home>/daemon
		checkLength bool
	}{
		{"explicit", short, short, true, false},
		{"long home moves the socket", long, long, false, true},
	}
	if linked {
		// The real home is longer than short: its socket stays in it only while it fits (Windows'
		// temporary directories are long, and an elevated daemon's socket name longer still).
		realHome, sock := filepath.Join(short, "real", "jk"), "jkd.sock"
		if osfile.IsElevated() {
			sock = "jkd-elevated.sock"
		}
		fits := len(filepath.Join(realHome, "daemon", sock)) <= socketPathLimit(runtime.GOOS)
		tests = append(tests, struct {
			name        string
			home        string
			wantHome    string
			wantInHome  bool
			checkLength bool
		}{"through a link", filepath.Join(link, "jk"), realHome, fits, false})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := Paths(tt.home)
			if p.Home != tt.wantHome || p.Dir != filepath.Join(tt.wantHome, "daemon") {
				t.Fatalf("home %q dir %q", p.Home, p.Dir)
			}
			for _, f := range []string{p.Lock, p.PID, p.Log, p.Token, p.Endpoint} {
				if filepath.Dir(f) != p.Dir {
					t.Fatalf("%s not in %s", f, p.Dir)
				}
			}
			if got := filepath.Dir(p.Socket) == p.Dir; got != tt.wantInHome {
				t.Fatalf("socket %s, in daemon dir = %v", p.Socket, got)
			}
			if len(p.Socket) > socketPathLimit(runtime.GOOS) {
				t.Fatalf("socket path %d bytes", len(p.Socket))
			}
			if Paths(tt.home) != p {
				t.Fatal("Paths is not deterministic")
			}
		})
	}
	if Paths(long).Socket == Paths(long+"x").Socket {
		t.Fatal("two homes share a short socket")
	}
}

// The short socket's place is a pure function of the daemon directory and the environment: the
// first of $XDG_RUNTIME_DIR, the temp directory and /tmp under which jk-<uid>/<hash>.sock fits the
// OS limit (107 bytes on Linux, 103 on macOS), else the home's own path, which Listen and Dial
// refuse.
func TestShortSocket(t *testing.T) {
	dir := "/home/someone/" + strings.Repeat("d", 100) + "/daemon"
	tail := filepath.Join("jk-"+userTag(), shortName(dir)+".sock")
	// base returns a directory whose socket path is exactly limit+over bytes long.
	base := func(limit, over int) string {
		n := limit + over - len(tail) - 1 - len("/r")
		return "/r" + strings.Repeat("x", n)
	}
	const linux, darwin = 107, 103
	tests := []struct {
		name                      string
		runtimeDir, tempDir, last string
		limit                     int
		want                      string // the base the socket goes under; "" for the home's own path
	}{
		{"runtime directory first", "/run/user/1000", "/var/tmp/t", "/tmp", linux, "/run/user/1000"},
		{"no runtime directory: the temp directory", "", "/var/tmp/t", "/tmp", linux, "/var/tmp/t"},
		{"runtime directory exactly at the limit", base(linux, 0), "/var/tmp/t", "/tmp", linux, base(linux, 0)},
		{"runtime directory one byte over: the temp directory", base(linux, 1), "/var/tmp/t", "/tmp", linux, "/var/tmp/t"},
		{"long temp directory, no runtime directory: /tmp", "", base(linux, 1), "/tmp", linux, "/tmp"},
		{"long temp directory and runtime directory: /tmp", base(linux, 1), base(linux, 20), "/tmp", linux, "/tmp"},
		{"temp directory exactly at the limit", "", base(linux, 0), "/tmp", linux, base(linux, 0)},
		{"macOS: fits Linux, not macOS's 103", "", base(linux, 0), "/tmp", darwin, "/tmp"},
		{"macOS: temp directory exactly at 103", "", base(darwin, 0), "/tmp", darwin, base(darwin, 0)},
		{"macOS: runtime directory one byte over", base(darwin, 1), "/private/var/folders/t", "/tmp", darwin, "/private/var/folders/t"},
		{"nothing fits and no last resort", "", base(linux, 1), "", linux, ""},
		{"nothing fits at all", base(darwin, 5), base(darwin, 1), base(darwin, 2), darwin, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shortSocket(dir, tt.runtimeDir, tt.tempDir, tt.last, tt.limit)
			want := filepath.Join(dir, "jkd.sock")
			if tt.want != "" {
				want = filepath.Join(tt.want, tail)
				if len(want) > tt.limit {
					t.Fatalf("case is wrong: %s is %d bytes, over %d", want, len(want), tt.limit)
				}
			}
			if got != want {
				t.Fatalf("got %s (%d bytes), want %s", got, len(got), want)
			}
			if again := shortSocket(dir, tt.runtimeDir, tt.tempDir, tt.last, tt.limit); again != got {
				t.Fatalf("not deterministic: %s then %s", got, again)
			}
			if tt.want != "" && shortSocket(dir+"x", tt.runtimeDir, tt.tempDir, tt.last, tt.limit) == got {
				t.Fatal("two daemon directories share a short socket")
			}
		})
	}
}

func TestSocketPathLimit(t *testing.T) {
	for goos, want := range map[string]int{"linux": 107, "darwin": 103, "ios": 103, "freebsd": 103, "windows": 107} {
		if got := socketPathLimit(goos); got != want {
			t.Errorf("%s: %d, want %d", goos, got, want)
		}
	}
}

// With no place short enough, Listen and Dial refuse the socket in one error that names the path,
// the limit and the remedy.
func TestSocketTooLong(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix socket transport on Windows")
	}
	home := filepath.Join(t.TempDir(), strings.Repeat("h", 110))
	p := Paths(home)
	if err := checkSocketPath(p); err != nil {
		t.Fatalf("Paths chose a socket that does not fit: %v", err)
	}
	p.Socket = filepath.Join(p.Dir, "jkd.sock")
	err := checkSocketPath(p)
	if err == nil {
		t.Fatal("a socket path over the limit passed")
	}
	limit := strconv.Itoa(socketPathLimit(runtime.GOOS))
	wants := []string{p.Socket, strconv.Itoa(len(p.Socket)) + " bytes", "limit of " + limit, "XDG_RUNTIME_DIR", "JK_HOME"}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	l := &listener{paths: p, kind: transportUnix}
	if berr := l.bind(); berr == nil || berr.Error() != err.Error() {
		t.Errorf("bind: %v", berr)
	}
	if _, cerr := rawConnect(context.Background(), p, transportUnix); cerr == nil || cerr.Error() != err.Error() {
		t.Errorf("connect: %v", cerr)
	}
}

func transports() []string {
	if runtime.GOOS == "windows" {
		return []string{transportTCP}
	}
	return []string{transportUnix, transportTCP}
}

func TestElection(t *testing.T) {
	for _, kind := range transports() {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			l1, err := Listen(ListenOptions{Home: home, Transport: kind})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Listen(ListenOptions{Home: home, Transport: kind}); !errors.Is(err, ErrAlreadyRunning) {
				t.Fatalf("second Listen: %v", err)
			}
			p := l1.Paths()
			if ReadPID(p) != os.Getpid() {
				t.Fatalf("pid file says %d", ReadPID(p))
			}
			if kind == transportTCP {
				if _, err := os.Stat(p.Token); err != nil {
					t.Fatalf("token: %v", err)
				}
				if fi, _ := os.Stat(p.Token); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
					t.Fatalf("token mode %v", fi.Mode())
				}
			} else if fi, err := os.Stat(p.Socket); err != nil || fi.Mode().Perm()&0o077 != 0 {
				t.Fatalf("socket %v %v", fi, err)
			}
			l1.Close()
			l1.Close() // twice is harmless
			for _, f := range []string{p.PID, p.Token, p.Endpoint, p.Socket} {
				if _, err := os.Stat(f); !os.IsNotExist(err) {
					t.Fatalf("%s left after Close: %v", f, err)
				}
			}
			if _, err := l1.Accept(); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Accept after Close: %v", err)
			}
			l2, err := Listen(ListenOptions{Home: home, Transport: kind})
			if err != nil {
				t.Fatalf("Listen after Close: %v", err)
			}
			l2.Close()
		})
	}
}

func TestStaleSocketRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix socket transport on Windows")
	}
	home := t.TempDir()
	p := Paths(home)
	if err := ensurePrivateDir(p.Dir); err != nil {
		t.Fatal(err)
	}
	// A crashed daemon: its socket file is still there, nothing listens, its pid file is stale.
	ul, err := net.ListenUnix("unix", &net.UnixAddr{Name: p.Socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ul.SetUnlinkOnClose(false)
	ul.Close()
	if err := os.WriteFile(p.PID, []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := Dial(ctx, DialOptions{Home: home, Version: "1"}); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("dial a stale socket: %v", err)
	}
	ln := serveHello(t, home, transportUnix, "1")
	if ReadPID(ln.Paths()) != os.Getpid() {
		t.Fatal("stale pid file not replaced")
	}
	conn, hr, err := Dial(ctx, DialOptions{Home: home, Version: "1"})
	if err != nil {
		t.Fatalf("dial after recovery: %v", err)
	}
	conn.Close()
	if hr.Version != "1" {
		t.Fatalf("hello %+v", hr)
	}
}

// A long home's socket lies in jk-<uid> under $XDG_RUNTIME_DIR (or the temp directory, or /tmp),
// which another user could have made first and listen in: the client refuses that directory when
// it is open to others, before it connects (and so before it sends its environment), and says how
// to get one of its own. The runtime directory is short whatever TMPDIR is (shortTempDir).
func TestDialRefusesAnOpenShortSocketDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix socket transport on Windows")
	}
	runtimeDir := shortTempDir(t)
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	home := filepath.Join(t.TempDir(), strings.Repeat("h", 110))
	p := Paths(home)
	short := filepath.Dir(p.Socket)
	// The directory opened below must be this test's own, never a shared jk-<uid>.
	if filepath.Dir(short) != runtimeDir {
		t.Fatalf("socket %s not under the runtime directory %s", p.Socket, runtimeDir)
	}
	// Someone else's stand-in: the directory open to all, a listener answering on the socket.
	if err := os.MkdirAll(short, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(short, 0o777); err != nil {
		t.Fatal(err)
	}
	ul, err := net.Listen("unix", p.Socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ul.Close()
	accepted := make(chan struct{}, 1)
	go func() {
		if c, err := ul.Accept(); err == nil {
			accepted <- struct{}{}
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err = Connect(ctx, home, transportUnix)
	if err == nil || !strings.Contains(err.Error(), "open to other users") ||
		!strings.Contains(err.Error(), socketRemedy) {
		t.Fatalf("connect through an open socket directory: %v", err)
	}
	select {
	case <-accepted:
		t.Fatal("the client connected to a socket in a directory others can write")
	case <-time.After(100 * time.Millisecond):
	}
	// Made private again, it connects.
	if err := os.Chmod(short, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := Connect(ctx, home, transportUnix)
	if err != nil {
		t.Fatalf("connect through a private socket directory: %v", err)
	}
	c.Close()
}

// shortTempDir is a new directory short enough to hold a socket two levels down whatever TMPDIR is:
// under the temp directory when that is short, else under /tmp. It is removed when the test ends.
func shortTempDir(t *testing.T) string {
	t.Helper()
	base := ""
	if len(os.TempDir()) > 40 {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "jkrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenRefusesNonSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix socket transport on Windows")
	}
	home := t.TempDir()
	p := Paths(home)
	_ = ensurePrivateDir(p.Dir)
	if err := os.WriteFile(p.Socket, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(ListenOptions{Home: home, Transport: transportUnix}); err == nil || errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("err = %v", err)
	}
	// The failed Listen released the election.
	if f, ok, err := tryLock(p.Lock); err != nil || !ok {
		t.Fatalf("lock still held: %v %v", ok, err)
	} else {
		unlock(f)
	}
}

func TestEnsurePrivateDirTightens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ACLs, not modes")
	}
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("mode %v", fi.Mode())
	}
	file := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(file, nil, 0o600)
	if err := ensurePrivateDir(file); err == nil {
		t.Fatal("a file passed as a private directory")
	}
}

func TestHandshake(t *testing.T) {
	tests := []struct {
		name        string
		clientToken string
		serverToken string
		clientErr   error // errors.Is target; nil means success
		serverErr   error
	}{
		{"matching tokens", "tok", "tok", nil, nil},
		{"client holds the wrong token", "bad", "tok", errNotDaemon, ErrAuth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			serr := make(chan error, 1)
			go func() {
				err := serverHandshake(b, tt.serverToken, time.Second)
				if err != nil {
					b.Close()
				}
				serr <- err
			}()
			cerr := clientHandshake(a, tt.clientToken, time.Second)
			if tt.clientErr == nil && cerr != nil || tt.clientErr != nil && !errors.Is(cerr, tt.clientErr) {
				t.Fatalf("client: %v, want %v", cerr, tt.clientErr)
			}
			if tt.clientErr != nil {
				a.Close()
			}
			if err := <-serr; tt.serverErr == nil && err != nil || tt.serverErr != nil && !errors.Is(err, tt.serverErr) {
				t.Fatalf("server: %v, want %v", err, tt.serverErr)
			}
		})
	}
	t.Run("server sends garbage", func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		go func() {
			_, _ = readAuth(b)
			b.Write([]byte(`{"type":"auth-ack","nonce":"x","proof":"forged"}` + "\n"))
		}()
		if err := clientHandshake(a, "tok", time.Second); !errors.Is(err, errNotDaemon) {
			t.Fatalf("err = %v", err)
		}
	})
	// A daemon that closes its listener while a client's connection waits to be served resets it
	// (on Windows always): that is a daemon going away, as a plain close is, not a failure.
	t.Run("daemon resets the connection", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = readAuth(c)
			_ = c.(*net.TCPConn).SetLinger(0)
			c.Close()
		}()
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := clientHandshake(c, "tok", 5*time.Second); !errors.Is(err, errNotDaemon) {
			t.Fatalf("err = %v, want errNotDaemon", err)
		}
	})
	t.Run("client sends garbage", func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		go func() { a.Write([]byte("{\"jsonrpc\":\"2.0\"}\n")); _, _ = readAuth(a); a.Close() }()
		if err := serverHandshake(b, "tok", time.Second); !errors.Is(err, ErrAuth) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("nothing after the proof is consumed", func(t *testing.T) {
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		go func() {
			if clientHandshake(a, "tok", time.Second) == nil {
				a.Write([]byte("NEXT\n"))
			}
		}()
		if err := serverHandshake(b, "tok", time.Second); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 5)
		if _, err := b.Read(buf); err != nil || string(buf) != "NEXT\n" {
			t.Fatalf("read %q %v", buf, err)
		}
	})
}

// serveHello listens on home and answers hello (with version) and ping; it pings each client back.
func serveHello(t *testing.T, home, kind, version string) Listener {
	t.Helper()
	ln, err := Listen(ListenOptions{Home: home, Transport: kind})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			m := rpc.NewMux()
			m.Register("hello", rpc.Typed(func(ctx context.Context, p protocol.HelloParams) (protocol.HelloResult, error) {
				if p.Purpose == protocol.PurposeConnect && p.Version != version {
					return protocol.HelloResult{}, rpc.Errorf(rpc.CodeVersionSkew, "skew")
				}
				return protocol.HelloResult{Version: version, PID: os.Getpid()}, nil
			}))
			m.Register("ping", rpc.Typed(func(ctx context.Context, _ protocol.PingParams) (protocol.PingResult, error) {
				return protocol.PingResult{}, nil
			}))
			conn := rpc.NewConn(c, c, rpc.Options{Handler: m, Closer: c})
			t.Cleanup(func() { conn.Close() })
		}
	}()
	return ln
}

func TestDial(t *testing.T) {
	for _, kind := range transports() {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, _, err := Dial(ctx, DialOptions{Home: home, Version: "1", Transport: kind}); !errors.Is(err, ErrNoDaemon) {
				t.Fatalf("no daemon: %v", err)
			}
			serveHello(t, home, kind, "1")
			conn, hr, err := Dial(ctx, DialOptions{Home: home, Version: "1", Transport: kind})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if hr.PID != os.Getpid() {
				t.Fatalf("hello %+v", hr)
			}
			if err := conn.Call(ctx, "ping", nil, nil); err != nil {
				t.Fatal(err)
			}
			if _, _, err := Dial(ctx, DialOptions{Home: home, Version: "2", Transport: kind}); !rpc.IsCode(err, rpc.CodeVersionSkew) {
				t.Fatalf("skew without spawn: %v", err)
			}
			if _, _, err := Dial(ctx, DialOptions{Home: home, Transport: kind}); err == nil {
				t.Fatal("a connect without a version was allowed")
			}
			if _, _, err := Dial(ctx, DialOptions{Home: home, Purpose: "bogus", Transport: kind}); err == nil {
				t.Fatal("bogus purpose allowed")
			}
		})
	}
}

func TestClientHandlerAnswersPing(t *testing.T) {
	h := clientHandler(nil)
	r, err := h.Handle(context.Background(), &rpc.Request{ID: []byte("1"), Method: "ping"})
	if err != nil || r == nil {
		t.Fatalf("ping: %v %v", r, err)
	}
	if _, err := h.Handle(context.Background(), &rpc.Request{ID: []byte("2"), Method: "env/ask"}); !rpc.IsCode(err, rpc.CodeMethodNotFound) {
		t.Fatalf("env/ask without handler: %v", err)
	}
}

func TestSpawnFailures(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, err := Dial(ctx, DialOptions{Home: home, Version: "1", Spawn: true, Exe: filepath.Join(home, "no-such-jkd")})
	if err == nil || !strings.Contains(err.Error(), "starting") {
		t.Fatalf("missing exe: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A daemon that dies at once fails the dial fast, with what it logged.
	script := filepath.Join(t.TempDir(), "jkd")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'cannot start: test' >&2\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	_, _, err = Dial(ctx, DialOptions{Home: home, Version: "1", Spawn: true, Exe: script})
	if err == nil || !strings.Contains(err.Error(), "exited before it was ready") || !strings.Contains(err.Error(), "cannot start: test") {
		t.Fatalf("dying daemon: %v", err)
	}
	if time.Since(t0) > 5*time.Second {
		t.Fatalf("took %s to notice", time.Since(t0))
	}
}

func TestDaemonExe(t *testing.T) {
	if got, _ := DaemonExe("/x/jk"); got != "/x/jk" {
		t.Fatalf("explicit: %s", got)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	if got, err := DaemonExe(""); err != nil || got != self {
		t.Fatalf("self: %s %v, want %s", got, err, self)
	}
}

// A daemon spawned from jkx (a hard link on Windows, which no link resolution turns into jk) is
// spawned from jk beside it: run as jkx, the executable is jk tool run.
func TestBesideJkx(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"jk", "jkx", "jk.exe", "jkx.exe"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	lone := t.TempDir()
	for _, tc := range []struct{ in, want string }{
		{filepath.Join(dir, "jk"), filepath.Join(dir, "jk")},
		{filepath.Join(dir, "jkx"), filepath.Join(dir, "jk")},
		{filepath.Join(dir, "jkx.exe"), filepath.Join(dir, "jk.exe")},
		{filepath.Join(dir, "jk.exe"), filepath.Join(dir, "jk.exe")},
		{filepath.Join(lone, "jkx"), filepath.Join(lone, "jkx")},
	} {
		if got := besideJkx(tc.in); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestResolveTransport(t *testing.T) {
	tests := []struct{ explicit, env, want string }{
		{"tcp", "", transportTCP},
		{"unix", "tcp", transportUnix},
		{"", "TCP", transportTCP},
		{"", " unix ", transportUnix},
		{"", "bogus", defaultTransport},
		{"", "", defaultTransport},
	}
	for _, tt := range tests {
		t.Setenv(EnvTransport, tt.env)
		if got := resolveTransport(tt.explicit); got != tt.want {
			t.Errorf("resolve(%q) with env %q = %s, want %s", tt.explicit, tt.env, got, tt.want)
		}
	}
}

// TestDialStart: a Start that started the daemon (a service manager) replaces the spawn, and Dial
// waits as long as it says for the endpoint; a Start that declined or failed, or whose daemon
// stays silent that long, leaves the spawn.
// A jkd this Dial spawned that is not the daemon that answered (it lost the election, or is still
// starting when a concurrent spawn's winner answers) is stopped and reaped before Dial returns: on
// the Mac a loser still starting after TestSpawnEndToEnd stopped the winner wrote into the home
// as the test removed it, and one that late can win the election and serve a home nobody uses.
func TestDialDismissesItsChildWhenAnotherDaemonAnswers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in daemon is a shell script")
	}
	home := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := filepath.Join(t.TempDir(), "jkd")
	// A daemon that never reaches the election: it records its pid and sleeps.
	body := "#!/bin/sh\necho $$ > '" + pidFile + "'\nexec sleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Another client's daemon wins once the child is running.
	go func() {
		for ctx.Err() == nil {
			if b, err := os.ReadFile(pidFile); err == nil && len(bytes.TrimSpace(b)) > 0 {
				serveHello(t, home, defaultTransport, "1")
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	conn, hr, err := Dial(ctx, DialOptions{Home: home, Version: "1", Spawn: true, Exe: script})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	b, _ := os.ReadFile(pidFile)
	pid, err := strconv.Atoi(string(bytes.TrimSpace(b)))
	if err != nil {
		t.Fatalf("child pid %q: %v", b, err)
	}
	if hr.PID == pid {
		t.Fatalf("the child answered (pid %d)", pid)
	}
	p, _ := os.FindProcess(pid)
	if err := p.Signal(syscall.Signal(0)); err == nil {
		_ = p.Kill()
		t.Fatalf("the spawned jkd (pid %d) outlived a Dial another daemon (pid %d) answered", pid, hr.PID)
	}
}

func TestDialStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cases := []struct {
		name string
		wait time.Duration
		err  error
		// serve: Start brings up the daemon itself.
		serve     bool
		wantSpawn bool
	}{
		{name: "started", wait: 5 * time.Second, serve: true},
		{name: "declined", wantSpawn: true},
		{name: "manager failed", wait: 5 * time.Second, err: errors.New("no user bus"), wantSpawn: true},
		{name: "silent", wait: 200 * time.Millisecond, wantSpawn: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			calls := 0
			start := func(context.Context) (time.Duration, error) {
				calls++
				if c.serve {
					go func() {
						time.Sleep(50 * time.Millisecond)
						serveHello(t, home, defaultTransport, "1")
					}()
				}
				return c.wait, c.err
			}
			missing := filepath.Join(home, "no-such-jkd")
			_, _, err := Dial(ctx, DialOptions{Home: home, Version: "1", Spawn: true, Exe: missing, Start: start})
			if calls != 1 {
				t.Fatalf("Start called %d times", calls)
			}
			spawned := err != nil && strings.Contains(err.Error(), "starting "+missing)
			if spawned != c.wantSpawn {
				t.Fatalf("spawned %v, want %v (err %v)", spawned, c.wantSpawn, err)
			}
			if !c.wantSpawn && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDaemonArgsAndEnv(t *testing.T) {
	home := t.TempDir()
	for _, tt := range []struct {
		got  []string
		role string
	}{{DaemonArgs(home), "run"}, {SuperviseArgs(home), "supervise"}} {
		if want := []string{"daemon", tt.role, "--home", Paths(home).Home}; !slices.Equal(tt.got, want) {
			t.Errorf("args %q, want %q", tt.got, want)
		}
	}
	env := DaemonEnv([]string{"PATH=/bin", "SECRET_TOKEN=x", "JK_PACKS=/p"}, home)
	joined := strings.Join(env, "\n")
	for _, want := range []string{"PATH=/bin", "JK_PACKS=/p", EnvTransport + "=", EnvHome + "=" + Paths(home).Home} {
		if !strings.Contains(joined, want) {
			t.Errorf("env lacks %q: %q", want, env)
		}
	}
	if strings.Contains(joined, "SECRET_TOKEN") {
		t.Errorf("env keeps a secret: %q", env)
	}
	// A setting of the command that starts jkd is that command's, its proxies and remote cache too; the background update's switch and
	// what jkd reads for itself are the daemon's.
	got := DaemonEnv([]string{"JK_OFFLINE=1", "JK_TOOLCHAIN_DOWNLOAD=0", "JK_TOOLCHAIN_DOWNLOAD_FROM=/w/jk.toml", "JK_FORCE=1",
		"JK_QUIET=1", "JK_CACHE_REMOTE=https://cache.example/jk", "JK_CACHE_REMOTE_TOKEN=t", "JK_CACHE_REMOTE_WRITE=1", "JK_CACHE_KEY_SEED=s",
		"HTTPS_PROXY=http://ann:pw@proxy:3128", "no_proxy=corp", "JK_AUTO_UPDATE=0", "JK_HTTP=0"}, home)
	if want := []string{"JK_AUTO_UPDATE=0", "JK_HTTP=0", EnvTransport + "=" + resolveTransport(""), EnvHome + "=" + Paths(home).Home}; !slices.Equal(got, want) {
		t.Errorf("env %q, want %q", got, want)
	}
}
