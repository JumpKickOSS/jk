package pack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/protocol"
)

// The plan cache keeps a pack's planning answers (member/read, deps/resolve in frozen mode,
// plan/actions) and its test/collect answers, so that a build whose inputs did not move is planned
// without the pack's host: a no-op after the host idled out starts no runtime process.
//
// An answer is reused only for the same request (its JSON, the streaming token aside) to a pack
// of the same identity (jkd's version, the platform, offline, the descriptor the host last gave,
// the stamps of every file in the pack's directory) in the same workspace, and only while every
// file and tree it depends on is as it was: those the descriptor's planCache names, resolved
// against each member the request names, and those the answer reports (Reads). A file is checked
// by its stamp, and by its content when the stamp moved or was too close to the write to vouch for
// it; a tree by the stamp of every directory below it (an entry added or removed moves its
// directory's stamp), and by the directory's listing when that stamp was racy or has moved (a file
// written by a rename over it, as sed -i and most editors save, moves its directory's stamp and
// leaves its entries as they were); a stamp tree (files only ever renamed into place whose content
// an answer reads: git's refs) by every directory's stamp alone, so a rename there is a change; a
// dir (a directory
// of scripts) by its own stamp and each of its files', not a walk. A pack that
// declares no planCache is never cached, nor is an answer that says it is uncacheable, a
// deps/resolve that moved the lock, a plan/actions made while its pack's resolution moved, one
// holding a step kind the descriptor names uncached, or one holding an input given by digest
// (content the plan read) without reporting its reads.
// test/collect answers are keyed by the content of the reports they read.

const (
	// planMemoMax bounds the entries kept per manager; past it the least recently used go.
	planMemoMax = 4096
	// treeMaxDirs bounds the directories one tree may stamp; a larger tree is not cached.
	treeMaxDirs = 50000
	// packDirMaxFiles bounds the files of a pack's directory stamped for its identity.
	packDirMaxFiles = 5000
)

// PlanCacheStats counts the plan cache's answers since the manager started.
type PlanCacheStats struct {
	Hits, Misses, Stored int64
	// Settled counts entries re-stamped in the background once their racy inputs settled.
	Settled int64
	// Loaded counts the entries read from the file an earlier daemon kept (keep.go); a hit on one
	// is a hit like any other.
	Loaded int64
	// Entries and Bytes are what the cache holds now; Reports of the entries are test/collect
	// answers (kept by the reports' content, not by stamps).
	Entries, Reports int
	Bytes            int64
}

type planMemo struct {
	mu      sync.Mutex
	entries map[string]*memoEntry
	stats   PlanCacheStats
	idents  map[string]string // pack -> its identity as the last plan took it (test/collect's keys)
	// homes are the installs the last job with an environment chose for a host or a pool
	// (Manager.hostHome); the file keeps them.
	homes map[hostRequest]string
	// after starts a settle's countdown; time.AfterFunc. Tests run the settle when they choose.
	after func(time.Duration, func()) *time.Timer
	// keep is the file the entries are kept in across daemons; nil keeps them in memory only.
	keep *memoKeep
}

type memoEntry struct {
	result []byte
	stamps *stampSet
	used   time.Time
	// private: the answer holds a secret value of the request's environment (secretIn); it is
	// reused in memory and never written to the file.
	private bool
}

func newPlanMemo() *planMemo {
	return &planMemo{entries: map[string]*memoEntry{}, idents: map[string]string{}, homes: map[hostRequest]string{}, after: time.AfterFunc}
}

// hostRequest is what a pack asks of the install its host, or a pool of it, runs on.
type hostRequest struct{ kind, request string }

// chosenHome is the install the last job chose for the request; "" when none is known.
func (pm *planMemo) chosenHome(kind, request string) string {
	pm.load()
	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.homes[hostRequest{kind, request}]
}

// choseHome notes the install a job chose for the request.
func (pm *planMemo) choseHome(kind, request, home string) {
	pm.load()
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if q := (hostRequest{kind, request}); pm.homes[q] != home {
		pm.homes[q] = home
		pm.changed()
	}
}

// get returns the stored answer under key when its stamps still hold; a stale entry is dropped.
func (pm *planMemo) get(key string, now time.Time) ([]byte, bool) {
	b, ok, _, _ := pm.lookup(key, now)
	return b, ok
}

// lookup is get, with why it missed: no entry under the key, or the input that moved, and then the
// answer it dropped.
func (pm *planMemo) lookup(key string, now time.Time) ([]byte, bool, string, []byte) {
	pm.load()
	pm.mu.Lock()
	e := pm.entries[key]
	pm.mu.Unlock()
	if e == nil {
		pm.count(func(s *PlanCacheStats) { s.Misses++ })
		return nil, false, "no entry for this request and identity", nil
	}
	var ok bool
	var fresh *stampSet
	pm.mu.Lock()
	stamps := e.stamps
	pm.mu.Unlock()
	if stamps != nil {
		ok, fresh = stamps.check()
	}
	if stamps != nil && !ok {
		why := "an input moved"
		if planCacheDebug {
			why += ": " + stamps.moved()
		}
		pm.mu.Lock()
		if pm.entries[key] == e {
			delete(pm.entries, key)
			pm.changed()
		}
		pm.mu.Unlock()
		pm.count(func(s *PlanCacheStats) { s.Misses++ })
		return nil, false, why, e.result
	}
	pm.mu.Lock()
	e.used = now
	if fresh != nil {
		e.stamps = fresh
		pm.changed()
	}
	pm.stats.Hits++
	pm.mu.Unlock()
	return e.result, true, "", nil
}

func (pm *planMemo) put(key string, result []byte, st *stampSet, now time.Time, private bool) {
	pm.load()
	pm.mu.Lock()
	defer pm.mu.Unlock()
	e := &memoEntry{result: result, stamps: st, used: now, private: private}
	pm.entries[key] = e
	pm.stats.Stored++
	pm.changed()
	if st.racy() {
		pm.settleLater(key, e, 0)
	}
	if len(pm.entries) <= planMemoMax {
		return
	}
	keys := make([]string, 0, len(pm.entries))
	for k := range pm.entries {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return pm.entries[keys[i]].used.Before(pm.entries[keys[j]].used) })
	for _, k := range keys[:len(keys)-planMemoMax*3/4] {
		delete(pm.entries, k)
	}
}

