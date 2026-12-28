package pack

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

// A test action is answered from the cache by its newest run alone (action.LastRun): the run
// last made under its stable key must have gone green, been kept, and read what holds now. A red
// run, a result not kept, or a read that moved since, and the tests run; no older record answers
// in its place, so what --rerun would say is what a plain run says. A selection of a suite (jk
// test -S) answers only itself, and only while the whole suite's last run on the same inputs is
// not red; going red it holds that whole suite red too.

// Codes of the info diagnostics that say why a test action ran or was not kept: a person sees them
// under -v, an agent in its verdict.
const (
	CodeTestRanAgain  = "core:test-ran-again"
	CodeTestNotCached = "core:test-not-cached"
)

// suiteID names a workspace's test action across its runs and selections: the workspace, the
// member and the action.
func suiteID(pa *PlannedAction) string {
	root := pa.Root
	if root == "" {
		root = pa.Dir
	}
	return root + "\x00" + pa.Member + "\x00" + pa.ID
}

// selection reports whether pa runs a selection of its suite (TestReporting.Whole).
func selection(pa *PlannedAction) bool { return pa.Tests != nil && pa.Tests.Whole != nil }

// wholeKey is the stable key of the whole suite pa selects from, its inputs keyed as they are
// when first asked (before the selection runs); kept on p.
func (x *Executor) wholeKey(ctx context.Context, pa *PlannedAction, p *prepared) (action.Key, error) {
	p.wholeOnce.Do(func() {
		w := *pa
		w.Action = *pa.Tests.Whole
		q, err := x.keyAction(ctx, &w)
		if err != nil {
			p.wholeErr = err
			return
		}
		p.whole = q.stable.Key
	})
	return p.whole, p.wholeErr
}

// lookupNewest is the record a test action's newest run left under stable, valued now, with the
// spec it was stored under; or nil and why the tests run ("" when there is nothing to say: no run
// of these inputs, and none that differs only in the member's names). A selection answers only
// while the whole suite's last run on these inputs is not red.
func (x *Executor) lookupNewest(ctx context.Context, pa *PlannedAction, p *prepared, want action.Want) (*action.Record, action.Spec, string) {
	c := x.cache()
	stable := p.stable
	why := ""
	if selection(pa) {
		k, err := x.wholeKey(ctx, pa, p)
		if err != nil {
			return nil, action.Spec{}, "the whole suite could not be keyed: " + err.Error()
		}
		if lr, ok := c.LastRun(k); ok && lr.Red {
			return nil, action.Spec{}, "the whole suite's last run on these inputs went red"
		}
	} else {
		why = x.noteSuite(pa, p)
	}
	lr, ok := c.LastRun(stable.Key)
	if !ok {
		// No run of these inputs on this machine: a result kept under the stable key (another
		// machine's, through the remote tier), else one over a read set the remote tier holds,
		// each of its reads valued here.
		if r, ok := c.Restorable(ctx, stable.Key, want); ok {
			return r, stable, ""
		}
		if r, spec := x.lookupReads(ctx, pa, stable, want, true); r != nil {
			return r, spec, ""
		}
		return nil, action.Spec{}, why
	}
	if lr.Red {
		return nil, action.Spec{}, "its last run went red"
	}
	if !lr.Kept {
		if lr.Why != "" {
			return nil, action.Spec{}, "its last run's result was not kept: " + string(local([]byte(lr.Why), x.m.here.plain))
		}
		return nil, action.Spec{}, "its last run's result was not kept"
	}
	spec := stable
	if len(lr.Reads) > 0 {
		var rs protocol.ExecReads
		if err := json.Unmarshal(lr.Reads, &rs); err != nil {
			return nil, action.Spec{}, ""
		}
		rs = absReads(readsBase(pa), rs)
		var w string
		if spec, w = x.readsWith(pa, stable, &rs, time.Time{}); w != "" {
			return nil, action.Spec{}, w
		}
		if _, ok := x.toShared(pa, &rs); !ok {
			want.LocalOnly = true // the key says a value of this machine's
		}
	}
	if spec.Key != lr.Key {
		return nil, action.Spec{}, movedReads(lr.Values, readValues(stable, spec))
	}
	r, ok := c.Restorable(ctx, lr.Key, want)
	if !ok {
		return nil, action.Spec{}, "its last run's result is no longer in the cache"
	}
	c.UsedLastRun(stable.Key)
	return r, spec, ""
}

