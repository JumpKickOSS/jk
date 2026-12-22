package pipeline

import (
	"context"

	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/protocol"
)

// formatsFirst says whether a job formats the workspace before its own verb, and whether that pass
// only checks: a plain guard run (not explain, schema or freeze) of a workspace whose root sets
// [format] enforce = true, checking under a CI (ci.Detect over the client's environment: a job's,
// not jkd's own, as the daemon may outlive it) or at a release's checkout, and rewriting otherwise.
func (p *Pipeline) formatsFirst(ctx context.Context, job *daemon.Job, req *protocol.BuildRequest) (check, ok bool) {
	if job.Verb != "guard" {
		return false, false
	}
	if g := req.Guard; g != nil && (g.Explain || g.Schema != "" || g.Freeze || g.Retire) {
		return false, false
	}
	e, _, err := p.workspace(job.Dir)
	if err != nil {
		return false, false
	}
	w, _ := e.current()
	if w == nil || w.Manifest == nil {
		return false, false
	}
	for _, t := range w.Manifest.Lanes {
		if t.Name != "format" {
			continue
		}
		v, _ := t.Value.(map[string]any)
		if enforce, _ := v["enforce"].(bool); !enforce {
			return false, false
		}
		return jobOnCI(job.Request.Env) || atRelease(ctx, w), true
	}
	return false, false
}

// jobOnCI reports whether a job's client environment (not jkd's own: the daemon may outlive the
// client) is a CI's (ci.Detect).
func jobOnCI(env map[string]string) bool {
	_, on := ci.Detect(func(k string) string { return env[k] })
	return on
}
