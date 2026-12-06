package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func port(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	u, _ := url.Parse(ts.URL)
	return u.Port()
}

func TestAuth(t *testing.T) {
	_, ts, _ := testServer(t, nil)
	cases := []struct {
		name   string
		method string
		path   string
		auth   string // "" none, else header value
		want   int
	}{
		{"missing token", "GET", "/api/status", "", 401},
		{"wrong token", "GET", "/api/status", "Bearer nope", 401},
		{"token prefix", "GET", "/api/status", "Bearer " + testToken[:5], 401},
		{"right token", "GET", "/api/status", "Bearer " + testToken, 200},
		{"scheme is case-insensitive", "GET", "/api/status", "bearer " + testToken, 200},
		{"basic is not bearer", "GET", "/api/status", "Basic " + testToken, 401},
		{"query token on a plain route", "GET", "/api/status?access_token=" + testToken, "", 401},
		{"query token on a POST", "POST", "/api/cancel?access_token=" + testToken, "", 401},
		{"identity needs no token", "GET", "/api/identity", "", 200},
		{"unknown api path, no token", "GET", "/api/nope", "", 401},
		{"unknown api path, token", "GET", "/api/nope", "Bearer " + testToken, 404},
		{"static needs no token", "GET", "/", "", 200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := req(t, ts, c.method, c.path, "", map[string]string{"Authorization": c.auth})
			body := readAll(t, resp)
			if resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.want, body)
			}
			if c.want == 401 && resp.Header.Get("WWW-Authenticate") == "" {
				t.Fatal("401 without WWW-Authenticate")
			}
		})
	}
}

func TestQueryTokenOpensEventStreamsOnly(t *testing.T) {
	_, ts, f := testServer(t, nil)
	f.emit(3, "job-started", nil)
	f.emit(3, "job-finished", map[string]any{"outcome": map[string]any{"job": 3, "status": "succeeded"}})
	for _, path := range []string{"/api/events", "/api/jobs/3/events"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		r, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+path+"?access_token="+testToken, nil)
		resp, err := ts.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 {
			t.Fatalf("%s: status %d", path, resp.StatusCode)
		}
		resp.Body.Close()
		cancel()
	}
}

func TestHostCheck(t *testing.T) {
	_, ts, _ := testServer(t, func(o *Options) { o.Hosts = []string{"devbox.lan"} })
	p := port(t, ts)
	cases := []struct {
		host string
		want int
	}{
		{"127.0.0.1:" + p, 200},
		{"localhost:" + p, 200},
		{"LOCALHOST:" + p, 200},
		{"localhost", 200},
		{"[::1]:" + p, 200},
		{"devbox.lan:" + p, 200},
		{"10.1.2.3:" + p, 200}, // an IP literal cannot be rebound
		{"evil.example:" + p, 421},
		{"evil.example", 421},
		{"127.0.0.1.nip.io:" + p, 421},
		{"localhost:1", 421}, // another port
		{"localhost:" + p + "0", 421},
		{"localhost:", 421},
		{"[::1", 421},
		{"[evil]:" + p, 421},
		{"localhost:+" + p, 421},
	}
	for _, c := range cases {
		t.Run(c.host, func(t *testing.T) {
			resp := req(t, ts, "GET", "/api/status", "", map[string]string{"Host": c.host})
			readAll(t, resp)
			if resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d", resp.StatusCode, c.want)
			}
		})
	}
}

