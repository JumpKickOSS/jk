package pipeline

import (
	"path/filepath"
	"slices"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Secrets implements daemon.Config.Secrets: the values the job's workspace declares secret
// (internal/secrets), read against the job's environment. They are the .env files of the
// workspace root and of every member, and the [env] require and optional names of the root's and
// the members' jk.toml that read as credentials, and what the settings of those jk.toml take from
// the environment as one, whatever table they stand in (workspace.Manifest.EnvUses). A job in no
// workspace has none.
func (p *Pipeline) Secrets(j *daemon.Job) []string {
	if !isPlannable(j.Verb) && j.Verb != protocol.VerbDev {
		return nil
	}
	e, _, err := p.workspace(j.Dir)
	if err != nil {
		return nil
	}
	w, _ := e.current()
	if w == nil {
		return nil
	}
	dirs := []string{w.Root}
	env := newJobEnv(j.Request.Env, p.cfg.Env())
	var forwarded, expanded []string
	add := func(m *workspace.Manifest) {
		if m == nil {
			return
		}
		refs, names := m.EnvUses()
		forwarded = append(forwarded, names...)
		if len(refs) > 0 {
			expanded = append(expanded, secrets.Expanded(refs, withDotEnv(env.lookup, m.Dir, w.Root))...)
		}
		if m.Env == nil {
			return
		}
		for _, en := range slices.Concat(m.Env.Require, m.Env.Optional) {
			forwarded = append(forwarded, en.Value)
		}
	}
	add(w.Manifest)
	for _, m := range w.Members() {
		if !slices.Contains(dirs, m.Dir) {
			dirs = append(dirs, m.Dir)
		}
		if m.Manifest != w.Manifest {
			add(m.Manifest)
		}
	}
	return append(secrets.Declared(dirs, forwarded, env.lookup), expanded...)
}

// withDotEnv is lookup, then the .env file of each of dirs in turn: the environment a manifest's
// ${NAME} is read from.
func withDotEnv(lookup func(string) (string, bool), dirs ...string) func(string) (string, bool) {
	files := make([]map[string]string, len(dirs))
	for i, d := range dirs {
		files[i] = secrets.ReadDotEnv(filepath.Join(d, ".env"))
	}
	return func(name string) (string, bool) {
		if v, ok := lookup(name); ok {
			return v, true
		}
		for _, f := range files {
			if v, ok := f[name]; ok {
				return v, true
			}
		}
		return "", false
	}
}
