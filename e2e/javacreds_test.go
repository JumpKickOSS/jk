package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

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
	settings := func(server, bind bool) string {
		var b strings.Builder
		b.WriteString("<settings>\n")
		if server {
			b.WriteString("<servers><server><id>corp</id><username>" + credsUser + "</username><password>" + credsPass + "</password></server></servers>\n")
		}
		if bind {
			b.WriteString("<profiles><profile><id>corp</id><repositories><repository><id>corp</id><url>" + repo.srv.URL + "/maven/</url></repository></repositories></profile></profiles>\n")
			b.WriteString("<activeProfiles><activeProfile>corp</activeProfile></activeProfiles>\n")
		}
		b.WriteString("</settings>\n")
		return b.String()
	}
	cases := []struct {
		name     string
		settings string
		env      []string
		ok       bool
	}{
		{"no login anywhere", "", nil, false},
		{"settings.xml server, bound by a profile", settings(true, true), nil, true},
		{"settings.xml server, unbound", settings(true, false), nil, false},
		{"JK_REPO_CORP_* from the shell", "", []string{"JK_REPO_CORP_USERNAME=" + credsUser, "JK_REPO_CORP_PASSWORD=" + credsPass,
			"JK_REPO_CORP_HOST=" + repo.srv.URL}, true},
	}
	for _, c := range cases {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
			// Online, for the loopback repository; everything else the fixture needs is seeded.
			e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
			e.vars = append(e.vars, c.env...)
			if c.settings != "" {
				if err := os.MkdirAll(filepath.Join(e.user, ".m2"), 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(e.user, ".m2", "settings.xml"), c.settings)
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
)

func newObjectStore(t *testing.T, repo *credsRepo) *objectStore {
	t.Helper()
	mac := func(key []byte, text string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(text))
		return h.Sum(nil)
	}
	digest := func(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }
	s := &objectStore{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got := req.Header.Get("Authorization")
		s.mu.Lock()
		s.auth = append(s.auth, got)
		s.mu.Unlock()
		_, names, _ := strings.Cut(got, "SignedHeaders=")
		names, _, _ = strings.Cut(names, ",")
		var headers strings.Builder
		for _, n := range strings.Split(names, ";") {
			v := req.Header.Get(n)
			if n == "host" {
				v = req.Host
			}
			headers.WriteString(n + ":" + v + "\n")
		}
		at := req.Header.Get("X-Amz-Date")
		day, _, _ := strings.Cut(at, "T")
		scope := day + "/" + storeRegion + "/s3/aws4_request"
		canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, headers.String(), names, req.Header.Get("X-Amz-Content-Sha256")}, "\n")
		key := []byte("AWS4" + storeSecret)
		for _, part := range []string{day, storeRegion, "s3", "aws4_request"} {
			key = mac(key, part)
		}
		signature := fmt.Sprintf("%x", mac(key, "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+digest(canonical)))
		path, ours := strings.CutPrefix(req.URL.Path, "/corp-bucket")
		if !ours || !strings.Contains(got, "Credential="+storeKey+"/"+scope+",") || !strings.HasSuffix(got, "Signature="+signature) {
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

// signed are the Authorization headers the endpoint was sent since the last call.
func (s *objectStore) signed() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.auth
	s.auth = nil
	return out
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
	nowhere := func(what string, e *env, dir string, r result) {
		t.Helper()
		if strings.Contains(r.stdout+r.stderr, storeSecret) {
			t.Errorf("%s: the secret key is in the output", what)
		}
		for _, root := range []string{e.home, dir} {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(storeSecret)) {
						t.Errorf("%s: the secret key is in %s", what, p)
					}
				}
				return nil
			})
		}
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
		nowhere(when, e, dir, r)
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
	nowhere("a project's own endpoint", e, dir, r)
}