// settleTries bounds how often one entry is settled again while an input it read keeps moving.
const settleTries = 3

// settleLater checks entry e again once its racy inputs have left the racy window, in the
// background, and keeps the set that check stamps: an input written just before the plan read it
// (a checkout or copy right before a build) is then verified by content once, off the next
// build's path, instead of by that build. An input that moved is left for get to find.
func (pm *planMemo) settleLater(key string, e *memoEntry, tries int) {
	w := e.stamps.settleAfter()
	pm.after(w+w/8+10*time.Millisecond, func() {
		pm.mu.Lock()
		st := e.stamps
		live := pm.entries[key] == e
		pm.mu.Unlock()
		if !live || st == nil {
			return
		}
		ok, fresh := st.check()
		pm.mu.Lock()
		defer pm.mu.Unlock()
		if !ok || fresh == nil || pm.entries[key] != e || e.stamps != st {
			return
		}
		e.stamps = fresh
		pm.stats.Settled++
		pm.changed()
		if fresh.racy() && tries+1 < settleTries {
			pm.settleLater(key, e, tries+1)
		}
	})
}

// racy reports whether a check of s would read some input's content or listing again: a file or
// directory that changed too close to when s was stamped for its stamp to vouch for it.
func (s *stampSet) racy() bool {
	if s == nil {
		return false
	}
	for _, f := range s.files {
		if f.exists && f.stamp.Racy(s.taken, s.win(f.stamp)) {
			return true
		}
	}
	for _, d := range s.dirs {
		if d.listed {
			return true
		}
	}
	return false
}

func (pm *planMemo) count(f func(*PlanCacheStats)) {
	pm.mu.Lock()
	f(&pm.stats)
	pm.mu.Unlock()
}

// PlanCacheStats reports the plan cache's counters.
func (m *Manager) PlanCacheStats() PlanCacheStats {
	m.memo.mu.Lock()
	defer m.memo.mu.Unlock()
	st := m.memo.stats
	st.Entries = len(m.memo.entries)
	for _, e := range m.memo.entries {
		st.Bytes += int64(len(e.result))
		if e.stamps == nil {
			st.Reports++
		}
	}
	return st
}

// planCacheDecl is what the pack declares for the plan cache: the live descriptor's, else its
// on-disk descriptor's (pack.json may declare it for a host that does not say yet).
func (h *Host) planCacheDecl(d protocol.Descriptor) *protocol.PlanCacheDecl {
	if d.PlanCache != nil {
		return d.PlanCache
	}
	if h.disk != nil {
		return h.disk.PlanCache
	}
	return nil
}

// planDescriptor is the descriptor a plan works from. A pack whose answers may be cached is
// planned from the descriptor its host last gave, without starting it again; any other pack's
// host is started (as Describe does).
func (h *Host) planDescriptor(ctx context.Context) (protocol.Descriptor, error) {
	d := h.known(ctx)
	if d != nil && h.planCacheDecl(*d) != nil {
		return *d, nil
	}
	return h.Describe(ctx)
}

// packIdentity digests what the pack's answers depend on besides the request and the declared
// inputs: jkd, the platform, the workspace, the descriptor, and the files of the pack's directory
// (its jars or binaries, rebuilt in place under the same version). "" when it cannot be taken.
func (m *Manager) packIdentity(h *Host, d protocol.Descriptor) string {
	hs := sha256.New()
	desc, _ := json.Marshal(d)
	launch := []byte(nil)
	if h.disk != nil {
		launch, _ = json.Marshal(h.disk.Host)
	}
	launch = append(launch, h.runtime()...)
	for _, s := range [][]byte{[]byte(m.cfg.JkdVersion), []byte(m.cfg.Platform.OS + "/" + m.cfg.Platform.Arch),
		[]byte(m.cfg.WorkspaceRoot), []byte(boolWord(m.cfg.Offline)), []byte(h.name), desc, launch} {
		hs.Write(s)
		hs.Write([]byte{0})
	}
	if h.inproc == nil && h.disk != nil && !stampPackFiles(hs, h.dir(), h.disk) {
		return ""
	}
	return hex.EncodeToString(hs.Sum(nil))
}

// stampPackFiles writes the stamp of every file of the pack's directory dir (its identity paths,
// else the whole directory) into hs; false when they cannot be taken. A pack without a directory
// writes nothing.
func stampPackFiles(hs hash.Hash, dir string, disk *Descriptor) bool {
	var buf [48]byte
	return eachPackFile(dir, disk, func(root string) {
		hs.Write([]byte(root + "\x00absent\x00")) // its absence is part of the identity
	}, func(p string) error {
		st, _, err := fstamp.Stat(p)
		if err != nil {
			return err
		}
		hs.Write([]byte(p))
		hs.Write(st.Append(buf[:0]))
		return nil
	})
}

// eachPackFile calls file for every file that identifies the pack in dir (the descriptor's identity
// paths, else the whole directory), in one order, and absent for an identity path that is not there;
// hidden directories below the pack's own are skipped. false when a file or a directory cannot be
// read, or they are more than packDirMaxFiles. A pack without a directory has none.
func eachPackFile(dir string, disk *Descriptor, absent func(root string), file func(p string) error) bool {
	if dir == "" {
		return true
	}
	roots := []string{dir}
	if len(disk.Identity) > 0 {
		roots = roots[:0]
		for _, rel := range disk.Identity {
			roots = append(roots, filepath.Join(dir, filepath.FromSlash(rel)))
		}
	}
	n := 0
	for _, root := range roots {
		if _, serr := os.Lstat(root); serr != nil {
			absent(root)
			continue
		}
		err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if p != dir && strings.HasPrefix(e.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if n++; n > packDirMaxFiles {
				return errTooMany
			}
			return file(p)
		})
		if err != nil {
			return false
		}
	}
	return true
}

var errTooMany = errors.New("too many entries")

