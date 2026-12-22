package pipeline

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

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

	if _, ok := a.ask(context.Background(), "corp", "https://nexus.example/a.pom"); ok || len(asked) != 0 {
		t.Fatalf("a request no pack sent was asked about: %v", asked)
	}
	c, ok := a.ask(ctx, "corp", "https://nexus.example/a.pom")
	if !ok || !strings.HasPrefix(c.Authorization(), "Basic ") || strings.Contains(c.String(), "made-up") {
		t.Fatalf("basic answer: %v %v", c, ok)
	}
	if asked[0].Env["JK_REPO_CORP_USERNAME"] != "ci-user" || asked[0].URL != "https://nexus.example/a.pom" {
		t.Errorf("asked %+v, want the job's environment and the URL", asked[0])
	}
	// The same origin again, another path: kept.
	if _, ok := a.ask(ctx, "corp", "https://nexus.example/b.jar"); !ok || len(asked) != 1 {
		t.Errorf("second request to the origin asked again: %d asks", len(asked))
	}
	// None is kept too.
	a.ask(ctx, "central", "https://repo.example/x.pom")
	a.ask(ctx, "central", "https://repo.example/y.pom")
	if len(asked) != 2 {
		t.Errorf("a realm with no login was asked %d times, want once", len(asked)-1)
	}
	if c, ok := a.ask(ctx, "npm", "https://npm.example/p"); !ok || c.Authorization() != "Bearer made-up-token" {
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
