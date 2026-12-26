package mcpbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// request is what the fake daemon saw of one POST.
type request struct {
	project  []string
	session  string
	auth     string
	protocol string
	accept   string
	env      string
	tools    string
	calls    string
	body     string
}

// daemon is an httptest server standing in for the daemon's /mcp.
type daemon struct {
	srv    *httptest.Server
	mu     sync.Mutex
	reqs   []request
	ended  []string // the sessions a DELETE ended, with the token it carried
	handle func(w http.ResponseWriter, r *http.Request, body string)
}

func newDaemon(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, body string)) *daemon {
	t.Helper()
	d := &daemon{handle: handle}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" && r.Method == http.MethodDelete {
			d.mu.Lock()
			d.ended = append(d.ended, r.Header.Get(sessionHeader)+" "+r.Header.Get("Authorization"))
			d.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/mcp" || r.Method != http.MethodPost {
			http.Error(w, "unexpected", http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.reqs = append(d.reqs, request{
			project:  r.Header.Values(projectHeader),
			session:  r.Header.Get(sessionHeader),
			auth:     r.Header.Get("Authorization"),
			protocol: r.Header.Get(protocolHeader),
			accept:   r.Header.Get("Accept"),
			env:      r.Header.Get(envHeader),
			tools:    r.Header.Get(toolsHeader),
			calls:    r.Header.Get(callsHeader),
			body:     string(b),
		})
		d.mu.Unlock()
		d.handle(w, r, string(b))
	}))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *daemon) endpoint() Endpoint { return Endpoint{URL: d.srv.URL + "/mcp", Token: "t0k"} }

func (d *daemon) discover(context.Context) (Endpoint, error) { return d.endpoint(), nil }

func (d *daemon) requests() []request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.reqs)
}

func (d *daemon) bodies() []string {
	var out []string
	for _, r := range d.requests() {
		out = append(out, r.body)
	}
	return out
}

func (d *daemon) sessions() []string {
	var out []string
	for _, r := range d.requests() {
		out = append(out, r.session)
	}
	return out
}

// lockedBuffer is an io.Writer safe for the bridge's concurrent writers and the test's reads.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.TrimSuffix(l.b.String(), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// lineQueue delivers each line the bridge writes as it is written.
type lineQueue struct {
	mu      sync.Mutex
	partial strings.Builder
	ch      chan string
}

func newLineQueue() *lineQueue { return &lineQueue{ch: make(chan string, 256)} }

func (q *lineQueue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, c := range p {
		if c == '\n' {
			q.ch <- q.partial.String()
			q.partial.Reset()
			continue
		}
		q.partial.WriteByte(c)
	}
	return len(p), nil
}

func (q *lineQueue) next(t *testing.T) string {
	t.Helper()
	select {
	case l := <-q.ch:
		return l
	case <-time.After(10 * time.Second):
		t.Fatal("no line from the bridge within 10s")
		return ""
	}
}

// serve runs a bridge over lines and returns what it wrote, one entry per line.
func serve(t *testing.T, c Config, lines ...string) []string {
	t.Helper()
	out := &lockedBuffer{}
	c.In = strings.NewReader(strings.Join(lines, "\n") + "\n")
	c.Out = out
	if err := Run(context.Background(), c); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return out.lines()
}

// interactive runs a bridge on a pipe; close the returned writer to end it, then call wait.
func interactive(t *testing.T, c Config) (stdin *io.PipeWriter, out *lineQueue, wait func()) {
	t.Helper()
	r, w := io.Pipe()
	out = newLineQueue()
	c.In, c.Out = r, out
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), c) }()
	return w, out, func() {
		t.Helper()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("bridge did not finish within 10s of stdin closing")
		}
	}
}

func send(t *testing.T, w io.Writer, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if _, err := io.WriteString(w, l+"\n"); err != nil {
			t.Fatal(err)
		}
	}
}

func decode(t *testing.T, line string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("line is not one JSON object: %q: %v", line, err)
	}
	return m
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func writeEvent(w http.ResponseWriter, json string) {
	_, _ = io.WriteString(w, "event: message\ndata: "+json+"\n\n")
	w.(http.Flusher).Flush()
}

func startStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
}

