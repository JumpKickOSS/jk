package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// frame is one parsed SSE block: an event, or a comment.
type frame struct {
	id, event, data, comment, retry string
}

// sseReader reads frames off a stream in a goroutine.
type sseReader struct {
	resp   *http.Response
	frames chan frame
	done   chan struct{}
	cancel context.CancelFunc
}

func openStream(t *testing.T, ts *httptest.Server, path string, hdr map[string]string) *sseReader {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+path, nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	resp, err := ts.Client().Do(r)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	s := &sseReader{resp: resp, frames: make(chan frame, 4096), done: make(chan struct{}), cancel: cancel}
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
	})
	if resp.StatusCode != 200 {
		close(s.frames)
		close(s.done)
		return s
	}
	go func() {
		defer close(s.done)
		defer close(s.frames)
		sc := bufio.NewScanner(resp.Body)
		var f frame
		var data []string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				f.data = strings.Join(data, "\n")
				s.frames <- f
				f, data = frame{}, nil
			case strings.HasPrefix(line, ": "):
				f.comment = line[2:]
			case strings.HasPrefix(line, "id: "):
				f.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				f.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				data = append(data, line[6:])
			case strings.HasPrefix(line, "retry: "):
				f.retry = line[7:]
			}
		}
	}()
	return s
}

// next returns the next event frame (skipping comments unless wantComment), or fails after d.
func (s *sseReader) next(t *testing.T, d time.Duration) frame {
	t.Helper()
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				t.Fatal("stream ended")
			}
			if f.comment != "" && f.event == "" && f.data == "" {
				continue
			}
			return f
		case <-timer.C:
			t.Fatal("no frame in time")
		}
	}
}

// ended waits for the stream to end.
func (s *sseReader) ended(t *testing.T, d time.Duration) []frame {
	t.Helper()
	var rest []frame
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return rest
			}
			rest = append(rest, f)
		case <-timer.C:
			t.Fatal("stream did not end")
		}
	}
}

func TestJobStream(t *testing.T) {
	_, ts, f := testServer(t, nil)
	f.emit(5, "job-started", map[string]any{"verb": "build", "dir": "/w"})
	f.emit(5, "member-started", map[string]any{"member": "."})
	st := openStream(t, ts, "/api/jobs/5/events", nil)
	if ct := st.resp.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" {
		t.Fatalf("content type %q", ct)
	}
	if st.resp.Header.Get("X-Accel-Buffering") != "no" || !strings.Contains(st.resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("proxy headers %v", st.resp.Header)
	}
	a := st.next(t, 2*time.Second)
	b := st.next(t, 2*time.Second)
	if a.id != "1" || a.event != "job-started" || b.id != "2" || b.event != "member-started" {
		t.Fatalf("frames %+v %+v", a, b)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(a.data), &ev); err != nil || ev["job"] != float64(5) || ev["seq"] != float64(1) || ev["verb"] != "build" {
		t.Fatalf("data %s", a.data)
	}
	// Live: appended after the reader attached.
	f.emit(5, "step-finished", map[string]any{"member": ".", "step": "compile", "status": "succeeded", "durationMs": 12})
	if c := st.next(t, 2*time.Second); c.id != "3" || c.event != "step-finished" {
		t.Fatalf("live frame %+v", c)
	}
	f.emit(5, "job-finished", map[string]any{"outcome": map[string]any{"job": 5, "status": "succeeded"}})
	if d := st.next(t, 2*time.Second); d.id != "4" || d.event != "job-finished" {
		t.Fatalf("final frame %+v", d)
	}
	st.ended(t, 2*time.Second) // the stream ends after the job's last event
}

func TestJobStreamReplay(t *testing.T) {
	_, ts, f := testServer(t, nil)
	for i := 0; i < 5; i++ {
		f.emit(9, "output", map[string]any{"line": fmt.Sprint("line ", i+1)})
	}
	cases := []struct {
		name  string
		path  string
		hdr   map[string]string
		first string
	}{
		{"Last-Event-ID header", "/api/jobs/9/events", map[string]string{"Last-Event-ID": "3"}, "4"},
		{"lastEventId query", "/api/jobs/9/events?lastEventId=2", nil, "3"},
		{"fromSeq as job/attach", "/api/jobs/9/events?fromSeq=5", nil, "5"},
		{"header wins over query", "/api/jobs/9/events?lastEventId=1", map[string]string{"Last-Event-ID": "4"}, "5"},
		{"garbage id starts at the beginning", "/api/jobs/9/events", map[string]string{"Last-Event-ID": "x"}, "1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := openStream(t, ts, c.path, c.hdr)
			if got := st.next(t, 2*time.Second); got.id != c.first {
				t.Fatalf("first id %q, want %q", got.id, c.first)
			}
		})
	}
	resp := req(t, ts, "GET", "/api/jobs/9/events?fromSeq=0", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 400 {
		t.Fatalf("fromSeq=0: %d", resp.StatusCode)
	}
}

