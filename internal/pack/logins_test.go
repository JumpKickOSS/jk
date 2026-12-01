package pack

import (
	"context"
	"fmt"
	"strings"
	"testing"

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
	m := &Manager{cfg: Config{Login: func(ctx context.Context, realm, url string) (protocol.RegistryLogin, bool) {
		calls = append(calls, asked{realm, url, PackOf(ctx), JobEnvOf(ctx)["JK_REPO_CORP_PASSWORD"]})
		if realm == "none" {
			return protocol.RegistryLogin{}, false
		}
		return protocol.RegistryLogin{Scheme: "basic", Username: "ci", Secret: secret}, true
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