func boolWord(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// memoKey is the key of one planning request: method, pack identity, the request's JSON.
func memoKey(method, ident string, params any) (string, bool) {
	b, err := json.Marshal(params)
	if err != nil || ident == "" {
		return "", false
	}
	hs := sha256.New()
	hs.Write([]byte(method))
	hs.Write([]byte{0})
	hs.Write([]byte(ident))
	hs.Write([]byte{0})
	hs.Write(b)
	return hex.EncodeToString(hs.Sum(nil)), true
}

// planSession is the plan cache's state for one Manager.Plan: the live calls each pack's answers
// stood in for, replayed to its host before it is asked anything else, so that a host that keeps
// what earlier requests told it (the members read, the resolution) answers as a host asked from
// the start would.
type planSession struct {
	bypass bool // answer nothing from the cache (a replay disagreed with it)

	// telling is held while member reads are replayed for a login (tellMembers), which several
	// downloads may ask for at once; it guards what follows. The plan alone adds to deferred, before
	// anything else has the session.
	telling  sync.Mutex
	deferred map[string][]deferredCall
	stale    map[string]error // pack -> the *errStaleCache of a member read replayed for a login
}

type deferredCall struct {
	method string
	cached []byte
	// live asks the host, for the plan (its environment, its hold on the workspace); a cancel ends
	// it, and the plan's own end does not: a background download outlives its job.
	live func(cancel context.Context) ([]byte, error)
}

// errStaleCache is a replayed request whose live answer differs from the one the cache gave.
type errStaleCache struct{ pack, method string }

func (e *errStaleCache) Error() string {
	return "pack " + e.pack + ": the cached " + e.method + " answer differs from the host's"
}

// planCall is one planning request through the plan cache. dirs are the directories of the
// members the request names (the declared member-relative inputs resolve against each). call asks
// the host and fills result; reads returns what the answer reported it read. read is what the
// member/read answers of the members the request names reported: the host answers about a member
// from its reading of it, so an answer built on that reading depends on what it read too. lookup
// says whether a stored answer may be used for this request, keep (after a live call) whether its
// answer may be stored. It reports whether the answer came from the cache.
func (m *Manager) planCall(ctx context.Context, ps *planSession, h *Host, d protocol.Descriptor, ident, method string, dirs []string,
	params, result any, lookup bool, keep func() bool, call func(context.Context) error, reads func() *protocol.PlanReads, read ...*protocol.PlanReads) (bool, error) {
	if phases.On() {
		inner, t0 := call, time.Now()
		call = func(ctx context.Context) error {
			t1 := time.Now()
			err := inner(ctx)
			phases.Mark("plan.call", t1, "method", method, "pack", h.name, "sinceLookupUs", t1.Sub(t0).Microseconds())
			return err
		}
	}
	decl := h.planCacheDecl(d)
	key, ok := memoKey(method, ident, params)
	if decl == nil || !ok {
		return false, m.callAfterReplay(ctx, ps, h.name, call)
	}
	now := m.cfg.Clock.Now()
	var dropped []byte
	if lookup && !ps.bypass {
		b, ok, why, stale := m.memo.lookup(key, now)
		dropped = stale
		if !ok && planCacheDebug {
			debugCache("pack %s: %s not reused: %s", h.name, method, why)
		}
		if ok && json.Unmarshal(b, result) == nil {
			ps.deferred[h.name] = append(ps.deferred[h.name], deferredCall{method: method, cached: b, live: func(cancel context.Context) ([]byte, error) {
				ctx, end := context.WithCancel(context.WithoutCancel(ctx))
				defer end()
				defer context.AfterFunc(cancel, end)()
				if err := call(ctx); err != nil {
					return nil, err
				}
				return json.Marshal(result)
			}})
			return true, nil
		}
	}
	if m.cfg.NoPlanCache {
		return false, m.callAfterReplay(ctx, ps, h.name, call)
	}
	st := newStampSet(time.Now(), m.cfg.OutputRoot)
	declared := st.addDecl(decl, dirs, m.cfg.WorkspaceRoot, m.cfg.Home)
	if err := m.callAfterReplay(ctx, ps, h.name, call); err != nil {
		return false, err
	}
	if planCacheDebug && dropped != nil {
		if b, err := json.Marshal(result); err == nil {
			debugCache("pack %s: %s asked again: %s", h.name, method, answerDiff(dropped, b))
		}
	}
	r := reads()
	notKept := func(why string) (bool, error) {
		if planCacheDebug {
			debugCache("pack %s: %s not kept: %s", h.name, method, why)
		}
		return false, nil
	}
	switch {
	case answerFailed(result):
		// What an error rests on may be what no stamp names: a directory that refused, a tool
		// that was missing. The price is the host's answer at every ask, of a build or of an
		// editor that reads a broken member, until the error is mended.
		return notKept("it holds an error")
	case r != nil && r.Uncacheable != "":
		return notKept("uncacheable: " + r.Uncacheable)
	case !keep():
		return notKept("the answer moved something")
	case !declared:
		return notKept("a declared input could not be stamped")
	case !st.holds():
		return notKept("an input moved while the pack read it: " + st.moved()) // not reusable
	}
	for _, r := range append([]*protocol.PlanReads{r}, read...) {
		if r == nil {
			continue
		}
		if why := st.addReported(r); why != "" {
			return notKept(why)
		}
	}
	if res, ok := result.(*protocol.ResolveResult); ok && !st.addPackageFiles(res) {
		return notKept("a package copy could not be stamped")
	}
	if pr, ok := result.(*protocol.PlanResult); ok {
		for _, a := range pr.Actions {
			if slices.Contains(decl.UncachedKinds, a.Kind) {
				return notKept("it holds " + a.Kind)
			}
			// An input given by digest is content the plan read: without reads naming what it
			// read, nothing would see that content change.
			for _, in := range a.Inputs {
				if in.Digest != "" && r == nil {
					return notKept(a.ID + " has an input by digest and the answer reports no reads")
				}
			}
		}
	}
	b, err := json.Marshal(result)
	if err != nil {
		return false, nil
	}
	private := SecretsOf(ctx).InJSON(b) || secretIn(params, b, append([]string{m.cfg.WorkspaceRoot}, dirs...))
	m.memo.put(key, b, st, now, private)
	return false, nil
}

// answerFailed reports whether a planning answer holds an error diagnostic.
func answerFailed(result any) bool {
	switch r := result.(type) {
	case *protocol.MemberReadResult:
		return anyError(r.Diagnostics)
	case *protocol.ResolveResult:
		return anyError(r.Diagnostics)
	case *protocol.PlanResult:
		return anyError(r.Diagnostics)
	}
	return false
}

func anyError(ds []protocol.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d protocol.Diagnostic) bool { return d.Severity == protocol.SeverityError })
}

