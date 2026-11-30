package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// The library registry (short names to coordinates, jk-libraries' libraries.toml) from a home
// that has none: a manifest naming a library only the registry knows is refused offline with what
// is missing and how to get it, the first online build fetches the registry once through jkd and
// builds, and later builds and a typo ask nothing more while the copy is fresh. A loopback server
// stands in for the registry (JK_LIBRARIES_DIST_MIRROR); everything else is seeded and offline.
func TestJavaLibraryRegistryFromAnEmptyHome(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.URL.Path != "/libraries.toml" {
			http.NotFound(w, r)
			return
		}
		// A name the bundled catalog does not have, for a package the seed holds.
		_, _ = w.Write([]byte("[libraries]\nlang-utilities = \"org.apache.commons:commons-lang3\"\n"))
	}))
	t.Cleanup(srv.Close)
	requests := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}

	var store string
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s := javatest.Seed(t, dir, nil)
		store = s.Store
		// An empty home holds no registry: the seed's copy goes.
		if err := os.Remove(filepath.Join(s.Store, "libs.global.toml")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return s
	})
	e.vars = append(e.vars, "JK_LIBRARIES_DIST_MIRROR="+srv.URL+"/")
	registry := filepath.Join(store, "libs.global.toml")

	dir := fixture(t, "javaapp")
	toml := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(toml)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(b), `commons-lang3 = "3.21.0"`, `lang-utilities = "3.21.0"`, 1)
	write(t, toml, text)

	// Offline, no copy: refused, naming the registry's file and where it comes from; nothing asked.
	r := e.jk(dir, "--offline", "build", "-S")
	if r.code == 0 {
		t.Fatalf("an offline build with no registry passed:\n%s", r)
	}
	out := r.stdout + r.stderr
	for _, want := range []string{"unknown library `lang-utilities`", "library registry", registry, srv.URL + "/libraries.toml", "jk is offline"} {
		if !strings.Contains(out, want) {
			t.Errorf("the offline refusal does not say %q:\n%s", want, out)
		}
	}
	if got := requests(); len(got) != 0 {
		t.Errorf("an offline build asked the registry: %v", got)
	}

	// Online: fetched once, kept in the store, and the build passes.
	r = e.jk(dir, "build", "-S")
	if r.code != 0 {
		t.Fatalf("jk build with the registry reachable: %s\nregistry saw %v", r, requests())
	}
	if got := requests(); len(got) != 1 || got[0] != "GET /libraries.toml" {
		t.Errorf("the registry saw %v, want one GET /libraries.toml", got)
	}
	if b, err := os.ReadFile(registry); err != nil || !strings.Contains(string(b), "lang-utilities") {
		t.Errorf("the store holds no registry copy (%v): %q", err, b)
	}

	// A fresh copy: a build after a daemon restart and a typo send nothing more.
	e.stopDaemon()
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("the second build: %s", r)
	}
	write(t, toml, strings.Replace(text, "lang-utilities", "lang-utilitees", 1))
	r = e.jk(dir, "build", "-S")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "unknown library `lang-utilitees`") {
		t.Errorf("a typo of a short name: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, "is missing") {
		t.Errorf("a typo blamed a missing registry, which is here:\n%s", r)
	}
	if got := requests(); len(got) != 1 {
		t.Errorf("a fresh copy was fetched again: %v", got)
	}
}
