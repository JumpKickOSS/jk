package javapack_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// The made-up login of the test repository. It is no real credential and lives only in the
// test's private jkd credential store.
const (
	repoUser = "ci-user"
	repoPass = "not-a-real-password"
)

// privateRepo is a loopback Maven repository holding com.corp:secret-lib:1.0, which answers 401
// to any request without the made-up login.
type privateRepo struct {
	srv   *httptest.Server
	files map[string][]byte
	mu    sync.Mutex
	asked []string // path and whether the login came with it
}

func newPrivateRepo(t *testing.T, f *fx) *privateRepo {
	t.Helper()
	jar := secretJar(t, f)
	pom := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.corp</groupId>
  <artifactId>secret-lib</artifactId>
  <version>1.0</version>
  <packaging>jar</packaging>
</project>
`)
	meta := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<metadata><groupId>com.corp</groupId><artifactId>secret-lib</artifactId>
<versioning><latest>1.0</latest><release>1.0</release><versions><version>1.0</version></versions></versioning></metadata>
`)
	r := &privateRepo{files: map[string][]byte{}}
	base := "/maven/com/corp/secret-lib/"
	for name, body := range map[string][]byte{
		base + "1.0/secret-lib-1.0.pom": pom,
		base + "1.0/secret-lib-1.0.jar": jar,
		base + "maven-metadata.xml":     meta,
	} {
		r.files[name] = body
		s1 := sha1.Sum(body)
		s2 := sha256.Sum256(body)
		m5 := md5.Sum(body)
		r.files[name+".sha1"] = []byte(hex.EncodeToString(s1[:]))
		r.files[name+".sha256"] = []byte(hex.EncodeToString(s2[:]))
		r.files[name+".md5"] = []byte(hex.EncodeToString(m5[:]))
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(repoUser+":"+repoPass))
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
		body, found := r.files[req.URL.Path]
		if !found {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *privateRepo) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// secretJar compiles com.corp.Secret with the test's JDK into a jar.
func secretJar(t *testing.T, f *fx) []byte {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	write(t, filepath.Join(src, "com/corp/Secret.java"), "package com.corp;\n\npublic final class Secret {\n    public static String word() { return \"corp\"; }\n}\n")
	classes := filepath.Join(t.TempDir(), "classes")
	cmd := exec.Command(filepath.Join(f.home, "bin", "javac"), "-d", classes, filepath.Join(src, "com/corp/Secret.java"))
	cmd.Env = f.env()
	if out, err := cmd.CombinedOutput(); err != nil {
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

// loopbackOnly refuses to fetch anything but the test's own repository: the test never reaches
// the network, and a request for Maven Central shows up as a failure, not as a download.
func loopbackOnly(stores javatest.Stores, next func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error)) func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error) {
	return func(ctx context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
		u, err := url.Parse(p.URL)
		if err != nil {
			return protocol.FetchResult{}, err
		}
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return next(ctx, dir, p)
		}
		if u.Hostname() == "repo.maven.apache.org" {
			return centralFromSeed(stores, dir, strings.TrimPrefix(u.Path, "/maven2/"))
		}
		return protocol.FetchResult{NotFound: true}, nil
	}
}