// callAfterReplay replays to the host what the cache answered for it in this plan, then calls.
// A replayed answer that differs from the cached one fails with *errStaleCache.
func (m *Manager) callAfterReplay(ctx context.Context, ps *planSession, pack string, call func(context.Context) error) error {
	if err := m.replayAll(ctx, ps, pack); err != nil {
		return err
	}
	return call(ctx)
}

// replayAll replays to pack's host what the cache answered for it in ps and it was not told since.
func (m *Manager) replayAll(ctx context.Context, ps *planSession, pack string) error {
	ps.telling.Lock()
	stale, calls := ps.stale[pack], ps.deferred[pack]
	delete(ps.stale, pack)
	delete(ps.deferred, pack)
	ps.telling.Unlock()
	if stale != nil {
		return stale
	}
	for _, c := range calls {
		if err := replay(ctx, pack, c); err != nil {
			var stale *errStaleCache
			if errors.As(err, &stale) {
				m.logf("%v; planning again without the cache", err)
			}
			return err
		}
	}
	return nil
}

// replay asks the host what the cache answered: *errStaleCache when it now answers otherwise.
func replay(ctx context.Context, pack string, c deferredCall) error {
	live, err := c.live(ctx)
	if err == nil && !sameAnswer(c.cached, live) {
		err = &errStaleCache{pack: pack, method: c.method}
	}
	return err
}

// tellMembers replays to pack's host the member reads plan took from the plan cache, once: a host
// started since those answers were made knows of no member, so of no repository one declares and no
// login beside it. A read the host now answers otherwise has told it all the same: the plan runs
// on, and Prime says so. A read that failed is asked again, with those after it, by the next login.
func (m *Manager) tellMembers(ctx context.Context, plan *Plan, pack string) error {
	if plan.session == nil {
		return nil
	}
	ps := plan.session
	ps.telling.Lock()
	defer ps.telling.Unlock()
	for len(ps.deferred[pack]) > 0 {
		c := ps.deferred[pack][0]
		if c.method != "member/read" { // a plan reads every member before it asks for more
			return nil
		}
		err := replay(ctx, pack, c)
		var stale *errStaleCache
		if errors.As(err, &stale) {
			m.logf("%v", err)
			if ps.stale == nil {
				ps.stale = map[string]error{}
			}
			ps.stale[pack] = err
		} else if err != nil {
			return err
		}
		ps.deferred[pack] = ps.deferred[pack][1:]
	}
	return nil
}

// answerDiff says, for the debug log, whether two answers are the same, else the first place they
// differ.
func answerDiff(a, b []byte) string {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return "an answer does not parse"
	}
	if d := firstDiff("", x, y); d != "" {
		return "the answer differs at " + d
	}
	return "the same answer"
}

func firstDiff(at string, x, y any) string {
	switch xv := x.(type) {
	case map[string]any:
		yv, ok := y.(map[string]any)
		if !ok {
			return at
		}
		keys := slices.Sorted(maps.Keys(xv))
		for k := range yv {
			if _, ok := xv[k]; !ok {
				keys = append(keys, k)
			}
		}
		for _, k := range keys {
			if d := firstDiff(at+"."+k, xv[k], yv[k]); d != "" {
				return d
			}
		}
		return ""
	case []any:
		yv, ok := y.([]any)
		if !ok || len(xv) != len(yv) {
			return fmt.Sprintf("%s (length or kind)", at)
		}
		for i := range xv {
			if d := firstDiff(fmt.Sprintf("%s[%d]", at, i), xv[i], yv[i]); d != "" {
				return d
			}
		}
		return ""
	}
	if !reflect.DeepEqual(x, y) {
		return fmt.Sprintf("%s: %.120v -> %.120v", at, x, y)
	}
	return ""
}

// sameAnswer says whether a replayed answer is the one the cache holds. What an answer says it read
// (its reads) is left out: that tells the cache what to stamp, not what the host answered, and it
// can name more on a later call with the same answer (a file that has since appeared and that a
// read now takes into account), while the inputs the cached answer was kept on still hold.
func sameAnswer(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	for _, v := range []any{x, y} {
		if o, ok := v.(map[string]any); ok {
			delete(o, "reads")
		}
	}
	return reflect.DeepEqual(x, y)
}

// collectCall is test/collect through the plan cache: for a pack that declares planCache its answer
// is a function of the report bytes, so it is kept under their digests.
func (m *Manager) collectCall(ctx context.Context, h *Host, p protocol.CollectParams, r *protocol.CollectResult) error {
	call := func() error { return h.Call(ctx, "test/collect", p, r) }
	d, err := h.descriptor(ctx)
	if err != nil || h.planCacheDecl(d) == nil || m.cfg.NoPlanCache {
		return call()
	}
	type keyed struct {
		protocol.CollectParams
		Digests []string `json:"digests"`
	}
	k := keyed{CollectParams: p}
	for _, f := range p.Reports {
		dg, err := reportDigest(f)
		if err != nil {
			return call()
		}
		k.Digests = append(k.Digests, dg)
	}
	m.memo.mu.Lock()
	ident := m.memo.idents[h.name]
	m.memo.mu.Unlock()
	key, ok := memoKey("test/collect", ident, k)
	if !ok {
		return call()
	}
	now := m.cfg.Clock.Now()
	if b, ok := m.memo.get(key, now); ok && json.Unmarshal(b, r) == nil {
		return nil
	}
	if err := call(); err != nil {
		return err
	}
	if b, err := json.Marshal(r); err == nil {
		m.memo.put(key, b, nil, now, SecretsOf(ctx).InJSON(b)) // a report's text may hold one
	}
	return nil
}

