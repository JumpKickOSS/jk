package pipeline

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

const (
	// explainLookback is how many earlier runs explain reads for a step's previous key.
	explainLookback = 30
	// explainChanges caps the changes listed per step; More counts the rest.
	explainChanges = 12
)

// Explain says why each step of a run ran or was a cache hit. A step's key is the digest of
// everything it is keyed on (its inputs, values, arguments, environment, toolchains, producer);
// the run's transcript has the key each step was looked up under, and the action cache keeps the
// record each key produced, with those tokens. So a step that ran is compared with the same step
// in the newest earlier run that keyed it: the same key means its record was missing (never
// stored, because that run failed, or pruned since), a different key is told as the tokens that
// moved between the two records.
func (p *Pipeline) Explain(ctx context.Context, in protocol.ExplainParams) (protocol.ExplainResult, error) {
	var res protocol.ExplainResult
	e, _, err := p.workspace(in.Dir)
	if err != nil {
		return res, err
	}
	ws := e.root
	page := p.journal.List(journal.Filter{Workspace: ws, Limit: explainLookback + 200})
	runs := page.Runs
	idx := -1
	for i, r := range runs {
		if (in.Build == 0 && r.State != journal.StateRunning) || r.BuildNumber == in.Build {
			idx = i
			break
		}
	}
	if idx < 0 {
		if in.Build != 0 {
			return res, rpc.Errorf(rpc.CodeInvalidParams, "no run %d of %s (`jk history`)", in.Build, ws)
		}
		return res, rpc.Errorf(rpc.CodeInvalidParams, "no finished run of %s yet: build first", ws)
	}
	cur := runs[idx]
	res.Build, res.Verb = cur.BuildNumber, cur.Verb
	steps, err := p.journal.StepKeys(ws, cur.BuildNumber)
	if err != nil {
		return res, fmt.Errorf("run %d: %w", cur.BuildNumber, err)
	}
	// The earlier runs' keys, newest first, read once each and only as far as needed.
	type past struct {
		build int64
		keys  map[string]journal.StepKey
	}
	var earlier []past
	loaded := 0
	prevOf := func(member, step string) (journal.StepKey, int64, bool) {
		id := member + "\x00" + step
		for i := 0; ; i++ {
			if i == len(earlier) {
				if loaded >= explainLookback || idx+1+loaded >= len(runs) {
					return journal.StepKey{}, 0, false
				}
				r := runs[idx+1+loaded]
				loaded++
				ks, err := p.journal.StepKeys(ws, r.BuildNumber)
				m := map[string]journal.StepKey{}
				if err == nil {
					for _, k := range ks {
						if k.Key != "" {
							m[k.Member+"\x00"+k.Step] = k
						}
					}
				}
				earlier = append(earlier, past{r.BuildNumber, m})
			}
			if k, ok := earlier[i].keys[id]; ok {
				return k, earlier[i].build, true
			}
		}
	}
	if in.Outputs {
		in.All = true
	}
	stages := map[string]string{}
	for _, d := range p.descs {
		for _, k := range d.StepKinds {
			stages[k.Kind] = k.Stage
		}
	}
	res.Counts = map[string]int{}
	for _, s := range steps {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if (in.Member != "" && s.Member != in.Member) || (in.Step != "" && s.Step != in.Step && !strings.HasSuffix(s.Step, ":"+in.Step)) {
			continue
		}
		row := protocol.ExplainedRun{Member: s.Member, Step: s.Step, Status: s.Status, Key: s.Key, DurationMs: s.DurationMs}
		cur := p.readRecord(s.Key)
		if cur != nil {
			row.Kind = cur.Kind
			if in.Outputs {
				row.Stage = stages[cur.Kind]
				row.Outputs = stepOutputs(cur)
			}
		}
		switch s.Status {
		case "cached":
			res.Counts["cached"]++
			if !in.All {
				continue
			}
			row.Reason = "cache hit: outputs already current on disk"
			if s.Restored {
				row.Reason = "cache hit: outputs restored from the cache"
			}
		case "skipped", "cancelled":
			res.Counts[s.Status]++
			if !in.All {
				continue
			}
			row.Reason = s.Status
		default:
			if s.Status == "failed" {
				res.Counts["failed"]++
			} else {
				res.Counts["ran"]++
			}
			p.explainRun(&row, cur, prevOf)
		}
		res.Steps = append(res.Steps, row)
	}
	res.Note = fmt.Sprintf("run %d (%s): each step compared with its newest earlier run among the %d kept", cur.BuildNumber, cur.Verb, len(runs)-idx-1)
	return res, nil
}

