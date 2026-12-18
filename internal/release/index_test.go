package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestParseIndex(t *testing.T) {
	for _, tc := range []struct {
		name, in, err string
	}{
		{"issued only", "issued 100\n", ""},
		{"full", "issued 100\nform 0 0.73.1 defunct 2026-12-31\nform 1 0.74.1 live\nrelease 0.74.1 1 0\nrelease 0.74.11 1 0\nwithdrawn 0.74.0 0.74.1\nwithdrawn 0.74.10 0.74.11\n", ""},
		{"no newline", "issued 100", "newline"},
		{"empty", "", "newline"},
		{"bad issued", "issued x\n", "issued"},
		{"issued not first", "form 1 0.74.1 live\nissued 100\n", "issued"},
		{"forms out of order", "issued 1\nform 2 0.80.0 live\nform 1 0.74.1 live\n", "out of order"},
		{"form twice", "issued 1\nform 1 0.74.0 live\nform 1 0.74.1 live\n", "out of order"},
		{"form after withdrawal", "issued 1\nwithdrawn 0.74.0 0.74.1\nform 1 0.74.1 live\n", "after a release or a withdrawal"},
		{"form after release", "issued 1\nrelease 0.74.1 1 0\nform 1 0.74.1 live\n", "after a release or a withdrawal"},
		{"release after withdrawal", "issued 1\nwithdrawn 0.74.0 0.74.1\nrelease 0.74.1 1 0\n", "after a withdrawal"},
		{"releases out of order", "issued 1\nrelease 0.74.10 1 0\nrelease 0.74.9 1 0\n", "out of order"},
		{"bad release form", "issued 1\nrelease 0.74.1 x 0\n", "bad release"},
		{"release without reads-since", "issued 1\nrelease 0.74.1 1\n", "bad line"},
		{"reads a form newer than it writes", "issued 1\nrelease 0.74.1 1 2\n", "bad release"},
		{"reads older forms", "issued 1\nrelease 0.74.1 2 1\n", ""},
		{"previous", "issued 1\nprevious aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nform 1 0.74.1 live\n", ""},
		{"previous not second", "issued 1\nform 1 0.74.1 live\nprevious aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n", "bad line"},
		{"bad previous", "issued 1\nprevious ABC\n", "bad previous"},
		{"withdrawals out of order", "issued 1\nwithdrawn 0.74.10 0.74.11\nwithdrawn 0.74.9 0.74.11\n", "out of order"},
		{"own successor", "issued 1\nwithdrawn 0.74.0 0.74.0\n", "bad withdrawn"},
		{"bad version", "issued 1\nform 1 latest live\n", "bad form"},
		{"bad form number", "issued 1\nform 01 0.74.0 live\n", "bad form"},
		{"defunct without date", "issued 1\nform 1 0.74.0 defunct\n", "bad line"},
		{"bad date", "issued 1\nform 1 0.74.0 defunct 31.12.2026\n", "bad date"},
		{"a kind this jk does not know is skipped, and kept", "issued 1\nform 1 0.74.1 live\nwithdrawn 0.74.0 0.74.1\nchannel beta 0.75.0\n", ""},
		{"a known kind malformed", "issued 1\nwithdrawn 0.74.0\n", "bad line"},
		{"not a kind", "issued 1\n0.75.0 next\n", "bad line"},
		{"trailing blank", "issued 1\n\n", "bad line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ix, err := ParseIndex([]byte(tc.in))
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("want an error with %q, got %v", tc.err, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := string(ix.Bytes()); got != tc.in {
				t.Errorf("Bytes() = %q, want the input back", got)
			}
		})
	}
}

func TestIndexSuccessor(t *testing.T) {
	ix, err := ParseIndex([]byte("issued 1\nform 1 0.74.3 live\nwithdrawn 0.74.0 0.74.1\nwithdrawn 0.74.1 0.74.2\nwithdrawn 0.75.0 0.74.3\n"))
	if err != nil {
		t.Fatal(err)
	}
	cyc, _ := ParseIndex([]byte("issued 1\nwithdrawn 0.1.0 0.2.0\nwithdrawn 0.2.0 0.1.0\n"))
	for _, tc := range []struct {
		ix        *Index
		v, want   string
		withdrawn bool
	}{
		{ix, "0.74.2", "0.74.2", false},
		{ix, "0.74.1", "0.74.2", true},
		{ix, "0.74.0", "0.74.2", true}, // followed through a withdrawn successor
		{ix, "0.75.0", "0.74.3", true}, // a withdrawal may move down
		{nil, "0.74.0", "", false},
		{cyc, "0.1.0", "", true},
	} {
		got, w := tc.ix.Successor(tc.v)
		if got != tc.want && !(tc.ix == nil && got == "") || w != tc.withdrawn {
			t.Errorf("Successor(%s) = %q, %v; want %q, %v", tc.v, got, w, tc.want, tc.withdrawn)
		}
	}
	if ix.Defunct(1) || ix.Defunct(0) {
		t.Error("Defunct: form 1 is live, form 0 unknown")
	}
	if f, ok := ix.FormOf(1); !ok || f.Newest != "0.74.3" {
		t.Errorf("FormOf(1) = %+v, %v", f, ok)
	}
}