// reportDigest digests a report: a file's content, or a directory's files (names and content).
// Files go through the digest memo (sumFile): a replay of an unchanged report reads it by stat.
func reportDigest(p string) (string, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return filesum.Sum(p, fi)
	}
	hs := sha256.New()
	n := 0
	err = filepath.WalkDir(p, func(q string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		if n++; n > packDirMaxFiles {
			return errTooMany
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		var dg string
		if info.Mode().IsRegular() {
			dg, err = filesum.Sum(q, info)
		} else { // a link: its target's content, read whole
			var d cas.Digest
			d, _, err = cas.SumFile(q)
			dg = d.String()
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p, q)
		hs.Write([]byte(filepath.ToSlash(rel)))
		hs.Write([]byte{0})
		hs.Write([]byte(dg))
		return nil
	})
	return hex.EncodeToString(hs.Sum(nil)), err
}

// stampSet is what one cached answer depends on: files by stamp and content, directories by
// stamp and listing.
type stampSet struct {
	taken time.Time
	// window is the racy window the set was stamped under (racyWindow then: negative for each
	// entry's file system's, win): a background settle reads it, never the package variable.
	window time.Duration
	// devWin, for a set read from the plan cache's file, is the racy window each device had when
	// the set was written there (a window <0 takes it per entry): the window is the file
	// system's, and an entry whose stamp still holds is on that same file system. A device it
	// does not name takes fstamp.WindowFor.
	devWin map[uint64]time.Duration
	skip   string // the output root: never part of a tree
	files  map[string]fileStamp
	dirs   map[string]dirStamp
	// copies are the package copies on this machine an answer names: by stat, and by the digest
	// the answer gives them when the stat moved (another resolve placing the same bytes again).
	copies map[string]copyStamp
	// holders are the searches for directories that hold an entry, by what each found.
	holders map[search]cas.Digest
	// listed are the directories stamped as a listing alone: a tree over one still walks below it.
	listed map[string]bool
	// now is the clock a check compares the entries' change times with; time.Now. Tests move it
	// past the racy window instead of waiting it out.
	now func() time.Time
}

type copyStamp struct {
	stamp fstamp.Stamp
	want  cas.FileDigest // Alg "" when the answer gave no digest jkd reads: the stat alone decides
}

// holds reports whether the copy at p is still the bytes the answer named, and its stamp now.
func (c copyStamp) holds(p string) (bool, fstamp.Stamp) {
	st, _, err := fstamp.Stat(p)
	if err != nil {
		return false, st
	}
	if st == c.stamp {
		return true, st
	}
	return c.want.Alg != "" && c.want.Holds(p), st
}

type fileStamp struct {
	exists bool
	stamp  fstamp.Stamp
	digest cas.Digest
	// untrusted is why jkd refuses the file as a trust list ([trustRefusal]), "" for every other
	// file and a list it takes.
	untrusted string
}

// trustRefusal is why jkd would serve no entry of p, when p is a plugin trust list (trust/plugins),
// and "" otherwise. An answer over the list depends on who may write it (owner, mode or ACL, its
// directory's too on Windows) as much as on its bytes, and a permission alone moves neither the
// bytes nor, for a directory's, the file's stamp: a check asks again each time.
func trustRefusal(p string) string {
	if filepath.Base(p) != trust.PluginsFileName {
		return ""
	}
	if _, err := trust.LoadPlugins(filepath.Dir(p)); err != nil {
		return err.Error()
	}
	return ""
}

type dirStamp struct {
	exists bool
	stamp  fstamp.Stamp
	// listing is the digest of the entries' names and kinds (listingDigest) as stamped: what a
	// check compares when the stamp moved. Zero for a set kept by a daemon that did not take it,
	// which then never matches.
	listing cas.Digest
	listed  bool // the stamp was racy: every check reads the listing again
	// exact: the directory is in a stamp tree (PlanCacheDecl.StampTrees), and its stamp moving is
	// a change whatever its entries: what is renamed into place there is content an answer read.
	exact bool
	// refused: the directory, or one above it, may not be read. That is a state like its absence:
	// it holds while the directory refuses. stamp is that of what could be seen of it.
	refused bool
}

// win is the racy window of an entry of stamp st: the set's, else its file system's.
func (s *stampSet) win(st fstamp.Stamp) time.Duration {
	if s.window >= 0 {
		return s.window
	}
	if w, ok := s.devWin[st.Dev]; ok {
		return w
	}
	return fstamp.WindowFor(st)
}

// settleAfter is how long after the set was stamped every racy entry has left its window.
func (s *stampSet) settleAfter() time.Duration {
	if s.window >= 0 {
		return s.window
	}
	var w time.Duration
	for _, f := range s.files {
		if f.exists && f.stamp.Racy(s.taken, s.win(f.stamp)) {
			w = max(w, s.win(f.stamp))
		}
	}
	for _, d := range s.dirs {
		if d.listed {
			w = max(w, s.win(d.stamp))
		}
	}
	return w
}

func newStampSet(taken time.Time, skip string) *stampSet {
	return &stampSet{taken: taken, window: filesum.RacyWindow(), skip: skip, files: map[string]fileStamp{}, dirs: map[string]dirStamp{}, copies: map[string]copyStamp{}, holders: map[search]cas.Digest{}, listed: map[string]bool{}, now: time.Now}
}

