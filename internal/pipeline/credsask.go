package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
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

// downloadLogin is the login lookup of a toolchain's download (toolchain.InstallOptions.Login) whose
// catalog the pack host serves: jkd's store, then that pack's creds/lookup.
func (p *Pipeline) downloadLogin(host func() (*pack.Host, error)) func(ctx context.Context, realm, rawURL string) (string, error) {
	return func(ctx context.Context, realm, rawURL string) (string, error) {
		h, err := host()
		if err != nil {
			return "", err
		}
		return p.loginFrom(ctx, h, realm, rawURL)
	}
}

// catalogPack is what loginFrom asks of a *pack.Host.
type catalogPack interface {
	Name() string
	Describe(ctx context.Context) (protocol.Descriptor, error)
	Call(ctx context.Context, method string, params, result any) error
}

// loginFrom is the Authorization header for a request to rawURL under realm: jkd's store's login,
// else h's; "" when neither holds one.
func (p *Pipeline) loginFrom(ctx context.Context, h catalogPack, realm, rawURL string) (string, error) {
	asker := &credsAsker{ttl: time.Minute, now: time.Now, known: map[string]askedLogin{},
		lookup: func(ctx context.Context, _ string, q protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
			var r protocol.CredsLookupResult
			desc, err := h.Describe(ctx)
			if err == nil && slices.Contains(desc.Methods, "creds/lookup") {
				err = h.Call(ctx, "creds/lookup", q, &r)
			}
			return r, err
		}}
	l := logins{store: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, asker: asker, log: p.log}
	cred, ok, err := l.find(pack.WithPack(ctx, h.Name()), realm, rawURL)
	if !ok {
		return "", err
	}
	return cred.Authorization(), nil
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
	renew  sync.Mutex // one renewal at a time: a solve's requests are refused together
}

type askedLogin struct {
	cred creds.Credential
	ok   bool
	at   time.Time
	// unsent is, of an answer without a login, the one the pack found and did not send, and why.
	unsent string
	// renewed: a registry refused the answer before this one, so this one's refusal is final.
	renewed bool
}

func newCredsAsker(mgr *pack.Manager) *credsAsker {
	return &credsAsker{lookup: mgr.LookupCreds, ttl: time.Minute, now: time.Now, known: map[string]askedLogin{}}
}

// noLoginFor is how long the lack of a login is kept: through a solve's burst of requests, and not until
// the next command of someone who has just written one into the file the pack reads it from.
const noLoginFor = 5 * time.Second

// ask is the pack's login for a request to rawURL under realm, or ok false; err is why it could not
// say.
func (a *credsAsker) ask(ctx context.Context, realm, rawURL string) (creds.Credential, bool, error) {
	if a == nil {
		return creds.Credential{}, false, nil
	}
	key, origin := askKey(ctx, realm, rawURL)
	if key == "" {
		return creds.Credential{}, false, nil
	}
	if k, hit := a.fresh(key); hit {
		return k.cred, k.ok, nil
	}
	return a.lookUp(ctx, key, origin, realm, rawURL, false)
}

// unsent is the login the pack found for a request to rawURL and did not answer ask with, as it says
// it; "" for none.
func (a *credsAsker) unsent(ctx context.Context, realm, rawURL string) string {
	if a == nil {
		return ""
	}
	key, _ := askKey(ctx, realm, rawURL)
	k, _ := a.fresh(key)
	return k.unsent
}

// again is another login for a request to rawURL that a registry refused with cred: what the pack
// answers when told so (a helper's token that expired is printed anew), ok false when it has no
// other. Each login is renewed once in its short life, so a helper that is always refused is not
// run for every request of a solve.
func (a *credsAsker) again(ctx context.Context, realm, rawURL string, refused creds.Credential) (creds.Credential, bool) {
	if a == nil {
		return creds.Credential{}, false
	}
	key, origin := askKey(ctx, realm, rawURL)
	if key == "" {
		return creds.Credential{}, false
	}
	a.renew.Lock()
	defer a.renew.Unlock()
	k, hit := a.fresh(key)
	if hit && k.ok && k.cred != refused {
		return k.cred, true // another request had it renewed
	}
	if !hit || !k.ok || k.renewed {
		return creds.Credential{}, false // not the pack's answer, or renewed already
	}
	cred, ok, err := a.lookUp(ctx, key, origin, realm, rawURL, true)
	return cred, ok && err == nil && cred != refused
}

// askKey is what an answer is kept under, with the origin it is for: "" for a request no pack sent.
func askKey(ctx context.Context, realm, rawURL string) (key, origin string) {
	name := pack.PackOf(ctx)
	u, err := url.Parse(rawURL)
	if name == "" || err != nil || u.Host == "" {
		return "", ""
	}
	origin = webreq.Origin(u)
	return strings.Join([]string{name, realm, origin, envKey(pack.JobEnvOf(ctx))}, "\x00"), origin
}

func (a *credsAsker) fresh(key string) (askedLogin, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	k, hit := a.known[key]
	ttl := a.ttl
	if !k.ok {
		ttl = min(ttl, noLoginFor)
	}
	return k, hit && a.now().Sub(k.at) < ttl
}

func (a *credsAsker) lookUp(ctx context.Context, key, origin, realm, rawURL string, refused bool) (creds.Credential, bool, error) {
	name := pack.PackOf(ctx)
	r, err := a.lookup(ctx, name, protocol.CredsLookupParams{Realm: realm, URL: rawURL, Env: pack.JobEnvOf(ctx), Refused: refused})
	if err != nil {
		return creds.Credential{}, false, fmt.Errorf("pack %s could not look up the login for %s: %w", name, origin, err)
	}
	got := askedLogin{renewed: refused, unsent: r.Unsent}
	if r.Scheme != "" {
		c, err := creds.FromLogin(creds.Login{Username: r.Username, Secret: r.Secret})
		if err != nil {
			return creds.Credential{}, false, fmt.Errorf("pack %s's login for %s: %w", name, origin, err)
		}
		got.cred, got.ok = c, true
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
