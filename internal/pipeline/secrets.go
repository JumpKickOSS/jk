package pipeline

import (
	"slices"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Secrets implements daemon.Config.Secrets: the values the job's workspace declares secret
// (internal/secrets), read against the job's environment. They are the .env files of the
// workspace root and of every member, and the [env] require and optional names of the root's and
// the members' jk.toml that read as credentials. A job in no workspace has none.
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
	var forwarded []string
	add := func(m *workspace.Manifest) {
		if m == nil || m.Env == nil {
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
	return secrets.Declared(dirs, forwarded, newJobEnv(j.Request.Env, p.cfg.Env()).lookup)
}
