package pack

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// An action's graph reports (outputs a report in protocol.ReportGraph names: exact facts of what
// a compile read) are kept apart from its record. Only the graph reads them, and only when asked;
// a build never does. So the action's record names none of them: a hit restores, fetches and
// uploads none, and is the same whether the run wrote facts or not. Each is kept in a record of
// its own under ReportKey of the key the action ran under, with the task ReportTask, and the file
// the run wrote is removed from the output tree. A stateful action finds its last run's report at
// the output's path when it runs again (an incremental compile keeps the facts of what it does
// not compile again).
//
// A report is what one build of the pack read (Manager.PackBuild): its record's key and producer say
// which. Another build may read the same source otherwise, so what one wrote is neither found for,
// nor handed to the compile of, another.

// reportTaskMark separates an action's id from a detached report's output name in its task.
const reportTaskMark = "#report:"

// ReportTask is the task of the records holding output name of action id, a graph report: its
// pointer names the last one a run stored.
func ReportTask(id, name string) string { return id + reportTaskMark + name }

// IsReportTask reports whether task is a ReportTask.
func IsReportTask(task string) bool { return strings.Contains(task, reportTaskMark) }

// ReportKey is the key of the record holding output name, a graph report, that build of the pack
// (Manager.PackBuild) wrote for the action run (or restored) under key k.
func ReportKey(k action.Key, name, build string) action.Key {
	return action.Key(sha256.Sum256([]byte("jk detached report\x00" + k.String() + "\x00" + name + "\x00" + build)))
}

// lacksReports reports whether a graph report pa declares, of its run under key k by the pack's
// build of now, is in no cache a restore could take it from.
func (x *Executor) lacksReports(ctx context.Context, pa *PlannedAction, k action.Key, want action.Want) bool {
	names := pa.GraphReports()
	if len(names) == 0 {
		return false
	}
	build := x.m.PackBuild(pa.Pack)
	return slices.ContainsFunc(names, func(name string) bool {
		_, ok := x.m.cfg.Cache.Fetch(ctx, ReportKey(k, name, build), action.Want{LocalOnly: want.LocalOnly})
		return !ok
	})
}

// detached reports whether pa's output name is a graph report.
func (pa *PlannedAction) detached(name string) bool {
	for _, r := range pa.Reports {
		if r.Format == protocol.ReportGraph && r.Output == name {
			return true
		}
	}
	return false
}

// detachReports takes pa's graph reports out of the run's outputs: each one a successful run
// wrote is put in the CAS, by name; the files are removed either way.
func (x *Executor) detachReports(pa *PlannedAction, outs map[string]OutputInfo, ok bool) map[string]cas.Digest {
	var kept map[string]cas.Digest
	for _, o := range pa.Outputs {
		if !pa.detached(o.Name) {
			continue
		}
		path := outs[o.Name].Path
		delete(outs, o.Name)
		if c := x.m.cfg.Cache; ok && c != nil && o.Kind == "file" {
			if f, err := os.Open(path); err == nil {
				d, _, err := c.PutBlob(f)
				_ = f.Close()
				if err != nil {
					x.m.logf("action %s: report %s not kept: %v", pa.ID, o.Name, err)
				} else {
					if kept == nil {
						kept = map[string]cas.Digest{}
					}
					kept[o.Name] = d
				}
			}
		}
		_ = os.RemoveAll(path)
	}
	return kept
}

// keepReports stores the reports detachReports kept, each in its record, under the key the action
// is known by now (Key): the one its result was stored under, or would have been.
func (x *Executor) keepReports(ctx context.Context, pa *PlannedAction, kept map[string]cas.Digest) {
	c := x.m.cfg.Cache
	x.mu.Lock()
	p := x.prepared[pa.ID]
	var spec action.Spec
	if p != nil {
		spec = p.spec
	}
	x.mu.Unlock()
	if c == nil || spec.Key.IsZero() || ctx.Err() != nil {
		return
	}
	build := x.m.PackBuild(pa.Pack)
	for name, d := range kept {
		rs := action.Spec{Key: ReportKey(spec.Key, name, build), Task: ReportTask(pa.ID, name), Kind: spec.Kind,
			Producer: build, Toolchains: spec.Toolchains, Target: spec.Target, HostOnly: spec.HostOnly}
		if _, err := c.StoreOutputs(ctx, rs, map[string]cas.Digest{name: d}, nil); err != nil {
			x.m.logf("action %s: report %s not cached: %v", pa.ID, name, err)
		}
	}
}

// layPrevious lays at abs, before a run of stateful action pa, the graph report output o its last
// run stored, when o is one and this disk holds it: an incremental compile keeps from it the facts
// of the sources it does not compile again, and compiles in full without it. A forced run, which
// starts from no state, gets none, nor does one by another build of the pack than wrote it.
func (x *Executor) layPrevious(ctx context.Context, pa *PlannedAction, o protocol.OutputDecl, abs string) {
	c := x.m.cfg.Cache
	if c == nil || !pa.State || x.opts.Force || o.Kind != "file" || !pa.detached(o.Name) {
		return
	}
	k, ok, err := c.PointerOf(ReportTask(pa.ID, o.Name))
	if err != nil || !ok {
		return
	}
	r, ok := c.Fetch(ctx, k, action.Want{LocalOnly: true})
	if !ok || len(r.Outputs) != 1 || r.Producer != x.m.PackBuild(pa.Pack) {
		return
	}
	for _, out := range r.Outputs {
		if !out.IsBlob() {
			return
		}
		rc, err := c.OpenBlob(out.Blob)
		if err != nil {
			return
		}
		f, err := os.Create(abs)
		if err == nil {
			_, err = io.Copy(f, rc)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		_ = rc.Close()
		if err != nil {
			x.m.logf("action %s: its last report %s not laid down: %v", pa.ID, o.Name, err)
			_ = os.Remove(abs)
		}
	}
}

// OpenReport opens the graph report output the record key holds (ReportKey), fetching it from the
// remote tier when remote and this disk lacks it, and says when it was made.
func OpenReport(ctx context.Context, c *action.Cache, key action.Key, remote bool) (io.ReadCloser, time.Time, error) {
	if c == nil {
		return nil, time.Time{}, errors.New("no cache")
	}
	r, ok := c.Fetch(ctx, key, action.Want{LocalOnly: !remote})
	if !ok || len(r.Outputs) != 1 {
		return nil, time.Time{}, os.ErrNotExist
	}
	for _, o := range r.Outputs {
		if !o.IsBlob() {
			return nil, time.Time{}, os.ErrNotExist
		}
		rc, err := c.OpenBlob(o.Blob)
		return rc, r.Created, err
	}
	return nil, time.Time{}, os.ErrNotExist
}
