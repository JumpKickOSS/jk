package e2e

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// The made-up login of the test's private repository: no real credential, written only into the
// test's private home (its settings.xml, its environment).
const (
	credsUser = "ci-user"
	credsPass = "not-a-real-password-7c1f"
)

// credsRepo is a loopback Maven repository holding com.corp:secret-lib:1.0 that answers 401 to a
// request without the made-up login, and records whether each request carried it.
type credsRepo struct {
	srv   *httptest.Server
	mu    sync.Mutex
	asked []string
}

func newCredsRepo(t *testing.T) *credsRepo {
	t.Helper()
	jar := corpJar(t)
	pom := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>com.corp</groupId><artifactId>secret-lib</artifactId><version>1.0</version><packaging>jar</packaging></project>
`)
	files := map[string][]byte{}
	for name, body := range map[string][]byte{
		"/maven/com/corp/secret-lib/1.0/secret-lib-1.0.pom": pom,
		"/maven/com/corp/secret-lib/1.0/secret-lib-1.0.jar": jar,
	} {
		files[name] = body
		s1, s2 := sha1.Sum(body), sha256.Sum256(body)
		files[name+".sha1"] = []byte(hex.EncodeToString(s1[:]))
		files[name+".sha256"] = []byte(hex.EncodeToString(s2[:]))
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(credsUser+":"+credsPass))
	r := &credsRepo{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ok := req.Header.Get("Authorization") == want
		r.mu.Lock()
		r.asked = append(r.asked, fmt.Sprintf("%s login=%v", req.URL.Path, ok))
		r.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="corp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, found := files[req.URL.Path]
		if !found {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *credsRepo) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// corpJar compiles com.corp.Secret with the test's JDK into a jar.
func corpJar(t *testing.T) []byte {
	t.Helper()
	src := filepath.Join(t.TempDir(), "Secret.java")
	write(t, src, "package com.corp;\n\npublic final class Secret {\n    public static String word() { return \"corp\"; }\n}\n")
	classes := t.TempDir()
	if out, err := exec.Command(filepath.Join(jdkHome(), "bin", exe("javac")), "-d", classes, src).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	class, err := os.ReadFile(filepath.Join(classes, "com/corp/Secret.class"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	w, _ := z.Create("com/corp/Secret.class")
	_, _ = w.Write(class)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestJavaLoginsAsJkReadsThem: a dependency only a private repository holds, whose login jkd's own
// store does not have, is fetched with the login jk would have found (the pack's creds/lookup over
// jk's RepoCredentialResolver), through the real jk and jkd, in a private home with a made-up
// login: Maven's settings.xml <server> (bound to the repository by an active profile's
// <repository>), and JK_REPO_CORP_USERNAME/PASSWORD from the caller's shell (bound by
// JK_REPO_CORP_HOST). Unbound, the same <server> is not sent (jk's rule: the project names the
// URL), and without any login the build fails naming the realm. The secret is in no output and
// no jkd log line.
func TestJavaLoginsAsJkReadsThem(t *testing.T) {
	javaPacks(t)          // skips before corpJar's javac where there is no assembled pack or no JDK
	parallel(t, jvmSlots) // the rows make the envs, one after another in this slot
	repo := newCredsRepo(t)
	password := credsPass
	settings := func(server, bind bool) string {
		var b strings.Builder
		b.WriteString("<settings>\n")
		if server {
			b.WriteString("<servers><server><id>corp</id><username>" + credsUser + "</username><password>" + password + "</password></server></servers>\n")
		}
		if bind {
			b.WriteString("<profiles><profile><id>corp</id><repositories><repository><id>corp</id><url>" + repo.srv.URL + "/maven/</url></repository></repositories></profile></profiles>\n")
			b.WriteString("<activeProfiles><activeProfile>corp</activeProfile></activeProfiles>\n")
		}
		b.WriteString("</settings>\n")
		return b.String()
	}
	password = "stale-pw"
	stale := settings(true, true)
	password = credsPass
	cases := []struct {
		name     string
		before   string // settings.xml of a build before this one, by the same jkd, which is refused
		settings string
		env      []string
		ok       bool
	}{
		{"no login anywhere", "", "", nil, false},
		{"settings.xml server, bound by a profile", "", settings(true, true), nil, true},
		{"settings.xml server, unbound", "", settings(true, false), nil, false},
		{"settings.xml server, put right after a refusal", stale, settings(true, true), nil, true},
		{"settings.xml server, added after a refusal", settings(false, true), settings(true, true), nil, true},
		{"JK_REPO_CORP_* from the shell", "", "", []string{"JK_REPO_CORP_USERNAME=" + credsUser, "JK_REPO_CORP_PASSWORD=" + credsPass,
			"JK_REPO_CORP_HOST=" + repo.srv.URL}, true},
	}
	for _, c := range cases {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
			// Online, for the loopback repository; everything else the fixture needs is seeded.
			e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
			e.vars = append(e.vars, c.env...)
			if c.before+c.settings != "" {
				if err := os.MkdirAll(filepath.Join(e.user, ".m2"), 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(e.user, ".m2", "settings.xml"), cmp.Or(c.before, c.settings))
			}
			dir := fixture(t, "javaapp")
			toml, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
			text := strings.Replace(string(toml), "commons-lang3 = \"3.21.0\"\n",
				"commons-lang3 = \"3.21.0\"\nsecret-lib = { group = \"com.corp\", name = \"secret-lib\", version = \"1.0\" }\n", 1)
			text += "\n[java.repositories.corp]\nurl = \"" + repo.srv.URL + "/maven/\"\ngroups = [\"com.corp\"]\n"
			write(t, filepath.Join(dir, "jk.toml"), text)
			_ = os.RemoveAll(filepath.Join(dir, "src", "test")) // the greeting changes below
			g := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
			b, _ := os.ReadFile(g)
			write(t, g, strings.Replace(string(b), `"Hello, " + StringUtils.capitalize(name)`, `com.corp.Secret.word() + " says hello, " + StringUtils.capitalize(name)`, 1))
			if c.before != "" {
				if r := e.jk(dir, "-O", "jsonl", "build"); r.code == 0 {
					t.Fatal("jk build passed with the login of before")
				}
				write(t, filepath.Join(e.user, ".m2", "settings.xml"), c.settings)
			}
			before := len(repo.requests())
			r := e.jk(dir, "-O", "jsonl", "build")
			asked := repo.requests()[before:]
			logged, _ := os.ReadFile(transport.Paths(e.home).Log)
			for what, text := range map[string]string{"output": r.stdout + r.stderr, "jkd log": string(logged)} {
				if strings.Contains(text, credsPass) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(credsUser+":"+credsPass))) {
					t.Errorf("the secret is in the %s", what)
				}
			}
			sentLogin := slices.ContainsFunc(asked, func(s string) bool { return strings.HasSuffix(s, "login=true") })
			if c.ok {
				if r.code != 0 {
					t.Fatalf("jk build: exit %d, repository saw %v\n%s\n%s", r.code, asked, r.stdout, r.stderr)
				}
				if !slices.Contains(asked, "/maven/com/corp/secret-lib/1.0/secret-lib-1.0.jar login=true") {
					t.Errorf("the jar was not fetched with the login: %v", asked)
				}
				return
			}
			if r.code == 0 {
				t.Fatalf("jk build passed without a usable login: %v", asked)
			}
			if sentLogin {
				t.Errorf("a login went to the repository: %v", asked)
			}
			if !strings.Contains(r.stdout+r.stderr, "corp") {
				t.Errorf("the failure does not name the realm:\n%s", r)
			}
		})
	}
}

// A dependency jk-lock.toml pins that its repository no longer serves (removed, or the repository
// gone): jk lock in the home whose store holds it keeps the lock as it is; in a fresh home (another
// machine, a CI runner) it fails naming the package and leaves jk-lock.toml byte for byte, never
// dropping the row (JK-NRF9X).
func TestJavaLockKeepsAVanishedDependency(t *testing.T) {
	// javaEnv first: it skips where there is no assembled pack or no JDK, which corpJar's javac needs.
	a := javaEnv(t)
	jar := corpJar(t)
	pom := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>com.corp</groupId><artifactId>secret-lib</artifactId><version>1.0</version><packaging>jar</packaging></project>
`)
	files := map[string][]byte{}
	for name, body := range map[string][]byte{
		"/maven/com/corp/secret-lib/1.0/secret-lib-1.0.pom": pom,
		"/maven/com/corp/secret-lib/1.0/secret-lib-1.0.jar": jar,
	} {
		files[name] = body
		s1, s2 := sha1.Sum(body), sha256.Sum256(body)
		files[name+".sha1"] = []byte(hex.EncodeToString(s1[:]))
		files[name+".sha256"] = []byte(hex.EncodeToString(s2[:]))
	}
	var mu sync.Mutex
	gone := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		body, found := files[req.URL.Path]
		found = found && !gone
		mu.Unlock()
		if !found {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	online := func(e *env) *env {
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
		return e
	}
	dir := fixture(t, "javaapp")
	text := strings.Replace(read(t, filepath.Join(dir, "jk.toml")), "commons-lang3 = \"3.21.0\"\n",
		"commons-lang3 = \"3.21.0\"\nsecret-lib = { group = \"com.corp\", name = \"secret-lib\", version = \"1.0\" }\n", 1)
	text += "\n[java.repositories.corp]\nurl = \"" + srv.URL + "/maven/\"\ngroups = [\"com.corp\"]\n"
	write(t, filepath.Join(dir, "jk.toml"), text)
	lockFile := filepath.Join(dir, "jk-lock.toml")

	online(a)
	if r := a.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock with the repository serving secret-lib: %s", r)
	}
	lock := read(t, lockFile)
	if !strings.Contains(lock, "secret-lib") {
		t.Fatalf("jk-lock.toml pins no secret-lib:\n%s", lock)
	}
	mu.Lock()
	gone = true
	mu.Unlock()
	if r := a.jk(dir, "lock", "-F"); r.code != 0 {
		t.Errorf("jk lock -F in the home whose store holds secret-lib, the repository serving nothing: %s", r)
	}
	if got := read(t, lockFile); got != lock {
		t.Errorf("jk lock in the home whose store holds secret-lib changed jk-lock.toml:\n%s", got)
	}
	b := online(javaEnv(t))
	r := b.jk(dir, "lock")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "secret-lib") {
		t.Errorf("jk lock in a fresh home, secret-lib served nowhere: want a failure naming it: %s", r)
	}
	if got := read(t, lockFile); got != lock {
		t.Errorf("jk lock that failed over secret-lib served nowhere rewrote jk-lock.toml:\n%s", got)
	}
}

