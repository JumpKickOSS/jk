package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// The asker's environment
//
// A pack's exact facts depend on the environment its tools run in (build tags and flags, where
// dependencies are found and fetched from, a settings file the home directory locates), so an
// exact pass runs in the environment of whoever the facts are for, as a build runs in its
// client's. A question
// carries its asker's environment on its context ([WithEnv]: jk code sends the client's, an MCP
// call the one its client sent in Jk-Env, a refresh after a build carries the build's); the
// workspace keeps the last one it was given and runs every pass in it, so a question without one
// (HTTP, an MCP client that sent none) takes the facts of the last asker that sent one, and before
// any did, jkd's minimal environment (what Workspace.PackEnv makes of nil). Only the part a pack's
// descriptor asks for reaches the pack (Workspace.PackEnv). The builds jkd starts for the graph
// (the compile a question needs, the tests' background compile) run in the same environment
// ([Service.Env]), so what they compile is what the asker's own build would. The facts stay one
// set per workspace whoever asks: askers whose keyed parts differ, alternating, re-run the passes.
//
// That part's digest is the identity of the pack's exact facts of a member (memberRec.Env,
// persisted: digests, never values), unless the pack answers the identity itself
// (Workspace.EnvIdentity): what its tools resolve the environment to, so askers whose PATH or
// HOME differ while the settings found through them do not share the facts. A question whose
// environment gives another identity drops
// the member's facts from that pack and queues a pass in its environment, so until it lands
// the question is answered from syntactic facts, never from facts read under someone else's
// settings; a pass that lands after the target environment changed is discarded. Two askers
// with different settings alternating on one workspace therefore re-check it each time: one set
// of facts per workspace, the latest asker's. A question without an environment changes nothing:
// after a restart it is answered from the facts on disk, whatever environment they were read in.

// envCtxKey carries the asker's environment on a context.
type envCtxKey struct{}

// WithEnv is ctx carrying the asker's environment (as NAME → value): the exact passes the
// question needs run in it, as far as each pack asks. nil leaves ctx as it is (no environment:
// the workspace's last).
func WithEnv(ctx context.Context, env map[string]string) context.Context {
	if env == nil {
		return ctx
	}
	return context.WithValue(ctx, envCtxKey{}, maps.Clone(env))
}

// envOf is the environment WithEnv put on ctx; nil when none.
func envOf(ctx context.Context) map[string]string {
	env, _ := ctx.Value(envCtxKey{}).(map[string]string)
	return env
}