// relPath is abs relative to base, slash-separated, when it is under base; else abs.
func relPath(base, abs string) string {
	if base == "" {
		return abs
	}
	r, ok := osfile.Below(base, abs)
	if !ok {
		return abs
	}
	return filepath.ToSlash(r)
}

// absPath is p, as relPath gave it, absolute again under base.
func absPath(base, p string) string {
	if filepath.IsAbs(p) || base == "" {
		return p
	}
	return filepath.Join(base, filepath.FromSlash(p))
}

// relReads is rs with its paths under base relative to it (relPath): how a last run keeps them,
// so two checkouts of the same inputs read each other's.
func relReads(base string, rs protocol.ExecReads) protocol.ExecReads {
	out := protocol.ExecReads{Env: rs.Env, Material: rs.Material, Inputs: rs.Inputs}
	for _, f := range rs.Files {
		out.Files = append(out.Files, relPath(base, f))
	}
	for _, d := range rs.Dirs {
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: relPath(base, d.Path), Except: d.Except})
	}
	return out
}

// absReads is the reverse of relReads.
func absReads(base string, rs protocol.ExecReads) protocol.ExecReads {
	out := protocol.ExecReads{Env: rs.Env, Material: rs.Material, Inputs: rs.Inputs}
	for _, f := range rs.Files {
		out.Files = append(out.Files, absPath(base, f))
	}
	for _, d := range rs.Dirs {
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: absPath(base, d.Path), Except: d.Except})
	}
	return out
}

// readValues are how spec values what it reads beyond stable: its inputs ("<role>:<name>") and
// variables ("env:<name>") that stable does not hold.
func readValues(stable, spec action.Spec) map[string]string {
	out := map[string]string{}
	for k, v := range spec.Inputs {
		if _, ok := stable.Inputs[k]; !ok {
			out[k] = v
		}
	}
	for k, v := range spec.Env {
		if _, ok := stable.Env[k]; !ok {
			out["env:"+k] = v
		}
	}
	return out
}

// movedReads says which of a kept run's reads moved: the first few, by name.
func movedReads(was, now map[string]string) string {
	var moved []string
	for _, k := range slices.Sorted(maps.Keys(was)) {
		if now[k] != was[k] {
			moved = append(moved, readName(k))
		}
	}
	if len(moved) == 0 {
		return "what its last run read moved"
	}
	return "what its last run read moved: " + firstFew(moved)
}

// readName is a read's key as a person reads it.
func readName(k string) string {
	role, name, _ := strings.Cut(k, ":")
	switch role {
	case "env":
		return "$" + name
	case "listing":
		return "the listing of " + name
	case "readable":
		return "key item " + name
	case "content":
		return "the content of " + name
	}
	return name
}