// TestJavaDownloadMirrorLogin: the login of a settings.xml <server> is sent to the <mirror> of its
// id that a tool's download goes through (here the JDK catalog's, the one download that needs no
// distribution), and is in no output, log or record; without the <server> nothing is sent.
func TestJavaDownloadMirrorLogin(t *testing.T) {
	javaPacks(t)
	parallel(t, jvmSlots)
	mirror := newCredsRepo(t)
	for _, login := range []bool{true, false} {
		e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
		e.vars = append(e.vars, "JK_PACK_JDK_FEED=https://feed.invalid/jdks.json")
		server := ""
		if login {
			server = "<servers><server><id>nexus</id><username>" + credsUser + "</username><password>" + credsPass + "</password></server></servers>"
		}
		writeAll(t, filepath.Join(e.user, ".m2", "settings.xml"), "<settings>"+server+"<mirrors><mirror><id>nexus</id><mirrorOf>jdk</mirrorOf><url>"+mirror.srv.URL+"/jdk/</url></mirror></mirrors></settings>\n")
		before := len(mirror.requests())
		r := e.jk(t.TempDir(), "toolchain", "install", "jdk", "99")
		asked := mirror.requests()[before:]
		if want := fmt.Sprintf("/jdk/feed.invalid/jdks.json login=%v", login); !slices.Contains(asked, want) {
			t.Errorf("login %v: the mirror saw %v, want %q\n%s", login, asked, want, r)
		}
		held := map[string]string{"the output": r.stdout + r.stderr}
		_ = filepath.WalkDir(e.home, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				b, _ := os.ReadFile(p)
				held[p] = string(b)
			}
			return nil
		})
		for where, text := range held {
			if strings.Contains(text, credsPass) || strings.Contains(text, base64.StdEncoding.EncodeToString([]byte(credsUser+":"+credsPass))) {
				t.Errorf("the login is in %s", where)
			}
		}
	}
}

