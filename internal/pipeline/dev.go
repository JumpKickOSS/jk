package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/devloop"
	"jumpkick.build/jk/internal/fswatch"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// devLeaseBytes is what a dev session's resident process (the application, a sidecar) is leased
// at before it runs: the ledger then charges the larger of this and its sampled resident set, so
// a build beside a running application is admitted against the memory the application holds.
const devLeaseBytes = 128 << 20

// dev runs a dev session (verb "dev", internal/devloop): the run build, then on every change the
// run build again, with the [dev] tables of the workspace root and of the member the session was
// started in. The session's builds are this job's: they are not recorded as runs of their own.
func (p *Pipeline) dev(ctx context.Context, job *daemon.Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	var dr devloop.Request
	if len(job.Request.Args) > 0 {
		if err := json.Unmarshal(job.Request.Args, &dr); err != nil {
			return protocol.JobOutcome{}, fmt.Errorf("dev args: %w", err)
		}
	}
	e, _, err := p.workspace(job.Dir)
	if err != nil {
		return configFailure(emit, err), nil
	}
	w, _ := e.current()
	spec, appName, appDotEnv, err := devSpec(w, job.Dir)
	if err != nil {
		return configFailure(emit, err), nil
	}
	req := protocol.BuildRequest{}
	if job.Request.Build != nil {
		req = *job.Request.Build
	}
	launch := func(spec devloop.ProcSpec) (devloop.Process, error) {
		spec.Secrets = job.Secrets()
		return devloop.ProcLauncher(spec)
	}
	var saidOthers sync.Once
	cfg := devloop.Config{
		Spec: spec, NoSidecars: dr.NoSidecars, AppName: appName, AppDotEnv: appDotEnv,
		Env: newJobEnv(job.Request.Env, p.cfg.Env()).withoutSecrets(protocol.VerbDev).environ(),
		Dir: job.Dir, Args: dr.Args, Debounce: dr.Debounce(),
		Build: func(ctx context.Context, _ []string) devloop.BuildResult {
			var firstErr string // the build's first error, for the session's note
			var keys []string   // every step's key: what the program is made of
			built := map[string]bool{}
			out, err := p.runVerb(ctx, job, "run", req, func(e protocol.JobEvent) {
				switch ev := e.(type) {
				case *protocol.DiagnosticEvent:
					if ev.Diagnostic.Severity == protocol.SeverityError && firstErr == "" {
						firstErr, _, _ = strings.Cut(ev.Diagnostic.Message, "\n")
					}
				case *protocol.StepFinished:
					built[ev.Member] = true
					if ev.Key != "" {
						keys = append(keys, ev.Member+"\x00"+ev.Step+"\x00"+ev.Key)
					}
				}
				emit(e)
			})
			switch {
			case err != nil:
				return devloop.BuildResult{Failure: err.Error()}
			case out.Status != protocol.JobSucceeded:
				f := buildFailure(out)
				if firstErr != "" {
					f += " (" + firstErr + ")"
				}
				return devloop.BuildResult{Failure: f, Config: out.ExitCode == protocol.ExitConfig}
			case out.Run == nil:
				return devloop.BuildResult{Failure: "the build named no program to run"}
			}
			saidOthers.Do(func() { otherPacks(w, out.Run.Member, built, emit) })
			return devloop.BuildResult{Program: out.Run, Fingerprint: fingerprint(keys, out.Run)}
		},
		Watch: p.ownPoller(w.Root),
		Respec: func() (devloop.Spec, error) {
			e, _, err := p.workspace(job.Dir)
			if err != nil {
				return devloop.Spec{}, err
			}
			w, _ := e.current()
			s, _, _, err := devSpec(w, job.Dir)
			return s, err
		},
		Emit: emit, Launch: launch, Stopping: job.Stopping(),
		Lease: func(ctx context.Context, owner string) (func(int), func(), error) {
			if p.leases == nil {
				return nil, nil, nil
			}
			g, err := p.leases.Acquire(ctx, proc.Demand{Bytes: devLeaseBytes, Owner: fmt.Sprintf("job %d %s", job.ID, owner), Group: job.ID,
				OnWait: func(wt proc.Wait) {
					if wt.Reason != proc.HoldNone && wt.Line != "" {
						emit(&protocol.Note{Text: "jk dev: " + owner + " waits for memory: " + wt.Line})
					}
				}})
			if err != nil {
				return nil, nil, err
			}
			return g.Watch, g.Release, nil
		},
	}
	err = devloop.Run(ctx, cfg)
	// Run returns once every process the session started is gone (devloop.Run).
	p.log.Info("dev session ended; its processes are stopped", "job", job.ID, "err", err, "ctx", context.Cause(ctx))
	var f *devloop.Failure
	switch {
	case errors.As(err, &f):
		emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Message: f.Msg, Code: "core:dev"}})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitFailed, Errors: 1}, nil
	case errors.Is(err, devloop.ErrStopping):
		emit(&protocol.Note{Text: "jk dev: jkd is stopping; the session ended and stopped every process it started", Kind: protocol.NoteResult})
		return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
	case ctx.Err() != nil:
		return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
	case err != nil:
		return protocol.JobOutcome{}, err
	}
	return protocol.JobOutcome{}, nil
}

