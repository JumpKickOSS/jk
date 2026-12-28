package pipeline

import (
	"runtime"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/secrets"
)

// jobEnv is the environment a job's processes run in and its env inputs are keyed on: the one the
// submitting client sent with job/submit (the CLI sends its whole environment, an MCP call the one
// its client sent in Jk-Env: jk mcp's is the agent's), or, for a submit that carries none (HTTP,
// a detached submit, an MCP call without Jk-Env), jkd's minimal environment (Config.Env). The
// key and the process always read the same values: what the client does not send is unset.
type jobEnv struct {
	vars   map[string]string
	fold   bool              // names match case-insensitively (Windows)
	folded map[string]string // upper-cased name -> name, when fold
}

func newJobEnv(vars map[string]string, fallback []string) *jobEnv {
	e := &jobEnv{vars: vars, fold: runtime.GOOS == "windows"}
	if e.vars == nil {
		e.vars = map[string]string{}
		for _, kv := range fallback {
			// A release site is named by the person's own command, never by jkd's environment (packDir).
			if k, v, ok := strings.Cut(kv, "="); ok && k != "" && !strings.EqualFold(k, releasesURLEnv) {
				e.vars[k] = v
			}
		}
	}
	if e.fold {
		e.folded = make(map[string]string, len(e.vars))
		for k := range e.vars {
			e.folded[strings.ToUpper(k)] = k
		}
	}
	return e
}

// withoutSecrets removes from a client's environment what no part of a verb's job may read
// (SECURITY.md, internal/secrets): jkd's own secrets always (the remote cache's token: jkd reads
// its own), and the signing key's passphrase unless the verb publishes. It runs before the job's
// keys read anything, so a key never names what the processes lack. The pack hosts that plan the
// job still see jk's other secrets (a repository's login, which they look up for jkd's fetches);
// the executor takes every one of them out of each build and test process (pack.RunOptions,
// secrets.WithoutOwn), and tests keep the rest of the caller's environment.
func (e *jobEnv) withoutSecrets(verb string) *jobEnv {
	for k := range e.vars {
		if secrets.DaemonOnly(k) || (secrets.PublishOnly(k) && !publishes(verb)) {
			delete(e.vars, k)
			if e.fold {
				delete(e.folded, strings.ToUpper(k))
			}
		}
	}
	return e
}

// publishes reports whether verb's job publishes: its signing steps may read the passphrase.
func publishes(verb string) bool { return verb == "publish" || verb == "release" }

// lookup is os.LookupEnv over the job's environment.
func (e *jobEnv) lookup(name string) (string, bool) {
	if v, ok := e.vars[name]; ok {
		return v, true
	}
	if e.fold {
		if k, ok := e.folded[strings.ToUpper(name)]; ok {
			return e.vars[k], true
		}
	}
	return "", false
}

// environ is the environment as "NAME=value" lines, sorted.
func (e *jobEnv) environ() []string {
	out := make([]string, 0, len(e.vars))
	for k, v := range e.vars {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// sharedEnv is the environment of the processes that serve every job (pack hosts, shared workers):
// the pipeline's base one with no proxy in it, for it would be that of whoever started jkd. Each
// request brings its asker's (netproxy).
func (p *Pipeline) sharedEnv() []string { return netproxy.Without(p.cfg.Env()) }