// objectStore is a loopback S3 endpoint over repo's files under /corp-bucket/: it answers 403 to a
// request whose signature is not the made-up key's over exactly what arrived, and keeps each
// request's Authorization.
type objectStore struct {
	srv  *httptest.Server
	mu   sync.Mutex
	auth []string
}

const (
	storeKey    = "AKIAMADEUPEXAMPLE"
	storeSecret = "not-a-real-secret-key-51d0"
	storeRegion = "eu-west-1"
	storeToken  = "not-a-real-session-token-9e44"
)

func newObjectStore(t *testing.T, repo *credsRepo) *objectStore {
	t.Helper()
	s := &objectStore{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got := req.Header.Get("Authorization")
		s.mu.Lock()
		s.auth = append(s.auth, got)
		s.mu.Unlock()
		path, ours := strings.CutPrefix(req.URL.Path, "/corp-bucket")
		if !ours || got != signatureOver(req, "AWS4", storeKey) {
			http.Error(w, "<Error/>", http.StatusForbidden)
			return
		}
		inner := req.Clone(req.Context())
		inner.URL.Path = path
		inner.SetBasicAuth(credsUser, credsPass)
		repo.srv.Config.Handler.ServeHTTP(w, inner)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// signatureOver is the Authorization key signs req with, over exactly what arrived, in dialect AWS4
// (S3) or GOOG4 (Google Cloud Storage); storeSecret is every key's.
func signatureOver(req *http.Request, dialect, key string) string {
	mac := func(key []byte, text string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(text))
		return h.Sum(nil)
	}
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	own, parts := "X-Amz-", []string{storeRegion, "s3", "aws4_request"}
	if dialect == "GOOG4" {
		own, parts = "X-Goog-", []string{"auto", "storage", "goog4_request"}
	}
	_, names, _ := strings.Cut(req.Header.Get("Authorization"), "SignedHeaders=")
	names, _, _ = strings.Cut(names, ",")
	var headers strings.Builder
	for n := range strings.SplitSeq(names, ";") {
		v := req.Header.Get(n)
		if n == "host" {
			v = req.Host
		}
		headers.WriteString(n + ":" + v + "\n")
	}
	at := req.Header.Get(own + "Date")
	day, _, _ := strings.Cut(at, "T")
	scope := strings.Join(append([]string{day}, parts...), "/")
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, headers.String(), names, req.Header.Get(own + "Content-Sha256")}, "\n")
	sum := []byte(dialect + storeSecret)
	for _, part := range append([]string{day}, parts...) {
		sum = mac(sum, part)
	}
	return fmt.Sprintf("%s-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%x", dialect, key, scope, names,
		mac(sum, dialect+"-HMAC-SHA256\n"+at+"\n"+scope+"\n"+digest(canonical)))
}

