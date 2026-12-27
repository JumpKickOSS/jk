package pipeline

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// TestRegistryFetchRateLimit covers a registry's HTTP 429 as jk's Http and HostCooldown answer
// it: a short Retry-After is waited out and the request asked again; a 429 with no Retry-After
// (Maven Central sends none) or a long one fails now and leaves the host alone for the cooldown,
// so one refusal costs one request and later fetches of that host send nothing until it lapses;
// another host is not affected.
func TestRegistryFetchRateLimit(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		n := hits[r.URL.Path]
		mu.Unlock()
		switch {
		case r.URL.Path == "/pause" && n == 1:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.HasPrefix(r.URL.Path, "/quota"):
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			_, _ = io.WriteString(w, "ok "+r.URL.Path)
		}
	}))
	defer srv.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "other")
	}))
	defer other.Close()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	var slept []time.Duration
	f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
	f.now = func() time.Time { return now }
	f.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	dir := t.TempDir()
	ctx := context.Background()

	// A pause of 2 s asked for: waited, then answered.
	r, err := f.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + "/pause"})
	if err != nil || r.Path == "" {
		t.Fatalf("fetch after a short Retry-After: %+v %v", r, err)
	}
	if len(slept) != 1 || slept[0] != 2*time.Second {
		t.Errorf("waited %v, want the 2 s the server asked for", slept)
	}

	// A quota refusal: one request, an error naming the 429, no retry.
	_, err = f.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + "/quota/a"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") || !strings.Contains(err.Error(), "rate-limiting") {
		t.Fatalf("fetch of a refusing host: %v", err)
	}
	// Later requests to that host send nothing while it cools down, whatever the path.
	_, err = f.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + "/fine"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("fetch during the cooldown: %v, want the 429 without a request", err)
	}
	mu.Lock()
	if hits["/quota/a"] != 1 || hits["/fine"] != 0 {
		t.Errorf("requests sent: %v, want one for the refusal and none during the cooldown", hits)
	}
	mu.Unlock()
	// Another host is asked as usual.
	if _, err := f.fetch(ctx, dir, protocol.FetchParams{URL: other.URL + "/x"}); err != nil {
		t.Fatalf("another host during the cooldown: %v", err)
	}
	// After the cooldown the host is asked again.
	now = now.Add(defaultCooldown + time.Second)
	if _, err := f.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + "/fine"}); err != nil {
		t.Fatalf("fetch after the cooldown: %v", err)
	}
}

