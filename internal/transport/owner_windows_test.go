package transport

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

const winHelperEnv = "JKD_WIN_TRANSPORT_HELPER"

func TestMain(m *testing.M) {
	// Mode 1: spawned by Dial(Spawn: true, Exe: os.Args[0]) as a minimal fake jkd.
	if len(os.Args) >= 5 && os.Args[1] == DaemonCommand && os.Args[2] == DaemonRun && os.Args[3] == "--home" {
		runFakeWinDaemon(os.Args[4])
		os.Exit(0)
	}
	// Mode 2: de-elevated child client invoked by the Windows elevation tests.
	switch os.Getenv(winHelperEnv) {
	case "connect":
		home := os.Getenv("JKD_WIN_TEST_HOME")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := Connect(ctx, home, transportTCP)
		if err != nil {
			fmt.Print(err.Error())
			os.Exit(1)
		}
		c.Close()
		fmt.Print("ok")
		os.Exit(0)
	case "rawconnect":
		// Says it is ready, waits for the go-ahead on stdin, then connects once.
		fmt.Println("ready")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Print(connectWhileDeleting(os.Getenv("JKD_WIN_TEST_HOME"), os.Getenv("JKD_WIN_TEST_FILE")))
		os.Exit(0)
	case "dial-unix":
		c, err := net.Dial("unix", os.Getenv("JKD_WIN_TEST_SOCKET"))
		if err != nil {
			fmt.Print(err.Error())
			os.Exit(1)
		}
		c.Close()
		fmt.Print("ok")
		os.Exit(0)
	case "dial":
		home := os.Getenv("JKD_WIN_TEST_HOME")
		spawn := os.Getenv("JKD_WIN_TEST_SPAWN") == "1"
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, hr, err := Dial(ctx, DialOptions{
			Home:         home,
			Version:      "1",
			Spawn:        spawn,
			Exe:          os.Args[0],
			Transport:    transportTCP,
			ReadyTimeout: 5 * time.Second,
		})
		if err != nil {
			fmt.Print(err.Error())
			os.Exit(1)
		}
		conn.Close()
		fmt.Printf("ok pid=%d", hr.PID)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runFakeWinDaemon(home string) {
	_ = os.WriteFile(filepath.Join(home, "spawned-elevated.txt"),
		[]byte(fmt.Sprintf("%v", osfile.IsElevated())), 0o600)
	ln, err := Listen(ListenOptions{Home: home, Transport: transportTCP})
	if err != nil {
		if errors.Is(err, ErrAlreadyRunning) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer ln.Close()
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			ln.Close()
		}
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(nc interface {
			Read([]byte) (int, error)
			Write([]byte) (int, error)
			Close() error
		}) {
			h := rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
				switch req.Method {
				case "hello":
					return protocol.HelloResult{Version: "1", PID: os.Getpid()}, nil
				case "daemon/shutdown":
					ln.Close()
					select {
					case <-done:
					default:
						close(done)
					}
					return map[string]any{}, nil
				default:
					return nil, rpc.Errorf(rpc.CodeMethodNotFound, "unknown %s", req.Method)
				}
			})
			rc := rpc.NewConn(nc, nc, rpc.Options{Handler: h, Closer: nc})
			<-rc.Done()
		}(c)
	}
}

func assertOwnedByCurrentUser(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetNamedSecurityInfo(%s): %v", path, err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatalf("Owner(%s): %v", path, err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if me := tu.User.Sid; !windows.EqualSid(owner, me) {
		t.Fatalf("%s owner %v, want user %v", path, owner, me)
	}
}

