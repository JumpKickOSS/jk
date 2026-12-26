package e2e

import (
	"crypto/sha1"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// failoverEnv is a Java environment online against two loopback repositories: central, standing
// in for Maven Central (mirror-of central, Google's Maven and jk's shelf in the home's
// configuration), and backup, declared by the project: both serve the seeded Maven repository,
// and backup alone com.fake:extra:1.0. Every request central gets for com.fake goes to refuse
// (nil: answered as any other).
func failoverEnv(t *testing.T, refuse http.HandlerFunc) (e *env, dir string, central, backup *earlyMirror) {
	t.Helper()
	e = javaEnv(t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	m2 := ""
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_M2_LOCAL="); ok {
			m2 = v
		}
	}
	if m2 == "" {
		t.Skip("no seeded Maven repository (packs/java/test-seed.sh)")
	}
	central, backup = newEarlyMirror(t), newEarlyMirror(t)
	for _, m := range []*earlyMirror{central, backup} {
		inner, m := m.srv.Config.Handler, m
		m.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if m == central && refuse != nil && strings.Contains(q.URL.Path, "/com/fake/") {
				refuse(w, q)
				return
			}
			if rel, ok := strings.CutPrefix(q.URL.Path, "/maven2/"); ok && !strings.Contains(rel, "..") {
				if serveSeeded(w, q, m2, rel) {
					return
				}
				if b := versionList(m2, rel); b != nil {
					_, _ = w.Write(b)
					return
				}
			}
			inner.ServeHTTP(w, q)
		})
	}
	backup.publish(t, "com.fake", "extra", "com/fake/Extra")
	backup.metadata("com.fake", "extra")
	e.vars = append(e.vars, "JK_PACK_JDK_FEED="+central.srv.URL+"/jdks.json")
	writeAll(t, filepath.Join(e.home, "config.toml"),
		"[repositories.fake-central]\nurl = \""+central.srv.URL+"/maven2/\"\nmirror-of = [\"central\", \"google\", \"jumpkick\"]\nallow-insecure = true\n")
	dir = fixture(t, "javaapp")
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(manifest, "[java.dependencies]\n") {
		t.Fatalf("the fixture's manifest changed:\n%s", manifest)
	}
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "[java.dependencies]\n",
		"[java.dependencies]\nextra = \"com.fake:extra:1.0\"\n", 1)+
		"\n[java.repositories.backup]\nurl = \""+backup.srv.URL+"/maven2/\"\n")
	return e, dir, central, backup
}

