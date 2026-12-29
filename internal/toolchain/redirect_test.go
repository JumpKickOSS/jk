package toolchain

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// A checksum file, index or archive asked for over https is never fetched over plain http behind
// the catalog's back: the default client refuses that redirect (the plain-http rules only judge
// the URLs a catalog names).
func TestDefaultClientRefusesARedirectToPlainHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("0000  attacker.tar.gz\n"))
	}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/same" {
			_, _ = w.Write([]byte("ok"))
			return
		}
		if r.URL.Path == "/hop" {
			http.Redirect(w, r, "/same", http.StatusFound)
			return
		}
		http.Redirect(w, r, plain.URL+"/SHASUMS256.txt", http.StatusFound)
	}))
	defer secure.Close()
	// The test servers are loopback, which plain http may reach; here it stands for a remote host.
	old := plainHTTPAllowed
	plainHTTPAllowed = func(string) bool { return false }
	defer func() { plainHTTPAllowed = old }()

	s, err := New(Config{Sync: noSync, Root: filepath.Join(t.TempDir(), "store"), Platform: linuxAMD})
	if err != nil {
		t.Fatal(err)
	}
	c, ok := s.http.(*http.Client)
	if !ok {
		t.Fatalf("default client %T", s.http)
	}
	c.Transport = secure.Client().Transport // trust the test certificate; the redirect rule is the one under test
	if resp, err := c.Get(secure.URL + "/SHASUMS256.txt"); err == nil {
		resp.Body.Close()
		t.Fatalf("https redirected to plain http was followed: %s", resp.Request.URL)
	} else if !errors.Is(err, ErrInsecure) {
		t.Fatalf("refused, but not as insecure: %v", err)
	}
	resp, err := c.Get(secure.URL + "/hop")
	if err != nil {
		t.Fatalf("an https to https redirect: %v", err)
	}
	resp.Body.Close()
}

// A catalog may name an address with a login; a refusal says the address without it.
func TestARefusalSaysNoLogin(t *testing.T) {
	err := Entry{ChecksumURL: "http://bob:zqxlogin@h.example/sums?token=zqxlogin"}.plainHTTPVouched()
	if err == nil || strings.Contains(err.Error(), "zqxlogin") || !strings.Contains(err.Error(), "http://h.example/sums") {
		t.Errorf("got %v", err)
	}
}
