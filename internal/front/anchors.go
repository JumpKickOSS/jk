package front

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// anchorWait bounds how long a verdict waits for the refresh its build's anchors need.
const anchorWait = 10 * time.Second

// buildVerbs are the verbs after which a passing run names the places an edit left stale.
var buildVerbs = []string{"build", "test", "compile", "check", "vet", "lint", "package", "dist"}

// anchorPush says, after a passing build, what an edit left under an old name: it refreshes the
// workspace's graph (whose refresh hook updates the stale record) and renders the lines, once per
// run, for both the MCP verdict and the run's results file. A workspace with no graph gets nothing
// and starts one in the background, so the next build has a graph to compare with. Both go
// through graphsvc.Background, which refreshes any workspace that has a graph (thawing its frozen
// linker: an edit's cost) but skips the first index of a large one (jk's own Java tree: ~600 MB
// a build must not pay for). Asking a graph question about such a workspace indexes it, and the
// lines follow every build after.
type anchorPush struct {
	svc    *anchors.Service
	graphs *graphsvc.Service

	mu   sync.Mutex
	runs map[string]*pushRun
	// sessions are the MCP sessions' labels ("claude-code 3f9a") of the jobs they submitted, by
	// job: the session a verdict's overlap line is for (the run record carries none).
	sessions map[int64]string
}

// noteSession records that session submitted job.
func (a *anchorPush) noteSession(job int64, session string) {
	if a == nil || session == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessions == nil || len(a.sessions) > 4096 {
		a.sessions = map[int64]string{}
	}
	a.sessions[job] = session
}

func (a *anchorPush) sessionOf(job int64) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[job]
}

type pushRun struct {
	done chan struct{}
	text string
}

func newAnchorPush(svc *anchors.Service, g *graphsvc.Service) *anchorPush {
	return &anchorPush{svc: svc, graphs: g, runs: map[string]*pushRun{}}
}

// forRun is the run's lines ("" when there are none, the run did not pass, or the workspace has no
// graph), computed once and waited for at most anchorWait. env is the build's environment (its
// submit's; nil when it sent none or is not known): the refresh and its exact passes run in it.
func (a *anchorPush) forRun(rec *journal.Record, env map[string]string) string {
	if rec == nil || rec.Status != protocol.JobSucceeded || !slices.Contains(buildVerbs, rec.Verb) {
		return ""
	}
	key := rec.Workspace + "#" + strconv.FormatInt(rec.BuildNumber, 10)
	a.mu.Lock()
	r := a.runs[key]
	if r == nil {
		r = &pushRun{done: make(chan struct{})}
		a.runs[key] = r
		if len(a.runs) > 256 {
			for k, o := range a.runs {
				if k != key {
					select {
					case <-o.done:
						delete(a.runs, k)
					default:
					}
				}
			}
		}
		go func() {
			defer close(r.done)
			r.text = a.compute(rec, env)
		}()
	}
	a.mu.Unlock()
	select {
	case <-r.done:
		return r.text
	case <-time.After(anchorWait):
		return ""
	}
}

func (a *anchorPush) compute(rec *journal.Record, env map[string]string) string {
	ws := rec.Workspace
	if !a.graphs.Indexed(ws) {
		// No graph yet: build one quietly so the next passing build can compare (when the
		// workspace is small enough to index unasked: graphsvc.Background).
		go func() {
			ctx, cancel := context.WithTimeout(graphsvc.WithEnv(context.Background(), env), 10*time.Minute)
			defer cancel()
			_, _, _ = a.graphs.Background(ctx, ws)
		}()
		return ""
	}
	ctx, cancel := context.WithTimeout(graphsvc.WithEnv(context.Background(), env), anchorWait)
	defer cancel()
	v, ran, err := a.graphs.Background(ctx, ws)
	if err != nil || !ran {
		return ""
	}
	text := a.svc.Tail(v.Root)
	session := a.sessionOf(rec.Job)
	if line := a.svc.Overlaps.Line(v.Root, session, session, time.Now(), func(files []string) map[string]bool {
		return anchors.AnchorsOf(v.Graph, files)
	}); line != "" {
		text += line + "\n"
	}
	return text
}

// afterJob runs once a passing build-shaped job settled: it waits for the run's record to be
// written, then appends the lines, if any, to the run's results file and to the workspace's
// latest copy.
func (f *Front) afterJob(job int64, env map[string]string) {
	if f.push == nil || f.cfg.Pipeline == nil {
		return
	}
	j := f.cfg.Pipeline.Journal()
	var s *journal.Summary
	for i := 0; i < 200; i++ {
		if got, ok := j.FindJob(job); ok && got.State != journal.StateRunning {
			s = got
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if s == nil {
		return
	}
	rec, err := j.Get(s.Workspace, s.BuildNumber)
	if err != nil {
		return
	}
	pushStart := time.Now()
	md := anchors.Markdown(f.push.forRun(rec, env))
	phases.Mark("afterJob.anchors", pushStart, "job", job)
	if md == "" {
		return
	}
	for _, p := range []string{s.ResultsPath, filepath.Join(workspace.OutputDir(f.cfg.Home, filepath.FromSlash(s.Workspace)), journal.ResultsFile)} {
		if p == "" {
			continue
		}
		fh, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			continue
		}
		_, _ = fh.WriteString("\n" + md)
		_ = fh.Close()
	}
}

// settledOK reports whether a job-finished event's outcome succeeded.
func settledOK(raw json.RawMessage) bool {
	var e struct {
		Outcome struct {
			Status protocol.JobStatus `json:"status"`
		} `json:"outcome"`
	}
	return json.Unmarshal(raw, &e) == nil && e.Outcome.Status == protocol.JobSucceeded
}