// versionList is the maven-metadata.xml a remote repository serves at rel for what the Maven
// repository m2 holds of its group:artifact (a local repository keeps none), or nil.
func versionList(m2, rel string) []byte {
	ga, ok := strings.CutSuffix(rel, "/maven-metadata.xml")
	if !ok {
		return nil
	}
	dirs, err := os.ReadDir(filepath.Join(m2, filepath.FromSlash(ga)))
	if err != nil {
		return nil
	}
	var vs strings.Builder
	for _, d := range dirs {
		if d.IsDir() {
			vs.WriteString("<version>" + d.Name() + "</version>")
		}
	}
	i := strings.LastIndex(ga, "/")
	if i < 0 || vs.Len() == 0 {
		return nil
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<metadata><groupId>` + strings.ReplaceAll(ga[:i], "/", ".") + `</groupId><artifactId>` + ga[i+1:] +
		`</artifactId><versioning><versions>` + vs.String() + `</versions></versioning></metadata>
`)
}

// serveSeeded answers for rel from the local Maven repository m2, as a remote one would: with the
// checksum of a file m2 holds, which a local repository may keep none of.
func serveSeeded(w http.ResponseWriter, q *http.Request, m2, rel string) bool {
	if p := filepath.Join(m2, filepath.FromSlash(rel)); fileExists(p) {
		http.ServeFile(w, q, p)
		return true
	}
	if of, sum := strings.CutSuffix(rel, ".sha1"); sum {
		if b, err := os.ReadFile(filepath.Join(m2, filepath.FromSlash(of))); err == nil {
			_, _ = fmt.Fprintf(w, "%x", sha1.Sum(b))
			return true
		}
	}
	return false
}

// TestJavaRateLimitFailsOver: a repository that answers HTTP 429 for a coordinate (Maven Central
// over its quota, no Retry-After) is a refusal of that repository, not an answer about the
// coordinate: the resolve goes on to the next repository that may serve it, and succeeds there.
func TestJavaRateLimitFailsOver(t *testing.T) {
	var refused atomic.Int64
	e, dir, _, backup := failoverEnv(t, func(w http.ResponseWriter, q *http.Request) {
		refused.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	r := e.jk(dir, "lock")
	if r.code != 0 {
		t.Fatalf("jk lock with the first repository answering 429: %s", r)
	}
	if refused.Load() == 0 {
		t.Fatalf("the first repository refused nothing: the run proves nothing about a 429\n%s", r)
	}
	// The refusal is a network note: a person sees it only when the run fails.
	if strings.Contains(r.stdout+r.stderr, "rate-limiting") {
		t.Errorf("a passing run shows the rate limit to a person:\n%s", r)
	}
	if md := read(t, e.out(dir, "jk-results.md")); !strings.Contains(md, "is rate-limiting this network (HTTP 429") {
		t.Errorf("jk-results.md lacks the rate limit:\n%s", md)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	if !strings.Contains(lock, "com.fake") || !strings.Contains(lock, "extra") {
		t.Fatalf("the lock does not hold com.fake:extra:\n%s", lock)
	}
	asked := false
	backup.mu.Lock()
	for _, p := range backup.asked {
		asked = asked || strings.HasSuffix(p, "extra-1.0.jar")
	}
	backup.mu.Unlock()
	if !asked {
		t.Errorf("the second repository was not asked for the jar")
	}
}

// TestJavaRateLimitEveryRepository: when every repository that may serve a coordinate refuses
// it, the failure names each repository asked and what each said.
func TestJavaRateLimitEveryRepository(t *testing.T) {
	e, dir, central, backup := failoverEnv(t, func(w http.ResponseWriter, q *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	})
	inner := backup.srv.Config.Handler
	backup.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.Contains(q.URL.Path, "/com/fake/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		inner.ServeHTTP(w, q)
	})
	r := e.jk(dir, "lock")
	if r.code == 0 {
		t.Fatalf("jk lock succeeded with every repository refusing com.fake:extra: %s", r)
	}
	// The error line itself, not the network note beside it, names both.
	var failure string
	for _, l := range strings.Split(r.stdout+r.stderr, "\n") {
		if strings.Contains(l, "error:") {
			failure = l
		}
	}
	for _, want := range []string{
		"no repository served com.fake:extra",
		"central: " + central.srv.URL, "HTTP 429",
		"backup: " + backup.srv.URL, "HTTP 503",
	} {
		if !strings.Contains(failure, want) {
			t.Errorf("the failure does not name %q:\n%s", want, r)
		}
	}
}

// TestJavaLockAndBuildLeaveNoTempInTheStore: a fresh home's jk lock, then a build, read version
// lists, POMs and jars over HTTP, and no file of a download under way (.put-*.tmp) stays in the
// store: each version list read left one for good.
func TestJavaLockAndBuildLeaveNoTempInTheStore(t *testing.T) {
	e, dir, central, backup := failoverEnv(t, nil)
	var lists atomic.Int64
	for _, m := range []*earlyMirror{central, backup} {
		inner := m.srv.Config.Handler
		m.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if strings.HasSuffix(q.URL.Path, "/maven-metadata.xml") {
				lists.Add(1)
			}
			inner.ServeHTTP(w, q)
		})
	}
	// A version range: the resolve reads what versions there are.
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "com.fake:extra:1.0", "com.fake:extra:[1.0,2.0)", 1))
	for _, args := range [][]string{{"lock"}, {"build", "-S"}} {
		if r := e.jk(dir, args...); r.code != 0 {
			t.Fatalf("jk %s: %s", strings.Join(args, " "), r)
		}
	}
	if lists.Load() == 0 {
		t.Fatal("no version list was read over HTTP: the test proves nothing")
	}
	store := ""
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_STORE_DIR="); ok {
			store = v
		}
	}
	if !dirExists(filepath.Join(store, "repos")) {
		t.Fatalf("the store %q holds no repository's files: the test proves nothing", store)
	}
	var left []string
	_ = filepath.WalkDir(store, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), ".put-") {
			left = append(left, p)
		}
		return nil
	})
	if len(left) > 0 {
		t.Errorf("%d version lists read, %d temporary files left:\n  %s", lists.Load(), len(left), strings.Join(left, "\n  "))
	}
}