func runDeElevatedHelper(t *testing.T, mode, home string, extraEnv ...string) (string, error) {
	t.Helper()
	tok, err := osfile.DeElevatedToken()
	if err != nil {
		t.Fatal(err)
	}
	if tok == 0 {
		t.Fatal("DeElevatedToken returned 0 while elevated")
	}
	defer tok.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), append([]string{
		winHelperEnv + "=" + mode,
		"JKD_WIN_TEST_HOME=" + home,
	}, extraEnv...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// The daemon directory, and the home it is made in, belong to the user even when an elevated
// process made them (whose objects the Administrators group owns by default): the same user's jkd
// without elevation must accept them. Run elevated (an administrator's ssh session, CI's runner)
// this is the case that failed.
func TestPrivateDirOwnedByTheUser(t *testing.T) {
	home := filepath.Join(t.TempDir(), "new", "home")
	dir := filepath.Join(home, "daemon")
	if err := ensurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	// The directories made on the way, the home a first run makes among them, are the user's too.
	assertOwnedByCurrentUser(t, home)
	assertOwnedByCurrentUser(t, filepath.Dir(home))
	assertOwnedByCurrentUser(t, dir)
	if err := checkPrivateDir(dir); err != nil {
		t.Fatal(err)
	}
}

// WriteOwnerOnly sets the file's owner to the current user even when an elevated process writes
// it, so files like jkd.endpoint, jkd.token, logins and tool records are never left owned by
// BUILTIN\Administrators (S-1-5-32-544).
func TestWriteOwnerOnlyOwnedByTheUser(t *testing.T) {
	f := filepath.Join(t.TempDir(), "daemon", "jkd.endpoint")
	if err := WriteOwnerOnly(f, []byte("127.0.0.1:12345\n")); err != nil {
		t.Fatal(err)
	}
	assertOwnedByCurrentUser(t, f)
}

// When an elevated client (e.g., an administrator's OpenSSH session) spawns jkd on Windows, jkd is
// started with a Medium-integrity LUA token so builds run unprivileged, every daemon file belongs
// to the user, and an unelevated jk in a normal terminal connects to the same daemon.
func TestElevatedClientSpawnsUnelevatedDaemon(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := Dial(ctx, DialOptions{
		Home:         home,
		Version:      "1",
		Spawn:        true,
		Exe:          os.Args[0],
		Transport:    transportTCP,
		ReadyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("elevated Dial(Spawn): %v", err)
	}
	conn.Close()
	stopDaemonAtCleanup(t, home)

	got, err := os.ReadFile(filepath.Join(home, "spawned-elevated.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "false" {
		t.Fatalf("spawned jkd elevated = %q, want false", string(got))
	}
	p := Paths(home)
	for _, f := range []string{p.Dir, p.Endpoint, p.Token, p.PID, p.Log} {
		assertOwnedByCurrentUser(t, f)
	}

	out, err := runDeElevatedHelper(t, "dial", home, "JKD_WIN_TEST_SPAWN=0")
	if err != nil {
		t.Fatalf("unelevated client could not connect to spawned daemon: %v (%s)", err, out)
	}
}

// When jkd itself runs elevated (e.g., started directly from an elevated terminal), its token carries
// a High NO_READ_UP label: another elevated client connects, while an unelevated client refuses
// with an actionable error rather than escalating Medium->High.
func TestElevatedDaemonRefusesUnelevatedClient(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	ln, err := Listen(ListenOptions{Home: home, Transport: transportTCP})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	// Elevated client connects to the elevated daemon.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Connect(ctx, home, transportTCP)
	if err != nil {
		t.Fatalf("elevated Connect: %v", err)
	}
	c.Close()

	// Unelevated client is refused immediately with a clear message (Connect and Dial(Spawn: true)).
	out, err := runDeElevatedHelper(t, "connect", home)
	if err == nil || !strings.Contains(out, "runs elevated") {
		t.Fatalf("unelevated Connect: err=%v out=%q, want the runs-elevated refusal", err, out)
	}
	start := time.Now()
	out, err = runDeElevatedHelper(t, "dial", home, "JKD_WIN_TEST_SPAWN=1")
	if err == nil || !strings.Contains(out, "runs elevated") {
		t.Fatalf("unelevated Dial(Spawn): err=%v out=%q, want the runs-elevated refusal", err, out)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("unelevated Dial(Spawn) took %s; should fail fast without waiting for spawn", time.Since(start))
	}
}

// If an elevated jkd crashes and leaves behind a stale High-labeled jkd.token (with the election
// lock free), an unelevated jk treats it as no daemon and cleanly spawns an unelevated jkd that
// deletes the stale token.
func TestStaleElevatedTokenDoesNotBlockUnelevatedClient(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	p := Paths(home)
	if err := ensurePrivateDir(p.Dir); err != nil {
		t.Fatal(err)
	}
	if err := WriteOwnerOnly(p.Endpoint, []byte("127.0.0.1:1\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteDaemonSecret(p.Token, []byte("stale-secret\n")); err != nil {
		t.Fatal(err)
	}

	stopDaemonAtCleanup(t, home)
	out, err := runDeElevatedHelper(t, "dial", home, "JKD_WIN_TEST_SPAWN=1")
	if err != nil {
		t.Fatalf("unelevated Dial(Spawn) over stale elevated token: %v (%s)", err, out)
	}
}

// An elevated daemon does not serve the unix transport: a socket has no token, and the user's
// unelevated processes can connect to a socket an elevated process made.
func TestElevatedDaemonRefusesUnixTransport(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	if _, err := Listen(ListenOptions{Home: t.TempDir(), Transport: transportUnix}); err == nil || !strings.Contains(err.Error(), "loopback TCP") {
		t.Fatalf("elevated Listen(unix) = %v, want a refusal", err)
	}
	// What the refusal guards against: a socket an elevated process made answers an unelevated one.
	f, err := os.CreateTemp("", "u*.sock") // short: a socket path holds 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	sock := f.Name()
	f.Close()
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no AF_UNIX here: %v", err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	out, err := runDeElevatedHelper(t, "dial-unix", "", "JKD_WIN_TEST_SOCKET="+sock)
	t.Logf("an unelevated process connecting to an elevated process's socket: err=%v out=%q", err, out)
}

// A stale token an unelevated client may not read, with a live process at the endpoint that is
// not jkd's (the lock is free): the client is not told an elevated jkd runs unless something
// listens there, and with nothing listening it spawns a jkd of its own without touching the lock.
func TestUnreadableTokenWithNothingListeningIsStale(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	p := Paths(home)
	if err := ensurePrivateDir(p.Dir); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	if err := WriteOwnerOnly(p.Endpoint, []byte(addr+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteDaemonSecret(p.Token, []byte("stale-secret\n")); err != nil {
		t.Fatal(err)
	}
	out, err := runDeElevatedHelper(t, "connect", home)
	if err == nil || strings.Contains(out, "runs elevated") || !strings.Contains(out, "gone") {
		t.Fatalf("unelevated Connect over a dead elevated jkd's token: err=%v out=%q, want no answer", err, out)
	}
}

// stopDaemonAtCleanup stops the jkd serving home, if one does, before the test's temporary
// directory is removed, and waits for its process to exit: until it has, it holds the election
// lock and its log open, and Windows refuses their removal (testing's cleanup retries for two
// seconds only). It runs before t.TempDir's cleanup, registered earlier.
func stopDaemonAtCleanup(t *testing.T, home string) {
	t.Helper()
	t.Cleanup(func() {
		pid := ReadPID(Paths(home))
		if pid == 0 {
			return
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			return // gone already
		}
		defer windows.CloseHandle(h)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if conn, _, err := Dial(ctx, DialOptions{Home: home, Version: "1", Transport: transportTCP}); err == nil {
			_ = conn.Call(ctx, "daemon/shutdown", protocol.ShutdownParams{Mode: "drain"}, nil)
			conn.Close()
		} else {
			t.Logf("stopping jkd (pid %d): %v", pid, err)
		}
		if ev, err := windows.WaitForSingleObject(h, 10_000); err != nil || ev != windows.WAIT_OBJECT_0 {
			t.Errorf("jkd (pid %d) still runs 10s after it was asked to stop (%v)", pid, err)
		}
	})
}

// holdDeleting puts path in the middle of its deletion until the returned func is called: marked
// for deletion (FileDispositionInfo, not the POSIX kind) while another handle keeps it open, so
// its name stays and every open of it is denied, as when an antivirus scan or another reader
// holds a file a daemon removes.
func holdDeleting(t *testing.T, path string) (release func()) {
	t.Helper()
	held, err := osfile.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		held.Close()
		t.Fatal(err)
	}
	del := uint32(1) // FILE_DISPOSITION_INFO.DeleteFile
	err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&del)), 4)
	windows.CloseHandle(h)
	if err != nil {
		held.Close()
		t.Fatal(err)
	}
	if f, err := osfile.Open(path); err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		if f != nil {
			f.Close()
		}
		held.Close()
		t.Fatalf("open of a file being deleted: %v, want Access is denied", err)
	}
	return func() { held.Close() }
}

// connectWhileDeleting connects to home's daemon once and says what it came to, and whether file
// (one being deleted when it began) was gone by then.
func connectWhileDeleting(home, file string) string {
	got := classifyConnect(Connect(context.Background(), home, transportTCP))
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		return got + "; gone"
	}
	return got + "; still being deleted"
}

