package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.2.3", "1.2.4", -1}, {"1.10.0", "1.9.9", 1}, {"2.0.0", "1.99.99", 1},
		{"1.0.0-rc.1", "1.0.0", -1}, {"1.0.0", "1.0.0-rc.1", 1}, {"1.0.0-rc.2", "1.0.0-rc.10", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1}, {"1.0.0-1", "1.0.0-alpha", -1}, {"1.0.0-rc", "1.0.0-rc.1", -1},
		{"1.0.0+build.5", "1.0.0", 0},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

// A signed LATEST can still be an old one (a stale mirror, a cache, a replay): resolving the
// latest refuses one that names a version older than the installed, or that was issued before
// the newest this home accepted. A version asked for by name is the user's to choose.
func TestResolveRefusesADowngrade(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keys, err := ParseKeys(base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}
	var latest string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/LATEST":
			fmt.Fprint(w, latest)
		case "/latest/LATEST.sig":
			w.Write(Sign(priv, []byte(latest)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	home := t.TempDir()
	resolve := func(installed, asked string) (string, error) {
		return Resolve(context.Background(), Config{Home: own(t, home), Base: srv.URL, Keys: keys, Installed: installed, Version: asked})
	}

	latest = "version 1.2.0\nissued 2000\n"
	if v, err := resolve("1.1.0", ""); err != nil || v != "1.2.0" {
		t.Fatalf("an upgrade: %q %v", v, err)
	}
	// An older version, issued later: still a downgrade.
	latest = "version 1.1.0\nissued 3000\n"
	if _, err := resolve("1.2.0", ""); err == nil || !strings.Contains(err.Error(), "refusing a downgrade") {
		t.Errorf("LATEST older than the installed: %v", err)
	}
	// A replay of a LATEST issued before the newest seen, even naming a newer version.
	latest = "version 1.3.0\nissued 1000\n"
	if _, err := resolve("1.2.0", ""); err == nil || !strings.Contains(err.Error(), "stale or replayed") {
		t.Errorf("a replayed LATEST: %v", err)
	}
	// By name, an older version is the user's choice.
	if v, err := resolve("1.2.0", "1.1.0"); err != nil || v != "1.1.0" {
		t.Errorf("an older version by name: %q %v", v, err)
	}
	// The same LATEST again, and a development build installed (no version to compare): fine.
	latest = "version 1.2.0\nissued 2000\n"
	if v, err := resolve("dev", ""); err != nil || v != "1.2.0" {
		t.Errorf("the LATEST seen, from a dev build: %q %v", v, err)
	}
}
