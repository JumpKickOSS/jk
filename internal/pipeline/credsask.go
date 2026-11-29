package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// credsAsker is the second half of jkd's credential path: when its own store holds no login for a
// request, the pack whose request it is (pack.PackOf) is asked (creds/lookup), with the job's
// environment when known (pack.JobEnvOf). An answer, or the lack of one, is kept for a short
// while per pack, realm, origin and environment, so a solve's hundreds of requests ask once; it
// is held in memory only, never written, and never put in a log line or an error.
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

// ask is the pack's login for a request to rawURL under realm, or ok false.
func (a *credsAsker) ask(ctx context.Context, realm, rawURL string) (creds.Credential, bool) {
	if a == nil {
		return creds.Credential{}, false
	}
	name := pack.PackOf(ctx)
	u, err := url.Parse(rawURL)
	if name == "" || err != nil || u.Host == "" {
		return creds.Credential{}, false
	}
	env := pack.JobEnvOf(ctx)
	key := strings.Join([]string{name, realm, strings.ToLower(u.Scheme + "://" + u.Host), envKey(env)}, "\x00")
	a.mu.Lock()
	k, hit := a.known[key]
	a.mu.Unlock()
	if hit && a.now().Sub(k.at) < a.ttl {
		return k.cred, k.ok
	}
	var got askedLogin
	r, err := a.lookup(ctx, name, protocol.CredsLookupParams{Realm: realm, URL: rawURL, Env: env})
	if err == nil && r.Scheme != "" {
		if c, cerr := creds.FromLogin(creds.Login{Username: r.Username, Secret: r.Secret}); cerr == nil {
			got = askedLogin{cred: c, ok: true}
		}
	}
	if err != nil && ctx.Err() != nil {
		return creds.Credential{}, false // cancelled: nothing learned
	}
	got.at = a.now()
	a.mu.Lock()
	a.known[key] = got
	a.mu.Unlock()
	return got.cred, got.ok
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