// fakeJkd is the fake daemon most relay cases share: initialize opens ab12 and then cd34; a
// forgotten session is a 404; a notification is a 202; "slow" streams two progress notes for the
// call's token and then the response; "boom" is a 500; anything else answers {} for its id with a
// line break inside the body.
type fakeJkd struct {
	mu        sync.Mutex
	forgotten map[string]bool
	opened    int
	renewed   string // serverInfo.version of a renewed session
}

func (e *fakeJkd) handle(w http.ResponseWriter, r *http.Request, body string) {
	m := parseMessage(body)
	e.mu.Lock()
	gone := e.forgotten[r.Header.Get(sessionHeader)]
	e.mu.Unlock()
	if gone {
		writeJSON(w, http.StatusNotFound, `{"jsonrpc":"2.0","id":null,"error":{"code":-32001,"message":"unknown"}}`)
		return
	}
	if m.method == "initialize" {
		e.mu.Lock()
		e.opened++
		session, version := "ab12", "0.51.0"
		if e.opened > 1 {
			session, version = "cd34", e.renewed
		}
		e.mu.Unlock()
		w.Header().Set(sessionHeader, session)
		writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0",`+"\n"+`"id":`+string(m.id)+
			`,"result":{"protocolVersion":"2025-11-25","serverInfo":{"name":"jk","version":"`+version+`"}}}`)
		return
	}
	if m.id == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch {
	case strings.Contains(body, "slow"):
		token := string(progressToken(m.params))
		startStream(w)
		for _, p := range []string{`40,"message":"test · 40%"`, `55.5,"message":"test · FooTest · 56%"`} {
			writeEvent(w, `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":`+token+`,"progress":`+p+`,"total":100}}`)
		}
		writeEvent(w, `{"jsonrpc":"2.0","id":`+string(m.id)+`,"result":{}}`)
	case strings.Contains(body, "boom"):
		writeJSON(w, http.StatusInternalServerError, "nope")
	default:
		writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0",`+"\n"+`"id":`+string(m.id)+`,"result":{}}`)
	}
}

