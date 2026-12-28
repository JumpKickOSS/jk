package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/protocol"
)

// The remote cache, as the reference engine configures it: only from the user's settings, never a
// project's committed jk.toml. JK_CACHE_REMOTE, else [cache] remote in <home>/config.toml, names
// the service (off, false or blank: none). Whether a job's results upload is the job's own
// (RemoteSettings.Uploads): JK_CACHE_REMOTE_WRITE, else [cache] remote-write, else only on a real
// CI (ci.Hosted: the own variable of a CI whose pull requests jk can tell, never CI alone, which a
// coding agent's verification build sets on a laptop), and never for a pull or merge request
// (ci.PullRequest, over everything). The job's variables are read from its client's environment
// alone, jkd's only for a job that carries none (lookupFor); a job jkd starts by itself never
// uploads. The
// credential is the service host's login in jkd's store (<home>/creds/host/<host>), else
// JK_CACHE_REMOTE_TOKEN as a bearer token. The team's key seed (action.EnvSeal) is
// JK_CACHE_KEY_SEED, else the file [cache] key-seed-file names (off: none, not even the one the
// service issues); unset, the service's issued seed is taken. All of it is read for each job, the
// variables from its client's environment alone (lookupFor), so two shells may name two services to
// one daemon, and none outlives its command: jobCache keeps a view of the action cache per service,
// credential, seed and proxies.

// RemoteSettings is the remote tier as configured.
type RemoteSettings struct {
	URL string
	// FileWrite is [cache] remote-write in config.toml (nil: not set).
	FileWrite *bool
	// From says where the URL came from (env, config.toml).
	From string
	// KeySeed is the team's key seed (nil: the service's issued one, unless SeedOff); never printed.
	KeySeed []byte
	SeedOff bool
	// SeedFrom says where the seed came from, for messages.
	SeedFrom string
}

// Uploads reports whether a job whose variables env reads (its client's, else jkd's own) uploads
// what it stores to the remote cache.
func (s RemoteSettings) Uploads(env func(string) string) bool {
	up, _ := s.uploads(env)
	return up
}

// uploads is Uploads, and the name of the CI variable (ci.Detect's) when it is off only because
// that variable does not turn uploads on: CI set by hand, a coding agent's verification build.
func (s RemoteSettings) uploads(env func(string) string) (up bool, bareCI string) {
	if s.URL == "" || ci.PullRequest(env) {
		return false, ""
	}
	if v := strings.TrimSpace(env("JK_CACHE_REMOTE_WRITE")); v != "" {
		return truthy(v), ""
	}
	if s.FileWrite != nil {
		return *s.FileWrite, ""
	}
	// Writing to a shared cache is doing more: only on a real CI's evidence.
	if _, on := ci.Hosted(env); on {
		return true, ""
	}
	return false, ci.Name(env)
}

// UploadsNote is the info fact of a job under a CI no known CI's own variable backs (CI set by
// hand: a coding agent's verification build), with a remote cache and no upload setting: this
// machine does not upload, and what turns it on. "" otherwise.
func (s RemoteSettings) UploadsNote(env func(string) string) string {
	if _, cause := s.uploads(env); cause != "" {
		return "remote cache: this build does not upload: " + cause + " alone does not turn uploads on; " +
			"JK_CACHE_REMOTE_WRITE=1 or [cache] remote-write = true does"
	}
	return ""
}

