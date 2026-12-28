package transport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
	// Mode 2: an unelevated child client invoked by the Windows elevation tests.
	switch os.Getenv(winHelperEnv) {
	case "connect-other":
		// The elevated daemon's files, which this unelevated process never uses: its token may
		// not be read, so nothing of that daemon can be driven from here.
		p, _ := OtherPaths(os.Getenv("JKD_WIN_TEST_HOME"))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, terr := os.ReadFile(p.Token)
		c, err := rawConnect(ctx, p, transportTCP)
		if err == nil {
			c.Close()
			fmt.Print("connected")
			os.Exit(1)
		}
		var o Other
		others := OtherDaemons(os.Getenv("JKD_WIN_TEST_HOME"))
		if len(others) == 1 {
			o = others[0]
		}
		fmt.Printf("other=%d/%v/%d elevated=%v token-denied=%v connect: %v", o.PID, o.Elevated, len(others), osfile.IsElevated(), errors.Is(terr, fs.ErrPermission), err)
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
	_ = os.WriteFile(filepath.Join(home, fmt.Sprintf("spawned-%d.txt", os.Getpid())),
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

// An elevated client (an elevated terminal, an administrator's ssh login, a CI runner) starts and
// uses an elevated jkd, with its own files (jkd-elevated.*): its token carries the High label with
// no read-up, and every file the user owns, as an unelevated jk of the same home needs.
func TestElevatedClientSpawnsElevatedDaemon(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, hr, err := Dial(ctx, DialOptions{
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
	p := Paths(home)
	stopDaemonAtCleanup(t, p)

	if got := spawnedElevated(t, home, hr.PID); got != "true" {
		t.Fatalf("the jkd an elevated client spawned runs elevated = %q, want true", got)
	}
	if !p.Elevated || filepath.Base(p.Token) != "jkd-elevated.token" {
		t.Fatalf("an elevated process's daemon files: %+v", p)
	}
	for _, f := range []string{p.Dir, p.Endpoint, p.Token, p.PID, p.Log} {
		assertOwnedByCurrentUser(t, f)
	}
	f, err := osfile.Open(p.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := osfile.ElevatedOnly(f); err != nil {
		t.Errorf("the elevated jkd's token: %v", err)
	}
}

// spawnedElevated is what the fake jkd of pid recorded of its own elevation.
func spawnedElevated(t *testing.T, home string, pid int) string {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(home, fmt.Sprintf("spawned-%d.txt", pid)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(got))
}

// An elevated jkd and an unelevated one serve one home side by side, never across the line: the
// unelevated client may not read the elevated daemon's token (High, no read-up), so it cannot
// drive it, and its own Dial starts its own unelevated jkd (jkd.*), which the elevated client in
// turn never uses.
func TestElevatedDaemonRefusesUnelevatedClient(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, elevated, err := Dial(ctx, DialOptions{Home: home, Version: "1", Spawn: true, Exe: os.Args[0],
		Transport: transportTCP, ReadyTimeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("elevated Dial(Spawn): %v", err)
	}
	conn.Close()
	stopDaemonAtCleanup(t, Paths(home))
	other, _ := OtherPaths(home)
	stopDaemonAtCleanup(t, other)

	out, err := runDeElevatedHelper(t, "connect-other", home)
	if err != nil || !strings.HasPrefix(out, fmt.Sprintf("other=%d/true/1 elevated=false token-denied=true connect: ", elevated.PID)) {
		t.Fatalf("an unelevated client at the elevated jkd's files: err=%v out=%q, want its token denied", err, out)
	}
	if !strings.Contains(out, "no daemon answers") {
		t.Errorf("an unelevated client at the elevated jkd's files: %q, want no answer", out)
	}

	out, err = runDeElevatedHelper(t, "dial", home, "JKD_WIN_TEST_SPAWN=1")
	if err != nil {
		t.Fatalf("unelevated Dial(Spawn) beside an elevated jkd: %v (%s)", err, out)
	}
	var pid int
	if _, err := fmt.Sscanf(out, "ok pid=%d", &pid); err != nil || pid == elevated.PID {
		t.Fatalf("the unelevated client got %q, want a jkd of its own, not pid %d", out, elevated.PID)
	}
	if got := spawnedElevated(t, home, pid); got != "false" {
		t.Fatalf("the jkd an unelevated client spawned runs elevated = %q, want false", got)
	}
	if o := OtherDaemons(home); len(o) != 1 || o[0].PID != pid || o[0].Elevated {
		t.Errorf("OtherDaemons beside the unelevated jkd (pid %d): %+v", pid, o)
	}
	if ReadPID(other) != pid || ReadPID(Paths(home)) != elevated.PID {
		t.Fatalf("pid files: unelevated %d (want %d), elevated %d (want %d)", ReadPID(other), pid, ReadPID(Paths(home)), elevated.PID)
	}
	conn, again, err := Dial(ctx, DialOptions{Home: home, Version: "1", Transport: transportTCP})
	if err != nil || again.PID != elevated.PID {
		t.Fatalf("elevated Dial beside the unelevated jkd: %v, %+v; want pid %d", err, again, elevated.PID)
	}
	conn.Close()
}

// A token in the elevated daemon's place without the High label (written by a process that is
// not elevated: the user's unelevated processes may write in the daemon directory) is refused to
// the elevated client, which would otherwise hand its requests to whoever wrote it.
func TestUnlabelledElevatedTokenRefused(t *testing.T) {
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
	defer ln.Close()
	if err := WriteOwnerOnly(p.Endpoint, []byte(ln.Addr().String()+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := WriteOwnerOnly(p.Token, []byte("planted\n")); err != nil {
		t.Fatal(err)
	}
	_, err = Connect(context.Background(), home, transportTCP)
	if err == nil || errors.Is(err, errNoAnswer) || !strings.Contains(err.Error(), "High integrity label") {
		t.Fatalf("Connect over an unlabelled elevated token: %v, want the label refusal", err)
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

// stopDaemonAtCleanup stops the jkd p names, if one runs, before the test's temporary directory
// is removed, and waits for its process to exit: until it has, it holds the election lock and its
// log open, and Windows refuses their removal (testing's cleanup retries for two seconds only). It
// runs before t.TempDir's cleanup, registered earlier.
func stopDaemonAtCleanup(t *testing.T, p DaemonPaths) {
	t.Helper()
	t.Cleanup(func() {
		pid := ReadPID(p)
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
		if nc, err := rawConnect(ctx, p, transportTCP); err == nil {
			conn := rpc.NewConn(nc, nc, rpc.Options{Closer: nc})
			_ = conn.Call(ctx, "hello", protocol.HelloParams{Version: "1", Purpose: protocol.PurposeProbe}, nil)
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

// classifyConnect names what a connection attempt came to.
func classifyConnect(c net.Conn, err error) string {
	switch {
	case err == nil:
		c.Close()
		return "connected"
	case errors.Is(err, errNoAnswer):
		return "no answer"
	}
	return "failed: " + err.Error()
}

// A daemon file in the middle of its deletion (a jkd starting or stopping removes its endpoint and
// token; another handle keeps the file's name a moment longer) is waited out, not taken for an
// answer: the client found "Access is denied" and failed. Once the file is gone the
// client reports no daemon, as it does for a missing file, and Dial goes on to spawn or wait.
//
// No clock decides it: the hold is released from inside the client's wait (waitingOutDelete), on
// its second sight of the denial, so the client is known to have retried while the file was being
// deleted; the bound is widened past any scheduler stall, and the open that ends the wait must be
// the one that found the file gone, not the bound giving up.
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
			var once sync.Once
			defer once.Do(release)
			seen := 0
			oldHook, oldWithin := waitingOutDelete, deletingWithin
			t.Cleanup(func() { waitingOutDelete, deletingWithin = oldHook, oldWithin })
			deletingWithin = time.Minute
			waitingOutDelete = func(path string) {
				if path != file {
					return
				}
				if seen++; seen == 2 {
					once.Do(release)
				}
			}
			c, err := Connect(context.Background(), home, transportTCP)
			got := classifyConnect(c, err)
			if _, serr := os.Lstat(file); errors.Is(serr, os.ErrNotExist) {
				got += "; gone"
			} else {
				got += "; still being deleted"
			}
			if got != "no answer; gone" {
				t.Fatalf("connect while the %s was being deleted: %s, want no answer once it is gone", tc.name, got)
			}
			if seen < 2 {
				t.Fatalf("the client saw the %s being deleted %d times, want it to wait (2 or more)", tc.name, seen)
			}
			if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("connect while the %s was being deleted: %v, want the wait to end on the file gone", tc.name, err)
			}
		})
	}
}

// A home outside a user's profile inherits rights for everyone who can log in. jk takes them away,
// from what an installer put in the home before the first start too, and from what is made in it later.
func TestTheHomeIsItsUsersAlone(t *testing.T) {
	outside := t.TempDir()
	if out, err := exec.Command("icacls", outside, "/grant", "*S-1-1-0:(OI)(CI)M").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
	home := filepath.Join(outside, "home")
	exe := filepath.Join(home, "bin", "jk.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if osfile.OpenToOthers(exe, osfile.WriteAccess) == nil {
		t.Fatal("what is made here is not open to others, and this test shows nothing")
	}
	ln, err := Listen(ListenOptions{Home: home, Transport: transportTCP})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	later := filepath.Join(home, "journal", "a", "record.json")
	if err := os.MkdirAll(filepath.Dir(later), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(later, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{home, filepath.Dir(exe), exe, filepath.Join(home, "journal"), later} {
		if err := osfile.OpenToOthers(p, osfile.ReadAccess|osfile.WriteAccess); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	if osfile.OpenToOthers(outside, osfile.WriteAccess) == nil {
		t.Error("the folder the home is in was changed")
	}
}