const (
	hello       = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`
	initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
)

func slowCall(meta string) string {
	return `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"slow"` + meta + `}}`
}

func TestRelay(t *testing.T) {
	tests := []struct {
		name      string
		forgotten string // a session the daemon no longer knows
		renewed   string // serverInfo.version of a renewed session
		project   string
		lines     []string
		check     func(t *testing.T, out []string, d *daemon)
	}{
		{
			name:    "every request names the project, carries the token and echoes the session",
			project: "/ws/app",
			lines:   []string{hello, initialized, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`},
			check: func(t *testing.T, out []string, d *daemon) {
				for _, r := range d.requests() {
					if !slices.Equal(r.project, []string{"/ws/app"}) || r.auth != "Bearer t0k" {
						t.Errorf("project %q auth %q", r.project, r.auth)
					}
					if !strings.Contains(r.accept, "text/event-stream") || !strings.Contains(r.accept, "application/json") {
						t.Errorf("accept %q", r.accept)
					}
				}
				if got := d.sessions(); !slices.Equal(got, []string{"", "ab12", "ab12"}) {
					t.Errorf("sessions %q", got)
				}
				if got := []string{d.requests()[0].protocol, d.requests()[2].protocol}; !slices.Equal(got, []string{"", "2025-11-25"}) {
					t.Errorf("protocol headers %q", got)
				}
				// Two replies, one per line: the notification's 202 writes nothing.
				if len(out) != 2 {
					t.Fatalf("out = %q", out)
				}
				for _, l := range out {
					decode(t, l)
				}
			},
		},
		{
			name:  "outside a project no project header is sent",
			lines: []string{`{"jsonrpc":"2.0","id":1,"method":"ping"}`},
			check: func(t *testing.T, out []string, d *daemon) {
				if p := d.requests()[0].project; p != nil {
					t.Errorf("project header %q", p)
				}
			},
		},
		{
			name:  "a notification accepted with 202 writes nothing",
			lines: []string{initialized},
			check: func(t *testing.T, out []string, d *daemon) {
				if len(out) != 0 {
					t.Errorf("out = %q", out)
				}
			},
		},
		{
			name:  "a daemon error is a JSON-RPC error for that id",
			lines: []string{`{"jsonrpc":"2.0","id":7,"method":"boom"}`},
			check: func(t *testing.T, out []string, d *daemon) {
				if len(out) != 1 || !strings.HasPrefix(out[0], `{"jsonrpc":"2.0","id":7,"error":`) || !strings.Contains(out[0], "HTTP 500: nope") {
					t.Errorf("out = %q", out)
				}
			},
		},
		{
			name:  "progress for the client's token reaches the client before the reply",
			lines: []string{slowCall(`,"_meta":{"progressToken":"tok-1"}`)},
			check: func(t *testing.T, out []string, d *daemon) {
				if len(out) != 3 {
					t.Fatalf("out = %q", out)
				}
				for i, want := range []string{"test · 40%", "test · FooTest · 56%"} {
					p := decode(t, out[i])["params"].(map[string]any)
					if p["progressToken"] != "tok-1" || p["message"] != want {
						t.Errorf("progress %d = %v", i, p)
					}
				}
				if _, ok := decode(t, out[2])["result"]; !ok {
					t.Errorf("last line %q is not the reply", out[2])
				}
				if d.requests()[0].body != slowCall(`,"_meta":{"progressToken":"tok-1"}`) {
					t.Errorf("a call with the client's token went changed: %s", d.requests()[0].body)
				}
			},
		},
		{
			name:  "progress for a token the bridge added never reaches the client",
			lines: []string{slowCall("")},
			check: func(t *testing.T, out []string, d *daemon) {
				if !strings.Contains(d.requests()[0].body, `"progressToken":"jk-mcp-`) {
					t.Errorf("no token added: %s", d.requests()[0].body)
				}
				if len(out) != 1 || !strings.Contains(out[0], `"result"`) {
					t.Errorf("out = %q", out)
				}
			},
		},
		{
			name: "unknown methods and fields pass through untouched",
			lines: []string{
				hello,
				`{"jsonrpc":"2.0","id":9,"method":"jk/future","params":{"x":[1,{"y":null}],"_meta":{"k":"v"}},"extra":true}`,
				`{"jsonrpc":"2.0","method":"notifications/jk/future","params":{"z":1}}`,
			},
			check: func(t *testing.T, out []string, d *daemon) {
				b := d.bodies()
				for _, want := range []string{
					`{"jsonrpc":"2.0","id":9,"method":"jk/future","params":{"x":[1,{"y":null}],"_meta":{"k":"v"}},"extra":true}`,
					`{"jsonrpc":"2.0","method":"notifications/jk/future","params":{"z":1}}`,
				} {
					if !slices.Contains(b, want) {
						t.Errorf("not sent unchanged: %s\nbodies %q", want, b)
					}
				}
			},
		},
		{
			name:      "a forgotten session is initialized again and the request retried once on the new one",
			forgotten: "ab12",
			renewed:   "0.51.0",
			project:   "/ws/app",
			lines:     []string{hello, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`},
			check: func(t *testing.T, out []string, d *daemon) {
				if got := d.sessions(); !slices.Equal(got, []string{"", "ab12", "", "cd34", "cd34"}) {
					t.Errorf("sessions %q (want initialize, refused call, initialize, initialized, retry)", got)
				}
				b := d.bodies()
				if b[2] != hello || !strings.Contains(b[3], "notifications/initialized") || !strings.Contains(b[4], "tools/list") {
					t.Errorf("bodies %q", b)
				}
				if len(out) != 2 {
					t.Fatalf("out = %q (want the client's initialize answered, then the retried call)", out)
				}
				for _, l := range out {
					if !strings.Contains(l, `"result"`) {
						t.Errorf("line %q", l)
					}
				}
			},
		},
		{
			name:      "a session renewed on a newer daemon tells the client its tools may have changed",
			forgotten: "ab12",
			renewed:   "0.52.0",
			lines:     []string{hello, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`},
			check: func(t *testing.T, out []string, d *daemon) {
				if len(out) != 3 || out[1] != toolsChanged || !strings.Contains(out[2], `"result"`) {
					t.Errorf("out = %q", out)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &fakeJkd{forgotten: map[string]bool{tt.forgotten: tt.forgotten != ""}, renewed: tt.renewed}
			d := newDaemon(t, e.handle)
			out := serve(t, Config{Project: tt.project, Discover: d.discover}, tt.lines...)
			tt.check(t, out, d)
		})
	}
}