func TestJobStreamSettledAnd404(t *testing.T) {
	_, ts, f := testServer(t, nil)
	f.emit(2, "job-started", nil)
	f.emit(2, "job-finished", map[string]any{"outcome": map[string]any{"job": 2, "status": "failed"}})
	// A reader that has everything gets 204: EventSource stops reconnecting.
	resp := req(t, ts, "GET", "/api/jobs/2/events", "", map[string]string{"Last-Event-ID": "2"})
	readAll(t, resp)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("caught-up reconnect: %d", resp.StatusCode)
	}
	// One that does not reads the rest, then the stream ends.
	st := openStream(t, ts, "/api/jobs/2/events", map[string]string{"Last-Event-ID": "1"})
	if got := st.next(t, 2*time.Second); got.event != "job-finished" {
		t.Fatalf("%+v", got)
	}
	st.ended(t, 2*time.Second)
	resp = req(t, ts, "GET", "/api/jobs/404/events", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown job: %d", resp.StatusCode)
	}
	resp = req(t, ts, "HEAD", "/api/jobs/2/events", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 405 {
		t.Fatalf("HEAD of a stream: %d", resp.StatusCode)
	}
}

func TestHeartbeat(t *testing.T) {
	_, ts, f := testServer(t, func(o *Options) { o.Heartbeat = 20 * time.Millisecond })
	f.emit(1, "job-started", nil)
	for _, path := range []string{"/api/jobs/1/events?lastEventId=1", "/api/events"} {
		st := openStream(t, ts, path, nil)
		deadline := time.After(3 * time.Second)
		for beats := 0; beats < 2; {
			select {
			case fr := <-st.frames:
				if fr.comment == "heartbeat" {
					beats++
				}
			case <-deadline:
				t.Fatalf("%s: no heartbeats", path)
			}
		}
	}
}

func TestDashboardStreamPresenceAndPublish(t *testing.T) {
	s, ts, f := testServer(t, nil)
	st := openStream(t, ts, "/api/events", nil)
	p := st.next(t, 2*time.Second)
	if p.event != "presence" || p.id != "" {
		t.Fatalf("first frame %+v", p)
	}
	var pres struct {
		Stream string `json:"stream"`
		Every  int64  `json:"every"`
	}
	if err := json.Unmarshal([]byte(p.data), &pres); err != nil || pres.Stream == "" || pres.Every <= 0 {
		t.Fatalf("presence %s", p.data)
	}
	waitFor(t, func() bool { return s.Watching() })
	id := s.Publish("job-started", json.RawMessage(`{"job":1,"seq":1,"type":"job-started"}`))
	got := st.next(t, 2*time.Second)
	if got.event != "job-started" || got.id != fmt.Sprint(id) {
		t.Fatalf("published frame %+v (id %d)", got, id)
	}
	// The tab's return half.
	resp := req(t, ts, "POST", "/api/events/"+pres.Stream, `{"visible":true,"focused":true}`, nil)
	readAll(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("presence report: %d", resp.StatusCode)
	}
	resp = req(t, ts, "POST", "/api/events/nosuchstream", `{}`, nil)
	readAll(t, resp)
	if resp.StatusCode != 404 {
		t.Fatalf("report to an ended stream: %d", resp.StatusCode)
	}
	resp = req(t, ts, "POST", "/api/events/"+pres.Stream, `[]`, nil)
	readAll(t, resp)
	if resp.StatusCode != 400 {
		t.Fatalf("report not an object: %d", resp.StatusCode)
	}
	// DeliverTo reaches this tab alone.
	if !s.DeliverTo(pres.Stream, "notify", json.RawMessage(`{"id":"d1"}`)) {
		t.Fatal("DeliverTo an open stream")
	}
	if n := st.next(t, 2*time.Second); n.event != "notify" || n.id != "" {
		t.Fatalf("delivered frame %+v", n)
	}
	if s.DeliverTo("gone", "notify", nil) {
		t.Fatal("DeliverTo an unknown stream")
	}
	st.cancel()
	waitFor(t, func() bool {
		for _, n := range f.notes() {
			if n == "close:"+pres.Stream {
				return true
			}
		}
		return false
	})
	notes := strings.Join(f.notes(), "\n")
	if !strings.Contains(notes, "open:"+pres.Stream) || !strings.Contains(notes, `"focused":true`) {
		t.Fatalf("presence hooks: %s", notes)
	}
}

