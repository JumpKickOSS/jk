package pipeline

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/protocol"
)

// TestRegistryPut covers fetch/put, the upload a publish sends through jkd: the body is the
// file's, the realm's login goes only to the origin it is bound to, a 5xx is tried again with the
// whole body, a 409 is the publisher's to judge, and a 401 is an error naming the login sent,
// never the secret.
func TestRegistryPut(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}  // path -> body
	auth := map[string]string{} // path -> Authorization
	fails := map[string]int{"/flaky/a.jar": 1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		auth[r.URL.Path] = r.Header.Get("Authorization")
		switch {
		case fails[r.URL.Path] > 0:
			fails[r.URL.Path]--
			w.WriteHeader(http.StatusBadGateway)
		case strings.HasPrefix(r.URL.Path, "/held/"):
			w.WriteHeader(http.StatusConflict)
		case strings.HasPrefix(r.URL.Path, "/locked/"):
			w.WriteHeader(http.StatusUnauthorized)
		default:
			got[r.URL.Path] = string(b) + "|" + r.Header.Get("Content-Type")
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	credDir := filepath.Join(home, "creds")
	if err := os.MkdirAll(filepath.Join(credDir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "repo", "corp"), []byte("basic "+srv.URL+"\nalice\nsecret-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "repo", "elsewhere"), []byte("basic https://other.example\nbob\nother-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := filepath.Join(home, "a.jar")
	if err := os.WriteFile(body, []byte("jar bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newRegistryFetch(creds.Store{Dir: credDir}, nil, nil)
	f.wait = func(int) time.Duration { return time.Millisecond }
	ctx := context.Background()
	basic := "Basic YWxpY2U6c2VjcmV0LXB3" // alice:secret-pw

	cases := []struct {
		name, path, realm string
		status            int
		auth              string
		err               string
	}{
		{name: "the realm's login, bound to this origin", path: "/repo/a.jar", realm: "corp", status: 201, auth: basic},
		{name: "a login bound elsewhere is not sent", path: "/anon/a.jar", realm: "elsewhere", status: 201},
		{name: "a 502 is tried again with the whole body", path: "/flaky/a.jar", realm: "corp", status: 201, auth: basic},
		{name: "a 409 is the publisher's to judge", path: "/held/a.jar", realm: "corp", status: 409, auth: basic},
		{name: "a 401 names the login sent", path: "/locked/a.jar", realm: "corp", err: "HTTP 401 (sent the basic login"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := f.put(ctx, protocol.PutParams{URL: srv.URL + c.path, Realm: c.realm, Path: body, ContentType: "application/java-archive"})
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				if strings.Contains(err.Error(), "secret-pw") {
					t.Fatalf("the error holds the secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != c.status {
				t.Errorf("status %d, want %d", res.Status, c.status)
			}
			mu.Lock()
			defer mu.Unlock()
			if auth[c.path] != c.auth {
				t.Errorf("Authorization %q, want %q", auth[c.path], c.auth)
			}
			if c.status == 201 && got[c.path] != "jar bytes|application/java-archive" {
				t.Errorf("the server got %q", got[c.path])
			}
		})
	}
	if _, err := f.put(ctx, protocol.PutParams{URL: "file:///etc/passwd", Path: body}); err == nil {
		t.Error("a file: URL was put")
	}
	if _, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/repo/b.jar", Path: filepath.Join(home, "absent")}); err == nil {
		t.Error("a missing file was put")
	}
}

// TestRegistryPost covers fetch/put with method POST, the shape of a registry's API calls (the
// Central Portal's upload, status and release): the body is the file's, the answer's body comes
// back for the sender to read, a 5xx is not sent again (a POST may have taken effect), and auth
// "bearer" sends the login as a bearer token: a basic login as the base64 of user:password, the
// Portal's user-token form.
func TestRegistryPost(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	auth := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls[r.URL.Path]++
		auth[r.URL.Path] = r.Header.Get("Authorization")
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/api/upload":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, "dep-"+string(b)+"|"+r.Header.Get("Content-Type"))
		case "/api/broken":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "upstream down")
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	credDir := filepath.Join(home, "creds")
	if err := os.MkdirAll(filepath.Join(credDir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "repo", "central"), []byte("basic "+srv.URL+"\nalice\nsecret-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := filepath.Join(home, "b.zip")
	if err := os.WriteFile(body, []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newRegistryFetch(creds.Store{Dir: credDir}, nil, nil)
	f.wait = func(int) time.Duration { return time.Millisecond }
	ctx := context.Background()

	res, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/api/upload", Realm: "central", Path: body, ContentType: "multipart/form-data; boundary=x", Method: "POST", Auth: "bearer"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 201 || res.Body != "dep-zip|multipart/form-data; boundary=x" {
		t.Errorf("result %+v", res)
	}
	if want := "Bearer YWxpY2U6c2VjcmV0LXB3"; auth["/api/upload"] != want {
		t.Errorf("Authorization %q, want %q", auth["/api/upload"], want)
	}
	res, err = f.put(ctx, protocol.PutParams{URL: srv.URL + "/api/broken", Realm: "central", Path: body, Method: "POST"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 502 || res.Body != "upstream down" || calls["/api/broken"] != 1 {
		t.Errorf("a POST answered 502: %+v after %d calls, want one call", res, calls["/api/broken"])
	}
	if auth["/api/broken"] != "Basic YWxpY2U6c2VjcmV0LXB3" {
		t.Errorf("without auth bearer the login goes as it is stored: %q", auth["/api/broken"])
	}
	if _, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/api/upload", Path: body, Method: "DELETE"}); err == nil {
		t.Error("a DELETE was sent")
	}
}
