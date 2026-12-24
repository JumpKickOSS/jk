package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/protocol"
)

// The remote cache, as the reference engine configures it: only from the user's settings, never a
// project's committed jk.toml. JK_CACHE_REMOTE, else [cache] remote in <home>/config.toml, names
// the service (off, false or blank: none). Whether a job's results upload is the job's own
// (RemoteSettings.Uploads): JK_CACHE_REMOTE_WRITE, else [cache] remote-write, else only on a real
// CI (ci.Hosted: the own variable of a CI whose pull requests jk can tell, never CI alone, which a
// coding agent's verification build sets on a laptop), and never for a pull or merge request
// (ci.PullRequest, over everything). The job's variables are read from its client's environment
// alone, jkd's only for a job that carries none (uploadEnv); a job jkd starts by itself never
// uploads. The
// credential is the service host's login in jkd's store (<home>/creds/host/<host>), else
// JK_CACHE_REMOTE_TOKEN as a bearer token. The team's key seed (action.EnvSeal) is
// JK_CACHE_KEY_SEED, else the file [cache] key-seed-file names (off: none, not even the one the
// service issues); unset, the service's issued seed is taken. The service, the credential and the
// seed are jkd's own (its environment, its home): one per daemon.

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

// uploadEnv is what a job's upload decision reads: its client's environment alone when it
// carries one (every client's job does), so a setting or a CI's variable jkd was started with
// never outlives the command that started it; jkd's own for a job that carries none.
func (p *Pipeline) uploadEnv(env map[string]string) func(string) string {
	if env == nil {
		return p.getenv
	}
	return func(k string) string { return env[k] }
}

// jobUploads is the job's upload decision on ctx (action.Uploading), and the info note saying why
// it does not upload under a CI that does not turn uploads on ("" for none). A job jkd starts by
// itself (protocol.TriggerJkd: no client asked; its environment is the last asker's) never
// uploads and says nothing.
func (p *Pipeline) jobUploads(ctx context.Context, job *daemon.Job) (context.Context, string) {
	if job.Request.Trigger == protocol.TriggerJkd {
		return action.Uploading(ctx, false), ""
	}
	env := p.uploadEnv(job.Request.Env)
	return action.Uploading(ctx, p.remote.Uploads(env)), p.remote.UploadsNote(env)
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// remoteOptions are the action cache's options for the configured remote tier: the backend and
// its uploads (the step kinds of every pack's namespaces may leave the machine), each job's by its
// own answer (action.Uploading; a store under no job's answer uploads nothing); and the settings.
func remoteOptions(home, version string, descs []protocol.Descriptor, log *slog.Logger, getenv func(string) string) ([]action.Option, RemoteSettings) {
	s, err := ReadRemote(home, getenv)
	if err != nil {
		log.Warn("remote cache settings", "err", err)
	}
	if s.URL == "" {
		return nil, s
	}
	auth := ""
	if c, ok, err := (creds.Store{Dir: filepath.Join(home, "creds")}).Lookup("", s.URL); ok {
		auth = c.Authorization()
	} else if err != nil {
		log.Warn("remote cache credential", "err", err)
	}
	if auth == "" {
		if tok := strings.TrimSpace(getenv("JK_CACHE_REMOTE_TOKEN")); tok != "" {
			auth = "Bearer " + tok
		}
	}
	// The backend may write: whether a store uploads is its job's (action.Uploading).
	b, err := httpcache.New(httpcache.Config{URL: s.URL, Write: true, Authorization: auth, Version: version,
		Log: func(m string) { log.Warn(m) }})
	if err != nil {
		log.Warn("remote cache off", "from", s.From, "err", err)
		return nil, RemoteSettings{}
	}
	known := action.Namespaces{}
	for _, d := range descs {
		for _, k := range d.StepKinds {
			if ns, _, ok := strings.Cut(k.Kind, ":"); ok {
				known[ns] = true
			}
		}
	}
	log.Info("remote cache", "host", b.Name(), "from", s.From, "namespaces", len(known))
	return []action.Option{action.WithRemote(b), action.WithUploads(known), action.WithKeySeed(s.KeySeed, s.SeedOff)}, s
}