// ReadRemote reads the remote cache's settings.
func ReadRemote(home string, getenv func(string) string) (RemoteSettings, error) {
	var file struct {
		Cache struct {
			Remote      string `toml:"remote"`
			RemoteWrite *bool  `toml:"remote-write"`
			KeySeedFile string `toml:"key-seed-file"`
		} `toml:"cache"`
	}
	var fileErr error
	if b, err := os.ReadFile(filepath.Join(home, "config.toml")); err == nil {
		if err := toml.Unmarshal(b, &file); err != nil {
			fileErr = fmt.Errorf("config.toml: %v", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		fileErr = err
	}
	s := RemoteSettings{URL: strings.TrimSpace(getenv("JK_CACHE_REMOTE")), From: "JK_CACHE_REMOTE"}
	if s.URL == "" {
		s.URL, s.From = strings.TrimSpace(file.Cache.Remote), "config.toml [cache] remote"
	}
	switch strings.ToLower(s.URL) {
	case "", "off", "false", "none", "0":
		return RemoteSettings{}, fileErr
	}
	s.FileWrite = file.Cache.RemoteWrite
	seed, from := strings.TrimSpace(getenv("JK_CACHE_KEY_SEED")), "JK_CACHE_KEY_SEED"
	if path := strings.TrimSpace(file.Cache.KeySeedFile); seed == "" && path != "" {
		from = "config.toml [cache] key-seed-file"
		if err := creds.OwnerOnly(path); err != nil {
			// Still the team's seed: said, and used.
			fileErr = errors.Join(fileErr, fmt.Errorf("%s: %s is %w", from, path, err))
		}
		b, err := os.ReadFile(path)
		if err != nil {
			// No seed this machine was told to use: none at all, rather than one other machines lack.
			s.SeedOff, s.SeedFrom = true, from
			return s, errors.Join(fileErr, fmt.Errorf("%s: the file it names cannot be read; results keyed on variables' values stay on this host", from))
		}
		seed = strings.TrimSpace(string(b))
	}
	switch {
	case seed == "":
	case strings.EqualFold(seed, "off") || strings.EqualFold(seed, "false"):
		s.SeedOff, s.SeedFrom = true, from
	case len(seed) < action.MinSeedChars:
		s.SeedOff, s.SeedFrom = true, from
		return s, errors.Join(fileErr, fmt.Errorf("%s: a key seed needs at least %d characters; results keyed on variables' values stay on this host", from, action.MinSeedChars))
	default:
		s.KeySeed, s.SeedFrom = []byte(seed), from
	}
	return s, fileErr
}

// jobRemote is the job's action cache on ctx (jobCacheOf) with its upload decision
// (action.Uploading), and the info note saying why it does not upload under a CI that does not turn
// uploads on ("" for none). A job jkd starts by itself (protocol.TriggerJkd: no client asked; its
// environment is the last asker's) never uploads and says nothing.
func (p *Pipeline) jobRemote(ctx context.Context, job *daemon.Job) (context.Context, string) {
	lookup := p.lookupFor(job.Request.Env)
	env := func(k string) string { v, _ := lookup(k); return v }
	cache, s := p.jobCache(job.Request.Env, env)
	ctx = context.WithValue(ctx, jobCacheKey{}, cache)
	if job.Request.Trigger == protocol.TriggerJkd {
		return action.Uploading(ctx, false), ""
	}
	return action.Uploading(ctx, s.Uploads(env)), s.UploadsNote(env)
}

// RemoteCode is the warning that uploads to the remote cache fail.
const RemoteCode = "core:remote-cache"

// sayUploads tells ctx's job, when it is one that uploads, that the uploads to its remote cache fail:
// they run behind the builds, so the job that learns of it is often the one after.
func sayUploads(ctx context.Context, emit func(protocol.JobEvent)) {
	c := jobCacheOf(ctx)
	if !c.Uploading(ctx) {
		return
	}
	if say := c.UploadTrouble(); say != "" {
		emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: RemoteCode, Message: say}})
	}
}

type jobCacheKey struct{}

