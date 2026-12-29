package pipeline

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// Whoever sent the environment, a job or a request that is none (deps/*, ide/model, project/*), the
// secrets no pack host may hold are in no creds/lookup, in any case of their names; a repository's
// login is. The caller's own map keeps them (a publish's signing step), and none sent stays none.
func TestCredsLookupHoldsNoWithheldSecret(t *testing.T) {
	var got []map[string]string
	a := &credsAsker{now: time.Now, known: map[string]askedLogin{},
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
	a := &credsAsker{now: func() time.Time { return now }, known: map[string]askedLogin{},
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
	// But not for long: the next command of someone who has just written the login finds it.
	now = now.Add(noLoginFor)
	a.ask(ctx, "central", "https://repo.example/z.pom")
	if len(asked) != 3 {
		t.Errorf("asks %d, want 3: the lack of a login is not kept past %v", len(asked), noLoginFor)
	}
	if c, ok, _ := a.ask(ctx, "npm", "https://npm.example/p"); !ok || c.Authorization() != "Bearer made-up-token" {
		t.Errorf("bearer answer: %v", ok)
	}
	// Another environment, or a minute later: asked again.
	other := pack.WithJobEnv(pack.WithPack(context.Background(), "java"), map[string]string{"JK_REPO_CORP_USERNAME": "else"})
	a.ask(other, "corp", "https://nexus.example/a.pom")
	now = now.Add(2 * time.Minute)
	a.ask(ctx, "corp", "https://nexus.example/a.pom")
	if len(asked) != 6 {
		t.Errorf("asks %d, want 6 (a new environment and an expired answer ask again)", len(asked))
	}
}

// A lookup that failed is the request's error and is not kept as "no login": the next request
// asks again and gets the login.
func TestCredsAskerKeepsNoFailure(t *testing.T) {
	fail := true
	a := &credsAsker{now: time.Now, known: map[string]askedLogin{},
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
	l := logins{store: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, asker: &credsAsker{now: time.Now, known: map[string]askedLogin{},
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

// What a pack's host is handed is what jkd would send: the stored login for its origin, and no login
// but the file's name when others can read it. A forge's token comes from the job's environment,
// then from the store under the same rule. No error holds a secret.
func TestLoginsHandedToAPack(t *testing.T) {
	store := creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}
	for _, d := range []string{"repo", "forge"} {
		if err := os.MkdirAll(filepath.Join(store.Dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	repo, forge := filepath.Join(store.Dir, "repo", "corp"), filepath.Join(store.Dir, "forge", "github.com")
	writeLogin(t, repo, "basic https://nexus.example\nci-user\nmade-up-pw\n")
	writeLogin(t, forge, "made-up-stored\n")
	f := newRegistryFetch(store, nil, nil)
	ctx := context.Background()
	l, ok, err := f.login(ctx, "corp", "https://nexus.example/maven/")
	if !ok || err != nil || l.Scheme != "basic" || l.Username != "ci-user" || l.Secret != "made-up-pw" {
		t.Errorf("the stored login: %v %v %v", l, ok, err)
	}
	if _, ok, err := f.login(ctx, "corp", "https://elsewhere.example/maven/"); ok || err != nil {
		t.Errorf("another origin: %v %v", ok, err)
	}
	if tok, ok, err := f.forgeToken(ctx, "github", "github.com"); !ok || err != nil || tok != "made-up-stored" {
		t.Errorf("the stored token: %v %v", ok, err)
	}
	job := pack.WithJobEnv(ctx, map[string]string{"GH_TOKEN": "made-up-env", creds.ForgeCLIEnv: "0"})
	if tok, _, err := f.forgeToken(job, "github", "github.com"); err != nil || tok != "made-up-env" {
		t.Errorf("the job's own token was not used: %v", err)
	}
	if _, ok, err := f.forgeToken(ctx, "cvs", "github.com"); ok || err == nil {
		t.Error("an unknown forge has a token")
	}
	if runtime.GOOS == "windows" {
		return // openness is the ACL's there (internal/creds' own tests)
	}
	for _, path := range []string{repo, forge} {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, ok, err = f.login(ctx, "corp", "https://nexus.example/maven/")
	_, tokOK, tokErr := f.forgeToken(ctx, "github", "github.com")
	for path, got := range map[string]struct {
		ok  bool
		err error
	}{repo: {ok, err}, forge: {tokOK, tokErr}} {
		if got.ok || !errors.Is(got.err, creds.ErrInsecure) || !strings.Contains(got.err.Error(), path) || strings.Contains(got.err.Error(), "made-up") {
			t.Errorf("a login others can read: %v %v, want it refused naming %s", got.ok, got.err, path)
		}
	}
}

// A repository that refuses a request says that its login is stored for another origin, instead of
// that there is none.
func TestRefusalNamesALoginForAnotherOrigin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the login went to another origin")
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	store := creds.Store{Dir: filepath.Join(t.TempDir(), "creds")}
	if err := os.MkdirAll(filepath.Join(store.Dir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLogin(t, filepath.Join(store.Dir, "repo", "corp"), "bearer https://nexus.example\nmade-up-token\n")
	_, err := newRegistryFetch(store, nil, nil).fetch(context.Background(), t.TempDir(), protocol.FetchParams{URL: srv.URL + "/a.pom", Realm: "corp"})
	var fe *fetchError
	if !errors.As(err, &fe) || fe.HTTPStatus() != http.StatusUnauthorized || !strings.Contains(err.Error(), "is for https://nexus.example") || strings.Contains(err.Error(), "made-up") {
		t.Errorf("%v, want the origin the login is for", err)
	}
}

// A login the pack answered and the registry refuses is asked for once more, said to be refused (a
// helper's expired token), on a fetch, an upload and a package download; a helper that prints the
// same again, or another that is refused too, is not run for each request.
func TestARefusedLoginIsRenewedOnce(t *testing.T) {
	good := "made-up-2"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+good {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("bytes"))
	}))
	defer srv.Close()
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	file := filepath.Join(root, "a.jar")
	if err := os.WriteFile(file, []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := pack.WithPack(context.Background(), "java")
	want, err := cas.ParseFileDigest(digestOf([]byte("bytes")))
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]func(l logins) error{
		"get": func(l logins) error {
			f := newRegistryFetch(l.store, nil, nil)
			f.logins = l
			_, err := f.fetch(ctx, t.TempDir(), protocol.FetchParams{URL: srv.URL + "/get", Realm: "corp"})
			return err
		},
		"put": func(l logins) error {
			f := newRegistryFetch(l.store, nil, nil)
			f.logins = l
			_, err := f.put(ctx, protocol.PutParams{URL: srv.URL + "/put", Realm: "corp", Path: file})
			return err
		},
		"package": func(l logins) error {
			_ = p.store.Delete(cas.Digest(sha256.Sum256([]byte("bytes"))))
			_, err := (&packageFetcher{p: p, logins: l}).fetch(ctx, protocol.ResolvedPackage{Package: "maven:x:y"},
				protocol.PackageFile{Name: "a.jar", URL: srv.URL + "/a.jar", Realm: "corp"}, want)
			return err
		},
	}
	for name, call := range calls {
		for _, c := range []struct {
			renewed string
			ok      bool
		}{{"made-up-2", true}, {"made-up-1", false}, {"made-up-3", false}} {
			var asked []bool
			l := logins{asker: &credsAsker{now: time.Now, known: map[string]askedLogin{},
				lookup: func(_ context.Context, _ string, q protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
					asked = append(asked, q.Refused)
					if q.Refused {
						return protocol.CredsLookupResult{Scheme: "bearer", Secret: c.renewed}, nil
					}
					return protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up-1"}, nil
				}}}
			for range 3 {
				if err := call(l); (err == nil) != c.ok || err != nil && strings.Contains(err.Error(), "made-up") {
					t.Errorf("%s, renewed as %s: %v", name, c.renewed, err)
				}
			}
			if !slices.Equal(asked, []bool{false, true}) {
				t.Errorf("%s, renewed as %s: the pack was asked %v, want once and once more", name, c.renewed, asked)
			}
		}
	}
}

// madeUpPack is a pack host that answers creds/lookup, when methods names it, with a login for corp.
type madeUpPack struct {
	methods []string
	asked   []protocol.CredsLookupParams
}

func (*madeUpPack) Name() string { return "java" }

func (m *madeUpPack) Describe(context.Context) (protocol.Descriptor, error) {
	return protocol.Descriptor{Methods: m.methods}, nil
}

func (m *madeUpPack) Call(_ context.Context, method string, params, result any) error {
	q, ok := params.(protocol.CredsLookupParams)
	if method != "creds/lookup" || !ok {
		return errors.New("asked " + method)
	}
	m.asked = append(m.asked, q)
	if q.Realm == "corp" {
		*result.(*protocol.CredsLookupResult) = protocol.CredsLookupResult{Scheme: "bearer", Secret: "made-up-token"}
	}
	return nil
}

// A toolchain's download asks the pack whose catalog named it for the login, with the job's
// environment; a pack with no creds/lookup, or no login for the realm, sends none.
func TestToolchainDownloadLogin(t *testing.T) {
	p := &Pipeline{cfg: Config{Home: t.TempDir()}}
	ctx := pack.WithJobEnv(context.Background(), map[string]string{"JK_REPO_CORP_TOKEN": "x"})
	const url = "https://nexus.example/jdk/a.tar.gz"
	has, hasNot := &madeUpPack{methods: []string{"creds/lookup"}}, &madeUpPack{}
	for _, c := range []struct {
		h           catalogPack
		realm, want string
	}{{has, "corp", "Bearer made-up-token"}, {has, "other", ""}, {hasNot, "corp", ""}} {
		if got, err := p.loginFrom(ctx, c.h, c.realm, url); err != nil || got != c.want {
			t.Errorf("login under %s: %d characters, %v; want %d", c.realm, len(got), err, len(c.want))
		}
	}
	if len(has.asked) != 2 || has.asked[0].URL != url || has.asked[0].Env["JK_REPO_CORP_TOKEN"] != "x" || len(hasNot.asked) != 0 {
		t.Errorf("asked %d and %d times", len(has.asked), len(hasNot.asked))
	}
}

// A login the pack found and did not send is what a refusal says, by the pack's words, and not that
// there is none; for as long as the answer is kept.
func TestARefusalSaysWhichLoginWasNotSent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	const why = "the login in JK_REPO_PRIV_PASSWORD was not sent: the project declares this repository"
	f := newRegistryFetch(creds.Store{Dir: t.TempDir()}, nil, nil)
	f.logins.asker = &credsAsker{now: time.Now, known: map[string]askedLogin{},
		lookup: func(_ context.Context, _ string, q protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			if q.Realm == "priv" {
				return protocol.CredsLookupResult{Unsent: why}, nil
			}
			return protocol.CredsLookupResult{}, nil
		}}
	ctx := pack.WithPack(context.Background(), "x")
	body := filepath.Join(t.TempDir(), "a.jar")
	if err := os.WriteFile(body, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ realm, says, not string }{{"priv", why, "holds no login"}, {"priv", why, "holds no login"}, {"other", "holds no login", why}} {
		_, get := f.fetch(ctx, t.TempDir(), protocol.FetchParams{URL: srv.URL + "/a.pom", Realm: c.realm})
		_, put := f.put(ctx, protocol.PutParams{URL: srv.URL + "/a.jar", Realm: c.realm, Path: body})
		for _, err := range []error{get, put} {
			if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), c.not) {
				t.Errorf("realm %s: %v, want it to say %q", c.realm, err, c.says)
			}
		}
	}
}

// What stands in a login's file when a request is sent is what it is sent with: an edit, an addition and a
// removal are read at once, whatever the answer before was, after a refusal too; and a file that stays as
// it is is read once.
func TestALoginsFileIsReadAgainWhenItChanges(t *testing.T) {
	dir := t.TempDir()
	file, own := filepath.Join(dir, "logins"), filepath.Join(dir, "own")
	// Later than any write here, so that no stamp is too close to a write to be trusted.
	now, asks := time.Now().Add(time.Minute), 0
	a := newCredsAsker(func(context.Context, string, protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
		asks++
		r := protocol.CredsLookupResult{Files: []string{file}}
		b, err := os.ReadFile(file)
		if err == nil {
			r.Scheme, r.Secret = "bearer", string(b)
		} else if !errors.Is(err, os.ErrNotExist) {
			return r, err
		}
		return r, nil
	}, own)
	a.now = func() time.Time { return now }
	ctx := pack.WithPack(context.Background(), "java")
	const url = "https://nexus.example/a.pom"
	write := func(secret string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(secret), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var last creds.Credential
	sends := func(when, want string, asked int) {
		t.Helper()
		asks = 0
		for range 3 {
			c, ok, err := a.ask(ctx, "corp", url)
			if err != nil || ok != (want != "") || ok && c.Authorization() != "Bearer "+want {
				t.Errorf("%s: %q %v %v, want %q", when, c.Authorization(), ok, err, want)
			}
			last = c
		}
		if asks != asked {
			t.Errorf("%s: asked %d times, want %d", when, asks, asked)
		}
	}
	refused := func(when string, want string) {
		t.Helper()
		c, ok := a.again(ctx, "corp", url, last)
		if ok != (want != "") || ok && c.Authorization() != "Bearer "+want {
			t.Errorf("%s: %q %v, want %q", when, c.Authorization(), ok, want)
		}
	}
	sends("no file", "", 1)
	write("made-up-1")
	sends("added", "made-up-1", 1)
	refused("refused", "")
	refused("refused again", "")
	write("made-up-22")
	sends("put right after a refusal", "made-up-22", 1)
	refused("refused, the file as it was", "")
	write("made-up-333")
	refused("refused, put right since", "made-up-333")
	sends("then", "made-up-333", 0)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	sends("removed", "", 1)
	if err := os.WriteFile(own, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sends("a file of jkd's own", "", 1)

	// Asked within moments of the write, the pack may have read what stood there before: asked again.
	write("made-up-1")
	now = time.Now()
	sends("just written", "made-up-1", 3)
	// What is in no file is asked again after its time.
	now = now.Add(time.Minute)
	sends("a minute later", "made-up-1", 1)
	now = now.Add(loginFor)
	sends("another", "made-up-1", 1)
	refused("refused", "")
	refused("for good", "")
	now = now.Add(noLoginFor)
	sends("a helper put right after a refusal", "made-up-1", 1)
}