// addDecl stamps the declared files and trees for every directory; false when one cannot be.
func (s *stampSet) addDecl(decl *protocol.PlanCacheDecl, dirs []string, root, home string) bool {
	resolve := func(pp protocol.PlanPath) []string {
		rel := filepath.FromSlash(pp.Path)
		switch pp.Base {
		case protocol.PlanBaseWorkspace, protocol.PlanBaseHome:
			base := root
			if pp.Base == protocol.PlanBaseHome {
				base = home
			}
			if base == "" {
				return nil
			}
			return []string{filepath.Join(base, rel)}
		}
		out := make([]string, 0, len(dirs))
		for _, d := range dirs {
			out = append(out, filepath.Join(d, rel))
		}
		return out
	}
	for _, f := range decl.Files {
		for _, p := range resolve(f) {
			if !s.addFile(p) {
				return false
			}
		}
	}
	for _, t := range decl.Trees {
		for _, p := range resolve(t) {
			if !s.addTree(p) {
				return false
			}
		}
	}
	for _, t := range decl.StampTrees {
		for _, p := range resolve(t) {
			if !s.addStampTree(p) {
				return false
			}
		}
	}
	for _, d := range decl.Dirs {
		for _, p := range resolve(d) {
			if !s.addDir(p) {
				return false
			}
		}
	}
	return true
}

// addReported stamps what an answer said it read, after the answer: a file written since the
// request was sent (or too close to it to tell) makes the answer unfit to keep, unless the answer
// gives the content it read and the file still holds it; a file that no longer holds the content
// the answer gives does too: why says which ("" when it may be kept).
func (s *stampSet) addReported(r *protocol.PlanReads) (why string) {
	fresh := func(st fstamp.Stamp) bool { return !st.Changed().Before(s.taken.Add(-s.win(st))) }
	for _, p := range r.Files {
		if !filepath.IsAbs(p) || !s.addFile(p) {
			return "the file " + p + " could not be stamped"
		}
		f := s.files[filepath.Clean(p)]
		if read, ok := r.Digests[p]; ok {
			if !f.exists || "sha256:"+f.digest.String() != read {
				return "the file " + p + " no longer holds what the pack read"
			}
			continue // judged by the content it read, whenever it was written
		}
		if f.exists && fresh(f.stamp) {
			return "the file " + p + " was written during the plan"
		}
	}
	// Only the directories the reported trees add are judged fresh here: the declared ones were
	// stamped before the call, and holds() has already vouched for them (a fresh declared tree,
	// a cold build's just-written sources, must not keep every answer that reports reads out).
	before := make(map[string]bool, len(s.dirs))
	for d := range s.dirs {
		before[d] = true
	}
	for _, p := range r.Trees {
		if !filepath.IsAbs(p) || !s.addTree(p) {
			return "the tree " + p + " could not be stamped"
		}
	}
	for _, p := range r.Listings {
		if !filepath.IsAbs(p) || !s.addListing(p) {
			return "the directory " + p + " could not be listed"
		}
	}
	for _, h := range r.Holders {
		if !filepath.IsAbs(h.Dir) || h.Entry == "" {
			return "the search of " + h.Dir + " names no directory or no entry"
		}
		q := search{dir: h.Dir, entry: h.Entry}
		now, err := q.run()
		if err != nil {
			return "the directory " + h.Dir + " could not be searched"
		}
		if !slices.Equal(now.held, slices.Sorted(slices.Values(h.Held))) {
			return "which directories of " + h.Dir + " hold " + h.Entry + " changed during the plan"
		}
		for _, p := range now.paths {
			if st, _, err := fstamp.Stat(p); err == nil && fresh(st) || freshLink(p, fresh) {
				return "the directory " + p + " changed during the plan"
			}
		}
		s.holders[q] = now.digest
	}
	for _, p := range r.Dirs {
		if !filepath.IsAbs(p) || !s.addDir(p) {
			return "the directory " + p + " could not be read"
		}
		for f, st := range s.files {
			if filepath.Dir(f) == filepath.Clean(p) && st.exists && fresh(st.stamp) {
				return "the file " + f + " was written during the plan"
			}
		}
	}
	for p, d := range s.dirs {
		if !before[p] && (d.exists || d.refused) && (fresh(d.stamp) || freshLink(p, fresh)) {
			return "the directory " + p + " changed during the plan"
		}
	}
	return ""
}

// addPackageFiles stamps the copies on this machine a resolution names (file: URLs): the answer
// points the fetch at them, so one that went away, or holds other bytes than the digest the answer
// gives, makes it stale. A copy is keyed by that digest, not by its file's times: one replaced by
// the same bytes (a concurrent resolve placing the package again) still holds.
func (s *stampSet) addPackageFiles(r *protocol.ResolveResult) bool {
	for _, pkg := range r.Packages {
		for _, f := range pkg.Files {
			p, ok := fileURLPath(f.URL)
			if !ok {
				continue
			}
			if !filepath.IsAbs(p) {
				return false
			}
			if _, seen := s.copies[p]; seen {
				continue
			}
			st, _, err := fstamp.Stat(p)
			if err != nil {
				return false
			}
			want, _ := cas.ParseFileDigest(f.Digest)
			s.copies[p] = copyStamp{stamp: st, want: want}
		}
	}
	return true
}

// fileURLPath is the local path a file: URL names (file:///C:/a%20b/x.jar is C:\a b\x.jar on
// Windows); ok is false for another scheme.
func fileURLPath(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		return "", false
	}
	p := u.Path
	if len(p) > 2 && p[0] == '/' && p[2] == ':' { // /C:/... is a Windows drive path
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p)), true
}

func (s *stampSet) addFile(p string) bool {
	p = filepath.Clean(p)
	if _, ok := s.files[p]; ok {
		return true
	}
	st, fi, err := fstamp.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		s.files[p] = fileStamp{}
		return true
	}
	if err != nil || fi.IsDir() {
		return false
	}
	dg, _, err := cas.SumFile(p)
	if err != nil {
		return false
	}
	s.files[p] = fileStamp{exists: true, stamp: st, digest: dg, untrusted: trustRefusal(p)}
	return true
}

// addListing stamps one directory's entries, not the directories below it.
func (s *stampSet) addListing(dir string) bool {
	dir = filepath.Clean(dir)
	if _, ok := s.dirs[dir]; ok {
		return true
	}
	st, fi, err := fstamp.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		s.dirs[dir] = dirStamp{}
		return true
	}
	if errors.Is(err, fs.ErrPermission) {
		s.dirs[dir] = refusal(dir)
		return true
	}
	if err != nil || !fi.IsDir() {
		return false
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrPermission) {
		s.dirs[dir] = refusal(dir)
		return true
	}
	if err != nil {
		return false
	}
	ds := dirStamp{exists: true, stamp: st, listing: listingDigest(dir, ents)}
	ds.listed = st.Racy(s.taken, s.win(st))
	s.dirs[dir] = ds
	s.listed[dir] = true
	return true
}