// envKey is the identity of an environment a pack was handed: sha256 over its sorted
// NAME=value lines.
func envKey(env map[string]string) string {
	names := slices.Sorted(maps.Keys(env))
	h := sha256.New()
	for _, k := range names {
		h.Write([]byte(k + "=" + env[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// packEnv is the part of env (nil: the workspace's default) pack is handed.
func packEnv(w Workspace, pack string, env map[string]string) map[string]string {
	if w.PackEnv == nil {
		return nil
	}
	return w.PackEnv(pack, env)
}

// envIdent is a pack's identity of its facts (id) under the environment whose envKey is raw.
type envIdent struct{ raw, id string }

// identWait bounds how long the identity of a pack's facts is waited for (a go env run).
const identWait = 30 * time.Second

// passEnv is the environment pack's next pass runs in and its identity: the pack's own for that
// environment (Workspace.EnvIdentity), asked once per distinct environment, else the envKey of
// the environment. A pack that fails to answer gives the envKey (logged). Caller holds st.mu.
func (st *wsState) passEnv(pack string) (map[string]string, string) {
	e := packEnv(st.ws, pack, st.env)
	raw := envKey(e)
	if st.ws.EnvIdentity == nil {
		return e, raw
	}
	if c, ok := st.idents[pack]; ok && c.raw == raw {
		return e, c.id
	}
	ctx, cancel := context.WithTimeout(st.svc.ctx, identWait)
	defer cancel()
	id, ok, err := st.ws.EnvIdentity(ctx, pack, e)
	switch {
	case err != nil:
		st.svc.log.Warn("graph: the identity of a pack's facts under an environment", "pack", pack, "err", err)
		return e, raw // not remembered: asked again next time
	case !ok:
		id = raw
	}
	if st.idents == nil {
		st.idents = map[string]envIdent{}
	}
	st.idents[pack] = envIdent{raw: raw, id: id}
	return e, id
}

// syncEnv drops, for every member, the exact facts a pack read in an environment other than
// the one its next pass runs in, and queues the pass; it does nothing before an asker gave an
// environment (st.env nil). It reports whether facts changed. Caller holds st.mu.
func (st *wsState) syncEnv(w Workspace) bool {
	if st.env == nil {
		return false
	}
	changed := false
	for dir, m := range st.members {
		for _, pack := range m.Packs {
			_, want := st.passEnv(pack)
			if have, ok := m.Env[pack]; ok && have == want {
				continue
			}
			if st.running[dir] && st.runKeys[dir][pack] == want {
				// The pass running reads it in this environment (its facts, or its failure,
				// land as this asker's): another queued behind it would only repeat it.
				continue
			}
			delete(m.Env, pack)
			changed = st.readAnew(w, m, pack) || changed
		}
	}
	return changed
}

// readAnew drops the exact facts pack gave member m and queues its pass; it reports whether facts
// changed. Caller holds st.mu.
func (st *wsState) readAnew(w Workspace, m *memberRec, pack string) bool {
	m.Pending = true
	if !st.dropExact(w, m.Dir, pack) {
		return false
	}
	if st.envDropped == nil {
		st.envDropped = map[string]bool{}
	}
	st.envDropped[m.Dir] = true
	return true
}

// syncExtractors drops, for every member, the exact facts another build of a pack's extractor made
// (an update of jk, a rebuilt one: the state outlives the daemon) and queues the pass. They are not
// offered to the pack as held either: what it would read of the same files under the same basis may
// differ from them. It reports whether facts changed. Caller holds st.mu.
func (st *wsState) syncExtractors(w Workspace) bool {
	if w.ExtractorBuild == nil {
		return false
	}
	changed := false
	builds := map[string]string{}
	for _, m := range st.members {
		for _, pack := range m.Packs {
			build, asked := builds[pack]
			if !asked {
				build = w.ExtractorBuild(pack)
				builds[pack] = build
			}
			if build == "" || m.By[pack] == build {
				continue
			}
			if m.By == nil {
				m.By = map[string]string{}
			}
			m.By[pack] = build
			changed = st.readAnew(w, m, pack) || changed
		}
	}
	return changed
}

// hasExact reports whether some file of member dir has exact facts from pack. Caller holds st.mu.
func (st *wsState) hasExact(w Workspace, dir, pack string) bool {
	for p, rec := range st.files {
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Pack == pack }) && w.exactMemberOf(p) == dir {
			return true
		}
	}
	return false
}

// dropExact removes the exact facts pack gave the files of member dir. Caller holds st.mu.
func (st *wsState) dropExact(w Workspace, dir, pack string) bool {
	changed := false
	for p, rec := range st.files {
		if len(rec.Exact) == 0 || w.exactMemberOf(p) != dir {
			continue
		}
		of := func(r fragRef) bool { return r.Pack == pack }
		if !slices.ContainsFunc(rec.Exact, of) {
			continue
		}
		st.ensureLinker() // which may drop refs whose fragments are lost
		i := slices.IndexFunc(rec.Exact, of)
		if i < 0 {
			changed = true
			continue
		}
		st.linker.Remove(rec.Exact[i].Unit, graph.Exact)
		delete(st.units, rec.Exact[i].Unit)
		rec.Exact = slices.Delete(rec.Exact, i, i+1)
		changed = true
	}
	return changed
}

// setEnv records env as root's last asker's environment (Env).
func (s *Service) setEnv(root string, env map[string]string) {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	if s.envs == nil {
		s.envs = map[string]map[string]string{}
	}
	s.envs[filepath.Clean(root)] = env
}

// Env is the environment the workspace at root runs its exact passes in, its last asker's (nil
// before any asker gave one, or after a restart: jkd's minimal one). The builds jkd starts for the
// graph (the compile a question needs, the tests' background compile) run in it too, so they
// compile what the asker's own build would, under the same keys and tool caches.
func (s *Service) Env(root string) map[string]string {
	s.envMu.Lock()
	defer s.envMu.Unlock()
	return maps.Clone(s.envs[filepath.Clean(root)])
}
