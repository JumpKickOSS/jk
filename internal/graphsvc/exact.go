package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// exactJob is one member's exact pass: every tracked file of the member, asked of each exact
// pack.
type exactJob struct {
	dir   string
	packs []string
	files []string
	// builds is the count of passing builds in the workspace when the job was taken
	// (Service.buildsUnder): a build after it may change what a failed pass would find.
	builds uint64
	// env is, per pack, the environment its pass runs in, and key that environment's identity.
	env map[string]map[string]string
	key map[string]string
	// quick is, per pack, that the pass asks for its quick facts first (ExtractParams.Quick):
	// the member has none of that pack's yet and this daemon has run no pass of it.
	quick map[string]bool
	// bg: no question asked for the pass (a background refresh's loop): the packs answer from
	// what the builds compiled (ExtractParams.Background).
	bg bool
	// held is, per pack, the digests of its last answer's fragments still current for every
	// file each covers (ExtractParams.Held): the pack may answer those by digest. heldFrom is
	// that last answer's digests with the files each covers, as the job was taken: an answer
	// by digest is read against it, whatever replaced the member's since (an environment change).
	held     map[string][]string
	heldFrom map[string]map[[32]byte][]string
}

// packResult is one pack's answer to an exact job.
type packResult struct {
	pack  string
	frags []*graph.Fragment
	diags []protocol.Diagnostic
	err   error
	// partial: a quick answer that left files for a full pass (ExtractResult.Partial).
	partial bool
	// kept are files covered by fragments byte-identical to ones the last pass applied (not
	// decoded again: their facts are in the linker already); seen the raw digests of every
	// fragment of this answer with the files each covers.
	kept map[string]bool
	seen map[[32]byte][]string
	// stale are files covered by a fragment the pack answered by digest (ExtractResult.Same)
	// that is no longer current for them: they changed during the pass and are pending again, so
	// their facts stay as they are.
	stale map[string]bool
}

// decodeNew decodes r's fragments except those byte-identical to a fragment of the member's last
// answer from pack whose files all still hold that answer's facts for their current content: a
// pass after a small edit returns mostly the same fragments, and decoding them is most of the
// cost of applying it. Caller does not hold st.mu.
//
// The fragments the pack answered by digest (r.Same, of the call's Held) are the same bytes as
// ones of held, the answer the call named them from.
func (st *wsState) decodeNew(dir, pack string, r protocol.ExtractResult, held map[[32]byte][]string, pr *packResult) error {
	sums := make([][32]byte, len(r.Fragments), len(r.Fragments)+len(r.Same))
	for i, raw := range r.Fragments {
		sums[i] = sha256.Sum256(raw)
	}
	for _, h := range r.Same {
		var d [32]byte
		if b, err := hex.DecodeString(h); err != nil || len(b) != len(d) {
			return fmt.Errorf("same %q: not a SHA-256 digest", h)
		} else {
			copy(d[:], b)
		}
		sums = append(sums, d)
	}
	return st.takeNew(dir, pack, sums, len(r.Fragments), held, pr, func(i int) (*graph.Fragment, error) { return graphwire.Decode(r.Fragments[i]) })
}

// takeTyped is decodeNew for fragments a pack in this process handed over typed: each is
// identified by the digest of its binary form (fragments are canonical), so an unchanged one is
// recognised without relinking it. Caller does not hold st.mu.
func (st *wsState) takeTyped(dir, pack string, frags []*graph.Fragment, pr *packResult) error {
	sums := make([][32]byte, len(frags))
	for i, f := range frags {
		b, err := f.MarshalBinary()
		if err != nil {
			return fmt.Errorf("fragment %d: %w", i, err)
		}
		sums[i] = sha256.Sum256(b)
	}
	return st.takeNew(dir, pack, sums, len(sums), nil, pr, func(i int) (*graph.Fragment, error) { return frags[i], nil })
}

