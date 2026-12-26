package httpapi

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
	"time"
)

// dialStalled opens a connection to ts and sends text, nothing more.
func dialStalled(t *testing.T, ts *httptest.Server, text string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if _, err := fmt.Fprint(conn, text); err != nil {
		t.Fatal(err)
	}
	return conn
}

// A client that stops in the middle of its body is answered once the body's time is up and gives
// its slot back, on a route that looks for paths in the body, on one that does not and on a
// mounted handler.
func TestAStalledBodyGivesItsSlotBack(t *testing.T) {
	for _, path := range []string{"/api/jobs", "/api/jobs/1/cancel", "/mcp"} {
		t.Run(path, func(t *testing.T) {
			s, ts, _ := testServer(t, func(o *Options) { o.BodyTimeout, o.MaxRequests = 100*time.Millisecond, 1 })
			s.Mount("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, ok := s.readObject(w, r); ok {
					t.Error("half a body read as whole")
				}
			}))
			conn := dialStalled(t, ts, fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"dir\"", path, ts.Listener.Addr(), testToken))
			_ = conn.SetReadDeadline(time.Now().Add(hungAfter))
			res, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("the stalled request was never answered: %v", err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Errorf("status %d", res.StatusCode)
			}
			waitUntil(t, "the slot to be free", func() bool { return s.InFlight() == 0 })
		})
	}
}

// A file's download needs no token: one that stops reading is cut off and gives its slot back.
func TestAStalledDownloadGivesItsSlotBack(t *testing.T) {
	s, ts, _ := testServer(t, func(o *Options) {
		o.WriteTimeout, o.MaxRequests = 100*time.Millisecond, 1
		o.Web = fstest.MapFS{"index.html": {Data: []byte("x")}, "big.bin": {Data: make([]byte, 64<<20)}} // past any socket buffer
	})
	dialStalled(t, ts, fmt.Sprintf("GET /big.bin HTTP/1.1\r\nHost: %s\r\n\r\n", ts.Listener.Addr()))
	waitUntil(t, "the download to begin", func() bool { return s.InFlight() == 1 })
	waitUntil(t, "the slot to be free", func() bool { return s.InFlight() == 0 })
}