// jobCacheOf is the action cache with the remote tier of ctx's job (jobRemote); nil for none.
func jobCacheOf(ctx context.Context) *action.Cache {
	c, _ := ctx.Value(jobCacheKey{}).(*action.Cache)
	return c
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// remoteKey is all that tells one remote tier from another. It is kept in memory alone: it holds the
// credential, the seed and what the proxies' URLs hold.
type remoteKey struct {
	url, auth, seed, proxies string
	seedOff                  bool
}

// remoteTiers are the views of the action cache the jobs' remote tiers gave.
type remoteTiers struct {
	known action.Namespaces // the step kinds that may leave the machine: every pack's

	mu   sync.Mutex
	by   map[remoteKey]*remoteTier
	said map[string]bool // what was logged of settings that do not hold
}

type remoteTier struct {
	cache *action.Cache // nil: the service is refused
	used  time.Time
}

// maxTiers is how many views are kept: more only where jobs bring a credential of their own each (a
// CI's), and then the least recently used that uploads nothing goes.
const maxTiers = 8

func newRemoteTiers(descs []protocol.Descriptor) *remoteTiers {
	t := &remoteTiers{known: action.Namespaces{}, by: map[remoteKey]*remoteTier{}, said: map[string]bool{}}
	for _, d := range descs {
		for _, k := range d.StepKinds {
			if ns, _, ok := strings.Cut(k.Kind, ":"); ok {
				t.known[ns] = true
			}
		}
	}
	return t
}

// flush waits until the uploads of every tier have been tried, or ctx ends.
func (t *remoteTiers) flush(ctx context.Context) {
	t.mu.Lock()
	tiers := slices.Collect(maps.Values(t.by))
	t.mu.Unlock()
	for _, r := range tiers {
		if r.cache != nil {
			_ = r.cache.FlushUploads(ctx)
		}
	}
}

// warnRemote logs what is wrong with a job's settings, once each while jkd runs: jobs repeat them.
func (p *Pipeline) warnRemote(msg string, args ...any) {
	key := fmt.Sprint(append([]any{msg}, args...)...)
	p.tiers.mu.Lock()
	told := p.tiers.said[key]
	if len(p.tiers.said) < 256 {
		p.tiers.said[key] = true
	}
	p.tiers.mu.Unlock()
	if !told {
		p.log.Warn(msg, args...)
	}
}

// jobCache is the action cache of a job whose client sent environ (nil: none) and whose variables
// env reads, with the remote tier they and the home's config.toml name now, and the settings.
func (p *Pipeline) jobCache(environ map[string]string, env func(string) string) (*action.Cache, RemoteSettings) {
	s, err := ReadRemote(p.cfg.Home, env)
	if err != nil {
		p.warnRemote("remote cache settings", "err", err)
	}
	if s.URL == "" {
		return p.cache, s
	}
	auth := ""
	if c, ok, err := (creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}).Lookup("", s.URL); ok {
		auth = c.Authorization()
	} else if err != nil {
		p.warnRemote("remote cache credential", "err", err)
	}
	if auth == "" {
		if tok := strings.TrimSpace(env("JK_CACHE_REMOTE_TOKEN")); tok != "" {
			auth = "Bearer " + tok
		}
	}
	proxies := netproxy.Asked(netproxy.With(context.Background(), environ))
	spelled, _ := json.Marshal(proxies) // sorted by name
	key := remoteKey{url: s.URL, auth: auth, seed: string(s.KeySeed), seedOff: s.SeedOff, proxies: string(spelled)}
	t := p.tiers
	t.mu.Lock()
	r := t.by[key]
	if r != nil {
		r.used = time.Now()
	}
	t.mu.Unlock()
	if r == nil {
		// The backend may write: whether a store uploads is its job's (action.Uploading).
		b, err := httpcache.New(httpcache.Config{URL: s.URL, Write: true, Authorization: auth, Version: p.cfg.Version,
			Proxies: proxies, Log: func(m string) { p.log.Warn(m) }})
		r = &remoteTier{used: time.Now()}
		if err != nil {
			p.warnRemote("remote cache off", "from", s.From, "err", err)
		} else {
			p.log.Info("remote cache", "host", b.Name(), "from", s.From, "namespaces", len(t.known))
			r.cache = p.cache.Sharing(action.WithRemote(b), action.WithUploads(t.known), action.WithKeySeed(s.KeySeed, s.SeedOff))
		}
		r = t.keep(key, r)
	}
	if r.cache == nil {
		return p.cache, RemoteSettings{}
	}
	return r.cache, s
}

// keep files r under key, unless another job filed one first, and lets the views past maxTiers go.
func (t *remoteTiers) keep(key remoteKey, r *remoteTier) *remoteTier {
	t.mu.Lock()
	defer t.mu.Unlock()
	if was := t.by[key]; was != nil {
		return was
	}
	t.by[key] = r
	for len(t.by) > maxTiers {
		var oldest *remoteTier
		var at remoteKey
		for k, v := range t.by {
			if v != r && (v.cache == nil || !v.cache.Uploads()) && (oldest == nil || v.used.Before(oldest.used)) {
				oldest, at = v, k
			}
		}
		if oldest == nil {
			break // each still uploads: the next job's keep lets them go
		}
		delete(t.by, at)
	}
	return r
}
