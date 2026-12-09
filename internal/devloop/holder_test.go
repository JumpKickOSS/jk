package devloop

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// serve answers 200 on a loopback port until the test ends; port 0 picks one.
func serve(t *testing.T, port int, body string) (int, func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, body) })}
	go srv.Serve(l)
	var once sync.Once
	stop := func() { once.Do(func() { srv.Close() }) }
	t.Cleanup(stop)
	return l.Addr().(*net.TCPAddr).Port, stop
}

// The OS's own table names this process as the holder of a port it listens on.
func TestListenersNameThisProcess(t *testing.T) {
	port, _ := serve(t, 0, "x")
	ls, err := listeners(port, true)
	if err != nil {
		t.Fatal(err)
	}
	h := takenBy(port, listeners, tick, tick)
	if h == nil || len(ls) == 0 {
		t.Fatalf("port %d held by this test: listeners %v, takenBy nil", port, ls)
	}
	if want := "pid " + strconv.Itoa(os.Getpid()); !strings.Contains(h.String(), want) {
		t.Fatalf("holder %q does not name %s", h, want)
	}
	if !h.still() {
		t.Fatal("still() false with the holder listening")
	}
	free := freePort(t)
	if takenBy(free, listeners, tick, tick) != nil {
		t.Fatalf("free port %d reported taken", free)
	}
}

// tick is the harness's probe, settle and judging interval (probeEvery, holderSettle, loggedTick):
// a test that waits for nothing to happen waits a few of them, or counts looks at the table.
const tick = 10 * time.Millisecond