// signed are the Authorization headers the endpoint was sent since the last call.
func (s *objectStore) signed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.auth
	s.auth = nil
	return out
}

// nowhere fails t when the secret key or the session token is in r's output or a file of e's home or
// of dir.
func nowhere(t *testing.T, what string, e *env, dir string, r result) {
	t.Helper()
	for name, secret := range map[string]string{"secret key": storeSecret, "session token": storeToken} {
		if strings.Contains(r.stdout+r.stderr, secret) {
			t.Errorf("%s: the %s is in the output", what, name)
		}
		for _, root := range []string{e.home, dir} {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secret)) {
						t.Errorf("%s: the %s is in %s", what, name, p)
					}
				}
				return nil
			})
		}
	}
}

// TestJavaObjectStoreRepository: an s3:// repository's region, endpoint and keys, out of the user's
// configuration and the caller's shell, sign what jkd sends it: a locking build, and one on a
// machine that has nothing of the package but the committed lock. A project that names another
// endpoint beside the user's variables gets no signature with them, and the secret key is in no
// output, file of the home or of the project.
func TestJavaObjectStoreRepository(t *testing.T) {
	javaPacks(t)
	parallel(t, jvmSlots)
	store := newObjectStore(t, newCredsRepo(t))
	elsewhere := newObjectStore(t, newCredsRepo(t))
	home := func(config string, vars ...string) *env {
		e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
		e.vars = append(e.vars, vars...)
		if config != "" {
			writeAll(t, filepath.Join(e.home, "config.toml"), config)
		}
		return e
	}
	project := func(more string) string {
		dir := t.TempDir()
		writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nsecret-lib = { group = \"com.corp\", name = \"secret-lib\", version = \"1.0\" }\n\n[java.repositories.corp]\nurl = \"s3://corp-bucket/maven/\"\ngroups = [\"com.corp\"]\n"+more)
		writeAll(t, filepath.Join(dir, "src/main/java/app/App.java"), "package app;\n\npublic class App {\n    String word() {\n        return com.corp.Secret.word();\n    }\n}\n")
		return dir
	}
	users := "[repositories.corp]\nurl = \"s3://corp-bucket/maven/\"\nregion = \"" + storeRegion + "\"\nendpoint = \"" + store.srv.URL + "\"\naccess-key = \"${CORP_KEY}\"\nsecret-key = \"${CORP_SECRET}\"\n"
	keys := []string{"CORP_KEY=" + storeKey, "CORP_SECRET=" + storeSecret}
	dir := project("")
	for _, when := range []string{"locking", "from the lock on another machine"} {
		e := home(users, keys...)
		r := e.jk(dir, "-O", "jsonl", "build")
		if sent := store.signed(); r.code != 0 || len(sent) == 0 {
			t.Errorf("%s: the endpoint was sent %d requests\n%s", when, len(sent), r)
		}
		nowhere(t, when, e, dir, r)
		if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
			t.Fatal(err)
		}
	}

	dir = project("region = \"" + storeRegion + "\"\nendpoint = \"" + elsewhere.srv.URL + "\"\naccess-key = \"${JK_REPO_CORP_ACCESS_KEY}\"\nsecret-key = \"${JK_REPO_CORP_SECRET_KEY}\"\n")
	e := home("", "JK_REPO_CORP_HOST=corp-bucket", "JK_REPO_CORP_ACCESS_KEY="+storeKey, "JK_REPO_CORP_SECRET_KEY="+storeSecret)
	r := e.jk(dir, "-O", "jsonl", "build")
	sent := elsewhere.signed()
	if r.code == 0 || len(sent) == 0 || slices.ContainsFunc(sent, func(a string) bool { return a != "" }) {
		t.Errorf("a project's own endpoint: exit %d, it was sent %q", r.code, sent)
	}
	nowhere(t, "a project's own endpoint", e, dir, r)
}