// takeNew keeps in pr the fragments (got by index) whose digest is not one of the member's last
// answer from pack still current for every file it covers; the others' files are marked kept.
// The digests from index sent on came without their bytes (answered by digest): each must be one
// of held, and one no longer current marks its files stale.
func (st *wsState) takeNew(dir, pack string, sums [][32]byte, sent int, held map[[32]byte][]string, pr *packResult, get func(i int) (*graph.Fragment, error)) error {
	for _, h := range sums[sent:] {
		if _, ok := held[h]; !ok {
			return fmt.Errorf("same %x: not a digest the call held", h)
		}
	}
	// covers is, for a fragment of the last answer (or of held), the files it covers.
	covers := make([][]string, len(sums))
	reuse := make([]bool, len(sums))
	st.mu.Lock()
	prev := st.rawSeen[dir+"\x00"+pack]
	for i, h := range sums {
		from := prev
		if i >= sent {
			from = held
		}
		if paths, ok := from[h]; ok {
			covers[i], reuse[i] = paths, st.currentFacts(paths, pack)
		}
	}
	st.mu.Unlock()
	skip := slices.Clone(reuse)
	for i := sent; i < len(sums); i++ {
		skip[i] = true
	}
	frags, err := getAll(len(sums), skip, get)
	if err != nil {
		return err
	}
	pr.kept, pr.seen, pr.stale = map[string]bool{}, map[[32]byte][]string{}, map[string]bool{}
	for i := range sums {
		if i >= sent && !reuse[i] {
			for _, p := range covers[i] {
				pr.stale[p] = true
			}
			continue
		}
		if reuse[i] {
			for _, p := range covers[i] {
				pr.kept[p] = true
			}
			pr.seen[sums[i]] = covers[i]
			continue
		}
		f := frags[i]
		pr.frags = append(pr.frags, f)
		paths := make([]string, 0, len(f.Files))
		for _, file := range f.Files {
			paths = append(paths, file.Path)
		}
		pr.seen[sums[i]] = paths
	}
	return nil
}

// getAll gets the fragments 0..n-1 not skipped, on every core: decoding a first pass's answer
// (3,294 fragments, 32 MiB of JSON on a large TypeScript project) one at a time took 0.5-0.7 s.
// The error is the lowest index's.
func getAll(n int, skip []bool, get func(i int) (*graph.Fragment, error)) ([]*graph.Fragment, error) {
	out := make([]*graph.Fragment, n)
	errs := make([]error, n)
	forEachOnCores(n, func(i int) {
		if !skip[i] {
			out[i], errs[i] = get(i)
		}
	})
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("fragment %d: %w", i, err)
		}
	}
	return out, nil
}

// forEachOnCores calls f(0..n-1) on GOMAXPROCS goroutines and returns when every call has.
func forEachOnCores(n int, f func(i int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
				f(i)
			}
		})
	}
	wg.Wait()
}

// kick starts the exact worker when a member is pending and none runs. Caller holds st.mu.
func (st *wsState) kick() {
	if st.working || st.ws.Extract == nil {
		return
	}
	pending := false
	for _, m := range st.members {
		pending = pending || m.Pending
	}
	if !pending {
		return
	}
	if st.bg && st.svc.busyUnder(st.root) {
		return // after the job (JobFinished)
	}
	ctx, cancel := context.WithCancel(st.svc.ctx)
	st.working, st.loopBg, st.loopCancel = true, st.bg, cancel
	st.idle = make(chan struct{})
	if !st.svc.goBackground(func() { st.exactLoop(ctx) }) {
		st.stopWorking()
	}
}

// stopWorking marks the worker idle. Caller holds st.mu.
func (st *wsState) stopWorking() {
	st.working = false
	pending := false
	for _, m := range st.members {
		pending = pending || m.Pending
	}
	if !pending {
		st.settled = st.svc.cfg.Now()
	}
	if st.loopCancel != nil {
		st.loopCancel()
		st.loopCancel = nil
	}
	clear(st.running)
	clear(st.started)
	clear(st.runKeys)
	close(st.idle)
	st.svc.releaseIfDone(st)
}