// addDir stamps one directory's entries (addListing) and the content of each file among them
// (addFile), not the directories below: an absent directory is one stat to check, a present one
// a stat of it and of each of its files.
func (s *stampSet) addDir(dir string) bool {
	dir = filepath.Clean(dir)
	if !s.addListing(dir) {
		return false
	}
	if !s.dirs[dir].exists {
		return true
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			continue
		}
		if e.Type()&fs.ModeSymlink != 0 { // a link to a directory is an entry, not a file to read
			if fi, err := os.Stat(p); err == nil && fi.IsDir() {
				continue
			}
		}
		if !s.addFile(p) {
			return false
		}
	}
	return true
}

// addTree stamps root and every directory below it (but the output root and .git).
func (s *stampSet) addTree(root string) bool { return s.walkTree(root, false) }

// addStampTree is addTree for a stamp tree (PlanCacheDecl.StampTrees): each directory's stamp
// moving is a change, whatever its entries.
func (s *stampSet) addStampTree(root string) bool { return s.walkTree(root, true) }

func (s *stampSet) walkTree(root string, exact bool) bool {
	root = filepath.Clean(root)
	n := 0
	within := map[identity]bool{} // the directories the walk is in
	var walk func(dir string, linked bool) bool
	walk = func(dir string, linked bool) bool {
		if d, ok := s.dirs[dir]; ok && !s.listed[dir] && (d.exact || !exact) {
			return true
		}
		delete(s.listed, dir)
		if n++; n > treeMaxDirs {
			return false
		}
		st, fi, err := fstamp.Stat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			s.dirs[dir] = dirStamp{}
			return true
		}
		if errors.Is(err, fs.ErrPermission) {
			s.dirs[dir] = refusal(dir)
			return true
		}
		if err != nil || !fi.IsDir() {
			return false
		}
		if id, ok := identityOf(st); ok {
			if linked && within[id] {
				return true // a link back to a directory above it: its own directory's listing holds the link
			}
			if !within[id] {
				within[id] = true
				defer delete(within, id)
			}
		}
		ents, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrPermission) {
			s.dirs[dir] = refusal(dir)
			return true
		}
		if err != nil {
			return false
		}
		ds := dirStamp{exists: true, stamp: st, listing: listingDigest(dir, ents), exact: exact || s.dirs[dir].exact}
		ds.listed = st.Racy(s.taken, s.win(st))
		s.dirs[dir] = ds
		for _, e := range ents {
			if e.Name() == ".git" || !e.IsDir() && !linksToDir(dir, e) {
				continue
			}
			sub := filepath.Join(dir, e.Name())
			if s.skip != "" && sub == s.skip {
				continue
			}
			if !walk(sub, !e.IsDir()) {
				return false
			}
		}
		return true
	}
	return walk(root, false)
}

// identity is which directory a path names, whatever links lead there.
type identity struct{ dev, ino uint64 }

// identityOf is the identity a stamp gives, false where the file system gives none: 0, or all ones,
// which Windows answers for a file whose ID does not fit in 64 bits (ReFS).
func identityOf(st fstamp.Stamp) (identity, bool) {
	return identity{st.Dev, st.Ino}, st.Ino != 0 && st.Ino != math.MaxUint64
}

// refusal is the stamp of a directory that may not be read.
func refusal(dir string) dirStamp {
	for p := dir; ; p = filepath.Dir(p) {
		if st, _, err := fstamp.Stat(p); err == nil || p == filepath.Dir(p) {
			return dirStamp{refused: true, stamp: st}
		}
	}
}

// refuses reports whether dir, or one above it, may not be read.
func refuses(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return errors.Is(err, fs.ErrPermission)
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return errors.Is(err, fs.ErrPermission)
}

// freshLink reports whether path is a link that is itself fresh: one made or pointed elsewhere
// during a plan names a directory whose own times are old.
func freshLink(path string, fresh func(fstamp.Stamp) bool) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&fs.ModeSymlink != 0 && fresh(fstamp.Of(path, fi))
}

// search is a search for the directories directly in dir, links to one among them, that hold a
// directory named entry (protocol.PlanHolders).
type search struct{ dir, entry string }

// found is what a search found.
type found struct {
	digest cas.Digest
	held   []string // the directories that hold the entry, sorted: of ASCII names, as a pack says them
	paths  []string // what the answer rests on: each such directory and its entry
}

// isASCII reports whether name is spelled the same in every encoding and normal form.
func isASCII(name string) bool {
	return !strings.ContainsFunc(name, func(r rune) bool { return r >= utf8.RuneSelf })
}

// run searches. A directory that refuses to say is told from one that holds the entry and from one
// that does not; an entry that is a file is none.
func (q search) run() (found, error) {
	ents, err := os.ReadDir(q.dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return found{digest: cas.Sum(nil)}, nil
	case errors.Is(err, fs.ErrPermission):
		return found{digest: cas.Sum([]byte("refused")), paths: []string{q.dir}}, nil
	case err != nil:
		return found{}, err
	}
	var b []byte
	var f found
	for _, e := range ents {
		if e.Type().IsRegular() {
			continue
		}
		dir := filepath.Join(q.dir, e.Name())
		at := filepath.Join(dir, q.entry)
		state := byte('+')
		if fi, err := os.Stat(at); errors.Is(err, fs.ErrPermission) {
			state = '!'
		} else if err != nil || !fi.IsDir() {
			continue
		} else {
			if isASCII(e.Name()) {
				f.held = append(f.held, e.Name())
			}
		}
		b = append(append(b, e.Name()...), 0, state)
		f.paths = append(f.paths, dir, at)
	}
	slices.Sort(f.held)
	f.digest = cas.Sum(b)
	return f, nil
}

