//go:build slow && unix

package e2e

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

// The off switch over a long daemon life with jobs: two minutes of builds under each form, and the
// site is asked nothing.
func TestOffSwitchOverALongDaemonLife(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.URL.Path)
		mu.Unlock()
		http.FileServer(http.Dir(h.site)).ServeHTTP(w, r)
	}))
	defer srv.Close()
	h.setSite(t, srv.URL)
	h.rel.latest(t, h.site, "2.0.1", 0)
	for _, off := range [][]string{{"CI=true"}, {"JK_AUTO_UPDATE=0"}} {
		mu.Lock()
		reqs = nil
		mu.Unlock()
		end := time.Now().Add(2 * time.Minute)
		n := 0
		for time.Now().Before(end) {
			if r := h.run(t, dir, off, "build", "--no-ansi"); r.code != 0 {
				t.Fatalf("%v: %s", off, r)
			}
			n++
			time.Sleep(5 * time.Second)
		}
		_ = h.run(t, dir, nil, "daemon", "stop")
		mu.Lock()
		t.Logf("%v: %d builds over 2 min; requests %v; current %+v", off, n, reqs, release.State(h.e.home))
		if len(reqs) > 0 {
			t.Errorf("%v: requests %v", off, reqs)
		}
		mu.Unlock()
	}
}