// FetchIndex takes a signed index issued at or after the kept copy and keeps it; a replayed
// (older) one, one under another key or a malformed one leaves the kept copy in force with an
// error; a site that serves none (404) is no error.
func TestFetchIndex(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	serve := func(body []byte, k ed25519.PrivateKey) *httptest.Server {
		mux := http.NewServeMux()
		if body != nil {
			mux.HandleFunc("/latest/INDEX", func(w http.ResponseWriter, _ *http.Request) { w.Write(body) })
			mux.HandleFunc("/latest/INDEX.sig", func(w http.ResponseWriter, _ *http.Request) { w.Write(Sign(k, body)) })
		}
		return httptest.NewServer(mux)
	}
	idx := func(issued int, extra string) []byte {
		return []byte("issued " + strconv.Itoa(issued) + "\nform 1 0.74." + strconv.Itoa(issued) + " live\n" + extra)
	}
	home := t.TempDir()
	if err := TrustKey(home, pub); err != nil { // the kept copy is verified against the home's keys
		t.Fatal(err)
	}
	fetch := func(srv *httptest.Server) (*Index, error) {
		defer srv.Close()
		return FetchIndex(context.Background(), Config{Home: own(t, home), Base: srv.URL, Keys: Keys{pub}})
	}
	if ix, err := fetch(serve(nil, priv)); err != nil || ix != nil {
		t.Fatalf("no index served, none kept: %v, %v", ix, err)
	}
	ix, err := fetch(serve(idx(5, ""), priv))
	if err != nil || ix.Issued.Unix() != 5 {
		t.Fatalf("first index: %+v, %v", ix, err)
	}
	if k := KeptIndex(home); k == nil || k.Issued.Unix() != 5 {
		t.Fatalf("the index was not kept: %+v", k)
	}
	for _, tc := range []struct {
		name string
		srv  *httptest.Server
		err  string
	}{
		{"replayed", serve(idx(4, ""), priv), "stale or replayed"},
		{"another key", serve(idx(9, ""), other), "trusted"},
		{"malformed", serve([]byte("issued 9\nform x\n"), priv), "bad"},
	} {
		ix, err := fetch(tc.srv)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: want an error with %q, got %v", tc.name, tc.err, err)
		}
		if ix == nil || ix.Issued.Unix() != 5 {
			t.Errorf("%s: the kept copy should stand, got %+v", tc.name, ix)
		}
	}
	if ix, err := fetch(serve(nil, priv)); err != nil || ix == nil || ix.Issued.Unix() != 5 {
		t.Errorf("no index served: the kept copy stands, got %+v, %v", ix, err)
	}
	if ix, err := fetch(serve(idx(5, "withdrawn 0.74.4 0.74.5\n"), priv)); err != nil || len(ix.Withdrawn) != 1 {
		t.Errorf("an index issued the same second is taken: %+v, %v", ix, err)
	}
	if ix, err := fetch(serve(idx(7, "withdrawn 0.74.6 0.74.7\n"), priv)); err != nil || ix.Issued.Unix() != 7 || KeptIndex(home).Issued.Unix() != 7 {
		t.Errorf("a newer index is taken and kept: %+v, %v", ix, err)
	}
	// A kept copy that does not parse is no copy.
	if err := os.WriteFile(filepath.Join(home, "versions", "INDEX"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if KeptIndex(home) != nil {
		t.Error("a kept copy that does not parse was read")
	}
}

func TestSplitKept(t *testing.T) {
	for _, c := range []struct {
		name    string
		k       string
		b, sig  string
		wantErr bool
	}{
		{"index and signature", "sig 3\nabcissued 1\n", "issued 1\n", "abc", false},
		{"empty signature", "sig 0\nissued 1\n", "issued 1\n", "", false},
		{"signature longer than the file", "sig 9\nabc", "", "", true},
		{"no header", "issued 1\n", "", "", true},
		{"negative length", "sig -1\nabc", "", "", true},
		{"no newline", "sig 3", "", "", true},
	} {
		b, sig, ok := splitKept([]byte(c.k))
		if ok == c.wantErr || (ok && (string(b) != c.b || string(sig) != c.sig)) {
			t.Errorf("%s: got %q %q %v", c.name, b, sig, ok)
		}
		if ok {
			if again := keptBytes(b, sig); string(again) != c.k {
				t.Errorf("%s: keptBytes gives %q", c.name, again)
			}
		}
	}
}

// Two checks at once: the one that read the site first (an older index) keeps its copy last. It
// reads the kept copy again before writing and leaves the newer one in place.
func TestKeepNeverOverANewerIndex(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	home := t.TempDir()
	if err := TrustKey(home, pub); err != nil {
		t.Fatal(err)
	}
	keepOf := func(issued int) func() {
		t.Helper()
		body := []byte("issued " + strconv.Itoa(issued) + "\nform 1 0.74.0 live\n")
		mux := http.NewServeMux()
		mux.HandleFunc("/latest/INDEX", func(w http.ResponseWriter, _ *http.Request) { w.Write(body) })
		mux.HandleFunc("/latest/INDEX.sig", func(w http.ResponseWriter, _ *http.Request) { w.Write(Sign(priv, body)) })
		srv := httptest.NewServer(mux)
		defer srv.Close()
		_, keep, err := fetchIndex(context.Background(), Config{Home: own(t, home), Base: srv.URL, Keys: Keys{pub}})
		if err != nil {
			t.Fatal(err)
		}
		return keep
	}
	older, newer := keepOf(5), keepOf(7) // both read before either keeps
	newer()
	older()
	if k := KeptIndex(home); k == nil || k.Issued.Unix() != 7 {
		t.Fatalf("an index issued earlier replaced the kept one: %+v", k)
	}
}