func TestOriginCheck(t *testing.T) {
	_, ts, f := testServer(t, nil)
	p := port(t, ts)
	own := "http://127.0.0.1:" + p
	cases := []struct {
		name   string
		method string
		path   string
		hdr    map[string]string
		want   int
	}{
		{"no origin (CLI)", "POST", "/api/jobs", nil, 202},
		{"own origin", "POST", "/api/jobs", map[string]string{"Origin": own}, 202},
		{"own origin, same-origin fetch", "POST", "/api/jobs", map[string]string{"Origin": own, "Sec-Fetch-Site": "same-origin"}, 202},
		{"another site", "POST", "/api/jobs", map[string]string{"Origin": "http://evil.example"}, 403},
		{"another port", "POST", "/api/jobs", map[string]string{"Origin": "http://127.0.0.1:1"}, 403},
		{"another loopback spelling", "POST", "/api/jobs", map[string]string{"Origin": "http://localhost:" + p}, 403},
		{"https scheme", "POST", "/api/jobs", map[string]string{"Origin": "https://127.0.0.1:" + p}, 403},
		{"null origin", "POST", "/api/jobs", map[string]string{"Origin": "null"}, 403},
		{"origin with a path", "POST", "/api/jobs", map[string]string{"Origin": own + "/x"}, 403},
		{"cross-site fetch metadata", "POST", "/api/jobs", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"same-site is another port", "POST", "/api/jobs", map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
		{"a foreign GET is refused too", "GET", "/api/status", map[string]string{"Origin": "http://evil.example"}, 403},
		{"a foreign event stream", "GET", "/api/events", map[string]string{"Origin": "http://evil.example"}, 403},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := req(t, ts, c.method, c.path, `{"verb":"build","dir":"/w"}`, c.hdr)
			body := readAll(t, resp)
			if resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.want, body)
			}
			if resp.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Fatal("no CORS header is ever sent")
			}
		})
	}
	// A refused request never reached the backend: only the three allowed submits did.
	submits := 0
	for _, c := range f.calls {
		if c == "submit" {
			submits++
		}
	}
	if submits != 3 {
		t.Fatalf("%d submits reached the backend, want 3", submits)
	}
}

func TestSafeHeadersOnEveryAnswer(t *testing.T) {
	_, ts, _ := testServer(t, nil)
	for _, path := range []string{"/api/status", "/api/identity", "/", "/app.js", "/missing.js", "/api/nope"} {
		resp := req(t, ts, "GET", path, "", nil)
		readAll(t, resp)
		for k, v := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"X-Frame-Options":        "DENY",
			"Referrer-Policy":        "no-referrer",
		} {
			if got := resp.Header.Get(k); got != v {
				t.Errorf("%s: %s = %q, want %q", path, k, got, v)
			}
		}
		if strings.HasPrefix(path, "/api/") && resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", path, resp.Header.Get("Cache-Control"))
		}
	}
}