// listingDigest is the digest of a directory's entries (os.ReadDir's, sorted by name): each name,
// whether it is a directory or a link, and a link's target, which a retargeting rename changes
// without changing a name.
func listingDigest(dir string, ents []os.DirEntry) cas.Digest {
	var b []byte
	for _, e := range ents {
		b = append(b, e.Name()...)
		switch {
		case e.IsDir():
			b = append(b, '/')
		case e.Type()&fs.ModeSymlink != 0:
			b = append(b, '@')
			target, err := os.Readlink(filepath.Join(dir, e.Name()))
			if err != nil {
				target = "\x00unreadable"
			}
			b = append(b, target...)
		}
		b = append(b, 0)
	}
	return cas.Sum(b)
}

// linksToDir reports whether the entry e of dir is a link to a directory, which a tree walks into
// as its readers follow it (a linked src/test/java).
func linksToDir(dir string, e os.DirEntry) bool {
	if e.Type()&fs.ModeSymlink == 0 {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && fi.IsDir()
}

// planCacheDebug (JK_PLAN_CACHE_DEBUG=1): jkd's log says why an answer was not kept, and which
// input of a kept one moved.
var planCacheDebug = os.Getenv("JK_PLAN_CACHE_DEBUG") == "1"

func debugCache(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "plan cache: "+f+"\n", a...)
}

// moved names the first stamped input that is no longer as it was, for the debug log.
func (s *stampSet) moved() string {
	for p, c := range s.copies {
		if ok, _ := c.holds(p); !ok {
			return "package copy " + p
		}
	}
	for p, f := range s.files {
		st, _, err := fstamp.Stat(p)
		if errors.Is(err, fs.ErrNotExist) != !f.exists {
			return "file " + p + " appeared or went"
		}
		if err == nil && trustRefusal(p) != f.untrusted {
			return "who may write the trust list " + p
		}
		if err == nil && f.exists && st != f.stamp {
			if dg, _, err := cas.SumFile(p); err != nil || dg != f.digest {
				return "file " + p
			}
		}
	}
	for h, held := range s.holders {
		if now, err := h.run(); err != nil || now.digest != held {
			return "which directories of " + h.dir + " hold " + h.entry
		}
	}
	for p, d := range s.dirs {
		if d.refused {
			if !refuses(p) {
				return "directory " + p + ", which could not be read"
			}
			continue
		}
		st, _, err := fstamp.Stat(p)
		if errors.Is(err, fs.ErrNotExist) != !d.exists {
			return "directory " + p + " appeared or went"
		}
		if err == nil && d.exists && st != d.stamp {
			if ents, err := os.ReadDir(p); d.exact || err != nil || listingDigest(p, ents) != d.listing {
				return "directory " + p
			}
		}
	}
	return "nothing found moved (racy entries re-read)"
}

// holds reports whether every stamped file and directory is as it was.
func (s *stampSet) holds() bool {
	ok, _ := s.check()
	return ok
}

// check is holds, and when it had to read a racy entry's content or listing to vouch for it and
// that entry has since left the racy window, a fresh set stamped from what it just verified, so
// the next check is one stat per entry again. The fresh set is nil when nothing was re-read.
func (s *stampSet) check() (bool, *stampSet) {
	now := s.now()
	var fresh *stampSet
	renew := func() *stampSet {
		if fresh == nil {
			fresh = &stampSet{taken: now, window: s.window, devWin: s.devWin, skip: s.skip, files: maps.Clone(s.files), dirs: maps.Clone(s.dirs), copies: maps.Clone(s.copies), holders: s.holders, now: s.now}
		}
		return fresh
	}
	for p, c := range s.copies {
		ok, st := c.holds(p)
		if !ok {
			return false, nil
		}
		if st != c.stamp && !st.Racy(now, s.win(st)) {
			renew().copies[p] = copyStamp{stamp: st, want: c.want}
		}
	}
	for p, f := range s.files {
		st, fi, err := fstamp.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if f.exists {
				return false, nil
			}
			continue
		}
		if err != nil || !f.exists || fi.IsDir() || trustRefusal(p) != f.untrusted {
			return false, nil
		}
		if st == f.stamp && !st.Racy(s.taken, s.win(st)) {
			continue
		}
		dg, _, err := cas.SumFile(p)
		if err != nil || dg != f.digest {
			return false, nil
		}
		if !st.Racy(now, s.win(st)) {
			renew().files[p] = fileStamp{exists: true, stamp: st, digest: dg, untrusted: f.untrusted}
		}
	}
	for h, held := range s.holders {
		if now, err := h.run(); err != nil || now.digest != held {
			return false, nil
		}
	}
	for p, d := range s.dirs {
		if d.refused {
			if !refuses(p) {
				return false, nil
			}
			continue
		}
		st, fi, err := fstamp.Stat(p)
		if errors.Is(err, fs.ErrNotExist) {
			if d.exists {
				return false, nil
			}
			continue
		}
		if err != nil || !d.exists || !fi.IsDir() {
			return false, nil
		}
		if st == d.stamp && !d.listed {
			continue
		}
		if st != d.stamp && d.exact {
			return false, nil
		}
		// A racy stamp, or one that moved: the entries decide. A directory whose stamp moved and
		// whose entries are the same names of the same kinds is the directory the answer read.
		ents, err := os.ReadDir(p)
		if err != nil || listingDigest(p, ents) != d.listing {
			return false, nil
		}
		if !st.Racy(now, s.win(st)) {
			renew().dirs[p] = dirStamp{exists: true, stamp: st, listing: d.listing, exact: d.exact}
		}
	}
	return true, fresh
}

// memberReads are what the named members' member/read answers reported reading.
func memberReads(members map[string]PlannedMember, ids []string) []*protocol.PlanReads {
	var out []*protocol.PlanReads
	for _, id := range ids {
		if pm, ok := members[id]; ok && pm.Read.Reads != nil {
			out = append(out, pm.Read.Reads)
		}
	}
	return out
}

// memberDirs are the directories of the named members, in the request's order.
func memberDirs(members map[string]PlannedMember, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if pm, ok := members[id]; ok && !slices.Contains(out, pm.Dir) {
			out = append(out, pm.Dir)
		}
	}
	return out
}