// TestRegistryFetchPost covers fetch/get's POST: a query API's body is sent from the sender's
// file with its content type, the answer is a file as for a GET, and a body that is not a file,
// or another method, is refused without a request.
func TestRegistryFetchPost(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.Header.Get("Content-Type") + " " + string(b)
		_, _ = io.WriteString(w, `{"results":[]}`)
	}))
	defer srv.Close()
	f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
	dir := t.TempDir()
	body := filepath.Join(t.TempDir(), "q.json")
	if err := os.WriteFile(body, []byte(`{"queries":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := f.fetch(context.Background(), dir, protocol.FetchParams{URL: srv.URL + "/v1/querybatch", Method: "POST", BodyPath: body, ContentType: "application/json"})
	if err != nil {
		t.Fatal(err)
	}
	if got != `POST application/json {"queries":[]}` {
		t.Errorf("server saw %q", got)
	}
	if b, _ := os.ReadFile(r.Path); string(b) != `{"results":[]}` {
		t.Errorf("answer %q", b)
	}
	if _, err := os.Stat(body); err != nil {
		t.Errorf("the sender's body file went: %v", err)
	}
	got = ""
	for _, p := range []protocol.FetchParams{
		{URL: srv.URL + "/q", Method: "POST", BodyPath: filepath.Join(dir, "absent")},
		{URL: srv.URL + "/q", Method: "DELETE"},
	} {
		if _, err := f.fetch(context.Background(), dir, p); err == nil {
			t.Errorf("fetch %+v: no error", p)
		}
	}
	if got != "" {
		t.Errorf("a refused fetch reached the server: %q", got)
	}
}

// TestRegistryFetchSigned: a request a pack signed goes out with its signature and no login of jkd's,
// is followed nowhere else, and its headers are in no error and no log line.
func TestRegistryFetchSigned(t *testing.T) {
	const signature, session = "AWS4-HMAC-SHA256 made-up-signature", "made-up-session"
	var asked []string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked = append(asked, "elsewhere "+r.URL.Path) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/unsigned" {
			_, _ = io.WriteString(w, r.Header.Get("Authorization"))
			return
		}
		if r.Header.Get("Authorization") != signature || r.Header.Get("X-Amz-Security-Token") != session {
			t.Errorf("%s: Authorization %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("x-goog-generation", "7")
			_, _ = io.WriteString(w, "ok")
		case "/moved":
			http.Redirect(w, r, other.URL+"/moved", http.StatusTemporaryRedirect)
		default:
			http.Error(w, "<Error><Code>AccessDenied</Code><Token>"+session+"</Token></Error>", http.StatusForbidden)
		}
	}))
	defer srv.Close()
	store := filepath.Join(t.TempDir(), "creds")
	if err := os.MkdirAll(filepath.Join(store, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "repo", "corp"), []byte("bearer "+srv.URL+"\njkds-own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	f := newRegistryFetch(creds.Store{Dir: store}, slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})), nil)
	get := func(path string, signed map[string]string) (string, error) {
		r, err := f.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + path, Realm: "corp", Signed: signed})
		b, _ := os.ReadFile(r.Path)
		return string(b), err
	}
	headers := map[string]string{"Authorization": signature, "x-amz-security-token": session}
	if b, err := get("/ok", headers); err != nil || b != "ok" {
		t.Errorf("signed: %q %v", b, err)
	}
	if r, err := f.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + "/ok", Signed: headers}); err != nil || r.Headers["X-Goog-Generation"] != "7" {
		t.Errorf("the store's own headers: %v %v", r.Headers, err)
	}
	if b, err := get("/unsigned", nil); err != nil || b != "Bearer jkds-own" {
		t.Errorf("jkd's own login of the host: %q %v", b, err)
	}
	said := log.String()
	for path, want := range map[string]string{"/moved": "HTTP 307", "/denied": "HTTP 403 AccessDenied (the signature the pack sent with it was refused)"} {
		_, err := get(path, headers)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
			continue
		}
		said += err.Error()
	}
	if len(asked) > 0 {
		t.Errorf("a signed request was sent on: %v", asked)
	}
	if strings.Contains(said, "made-up") {
		t.Errorf("a header is in an error or the log: %s", said)
	}
	if _, err := get("/ok", map[string]string{"Cookie": "a=b"}); err == nil || !strings.Contains(err.Error(), "not a header") {
		t.Errorf("a Cookie was taken: %v", err)
	}
}

// TestRegistryFetchRefusesRedirectToPlainHTTP covers fetch/get, the pack's route to every
// registry (Central, its mirror, a private repository): a file asked for over https is never
// fetched over plain http behind the pack's back, as the toolchain's default client refuses it;
// an https to https redirect is followed.
func TestRegistryFetchRefusesRedirectToPlainHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "attacker")
	}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/same":
			_, _ = io.WriteString(w, "ok")
		case "/hop":
			http.Redirect(w, r, "/same", http.StatusFound)
		default:
			http.Redirect(w, r, plain.URL+"/a.jar.sha1", http.StatusFound)
		}
	}))
	defer secure.Close()
	f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
	f.client.Transport = secure.Client().Transport // trust the test certificate; the redirect rule is under test
	dir := t.TempDir()
	ctx := context.Background()
	if r, err := f.fetch(ctx, dir, protocol.FetchParams{URL: secure.URL + "/a.jar.sha1"}); err == nil {
		b, _ := os.ReadFile(r.Path)
		t.Fatalf("https redirected to plain http was followed: %q", b)
	} else if !errors.Is(err, webreq.ErrPlainRedirect) {
		t.Fatalf("refused, but not as a redirect to plain http: %v", err)
	}
	r, err := f.fetch(ctx, dir, protocol.FetchParams{URL: secure.URL + "/hop"})
	if err != nil {
		t.Fatalf("an https to https redirect: %v", err)
	}
	if b, _ := os.ReadFile(r.Path); string(b) != "ok" {
		t.Fatalf("https to https redirect answered %q", b)
	}
}

// TestRegistryFetchSilence: a registry that accepts a request and then says nothing — no headers,
// or a body that stops — fails the fetch within the bound, naming the URL, and is not asked again
// within the request (a second try would only wait as long): the pack goes on to its next
// repository.
func TestRegistryFetchSilence(t *testing.T) {
	quit := make(chan struct{})
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		if r.URL.Path == "/stalls" {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "first bytes")
			w.(http.Flusher).Flush()
		}
		select { // accepted, and then nothing
		case <-r.Context().Done():
		case <-quit:
		}
	}))
	defer srv.Close()
	defer close(quit)

	for _, tc := range []struct{ path, want string }{
		{"/silent", ": got no answer within 150ms"},
		{"/stalls", ": the body stopped arriving: no bytes for 150ms"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
			f.answerWithin, f.stallWithin = 150*time.Millisecond, 150*time.Millisecond
			f.sleep = func(context.Context, time.Duration) error { return nil }
			start := time.Now()
			_, err := f.fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + tc.path})
			if err == nil || err.Error() != srv.URL+tc.path+tc.want {
				t.Fatalf("fetch of a silent registry: %v, want %q", err, srv.URL+tc.path+tc.want)
			}
			if d := time.Since(start); d > quick {
				t.Errorf("the fetch took %v to give up%s", d, loadNote())
			}
			mu.Lock()
			defer mu.Unlock()
			if hits[tc.path] != 1 {
				t.Errorf("%s asked %d times, want once: silence is not asked again", tc.path, hits[tc.path])
			}
		})
	}
}

// A pack that holds a document asks after it by its ETag, and downloads it only when it changed.
func TestRegistryFetchNotModified(t *testing.T) {
	etag, sent := `"v1"`, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Header.Get("If-None-Match"))
		if r.URL.Path == "/odd" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = io.WriteString(w, "body")
	}))
	defer srv.Close()
	f := newRegistryFetch(creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}, nil, nil)
	dir, ctx := t.TempDir(), context.Background()
	get := func(path, held string) (protocol.FetchResult, error) {
		return f.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + path, IfNoneMatch: held})
	}
	if r, err := get("/a", ""); err != nil || r.Path == "" || r.ETag != `"v1"` || r.NotModified {
		t.Fatalf("the first: %+v, %v", r, err)
	}
	if r, err := get("/a", `"v1"`); err != nil || !r.NotModified || r.Path != "" || r.ETag != `"v1"` {
		t.Errorf("an unchanged one: %+v, %v", r, err)
	}
	etag = `"v2"`
	if r, err := get("/a", `"v1"`); err != nil || r.NotModified || r.Path == "" || r.ETag != `"v2"` {
		t.Errorf("a changed one: %+v, %v", r, err)
	}
	if r, err := get("/odd", ""); err == nil {
		t.Errorf("a 304 nobody asked for: %+v", r)
	}
	if !slices.Equal(sent, []string{"", `"v1"`, `"v1"`, ""}) {
		t.Errorf("sent %q", sent)
	}
}
