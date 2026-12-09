package pipeline

import (
	"strings"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/protocol"
)

// formatsFirst says whether a job formats the workspace before its own verb, and whether that pass
// only checks: a plain guard run (not explain, schema or freeze) of a workspace whose root sets
// [format] enforce = true, checking under CI (the client's CI variable) and rewriting otherwise.
func (p *Pipeline) formatsFirst(job *daemon.Job, req *protocol.BuildRequest) (check, ok bool) {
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
		return CIRun(job.Request.Env), true
	}
	return false, false
}

// CIRun is true when the client's environment (a job's, not jkd's own: the daemon may outlive it)
// says it is a CI run.
func CIRun(env map[string]string) bool {
	switch strings.ToLower(strings.TrimSpace(env["CI"])) {
	case "", "0", "false", "no":
		return false
	}
	return true
}