// bucket is a loopback object store that takes writes: S3's, or Google Cloud Storage's (dialect
// GOOG4). It refuses a request that is not signed over exactly what arrived, body included, by a key
// it knows, and a write that names no condition; it keeps the conditions unless told to ignore them.
type bucket struct {
	srv     *httptest.Server
	dialect string
	mu      sync.Mutex
	objects map[string]object
	puts    []put // the writes it took, in order
	asked   []put // every request that was signed, in the order it came
	ignores bool
	hold    string        // the suffix of a key whose next write waits for release
	held    bool          // that write is here
	release chan struct{} // closed: it goes on
}

type object struct {
	body       string
	generation int
}

// put is one request: the key id that signed it, its method and the object's key.
type put struct{ by, method, key string }

func newBucket(t *testing.T, dialect string) *bucket {
	t.Helper()
	b := &bucket{dialect: dialect, objects: map[string]object{}, release: make(chan struct{})}
	b.srv = httptest.NewServer(b)
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bucket) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	google := b.dialect == "GOOG4"
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		// As S3 does, with the request it was over.
		fmt.Fprintf(w, "<Error><Code>%s</Code><CanonicalRequest>x-amz-security-token:%s</CanonicalRequest></Error>", code, storeToken)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return
	}
	_, by, _ := strings.Cut(req.Header.Get("Authorization"), "Credential=")
	by, _, _ = strings.Cut(by, "/")
	key, ours := strings.CutPrefix(req.URL.Path, "/corp-bucket/")
	own := "X-Amz-"
	if google {
		own = "X-Goog-"
	}
	_, names, _ := strings.Cut(req.Header.Get("Authorization"), "SignedHeaders=")
	names, _, _ = strings.Cut(names, ",")
	covered := true
	for h := range req.Header {
		if strings.HasPrefix(h, "X-") || strings.HasPrefix(h, "If-") {
			covered = covered && slices.Contains(strings.Split(names, ";"), strings.ToLower(h))
		}
	}
	at, _ := time.Parse("20060102T150405Z", req.Header.Get(own+"Date"))
	switch {
	case !strings.HasPrefix(by, storeKey) || !covered || time.Since(at).Abs() > 15*time.Minute ||
		req.Header.Get("Authorization") != signatureOver(req, b.dialect, by) ||
		req.Header.Get(own+"Content-Sha256") != fmt.Sprintf("%x", sha256.Sum256(body)):
		refuse(http.StatusForbidden, "SignatureDoesNotMatch")
		return
	case !google && req.Header.Get("X-Amz-Security-Token") != storeToken:
		refuse(http.StatusForbidden, "InvalidToken")
		return
	case !ours:
		refuse(http.StatusNotFound, "NoSuchBucket")
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.asked = append(b.asked, put{by, req.Method, key})
	if req.Method == http.MethodPut && b.hold != "" && strings.HasSuffix(key, b.hold) {
		b.hold, b.held = "", true
		b.mu.Unlock()
		<-b.release
		b.mu.Lock()
	}
	there, exists := b.objects[key]
	etag := func(o object) string { return fmt.Sprintf(`"%x"`, sha256.Sum256([]byte(o.body))) }
	if req.Method == http.MethodGet {
		if !exists {
			refuse(http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("ETag", etag(there))
		if google {
			w.Header().Set("X-Goog-Generation", strconv.Itoa(there.generation))
		}
		_, _ = io.WriteString(w, there.body)
		return
	}
	none, match, generation := req.Header.Get("If-None-Match"), req.Header.Get("If-Match"), req.Header.Get("X-Goog-If-Generation-Match")
	holds := none == "*" && !exists || match != "" && exists && match == etag(there)
	if google {
		holds = generation == strconv.Itoa(there.generation)
	}
	switch {
	case none+match+generation == "":
		refuse(http.StatusBadRequest, "NoCondition")
	case !holds && !b.ignores:
		refuse(http.StatusPreconditionFailed, "PreconditionFailed")
	default:
		b.objects[key] = object{string(body), there.generation + 1}
		b.puts = append(b.puts, put{by, req.Method, key})
	}
}

// with runs f while no request is served.
func (b *bucket) with(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f()
}

// now is what the bucket holds.
func (b *bucket) now() map[string]object {
	b.mu.Lock()
	defer b.mu.Unlock()
	return maps.Clone(b.objects)
}

// whole checks that com.example:app:0.1.0 is under prefix, that its POM came after its other files
// and maven-metadata.xml after that, and that no file of the version was written twice.
func (b *bucket) whole(t *testing.T, prefix string) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	version := prefix + "com/example/app/0.1.0/"
	pom, list := version+"app-0.1.0.pom", prefix+"com/example/app/maven-metadata.xml"
	for _, f := range []string{version + "app-0.1.0.jar", version + "app-0.1.0-sources.jar", version + "app-0.1.0-javadoc.jar", pom, list} {
		o, ok := b.objects[f]
		if !ok {
			t.Errorf("%s is not in the bucket", f)
			continue
		}
		if sum := b.objects[f+".sha256"].body; sum != fmt.Sprintf("%x", sha256.Sum256([]byte(o.body))) {
			t.Errorf("%s.sha256 holds %q, not its digest", f, sum)
		}
	}
	if !strings.Contains(b.objects[list].body, "<version>0.1.0</version>") {
		t.Errorf("maven-metadata.xml lists no 0.1.0:\n%s", b.objects[list].body)
	}
	phase, seen := 0, map[string]bool{} // 0: the version's files; 1: its POM is there; 2: the list
	for _, p := range b.puts {
		if !strings.HasPrefix(p.key, prefix) {
			continue
		}
		is := 0
		if p.key == pom {
			is = 1
		} else if strings.HasPrefix(p.key, list) {
			is = 2
		}
		if is < phase || seen[p.key] {
			t.Errorf("%s was written out of its order or again: %v", p.key, b.puts)
		}
		phase, seen[p.key] = is, true
	}
}

// TestJavaPublishToAnObjectStore: jk publish to a bucket, through jkd, with the settings and keys of
// the user's configuration. Cut short by ^C while the store holds a file, it leaves no POM and sends
// nothing more, and another run completes it; the same again writes nothing, and other bytes are
// refused. A store that ignores the condition of a write gets none of the version's files. Another
// project resolves what was published. The secret key and the session token are in no output and no
// file.
func TestJavaPublishToAnObjectStore(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	e.vars = append(e.vars, "CORP_SECRET="+storeSecret, "CORP_TOKEN="+storeToken)
	as := func(key string) {
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "CORP_KEY=") })
		e.vars = append(e.vars, "CORP_KEY="+key)
	}
	s3, gs := newBucket(t, "AWS4"), newBucket(t, "GOOG4")
	letGo := sync.OnceFunc(func() { close(s3.release) })
	t.Cleanup(letGo) // before the server closes, which waits for its requests
	table := func(name, url string, b *bucket, more string) string {
		return "[repositories." + name + "]\nurl = \"" + url + "\"\ngroups = [\"com.example\"]\nendpoint = \"" + b.srv.URL + "\"\naccess-key = \"${CORP_KEY}\"\nsecret-key = \"${CORP_SECRET}\"\n" + more
	}
	writeAll(t, filepath.Join(e.home, "config.toml"),
		table("corp", "s3://corp-bucket/maven/", s3, "region = \""+storeRegion+"\"\nsession-token = \"${CORP_TOKEN}\"\n")+table("google", "gs://corp-bucket/maven/", gs, ""))
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.publish]\nrepository = \"s3://corp-bucket/maven/\"\n")
	source := filepath.Join(dir, "src/main/java/app/App.java")
	writeAll(t, source, "package app;\n\n/** The app. */\npublic class App {\n    /** Its word. */\n    public static final String WORD = \"published\";\n}\n")
	const pom = "maven/com/example/app/0.1.0/app-0.1.0.pom"

	// Another key signs the runs after the cancelled one, so what each sent is known by it.
	first, second := storeKey+"1", storeKey+"2"
	if runtime.GOOS != "windows" { // no interrupt to a child there
		as(first)
		s3.hold = "/app-0.1.0.jar"
		r := e.interruptWhen(dir, func() bool {
			held := false
			s3.with(func() { held = s3.held })
			return held
		}, "publish")
		if r.code != 130 {
			t.Errorf("interrupted: exit %d, want 130\n%s", r.code, r)
		}
		nowhere(t, "interrupted", e, dir, r)
		if _, there := s3.now()[pom]; there {
			t.Error("a publish cut short left its POM")
		}
		letGo()
	}
	as(second)
	r := e.jk(dir, "publish")
	if r.code != 0 {
		t.Fatalf("jk publish: %s", r)
	}
	nowhere(t, "published", e, dir, r)
	s3.whole(t, "maven/")
	s3.with(func() {
		// The whole second run came after the store let go: time enough for one more request.
		last := slices.IndexFunc(s3.asked, func(p put) bool { return p.by == second })
		for _, p := range s3.asked[last:] {
			if p.by == first {
				t.Errorf("the cancelled publish sent %s %s after the store let go", p.method, p.key)
			}
		}
		if n := len(s3.asked[:last]); runtime.GOOS != "windows" && !strings.HasSuffix(s3.asked[n-1].key, "/app-0.1.0.jar") {
			t.Errorf("the cancelled publish's last request was %v, not the one the store held", s3.asked[n-1])
		}
	})

	before := s3.now()
	if r := e.jk(dir, "publish"); r.code != 0 || !maps.Equal(s3.now(), before) {
		t.Errorf("the same publish again changed the bucket or failed: %s", r)
	}

	if r = e.jk(dir, "publish", "--repository", "gs://corp-bucket/maven/"); r.code != 0 {
		t.Errorf("jk publish to gs: %s", r)
	}
	nowhere(t, "published to gs", e, dir, r)
	gs.whole(t, "maven/")

	s3.with(func() { s3.ignores = true })
	r = e.jk(dir, "publish", "--repository", "s3://corp-bucket/other/")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "ignores the condition of a write") {
		t.Errorf("a store that ignores conditions: %s", r)
	}
	for key := range s3.now() {
		if strings.HasPrefix(key, "other/") && !strings.HasSuffix(key, ".pom.sha1") {
			t.Errorf("a store that ignores conditions was sent %s", key)
		}
	}
	s3.with(func() { s3.ignores = false })

	user := t.TempDir()
	writeAll(t, filepath.Join(user, "jk.toml"), "name = \"user\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.other\"\nversion = 25\n\n[java.dependencies]\napp = { group = \"com.example\", name = \"app\", version = \"0.1.0\" }\n\n[java.repositories.corp]\nurl = \"s3://corp-bucket/maven/\"\ngroups = [\"com.example\"]\n")
	writeAll(t, filepath.Join(user, "src/main/java/user/User.java"), "package user;\n\npublic class User {\n    String word() {\n        return app.App.WORD;\n    }\n}\n")
	asked := 0
	s3.with(func() { asked = len(s3.asked) })
	r = e.jk(user, "build")
	s3.with(func() {
		if r.code != 0 || !slices.Contains(s3.asked[asked:], put{second, http.MethodGet, strings.TrimSuffix(pom, ".pom") + ".jar"}) {
			t.Errorf("a project that depends on it: %s\nthe bucket was asked %v", r, s3.asked[asked:])
		}
	})
	nowhere(t, "resolved", e, user, r)

	writeAll(t, source, "package app;\n\n/** The app. */\npublic class App {\n    /** Its word. */\n    public static final String WORD = \"other\";\n}\n")
	before = s3.now()
	r = e.jk(dir, "publish")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "already published with other bytes") || !strings.Contains(out, "raise the version") {
		t.Errorf("other bytes under the same version: %s", r)
	}
	if !maps.Equal(s3.now(), before) {
		t.Error("a refused publish changed the bucket")
	}
	nowhere(t, "refused", e, dir, r)
}

