package pipeline

import (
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
	"jumpkick.build/jk/protocol"
)

// The remote cache, as the reference engine configures it: only from the user's settings, never a
// project's committed jk.toml. JK_CACHE_REMOTE, else [cache] remote in <home>/config.toml, names
// the service (off, false or blank: none); JK_CACHE_REMOTE_WRITE, else [cache] remote-write, says
// whether this machine uploads, by default only where CI itself is set (ci.Declared), and never for a pull or merge request.
// The credential is the service host's login in jkd's store (<home>/creds/host/<host>), else
// JK_CACHE_REMOTE_TOKEN as a bearer token. The team's key seed (action.EnvSeal) is
// JK_CACHE_KEY_SEED, else the file [cache] key-seed-file names (off: none, not even the one the
// service issues); unset, the service's issued seed is taken.

// RemoteSettings is the remote tier as configured.
type RemoteSettings struct {
	URL   string
	Write bool
	// From says where the URL came from (env, config.toml).
	From string
	// KeySeed is the team's key seed (nil: the service's issued one, unless SeedOff); never printed.
	KeySeed []byte
	SeedOff bool
	// SeedFrom says where the seed came from, for messages.
	SeedFrom string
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
	// Writing to a shared cache is doing more: only a declared CI (the CI variable itself), never
	// a CI's own variable a developer may export for another tool.
	s.Write = ci.Declared(getenv)
	if file.Cache.RemoteWrite != nil {
		s.Write = *file.Cache.RemoteWrite
	}
	if v := strings.TrimSpace(getenv("JK_CACHE_REMOTE_WRITE")); v != "" {
		s.Write = truthy(v)
	}
	if pullRequest(getenv) {
		s.Write = false
	}
	seed, from := strings.TrimSpace(getenv("JK_CACHE_KEY_SEED")), "JK_CACHE_KEY_SEED"
	if seed == "" && strings.TrimSpace(file.Cache.KeySeedFile) != "" {
		from = "config.toml [cache] key-seed-file"
		b, err := os.ReadFile(strings.TrimSpace(file.Cache.KeySeedFile))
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

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// pullRequest reports a CI run for a pull or merge request: such a run reads and never writes.
func pullRequest(getenv func(string) string) bool {
	if strings.HasPrefix(getenv("GITHUB_EVENT_NAME"), "pull_request") || getenv("CI_PIPELINE_SOURCE") == "merge_request_event" ||
		getenv("CI_MERGE_REQUEST_SOURCE_BRANCH_NAME") != "" || getenv("CIRCLE_PULL_REQUEST") != "" {
		return true
	}
	v := getenv("BUILDKITE_PULL_REQUEST")
	return v != "" && v != "false"
}

// remoteOptions are the action cache's options for the configured remote tier: the backend and
// its uploads (the step kinds of every pack's namespaces may leave the machine).
func remoteOptions(home, version string, descs []protocol.Descriptor, log *slog.Logger, getenv func(string) string) []action.Option {
	s, err := ReadRemote(home, getenv)
	if err != nil {
		log.Warn("remote cache settings", "err", err)
	}
	if s.URL == "" {
		return nil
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
	b, err := httpcache.New(httpcache.Config{URL: s.URL, Write: s.Write, Authorization: auth, Version: version,
		Log: func(m string) { log.Warn(m) }})
	if err != nil {
		log.Warn("remote cache off", "from", s.From, "err", err)
		return nil
	}
	known := action.Namespaces{}
	for _, d := range descs {
		for _, k := range d.StepKinds {
			if ns, _, ok := strings.Cut(k.Kind, ":"); ok {
				known[ns] = true
			}
		}
	}
	log.Info("remote cache", "host", b.Name(), "write", s.Write, "from", s.From, "namespaces", len(known))
	return []action.Option{action.WithRemote(b), action.WithUploads(known), action.WithKeySeed(s.KeySeed, s.SeedOff)}
}
