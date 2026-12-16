package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// offlineProxy takes e offline (JK_PACK_JAVA_OFFLINE, which javaEnvWith sets only when
// JK_E2E_NETWORK is not 1) and sends every request a child of e makes to a proxy that records it
// and answers nothing; the returned func lists what reached it.
func offlineProxy(t *testing.T, e *env) func() []string {
	t.Helper()
	if !slices.Contains(e.vars, "JK_PACK_JAVA_OFFLINE=1") {
		e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=1")
	}
	var mu sync.Mutex
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.Method+" "+r.Host+r.URL.Path)
		mu.Unlock()
		http.Error(w, "offline test: no network", http.StatusForbidden)
	}))
	t.Cleanup(proxy.Close)
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		e.vars = append(e.vars, k+"="+proxy.URL)
	}
	e.vars = append(e.vars, "NO_PROXY=", "no_proxy=")
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}
}

// TestJavaOfflineCompilersAskNothing: offline (JK_PACK_JAVA_OFFLINE), a Kotlin and a Groovy
// member build from what the stores hold, the compilers' jars included, and no step sends a
// request anywhere.
func TestJavaOfflineCompilersAskNothing(t *testing.T) {
	e := langEnv(t)
	asked := offlineProxy(t, e)
	for _, fx := range []string{"langmixed", "langgroovymix"} {
		t.Run(fx, func(t *testing.T) {
			dir := fixture(t, fx)
			r := e.jk(dir, "build")
			if r.code != 0 {
				t.Fatalf("jk build offline: %s", r)
			}
			if got := asked(); len(got) > 0 {
				t.Fatalf("offline, %d requests reached the network:\n  %s", len(got), strings.Join(got, "\n  "))
			}
		})
	}
}

// TestJavaOfflineMissingCompilerJar: offline, a locked jar a compile needs that is on no path of
// this machine fails the build with one plain line naming it and how to fetch it, and
// nothing is asked of a registry. (A member whose plan takes no such jar builds: the build-logic
// tests in exrows_test.go, whose script host's jars are not in the seeded stores.)
func TestJavaOfflineMissingCompilerJar(t *testing.T) {
	e := langEnv(t)
	asked := offlineProxy(t, e)
	// The lock, written while the jar is here: then the jar goes from every store.
	dir := fixture(t, "langgroovymix")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock offline: %s", r)
	}
	const jar = "groovy-6.0.0.jar"
	removed := 0
	for _, kv := range e.vars {
		k, dir, _ := strings.Cut(kv, "=")
		if k != "JK_STORE_DIR" && k != "JK_M2_LOCAL" {
			continue
		}
		// Every copy by name, and the content store's blob of each by its digest.
		var digests []string
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == jar {
				b, rerr := os.ReadFile(p)
				if rerr == nil {
					sum := sha256.Sum256(b)
					digests = append(digests, hex.EncodeToString(sum[:]))
				}
				if os.Remove(p) == nil {
					removed++
				}
			}
			return nil
		})
		for _, h := range digests {
			_ = os.Remove(filepath.Join(dir, "sha256", h[:2], h[2:4], h[4:]))
		}
	}
	if removed == 0 {
		t.Skipf("no store here holds %s", jar)
	}
	r := e.jk(dir, "build")
	if r.code == 0 {
		t.Fatalf("jk build offline without %s succeeded: %s", jar, r)
	}
	// The plan's compiler closure, or the step that takes the jar, names it and the remedy.
	out := r.stdout + r.stderr
	if !strings.Contains(out, "org.apache.groovy:groovy") || !strings.Contains(out, "is not on this machine") ||
		!strings.Contains(out, "build once with the network to fetch it") {
		t.Errorf("the failure does not name the jar and how to fetch it:\n%s", r)
	}
	if got := asked(); len(got) > 0 {
		t.Errorf("offline, %d requests reached the network:\n  %s", len(got), strings.Join(got, "\n  "))
	}
}