// snap is a Snapshotter.
type snap struct{ calls int }

func (s *snap) Snapshot(context.Context) ([]Event, error) {
	s.calls++
	return []Event{{Seq: 1, Type: "job-started", Data: json.RawMessage(`{"job":8,"seq":1,"type":"job-started"}`)}}, nil
}

func TestDashboardReplayWithLastEventID(t *testing.T) {
	sn := &snap{}
	s, ts, _ := testServer(t, func(o *Options) { o.Snapshotter = sn })
	first := s.Publish("job-started", json.RawMessage(`{"n":1}`))
	s.Publish("step-started", json.RawMessage(`{"n":2}`))
	s.Publish("job-finished", json.RawMessage(`{"n":3}`))

	// A reconnect inside the ring replays what it missed, no snapshot.
	st := openStream(t, ts, "/api/events", map[string]string{"Last-Event-ID": fmt.Sprint(first)})
	if p := st.next(t, 2*time.Second); p.event != "presence" {
		t.Fatalf("%+v", p)
	}
	a, b := st.next(t, 2*time.Second), st.next(t, 2*time.Second)
	if a.id != fmt.Sprint(first+1) || a.event != "step-started" || b.id != fmt.Sprint(first+2) || b.event != "job-finished" {
		t.Fatalf("replay %+v %+v", a, b)
	}
	if sn.calls != 0 {
		t.Fatal("a replayed reconnect took a snapshot")
	}
	// A first connect, or an id from another process, gets the snapshot instead.
	for _, hdr := range []map[string]string{nil, {"Last-Event-ID": "5"}, {"Last-Event-ID": fmt.Sprint(first + 100)}} {
		st := openStream(t, ts, "/api/events", hdr)
		st.next(t, 2*time.Second) // presence
		if got := st.next(t, 2*time.Second); got.event != "job-started" || got.id != "" || !strings.Contains(got.data, `"job":8`) {
			t.Fatalf("snapshot frame %+v", got)
		}
	}
	if sn.calls != 3 {
		t.Fatalf("snapshots %d", sn.calls)
	}
	// The query spelling works too.
	st = openStream(t, ts, fmt.Sprintf("/api/events?lastEventId=%d", first+1), nil)
	st.next(t, 2*time.Second)
	if got := st.next(t, 2*time.Second); got.event != "job-finished" {
		t.Fatalf("%+v", got)
	}
}

