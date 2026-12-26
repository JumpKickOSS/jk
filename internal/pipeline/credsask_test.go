package pipeline

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// Whoever sent the environment, a job or a request that is none (deps/*, ide/model, project/*), the
// secrets no pack host may hold are in no creds/lookup, in any case of their names; a repository's
// login is. The caller's own map keeps them (a publish's signing step), and none sent stays none.
func TestCredsLookupHoldsNoWithheldSecret(t *testing.T) {
	var got []map[string]string
	a := &credsAsker{now: time.Now, ttl: time.Minute, known: map[string]askedLogin{},
		lookup: func(_ context.Context, _ string, p protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			got = append(got, p.Env)
			return protocol.CredsLookupResult{}, nil
		}}
	env := map[string]string{"JK_CACHE_REMOTE_TOKEN": "a", "JK_GPG_PASSPHRASE": "b", "jk_gpg_passphrase": "c", "JK_CACHE_KEY_SEED": "d",
		"JK_RELEASE_SIGNING_KEY": "e", "JK_REPO_CORP_TOKEN": "f", "PATH": "/bin"}
	ctx := pack.WithPack(context.Background(), "x")
	a.ask(pack.WithJobEnv(ctx, env), "corp", "https://nexus.example/a")
	a.ask(pack.WithJobEnv(ctx, nil), "corp", "https://nexus.example/a")
	if len(got) != 2 || !maps.Equal(got[0], map[string]string{"JK_REPO_CORP_TOKEN": "f", "PATH": "/bin"}) || got[1] != nil {
		t.Errorf("creds/lookup was sent the names %v", slices.Collect(maps.Keys(got[0])))
	}
	if len(env) != 7 {
		t.Errorf("the caller's environment lost variables: %d left", len(env))
	}
}

// TestCredsAsker covers the pack's half of the credential path: only a request a pack sent is
// asked about, with the job's environment; an answer (or none) is kept a minute per pack, realm,
// origin and environment, so a solve's many requests to one repository ask once; a bearer and a
// basic answer become the matching header; the login appears in no printed value.
func TestCredsAsker(t *testing.T) {
	var asked []protocol.CredsLookupParams
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	a := &credsAsker{now: func() time.Time { return now }, ttl: time.Minute, known: map[string]askedLogin{},
		lookup: func(_ context.Context, name string, p protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			asked = append(asked, p)
			switch p.Realm {
			case "corp":
				return protocol.CredsLookupResult{Scheme: "basic", Username: "ci-user", Secret: "made-up-pw"}, nil
			case "npm":
				return protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up-token"}, nil
			}
			return protocol.CredsLookupResult{}, nil
		}}
	ctx := pack.WithJobEnv(pack.WithPack(context.Background(), "java"), map[string]string{"JK_REPO_CORP_USERNAME": "ci-user"})

	if _, ok, _ := a.ask(context.Background(), "corp", "https://nexus.example/a.pom"); ok || len(asked) != 0 {
		t.Fatalf("a request no pack sent was asked about: %v", asked)
	}
	c, ok, _ := a.ask(ctx, "corp", "https://nexus.example/a.pom")
	if !ok || !strings.HasPrefix(c.Authorization(), "Basic ") || strings.Contains(c.String(), "made-up") {
		t.Fatalf("basic answer: %v %v", c, ok)
	}
	if asked[0].Env["JK_REPO_CORP_USERNAME"] != "ci-user" || asked[0].URL != "https://nexus.example/a.pom" {
		t.Errorf("asked %+v, want the job's environment and the URL", asked[0])
	}
	// The same origin again, another path: kept.
	if _, ok, _ := a.ask(ctx, "corp", "https://nexus.example/b.jar"); !ok || len(asked) != 1 {
		t.Errorf("second request to the origin asked again: %d asks", len(asked))
	}
	// None is kept too.
	a.ask(ctx, "central", "https://repo.example/x.pom")
	a.ask(ctx, "central", "https://repo.example/y.pom")
	if len(asked) != 2 {
		t.Errorf("a realm with no login was asked %d times, want once", len(asked)-1)
	}
	if c, ok, _ := a.ask(ctx, "npm", "https://npm.example/p"); !ok || c.Authorization() != "Bearer made-up-token" {
		t.Errorf("bearer answer: %v", ok)
	}
	// Another environment, or a minute later: asked again.
	other := pack.WithJobEnv(pack.WithPack(context.Background(), "java"), map[string]string{"JK_REPO_CORP_USERNAME": "else"})
	a.ask(other, "corp", "https://nexus.example/a.pom")
	now = now.Add(2 * time.Minute)
	a.ask(ctx, "corp", "https://nexus.example/a.pom")
	if len(asked) != 5 {
		t.Errorf("asks %d, want 5 (a new environment and an expired answer ask again)", len(asked))
	}
}

