package e2e

import (
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/packs/java/javatest"
)

// TestEachCommandsOwnProxy: a jkd started by a command behind one proxy serves the next through its
// own, one with a password, and a third through none: a proxy that is gone fails no later command. A
// repository only the second proxy reaches gives its artifact, and nothing jk writes or says holds
// the proxy's password: no output, log, record, journal or plan, whether the command passed or not.
func TestEachCommandsOwnProxy(t *testing.T) {
	javaPacks(t)
	parallel(t, jvmSlots)
	const login, pass = "ann:hunter2-not-real", "hunter2-not-real"
	repo := newCredsRepo(t)
	var mu sync.Mutex
	var through []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte(login)) {
			w.Header().Set("Proxy-Authenticate", `Basic realm="corp"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		if r.URL.Host != "repo.corp.invalid" {
			w.WriteHeader(http.StatusBadGateway) // nothing else is reached from here
			return
		}
		mu.Lock()
		through = append(through, r.URL.Path)
		mu.Unlock()
		r2, _ := http.NewRequest(r.Method, repo.srv.URL+r.URL.Path, nil)
		r2.SetBasicAuth(credsUser, credsPass)
		res, err := http.DefaultTransport.RoundTrip(r2)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
		buf := make([]byte, 1<<16)
		for {
			n, err := res.Body.Read(buf)
			_, _ = w.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}))
	defer proxy.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	vars := func(url string) []string {
		return []string{"HTTP_PROXY=" + url, "HTTPS_PROXY=", "http_proxy=", "https_proxy=", "NO_PROXY=", "no_proxy="}
	}
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.dependencies]
secret-lib = "com.corp:secret-lib:1.0"

[java.repositories.corp]
url = "http://repo.corp.invalid/maven/"
allow-insecure = true
groups = ["com.corp"]
`)
	writeAll(t, filepath.Join(dir, "src/main/java/app/Use.java"), "package app;\n\npublic final class Use {\n    public static final String WORD = com.corp.Secret.word();\n}\n")
	build := func(url string) result { return e.runEnv(dir, vars(url), "-O", "jsonl", "build", "-S") }

	// jkd is started behind a proxy that is gone.
	first := build(gone.URL)
	if first.code == 0 {
		t.Fatalf("the build passed through a proxy that is gone: %s", first)
	}
	// A password the proxy does not take.
	refused := build(strings.Replace(proxy.URL, "http://", "http://ann:"+pass+"-wrong@", 1))
	if refused.code == 0 {
		t.Fatalf("the build passed with a wrong password: %s", refused)
	}
	// A value that is no URL.
	bad := build("http://" + login + "@:nowhere")
	if bad.code == 0 {
		t.Fatalf("the build passed through no proxy at all: %s", bad)
	}
	second := build(strings.Replace(proxy.URL, "http://", "http://"+login+"@", 1))
	if second.code != 0 {
		t.Fatalf("the second command, behind its own proxy: %s", second)
	}
	if !slices.Contains(through, "/maven/com/corp/secret-lib/1.0/secret-lib-1.0.jar") {
		t.Errorf("the jar did not come through the second proxy: %v", through)
	}
	status := e.jk(dir, "status")
	doctor := e.jk(dir, "doctor")
	e.stopDaemon()
	for what, r := range map[string]result{"first": first, "refused": refused, "bad": bad, "second": second, "status": status, "doctor": doctor} {
		if strings.Contains(r.stdout+r.stderr, pass) {
			t.Errorf("the proxy's password is in the output (%s):\n%s", what, r)
		}
	}
	token := base64.StdEncoding.EncodeToString([]byte(login))
	for _, root := range []string{e.home, dir} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if s := string(b); strings.Contains(s, pass) || strings.Contains(s, token) {
				t.Errorf("the proxy's password is in %s", p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestEachCommandsOwnRemoteCache: the remote cache a command uses is the one its own environment or
// the home's config.toml names as it runs, whatever the jkd serving it was started with: another
// service, another token, none at all (JK_CACHE_REMOTE=off), or one written into config.toml since.
func TestEachCommandsOwnRemoteCache(t *testing.T) {
	service := func(token string) *cachetest.Server {
		s := cachetest.New()
		t.Cleanup(s.Close)
		s.Token = token
		return s
	}
	one, two, three := service("tok-1"), service("tok-2"), service("tok-1")
	asked := func(s *cachetest.Server) int { return s.Count("records/lookup") }
	dir := fixture(t, "duo")
	e := newEnv(t)
	step := 0
	build := func(vars ...string) {
		t.Helper()
		step++ // new content, so every build has something to look up and to store
		writeFile(t, filepath.Join(dir, "lib", "step.go"), "package lib\n\nconst step = "+string(rune('0'+step))+"\n")
		if r := e.runEnv(dir, vars, "-O", "jsonl", "build", "-S"); r.code != 0 {
			t.Fatalf("build with %v: %s", vars, r)
		}
	}
	config := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(e.home, "config.toml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	remote := func(s *cachetest.Server) []string {
		return []string{"JK_CACHE_REMOTE=" + s.URL, "JK_CACHE_REMOTE_TOKEN=" + s.Token, "JK_CACHE_REMOTE_WRITE=1"}
	}
	build(remote(one)...) // starts jkd
	pid := func() string {
		st := e.jk(dir, "-O", "jsonl", "status")
		m := regexp.MustCompile(`"pid":(\d+)`).FindStringSubmatch(st.stdout)
		if m == nil {
			t.Fatalf("status names no pid: %s", st)
		}
		return m[1]
	}
	started := pid()
	if asked(one) == 0 {
		t.Fatalf("the first command's service was not asked: %v", one.Calls)
	}
	was := asked(one)
	build(remote(two)...)
	if asked(two) == 0 || asked(one) != was {
		t.Errorf("the second command's service: %d lookups, the first's %d more", asked(two), asked(one)-was)
	}
	build()
	if asked(one) != was {
		t.Errorf("a command that names none asked the first's service")
	}
	config("[cache]\nremote = \"" + three.URL + "\"\nremote-write = true\n")
	build("JK_CACHE_REMOTE_TOKEN=tok-1")
	if asked(three) == 0 {
		t.Errorf("the service written into config.toml since jkd started was not asked: %v", three.Calls)
	}
	was = asked(three)
	build("JK_CACHE_REMOTE=off", "JK_CACHE_REMOTE_TOKEN=tok-1")
	if asked(three) != was {
		t.Errorf("JK_CACHE_REMOTE=off asked config.toml's service")
	}
	if now := pid(); now != started {
		t.Fatalf("another jkd (%s, was %s) served the later commands", now, started)
	}
	e.stopDaemon() // flushes the uploads, each to its own service
	for name, s := range map[string]*cachetest.Server{"the first": one, "the second": two, "config.toml's": three} {
		if s.Records() == 0 {
			t.Errorf("%s service was given nothing: %v", name, s.Calls)
		}
	}
}