func TestStreamClosedEarly(t *testing.T) {
	d := newDaemon(t, func(w http.ResponseWriter, r *http.Request, body string) {
		if parseMessage(body).id == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		startStream(w)
		writeEvent(w, `{"jsonrpc":"2.0","id":"jk-1","method":"elicitation/create","params":{}}`)
	})
	out := serve(t, Config{Discover: d.discover},
		initialized,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"build"}}`)
	if len(out) != 2 {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(out[0], "elicitation/create") {
		t.Errorf("the daemon's request did not reach the client: %q", out[0])
	}
	m := decode(t, out[1])
	if m["id"] != float64(7) || m["error"] == nil {
		t.Errorf("a stream that ended without the response must answer id 7 with an error: %q", out[1])
	}
}

// TestElicitation: a request the daemon sends during a call reaches stdout, the client's answer on
// stdin is POSTed back, and the call then answers.
func TestElicitation(t *testing.T) {
	answers := make(chan map[string]any, 1)
	d := newDaemon(t, func(w http.ResponseWriter, r *http.Request, body string) {
		m := parseMessage(body)
		switch {
		case m.method == "initialize":
			w.Header().Set(sessionHeader, "ab12")
			writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25"}}`)
		case m.isResponse():
			var a map[string]any
			_ = json.Unmarshal([]byte(body), &a)
			answers <- a
			w.WriteHeader(http.StatusAccepted)
		default:
			startStream(w)
			writeEvent(w, `{"jsonrpc":"2.0","id":"jk-ab12-1","method":"elicitation/create","params":{"mode":"form","message":"Go?","requestedSchema":{"type":"object"}}}`)
			action := "none"
			select {
			case a := <-answers:
				action = a["result"].(map[string]any)["action"].(string)
			case <-time.After(10 * time.Second):
			}
			writeEvent(w, `{"jsonrpc":"2.0","id":`+string(m.id)+`,"result":{"content":[{"type":"text","text":"`+action+`"}]}}`)
		}
	})
	stdin, out, wait := interactive(t, Config{Project: "/ws", Discover: d.discover})
	send(t, stdin, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"elicitation":{"form":{}}}}}`)
	if l := out.next(t); !strings.Contains(l, `"protocolVersion":"2025-11-25"`) {
		t.Fatalf("initialize reply %q", l)
	}
	send(t, stdin, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask"}}`)
	q := decode(t, out.next(t))
	if q["method"] != "elicitation/create" || q["id"] != "jk-ab12-1" {
		t.Fatalf("question %v", q)
	}
	send(t, stdin, `{"jsonrpc":"2.0","id":"jk-ab12-1","result":{"action":"accept","content":{}}}`)
	if l := out.next(t); !strings.HasPrefix(l, `{"jsonrpc":"2.0","id":2,`) || !strings.Contains(l, `"text":"accept"`) {
		t.Errorf("reply %q", l)
	}
	stdin.Close()
	wait()
	select {
	case l := <-out.ch:
		t.Errorf("the answer itself got a reply: %q", l)
	default:
	}
	var versions []string
	for _, r := range d.requests() {
		versions = append(versions, r.protocol)
		if r.session != "" && r.session != "ab12" {
			t.Errorf("session %q", r.session)
		}
	}
	if !slices.Equal(versions, []string{"", "2025-11-25", "2025-11-25"}) {
		t.Errorf("MCP-Protocol-Version per request %q", versions)
	}
}