// firstFew joins up to three names, saying how many more there are.
func firstFew(names []string) string {
	if len(names) <= 3 {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", len(names)-3)
}

// namesToken reports whether an input's token is a names digest (treekey.Names).
func namesToken(tok string) bool { return strings.HasPrefix(tok, "names:") }

// suiteOf is what stable says of a whole suite: its key, a digest of its material but the names
// inputs, and the names inputs' tokens by input.
func suiteOf(stable action.Spec) action.SuiteRun {
	h := sha256.New()
	for _, l := range stable.Material {
		if strings.HasPrefix(l, "in=") {
			if i := strings.LastIndexByte(l, '='); i > 2 && strings.HasPrefix(l[i+1:], "names%3A") {
				continue
			}
		}
		h.Write([]byte(l + "\n"))
	}
	r := action.SuiteRun{Key: stable.Key, Rest: hex.EncodeToString(h.Sum(nil)), Names: map[string]string{}}
	for k, v := range stable.Inputs {
		if namesToken(v) {
			r.Names[k] = v
		}
	}
	return r
}

// noteSuite records pa's stable key as its suite's whole-suite key, and says which names under
// the member appeared or went, when the suite last ran under inputs that differ from these in
// its names alone; "" otherwise. It keeps the member's names as they are now for the next such
// lookup, once per names digest (a walk of the member, before the tests run).
func (x *Executor) noteSuite(pa *PlannedAction, p *prepared) string {
	c := x.cache()
	id := suiteID(pa)
	now := suiteOf(p.stable)
	was, ok := c.Suite(id)
	now.Listed = was.Listed
	if ok && was.Key == now.Key && !staleListing(now, p) {
		return ""
	}
	lists := map[string][]string{}
	why := ""
	if ok && was.Key != now.Key && was.Rest == now.Rest {
		why = x.namesMoved(id, was, now, p, lists)
	}
	if staleListing(now, p) {
		listed := map[string]string{}
		for _, in := range p.names {
			listed[in.key] = now.Names[in.key]
			if _, done := lists[in.key]; done {
				continue
			}
			// A member too large to list is marked listed all the same: it is not walked again
			// for this digest, and a later lookup says only that names moved.
			if l, err := treekey.NamesList(in.root, in.skip); err == nil {
				lists[in.key] = l
			}
		}
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if err := json.NewEncoder(zw).Encode(lists); err == nil && zw.Close() == nil {
			if err := c.WriteSuiteFile(id, "names", buf.Bytes()); err != nil {
				x.m.logf("action %s: its names not kept: %v", pa.ID, err)
			} else {
				now.Listed = listed
			}
		}
	}
	if err := c.SetSuite(id, now); err != nil {
		x.m.logf("action %s: its suite not kept: %v", pa.ID, err)
	}
	return why
}

// staleListing reports whether the names kept for sr are not of its names now.
func staleListing(sr action.SuiteRun, p *prepared) bool {
	for _, in := range p.names {
		if sr.Listed[in.key] != sr.Names[in.key] {
			return true
		}
	}
	return false
}

// namesMoved says which names moved between the listing kept for was and the names now: "names
// under the member moved" when none kept is of was's names. lists gets the names now, by input.
func (x *Executor) namesMoved(id string, was, now action.SuiteRun, p *prepared, lists map[string][]string) string {
	old := readNamesFile(x.cache().SuiteFile(id, "names"))
	var added, gone []string
	vague := false
	for _, in := range p.names {
		if was.Names[in.key] == now.Names[in.key] {
			continue
		}
		after, err := treekey.NamesList(in.root, in.skip)
		if err == nil {
			lists[in.key] = after
		}
		before, ok := old[in.key]
		if !ok || was.Listed[in.key] != was.Names[in.key] || err != nil {
			vague = true
			continue
		}
		a, g := diffSorted(before, after)
		added, gone = append(added, a...), append(gone, g...)
	}
	if vague {
		return "names under the member moved"
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, countOf(len(added), "name appeared", "names appeared")+" in the member: "+firstFew(added))
	}
	if len(gone) > 0 {
		parts = append(parts, countOf(len(gone), "name went", "names went")+" from the member: "+firstFew(gone))
	}
	return strings.Join(parts, "; ")
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// diffSorted is what after holds that before does not, and the reverse, by entry path (each
// entry is "<rel>\x00<kind>"; a kind change is both).
func diffSorted(before, after []string) (added, gone []string) {
	i, j := 0, 0
	name := func(e string) string { n, _, _ := strings.Cut(e, "\x00"); return n }
	for i < len(before) || j < len(after) {
		switch {
		case j == len(after) || i < len(before) && before[i] < after[j]:
			gone = append(gone, name(before[i]))
			i++
		case i == len(before) || after[j] < before[i]:
			added = append(added, name(after[j]))
			j++
		default:
			i++
			j++
		}
	}
	return slices.Compact(added), slices.Compact(gone)
}

// readNamesFile is a kept listing of names, by input; nil when there is none.
func readNamesFile(path string) map[string][]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	b, err := io.ReadAll(zr)
	if err != nil {
		return nil
	}
	var out map[string][]string
	if json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

// namesInput is one names input of an action as prepare keyed it: its key in Spec.Inputs, and
// the root and skip it was taken with.
type namesInput struct {
	key  string
	root string
	skip func(abs, rel string, dir bool) bool
}

// outBefore is what the files a test action's last run (lr) read under the output root held before
// this run started: path to readToken's token ("absent" when not there).
func (x *Executor) outBefore(pa *PlannedAction, lr action.LastRun) map[string]string {
	if len(lr.OutReads) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, f := range lr.OutReads {
		abs := absPath(readsBase(pa), f)
		out[abs], _ = readToken(abs)
	}
	return out
}

// underOutputs reports whether abs is under the output root.
func (x *Executor) underOutputs(abs string) bool {
	root := x.m.cfg.OutputRoot
	return root != "" && osfile.Holds(root, abs)
}

// settleOutReads sorts what a test run read under the output root, by what the files held before
// it started (before) and now. A file that was not there is the run's own output: not an input.
// One whose content is what it was is an input as any other (its time moved, perhaps, rewritten
// alike): exempt from the check that it changed while the run went. One that changed, or that
// held nothing the run took before (when it was written cannot be told from what was there
// before): the result is not kept this once, and why says so. outs are every such file read, for
// the next run to take before it starts.
func (x *Executor) settleOutReads(rs *protocol.ExecReads, before map[string]string, start time.Time) (kept *protocol.ExecReads, exempt map[string]bool, outs []string, why string) {
	if rs == nil {
		return nil, nil, nil, ""
	}
	cp := *rs
	cp.Files = nil
	exempt = map[string]bool{}
	for _, f := range rs.Files {
		abs := filepath.Clean(f)
		if !x.underOutputs(abs) {
			cp.Files = append(cp.Files, f)
			continue
		}
		outs = append(outs, abs)
		was, had := before[abs]
		now, mod := readToken(abs)
		switch {
		case had && was == "absent":
			continue // the run's own
		case had && was == now:
			exempt[abs] = true
		case had:
			if why == "" {
				why = "a test read " + abs + ", which changed while the tests ran"
			}
		case !mod.IsZero() && !mod.Before(start):
			if why == "" {
				why = "a test read " + abs + ", written while the tests ran"
			}
		}
		cp.Files = append(cp.Files, f)
	}
	return &cp, exempt, outs, why
}

// noteLastRun records how a test action's run under its stable key ended (action.LastRun); a
// selection that went red holds the whole suite's key for the inputs it ran with red too.
func (x *Executor) noteLastRun(ctx context.Context, pa *PlannedAction, p *prepared, lr action.LastRun) {
	c := x.cache()
	if c == nil {
		return
	}
	lr.At = time.Now()
	lr.Why = string(portable([]byte(lr.Why), x.m.here.plain))
	if err := c.SetLastRun(p.stable.Key, lr); err != nil {
		x.m.logf("action %s: its last run not kept: %v", pa.ID, err)
	}
	if lr.Red && selection(pa) {
		k, err := x.wholeKey(context.WithoutCancel(ctx), pa, p)
		if err == nil {
			err = c.SetLastRun(k, action.LastRun{At: lr.At, Red: true, Fresh: lr.Fresh})
		}
		if err != nil {
			x.m.logf("action %s: its whole suite's last run not kept: %v", pa.ID, err)
		}
	}
}

// infoDiag says why on pa's step, as an info diagnostic of code.
func (x *Executor) infoDiag(pa *PlannedAction, code, msg string) {
	x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
		Severity: protocol.SeverityInfo, Code: code, Message: msg}})
}