// TestJavaPrivateRepository proves a dependency only a declared private repository holds is
// solved and built: the manifest's [java.repositories] reaches the solve (jk's RepoGroupBuilder),
// every request goes through jkd's fetch/get with the login jkd holds for the repository's realm
// (the pack never sees it), and the jar jkd downloads with the same login compiles the member.
// Without the login the solve fails naming the realm.
func TestJavaPrivateRepository(t *testing.T) {
	f := setup(t)
	repo := newPrivateRepo(t, f)
	dir := fixture(t)
	toml := strings.Replace(fixtureToml, "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n", "", 1)
	toml = strings.Replace(toml, "commons-lang3 = \"3.21.0\"\n",
		"commons-lang3 = \"3.21.0\"\nsecret-lib = { group = \"com.corp\", name = \"secret-lib\", version = \"1.0\" }\n", 1)
	toml += "\n[java.repositories.corp]\nurl = \"" + repo.srv.URL + "/maven/\"\ngroups = [\"com.corp\"]\n"
	write(t, filepath.Join(dir, "jk.toml"), toml)
	write(t, filepath.Join(dir, "src/main/java/com/example/Greeter.java"),
		strings.Replace(fixtureMain, `"Hello, " + StringUtils.capitalize(name)`, `com.corp.Secret.word() + " says hello, " + StringUtils.capitalize(name)`, 1))
	_ = os.RemoveAll(filepath.Join(dir, "src/test"))

	credsDir := filepath.Join(t.TempDir(), "creds")
	online := func(c *pack.Config) {
		c.PackCaches = filepath.Join(t.TempDir(), "packs")
		c.Fetch = loopbackOnly(f.stores, pipeline.RegistryFetch(credsDir, nil))
		c.Env = func() []string {
			var out []string
			for _, kv := range f.env() {
				if !strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") {
					out = append(out, kv)
				}
			}
			return out
		}
	}
	plan := func(b *builder) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "build", Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock})
		return err
	}

	// No login in jkd's store: the repository refuses, and the error names the realm.
	b := newBuilder(t, f, dir, online)
	err := plan(b)
	if err == nil || !strings.Contains(err.Error(), "realm corp") {
		t.Fatalf("plan without a login: %v, want a failure naming realm corp", err)
	}
	for _, r := range repo.requests() {
		if strings.HasSuffix(r, "login=true") {
			t.Fatalf("a login went out before jkd held one: %v", repo.requests())
		}
	}

	// The login in jkd's store, bound to the repository's origin, under the realm the manifest names.
	write(t, filepath.Join(credsDir, "repo", "corp"), "basic "+repo.srv.URL+"\n"+repoUser+"\n"+repoPass+"\n")
	if err := os.Chmod(filepath.Join(credsDir, "repo", "corp"), 0o600); err != nil {
		t.Fatal(err)
	}
	b = newBuilder(t, f, dir, online)
	b.fetcher = &loginFetcher{credsDir: credsDir, local: f.fetcher()}
	if err := plan(b); err != nil {
		t.Fatalf("plan with the login: %v (requests %v)", err, repo.requests())
	}
	did, res := b.build()
	expect(t, "private repository", did, map[string]string{"compile": "ran", "jar": "ran"})
	if res == nil || !res.Success {
		t.Fatalf("build failed: %v, diagnostics %v", did, b.diagnostics())
	}
	var jarAsked bool
	for _, r := range repo.requests() {
		if strings.Contains(r, "secret-lib-1.0.jar login=true") {
			jarAsked = true
		}
	}
	if !jarAsked {
		t.Errorf("the jar was never fetched with the login: %v", repo.requests())
	}
}

// loginFetcher lays down package files as jkd's fetcher does for a realm: a file: URL from the
// private stores (fileFetcher), an http one with the login jkd's store holds for it, checked
// against the digest the resolution recorded.
type loginFetcher struct {
	credsDir string
	local    fileFetcher
}

func (l *loginFetcher) Fetch(ctx context.Context, pkg protocol.ResolvedPackage, f protocol.PackageFile) (string, error) {
	if strings.HasPrefix(f.URL, "file:") {
		return l.local.Fetch(ctx, pkg, f)
	}
	dir, err := os.MkdirTemp(filepath.Dir(l.credsDir), "pkg-")
	if err != nil {
		return "", err
	}
	res, err := pipeline.RegistryFetch(l.credsDir, nil)(ctx, dir, protocol.FetchParams{URL: f.URL, Realm: f.Realm})
	if err != nil {
		return "", err
	}
	if res.NotFound {
		return "", fmt.Errorf("%s: %s not found", pkg.Package, f.URL)
	}
	b, err := os.ReadFile(res.Path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != f.Digest {
		return "", fmt.Errorf("%s: %s has digest %s, want %s", pkg.Package, f.URL, got, f.Digest)
	}
	return res.Path, nil
}

// centralFromSeed answers a request for Maven Central from the test's seeded private Maven
// repository (stores, javatest.Seed's copies): its files as they are, and a module's maven-metadata.xml
// made from the version directories it holds. What the seed lacks is not found.
func centralFromSeed(stores javatest.Stores, dir, rel string) (protocol.FetchResult, error) {
	var body []byte
	if strings.HasSuffix(rel, "/maven-metadata.xml") {
		mod := strings.TrimSuffix(rel, "/maven-metadata.xml")
		ents, err := os.ReadDir(filepath.Join(stores.M2, filepath.FromSlash(mod)))
		if err != nil {
			return protocol.FetchResult{NotFound: true}, nil
		}
		var vs []string
		for _, e := range ents {
			if e.IsDir() {
				vs = append(vs, "<version>"+e.Name()+"</version>")
			}
		}
		if len(vs) == 0 {
			return protocol.FetchResult{NotFound: true}, nil
		}
		parts := strings.Split(mod, "/")
		body = []byte("<metadata><groupId>" + strings.Join(parts[:len(parts)-1], ".") + "</groupId><artifactId>" + parts[len(parts)-1] +
			"</artifactId><versioning><versions>" + strings.Join(vs, "") + "</versions></versioning></metadata>")
	} else {
		b, err := os.ReadFile(filepath.Join(stores.M2, filepath.FromSlash(rel)))
		if err != nil {
			return protocol.FetchResult{NotFound: true}, nil
		}
		body = b
	}
	f, err := os.CreateTemp(dir, "seed-*")
	if err != nil {
		return protocol.FetchResult{}, err
	}
	defer f.Close()
	if _, err := f.Write(body); err != nil {
		return protocol.FetchResult{}, err
	}
	return protocol.FetchResult{Path: f.Name(), SizeBytes: int64(len(body))}, nil
}