// TestParkedCall: a parked call holds up neither a ping nor another call, and a cancel reaches the
// daemon with the parked call's progress token, which releases it.
func TestParkedCall(t *testing.T) {
	type tokens struct {
		mu     sync.Mutex
		park   []string
		cancel []string
	}
	var seen tokens
	cancelled := func(token string) bool {
		seen.mu.Lock()
		defer seen.mu.Unlock()
		return slices.Contains(seen.cancel, token)
	}
	handler := func(w http.ResponseWriter, r *http.Request, body string) {
		m := parseMessage(body)
		var token string
		if m.method == "notifications/cancelled" {
			var p struct {
				Meta struct {
					ProgressToken string `json:"progressToken"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(m.params, &p)
			token = p.Meta.ProgressToken
		} else {
			_ = json.Unmarshal(progressToken(m.params), &token)
		}
		if m.id == nil {
			if m.method == "notifications/cancelled" && token != "" {
				seen.mu.Lock()
				seen.cancel = append(seen.cancel, token)
				seen.mu.Unlock()
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
		outcome := "done"
		if strings.Contains(body, `"park"`) {
			seen.mu.Lock()
			seen.park = append(seen.park, token)
			seen.mu.Unlock()
			outcome = "timed out"
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if cancelled(token) {
					outcome = "cancelled"
					break
				}
			}
		}
		// A long body, so a torn write would show as a line that does not parse.
		writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0","id":`+string(m.id)+`,"result":{"outcome":"`+outcome+`","pad":"`+strings.Repeat("x", 4000)+`"}}`)
	}
	call := func(id int, name string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":{"timeout_s":60}}}`, id, name)
	}
	cancel := func(id int) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, id)
	}
	outcome := func(t *testing.T, line string) (float64, string) {
		m := decode(t, line)
		return m["id"].(float64), m["result"].(map[string]any)["outcome"].(string)
	}

	t.Run("a ping and a quick call answer while a call is parked", func(t *testing.T) {
		seen = tokens{}
		d := newDaemon(t, handler)
		start := time.Now()
		stdin, out, wait := interactive(t, Config{Project: "/ws", Discover: d.discover})
		send(t, stdin, call(1, "park"), `{"jsonrpc":"2.0","id":2,"method":"ping"}`, call(3, "quick"))
		var ids []float64
		for range 2 {
			id, _ := outcome(t, out.next(t))
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if !slices.Equal(ids, []float64{2, 3}) {
			t.Errorf("answered while parked: %v", ids)
		}
		send(t, stdin, cancel(1))
		id, got := outcome(t, out.next(t))
		if id != 1 || got != "cancelled" {
			t.Errorf("parked call answered %v %q", id, got)
		}
		stdin.Close()
		wait()
		if time.Since(start) > 5*time.Second {
			t.Errorf("the cancel did not release the parked call promptly: %v", time.Since(start))
		}
	})

	tests := []struct {
		name  string
		lines []string
		want  func(park []string) bool
	}{
		{
			"a cancel carries the token the bridge gave the call",
			[]string{call(9, "park"), cancel(9)},
			func(park []string) bool { return len(park) == 1 && strings.HasPrefix(park[0], "jk-mcp-") },
		},
		{
			"a cancel for a call the client tokened carries the client's token",
			[]string{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"park","_meta":{"progressToken":"mine"}}}`, cancel(4)},
			func(park []string) bool { return slices.Equal(park, []string{"mine"}) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seen = tokens{}
			d := newDaemon(t, handler)
			out := serve(t, Config{Discover: d.discover}, tt.lines...)
			seen.mu.Lock()
			park, cancels := slices.Clone(seen.park), slices.Clone(seen.cancel)
			seen.mu.Unlock()
			if !tt.want(park) || !slices.Equal(cancels, park) {
				t.Errorf("park tokens %q, cancel tokens %q", park, cancels)
			}
			if len(out) != 1 {
				t.Fatalf("out = %q", out)
			}
			if _, got := outcome(t, out[0]); got != "cancelled" {
				t.Errorf("outcome %q", got)
			}
		})
	}

	t.Run("many concurrent replies each land whole on their own line", func(t *testing.T) {
		seen = tokens{}
		d := newDaemon(t, handler)
		var lines []string
		for i := 1; i <= 2*maxInFlight; i++ {
			lines = append(lines, call(i, "quick"))
		}
		out := serve(t, Config{Discover: d.discover}, lines...)
		if len(out) != 2*maxInFlight {
			t.Fatalf("%d lines, want %d", len(out), 2*maxInFlight)
		}
		ids := map[float64]bool{}
		for _, l := range out {
			id, got := outcome(t, l)
			if got != "done" {
				t.Errorf("outcome %q", got)
			}
			ids[id] = true
		}
		if len(ids) != 2*maxInFlight {
			t.Errorf("%d distinct ids", len(ids))
		}
	})
}

// deadURL is a loopback URL nothing listens on: connecting is refused at once.
func deadURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr + "/mcp"
}

func shortClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext,
	}}
}

func TestUnreachable(t *testing.T) {
	ping := `{"jsonrpc":"2.0","id":3,"method":"ping"}`
	tests := []struct {
		name     string
		discover func(d *daemon, dead string, asked *atomic.Int32) func(context.Context) (Endpoint, error)
		lines    []string
		asked    int32
		ordered  bool // send each line only after the previous one answered
		check    func(t *testing.T, out []string, d *daemon, stderr string)
	}{
		{
			name: "a dead endpoint is asked for again once and the request sent there",
			discover: func(d *daemon, dead string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				return func(context.Context) (Endpoint, error) {
					if asked.Add(1) == 1 {
						return Endpoint{URL: dead, Token: "old"}, nil
					}
					return d.endpoint(), nil
				}
			},
			lines: []string{ping},
			asked: 2,
			check: func(t *testing.T, out []string, d *daemon, _ string) {
				if len(out) != 1 || !strings.Contains(out[0], `"result"`) {
					t.Errorf("out = %q", out)
				}
				if r := d.requests(); len(r) != 1 || r[0].auth != "Bearer t0k" {
					t.Errorf("requests %+v", r)
				}
			},
		},
		{
			name: "a token replaced meanwhile is read again and the request sent once more",
			discover: func(d *daemon, _ string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				served := d.handle
				d.handle = func(w http.ResponseWriter, r *http.Request, body string) {
					if r.Header.Get("Authorization") != "Bearer t0k" {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
						return
					}
					served(w, r, body)
				}
				return func(context.Context) (Endpoint, error) {
					ep := d.endpoint()
					if asked.Add(1) == 1 {
						ep.Token = "old"
					}
					return ep, nil
				}
			},
			lines: []string{ping},
			asked: 2,
			check: func(t *testing.T, out []string, d *daemon, _ string) {
				if len(out) != 1 || !strings.Contains(out[0], `"result"`) {
					t.Errorf("out = %q", out)
				}
				if r := d.requests(); len(r) != 2 || r[0].auth != "Bearer old" || r[1].auth != "Bearer t0k" {
					t.Errorf("requests %+v", r)
				}
			},
		},
		{
			name: "a daemon that refuses the token it wrote is said, once asked again",
			discover: func(d *daemon, _ string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				d.handle = func(w http.ResponseWriter, _ *http.Request, _ string) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
				}
				return func(context.Context) (Endpoint, error) { asked.Add(1); return d.endpoint(), nil }
			},
			lines: []string{ping},
			asked: 2,
			check: func(t *testing.T, out []string, d *daemon, _ string) {
				if len(out) != 1 || !strings.Contains(out[0], `"message":"jkd answered HTTP 401: unauthorized"`) || len(d.requests()) != 2 {
					t.Errorf("out = %q after %d requests", out, len(d.requests()))
				}
			},
		},
		{
			name: "a daemon that stays down answers requests with an error and drops notifications",
			discover: func(_ *daemon, dead string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				return func(context.Context) (Endpoint, error) {
					asked.Add(1)
					return Endpoint{URL: dead, Token: "x"}, nil
				}
			},
			// The notification goes first, on the reading goroutine: it asks twice, the ping once more.
			lines: []string{initialized, ping},
			asked: 3,
			check: func(t *testing.T, out []string, _ *daemon, stderr string) {
				if len(out) != 1 || !strings.HasPrefix(out[0], `{"jsonrpc":"2.0","id":3,"error":`) || !strings.Contains(out[0], "jkd unreachable: ") {
					t.Errorf("out = %q", out)
				}
				if !strings.Contains(stderr, "jk mcp: jkd unreachable") {
					t.Errorf("stderr = %q", stderr)
				}
			},
		},
		{
			name: "a discovery failure is an error reply and discovery is tried again for the next request",
			discover: func(d *daemon, _ string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				return func(context.Context) (Endpoint, error) {
					if asked.Add(1) == 1 {
						return Endpoint{}, errors.New("jkd did not answer a status request")
					}
					return d.endpoint(), nil
				}
			},
			lines:   []string{ping, `{"jsonrpc":"2.0","id":4,"method":"ping"}`},
			asked:   2,
			ordered: true,
			check: func(t *testing.T, out []string, _ *daemon, _ string) {
				if len(out) != 2 {
					t.Fatalf("out = %q", out)
				}
				joined := strings.Join(out, "\n")
				if !strings.Contains(joined, `"id":3,"error":{"code":-32603,"message":"jkd unreachable: jkd did not answer a status request"}`) ||
					!strings.Contains(joined, `"id":4,"result"`) {
					t.Errorf("out = %q", out)
				}
			},
		},
		{
			name: "a malformed endpoint URL is the bridge's own error",
			discover: func(_ *daemon, _ string, asked *atomic.Int32) func(context.Context) (Endpoint, error) {
				return func(context.Context) (Endpoint, error) {
					asked.Add(1)
					return Endpoint{URL: "http://[::1/mcp"}, nil
				}
			},
			lines: []string{ping},
			asked: 1,
			check: func(t *testing.T, out []string, _ *daemon, _ string) {
				if len(out) != 1 || !strings.Contains(out[0], `"message":"jk mcp: `) {
					t.Errorf("out = %q", out)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &fakeJkd{}
			d := newDaemon(t, e.handle)
			var asked atomic.Int32
			stderr := &lockedBuffer{}
			c := Config{Discover: tt.discover(d, deadURL(t), &asked), Client: shortClient(), Err: stderr}
			var out []string
			if tt.ordered {
				stdin, q, wait := interactive(t, c)
				for _, l := range tt.lines {
					send(t, stdin, l)
					out = append(out, q.next(t))
				}
				stdin.Close()
				wait()
			} else {
				out = serve(t, c, tt.lines...)
			}
			if got := asked.Load(); got != tt.asked {
				t.Errorf("Discover called %d times, want %d", got, tt.asked)
			}
			tt.check(t, out, d, strings.Join(stderr.lines(), "\n"))
		})
	}
}