// A build whose whole plan comes from the cache, in a daemon and a pack host started since, fetches a
// package its store no longer holds with the login that the project declares beside its repository:
// the host is told of the members before it is asked for one (ticket JK-23JPW).
func TestJavaDeclaredLoginAfterACachedPlan(t *testing.T) {
	javaPacks(t)
	parallel(t, jvmSlots)
	repo := newCredsRepo(t)
	online := func() *env {
		e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
		e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
		return e
	}
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	write(t, manifest, strings.Replace(read(t, manifest), "commons-lang3 = \"3.21.0\"\n",
		"commons-lang3 = \"3.21.0\"\nsecret-lib = { group = \"com.corp\", name = \"secret-lib\", version = \"1.0\" }\n", 1)+
		"\n[java.repositories.corp]\nurl = \""+repo.srv.URL+"/maven/\"\ngroups = [\"com.corp\"]\n"+
		"username = \""+credsUser+"\"\npassword = \""+credsPass+"\"\n")
	if r := online().jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	// Another machine, with the lock: its plan names the jar where the repository has it, not a copy
	// in the store, so the plan holds when the store loses the jar.
	e := online()
	build := func(cached bool) {
		t.Helper()
		before := len(repo.requests())
		r := e.jk(dir, "-O", "jsonl", "build", "-S", "-F")
		asked := repo.requests()[before:]
		if r.code != 0 || !slices.Equal(asked, []string{"/maven/com/corp/secret-lib/1.0/secret-lib-1.0.jar login=true"}) {
			t.Fatalf("the repository was asked %v: %s\n%s", asked, r, read(t, transport.Paths(e.home).Log))
		}
		if strings.Contains(r.stdout, "from the plan cache") != cached {
			t.Fatalf("a plan from the cache: want %v: %s", cached, r)
		}
	}
	build(false)
	e.stopDaemon()
	forget(t, filepath.Join(e.home, "cache"), "secret-lib-1.0.jar")
	build(true)
}

// forget removes from the store at root the file laid down as name and the content it is a copy of.
func forget(t *testing.T, root, name string) {
	t.Helper()
	var laid, all []string
	if err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			all = append(all, p)
			if d.Name() == name {
				laid = append(laid, p)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(laid) == 0 {
		t.Fatalf("no %s under %s", name, root)
	}
	text := read(t, laid[0])
	for _, p := range all {
		if read(t, p) == text {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
	}
}