// A lookup that failed is the request's error and is not kept as "no login": the next request
// asks again and gets the login.
func TestCredsAskerKeepsNoFailure(t *testing.T) {
	fail := true
	a := &credsAsker{now: time.Now, ttl: time.Minute, known: map[string]askedLogin{},
		lookup: func(context.Context, string, protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			if fail {
				return protocol.CredsLookupResult{}, errors.New("the host went away")
			}
			return protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up-token"}, nil
		}}
	ctx := pack.WithPack(context.Background(), "java")
	if _, ok, err := a.ask(ctx, "corp", "https://nexus.example/a"); ok || err == nil || !strings.Contains(err.Error(), "https://nexus.example") {
		t.Fatalf("a failed lookup: %v %v", ok, err)
	}
	fail = false
	c, ok, err := a.ask(ctx, "corp", "https://nexus.example/a")
	if !ok || err != nil {
		t.Fatalf("after the failure: %v %v", ok, err)
	}
	if c.BearerAuthorization() != "Bearer made-up-token" {
		t.Error("a pack's token is not sent as a bearer token")
	}
}

// Every way jkd reaches a registry finds the same login: a document, an upload, a package file of a
// job and one the background fetches. A login the store holds and may not use stops the search: the
// pack is not asked for another, and the 401 names the file.
func TestEveryRequestFindsTheSameLogin(t *testing.T) {
	const want = "Bearer made-up-token"
	body := []byte("bytes")
	var mu sync.Mutex
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	asks := 0
	l := logins{store: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, asker: &credsAsker{now: time.Now, ttl: time.Minute, known: map[string]askedLogin{},
		lookup: func(_ context.Context, name string, q protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			mu.Lock()
			defer mu.Unlock()
			asks++
			if name != "java" || q.Env["JK_REPO_CORP_TOKEN"] != "made-up-token" {
				return protocol.CredsLookupResult{}, nil
			}
			return protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up-token"}, nil
		}}}
	f := newRegistryFetch(l.store, nil, nil)
	f.logins = l
	job := pack.WithJobEnv(context.Background(), map[string]string{"JK_REPO_CORP_TOKEN": "made-up-token"})
	ctx := pack.WithPack(job, "java")
	file := filepath.Join(root, "a.jar")
	if err := os.WriteFile(file, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.fetch(ctx, t.TempDir(), protocol.FetchParams{URL: srv.URL + "/get", Realm: "corp"}); err != nil {
		t.Error(err)
	}
	if _, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/put", Realm: "corp", Path: file}); err != nil {
		t.Error(err)
	}
	pf := &packageFetcher{p: p, logins: l}
	pkg := func(name string) protocol.ResolvedPackage {
		return protocol.ResolvedPackage{Package: "maven:x:y", Version: "1", Files: []protocol.PackageFile{{Name: name, URL: srv.URL + "/" + name, Realm: "corp", Digest: digestOf(body)}}}
	}
	job1 := pkg("job.jar")
	if _, err := pf.Fetch(ctx, job1, job1.Files[0]); err != nil {
		t.Error(err)
	}
	other := []byte("other bytes")
	bg := pkg("bg.jar")
	bg.Files[0].Digest = digestOf(other)
	mu.Lock()
	body = other
	mu.Unlock()
	p.prefetchPackages(job, &pack.Plan{Packages: map[string][]protocol.ResolvedPackage{"java": {bg}}}, pf)
	waitUntil(t, "the background fetch", func() bool { return pf.inStore(bg.Files[0]) })
	mu.Lock()
	for _, path := range []string{"/get", "/put", "/job.jar", "/bg.jar"} {
		if got[path] != want {
			t.Errorf("%s was sent %q", path, got[path])
		}
	}
	before := asks
	mu.Unlock()

	if err := os.MkdirAll(filepath.Join(l.store.Dir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(l.store.Dir, "repo", "corp")
	writeLogin(t, stored, "nonsense "+srv.URL+"\nmade-up-stored\n")
	for name, call := range map[string]func() error{
		"get": func() error {
			_, err := f.fetch(ctx, t.TempDir(), protocol.FetchParams{URL: srv.URL + "/get", Realm: "corp"})
			return err
		},
		"put": func() error {
			_, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/put", Realm: "corp", Path: file})
			return err
		},
	} {
		err := call()
		if err == nil || !strings.Contains(err.Error(), stored) || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s with a stored login that cannot be read: %v, want its file named and no secret", name, err)
		}
	}
	if asks != before {
		t.Error("the pack was asked for another login than the stored one")
	}
}
