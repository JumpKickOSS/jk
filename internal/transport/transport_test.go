package transport

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

func TestPaths(t *testing.T) {
	short := t.TempDir()
	long := filepath.Join(short, strings.Repeat("deep-directory-name/", 6))
	t.Setenv(EnvHome, short)
	tests := []struct {
		name        string
		home        string
		wantHome    string
		wantInHome  bool // the socket sits in <home>/daemon
		checkLength bool
	}{
		{"explicit", short, short, true, false},
		{"from JK_HOME", "", short, true, false},
		{"long home moves the socket", long, long, false, true},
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
			if len(p.Socket) > socketPathLimit() {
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

func TestDefaultHome(t *testing.T) {
	t.Setenv(EnvHome, "/some/where")
	if got := DefaultHome(); got != "/some/where" {
		t.Fatalf("got %q", got)
	}
	t.Setenv(EnvHome, "")
	if got := DefaultHome(); !strings.HasSuffix(got, ".jk") {
		t.Fatalf("got %q", got)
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

// A long home's socket lies under $XDG_RUNTIME_DIR (or the temp directory) in jk-<uid>, which
// another user could have made first and listen in: the client refuses that directory when it is
// open to others, before it connects (and so before it sends its environment).
func TestDialRefusesAnOpenShortSocketDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix socket transport on Windows")
	}
	runtimeDir, err := os.MkdirTemp("", "jkrt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(runtimeDir) })
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	home := filepath.Join(t.TempDir(), strings.Repeat("h", 110))
	p := Paths(home)
	if filepath.Dir(p.Socket) == p.Dir {
		t.Fatalf("socket %s not moved to the short root", p.Socket)
	}
	short := filepath.Dir(p.Socket)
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
	if err == nil || !strings.Contains(err.Error(), "open to other users") {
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
	t.Setenv(EnvDaemonExe, "")
	if got, _ := DaemonExe("/x/jkd"); got != "/x/jkd" {
		t.Fatalf("explicit: %s", got)
	}
	t.Setenv(EnvDaemonExe, "/env/jkd")
	if got, _ := DaemonExe(""); got != "/env/jkd" {
		t.Fatalf("env: %s", got)
	}
	t.Setenv(EnvDaemonExe, "")
	got, err := DaemonExe("")
	if err != nil || !strings.HasPrefix(filepath.Base(got), "jkd") {
		t.Fatalf("beside: %s %v", got, err)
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
	args := DaemonArgs(home)
	if len(args) != 3 || args[0] != "--home" || args[1] != Paths(home).Home || args[2] != "--foreground" {
		t.Fatalf("args %q", args)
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
}