// explainRun fills the reason a step that ran had to run.
func (p *Pipeline) explainRun(row *protocol.ExplainedRun, cur *action.Record, prevOf func(member, step string) (journal.StepKey, int64, bool)) {
	if row.Key == "" {
		row.Reason = "not cacheable: the step is never keyed (it runs every time)"
		if row.Status == "failed" {
			row.Reason = "failed before it was keyed"
		}
		return
	}
	prev, build, ok := prevOf(row.Member, row.Step)
	if !ok {
		row.Reason = "first run: no earlier run of this step is kept"
		return
	}
	row.Since = build
	if prev.Key == row.Key {
		switch prev.Status {
		case "failed":
			row.Reason = fmt.Sprintf("same key as run %d, which failed: a failure is not cached", build)
		case "cancelled":
			row.Reason = fmt.Sprintf("same key as run %d, which was cancelled before storing it", build)
		default:
			if r, _ := p.cache.LastFor(context.Background(), row.Member+":"+row.Step); r == nil {
				row.Reason = fmt.Sprintf("same key as run %d: this step stores no record in jk's cache (its tool keeps its own, or its results are not stored)", build)
			} else {
				row.Reason = fmt.Sprintf("same key as run %d, whose record or outputs left the cache (pruned, or `jk cache clean`)", build)
			}
		}
		return
	}
	old := p.readRecord(prev.Key)
	if cur == nil || old == nil {
		row.Reason = fmt.Sprintf("its key changed since run %d", build)
		if old == nil {
			row.Reason += "; that run's record is gone (pruned, or never stored), so what moved is unknown"
		} else {
			row.Reason += "; this run stored no record (it failed), so what moved is unknown"
		}
		return
	}
	changes := keyDiff(old, cur)
	row.Reason = fmt.Sprintf("its key changed since run %d: %s", build, summarize(changes))
	if len(changes) > explainChanges {
		row.More = len(changes) - explainChanges
		changes = changes[:explainChanges]
	}
	row.Changes = changes
}

// readRecord is the local record of key, nil when the cache has none. It does not mark the record
// used: explaining a run is not a use.
// stepOutputs are a record's outputs by name, sorted.
func stepOutputs(r *action.Record) []protocol.StepOutput {
	out := make([]protocol.StepOutput, 0, len(r.Outputs))
	for name, o := range r.Outputs {
		so := protocol.StepOutput{Name: name, Marker: o.Marker}
		if o.IsBlob() {
			so.Digest = o.Blob.String()
			if o.Size > 0 {
				so.Size = o.Size
			}
		}
		out = append(out, so)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (p *Pipeline) readRecord(key string) *action.Record {
	k, err := action.ParseKey(key)
	if err != nil || k.IsZero() {
		return nil
	}
	data, err := os.ReadFile(p.cache.Local().RecordPath(k))
	if err != nil {
		return nil
	}
	r, err := action.Parse(data, k)
	if err != nil {
		return nil
	}
	return r
}

// keyDiff is every keyed token that differs between two records of one step: inputs (in:), values
// and arguments as the record spells them, the environment (env:, by digest), the toolchains and
// the producer.
func keyDiff(old, cur *action.Record) []protocol.KeyChange {
	var out []protocol.KeyChange
	diffMap := func(prefix string, a, b map[string]string, show func(string) string) {
		names := map[string]bool{}
		for k := range a {
			names[k] = true
		}
		for k := range b {
			names[k] = true
		}
		keys := make([]string, 0, len(names))
		for k := range names {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			x, inA := a[k]
			y, inB := b[k]
			if inA && inB && x == y {
				continue
			}
			c := protocol.KeyChange{Name: prefix + k}
			if inA {
				c.Was = show(x)
			}
			if inB {
				c.Now = show(y)
			}
			if !inA {
				c.Was = ""
			}
			out = append(out, c)
		}
	}
	short := func(v string) string {
		if d, ok := strings.CutPrefix(v, "sha256:"); ok && len(d) > 12 {
			return "sha256:" + d[:12]
		}
		return secrets.Shorten(v, 80)
	}
	if old.Producer != cur.Producer {
		out = append(out, protocol.KeyChange{Name: "producer", Was: old.Producer, Now: cur.Producer})
	}
	if ts := func(r *action.Record) string {
		var s []string
		for _, t := range r.Toolchains {
			s = append(s, t.String())
		}
		return strings.Join(s, ", ")
	}; ts(old) != ts(cur) {
		out = append(out, protocol.KeyChange{Name: "toolchain", Was: ts(old), Now: ts(cur)})
	}
	if old.Target != cur.Target {
		out = append(out, protocol.KeyChange{Name: "target", Was: old.Target, Now: cur.Target})
	}
	diffMap("", old.Inputs, cur.Inputs, short)
	diffMap("env:", old.Env, cur.Env, func(v string) string {
		if v == action.EnvUnset {
			return "unset"
		}
		return "set (" + short(v) + ")"
	})
	return out
}

// summarize names the kinds of change in a few words: "3 inputs changed, 1 added; JAVA_OPTS".
func summarize(cs []protocol.KeyChange) string {
	if len(cs) == 0 {
		return "the records hold the same tokens (a token they do not list moved: arguments or a list)"
	}
	var changed, added, removed int
	var named []string
	for _, c := range cs {
		switch {
		case c.Was == "" && c.Now != "":
			added++
		case c.Now == "" && c.Was != "":
			removed++
		default:
			changed++
		}
		if len(named) < 3 {
			named = append(named, c.Name)
		}
	}
	var parts []string
	if changed > 0 {
		parts = append(parts, fmt.Sprintf("%d changed", changed))
	}
	if added > 0 {
		parts = append(parts, fmt.Sprintf("%d added", added))
	}
	if removed > 0 {
		parts = append(parts, fmt.Sprintf("%d removed", removed))
	}
	s := strings.Join(parts, ", ") + " (" + strings.Join(named, ", ")
	if len(cs) > len(named) {
		s += ", …"
	}
	return s + ")"
}