// classifyConnect names what a connection attempt came to.
func classifyConnect(c net.Conn, err error) string {
	switch {
	case err == nil:
		c.Close()
		return "connected"
	case errors.Is(err, errNoAnswer):
		return "no answer"
	case errors.Is(err, ErrRefused):
		return "refused: " + err.Error()
	}
	return "failed: " + err.Error()
}

// A daemon file in the middle of its deletion (a jkd starting or stopping removes its endpoint and
// token; another handle keeps the file's name a moment longer) is waited out, not taken for an
// answer: the client found "Access is denied" and failed, or took the unreadable token for an
// elevated jkd's and refused to use a daemon that runs unelevated. Once the file is gone the
// client reports no daemon, as it does for a missing file, and Dial goes on to spawn or wait.
func TestDaemonFileBeingDeletedIsWaitedOut(t *testing.T) {
	for _, tc := range []struct {
		name string
		file func(DaemonPaths) string
	}{
		{"endpoint", func(p DaemonPaths) string { return p.Endpoint }},
		{"token", func(p DaemonPaths) string { return p.Token }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			ln, err := Listen(ListenOptions{Home: home, Transport: transportTCP})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			go func() {
				for {
					c, err := ln.Accept()
					if err != nil {
						return
					}
					c.Close()
				}
			}()
			file := tc.file(Paths(home))
			release := holdDeleting(t, file)
			const hold = 60 * time.Millisecond
			// An elevated session's client runs unelevated (an unreadable token is what an
			// elevated jkd leaves it), an unelevated session's in the test.
			var got string
			if osfile.IsElevated() {
				got = runHeldHelper(t, home, file, hold, release)
			} else {
				done := make(chan string, 1)
				go func() { done <- connectWhileDeleting(home, file) }()
				time.Sleep(hold)
				release()
				got = <-done
			}
			if got != "no answer; gone" {
				t.Fatalf("connect while the %s was being deleted: %s, want no answer once it is gone", tc.name, got)
			}
		})
	}
}

// runHeldHelper runs the "rawconnect" helper unelevated, lets it connect, releases the held file
// after hold, and returns what the helper's connection came to.
func runHeldHelper(t *testing.T, home, file string, hold time.Duration, release func()) string {
	t.Helper()
	tok, err := osfile.DeElevatedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer tok.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), winHelperEnv+"=rawconnect", "JKD_WIN_TEST_HOME="+home, "JKD_WIN_TEST_FILE="+file)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(stdout)
	if line, err := r.ReadString('\n'); err != nil || strings.TrimSpace(line) != "ready" {
		t.Fatalf("helper: %q, %v", line, err)
	}
	if _, err := stdin.Write([]byte("go\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(hold)
	release()
	out, _ := io.ReadAll(r)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper: %v (%s)", err, out)
	}
	return string(out)
}
