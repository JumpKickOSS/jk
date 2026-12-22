//go:build unix

package e2e

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// devPortTaken holds the app's port with another server before jk dev starts (JK-PJGHB: a
// jkd dashboard on TestDev's port, CI run 47546075834). The app cannot bind and exits; the session
// must not call it ready on the other server's answer, must say the port is taken and by which
// pid, and must report the exit. Once the port is free again, the next build's app is ready and
// serves.
func devPortTaken(t *testing.T, e *env) {
	port := freeTCPPort(t)
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	// A process another test forks holds freeTCPPort's closed listener until it execs.
	for i := 0; err != nil && i < 100; i++ {
		time.Sleep(10 * time.Millisecond)
		l, err = net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	}
	if err != nil {
		t.Fatal(err)
	}
	holder := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "not the app")
	})}
	go holder.Serve(l)
	defer holder.Close()

	dir := devFixture(t, port)
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	s := startDev(t, e, dir, "PORT="+strconv.Itoa(port))
	s.waitFor("app-exited", func() bool { return s.count("app-exited") == 1 })
	// The probe asks every 50 ms at first: a session that takes the holder's answer says so at
	// once, before the app has failed to bind and exited.
	if n := s.count("dev-ready"); n != 0 {
		t.Fatalf("dev-ready with the app gone and port %d held by another server:\n%s", port, s.text())
	}
	taken := fmt.Sprintf("port %d is already taken", port)
	if !strings.Contains(s.text(), taken) {
		t.Fatalf("no %q:\n%s", taken, s.text())
	}
	if pid := fmt.Sprintf("pid %d", os.Getpid()); !strings.Contains(s.text(), pid) {
		t.Fatalf("the holder (this test, %s) is not named:\n%s", pid, s.text())
	}
	if !strings.Contains(s.text(), "address already in use") {
		t.Fatalf("the app's bind error is not reported:\n%s", s.text())
	}

	holder.Close()
	main := filepath.Join(dir, "main.go")
	write(t, main, strings.Replace(readFile(t, main), "hello v1", "hello v2", 1))
	s.waitFor("dev-ready once the port is free", func() bool { return s.count("dev-ready") == 1 })
	if got := get(url); !strings.HasPrefix(got, "hello v2") {
		t.Fatalf("GET %s = %q:\n%s", url, got, s.text())
	}
	// The session's one ready is the second app's: none came of the holder's answers while the
	// first app ran or after it exited.
	if n, ready, second := s.count("dev-ready"), s.index("dev-ready"), s.nth("app-started", 2); n != 1 || second < 0 || ready < second {
		t.Fatalf("%d dev-ready, the first (event %d) before the second app started (event %d):\n%s", n, ready, second, s.text())
	}
}