// buildFailure says in a few words why a build did not succeed (its diagnostics are in the stream).
func buildFailure(out protocol.JobOutcome) string {
	var parts []string
	if out.Errors > 0 {
		parts = append(parts, plural(out.Errors, "error"))
	}
	if out.Error != nil && out.Error.Message != "" {
		parts = append(parts, out.Error.Message)
	}
	if len(parts) == 0 {
		return string(out.Status)
	}
	return strings.Join(parts, ": ")
}

// devSpec is the session's [dev] tables: the workspace root's, with the table of the member the
// session runs in laid over it (that member's winning a sidecar name both declare). appName names
// the application for JK_DEV_<NAME>_URL; appDotEnv are the .env files beneath the shell's
// environment (the root's, then the member's).
func devSpec(w *workspace.Workspace, dir string) (devloop.Spec, string, []string, error) {
	var spec devloop.Spec
	read := func(m *workspace.Manifest) (devloop.Spec, error) {
		if m == nil {
			return devloop.Spec{}, nil
		}
		t, ok := m.Table("dev")
		if !ok {
			return devloop.Spec{}, nil
		}
		s, err := devloop.Parse(t, m.Dir)
		if err != nil {
			return s, err
		}
		for i := range s.Sidecars {
			s.Sidecars[i].DotEnv = dotEnvs(w.Root, m.Dir)
		}
		return s, nil
	}
	root, err := read(w.Manifest)
	if err != nil {
		return spec, "", nil, err
	}
	spec = root
	name := filepath.Base(w.Root)
	if w.Manifest != nil && w.Manifest.Name != "" {
		name = w.Manifest.Name
	}
	memberDir := w.Root
	if id := w.MemberAt(dir); id != "" && id != protocol.RootMember {
		if m := w.Member(id); m != nil {
			memberDir = m.Dir
			if m.Name != "" {
				name = m.Name
			}
			if m.Manifest != nil && m.Manifest != w.Manifest {
				over, err := read(m.Manifest)
				if err != nil {
					return spec, "", nil, err
				}
				spec = devloop.Merge(spec, over)
			}
		}
	}
	return spec, name, dotEnvs(w.Root, memberDir), nil
}

// dotEnvs are the .env files of the workspace root and of dir (when it is another directory),
// lowest first.
func dotEnvs(root, dir string) []string {
	out := []string{filepath.Join(root, ".env")}
	if filepath.Clean(dir) != filepath.Clean(root) {
		out = append(out, filepath.Join(dir, ".env"))
	}
	return out
}

// otherPacks says, once a session, which members of another pack than the application's it builds
// (built) into the application rather than running on their own: a front end's own dev server (with its
// hot reload) is not started by this jk's dev session yet.
func otherPacks(w *workspace.Workspace, app string, built map[string]bool, emit func(protocol.JobEvent)) {
	m := w.Member(app)
	if m == nil {
		return
	}
	for _, o := range w.Members() {
		if built[o.ID] && o.Primary != m.Primary && o.ID != app {
			emit(&protocol.Note{Text: fmt.Sprintf("jk dev: member %s (the %s pack) is served from the app's build and rebuilt with it on a change; jk dev does not start its own dev server", o.ID, o.Primary)})
		}
	}
}

// fingerprint is a build's steps' keys and the program it names, as one digest; "" when no step
// reported a key (the session then restarts the program).
func fingerprint(keys []string, run *protocol.RunCommand) string {
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "\n"))
	}
	h.Write([]byte(strings.Join(run.Argv, "\x00")))
	return hex.EncodeToString(h.Sum(nil))
}

// ownPoller watches root, a change that is jk's own write (the lock, the agent wiring; ownwrite)
// waking nothing.
func (p *Pipeline) ownPoller(root string) *fswatch.Poller {
	w := fswatch.NewPoller(root, 0, workspace.ClimbNames(p.claims)...)
	home := p.cfg.Home
	w.Own = func(path string) bool { return ownwrite.Mine(home, path) }
	return w
}
