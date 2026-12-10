package pack

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/protocol"
)

// Kept reports (protocol.KeptReport): a report output a tool keeps current between runs is left
// in place before a run, so a test task the tool finds up to date runs nothing. After the run jkd
// keeps of it only what the run wrote (a file that is new, or whose stat stamp moved: size, times,
// identity), or the whole output when the tool said in a line of its output that it found the
// report current; every other file, one a run that stopped early left behind, is removed before
// the report is read or stored.

// keptReport is pa's report on output name when it is kept in place, or nil.
func (pa *PlannedAction) keptReport(name string) *protocol.KeptReport {
	if pa.Run.Exec == nil {
		return nil
	}
	for _, r := range pa.Reports {
		if r.Output == name && r.Kept != nil {
			return r.Kept
		}
	}
	return nil
}

// keepsReport says whether output o of pa stays in place before this run: a kept report, unless
// the run is forced or reruns its tests, which must not let the tool keep its earlier answer.
func (x *Executor) keepsReport(pa *PlannedAction, o protocol.OutputDecl) bool {
	return pa.keptReport(o.Name) != nil && !x.opts.Force && !(x.opts.RerunTests && pa.Tests != nil)
}

// keptOutput is one kept report output of a run: where it is, what it held before the run, and
// whether the tool said it found it current.
type keptOutput struct {
	name, path string
	before     map[string]fstamp.Stamp
	current    *regexp.Regexp
	vouched    bool
}

// keptReports are a run's kept report outputs, matched against its output lines.
type keptReports struct {
	mu   sync.Mutex
	outs []*keptOutput
}

// snapKept records the kept report outputs of pa as they are before the run (outs holds their
// paths); nil when pa keeps none in place this run.
func (x *Executor) snapKept(pa *PlannedAction, outs map[string]OutputInfo) *keptReports {
	var k *keptReports
	for _, o := range pa.Outputs {
		if !x.keepsReport(pa, o) {
			continue
		}
		kr := pa.keptReport(o.Name)
		ko := &keptOutput{name: o.Name, path: outs[o.Name].Path, before: stampTree(outs[o.Name].Path)}
		if kr.Current != "" {
			ko.current, _ = regexp.Compile(kr.Current) // validation refused a bad one
		}
		if k == nil {
			k = &keptReports{}
		}
		k.outs = append(k.outs, ko)
	}
	return k
}

// line notes a line of the run's output: an output whose Current it matches was found current.
func (k *keptReports) line(l string) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, o := range k.outs {
		if !o.vouched && o.current != nil && o.current.MatchString(l) {
			o.vouched = true
		}
	}
}

// settle leaves in each kept output only what is this run's, and answers, by output name, when
// the tool wrote an output it found current and the run did not write (Unix milliseconds of its
// newest file): its results are an earlier run's, replayed.
func (k *keptReports) settle() map[string]int64 {
	if k == nil {
		return nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	var stamps map[string]int64
	for _, o := range k.outs {
		after := stampTree(o.path)
		wrote := false
		var newest int64
		for rel, st := range after {
			if was, ok := o.before[rel]; !ok || was != st {
				wrote = true
			}
			newest = max(newest, st.Mtime)
		}
		if o.vouched && !wrote && len(after) > 0 {
			if stamps == nil {
				stamps = map[string]int64{}
			}
			stamps[o.name] = max(time.Unix(0, newest).UnixMilli(), 1)
			continue
		}
		if o.vouched {
			continue // the tool kept it and wrote more: all of it is this run's
		}
		var gone []string
		for rel, st := range after {
			if was, ok := o.before[rel]; ok && was == st {
				gone = append(gone, rel)
			}
		}
		for _, rel := range gone {
			_ = os.Remove(filepath.Join(o.path, filepath.FromSlash(rel)))
		}
		if len(gone) > 0 {
			removeEmptyDirs(o.path)
		}
	}
	return stamps
}

// stampTree is every regular file under root (root itself when it is a file, under ""), by its
// /-separated path relative to root.
func stampTree(root string) map[string]fstamp.Stamp {
	out := map[string]fstamp.Stamp{}
	fi, err := os.Lstat(root)
	if err != nil {
		return out
	}
	if fi.Mode().IsRegular() {
		out[""] = fstamp.Of(root, fi)
		return out
	}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = fstamp.Of(p, info)
		return nil
	})
	return out
}

// removeEmptyDirs removes the directories under root (not root) that hold nothing, deepest first.
func removeEmptyDirs(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	slices.Reverse(dirs)
	for _, d := range dirs {
		_ = os.Remove(d) // fails, as wanted, on a directory that still holds something
	}
}