// exactLoop runs pending members' exact passes until none is pending.
func (st *wsState) exactLoop(ctx context.Context) {
	for {
		st.mu.Lock()
		jobs := st.takePending()
		w := st.ws
		if len(jobs) == 0 || ctx.Err() != nil {
			if st.yielded(ctx) {
				st.repend(jobs)
			}
			st.stopWorking()
			st.dropColdLinker() // a background refresh's pass: its result may be on disk already
			st.mu.Unlock()
			return
		}
		st.mu.Unlock()
		for i, j := range jobs {
			// A pass takes its turn under the memory budget (heavy.go); a question's goes first.
			endTurn, _, turnErr := st.svc.turn(ctx, st, heavyExact+j.dir, len(j.files), !j.bg)
			// The Go pack type-checks in this process: a smaller heap goal while it does.
			restoreGC := lowGC(exactGOGC)
			start := time.Now()
			st.mu.Lock()
			st.started[j.dir] = start
			st.mu.Unlock()
			res := make([]packResult, 0, len(j.packs))
			var inPack, decoding time.Duration
			for _, pack := range j.packs {
				pr := packResult{pack: pack}
				if len(j.files) > 0 && turnErr == nil {
					params := protocol.ExtractParams{Tier: "exact", Member: j.dir, Files: j.files, Env: j.env[pack], Quick: j.quick[pack], Background: j.bg,
						Held: j.held[pack]}
					t0 := time.Now()
					typed := false
					if w.ExtractFragments != nil {
						var r Typed
						r, typed, pr.err = w.ExtractFragments(ctx, pack, params)
						t1 := time.Now()
						if typed && pr.err == nil {
							pr.diags, pr.partial = r.Diagnostics, r.Partial
							pr.err = st.takeTyped(j.dir, pack, r.Fragments, &pr)
						}
						if typed {
							inPack, decoding = inPack+t1.Sub(t0), decoding+time.Since(t1)
						}
					}
					if !typed {
						var r protocol.ExtractResult
						r, pr.err = w.Extract(ctx, pack, params)
						t1 := time.Now()
						if pr.err == nil {
							pr.diags, pr.partial = r.Diagnostics, r.Partial
							pr.err = st.decodeNew(j.dir, pack, r, j.heldFrom[pack], &pr)
						}
						inPack, decoding = inPack+t1.Sub(t0), decoding+time.Since(t1)
					}
				}
				res = append(res, pr)
			}
			st.mu.Lock()
			if ctx.Err() != nil {
				if st.yielded(ctx) {
					st.repend(jobs[i:]) // what it compiled stays in the build cache
				}
				st.stopWorking()
				st.mu.Unlock()
				restoreGC()
				endTurn()
				return
			}
			t2 := time.Now()
			st.applyExact(j, res, time.Since(start))
			st.touch() // the pass updated the graph: a use
			st.measure()
			if m := st.members[j.dir]; m != nil && m.Err == "" {
				st.svc.log.Info("graph: exact pass", "root", st.root, "member", j.dir, "files", len(j.files), "diagnostics", m.Diagnostics,
					"wall", time.Since(start), "pack", inPack, "take", decoding, "apply", time.Since(t2))
			}
			st.mu.Unlock()
			restoreGC()
			endTurn()
			st.svc.makeRoom(st) // the pass may have grown it past the budget beside the others
			// The pack's type-checking (in this process for the Go pack) left its garbage
			// behind: give it back to the operating system shortly.
			st.svc.freeMemory(false)
		}
	}
}

// takePending turns every pending member into a job. Caller holds st.mu.
func (st *wsState) takePending() []exactJob {
	var jobs []exactJob
	builds := st.svc.buildsUnder(st.root)
	byMember := map[string][]string{}
	for p := range st.files {
		d := exactMemberOf(st.ws, p)
		if m := st.members[d]; m != nil && m.Pending {
			byMember[d] = append(byMember[d], p)
		}
	}
	for d, m := range st.members {
		if !m.Pending {
			continue
		}
		files := byMember[d]
		slices.Sort(files)
		j := exactJob{dir: d, builds: builds, packs: slices.Clone(m.Packs), files: files, env: map[string]map[string]string{}, key: map[string]string{},
			quick: map[string]bool{}, bg: st.loopBg, held: map[string][]string{}, heldFrom: map[string]map[[32]byte][]string{}}
		for _, pack := range j.packs {
			j.env[pack], j.key[pack] = st.passEnv(pack)
			j.quick[pack] = st.passes[d] == 0 && !st.hasExact(st.ws, d, pack)
			j.held[pack], j.heldFrom[pack] = st.heldDigests(d, pack), st.rawSeen[d+"\x00"+pack]
		}
		jobs = append(jobs, j)
		m.Pending = false
		st.running[d], st.runKeys[d] = true, j.key
	}
	slices.SortFunc(jobs, func(a, b exactJob) int { return strings.Compare(a.dir, b.dir) })
	return jobs
}

// heldDigests are the digests (hex, sorted) of the member's last answer from pack whose files all still
// hold that answer's facts for their current content: what a pass may answer by digest. Caller
// holds st.mu.
func (st *wsState) heldDigests(dir, pack string) []string {
	var out []string
	for h, paths := range st.rawSeen[dir+"\x00"+pack] {
		if st.currentFacts(paths, pack) {
			out = append(out, hex.EncodeToString(h[:]))
		}
	}
	slices.Sort(out)
	return out
}