func TestRunEnds(t *testing.T) {
	t.Run("ctx cancelled while stdin is open", func(t *testing.T) {
		r, w := io.Pipe()
		defer w.Close()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, Config{In: r, Out: io.Discard, Discover: func(context.Context) (Endpoint, error) {
				return Endpoint{}, errors.New("unused")
			}})
		}()
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after ctx was cancelled")
		}
	})

	t.Run("a failed stdout write ends the bridge", func(t *testing.T) {
		d := newDaemon(t, (&fakeJkd{}).handle)
		r, w := io.Pipe()
		defer w.Close()
		done := make(chan error, 1)
		go func() { done <- Run(context.Background(), Config{In: r, Out: failingWriter{}, Discover: d.discover}) }()
		send(t, w, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "writing stdout") {
				t.Errorf("Run = %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Run did not return after stdout failed")
		}
	})

	t.Run("required fields", func(t *testing.T) {
		if err := Run(context.Background(), Config{}); err == nil {
			t.Error("Run with an empty Config succeeded")
		}
	})
}

// The bridge ends its session with the daemon when it is done, however it is done; one that
// opened none asks nothing, and starts no daemon to say so (JK-GNZ4F).
func TestRunEndsItsSession(t *testing.T) {
	hello := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`
	open := func(w http.ResponseWriter, _ *http.Request, body string) {
		if parseMessage(body).method == "initialize" {
			w.Header().Set(sessionHeader, "s1")
		}
		writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}
	want := []string{"s1 Bearer t0k"}
	t.Run("stdin ends", func(t *testing.T) {
		d := newDaemon(t, open)
		serve(t, Config{Discover: d.discover}, hello)
		if !slices.Equal(d.ended, want) {
			t.Errorf("ended %q, want %q", d.ended, want)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		d := newDaemon(t, open)
		r, w := io.Pipe()
		defer w.Close()
		out := newLineQueue()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, Config{In: r, Out: out, Discover: d.discover}) }()
		send(t, w, hello)
		out.next(t)
		cancel()
		<-done
		if !slices.Equal(d.ended, want) {
			t.Errorf("ended %q, want %q", d.ended, want)
		}
	})
	t.Run("no session opened", func(t *testing.T) {
		d := newDaemon(t, open)
		serve(t, Config{Discover: d.discover}, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
		serve(t, Config{Discover: func(context.Context) (Endpoint, error) {
			t.Error("the daemon was looked for to end no session")
			return Endpoint{}, errors.New("unused")
		}})
		if len(d.ended) != 0 {
			t.Errorf("ended %q", d.ended)
		}
	})
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// The client's environment rides on every request as Jk-Env, so the jobs an agent's call starts
// run in the agent's environment; none is sent when there is none, or when it is too large for
// the daemon's headers (said once on Err).
func TestEnvHeader(t *testing.T) {
	big := map[string]string{"HUGE": strings.Repeat("x", maxEnvHeader)}
	for _, tc := range []struct {
		name    string
		env     map[string]string
		want    map[string]string // decoded from every request; nil: no header
		errText string
	}{
		{name: "none", env: nil},
		{name: "the agent's", env: map[string]string{"GOMODCACHE": "/m", "PATH": "/bin", "NL": "a\nb"},
			want: map[string]string{"GOMODCACHE": "/m", "PATH": "/bin", "NL": "a\nb"}},
		{name: "too large", env: big, errText: "over 48 KiB: the jobs this agent starts run in jk's minimal environment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDaemon(t, func(w http.ResponseWriter, _ *http.Request, body string) {
				writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0","id":`+decodeID(body)+`,"result":{}}`)
			})
			errOut := &lockedBuffer{}
			serve(t, Config{Discover: d.discover, Env: tc.env, Err: errOut},
				`{"jsonrpc":"2.0","id":1,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
			reqs := d.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests", len(reqs))
			}
			for _, r := range reqs {
				if tc.want == nil {
					if r.env != "" {
						t.Errorf("Jk-Env sent: %.80s", r.env)
					}
					continue
				}
				raw, err := base64.StdEncoding.DecodeString(r.env)
				var got map[string]string
				if err != nil || json.Unmarshal(raw, &got) != nil || !maps.Equal(got, tc.want) {
					t.Errorf("Jk-Env %q decodes to %v (%v), want %v", r.env, got, err, tc.want)
				}
			}
			if e := strings.Join(errOut.lines(), "\n"); !strings.Contains(e, tc.errText) || (tc.errText == "") != (e == "") {
				t.Errorf("Err %q, want %q", e, tc.errText)
			}
		})
	}
}

// The tools a client lists (jk mcp --tools) and the call form (jk's own verbs) ride on every
// request; none is sent when not asked.
func TestToolsAndCallsHeaders(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cfg          Config
		tools, calls string
	}{
		{name: "neither"},
		{name: "tools", cfg: Config{Tools: []string{"build", "code"}}, tools: "build,code"},
		{name: "cli calls", cfg: Config{CLICalls: true}, calls: "cli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDaemon(t, func(w http.ResponseWriter, _ *http.Request, body string) {
				writeJSON(w, http.StatusOK, `{"jsonrpc":"2.0","id":`+decodeID(body)+`,"result":{}}`)
			})
			cfg := tc.cfg
			cfg.Discover = d.discover
			serve(t, cfg, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
			reqs := d.requests()
			if len(reqs) != 2 {
				t.Fatalf("%d requests", len(reqs))
			}
			for _, r := range reqs {
				if r.tools != tc.tools || r.calls != tc.calls {
					t.Errorf("Jk-Tools %q, Jk-Calls %q; want %q, %q", r.tools, r.calls, tc.tools, tc.calls)
				}
			}
		})
	}
}

// decodeID is a request body's id as raw JSON.
func decodeID(body string) string {
	var m struct{ ID json.RawMessage }
	_ = json.Unmarshal([]byte(body), &m)
	return string(m.ID)
}

// A daemon that forgot the session (restarted without its values, or another daemon): the bridge
// opens a new one, and the repeated initialize carries the environment as every request does, so
// the new session has it.
func TestEnvHeaderOnRenewal(t *testing.T) {
	e := &fakeJkd{forgotten: map[string]bool{"ab12": true}, renewed: "0.51.0"}
	d := newDaemon(t, e.handle)
	env := map[string]string{"GOMODCACHE": "/m"}
	want := base64.StdEncoding.EncodeToString(func() []byte { b, _ := json.Marshal(env); return b }())
	serve(t, Config{Discover: d.discover, Env: env}, hello, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	inits := 0
	for _, r := range d.requests() {
		if r.env != want {
			t.Errorf("a request without the environment: %.120s", r.body)
		}
		if strings.Contains(r.body, `"initialize"`) {
			inits++
		}
	}
	if inits != 2 {
		t.Errorf("%d initializes, want the client's and the renewal's", inits)
	}
}
