package toolchain

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/protocol"
)

// asked records what Authorization each path of a server was asked with.
type asked struct {
	mu sync.Mutex
	by map[string]string
}

func (a *asked) note(r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.by == nil {
		a.by = map[string]string{}
	}
	a.by[r.URL.Path] = r.Header.Get("Authorization")
}

// An entry's realm names the login its archive is asked for with. It goes to the archive's own
// origin: not to where that redirects, not to the checksum file's host, and an entry with no realm
// asks for none. The digest decides as ever, and a login that could not be read is said once the
// host refuses.
func TestDownloadLoginStaysAtItsOrigin(t *testing.T) {
	const login = "Basic bWFkZTp1cA=="
	body := tarGz(t, dir("x/"), exe("x/bin/java", "fake"))
	sum := sha(body)
	var elsewhere, mirror asked
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.note(r)
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			_, _ = w.Write([]byte(sum + "\n"))
			return
		}
		_, _ = w.Write(body)
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirror.note(r)
		switch {
		case r.URL.Path == "/open.tar.gz":
			_, _ = w.Write(body)
		case r.Header.Get("Authorization") != login:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/moved.tar.gz":
			http.Redirect(w, r, other.URL+"/moved.tar.gz", http.StatusFound)
		default:
			_, _ = w.Write(body)
		}
	}))
	defer srv.Close()
	gives := func(_ context.Context, realm, url string) (string, error) {
		if realm != "jdks" || !strings.HasPrefix(url, srv.URL+"/") {
			t.Errorf("asked for the login of %s at %s", realm, url)
		}
		return login, nil
	}
	fails := func(context.Context, string, string) (string, error) { return "", errors.New("made-up reason") }
	for _, tc := range []struct {
		name   string
		e      Entry
		login  func(context.Context, string, string) (string, error)
		fails  string
		is     error
		header string // what the mirror was asked with
	}{
		{name: "sent", e: Entry{URL: "/a.tar.gz", Realm: "jdks", SHA256: sum}, login: gives, header: login},
		{name: "dropped on a redirect", e: Entry{URL: "/moved.tar.gz", Realm: "jdks", SHA256: sum}, login: gives, header: login},
		{name: "not to the checksum's host", e: Entry{URL: "/b.tar.gz", Realm: "jdks", ChecksumURL: other.URL + "/b.tar.gz.sha256"}, login: gives, header: login},
		{name: "no realm", e: Entry{URL: "/open.tar.gz", SHA256: sum}, login: gives},
		{name: "the digest still decides", e: Entry{URL: "/c.tar.gz", Realm: "jdks", SHA256: strings.Repeat("0", 64)}, login: gives, is: ErrDigestMismatch, fails: "sha256", header: login},
		{name: "a login that cannot be read", e: Entry{URL: "/d.tar.gz", Realm: "jdks", SHA256: sum}, login: fails, fails: "made-up reason"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(Config{Sync: noSync, Root: filepath.Join(t.TempDir(), "store"), Platform: linuxAMD, Retry: RetryPolicy{Attempts: 1, Base: 1}})
			if err != nil {
				t.Fatal(err)
			}
			path := tc.e.URL
			tc.e.Vendor, tc.e.Version, tc.e.Platform, tc.e.Archive, tc.e.StripComponents = "acme", "1.0.0", linuxAMD, "tar.gz", 1
			tc.e.URL = srv.URL + path
			_, err = s.Install(context.Background(), "jdkx", tc.e, InstallOptions{Login: tc.login})
			switch {
			case tc.fails == "" && err != nil:
				t.Fatal(err)
			case tc.fails != "" && (err == nil || !strings.Contains(err.Error(), tc.fails)):
				t.Fatalf("error %v, want %q in it", err, tc.fails)
			case tc.is != nil && !errors.Is(err, tc.is):
				t.Fatalf("error %v is not %v", err, tc.is)
			}
			if got := mirror.by[path]; got != tc.header {
				t.Errorf("the mirror was asked with %q, want %q", got, tc.header)
			}
		})
	}
	if len(elsewhere.by) != 2 {
		t.Errorf("the other host was asked for %v", elsewhere.by)
	}
	for path, auth := range elsewhere.by {
		if auth != "" {
			t.Errorf("the other host got the mirror's login with %s", path)
		}
	}
}

// A pack's catalog is asked for again when a file it was made from changed, appeared or went,
// however fresh the copy; offline the copy still answers.
func TestPackCatalogFollowsWhatItWasMadeFrom(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	if err := s.Register(Descriptor{Kind: "jdkx", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{vendor}-{version}",
		Catalog: protocol.ToolchainCatalog{FromPack: true}}); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings")
	times := 0
	index := askOnly(func(context.Context) (protocol.CatalogResult, error) {
		times++
		return protocol.CatalogResult{Reads: []string{settings}, Entries: []protocol.ToolchainCatalogEntry{
			{Vendor: "acme", Version: "1.0.0", Platform: linuxAMD, URL: "https://example.invalid/a.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"}}}, nil
	})
	want := func(step string, n int, offline bool) {
		t.Helper()
		_, err := s.Select(context.Background(), Request{Kind: "jdkx", Requirement: "1", Index: index, NoDiscover: true, Offline: offline})
		if err != nil && !(offline && errors.Is(err, ErrOffline)) {
			t.Fatal(err)
		}
		if times != n {
			t.Errorf("%s: the pack was asked %d times, want %d", step, times, n)
		}
	}
	want("first", 1, false)
	want("nothing changed", 1, false)
	writeFile(t, settings, "a mirror")
	want("offline", 1, true)
	want("the file appeared", 2, false)
	want("nothing changed since", 2, false)
	writeFile(t, settings, "another mirror")
	want("the file changed", 3, false)
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	want("the file went", 4, false)
}
