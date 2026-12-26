package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// logins finds the login a registry request needs, for everything jkd sends to a registry: a
// document (fetch/get), an upload (fetch/put), a package file a job or the background fetches, and
// the login a step is handed (worker/logins). jkd's store first; the pack whose request it is when
// the store holds none. A login the store holds and cannot be used (unreadable, open to others,
// in a keychain) is an error with its remedy, and nothing else is sent in its place: another login
// would hide the file to fix.
type logins struct {
	store creds.Store
	asker *credsAsker // nil: the store alone
	log   *slog.Logger
}

// loginsOf is the login lookup of the workspace whose packs mgr runs.
func (p *Pipeline) loginsOf(mgr *pack.Manager) logins {
	return logins{store: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, asker: newCredsAsker(mgr), log: p.log}
}

// find is the login for a request to rawURL under realm: ok false when there is none, with err
// when one may exist and could not be read. Neither holds a secret.
func (l logins) find(ctx context.Context, realm, rawURL string) (creds.Credential, bool, error) {
	cred, ok, err := l.store.Lookup(realm, rawURL)
	if !ok && err == nil {
		cred, ok, err = l.asker.ask(ctx, realm, rawURL)
	}
	if err != nil && l.log != nil && ctx.Err() == nil {
		l.log.Warn("registry credential not used", "realm", realm, "err", err)
	}
	return cred, ok, err
}

// credsAsker is the second half of jkd's credential path: when its own store holds no login for a
// request, the pack whose request it is (pack.PackOf) is asked (creds/lookup), with the job's
// environment when known (pack.JobEnvOf). An answer, or the lack of one, is kept for a short
// while per pack, realm, origin and environment, so a solve's hundreds of requests ask once; it
// is held in memory only, never written, and never put in a log line or an error. A lookup that
// failed is not an answer: it is the request's error, and the next request asks again.
type credsAsker struct {
	lookup func(ctx context.Context, pack string, p protocol.CredsLookupParams) (protocol.CredsLookupResult, error)
	ttl    time.Duration
	now    func() time.Time
	mu     sync.Mutex
	known  map[string]askedLogin
}

type askedLogin struct {
	cred creds.Credential
	ok   bool
	at   time.Time
}

func newCredsAsker(mgr *pack.Manager) *credsAsker {
	return &credsAsker{lookup: mgr.LookupCreds, ttl: time.Minute, now: time.Now, known: map[string]askedLogin{}}
}

// ask is the pack's login for a request to rawURL under realm, or ok false; err is why it could not
// say.
func (a *credsAsker) ask(ctx context.Context, realm, rawURL string) (creds.Credential, bool, error) {
	if a == nil {
		return creds.Credential{}, false, nil
	}
	name := pack.PackOf(ctx)
	u, err := url.Parse(rawURL)
	if name == "" || err != nil || u.Host == "" {
		return creds.Credential{}, false, nil
	}
	env := pack.JobEnvOf(ctx)
	key := strings.Join([]string{name, realm, webreq.Origin(u), envKey(env)}, "\x00")
	a.mu.Lock()
	k, hit := a.known[key]
	a.mu.Unlock()
	if hit && a.now().Sub(k.at) < a.ttl {
		return k.cred, k.ok, nil
	}
	r, err := a.lookup(ctx, name, protocol.CredsLookupParams{Realm: realm, URL: rawURL, Env: env})
	if err != nil {
		return creds.Credential{}, false, fmt.Errorf("pack %s could not look up the login for %s: %w", name, webreq.Origin(u), err)
	}
	var got askedLogin
	if r.Scheme != "" {
		c, err := creds.FromLogin(creds.Login{Username: r.Username, Secret: r.Secret})
		if err != nil {
			return creds.Credential{}, false, fmt.Errorf("pack %s's login for %s: %w", name, webreq.Origin(u), err)
		}
		got = askedLogin{cred: c, ok: true}
	}
	got.at = a.now()
	a.mu.Lock()
	a.known[key] = got
	a.mu.Unlock()
	return got.cred, got.ok, nil
}

// envKey tells environments apart without keeping their values in the key: the variables a
// login may be named by change the answer.
func envKey(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "\x00" + env[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