// currentFacts reports whether every file of paths holds pack's exact facts for its current content.
// Caller holds st.mu.
func (st *wsState) currentFacts(paths []string, pack string) bool {
	for _, p := range paths {
		rec := st.files[p]
		k := -1
		if rec != nil {
			k = slices.IndexFunc(rec.Exact, func(r fragRef) bool { return r.Pack == pack })
		}
		if k < 0 || rec.Exact[k].Digest != rec.Digest {
			return false
		}
	}
	return true
}

// applyExact lays one member's exact answer into the linker, file by file: a file's part
// replaces its previous exact facts from that pack when it was read from the file's current
// content; a file the answer does not cover loses that pack's facts. A pack that failed keeps
// its previous facts. Caller holds st.mu.
func (st *wsState) applyExact(j exactJob, res []packResult, wall time.Duration) {
	delete(st.running, j.dir)
	delete(st.started, j.dir)
	delete(st.runKeys, j.dir)
	m := st.members[j.dir]
	if m == nil {
		return // no longer a member with an exact tier
	}
	if !slices.ContainsFunc(res, func(pr packResult) bool { return st.current(j, pr.pack) }) {
		return // every answer is for an environment no longer asked for; the member is pending
	}
	// A quick answer that left files is the first half of a pass: the full pass follows at once
	// (the member is pending again), and only a whole pass is a wall to estimate the next from.
	// A full call's answer is whole whatever it says, so a pack cannot keep the member pending
	// (a background call's partial answer defers the rest to a question, below).
	partial := slices.ContainsFunc(res, func(pr packResult) bool {
		return pr.partial && j.quick[pr.pack] && pr.err == nil && st.current(j, pr.pack)
	})
	// A background pass that left files (what no build compiled) waits for a question instead,
	// unless one came while it ran (the loop no longer yields): the rest then follows at once.
	rest := !partial && j.bg && slices.ContainsFunc(res, func(pr packResult) bool {
		return pr.partial && pr.err == nil && st.current(j, pr.pack)
	})
	m.Rest, m.Deferred = partial || rest, rest && st.loopBg
	if partial || rest && !st.loopBg {
		m.Pending = true
	}
	if !partial {
		if st.passes[j.dir] == 0 {
			m.FirstWall = wall
		} else {
			m.LaterWall = wall
		}
		st.passes[j.dir]++
	}
	st.ensureLinker()
	var errs []string
	transient := true // every failure in it did not reach its end
	diags, first := 0, ""
	changed := false
	for _, pr := range res {
		if !st.current(j, pr.pack) {
			// An asker in another environment came meanwhile (syncEnv dropped these facts' kind
			// and queued a pass in its environment): these facts are not for it.
			continue
		}
		if pr.err != nil {
			errs = append(errs, pr.pack+": "+pr.err.Error())
			transient = transient && transientPass(pr.err)
			if !st.hasExact(st.ws, j.dir, pr.pack) {
				// Nothing kept from an earlier pass: the member's state from this pack (no facts,
				// this failure) is this environment's.
				setEnvKey(m, pr.pack, j.key[pr.pack])
			}
			continue
		}
		setEnvKey(m, pr.pack, j.key[pr.pack])
		for _, d := range pr.diags {
			if d.Severity == protocol.SeverityError || d.Severity == protocol.SeverityWarning {
				if diags == 0 {
					first = d.Message
					if d.Location != nil {
						first = d.Location.File + ": " + first
					}
				}
				diags++
			}
		}
		// A file the checker reported a problem in was not read whole: facts it could not bind
		// are missing, so its exact facts count as partial.
		problem := map[string]bool{}
		for _, d := range pr.diags {
			if d.Location != nil && (d.Severity == protocol.SeverityError || d.Severity == protocol.SeverityWarning) {
				problem[d.Location.File] = true
			}
		}
		parts := map[string]*graph.Fragment{}
		for _, f := range pr.frags {
			for _, part := range f.SplitByFile() {
				if p := part.Files[0].Path; parts[p] == nil {
					parts[p] = part
				}
			}
		}
		st.noteUnasked(j.dir, pr.pack, parts)
		st.rawSeen[j.dir+"\x00"+pr.pack] = pr.seen
		// The parts to lay in, chosen in order; their binary forms are stored on every core
		// (3,294 of them took 0.4 s one at a time); then linked in order.
		type put struct {
			p    string
			rec  *fileRec
			idx  int
			unit string
			part *graph.Fragment
			blob string
			err  error
		}
		var puts []*put
		for _, p := range j.files {
			rec := st.files[p]
			if rec == nil {
				continue // deleted during the pass
			}
			idx := slices.IndexFunc(rec.Exact, func(r fragRef) bool { return r.Pack == pr.pack })
			if pr.kept[p] && parts[p] == nil && idx >= 0 && rec.Exact[idx].Digest == rec.Digest {
				continue // the same fragment as last time, still current
			}
			if pr.stale[p] && parts[p] == nil {
				continue // answered by digest, changed since: pending again, its facts kept
			}
			part := parts[p]
			if part == nil {
				if idx >= 0 {
					st.linker.Remove(rec.Exact[idx].Unit, graph.Exact)
					delete(st.units, rec.Exact[idx].Unit)
					rec.Exact = slices.Delete(rec.Exact, idx, idx+1)
					changed = true
				}
				continue
			}
			if d := part.Files[0].Digest; d != "" && d != rec.Digest {
				continue // the file changed during the pass; it is pending again
			}
			unit := exactUnit(pr.pack, p)
			if part.Unit != unit || problem[p] && !part.Files[0].Partial {
				// A copy: a pack in this process may hand the same fragment over again.
				c := *part
				c.Unit = unit
				if problem[p] {
					c.Files = slices.Clone(c.Files)
					c.Files[0].Partial = true
				}
				part = &c
			}
			puts = append(puts, &put{p: p, rec: rec, idx: idx, unit: unit, part: part})
		}
		forEachOnCores(len(puts), func(i int) { puts[i].blob, puts[i].err = encode(st.svc.blobs, puts[i].part) })
		for _, u := range puts {
			p, rec, idx, unit, part, blob := u.p, u.rec, u.idx, u.unit, u.part, u.blob
			if u.err != nil {
				st.svc.log.Warn("graph: storing an exact fragment", "path", p, "err", u.err)
				continue
			}
			if idx >= 0 && rec.Exact[idx].Blob == blob && rec.Exact[idx].Digest == rec.Digest {
				continue // the same facts (fragments encode canonically): nothing to relink
			}
			st.units[unit] = blob
			if err := st.linker.Put(part); err != nil {
				st.svc.log.Warn("graph: linking an exact fragment", "unit", unit, "err", err)
				delete(st.units, unit)
				continue
			}
			ref := fragRef{Unit: unit, Pack: pr.pack, Digest: rec.Digest, Blob: blob,
				NoFacts: len(part.Decls)+len(part.Refs)+len(part.Mentions)+len(part.Anchors) == 0}
			if ref.NoFacts != (idx >= 0 && rec.Exact[idx].NoFacts) {
				st.noBuildFiles, st.leftDirs = nil, nil
			}
			if idx >= 0 {
				rec.Exact[idx] = ref
			} else {
				rec.Exact = append(rec.Exact, ref)
			}
			changed = true
		}
	}
	m.ExactAt = st.svc.cfg.Now()
	if !partial {
		m.ExactWall = wall
	}
	m.Err, m.Diagnostics, m.FirstDiag = strings.Join(errs, "; "), diags, first
	m.Transient = len(errs) > 0 && transient
	m.FailedIn, m.FailedAfter = "", 0
	if len(errs) > 0 {
		m.FailedIn, m.FailedAfter = st.svc.id, j.builds
	}
	if len(errs) > 0 {
		st.svc.log.Warn("graph: exact pass failed", "root", st.root, "member", j.dir, "err", m.Err)
	}
	if changed {
		if g, err := st.linked(); err == nil {
			st.graph = g
			st.warmLater()
		}
	}
	st.persistLater()
}

// setEnvKey records that m's facts from pack are of the environment with identity key.
func setEnvKey(m *memberRec, pack, key string) {
	if m.Env == nil {
		m.Env = map[string]string{}
	}
	m.Env[pack] = key
}

// current reports whether j's pass of pack ran in the environment the pack's next pass would run
// in. Caller holds st.mu.
func (st *wsState) current(j exactJob, pack string) bool {
	_, want := st.passEnv(pack)
	return j.key[pack] == want
}
