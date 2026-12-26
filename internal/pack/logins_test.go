package pack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/protocol"
)

// An execution's worker/logins is answered for the registries its action declared, by realm and
// URL as declared, with the job's environment and the planning pack on the lookup's context; a
// withheld registry gets only the word that a login exists; an undeclared one is refused; an
// action that declared none, or a finished execution, is refused outright.
func TestLoginGranter(t *testing.T) {
	const secret = "fake-secret-9f3c"
	type asked struct{ realm, url, pack, env string }
	var calls []asked
	m := &Manager{cfg: Config{Login: func(ctx context.Context, realm, url string) (protocol.RegistryLogin, bool, error) {
		calls = append(calls, asked{realm, url, PackOf(ctx), JobEnvOf(ctx)["JK_REPO_CORP_PASSWORD"]})
		if realm == "none" {
			return protocol.RegistryLogin{}, false, nil
		}
		return protocol.RegistryLogin{Scheme: "basic", Username: "ci", Secret: secret}, true, nil
	}}}
	x := &Executor{m: m, opts: RunOptions{Env: []string{"JK_REPO_CORP_PASSWORD=" + secret}}}
	pa := &PlannedAction{Pack: "acme", Action: protocol.Action{ID: "app:acme:step", Logins: []protocol.LoginRef{
		{Realm: "corp", URL: "https://maven.corp.example/releases"},
		{Realm: "none", URL: "https://open.example/m2"},
		{Realm: "gh", URL: "https://maven.pkg.github.com/acme/libs", Withheld: true},
	}}}
	g := x.loginGranter(pa)
	if g == nil {
		t.Fatal("no granter for an action that declared logins")
	}
	ctx := context.Background()
	r, err := g(ctx, protocol.WorkerLoginsParams{Exec: "e1", Logins: pa.Logins})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Logins) != 2 {
		t.Fatalf("logins: %v", r.Logins)
	}
	if l := r.Logins[0]; l.Realm != "corp" || l.URL != "https://maven.corp.example/releases" || l.Scheme != "basic" || l.Username != "ci" || l.Secret != secret {
		t.Errorf("corp: %+v", l.Realm)
	}
	if l := r.Logins[1]; l.Realm != "gh" || !l.Withheld || l.Secret != "" || l.Username != "" || l.Scheme != "" {
		t.Errorf("gh is withheld, and handed: %v %q %q", l.Withheld, l.Scheme, l.Username)
	}
	for _, c := range calls {
		if c.pack != "acme" || c.env != secret {
			t.Errorf("the lookup of %s ran without the planning pack or the job's environment: %q", c.realm, c.pack)
		}
	}
	// A login printed by mistake names the realm and scheme alone.
	if s := fmt.Sprint(r.Logins[0]) + fmt.Sprintf("%v %+v %#v", r, r, r); strings.Contains(s, secret) {
		t.Errorf("a printed login shows its secret: %s", s)
	}

	// A registry the action did not declare, or the same realm at another URL, is refused.
	for _, bad := range []protocol.LoginRef{
		{Realm: "other", URL: "https://maven.corp.example/releases"},
		{Realm: "corp", URL: "https://evil.example/releases"},
	} {
		if _, err := g(ctx, protocol.WorkerLoginsParams{Exec: "e1", Logins: []protocol.LoginRef{bad}}); err == nil {
			t.Errorf("%s at %s was answered", bad.Realm, bad.URL)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("the refusal shows the secret: %v", err)
		}
	}

	// An action that declared no registry gets no granter, and a worker refuses an execution it
	// holds none for.
	if x.loginGranter(&PlannedAction{Action: protocol.Action{ID: "plain"}}) != nil {
		t.Error("a granter for an action that declared no logins")
	}
	w := &worker{}
	if _, err := w.grantLogins(ctx, protocol.WorkerLoginsParams{Exec: "e9", Logins: pa.Logins}); err == nil {
		t.Error("a worker answered for an execution that is not running")
	}
	w.logins.Store("e1", g)
	if r, err := w.grantLogins(ctx, protocol.WorkerLoginsParams{Exec: "e1", Logins: pa.Logins[:1]}); err != nil || len(r.Logins) != 1 {
		t.Errorf("the running execution: %v %v", r.Logins, err)
	}
}

