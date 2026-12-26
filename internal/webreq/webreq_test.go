package webreq

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"HTTPS://Repo.Example:443/a?b": "https://repo.example",
		"https://repo.example:8443/a":  "https://repo.example:8443",
		"http://repo.example:80":       "http://repo.example",
		"http://repo.example:443":      "http://repo.example:443",
		"https://u:p@repo.example/x":   "https://repo.example",
		"https://[2001:DB8::1]:8443/x": "https://[2001:db8::1]:8443",
		"https://a.repo.example/x":     "https://a.repo.example",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := Origin(u); got != want {
			t.Errorf("%s: %s, want %s", raw, got, want)
		}
	}
}

func TestMessagesHoldNoQuery(t *testing.T) {
	if got := Redact("https://alice:MADEUP@h/p?token=MADEUP#MADEUP"); got != "https://h/p" {
		t.Errorf("redacted to %s", got)
	}
	inner := errors.New("connection refused")
	for name, err := range map[string]error{
		"one":     &url.Error{Op: "Put", URL: "http://h/a?token=MADEUP", Err: inner},
		"wrapped": fmt.Errorf("sending: %w", &url.Error{Op: "Put", URL: "http://h/a?token=MADEUP", Err: inner}),
		"nested":  &url.Error{Op: "Get", URL: "http://h/?q=MADEUP", Err: &url.Error{Op: "Get", URL: "http://i/?q=MADEUP", Err: inner}},
	} {
		if got := Cause(err); !errors.Is(got, inner) || strings.Contains(got.Error(), "MADEUP") {
			t.Errorf("%s: %v", name, got)
		}
	}
	if Cause(inner) != inner || Cause(nil) != nil {
		t.Error("an error that names no URL was changed")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://h/%zz?token=MADEUP")
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	if _, err := http.Get(srv.URL); err == nil || strings.Contains(Cause(err).Error(), "MADEUP") {
		t.Errorf("an unparsable Location: %v", Cause(err))
	}
}

// A redirect that leaves the origin a login was given for (another port, a subdomain, and back
// again) carries no Authorization; one within it does. localhost and *.localhost stand for a host
// and its subdomain: both are dialed at the test's server.
func TestRedirectDropsTheLoginOffOrigin(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{} // host+path -> Authorization
	var to map[string]string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen[r.Host+r.URL.Path] = r.Header.Get("Authorization")
		if next := to[r.URL.Path]; next != "" {
			http.Redirect(w, r, next, http.StatusTemporaryRedirect)
		}
	})
	a, b := httptest.NewServer(h), httptest.NewServer(h)
	defer a.Close()
	defer b.Close()
	portOf := func(s *httptest.Server) string { return s.URL[strings.LastIndex(s.URL, ":"):] }
	home, sub, other := "http://repo.test"+portOf(a), "http://cdn.repo.test"+portOf(a), "http://repo.test"+portOf(b)
	to = map[string]string{
		"/same": home + "/end-same", "/port": other + "/end-port", "/sub": sub + "/end-sub",
		"/back": other + "/hop", "/hop": home + "/end-back",
	}
	tr := &http.Transport{Proxy: func(r *http.Request) (*url.URL, error) { return url.Parse("http://127.0.0.1:" + r.URL.Port()) }}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: Redirect}
	for path, want := range map[string]struct{ at, auth string }{
		"/same": {home + "/end-same", "Bearer made-up"},
		"/port": {other + "/end-port", ""},
		"/sub":  {sub + "/end-sub", ""},
		"/back": {home + "/end-back", ""},
	} {
		req, _ := http.NewRequest(http.MethodGet, home+path, nil)
		req.Header.Set("Authorization", "Bearer made-up")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		mu.Lock()
		got, reached := seen[strings.TrimPrefix(want.at, "http://")]
		mu.Unlock()
		if !reached || got != want.auth {
			t.Errorf("%s: %s reached %v with Authorization %q, want %q", path, want.at, reached, got, want.auth)
		}
	}
}

// A PUT or POST answered 301, 302 or 303 is not turned into a GET: its answer is the redirect. One
// answered 307 or 308 is sent again whole.
func TestRedirectNeverTurnsAPutIntoAGet(t *testing.T) {
	for status, end := range map[int]int{301: 301, 302: 302, 303: 303, 307: 200, 308: 200} {
		var got []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = append(got, r.Method+" "+r.URL.Path)
			if r.URL.Path == "/a" {
				w.Header().Set("Location", "/signin")
				w.WriteHeader(status)
			}
		}))
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/a", strings.NewReader("x"))
		resp, err := (&http.Client{CheckRedirect: Redirect}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		srv.Close()
		if resp.StatusCode != end || strings.Contains(strings.Join(got, ","), "GET") {
			t.Errorf("%d: answered %d after %v", status, resp.StatusCode, got)
		}
	}
}

func TestRedirectRefusesPlainHTTP(t *testing.T) {
	from, _ := http.NewRequest(http.MethodGet, "https://h/a?t=MADEUP", nil)
	to, _ := http.NewRequest(http.MethodGet, "http://h/a?t=MADEUP", nil)
	err := Redirect(to, []*http.Request{from})
	if !errors.Is(err, ErrPlainRedirect) || strings.Contains(err.Error(), "MADEUP") {
		t.Errorf("https to http: %v", err)
	}
}
