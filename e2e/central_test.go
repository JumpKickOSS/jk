package e2e

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// fakePortal is the Central Portal's publisher API on loopback: an upload of a multipart bundle
// answers a deployment id, the status walks to VALIDATED (or FAILED with errors), a release moves
// it to PUBLISHED. Only the made-up login's user token (Bearer base64(user:password)) is let in.
type fakePortal struct {
	srv      *httptest.Server
	mu       sync.Mutex
	calls    []string
	bundles  [][]byte
	state    map[string]string
	failWith string // when set, a new deployment fails validation with this error
	anon     int
}

func newFakePortal(t *testing.T) *fakePortal {
	p := &fakePortal{state: map[string]string{}}
	token := "Bearer " + base64.StdEncoding.EncodeToString([]byte(shipUser+":"+shipPass))
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.calls = append(p.calls, q.Method+" "+q.URL.Path)
		if q.Header.Get("Authorization") != token {
			p.anon++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if q.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch {
		case q.URL.Path == "/api/v1/publisher/upload":
			_, params, err := mime.ParseMediaType(q.Header.Get("Content-Type"))
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			part, err := multipart.NewReader(q.Body, params["boundary"]).NextPart()
			if err != nil || part.FormName() != "bundle" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			b, _ := io.ReadAll(part)
			p.bundles = append(p.bundles, b)
			id := fmt.Sprintf("dep-%d", len(p.bundles))
			p.state[id] = "VALIDATED"
			if p.failWith != "" {
				p.state[id] = "FAILED"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, id)
		case q.URL.Path == "/api/v1/publisher/status":
			id := q.URL.Query().Get("id")
			st, ok := p.state[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			body := `{"deploymentId":"` + id + `","deploymentState":"` + st + `"`
			if st == "FAILED" {
				body += `,"errors":{"common":["` + p.failWith + `"]}`
			}
			_, _ = io.WriteString(w, body+"}")
		case strings.HasPrefix(q.URL.Path, "/api/v1/publisher/deployment/"):
			id := strings.TrimPrefix(q.URL.Path, "/api/v1/publisher/deployment/")
			if p.state[id] != "VALIDATED" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			p.state[id] = "PUBLISHED"
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

// TestJavaCentralPortal is jk publish -R central through the real jk and jkd against a fake
// Portal: refused naming the realm before jkd holds a login; with one (jk repo login central), the
// signed bundle is uploaded through jkd's fetch/put as a multipart POST under the login as the
// Portal's user token, validated, released and published; [java.publish] hold = true stops at
// VALIDATED; a deployment the Portal fails is a failed publish listing the Portal's errors.
func TestJavaCentralPortal(t *testing.T) {
	portal := newFakePortal(t)
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	e.vars = append(e.vars, "JK_CENTRAL_PORTAL_URL="+portal.srv.URL+"/")
	keyFile, _ := testKey(t, t.TempDir())
	dir := fixture(t, "javaapp")
	toml, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(toml) + `
[java.publish]
url = "https://example.invalid/app"

[[java.publish.licenses]]
name = "Apache-2.0"

[publish]
key-file = "` + filepath.ToSlash(keyFile) + `"
`
	write(t, filepath.Join(dir, "jk.toml"), manifest)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	jk := filepath.Join(bin, exe("jk"))
	pass := []string{"JK_GPG_PASSPHRASE=" + shipKey}

	r := e.run(dir, pass, jk, "publish", "-S", "-R", "central")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "realm central") {
		t.Fatalf("jk publish -R central without a login: %s", r)
	}
	e.stdin = shipPass
	r = e.jk(dir, "repo", "login", "central", "--url", portal.srv.URL, "-s", shipUser)
	e.stdin = ""
	if r.code != 0 {
		t.Fatalf("jk repo login central: %s", r)
	}
	r = e.run(dir, pass, jk, "publish", "-S", "-R", "central")
	if r.code != 0 {
		t.Fatalf("jk publish -R central: %s\nportal calls %v", r, portal.calls)
	}
	if strings.Contains(r.stdout+r.stderr, shipPass) || strings.Contains(r.stdout+r.stderr, shipKey) {
		t.Errorf("a secret reached the output:\n%s", r)
	}
	portal.mu.Lock()
	calls, bundles, state := append([]string(nil), portal.calls...), len(portal.bundles), portal.state["dep-1"]
	var bundle []byte
	if bundles > 0 {
		bundle = portal.bundles[0]
	}
	portal.mu.Unlock()
	t.Logf("portal calls: %v", calls)
	if bundles != 1 || state != "PUBLISHED" {
		t.Fatalf("after jk publish: %d bundles, dep-1 %q; calls %v", bundles, state, calls)
	}
	want := []string{"POST /api/v1/publisher/upload", "POST /api/v1/publisher/status", "POST /api/v1/publisher/deployment/dep-1"}
	for _, w := range want {
		if !slices.Contains(calls, w) {
			t.Errorf("the Portal saw no %s: %v", w, calls)
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatalf("the uploaded bundle is not a zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, n := range []string{"com/example/app/0.1.0/app-0.1.0.jar", "com/example/app/0.1.0/app-0.1.0.jar.asc", "com/example/app/0.1.0/app-0.1.0.pom"} {
		if !names[n] {
			t.Errorf("the uploaded bundle has no %s", n)
		}
	}

	// hold = true: validated, not released.
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "[java.publish]\n", "[java.publish]\nhold = true\n", 1))
	r = e.run(dir, pass, jk, "publish", "-S", "-R", "central")
	if r.code != 0 {
		t.Fatalf("jk publish -R central with hold: %s", r)
	}
	portal.mu.Lock()
	held := portal.state["dep-2"]
	portal.mu.Unlock()
	if held != "VALIDATED" {
		t.Errorf("with hold = true dep-2 is %q, want VALIDATED", held)
	}

	// A deployment the Portal fails: the publish fails with the Portal's error.
	portal.mu.Lock()
	portal.failWith = "Missing signature for file: app-0.1.0.pom"
	portal.mu.Unlock()
	r = e.run(dir, pass, jk, "publish", "-S", "-R", "central")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Missing signature for file: app-0.1.0.pom") {
		t.Fatalf("jk publish to a Portal that fails the deployment: %s", r)
	}
}