// A plan that declares a login names a realm and an http(s) URL without user information, on a
// worker execution.
func TestValidateLogins(t *testing.T) {
	d := protocol.Descriptor{Pack: "acme"}
	base := protocol.Action{ID: "a", Member: "app", Kind: "acme:step", Key: protocol.KeyMaterial{Version: "1"},
		Run: protocol.Run{Worker: &protocol.WorkerRun{Pool: "p"}}}
	cases := []struct {
		login protocol.LoginRef
		exec  bool
		want  string
	}{
		{protocol.LoginRef{Realm: "corp", URL: "https://maven.corp.example/r"}, false, ""},
		{protocol.LoginRef{URL: "https://maven.corp.example/r"}, false, "names no realm"},
		{protocol.LoginRef{Realm: "corp", URL: "ftp://maven.corp.example/r"}, false, "not an http(s) URL"},
		{protocol.LoginRef{Realm: "corp", URL: "https://u:fake-pw@maven.corp.example/r"}, false, "user information"},
		{protocol.LoginRef{Realm: "corp", URL: "https://maven.corp.example/r"}, true, "only a worker execution"},
	}
	for _, c := range cases {
		a := base
		a.Logins = []protocol.LoginRef{c.login}
		if c.exec {
			a.Run = protocol.Run{Exec: &protocol.Exec{Argv: []string{"x"}}}
		}
		problems := strings.Join(ValidateActions(d, []string{"app"}, nil, []protocol.Action{a}), "\n")
		if strings.Contains(problems, "fake-pw") {
			t.Errorf("a problem shows the URL's password: %s", problems)
		}
		if c.want == "" {
			if strings.Contains(problems, "login") {
				t.Errorf("%+v: %s", c.login.Realm, problems)
			}
		} else if !strings.Contains(problems, c.want) {
			t.Errorf("%s: want %q in %s", c.login.Realm, c.want, problems)
		}
	}
}

// The whole channel through jkd: a toy action declares a registry, its worker asks for the login
// while it runs (worker/logins over the worker's own connection) and gets it, and the login is in
// none of what jkd keeps or shows of the run: the plan, the events, the action and output records
// of the cache (keys included). A second run is a cache hit and asks nothing.
func TestLoginsReachTheWorkerThatAskedAndNothingElse(t *testing.T) {
	const secret = "fake-login-secret-71b2c9"
	var asked int
	w := newWS(t, nil, func(_ *ws, cfg *Config) {
		cfg.Login = func(_ context.Context, realm, _ string) (protocol.RegistryLogin, bool, error) {
			asked++
			if realm != "corp" {
				return protocol.RegistryLogin{}, false, nil
			}
			return protocol.RegistryLogin{Scheme: "basic", Username: "ci", Secret: secret}, true, nil
		}
	})
	opt := toypack.Options{Pack: "toy", Log: w.log, InProcess: true}
	if err := w.m.RegisterInProcess(InProcess{
		Pack: "toy",
		Host: func(ctx context.Context, rwc ioRWC) error { return toypack.ServeHost(ctx, rwc, opt) },
		Workers: map[string]Serve{"toyc": func(ctx context.Context, rwc ioRWC) error {
			return toypack.ServeWorker(ctx, rwc, opt)
		}},
	}); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "logins.txt")
	table := fmt.Sprintf(`{"logins":[{"realm":"corp","url":"https://maven.corp.example/r"},{"realm":"open","url":"https://open.example/m2"}],"loginsOut":%q}`, out)
	lib := w.member("lib", "toy", table, map[string]string{"src/a.txt": "pub x\n"})
	p := w.plan(lib)
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "corp basic ci "+secret+" false" {
		t.Fatalf("the worker got %q", got)
	}
	// What jkd keeps and shows of the run.
	planJSON, err := json.Marshal(p.Actions)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(planJSON), secret) || !strings.Contains(string(planJSON), `"logins"`) {
		t.Errorf("the plan holds the login, or no logins: %s", planJSON)
	}
	events, _ := json.Marshal(w.events)
	if strings.Contains(string(events), secret) {
		t.Errorf("an event holds the login")
	}
	n := 0
	_ = filepath.WalkDir(filepath.Join(w.root, ".cache"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		n++
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), secret) {
			t.Errorf("the cache file %s holds the login", path)
		}
		return nil
	})
	if n == 0 {
		t.Error("nothing was cached, so nothing was checked")
	}
	for _, f := range []string{w.log} {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), secret) {
			t.Errorf("%s holds the login", f)
		}
	}
	// A cache hit runs nothing and asks for nothing.
	before := asked
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("second run: %+v", r.Nodes)
	}
	if asked != before {
		t.Errorf("a cache hit asked for logins")
	}
}