// countLooks counts the looks at the listener table: each still() of a held port is one.
func countLooks(lookup func(int, bool) ([]listener, error)) (func(int, bool) ([]listener, error), func() int64) {
	var n atomic.Int64
	return func(port int, owners bool) ([]listener, error) { n.Add(1); return lookup(port, owners) }, n.Load
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// JK-PJGHB: another server holds the app's port before it starts. The app cannot bind and exits
// (a JVM a while after its start); the session says the port is taken and by whom, never calls the
// app ready on the other server's answers, and reports the exit with the app's last lines. Once the
// port is free the next run is ready.
func TestAppPortTakenIsNotReady(t *testing.T) {
	port, stopHolder := serve(t, 0, "not the app")
	h := newHarness(t)
	lookup, looks := countLooks(listeners)
	h.onStart = func(p *fakeProc) {
		if p.label != "the app" || h.proc("the app", 1) != nil {
			return
		}
		// The app binds late (a JVM a while after its start): the probe looks at the held port
		// three times first, the holder answering all along.
		from := looks()
		h.waitFor("three looks at the held port", func() bool { return looks() >= from+3 || h.count(protocol.EvDevReady) > 0 })
		p.say(fmt.Sprintf("listen tcp 127.0.0.1:%d: bind: address already in use", port))
		p.exit(1, "exited")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := Spec{App: Probe{URL: fmt.Sprintf("http://localhost:%d/", port), Timeout: 5 * time.Second}}
	c := h.config(spec)
	c.lookup = lookup
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("app-exited", func() bool { return h.count(protocol.EvAppExited) == 1 })
	time.Sleep(3 * tick)
	if h.count(protocol.EvDevReady) != 0 {
		t.Fatalf("dev-ready on another server's answer: %s", h.describe())
	}
	taken := fmt.Sprintf("port %d is already taken by pid %d", port, os.Getpid())
	exited := fmt.Sprintf("the app exited (1) before it was ready; port %d was taken by pid %d", port, os.Getpid())
	if !h.noted(taken) || !h.noted(exited) || !h.noted("bind: address already in use") {
		t.Fatalf("want notes %q and %q with the app's last line: %s", taken, exited, h.describe())
	}

	stopHolder()
	h.changes <- []string{"main.go"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the second app", func() bool { return h.proc("the app", 1) != nil })
	serve(t, port, "the app") // the second run binds
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	cancel()
	<-done
}

// An app that binds beside the holder (another address on the same port, as Windows and macOS
// allow) is a new listener: its answers count.
func TestAppReadyBesideTheHolder(t *testing.T) {
	t.Parallel()
	port, _ := serve(t, 0, "answers")
	var mu sync.Mutex
	table := []listener{{id: "other", pid: 42, cmd: "other-server", addr: "0.0.0.0"}}
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := h.config(Spec{App: Probe{URL: fmt.Sprintf("http://localhost:%d/", port), Timeout: 5 * time.Second}})
	var looks func() int64
	c.lookup, looks = countLooks(func(int, bool) ([]listener, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]listener(nil), table...), nil
	})
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the taken note", func() bool { return h.noted("already taken by pid 42 (other-server) on 0.0.0.0") })
	from := looks()
	h.waitFor("three looks at the held port", func() bool { return looks() >= from+3 || h.count(protocol.EvDevReady) > 0 })
	if h.count(protocol.EvDevReady) != 0 {
		t.Fatalf("dev-ready while only the holder listens: %s", h.describe())
	}
	mu.Lock()
	table = append(table, listener{id: "app", pid: 101, addr: "127.0.0.1"})
	mu.Unlock()
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	cancel()
	<-done
}

// With no [dev] probe the port the app's last run printed is checked before the next start: a
// process still holding it (here the first run's listener, left behind) is said, and the next run
// naming that port is not ready on its answers.
func TestLoggedPortTakenOnRestart(t *testing.T) {
	t.Parallel()
	port, _ := serve(t, 0, "the first run")
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := h.config(Spec{})
	c.quiet = time.Hour // only the port can make it ready
	var looks func() int64
	c.lookup, looks = countLooks(listeners)
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	h.proc("the app", 0).say(fmt.Sprintf("listening on 127.0.0.1:%d", port))
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.changes <- []string{"main.go"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the taken note", func() bool { return h.noted(fmt.Sprintf("port %d is already taken by pid %d", port, os.Getpid())) })
	h.waitFor("the second app", func() bool { return h.proc("the app", 1) != nil })
	time.Sleep(3 * tick) // past a tick with no port named yet
	from := looks()
	h.proc("the app", 1).say(fmt.Sprintf("listening on 127.0.0.1:%d", port))
	h.waitFor("three looks at the held port", func() bool { return looks() >= from+3 || h.count(protocol.EvDevReady) > 1 })
	if n := h.count(protocol.EvDevReady); n != 1 {
		t.Fatalf("dev-ready on the leftover listener's answers: %s", h.describe())
	}
	cancel()
	<-done
}

func TestLocalPort(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]int{
		"http://localhost:8080/health": 8080,
		"http://127.0.0.1:3000":        3000,
		"http://[::1]:5173/":           5173,
		"http://0.0.0.0:9000/":         9000,
		"http://localhost/":            80,
		"https://LOCALHOST/":           443,
		"http://db.internal:8080/":     0,
		"http://192.168.1.5:8080/":     0,
		"::not a url":                  0,
	} {
		if got := localPort(in); got != want {
			t.Errorf("localPort(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestProcNetListeners(t *testing.T) {
	t.Parallel()
	tcp := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1 0000 100 0 0 10 0
   1: 0100007F:1F90 0100007F:C350 01 00000000:00000000 00:00000000 00000000  1000        0 222 1 0000 100 0 0 10 0
   2: 00000000:1F91 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 333 1 0000 100 0 0 10 0
`
	ls := procNetListeners([]byte(tcp), 8080)
	if len(ls) != 1 || ls[0].id != "111" || ls[0].addr != "127.0.0.1" {
		t.Fatalf("tcp: %+v (an established socket on the port is not a listener)", ls)
	}
	tcp6 := `  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 444 1 0000 100 0 0 10 0
`
	if ls := procNetListeners([]byte(tcp6), 8080); len(ls) != 1 || ls[0].id != "444" || ls[0].addr != "::1" {
		t.Fatalf("tcp6: %+v", ls)
	}
}

func TestLsofListeners(t *testing.T) {
	t.Parallel()
	out := "p4242\ncnode\nf23\nn*:8080\nf24\nn[::1]:8080\np77\ncjava\nf5\nn127.0.0.1:8080\n"
	ls := lsofListeners([]byte(out))
	if len(ls) != 3 || ls[0] != (listener{id: "4242/23", addr: "*:8080", pid: 4242, cmd: "node"}) || ls[2].pid != 77 || ls[2].cmd != "java" {
		t.Fatalf("%+v", ls)
	}
}

func TestTCPTableListeners(t *testing.T) {
	t.Parallel()
	be := func(port int) uint32 { return uint32(port>>8&0xff) | uint32(port&0xff)<<8 }
	v4 := make([]byte, 4+2*24)
	binary.LittleEndian.PutUint32(v4, 2)
	for i, r := range []struct {
		ip   [4]byte
		port int
		pid  uint32
	}{{[4]byte{127, 0, 0, 1}, 8080, 900}, {[4]byte{0, 0, 0, 0}, 8081, 901}} {
		row := v4[4+i*24:]
		binary.LittleEndian.PutUint32(row, 2) // LISTEN
		copy(row[4:8], r.ip[:])
		binary.LittleEndian.PutUint32(row[8:], be(r.port))
		binary.LittleEndian.PutUint32(row[20:], r.pid)
	}
	if ls := tcpTableListeners(v4, afInet, 8080); len(ls) != 1 || ls[0].pid != 900 || ls[0].addr != "127.0.0.1" {
		t.Fatalf("v4: %+v", ls)
	}
	v6 := make([]byte, 4+56)
	binary.LittleEndian.PutUint32(v6, 1)
	row := v6[4:]
	row[15] = 1 // ::1
	binary.LittleEndian.PutUint32(row[20:], be(8080))
	binary.LittleEndian.PutUint32(row[52:], 902)
	if ls := tcpTableListeners(v6, afInet6, 8080); len(ls) != 1 || ls[0].pid != 902 || ls[0].addr != "::1" {
		t.Fatalf("v6: %+v", ls)
	}
}
