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

	"jumpkick.build/jk/protocol"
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
			e := e.sub(t)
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

// lookup is the value a child of e has for the variable name.
func (e *env) lookup(name string) string {
	for _, kv := range slices.Backward(e.vars) {
		if k, v, _ := strings.Cut(kv, "="); k == name {
			return v
		}
	}
	return ""
}

// removeFromStores deletes every copy of the file jar from e's stores: each by name, and the content
// store's blob of each by its digest. It returns how many there were by name.
func removeFromStores(e *env, jar string) int {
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
	return removed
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
	removed := removeFromStores(e, jar)
	if removed == 0 {
		t.Skipf("no store here holds %s", jar)
	}
	r := e.jk(dir, "build")
	if r.code == 0 {
		t.Fatalf("jk build offline without %s succeeded: %s", jar, r)
	}
	// The plan's compiler closure, or the step that takes the jar, names it and the remedy.
	out := r.stdout + r.stderr
	if !strings.Contains(out, "org.apache.groovy:groovy") || !strings.Contains(out, "jk is offline and ") ||
		!strings.Contains(out, protocol.OnlineOnce+" to fetch it") {
		t.Errorf("the failure does not name the jar and how to fetch it:\n%s", r)
	}
	if got := asked(); len(got) > 0 {
		t.Errorf("offline, %d requests reached the network:\n  %s", len(got), strings.Join(got, "\n  "))
	}
}

// TestJavaOfflineLockPinsNoShortCompiler: offline with one jar of the Kotlin compiler's closure gone
// from this machine, its POM here, jk lock fails naming the jar and leaves the lock as it was; it
// never pins the closure without it. With the compiler itself out of reach jk lock writes the lock
// without that pin, and warns, naming the compiler.
func TestJavaOfflineLockPinsNoShortCompiler(t *testing.T) {
	e := langEnv(t)
	offlineProxy(t, e)
	dir := fixture(t, "langmixed")
	lock := filepath.Join(dir, "jk-lock.toml")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock offline: %s", r)
	}
	complete := read(t, lock)
	_, v, _ := strings.Cut(complete, `"org.jetbrains.kotlin:kotlin-script-runtime:`)
	v, _, ok := strings.Cut(v, `"`)
	if !ok {
		t.Fatalf("the compiler's closure lists no kotlin-script-runtime:\n%s", complete)
	}
	e.stopDaemon()

	f := langEnv(t)
	offlineProxy(t, f)
	if removeFromStores(f, "kotlin-script-runtime-"+v+".jar") == 0 {
		t.Skip("no store here holds kotlin-script-runtime")
	}
	dropLockRow(t, lock, "[[pack.java.tool]]", "closure = [")
	dropLockRow(t, lock, "[[pack.java.tool]]", `"org.jetbrains.kotlin:kotlin-script-runtime"`)
	without := read(t, lock)
	r := f.jk(dir, "lock")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "org.jetbrains.kotlin:kotlin-script-runtime:"+v) {
		t.Errorf("jk lock offline without a jar of the compiler: want a failure naming it, got %s", r)
	}
	if got := read(t, lock); got != without {
		t.Errorf("the failed jk lock wrote the lock:\n%s", got)
	}
	f.stopDaemon()

	// The POM in the Maven local repository alone, as Maven leaves one of a version it mediated away:
	// that directory's having no jar says nothing of the repository that serves it.
	script := "org/jetbrains/kotlin/kotlin-script-runtime"
	rel := filepath.Join(filepath.FromSlash(script), v, "kotlin-script-runtime-"+v+".pom")
	pom := ""
	for _, from := range []string{filepath.Join(e.lookup("JK_STORE_DIR"), "repos", "central"), e.lookup("JK_M2_LOCAL")} {
		if b, err := os.ReadFile(filepath.Join(from, rel)); err == nil {
			pom = string(b)
		}
	}
	if pom == "" {
		t.Fatalf("no store holds %s", rel)
	}
	h := langEnv(t, script)
	offlineProxy(t, h)
	writeAll(t, filepath.Join(h.lookup("JK_M2_LOCAL"), rel), pom)
	r = h.jk(dir, "lock")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "org.jetbrains.kotlin:kotlin-script-runtime:"+v) {
		t.Errorf("jk lock offline over a Maven repository with the POM alone: want a failure naming the jar, got %s", r)
	}
	if got := read(t, lock); got != without {
		t.Errorf("the failed jk lock wrote the lock:\n%s", got)
	}
	h.stopDaemon()

	g := langEnv(t, "org/jetbrains/kotlin/kotlin-compiler-embeddable")
	offlineProxy(t, g)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	r = g.jk(dir, "lock")
	if out := r.stdout + r.stderr; r.code != 0 || !strings.Contains(out, "the Kotlin compiler "+v+" is left unpinned") {
		t.Errorf("jk lock offline without the compiler: want a warning naming it, got %s", r)
	}
	if strings.Contains(read(t, lock), "closure = [") {
		t.Errorf("a closure was pinned:\n%s", read(t, lock))
	}
}
