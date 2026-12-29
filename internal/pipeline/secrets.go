package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Secrets implements daemon.Config.Secrets: what the job's workspace declares secret, as it is
// loaded at submit (declaredSecrets). The run adds what it learns of the workspace later: a manifest
// edited while it waited, a project a member includes. A job in no workspace has none.
func (p *Pipeline) Secrets(j *daemon.Job) *secrets.Set {
	set := p.cfg.Held.Part()
	set.Add(netproxy.Logins(j.Request.Env))
	set.Add(requestLogins(j.Request.Build), nil)
	if !isPlannable(j.Verb) && j.Verb != protocol.VerbDev {
		return set
	}
	if e, _, err := p.workspace(j.Dir); err == nil {
		if w, _ := e.current(); w != nil {
			set.Add(p.declaredSecrets(w, j.Given, newJobEnv(j.Request.Env, p.cfg.Env()).lookup))
		}
	}
	return set
}

// requestLogins is what is secret of the logins in the URLs and the names of images a job was asked with.
func requestLogins(b *protocol.BuildRequest) (out []string) {
	if b == nil {
		return nil
	}
	if b.Publish != nil {
		out = append(out, secrets.GivenLogins(b.Publish.Repository)...)
	}
	if b.Image != nil {
		out = append(out, secrets.ImageLogins(b.Image.Registry)...)
		out = append(out, secrets.ImageLogins(b.Image.Tag)...)
	}
	if b.Audit != nil {
		out = append(out, secrets.GivenLogins(b.Audit.Source)...)
	}
	return out
}

// questionSecrets carries on ctx what w declares secret, for a question asked outside a job with the
// client's environment env in dir: the packs' answers that hold a value of it are kept in memory only, as
// a job's are. grow adds what a workspace it widens to declares.
func (p *Pipeline) questionSecrets(ctx context.Context, w *workspace.Workspace, dir string, env map[string]string) (_ context.Context, grow func(*workspace.Workspace)) {
	set, lookup := p.cfg.Held.Part(), newJobEnv(env, p.cfg.Env()).lookup
	grow = func(w *workspace.Workspace) { set.Add(p.declaredSecrets(w, dir, lookup)) }
	grow(w)
	set.Add(netproxy.Logins(env))
	return pack.WithSecrets(ctx, set), grow
}

// declaredSecrets is what w declares secret (internal/secrets) against a job's environment, in the
// .env files and the jk.toml files of its root, of every member and of the root of every included
// project.
//
// values are those of the names a .env file declares, of the [env] require and optional names that
// read as credentials, and what the jk.toml's settings take from the environment as one, whatever
// table they stand in (workspace.Manifest.EnvUses). A value that is a directory of the workspace,
// the home, jk's home or a directory above one of them is not one: every path the job says would
// read as masked. given is the job's directory as its client spelled it, "" when there is none: the
// workspace's are known by that spelling too.
//
// vars are the variables a credential is taken from, set or not and however short what they hold:
// the names the .env files declare, and those the settings take as one (secrets.CredentialVars).
// One whose own name reads as a credential need not be there.
func (p *Pipeline) declaredSecrets(w *workspace.Workspace, given string, lookup func(string) (string, bool)) (values, vars []string) {
	var dirs, forwarded, expanded []string
	seen := map[string]bool{}
	// add takes in the project at dir, whose settings read the .env files there and in roots.
	add := func(dir string, m *workspace.Manifest, roots ...string) {
		if seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
		for name := range secrets.ReadDotEnv(filepath.Join(dir, ".env")) {
			vars = append(vars, name)
		}
		if m == nil {
			return
		}
		expanded = append(expanded, m.Logins()...)
		refs, names := m.EnvUses()
		forwarded = append(forwarded, names...)
		vars = append(vars, secrets.CredentialVars(refs)...)
		if len(refs) > 0 {
			expanded = append(expanded, secrets.Expanded(refs, withDotEnv(lookup, append([]string{dir}, roots...)...))...)
		}
		if m.Env == nil {
			return
		}
		for _, en := range slices.Concat(m.Env.Require, m.Env.Optional) {
			forwarded = append(forwarded, en.Value)
		}
	}
	add(w.Root, w.Manifest)
	for _, m := range w.Members() {
		if from := m.From; from != nil {
			add(from.Root, from.Manifest, w.Root)
			add(m.Dir, m.Manifest, from.Root, w.Root)
		} else {
			add(m.Dir, m.Manifest, w.Root)
		}
	}
	places := append(slices.Clone(dirs), p.cfg.Home)
	if given != "" {
		places = append(places, given)
		under := osfile.RealPath(given) + string(filepath.Separator)
		for _, d := range dirs {
			if rel, ok := strings.CutPrefix(d, under); ok {
				places = append(places, filepath.Join(given, rel))
			}
		}
	}
	for _, name := range []string{"HOME", "USERPROFILE", "JK_HOME"} {
		if v, ok := lookup(name); ok {
			places = append(places, v)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		places = append(places, home)
	}
	return secrets.OutsidePaths(append(secrets.Declared(dirs, forwarded, lookup), expanded...), places...), vars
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