func TestRoutes(t *testing.T) {
	cases := []struct {
		name     string
		method   string
		path     string
		body     string
		want     int
		wantBody string // substring
		call     string // backend call recorded
	}{
		{"identity", "GET", "/api/identity", "", 200, `"id":"abc"`, ""},
		{"status", "GET", "/api/status", "", 200, `"pid":42`, "status"},
		{"status HEAD", "HEAD", "/api/status", "", 200, "", "status"},
		{"submit", "POST", "/api/jobs", `{"verb":"build","dir":"/w","build":{"members":["app"]}}`, 202, `"status":"detached"`, "submit"},
		{"submit body not an object", "POST", "/api/jobs", `[1]`, 400, "JSON object", ""},
		{"submit malformed", "POST", "/api/jobs", `{`, 400, "JSON object", ""},
		{"job", "GET", "/api/jobs/3", "", 200, `"job":3`, "job"},
		{"job unknown", "GET", "/api/jobs/99", "", 404, "no job 99", "job"},
		{"job id not a number", "GET", "/api/jobs/x", "", 400, "positive integer", ""},
		{"job id zero", "GET", "/api/jobs/0", "", 400, "positive integer", ""},
		{"cancel by path", "POST", "/api/jobs/3/cancel", "", 200, `"cancelled":true`, "cancel"},
		{"cancel by params", "POST", "/api/cancel", `{"dir":"/w"}`, 200, `"cancelled":true`, "cancel"},
		{"suspend", "POST", "/api/jobs/3/suspend", "", 200, `"applied":true`, "suspend"},
		{"resume", "POST", "/api/jobs/3/resume", "{}", 200, `"applied":true`, "resume"},
		{"project", "GET", "/api/project?dir=%2Fw&member=app", "", 200, `"name":"demo"`, "project"},
		{"project needs dir", "GET", "/api/project", "", 400, "dir is required", ""},
		{"project unknown param", "GET", "/api/project?dir=/w&project=x", "", 400, "unknown query parameter", ""},
		{"history", "GET", "/api/history?dir=/w&limit=10&since=5", "", 200, `"id":"r1"`, "history"},
		{"history bad since", "GET", "/api/history?since=x", "", 400, "since", ""},
		{"history bad limit", "GET", "/api/history?limit=0", "", 400, "limit", ""},
		{"record", "GET", "/api/history/" + url.PathEscape(histID(1)), "", 200, `"id":` + quoteJSON(histID(1)), "record:" + histID(1)},
		{"record unknown", "GET", "/api/history/" + url.PathEscape(histID(9)), "", 404, "no record", "record:" + histID(9)},
		{"record malformed id", "GET", "/api/history/a%20b", "", 400, "malformed id", ""},
		{"record no build", "GET", "/api/history/" + url.PathEscape("x"+histID(1)), "", 400, "malformed id", ""},
		{"record relative workspace", "GET", "/api/history/1@w", "", 400, "malformed id", ""},
		{"record control character", "GET", "/api/history/" + url.PathEscape(histID(1)+"\n"), "", 400, "malformed id", ""},
		{"details", "GET", "/api/history/" + url.PathEscape(histID(1)) + "/details", "", 200, `{"line":1}`, "details:" + histID(1)},
		{"config", "GET", "/api/config", "", 200, `"rows":[]`, "config"},
		{"toolchains", "GET", "/api/toolchains", "", 200, "toolchain:go", "toolchains"},
		{"decisions", "GET", "/api/decisions", "", 200, `"decisions":[]`, "decisions"},
		{"decision", "GET", "/api/decisions/d1", "", 200, `"state":"open"`, "decision:d1"},
		{"answer", "POST", "/api/decisions/d1", `{"action":"accept"}`, 200, `"state":"accepted"`, "answer:d1"},
		{"answer bad action", "POST", "/api/decisions/d1", `{"action":"maybe"}`, 400, "accept", ""},
		{"wrong method", "GET", "/api/jobs", "", 405, "method not allowed", ""},
		{"wrong method on a job", "DELETE", "/api/jobs/3", "", 405, "method not allowed", ""},
		{"unknown", "GET", "/api/whatever", "", 404, "no such endpoint", ""},
		{"bare /api", "GET", "/api", "", 404, "no such endpoint", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, ts, f := testServer(t, nil)
			f.emit(3, "job-started", nil)
			resp := req(t, ts, c.method, c.path, c.body, nil)
			body := readAll(t, resp)
			if resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.want, body)
			}
			if c.wantBody != "" && !strings.Contains(body, c.wantBody) {
				t.Fatalf("body %q lacks %q", body, c.wantBody)
			}
			if c.method == "HEAD" && body != "" {
				t.Fatalf("HEAD sent a body: %q", body)
			}
			if c.call != "" {
				found := false
				for _, got := range f.calls {
					if got == c.call {
						found = true
					}
				}
				if !found {
					t.Fatalf("backend calls %v lack %q", f.calls, c.call)
				}
			}
			if c.want == 405 && resp.Header.Get("Allow") == "" {
				t.Fatal("405 without Allow")
			}
		})
	}
}

func TestSubmitIsDetachedAndDefaulted(t *testing.T) {
	_, ts, f := testServer(t, nil)
	resp := req(t, ts, "POST", "/api/jobs", `{"verb":"test","dir":"/w","detach":false}`, nil)
	readAll(t, resp)
	p := f.param("submit")
	if p["detach"] != true || p["trigger"] != "web" || !strings.HasPrefix(p["origin"].(string), "http-") || p["verb"] != "test" {
		t.Fatalf("params %v", p)
	}
	resp = req(t, ts, "POST", "/api/jobs", `{"verb":"test","dir":"/w","origin":"tab-1","trigger":"mcp"}`, nil)
	readAll(t, resp)
	p = f.param("submit")
	if p["origin"] != "tab-1" || p["trigger"] != "mcp" {
		t.Fatalf("caller's origin and trigger are kept: %v", p)
	}
	resp = req(t, ts, "POST", "/api/jobs/5/cancel", "", nil)
	readAll(t, resp)
	if p := f.param("cancel"); p["job"] != float64(5) {
		t.Fatalf("cancel params %v", p)
	}
}