// TestSlowConsumerNeverBlocksPublish holds a stream open without reading it and publishes far more
// than its queue and the socket buffers hold: Publish must stay fast, the reader is shed or cut, and
// another reader keeps receiving.
func TestSlowConsumerNeverBlocksPublish(t *testing.T) {
	s, ts, _ := testServer(t, func(o *Options) {
		o.Hub.QueueFrames = 16
		o.WriteTimeout = 200 * time.Millisecond
	})
	// The slow reader: a raw connection that sends the request and never reads.
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /api/events HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n\r\n", ts.Listener.Addr(), testToken)
	waitFor(t, func() bool { return s.hub.Subscribers() == 1 })

	fast := openStream(t, ts, "/api/events", nil)
	fast.next(t, 2*time.Second) // presence
	waitFor(t, func() bool { return s.hub.Subscribers() == 2 })

	var got sync.WaitGroup
	got.Add(1)
	received := 0
	go func() {
		defer got.Done()
		for f := range fast.frames {
			if f.event == "job-finished" {
				return
			}
			if f.event == "output" {
				received++
			}
		}
	}()
	line := json.RawMessage(`{"line":"` + strings.Repeat("x", 4000) + `"}`)
	start := time.Now()
	for i := 0; i < 3000; i++ {
		s.Publish("output", line)
	}
	s.Publish("job-finished", json.RawMessage(`{}`))
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("publishing 3000 frames took %v with a stalled reader", d)
	}
	done := make(chan struct{})
	go func() { got.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the reading stream did not get its frames")
	}
	if received == 0 {
		t.Fatal("the reading stream got no output frames")
	}
	// Once the socket buffers are full, the stalled stream's next write blocks and its deadline
	// ends it, freeing its slot. Keep frames flowing until then.
	deadline := time.Now().Add(20 * time.Second)
	for s.hub.Subscribers() > 1 {
		if time.Now().After(deadline) {
			t.Fatal("the stalled stream was never ended")
		}
		for i := 0; i < 50; i++ {
			s.Publish("output", line)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestGracefulShutdownWithOpenStreams(t *testing.T) {
	f := newFake()
	s, err := New(Options{Token: testToken, Jobs: f, Heartbeat: time.Hour, PresenceEvery: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	l, err := Listen("127.0.0.1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	base := "http://" + l.Addr().String()
	f.emit(1, "job-started", nil)

	open := func(path string) *http.Response {
		r, _ := http.NewRequest("GET", base+path, nil)
		r.Header.Set("Authorization", "Bearer "+testToken)
		resp, err := http.DefaultClient.Do(r)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %v %v", path, err, resp)
		}
		return resp
	}
	dash := open("/api/events")
	job := open("/api/jobs/1/events")
	defer dash.Body.Close()
	defer job.Body.Close()
	waitFor(t, func() bool { return s.Watching() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("shutdown waited %v on open streams", d)
	}
	for _, resp := range []*http.Response{dash, job} {
		if _, err := io.ReadAll(resp.Body); err != nil && !strings.Contains(err.Error(), "EOF") {
			t.Logf("stream end: %v", err)
		}
	}
	if err := <-served; err != http.ErrServerClosed {
		t.Fatalf("Serve returned %v", err)
	}
	if err := s.Serve(l); err != http.ErrServerClosed {
		t.Fatalf("Serve after Shutdown: %v", err)
	}
	if id := s.Publish("x", nil); id != 0 {
		t.Fatal("publish after shutdown")
	}
	// Requests to a closing server's handler are refused.
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1/api/status", nil))
	if rec.Code != 503 {
		t.Fatalf("closing server answered %d", rec.Code)
	}
}

type echoHandler struct{}

func (echoHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	fmt.Fprintf(w, "mounted %s %s %s", r.Method, r.URL.Path, b)
}

func TestMount(t *testing.T) {
	s, ts, _ := testServer(t, nil)
	s.Mount("/mcp", echoHandler{})
	p := port(t, ts)
	cases := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
		want   int
		body   string
	}{
		{"token", "POST", "/mcp", nil, 200, "mounted POST /mcp {}"},
		{"sub path", "GET", "/mcp/x", nil, 200, "mounted GET /mcp/x"},
		{"no token", "POST", "/mcp", map[string]string{"Authorization": ""}, 401, ""},
		{"foreign origin GET", "GET", "/mcp", map[string]string{"Origin": "http://evil.example"}, 403, ""},
		{"own origin", "POST", "/mcp", map[string]string{"Origin": "http://127.0.0.1:" + p}, 200, "mounted"},
		{"query token on an event-stream GET", "GET", "/mcp?access_token=" + testToken, map[string]string{"Authorization": "", "Accept": "text/event-stream"}, 200, "mounted GET"},
		{"query token on a plain GET", "GET", "/mcp?access_token=" + testToken, map[string]string{"Authorization": ""}, 401, ""},
		{"query token on a POST", "POST", "/mcp?access_token=" + testToken, map[string]string{"Authorization": "", "Accept": "text/event-stream"}, 401, ""},
		{"bad host", "POST", "/mcp", map[string]string{"Host": "evil.example:" + p}, 421, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := req(t, ts, c.method, c.path, "{}", c.hdr)
			body := readAll(t, resp)
			if resp.StatusCode != c.want || !strings.Contains(body, c.body) {
				t.Fatalf("%d %q", resp.StatusCode, body)
			}
		})
	}
	for _, bad := range []string{"/", "/api", "/api/x"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Mount(%q) did not panic", bad)
				}
			}()
			s.Mount(bad, echoHandler{})
		}()
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