func TestSubmitTakesOnlyTheAllowedVerbs(t *testing.T) {
	submits := func(f *fakeBackend) int {
		n := 0
		for _, c := range f.calls {
			if c == "submit" {
				n++
			}
		}
		return n
	}
	_, ts, f := testServer(t, nil)
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"verb":"build","dir":"/w"}`, 202},
		{`{"verb":"test","dir":"/w"}`, 202},
		{`{"verb":"publish","dir":"/w"}`, 403},
		{`{"verb":"install","dir":"/w"}`, 403},
		{`{"verb":"image","dir":"/w"}`, 403},
		{`{"verb":"uninstall","dir":"/w"}`, 403},
		{`{"verb":"run","dir":"/w"}`, 403},
		{`{"dir":"/w"}`, 403},
		{`{"verb":7,"dir":"/w"}`, 403},
	} {
		before := submits(f)
		resp := req(t, ts, "POST", "/api/jobs", tc.body, nil)
		body := readAll(t, resp)
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d: %s", tc.body, resp.StatusCode, tc.want, body)
		}
		if tc.want == 403 && (submits(f) != before || !strings.Contains(body, "[agent] http-verbs")) {
			t.Errorf("%s: reached the backend, or the refusal does not say how to allow it: %s", tc.body, body)
		}
	}
	// The request names no environment for the job.
	readAll(t, req(t, ts, "POST", "/api/jobs", `{"verb":"build","dir":"/w","env":{"GOFLAGS":"-toolexec=/x"}}`, nil))
	if p := f.param("submit"); p["env"] != nil {
		t.Errorf("env reached the backend: %v", p)
	}
	// The operator's list replaces the default.
	_, ts2, _ := testServer(t, func(o *Options) { o.JobVerbs = []string{"test", "publish"} })
	for verb, want := range map[string]int{"publish": 202, "test": 202, "build": 403} {
		resp := req(t, ts2, "POST", "/api/jobs", `{"verb":"`+verb+`","dir":"/w"}`, nil)
		readAll(t, resp)
		if resp.StatusCode != want {
			t.Errorf("JobVerbs %s: %d, want %d", verb, resp.StatusCode, want)
		}
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{&Error{Code: CodeAlreadyRunning, Message: "busy", Data: json.RawMessage(`{"job":4}`)}, 409},
		{&Error{Code: CodeInvalidParams, Message: "bad"}, 400},
		{&Error{Code: CodeUnknownJob}, 404},
		{&Error{Code: CodeShuttingDown}, 503},
		{&Error{Code: CodeMemoryBudget}, 503},
		{&Error{Code: CodeUnsupported}, 501},
		{&Error{Code: CodeDisk}, 507},
		{&Error{Code: CodeDeadline}, 504},
		{&Error{Code: -32050}, 500}, // unknown jk code reads as request-failed
		{context.DeadlineExceeded, 504},
		{io.ErrUnexpectedEOF, 500},
	}
	for _, c := range cases {
		t.Run(c.err.Error(), func(t *testing.T) {
			_, ts, f := testServer(t, nil)
			f.failNext = c.err
			resp := req(t, ts, "POST", "/api/jobs", `{"verb":"build","dir":"/w"}`, nil)
			body := readAll(t, resp)
			if resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.want, body)
			}
			var got struct {
				Error string          `json:"error"`
				Code  int64           `json:"code"`
				Data  json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal([]byte(body), &got); err != nil || got.Error == "" || got.Code == 0 {
				t.Fatalf("error body %s", body)
			}
			if e, ok := c.err.(*Error); ok && e.Data != nil && string(got.Data) != string(e.Data) {
				t.Fatalf("data %s, want %s", got.Data, e.Data)
			}
		})
	}
}

func TestUnsupportedBackends(t *testing.T) {
	_, ts, _ := testServer(t, func(o *Options) {
		o.Status, o.Jobs, o.Projects, o.History, o.Config, o.Toolchains, o.Decisions = nil, nil, nil, nil, nil, nil, nil
		o.Identity = nil
	})
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/status"}, {"POST", "/api/jobs"}, {"GET", "/api/jobs/1"}, {"GET", "/api/jobs/1/events"},
		{"POST", "/api/cancel"}, {"GET", "/api/project?dir=/w"}, {"GET", "/api/history"}, {"GET", "/api/config"},
		{"GET", "/api/toolchains"}, {"GET", "/api/decisions"}, {"POST", "/api/decisions/x"},
	} {
		resp := req(t, ts, c.method, c.path, "{}", nil)
		body := readAll(t, resp)
		if resp.StatusCode != 501 {
			t.Errorf("%s %s: %d %s", c.method, c.path, resp.StatusCode, body)
		}
	}
	resp := req(t, ts, "GET", "/api/identity", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 404 {
		t.Errorf("identity without one: %d", resp.StatusCode)
	}
}

func TestBodyCap(t *testing.T) {
	_, ts, f := testServer(t, func(o *Options) { o.MaxBodyBytes = 1024 })
	big := `{"verb":"build","dir":"` + strings.Repeat("x", 2048) + `"}`
	resp := req(t, ts, "POST", "/api/jobs", big, nil)
	body := readAll(t, resp)
	if resp.StatusCode != 413 || !strings.Contains(body, `"maxBytes":1024`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	for _, c := range f.calls {
		if c == "submit" {
			t.Fatal("a body over the cap was parsed")
		}
	}
}

func TestEpochGate(t *testing.T) {
	s, ts, _ := testServer(t, nil)
	if s.Epoch() != "1.2.3@1700000000000" {
		t.Fatalf("epoch %q", s.Epoch())
	}
	resp := req(t, ts, "GET", "/api/status", "", map[string]string{EpochHeader: "old@1"})
	readAll(t, resp)
	if resp.StatusCode != 200 || resp.Header.Get(EpochHeader) != s.Epoch() {
		t.Fatalf("status is exempt and names the epoch: %d %q", resp.StatusCode, resp.Header.Get(EpochHeader))
	}
	resp = req(t, ts, "GET", "/api/config", "", map[string]string{EpochHeader: "old@1"})
	body := readAll(t, resp)
	if resp.StatusCode != 409 || !strings.Contains(body, "daemon-epoch-mismatch") || !strings.Contains(body, s.Epoch()) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	resp = req(t, ts, "GET", "/api/config", "", map[string]string{EpochHeader: s.Epoch()})
	readAll(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("matching epoch: %d", resp.StatusCode)
	}
	resp = req(t, ts, "GET", "/api/config", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("no epoch header (CLI): %d", resp.StatusCode)
	}
}

func TestAdmission(t *testing.T) {
	_, ts, _ := testServer(t, func(o *Options) { o.MaxStreams = 1 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	r.Header.Set("Authorization", "Bearer "+testToken)
	first, err := ts.Client().Do(r)
	if err != nil || first.StatusCode != 200 {
		t.Fatalf("first stream: %v %v", err, first)
	}
	defer first.Body.Close()
	resp := req(t, ts, "GET", "/api/events", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("second stream: %d", resp.StatusCode)
	}
	// Calls have their own lane.
	resp = req(t, ts, "GET", "/api/status", "", nil)
	readAll(t, resp)
	if resp.StatusCode != 200 {
		t.Fatalf("a call while streams are full: %d", resp.StatusCode)
	}
}

func TestNewNeedsToken(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("a server without a token")
	}
	if _, err := New(Options{Token: "  "}); err == nil {
		t.Fatal("a blank token")
	}
}

func TestListen(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:0", "[::]:0", "example.com:0"} {
		if l, err := Listen(addr, false); err == nil {
			l.Close()
			t.Errorf("%s: listened without allowRemote", addr)
		}
	}
	l, err := Listen(":0", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if ip := l.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() {
		t.Fatalf("default host %v", ip)
	}
	if _, err := Listen("nope", false); err == nil {
		t.Fatal("a malformed address")
	}
}

func TestStatusForTable(t *testing.T) {
	if statusFor(CodeVersionSkew) != http.StatusConflict || statusFor(CodeAuth) != http.StatusForbidden {
		t.Fatal("mapping")
	}
}

// histID is a history id as GET /api/history gives it: "<build>@<absolute workspace>".
func histID(build int) string {
	ws := "/w/ws"
	if runtime.GOOS == "windows" {
		ws = `C:\w\ws`
	}
	return strconv.Itoa(build) + "@" + filepath.Clean(ws)
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
