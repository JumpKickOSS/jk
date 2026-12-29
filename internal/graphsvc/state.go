package graphsvc

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/srctree"
	"jumpkick.build/jk/protocol"
)

// fileRec is one tracked file in the table.
type fileRec struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Mod is the file's stat stamp folded to one number (size, modification and change times,
	// identity; fstamp) when recorded; 0 re-hashes on the next refresh (the file was recorded
	// within racyWindow of being written).
	Mod    int64  `json:"mod"`
	Digest string `json:"digest"`
	// Since is when the file's content came to its path, Unix nanoseconds: a compile that ended
	// before did not see it there, whatever its modification time says (mv, cp -p, tar and rsync
	// keep that). See arrived.
	Since int64     `json:"since"`
	Syn   []fragRef `json:"syn,omitempty"`
	Exact []fragRef `json:"exact,omitempty"`
	// Stopped: a limit stopped a syntactic parse of it (graph.File.Stopped; its time under load,
	// say): its fragment is not in the key index, a later refresh parses the file again (readRetry)
	// and answers name it. A file partial for what it holds (a syntax error, a form its grammar
	// lacks) is not one: its fragment is what any parse of that content gives.
	Stopped bool `json:"stopped,omitempty"`
	// Reported: a build report gave this file exact facts once, or covered it for content it no
	// longer holds (an edit before the report was read). Kept when an edit drops the facts or a
	// report rewritten in steps leaves the file out for a moment, so a source only a compile
	// reads (compiledonly.go) counts as changed since its build, which the fresh-facts step
	// compiles, rather than as never compiled or left out by the compile.
	Reported bool `json:"reported,omitempty"`
	// Outside: the walk leaves the file out, and a pack said that a build compiles it (outside.go).
	Outside bool `json:"outside,omitempty"`
	// Mounts are the route mounts its syntactic fragments make, Scopes the router keys their
	// routes are declared on (mounts.go).
	Mounts []graph.MountFact `json:"mounts,omitempty"`
	Scopes []string          `json:"scopes,omitempty"`
	// seen is the file's folded stamp when a refresh of this daemon last read it, Mod's value
	// before the racy rule zeroes it; 0 when none did (Mod then says).
	seen int64
}

// clockTick is how far a file system's time stamp may lag the clock a walk's time is read from (the
// kernel stamps files with its last tick).
const clockTick = 20 * time.Millisecond

// arrived is when the content a refresh finds new at a path came to it, given changed, the later of
// the file's modification and change times (Unix nanoseconds), and the times of this refresh and
// the one before (zero when this daemon made none). A change time older than the last walk, which
// did not find the content there, is a file that came with its directory: it came by now.
// index: no walk of the workspace came before this one, so the change time is all there is.
func arrived(changed int64, now, last time.Time, index bool) int64 {
	if index || !last.IsZero() && changed > last.Add(-clockTick).UnixNano() {
		return changed
	}
	return now.UnixNano()
}

// readRetry is how long a refresh waits before reading again a file whose last reading did not end
// as it should: a limit stopped its parse, or a fragment of it could not be stored.
const readRetry = 30 * time.Second

// unstored reports whether a fragment of rec could not be stored (a full disk): its facts are in
// the linker that was given them and nowhere else.
func (rec *fileRec) unstored() bool {
	return slices.ContainsFunc(rec.Syn, func(r fragRef) bool { return r.Key == "" })
}

// fragRef is one fragment of a file: the linker unit and the blob holding it.
type fragRef struct {
	Unit string `json:"unit"`
	// Key is a syntactic fragment's cache key (extractor, version, path, digest); "" when the
	// fragment could not be stored: the file is read again (fileRec.unstored).
	Key string `json:"key,omitempty"`
	// Pack and Digest: an exact fragment's pack and the content digest it was read from.
	Pack   string `json:"pack,omitempty"`
	Digest string `json:"digest,omitempty"`
	// Blob is the fragment's binary form's digest; "" when the extractor failed on this content.
	Blob string `json:"blob,omitempty"`
	// Skipped: the extractor did not read this content, which has exact facts from a build
	// report that supersede its own (reports.go).
	Skipped bool `json:"skipped,omitempty"`
	// NoFacts: an exact fragment that holds the file and no fact, the pack's statement that no
	// build compiles it (the go command's testdata and _ directories, a file only the ignore tag
	// builds): its syntactic facts are final, as a file outside every source root (nobuild.go).
	NoFacts bool `json:"noFacts,omitempty"`
	// Raw is the digest of the pack's fragment that holds an exact fragment's facts, as the pack
	// answered it (SHA-256 of its bytes; of its binary form for a pack in this process): the
	// fragments of the member's last answer, which the next pass names as held
	// (ExtractParams.Held), are those its files name, kept with the table so a daemon that starts
	// holds them too. Zero when not known (facts from a build report).
	Raw rawDigest `json:"raw,omitzero"`
	// RawFiles is how many of the files its pass asked for the fragment Raw names covers, and
	// RawMore the files it covers that the pass did not ask for (one written after the refresh the
	// pass was for, or one the walk leaves out). The fragment is held only while that many files
	// name it and none of RawMore is a file of the member (lastAnswer): else some file it covers
	// does not have its facts from it.
	RawFiles int      `json:"rawFiles,omitempty"`
	RawMore  []string `json:"rawMore,omitempty"`
	// Problem: an exact fragment says its file was not read whole for a problem the pack's
	// diagnostics located in it, not of itself: the same facts may come again without one, or with.
	Problem bool `json:"problem,omitempty"`
	// Basis is what the pack said the facts were read from (ExtractResult.Bases), handed back with
	// the fragment (ExtractParams.HeldBases); "" when it said nothing, or the answer located a
	// problem in the file (an answer by digest carries no problems).
	Basis string `json:"basis,omitempty"`
}

// rawDigest is a raw fragment's SHA-256 digest, written as hex.
type rawDigest [32]byte

func (d rawDigest) MarshalText() ([]byte, error) {
	return []byte(hex.EncodeToString(d[:])), nil
}

func (d *rawDigest) UnmarshalText(b []byte) error {
	if hex.DecodedLen(len(b)) != len(d) {
		return fmt.Errorf("raw digest %q: not 32 bytes of hex", b)
	}
	_, err := hex.Decode(d[:], b)
	return err
}

// memberRec is a member with an exact tier and its last exact pass.
type memberRec struct {
	Dir     string   `json:"dir"`
	Packs   []string `json:"packs"`
	Pending bool     `json:"pending,omitempty"`
	// Behind: the last pass read a file whose content is not the one on record, and its facts
	// were left out. The next refresh queues a pass whatever it finds: the file may have been put
	// back, and is then no change.
	Behind    bool          `json:"behind,omitempty"`
	ExactAt   time.Time     `json:"exactAt,omitzero"`
	ExactWall time.Duration `json:"exactWall,omitempty"`
	// FirstWall is the last pass that was the first of its daemon (the pack's extractor then has
	// nothing cached, so it reads every package): the estimate for the next first pass.
	FirstWall time.Duration `json:"firstWall,omitempty"`
	// LaterWall is the last pass that was not the first of its daemon (the extractor re-checks
	// only what changed): the estimate for the next such pass; 0 before there was one.
	LaterWall   time.Duration `json:"laterWall,omitempty"`
	Err         string        `json:"err,omitempty"`
	Diagnostics int           `json:"diagnostics,omitempty"`
	FirstDiag   string        `json:"firstDiag,omitempty"`
	// Transient: the failed pass did not reach its end (transientPass), so a question runs it
	// again after a while; any other failure stands until something that could change it does.
	Transient bool `json:"transient,omitempty"`
	// FailedIn is the daemon the failed pass ran in (Service.id), FailedAfter the count of
	// passing builds it was taken after (Service.buildsUnder): what "since" means (failed.go).
	FailedIn    string `json:"failedIn,omitempty"`
	FailedAfter uint64 `json:"failedAfter,omitempty"`
	// Env is, per pack, the identity (envKey) of the environment its exact facts of this member
	// were read in; a pack absent has none recorded (env.go).
	Env map[string]string `json:"env,omitempty"`
	// By is, per pack, the build of the extractor its exact facts of this member were made by
	// (Workspace.ExtractorBuild).
	By map[string]string `json:"by,omitempty"`
	// Installed says which tools the last pass read the member with (syncInstalled).
	Installed string `json:"installed,omitempty"`
	// Beside are, per pack, the files outside every source tree that its exact facts of this member
	// were read from, each as it was then (syncBeside).
	Beside map[string][]besideFile `json:"beside,omitempty"`
	// Rest: the member's quick facts landed and the rest of its pass is pending (not persisted:
	// a new daemon's first pass is a whole one).
	Rest bool `json:"-"`
	// Deferred: a background pass (no question asked) landed what the builds compiled and left
	// the rest, which a cold compile would read (ExtractParams.Background: the Go pack's nested
	// modules), for the next question: Service.refresh makes the member pending again.
	// Persisted: a new daemon's table must not claim the exact tier for what was left.
	Deferred bool `json:"deferred,omitempty"`
}

// table is the persisted state beside a snapshot (table.json).
type table struct {
	Root     string `json:"root"`
	Gen      uint64 `json:"gen"`
	Snapshot string `json:"snapshot,omitempty"`
	// Delta, when set, is the overlay of the files changed since Snapshot (graph.WriteDeltaFile):
	// the graph is the snapshot with it laid over.
	Delta     string        `json:"delta,omitempty"`
	IndexedAt time.Time     `json:"indexedAt,omitzero"`
	IndexWall time.Duration `json:"indexWall,omitempty"`
	Files     []*fileRec    `json:"files"` // by path
	Members   []*memberRec  `json:"members,omitempty"`
	Reports   []*reportRec  `json:"reports,omitempty"`
	// SourceRoots are, by member directory, the source roots its pack named (nobuild.go).
	SourceRoots map[string][]string `json:"sourceRoots,omitempty"`
	// SourceFilters are, by member directory, the filters over those roots (nobuild.go), each
	// root workspace-relative.
	SourceFilters map[string][]protocol.SourceFilter `json:"sourceFilters,omitempty"`
	// Unasked are wsState's: the pack says them again only with its next answer.
	Unasked map[string]map[string]bool `json:"unasked,omitempty"`
}

// bulkRead is the number of files a refresh reads above which it is a bulk read (a first index,
// a checkout switch): the collector runs at GOGC 50 meanwhile and the freed memory goes back to
// the operating system after it.
const bulkRead = 256

var (
	gcMu    sync.Mutex
	gcDepth int
	gcOld   int
	gcCur   int
)

// GOGC while a large refresh or an exact pass runs. A bulk read's live memory is mostly the
// parses in flight, so a smaller heap goal cuts its peak by about a third for a few percent of
// CPU; 25 there would cut another ~15 % but slows the first answer of a new workspace by ~11 %.
// An exact pass runs after the answer, so it takes the lower setting: 25 cut its peak on this
// repository from 600 to 415 MiB with no measurable change in its wall (BENCH.md).
// With the parse helper (Config.ParseCommand) a bulk read here decodes cached fragments and
// links them: no parse to slow, so it takes the exact pass's setting (helperGOGC).
const (
	bulkGOGC   = 50
	exactGOGC  = 25
	helperGOGC = 25
)

// lowGC sets GOGC to at most percent until the returned func is called; nested and concurrent
// uses keep the lowest asked for while any runs and restore the setting once the last one ends.
func lowGC(percent int) func() {
	gcMu.Lock()
	defer gcMu.Unlock()
	if gcDepth == 0 {
		gcOld = debug.SetGCPercent(percent)
		gcCur = percent
		if gcOld >= 0 && gcOld < percent {
			debug.SetGCPercent(gcOld)
			gcCur = gcOld
		}
	} else if percent < gcCur {
		debug.SetGCPercent(percent)
		gcCur = percent
	}
	gcDepth++
	return func() {
		gcMu.Lock()
		defer gcMu.Unlock()
		if gcDepth--; gcDepth == 0 {
			debug.SetGCPercent(gcOld)
		}
	}
}

// lowMemory lowers the process's soft memory limit to at most limit until the returned func is
// called (nested and concurrent uses keep the lowest; the setting is restored once the last one
// ends); 0 changes nothing. A bulk read's peak is tree-sitter's working set and the garbage it
// makes faster than a collection at GOGC alone keeps up with (jk's Java tree: ~600 MiB whatever
// GOGC, slots or bytes in flight); under a soft limit the collector runs as the heap nears it.
func lowMemory(limit int64) func() {
	if limit <= 0 {
		return func() {}
	}
	memMu.Lock()
	defer memMu.Unlock()
	if memDepth == 0 {
		memOld = debug.SetMemoryLimit(-1)
		memCur = min(memOld, limit)
		debug.SetMemoryLimit(memCur)
	} else if limit < memCur {
		memCur = limit
		debug.SetMemoryLimit(limit)
	}
	memDepth++
	return func() {
		memMu.Lock()
		defer memMu.Unlock()
		if memDepth--; memDepth == 0 {
			debug.SetMemoryLimit(memOld)
		}
	}
}

var (
	memMu          sync.Mutex
	memDepth       int
	memOld, memCur int64
)

// racyWindow: a file recorded this soon after its modification time is hashed again next time,
// since an edit within the same timestamp tick would not move its stat.
const racyWindow = 2 * time.Second

// wsState is one workspace's graph and the state that keeps it current. mu serializes
// refreshes and exact-pass applications; the graph it publishes is immutable.
type wsState struct {
	svc  *Service
	root string
	dir  string

	mu      sync.Mutex
	loaded  bool
	ws      Workspace
	regKey  string
	reg     *graph.Registry
	regOpts syntactic.Options // what reg was registered with (a parse helper registers the same)
	regOnly []string          // the compiled-only suffixes reg was registered with (likewise)
	files   map[string]*fileRec
	members map[string]*memberRec
	// roots are the source roots each member's pack named, workspace-relative (nobuild.go);
	// noBuildFiles the files under none of them, nil until asked after a refresh.
	roots map[string][]string
	// filters narrow those roots, by member, each root workspace-relative (nobuild.go).
	filters map[string][]protocol.SourceFilter
	// rootIdx is sourceRoots' index of the two, nil until asked after a change.
	rootIdx      map[string][]sourceRoot
	noBuildFiles map[string]bool
	// leftDirs is leftOutIndex's map, nil until asked after a refresh.
	leftDirs map[string]time.Time
	linker   *graph.Linker
	graph    *graph.Graph
	units    map[string]string          // linker unit -> blob, for the loader
	mounts   *graph.Mounts              // the files' route mounts (mounts.go), nil until asked
	scoped   map[string]map[string]bool // router key -> the files with routes on it (mounts.go)

	indexedAt, refreshedAt time.Time
	indexWall, refreshWall time.Duration
	gen                    uint64
	extracted, hits        int64

	working bool // the exact worker runs
	// bg: the pending passes were asked for by a background refresh alone; loopBg: the running
	// worker's were, and loopCancel stops it (yield.go).
	bg, loopBg bool
	loopCancel context.CancelFunc
	running    map[string]bool      // members it is extracting now
	started    map[string]time.Time // when each running member's pass started
	passes     map[string]int       // exact passes landed per member in this process
	idle       chan struct{}        // closed while the worker is not running
	// runKeys are each running member's pass's environment identities, by pack (exactJob.key):
	// a question in the same environment while it runs waits for it instead of queueing another.
	runKeys map[string]map[string]string
	// settled is when the worker last stopped with no member pending: every pass had landed.
	settled time.Time
	used    time.Time // the last question (the linker's idle drop, the quiet drop)
	dropped time.Time // when its mapped pages last left the resident set (dropQuiet)
	// touched is the last use: a question, or a refresh or exact pass that updated the graph (the
	// TTL, Config.IdleUnload, and the order makeRoom unloads in; memory.go).
	touched time.Time
	// inUse counts the requests using the workspace now (never unloaded under them); loads the
	// times this process loaded its graph from disk.
	inUse, loads int
	// gone: the workspace's state was deleted with this one (expel): a caller that resolved it
	// before resolves again.
	gone bool
	// asked: the refresh running now is a question's (its heavy work goes first, heavy.go);
	// memWait how long it waited for its turn under the memory budget (View.MemoryWait).
	asked   bool
	memWait time.Duration
	// foot is the last measured tally; heldHeap and heldMapped the same, read without st.mu;
	// lastTally what it held when it was last unloaded (what a reload is expected to hold);
	// overSaid: the log said it does not fit the budget alone (memory.go).
	// usedAt and loadCount are touched and loads, read without st.mu: Memory reports a workspace a
	// refresh or pass holds by them and its last tally.
	foot                                               footprint
	heldHeap, heldMapped, lastTally, usedAt, loadCount atomic.Int64
	overSaid                                           atomic.Bool
	// walked is how many files the last walk found (-1 before one); size counts them once.
	walked int
	// unread is what the last walk left out that an extractor would read, and the walked files no
	// extractor reads (graph.Graph.Unread).
	unread []graph.UnreadFile
	// ign are the ignore rules the last walk read; unasked, by member and pack ("dir\x00pack"),
	// the untracked files the pack's last exact answer covered, and whether with facts
	// (compiledIgnored).
	ign     srctree.Ignores
	unasked map[string]map[string]bool
	// asideDirs are the directories the last walk left out that a pack's builds pass over
	// (Workspace.AsideDirs).
	asideDirs []string
	// sniffed: whether each walked file no extractor reads is binary, by its stat (noExtractorOf).
	// embedders say which files hold code of a pack's language that no extractor reads.
	sniffed   map[string]sniffed
	embedders []embedder
	// tried is when each file due to be read again (fileRec.Stopped, fileRec.unstored) last was.
	tried map[string]time.Time
	// ahead: the linker holds changes the published graph does not (a refresh was cancelled
	// after applying some files); untold are the files they touched, for the next OnRefresh.
	ahead  bool
	untold map[string]bool
	// env is the environment exact passes run in: the last one an asker gave (WithEnv), kept
	// in memory only (it may hold secrets); nil before any, which is Workspace.PackEnv's default.
	env map[string]string
	// idents are, by pack, the identity its facts take under the environment last handed it
	// (passEnv): asked of the pack once per distinct environment.
	idents map[string]envIdent
	// envDropped are the members whose exact facts an asker's environment dropped (syncEnv),
	// until the pass in its environment lands: their answer says why it is not exact.
	envDropped map[string]bool
	// reports are the build reports of exact facts read so far, by action and path (reports.go).
	reports map[string]*reportRec
	// outdated is when facts another build of their pack made were last dropped (View.Outdated).
	outdated time.Time
	// covered is coveredBy's index of their lines, nil until asked after one changed.
	covered map[string][]string
	// coldLinker: the linker was built for a background refresh, not a question; it is dropped
	// once the state is on disk unless a question came since (dropColdLinker).
	coldLinker bool

	thaws int // linkers thawed (tests)
	// parsers are the parse helpers this workspace's refreshes started whose fragments may not all
	// be stored yet: no table is written before they are (persistLater).
	parsers []*parser
	// reread are files the linker lacks facts of: their fragments were lost before they were
	// stored (lostStores), or a linker built from the cache did not find them (ensureLinker). They
	// are read again before the next graph is published (readLost), and no table is written until
	// they are.
	reread map[string]bool

	pmu        sync.Mutex // persistence, and the fields below
	persisted  uint64
	snapshot   string
	snapshotAt time.Time
	baseSum    uint32       // the checksum of snapshot, which a delta over it names
	delta      string       // the delta over snapshot persisted with it, if any
	merges     int          // overlays merged into a new snapshot on disk (tests)
	merging    bool         // a merge runs (mergeLater): one at a time
	mergeNext  *mergeReq    // the newest generation due a merge while one ran
	mergeRuns  int          // merges started (tests)
	starved    bool         // a merge was overtaken by a delta: the next write is whole
	inFlight   flight       // persisting and warming goroutines running (tests)
	warms      atomic.Int32 // query.Warm passes that computed (tests)
	// searchReads and searchBuilds count the bases whose search index was read from beside the
	// snapshot and built (tests).
	searchReads, searchBuilds atomic.Int32
}

// flight counts a state's background goroutines (persisting, warming); each one's end is told
// to whoever waits on ended (tests: what those goroutines leave behind is waited for, not polled).
type flight struct {
	n  atomic.Int32
	mu sync.Mutex
	ch chan struct{} // closed at the next end; nil when nobody waits
}

func (f *flight) Add(d int32) {
	f.n.Add(d)
	if d < 0 {
		f.mu.Lock()
		if f.ch != nil {
			close(f.ch)
			f.ch = nil
		}
		f.mu.Unlock()
	}
}

func (f *flight) Load() int32 { return f.n.Load() }

// ended is closed when a goroutine next ends.
func (f *flight) ended() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ch == nil {
		f.ch = make(chan struct{})
	}
	return f.ch
}

func newState(s *Service, root string) *wsState {
	idle := make(chan struct{})
	close(idle)
	return &wsState{svc: s, root: root, dir: s.stateDirOf(root), files: map[string]*fileRec{},
		members: map[string]*memberRec{}, units: map[string]string{}, running: map[string]bool{},
		started: map[string]time.Time{}, runKeys: map[string]map[string]string{}, passes: map[string]int{}, idle: idle, walked: -1}
}

// synUnit is the unit of extractor x's fragment of path: "outline:" for the outline tier, else
// "syn:"; exactUnit a pack's exact fragment's.
func synUnit(x graph.Extractor, path string) string {
	if x.Tier() == graph.Outline {
		return "outline:" + x.Name() + ":" + path
	}
	return "syn:" + x.Name() + ":" + path
}
func exactUnit(pack, path string) string { return "exact:" + pack + ":" + path }

// unitTier is the tier of a unit's fragment, by its name's prefix.
func unitTier(unit string) graph.Tier {
	switch {
	case strings.HasPrefix(unit, "exact:"):
		return graph.Exact
	case strings.HasPrefix(unit, "outline:"):
		return graph.Outline
	}
	return graph.Syntactic
}

// load reads the table and snapshot of an earlier process, if any.
func (st *wsState) load() {
	st.loaded = true
	// The table is read, its files mapped and the state set under st.pmu: a commit (a merge's,
	// which runs on while the workspace is unloaded) landing between them removed the files read
	// and left st.snapshot naming a deleted base, which the next delta was written over.
	st.pmu.Lock()
	st.loadLocked()
	st.pmu.Unlock()
	st.warmLater()
}

// loadLocked is load's reading. Caller holds st.mu and st.pmu.
func (st *wsState) loadLocked() {
	t0 := time.Now()
	b, err := os.ReadFile(filepath.Join(st.dir, "table.json"))
	if err != nil {
		return
	}
	defer func() {
		st.loads++
		st.loadCount.Store(int64(st.loads))
		t := st.measure()
		st.svc.log.Info("graph: loaded", "root", st.root, "files", len(st.files), "wall", time.Since(t0), "heapMiB", t.Heap>>20, "mappedMiB", t.Mapped>>20)
	}()
	var t table
	if err := json.Unmarshal(b, &t); err != nil || t.Root != st.root {
		st.svc.log.Warn("graph: ignoring unreadable table", "root", st.root, "err", err)
		return
	}
	var g *graph.Graph
	snap := ""
	if t.Snapshot != "" {
		snap = filepath.Join(st.dir, t.Snapshot)
		if g, err = graph.MapSnapshotFile(snap); err != nil {
			st.svc.log.Warn("graph: snapshot unreadable; relinking from the cache", "path", snap, "err", err)
			g, snap = nil, ""
		}
	}
	var sum uint32
	if g != nil {
		sum, _ = g.BaseSum()
	}
	delta := ""
	if g != nil && t.Delta != "" {
		delta = filepath.Join(st.dir, t.Delta)
		d, err := graph.MapDeltaFile(delta, g)
		if err != nil {
			// The graph is relinked from the cached fragments the table names; the snapshot stays
			// the base later deltas are written over.
			st.svc.log.Warn("graph: delta unreadable; relinking from the cache", "path", delta, "err", err)
			d, delta = nil, ""
		}
		g = d
	}
	for _, rec := range t.Files {
		st.files[rec.Path] = rec
		for _, r := range append(slices.Clip(rec.Syn), rec.Exact...) {
			if r.Blob != "" {
				st.units[r.Unit] = r.Blob
			}
		}
	}
	for _, m := range t.Members {
		st.members[m.Dir] = m
	}
	st.reports = map[string]*reportRec{}
	for _, r := range t.Reports {
		st.reports[r.Action+"\x00"+r.Output] = r
	}
	st.unasked = t.Unasked
	st.roots, st.filters, st.rootIdx, st.noBuildFiles, st.leftDirs, st.covered = t.SourceRoots, t.SourceFilters, nil, nil, nil, nil
	st.graph = g
	st.gen = t.Gen
	st.indexedAt, st.indexWall = t.IndexedAt, t.IndexWall
	st.persisted = t.Gen
	if snap != "" {
		st.snapshot, st.baseSum, st.delta = snap, sum, delta
		if info, err := os.Stat(snap); err == nil {
			st.snapshotAt = info.ModTime()
		}
	}
}

// onDisk reports whether the table and snapshot on disk are the current state. Caller holds st.mu.
func (st *wsState) onDisk() bool {
	st.pmu.Lock()
	defer st.pmu.Unlock()
	return st.persisted >= st.gen
}

// unload drops the graph, linker and file table; the next call loads them from disk again.
// Caller holds st.mu; the state is on disk (onDisk).
func (st *wsState) unload(reason string) {
	t := st.measure()
	st.lastTally.Store(t.Bytes())
	st.svc.log.Info("graph: unloaded", "root", st.root, "reason", reason, "heapMiB", t.Heap>>20, "mappedMiB", t.Mapped>>20)
	st.loaded = false
	st.files = map[string]*fileRec{}
	st.members = map[string]*memberRec{}
	st.units = map[string]string{}
	st.linker, st.graph, st.mounts, st.scoped = nil, nil, nil, nil
	st.reg, st.regKey = nil, ""
	st.ahead, st.untold = false, nil
	// The walk's caches stay (sniff results, the no-build files, report lines): a few words a
	// file, and rebuilding them reads files again (a reload took 530 ms at p50 against 120).
	st.measure()
}

// size is the workspace's file count as far as it is known without loading its graph: the
// tracked files when loaded, else what the last walk found, else a walk now (stats only, no
// reads). Caller holds st.mu.
func (st *wsState) size() int {
	if st.loaded && len(st.files) > 0 {
		return len(st.files)
	}
	if st.walked < 0 {
		all, _, _, err := walk(st.root, st.svc.walkOpts(st.ws))
		if err != nil {
			return 0 // the refresh will say what is wrong
		}
		st.walked = len(all)
	}
	return st.walked
}

// syncRegistry (re)builds the extractor registry when the options the workspace implies change.
func (st *wsState) syncRegistry(w Workspace, all map[string]entry) error {
	var o syntactic.Options
	if w.Syntax != nil {
		o = *w.Syntax
	} else {
		paths := make([]string, 0, len(all))
		for p := range all {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		o = syntactic.Discover(paths, func(p string) ([]byte, error) {
			return os.ReadFile(filepath.Join(st.root, filepath.FromSlash(p)))
		})
	}
	sfx := compiledOnlySuffixes(w)
	r, err := registerAll(o, sfx, st.svc.cfg.Extractors)
	if err != nil {
		return err
	}
	if st.svc.register != nil {
		if err := st.svc.register(r); err != nil {
			return err
		}
	}
	if fp := r.Fingerprint(); fp != st.regKey || st.reg == nil {
		st.reg, st.regKey, st.regOpts, st.regOnly = r, fp, o, sfx
	}
	return nil
}

// keysCurrent reports whether rec's syntactic fragments are those of extractors xs for digest; one
// that could not be stored is (due again after readRetry).
func keysCurrent(rec *fileRec, xs []graph.Extractor, digest string) bool {
	if rec == nil || len(rec.Syn) != len(xs) {
		return false
	}
	for i, x := range xs {
		if k := rec.Syn[i].Key; k != "" && k != graph.CacheKey(x, rec.Path, digest) {
			return false
		}
	}
	return true
}

// job is one file a refresh reads. prev is a copy of the file's record when the job was made:
// readers compare against it while the refresh goes on applying results to the records.
type job struct {
	// exact is the content digest exact facts from a build report hold for the file ("" none):
	// its code extractors skip that content.
	exact string
	path  string
	e     entry
	prev  *fileRec
	force bool // extract even if the digest and keys are current (its blobs were lost, or its last reading fell short)
}

// snapshotRec is what a reader needs of rec: its path, digest and syntactic refs (nil for nil).
func snapshotRec(rec *fileRec) *fileRec {
	if rec == nil {
		return nil
	}
	return &fileRec{Path: rec.Path, Digest: rec.Digest, Syn: slices.Clone(rec.Syn)}
}

// result is what reading one file produced.
type result struct {
	job
	gone            bool // vanished, unreadable or grown past MaxFileBytes since the walk
	changed         bool // digest or extractor versions moved: refs and frags replace the file's
	digest          string
	refs            []fragRef
	frags           []*graph.Fragment // parallel to refs; nil where the extractor failed
	extracted, hits int64
}

// refresh brings the graph up to date with the files on disk. Caller holds st.mu.
func (st *wsState) refresh(ctx context.Context, w Workspace) error {
	start := time.Now()
	graph.Nudge()
	st.memWait = 0
	st.ws = w
	st.noteRoots(w)
	st.noBuildFiles, st.leftDirs = nil, nil
	if env := envOf(ctx); env != nil {
		st.env = env
		st.svc.setEnv(st.root, env)
	}
	if !st.loaded {
		st.load()
	}
	// first: no graph was ever published for this workspace (a first index, or one a cancelled
	// first index left half applied).
	first := st.graph == nil && (len(st.files) == 0 || st.indexedAt.IsZero())
	opts := st.svc.walkOpts(w)
	all, left, ign, err := walk(st.root, opts)
	if err != nil {
		return fmt.Errorf("graph: walk %s: %w", st.root, err)
	}
	st.ign = ign
	st.asideDirs = nil
	for _, sk := range left {
		if sk.reason == "" {
			st.asideDirs = append(st.asideDirs, sk.path)
		}
	}
	st.addOutside(all)
	walked := time.Since(start)
	var reportsWall, linkWall time.Duration
	reportLines := 0
	st.walked = len(all)
	if err := st.syncRegistry(w, all); err != nil {
		return err
	}
	// The sources the walk left out for their size: answers count them as unread.
	st.unread = unreadOf(st.root, left, st.readsCode)
	// A file no extractor claims, that is not binary and not one a pack compiles (those count
	// after the reports, unextractedOf), is unread for want of an extractor.
	named := map[string]bool{}
	for _, u := range unextractedOf(w, all, func(string) bool { return false }) {
		named[u.Path] = true
	}
	if es := embeddersOf(w); st.sniffed == nil || !slices.EqualFunc(es, st.embedders, func(a, b embedder) bool {
		return a.pattern.String() == b.pattern.String() && slices.Equal(a.schemes, b.schemes)
	}) {
		st.embedders = es
		st.sniffed = map[string]sniffed{}
	}
	st.unread = append(st.unread, noExtractorOf(st.root, all, st.reg.For, named, st.embedders, st.sniffed)...)

	var deleted []string
	for p := range st.files {
		if _, ok := all[p]; !ok || len(st.reg.For(p)) == 0 {
			deleted = append(deleted, p)
		}
	}
	slices.Sort(deleted)
	// Exact facts from build reports: the files they cover are not parsed for code (reports.go).
	pending, exactFor := st.scanReports(ctx, w)
	if early := uncompiledHook(ctx); early != nil && first {
		early(st.root, st.earlyUncompiled(all, exactFor))
	}
	st.lostExact()
	reportPacks := map[string]bool{}
	for _, r := range st.reports {
		reportPacks[r.Pack] = true
	}
	now := st.svc.cfg.Now()
	var jobs []job
	for p, e := range all {
		xs := st.reg.For(p)
		if len(xs) == 0 {
			continue
		}
		rec := st.files[p]
		retry := rec != nil && (rec.Stopped || rec.unstored()) && now.Sub(st.tried[p]) >= readRetry
		if retry || rec == nil || rec.Size != e.size || rec.Mod != e.mod || rec.Mod == 0 || !keysCurrent(rec, xs, rec.Digest) {
			exact := exactFor[p]
			if exact == "" && rec != nil {
				for _, r := range rec.Exact {
					if reportPacks[r.Pack] {
						exact = r.Digest
					}
				}
			}
			jobs = append(jobs, job{path: p, e: e, prev: snapshotRec(rec), force: retry, exact: exact})
		}
	}
	slices.SortFunc(jobs, func(a, b job) int { return strings.Compare(a.path, b.path) })
	// A refresh that reads or applies many files takes its turn under the memory budget (heavy.go).
	heavyFiles := len(jobs)
	for _, p := range pending {
		heavyFiles += len(p.lines)
	}
	if first || heavyFiles >= bulkRead {
		done, waited, err := st.svc.turn(ctx, st, heavyRefresh, heavyFiles, st.asked)
		st.memWait = waited
		if err != nil {
			return err
		}
		defer done()
	}
	bulk := len(jobs) >= bulkRead
	if bulk {
		gc := bulkGOGC
		if len(st.svc.cfg.ParseCommand) > 0 && st.svc.register == nil {
			gc = helperGOGC // the helper parses: what this process holds is the linker's
		}
		defer lowGC(gc)()
		defer lowMemory(st.svc.indexMemoryLimit())()
	}

	// Results are applied as they arrive, in path order, so a first index holds the fragments of
	// a window of files rather than of every file. The linker is built from the cache (after a
	// snapshot load) before the first change it must take.
	changed := len(deleted) > 0 || st.graph == nil || st.ahead
	if changed {
		st.ensureLinker()
	}
	touched := st.untold
	if touched == nil {
		touched = map[string]bool{}
		st.untold = touched
	}
	for _, p := range deleted {
		st.removeFile(p)
		touched[p] = true
		st.ahead = true
	}
	apply := func(r result) {
		if st.applyRead(r, now, first, touched) {
			changed = true
		}
	}
	err = st.stream(ctx, jobs, apply)
	if err == nil {
		err = st.readLost(ctx, apply)
	}
	if bulk {
		syntactic.ReleaseMemory()
	}
	if err != nil {
		return err // what was applied stays applied (st.ahead): the next refresh publishes it
	}
	if len(pending) > 0 {
		t0 := time.Now()
		for _, p := range pending {
			reportLines += len(p.lines)
		}
		st.ensureLinker()
		if st.applyReports(pending) {
			changed, st.ahead = true, true
		}
		reportsWall = time.Since(t0)
	}
	// After the reports: a compiled source no extractor reads is unread unless its compile's
	// facts are for its current content.
	st.unread = append(st.unread, unextractedOf(w, all, st.readFor)...)
	st.unread = append(st.unread, st.failedFiles()...)
	st.unread = append(st.unread, st.compiledIgnored()...)
	slices.SortFunc(st.unread, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })

	if st.syncMembers(w, touched) {
		changed = true
	}
	st.syncInstalled(w)
	st.syncBeside()
	if st.syncExtractors(w) {
		changed = true
	}
	if st.syncEnv(w) {
		changed = true
	}
	// A linker built since the files were read (for the reports, or to drop facts) may lack some.
	if err := st.readLost(ctx, apply); err != nil {
		return err
	}
	if changed {
		before := st.graph
		t0 := time.Now()
		g, err := st.linked()
		if err != nil {
			return err
		}
		linkWall = time.Since(t0)
		st.graph = g
		st.ahead, st.untold = false, nil
		if ov, _ := g.Overlaid(); !ov || st.dir == "" {
			// An overlaid graph is warmed once its snapshot stands in for it (persistLater):
			// warming it too would read the whole base and build the overlay's index while the
			// snapshot merge reads them again.
			st.warmLater()
		}
		st.persistLater()
		if hook := st.svc.cfg.OnRefresh; hook != nil && (len(touched) > 0 || first) {
			paths := make([]string, 0, len(touched))
			for p := range touched {
				paths = append(paths, p)
			}
			slices.Sort(paths)
			if first {
				before = nil
			}
			hook(st.root, before, st.graph, paths)
		}
	}
	st.refreshedAt, st.refreshWall = now, time.Since(start)
	if bulk || changed {
		// A change rebuilds part of the graph and writes a snapshot: give the garbage back
		// (debounced), or a resident graph's heap settles at twice its live size.
		st.svc.freeMemory(false)
	}
	if first {
		st.indexedAt, st.indexWall = now, st.refreshWall
		st.svc.log.Info("graph: indexed", "root", st.root, "files", len(st.files), "parsed", st.extracted, "cached", st.hits, "wall", st.refreshWall,
			"walk", walked, "reports", len(pending), "reportLines", reportLines, "applyReports", reportsWall, "link", linkWall)
	} else if changed {
		lvl := slog.LevelDebug
		if st.refreshWall > slowRefresh {
			lvl = slog.LevelInfo
		}
		st.svc.log.Log(ctx, lvl, "graph: refreshed", "root", st.root, "changed", len(touched), "wall", st.refreshWall,
			"walk", walked, "files", len(jobs), "reports", len(pending), "reportLines", reportLines, "applyReports", reportsWall, "link", linkWall)
	}
	return nil
}

// applyRead lays what reading one file gave into its record and the linker, noting in touched a
// path whose content moved; it reports whether the graph changed. now is the refresh's time, index
// that no graph came before it. Caller holds st.mu.
func (st *wsState) applyRead(r result, now time.Time, index bool, touched map[string]bool) bool {
	st.extracted += r.extracted
	st.hits += r.hits
	if r.gone || r.changed {
		st.ensureLinker()
		// This reading replaces what the cache lacked. One that found the file unchanged does not:
		// it was made before the linker was built and found its facts lost.
		delete(st.reread, r.path)
		st.ahead = true
	}
	if r.gone {
		st.removeFile(r.path)
		touched[r.path] = true
		return true
	}
	rec := st.files[r.path]
	if rec == nil {
		rec = &fileRec{Path: r.path}
		st.files[r.path] = rec
	}
	if r.changed && (rec.Since == 0 || rec.Digest != "" && rec.Digest != r.digest) { // no digest: its blobs were lost, not its content
		rec.Since = arrived(r.e.write, now, st.refreshedAt, index)
	}
	rec.Size, rec.Mod, rec.seen = r.e.size, r.e.mod, r.e.mod
	if now.Sub(time.Unix(0, r.e.write)) < racyWindow {
		rec.Mod = 0
	}
	if !r.changed {
		return false
	}
	rec.Stopped = slices.ContainsFunc(r.frags, func(f *graph.Fragment) bool { return f != nil && len(f.Files) > 0 && f.Files[0].Stopped })
	st.replaceSyntactic(rec, r)
	if rec.Stopped || rec.unstored() {
		if st.tried == nil {
			st.tried = map[string]time.Time{}
		}
		st.tried[r.path] = now
	} else {
		delete(st.tried, r.path)
	}
	// The same content read again changes facts, not the file: no exact pass is queued for it
	// and OnRefresh does not name it.
	if !r.force || r.prev == nil || r.prev.Digest != r.digest {
		touched[r.path] = true
	}
	return true
}

// readLost reads again the files the linker lacks facts of (st.reread), handing each result to
// apply: no graph is published without them. Caller holds st.mu.
func (st *wsState) readLost(ctx context.Context, apply func(result)) error {
	if len(st.reread) == 0 {
		return nil
	}
	jobs := make([]job, 0, len(st.reread))
	for _, p := range slices.Sorted(maps.Keys(st.reread)) {
		j := job{path: p, prev: snapshotRec(st.files[p]), force: true}
		if info, err := os.Lstat(filepath.Join(st.root, filepath.FromSlash(p))); err == nil {
			j.e = entryOf(filepath.Join(st.root, filepath.FromSlash(p)), info)
		}
		jobs = append(jobs, j)
	}
	return st.stream(ctx, jobs, apply)
}

// slowRefresh is the refresh wall above which its phases are logged at info.
const slowRefresh = 250 * time.Millisecond

// readWindow bounds the results a refresh holds that it has not applied yet: the parses in
// flight and those waiting for an earlier file to be applied first.
func readWindow() int { return max(64, readWindowPerProc*runtime.GOMAXPROCS(0)) }

// readWindowPerProc is readWindow per GOMAXPROCS (a variable for the in-process benches).
var readWindowPerProc = 4

// stream hashes jobs' files on GOMAXPROCS goroutines, extracts those that changed (from the
// fragment cache when it has them), and hands each result to apply on the calling goroutine, in
// job order, as soon as it and every earlier one are ready. At most readWindow results are read
// and not yet applied, so the memory of a large refresh is that of the window, not of the tree.
// On cancellation it returns ctx's error; the results applied before it stay applied.
func (st *wsState) stream(ctx context.Context, jobs []job, apply func(result)) error {
	reg := st.reg
	read := func(j job) result { return st.readOne(reg, j, nil) }
	if h := st.startParser(ctx, jobs); h != nil {
		// Cancelled, the refresh ends the helper; else it stores what it spooled after the answer.
		defer h.detach()
		st.parsers = append(st.parsers, h)
		index := make(map[string]int, len(jobs))
		for i, j := range jobs {
			index[j.path] = i
		}
		read = func(j job) result {
			i := index[j.path]
			h.wait(i)
			return st.readOne(reg, j, h.spooledFor(i))
		}
	}
	return streamOrdered(ctx, jobs, readWindow(), read, apply)
}

// streamOrdered runs read over jobs on GOMAXPROCS goroutines with at most window results read and
// not yet applied, and calls apply with each on the calling goroutine in job order.
func streamOrdered[J, R any](ctx context.Context, jobs []J, window int, read func(J) R, apply func(R)) error {
	if len(jobs) == 0 {
		return ctx.Err()
	}
	out := make([]R, len(jobs))
	ready := make([]chan struct{}, len(jobs))
	for i := range ready {
		ready[i] = make(chan struct{})
	}
	slots := make(chan struct{}, max(window, 1))
	stop := make(chan struct{})
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				// A window slot is taken before an index, so the lowest index not yet applied is
				// always held by a reader that will finish it.
				select {
				case slots <- struct{}{}:
				case <-stop:
					return
				}
				i := int(next.Add(1)) - 1
				if i >= len(jobs) {
					return
				}
				out[i] = read(jobs[i])
				close(ready[i])
			}
		}()
	}
	defer wg.Wait()
	defer close(stop)
	for i := range jobs {
		select {
		case <-ready[i]:
		case <-ctx.Done():
			return ctx.Err()
		}
		r := out[i]
		var zero R
		out[i] = zero
		apply(r)
		<-slots
	}
	return ctx.Err()
}

// readOne reads job j's file and its fragments: those spooled has (a parse helper's, by key; nil
// none), else from the cache, else parsed here.
func (st *wsState) readOne(reg *graph.Registry, j job, spooled func(key string) (string, *graph.Fragment, bool)) result {
	r := result{job: j}
	src, err := os.ReadFile(filepath.Join(st.root, filepath.FromSlash(j.path)))
	if err != nil || len(src) > MaxFileBytes {
		r.gone = true
		return r
	}
	r.digest = graph.Digest(src)
	xs := reg.For(j.path)
	if !j.force && j.prev != nil && j.prev.Digest == r.digest && keysCurrent(j.prev, xs, r.digest) {
		return r
	}
	r.changed = true
	for _, x := range xs {
		key := graph.CacheKey(x, j.path, r.digest)
		ref := fragRef{Unit: synUnit(x, j.path), Key: key}
		if j.exact != "" && j.exact == r.digest && skipForExact(x, src) {
			ref.Skipped = true
			r.refs, r.frags = append(r.refs, ref), append(r.frags, nil)
			continue
		}
		if spooled != nil {
			if blob, f, ok := spooled(key); ok {
				ref.Blob = blob
				r.refs, r.frags = append(r.refs, ref), append(r.frags, f)
				r.hits++
				continue
			}
		}
		if blob, f, ok := st.svc.cached(key); ok {
			ref.Blob = blob
			r.refs, r.frags = append(r.refs, ref), append(r.frags, f)
			r.hits++
			continue
		}
		t0 := time.Now()
		f, err := x.Extract(j.path, src)
		r.extracted++
		if err == nil {
			err = f.Validate()
		}
		if err == nil && len(f.Files) > 0 && f.Files[0].Stopped {
			// A limit stopped the parse (its CPU time, its memory): the file's facts past the cut
			// are missing, and answers say so (stoppedNote).
			st.svc.log.Warn("graph: a parse stopped at its limit", "extractor", x.Name(), "path", j.path, "bytes", len(src), "wall", time.Since(t0), "limit", st.regOpts.DeadlineFor(len(src)))
		}
		if err != nil {
			st.svc.log.Warn("graph: extractor failed", "extractor", x.Name(), "path", j.path, "err", err)
			r.refs, r.frags = append(r.refs, ref), append(r.frags, nil)
			continue
		}
		if blob, err := st.svc.store(f); err == nil {
			ref.Blob = blob
			// A parse a limit stopped is not this content's answer for good: it stays out of the
			// key index, so a later parse can read the file whole.
			if len(f.Files) == 0 || !f.Files[0].Stopped {
				if err := st.svc.keys.put(key, blob); err != nil {
					st.svc.log.Warn("graph: fragment key index", "err", err)
				}
			}
		} else {
			st.svc.log.Warn("graph: storing a fragment", "path", j.path, "err", err)
			ref.Key = "" // nothing holds it but the linker: read again (fileRec.unstored)
		}
		r.refs, r.frags = append(r.refs, ref), append(r.frags, f)
	}
	return r
}

// replaceSyntactic puts a changed file's new syntactic fragments and drops units it no longer
// has. Its exact facts stay: read from the old content, the linker leaves them out.
func (st *wsState) replaceSyntactic(rec *fileRec, r result) {
	moved := st.noteMounts(rec, r.frags)
	defer st.relink(moved, rec.Path)
	keep := map[string]bool{}
	for _, ref := range r.refs {
		keep[ref.Unit] = true
	}
	for _, old := range rec.Syn {
		if !keep[old.Unit] {
			st.linker.Remove(old.Unit, unitTier(old.Unit))
			delete(st.units, old.Unit)
		}
	}
	for i, ref := range r.refs {
		f := r.frags[i]
		if f == nil {
			st.linker.Remove(ref.Unit, unitTier(ref.Unit))
			delete(st.units, ref.Unit)
			continue
		}
		f.Unit = ref.Unit
		if ref.Blob != "" {
			st.units[ref.Unit] = ref.Blob
		} else {
			delete(st.units, ref.Unit)
		}
		if err := st.linker.Put(st.mounted(f)); err != nil {
			st.svc.log.Warn("graph: linking a fragment", "unit", ref.Unit, "err", err)
		}
	}
	rec.Syn = r.refs
	rec.Digest = r.digest
	// With no syntactic fragment for the new content, the linker cannot tell the exact facts
	// read from the old content are stale: drop them (the member's next pass reads it again).
	if !slices.ContainsFunc(r.frags, func(f *graph.Fragment) bool { return f != nil }) {
		kept := rec.Exact[:0]
		for _, ref := range rec.Exact {
			if ref.Digest == r.digest {
				kept = append(kept, ref)
				continue
			}
			st.linker.Remove(ref.Unit, graph.Exact)
			delete(st.units, ref.Unit)
		}
		rec.Exact = kept
	}
}

// failedFiles are the tracked files no extractor could read in their current content and with
// no exact facts for it: they have no facts at all, so answers count them as unread.
func (st *wsState) failedFiles() []graph.UnreadFile {
	var out []graph.UnreadFile
	for p, rec := range st.files {
		if len(rec.Syn) == 0 || rec.unstored() || slices.ContainsFunc(rec.Syn, func(r fragRef) bool { return r.Blob != "" }) {
			continue
		}
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Digest == rec.Digest }) {
			continue
		}
		out = append(out, graph.UnreadFile{Path: p, Reason: "its extractor failed"})
	}
	return out
}

// removeFile drops a file and its facts.
func (st *wsState) removeFile(p string) {
	delete(st.reread, p)
	rec := st.files[p]
	if rec == nil {
		return
	}
	defer st.forgetMounts(p, rec)
	for _, r := range rec.Syn {
		st.linker.Remove(r.Unit, unitTier(r.Unit))
		delete(st.units, r.Unit)
	}
	for _, r := range rec.Exact {
		st.linker.Remove(r.Unit, graph.Exact)
		delete(st.units, r.Unit)
	}
	delete(st.files, p)
	delete(st.tried, p)
}

// ensureLinker builds the linker from the cached fragments of every tracked file when this
// process has none yet (after a snapshot load). The files whose syntactic fragments the cache does
// not have (their blobs lost, or never stored) lose their refs and are to be read again
// (st.reread); a lost exact blob drops that ref and queues its member's exact pass.
func (st *wsState) ensureLinker() {
	if st.linker != nil {
		return
	}
	start := time.Now()
	if len(st.files) >= bulkRead {
		defer lowGC(bulkGOGC)()
	}
	if l := st.thaw(); l != nil {
		st.linker = l
		return
	}
	l := graph.NewLinker(st.root)
	l.SetLoader(st.loadUnit)
	st.spill(l)
	st.linker = l
	lost := false
	paths := make([]string, 0, len(st.files))
	for p := range st.files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	put := func(ref fragRef) bool {
		f, err := st.svc.decode(ref.Blob)
		if err == nil {
			f.Unit = ref.Unit
			err = l.Put(st.mounted(f))
		}
		if err != nil {
			delete(st.units, ref.Unit)
			return false
		}
		return true
	}
	for _, p := range paths {
		rec := st.files[p]
		for _, ref := range rec.Syn {
			if ref.Key == "" || ref.Blob != "" && !put(ref) {
				rec.Syn, lost = nil, true
				if st.reread == nil {
					st.reread = map[string]bool{}
				}
				st.reread[p] = true
				break
			}
		}
		kept := rec.Exact[:0]
		for _, ref := range rec.Exact {
			if put(ref) {
				kept = append(kept, ref)
			} else {
				lost = true
				if m := st.members[st.ws.exactMemberOf(p)]; m != nil {
					m.Pending = true
				}
			}
		}
		rec.Exact = kept
	}
	// The graph in memory is the snapshot of exactly these fragments when nothing was lost and
	// nothing applied since it was written: it is the linker's base, not built again.
	assumed := !lost && !st.ahead && st.onDisk() && l.AssumeBase(st.graph)
	st.svc.log.Debug("graph: linker rebuilt from the cache", "root", st.root, "files", len(paths), "base from the snapshot", assumed, "wall", time.Since(start))
}

// spill puts the linker's facts in a file under the workspace's state directory (the heap keeps
// their indices; graph.Linker.SpillTo), and tells it the service merges and adopts its graphs.
// What a crashed process left is removed first (removeTorn).
func (st *wsState) spill(l *graph.Linker) {
	// Every graph a refresh publishes is written as a snapshot merged into its mapped base, and
	// the linker adopts that as its base (persistLater): a compaction would build the same base a
	// second time, in the heap. A body edit of a file 213 others name by name made one and took
	// jkd from 230 MiB to 0.9–1.1 GiB during the next build.
	l.MergedByOwner(st.dir != "")
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		st.svc.log.Warn("graph: linker facts stay in memory", "root", st.root, "err", err)
		return
	}
	st.removeTorn()
	// A base built from nothing (a first index, or a linker that could not take the snapshot
	// as its base) is built in segments on disk and merged there, not in the heap.
	l.BuildOnDisk(st.dir)
	if err := l.SpillTo(st.dir); err != nil {
		st.svc.log.Warn("graph: linker facts stay in memory", "root", st.root, "err", err)
	}
}

// removeTorn removes the files a crashed process left in the state directory (where an open
// file cannot be unnamed; one a live linker holds cannot be): the linker's spill and segments,
// and the staged files of the writes here (cas.IsStagingName). Each of those is written under st.mu
// (a linker's), under st.pmu (write, writeSearch) or while st.merging (mergeOne), so with st.pmu held and no
// merge running none is a live writer's. Caller holds st.mu.
func (st *wsState) removeTorn() {
	removeAll := func(pats ...string) {
		for _, pat := range pats {
			old, _ := filepath.Glob(filepath.Join(st.dir, pat))
			for _, p := range old {
				os.Remove(p)
			}
		}
	}
	removeAll("spill-*.facts", "base-*.bin", ".segment-*.bin")
	st.pmu.Lock()
	defer st.pmu.Unlock()
	if !st.merging {
		ents, _ := os.ReadDir(st.dir)
		for _, e := range ents {
			if cas.IsStagingName(e.Name()) {
				os.Remove(filepath.Join(st.dir, e.Name()))
			}
		}
	}
}

// frozenName is the name of the frozen linker of snapshot generation gen (graph.Linker.Freeze).
func frozenName(gen uint64) string { return fmt.Sprintf("linker-%d", gen) }

// freeze writes the linker's tables, indices and facts to the state directory as those of the
// snapshot of generation gen, with the blob of every unit it holds (<name>.units), and makes it
// read them from there: its heap keeps only what changes after, and a later linker thaws from
// them instead of linking every cached fragment again (thaw). Only a linker never frozen, or
// with many files linked again since, is frozen: a freeze writes the whole linker (~160 MB for
// jk's Java tree) and holds about as much heap while it does. The linker must have adopted that
// snapshot as its base. Other generations' files are removed. Caller holds st.mu.
func (st *wsState) freeze(gen uint64) {
	l := st.linker
	if l == nil {
		return
	}
	if frozen, since := l.Frozen(); frozen && since < max(256, l.Files()/8) {
		return
	}
	start := time.Now()
	name := frozenName(gen)
	units, err := json.Marshal(st.units)
	if err == nil {
		err = l.Freeze(st.dir, name)
	}
	if err == nil {
		if err = cas.WriteFileAtomic(filepath.Join(st.dir, name+".units"), units, 0o600); err != nil {
			os.Remove(filepath.Join(st.dir, name+".frozen"))
		}
	}
	if err != nil {
		st.svc.log.Debug("graph: linker not frozen", "root", st.root, "err", err)
		return
	}
	for _, pat := range []string{"linker-*.frozen", "linker-*.facts", "linker-*.units"} {
		olds, _ := filepath.Glob(filepath.Join(st.dir, pat))
		for _, o := range olds {
			if strings.TrimSuffix(filepath.Base(o), filepath.Ext(o)) != name {
				os.Remove(o)
			}
		}
	}
	st.svc.log.Debug("graph: linker frozen", "root", st.root, "files", l.Files(), "wall", time.Since(start))
	// The heap tables the linker read until now (its strings and indices, ~60 MB of a first
	// index of jk's Java tree) are garbage, but the heap goal is still the one the last
	// collection set from them, and once the index's and the write's low GOGC end (lowGC) it is
	// twice that: what runs next (the answer, the build the index held back) grew jkd's anon to
	// 237-241 MiB before the debounced free came 2 s later. Collect now, off st.mu.
	st.svc.goBackground(func() { st.svc.freeMemory(true) })
}

// thaw is the last frozen linker, brought to the fragments of the graph in memory: the units
// whose blobs changed since it was frozen are put again (read from the cache), those gone are
// removed. nil when there is none, when the graph in memory is not the snapshot on disk of
// exactly the tracked fragments, or when a blob is lost (the slow way extracts its files
// again). Caller holds st.mu.
func (st *wsState) thaw() *graph.Linker {
	if st.ahead || !st.onDisk() || st.graph == nil {
		return nil
	}
	for _, rec := range st.files {
		if rec.unstored() {
			return nil // the graph has its facts and no fragment does
		}
	}
	frozen, _ := filepath.Glob(filepath.Join(st.dir, "linker-*.frozen"))
	if len(frozen) != 1 {
		return nil // none, or a crash between two freezes: the slow way, which freezes anew
	}
	name := strings.TrimSuffix(filepath.Base(frozen[0]), ".frozen")
	b, err := os.ReadFile(filepath.Join(st.dir, name+".units"))
	var then map[string]string
	if err == nil {
		err = json.Unmarshal(b, &then)
	}
	if err != nil {
		return nil
	}
	start := time.Now()
	// A thawed linker reads a fragment back only to merge a file again; a lost one would fail
	// that later, so a lost blob means the slow way.
	for _, blob := range st.units {
		if !st.svc.blobs.has(blob) {
			return nil
		}
	}
	l, err := graph.ThawLinker(st.dir, name, st.loadUnit)
	if err != nil {
		st.svc.log.Warn("graph: frozen linker unreadable; relinking from the cache", "root", st.root, "err", err)
		return nil
	}
	l.SetKey(st.root)
	st.spill(l)
	gone := make([]string, 0)
	for unit := range then {
		if _, ok := st.units[unit]; !ok {
			gone = append(gone, unit)
		}
	}
	slices.Sort(gone)
	for _, unit := range gone {
		if err := l.RemoveUnit(unit, unitTier(unit)); err != nil {
			return nil
		}
	}
	changed := make([]string, 0)
	for unit, blob := range st.units {
		if then[unit] != blob {
			changed = append(changed, unit)
		}
	}
	slices.Sort(changed)
	for _, unit := range changed {
		f, err := st.loadUnit(unit, unitTier(unit))
		if err != nil || l.Put(f) != nil {
			return nil
		}
	}
	if l.Fragments() != len(st.units) || !l.AssumeBase(st.graph) {
		return nil
	}
	st.thaws++
	st.svc.log.Debug("graph: linker thawed", "root", st.root, "files", l.Files(), "replayed", len(gone)+len(changed), "wall", time.Since(start))
	return l
}

// dropLinker drops the linker (its frozen files, if any, stay for the next to thaw). Caller
// holds st.mu.
func (st *wsState) dropLinker() {
	st.linker = nil
	st.measure()
}

// linked is the linker's graph now, with the unread files. A linker that could not read its
// own facts back is dropped (the next refresh rebuilds one from the cache) and its graph not
// taken.
func (st *wsState) linked() (*graph.Graph, error) {
	g := st.linker.Graph()
	if err := st.linker.Err(); err != nil {
		st.svc.log.Error("graph: linker dropped", "root", st.root, "err", err)
		st.linker, st.ahead = nil, true
		return nil, err
	}
	return g.WithUnread(st.unread), nil
}

// loadUnit is the linker's Loader: a fragment it was given earlier, read back from its blob.
func (st *wsState) loadUnit(unit string, tier graph.Tier) (*graph.Fragment, error) {
	blob, ok := st.units[unit]
	if !ok {
		return nil, fmt.Errorf("graph: no blob for unit %s", unit)
	}
	f, err := st.svc.decode(blob)
	if err != nil {
		return nil, err
	}
	f.Unit = unit
	return st.mounted(f), nil
}

// syncMembers reconciles the members with an exact tier with w: new members, and members whose
// exact packs changed, are queued; a member a touched file belongs to, or whose last pass read
// another content than the one on record (memberRec.Behind), is queued; exact facts of a
// pack no longer exact for the file's member are dropped. It reports whether facts changed.
func (st *wsState) syncMembers(w Workspace, touched map[string]bool) bool {
	want := map[string][]string{}
	for _, m := range w.Members {
		if packs := exactPacksOf(w, m); len(packs) > 0 {
			want[cleanDir(m.Dir)] = packs
		}
	}
	reshaped := false
	for dir, packs := range want {
		m := st.members[dir]
		switch {
		case m == nil:
			st.members[dir] = &memberRec{Dir: dir, Packs: packs, Pending: true}
			reshaped = true
		case !slices.Equal(m.Packs, packs):
			m.Packs, m.Pending = packs, true
			reshaped = true
		}
	}
	for dir := range st.members {
		if want[dir] == nil {
			delete(st.members, dir)
			reshaped = true
		}
	}
	for p := range touched {
		if m := st.members[w.exactMemberOf(p)]; m != nil {
			m.Pending = true
		}
	}
	for _, m := range st.members {
		m.Pending = m.Pending || m.Behind
	}
	if !reshaped {
		return false
	}
	// Drop exact facts a file's member no longer has a pack for.
	changed := false
	for p, rec := range st.files {
		if len(rec.Exact) == 0 {
			continue
		}
		var packs []string
		if m := st.members[w.exactMemberOf(p)]; m != nil {
			packs = m.Packs
		}
		stays := func(ref fragRef) bool {
			return slices.Contains(packs, ref.Pack) || slices.Contains(st.coveredBy(p), ref.Pack)
		}
		if !slices.ContainsFunc(rec.Exact, func(ref fragRef) bool { return !stays(ref) }) {
			continue
		}
		st.ensureLinker() // before its refs are filtered: it filters them too
		kept := rec.Exact[:0]
		for _, ref := range rec.Exact {
			if stays(ref) {
				kept = append(kept, ref)
				continue
			}
			st.linker.Remove(ref.Unit, graph.Exact)
			delete(st.units, ref.Unit)
			changed = true
		}
		rec.Exact = kept
	}
	return changed
}

// warmLater computes the current graph's query indices on another goroutine (query.Warm), so
// the first question on it does not pay for them: once per contents, so not again when the
// mapped file written from a warmed graph stands in for it. Caller holds st.mu.
func (st *wsState) warmLater() {
	if g := st.graph; g != nil {
		st.inFlight.Add(1)
		if !st.svc.goBackground(func() {
			defer st.inFlight.Add(-1)
			graph.Nudge()
			if query.Warm(g) {
				st.warms.Add(1)
			}
			g.DropResident()
		}) {
			st.inFlight.Add(-1)
		}
	}
}

// persistLater writes the table and snapshot of the current state on another goroutine; a write
// overtaken by a newer one is skipped. Caller holds st.mu.
func (st *wsState) persistLater() {
	if st.graph == nil || len(st.reread) > 0 {
		// Files whose fragments were lost before they were stored are read again by the next
		// refresh (lostStores): until then no table may record them as read.
		return
	}
	st.gen++
	gen := st.gen
	t := st.tableNow(gen)
	g := st.graph
	stores := slices.Clone(st.parsers)
	st.inFlight.Add(1)
	if !st.svc.goBackground(func() {
		defer st.inFlight.Add(-1)
		// The table names blobs: it is written once every one is stored.
		for _, h := range stores {
			<-h.stored
		}
		if len(stores) > 0 && st.settleStores(stores, t.blobs()) {
			return
		}
		// Off the workspace's lock: a one-file edit writes every file's record (jk's Java tree:
		// 8,000), which no question waits for. The names of the files it commits are put in front
		// when it is written (commit).
		slices.SortFunc(t.Files, func(a, b *fileRec) int { return strings.Compare(a.Path, b.Path) })
		data, err := json.Marshal(t)
		if err != nil {
			st.svc.log.Warn("graph: table", "err", err)
			return
		}
		if hook := st.svc.storesDone.Load(); hook != nil {
			(*hook)()
		}
		defer st.svc.freeMemory(false) // the write's garbage, the heap copy a mapped file replaced
		// Off the answer's path, so the collector may run more often: a merge's garbage would
		// otherwise double jkd's heap while a build runs beside it.
		defer lowGC(exactGOGC)()
		graph.Nudge()
		snap, delta, ok := st.write(gen, g, data)
		if !ok {
			return
		}
		if delta != "" {
			// The delta first (a large one too: once mapped, its heap copy goes), then, when
			// it has grown past a fraction of its base, the merge into a new base, from the
			// mapped files.
			if mapped := st.adoptDelta(g, gen, delta); mapped != nil && st.mergeDue(mapped) {
				st.mergeLater(gen, mapped, data)
			}
			return
		}
		st.adoptSnapshot(g, gen, snap)
	}) {
		st.inFlight.Add(-1)
	}
}

// tableNow is the state as the table of generation gen records it, sharing nothing a later refresh
// changes: the records and their refs are copied (they are changed in place), a report's lines are
// not (setLines). Caller holds st.mu.
func (st *wsState) tableNow(gen uint64) *table {
	t := &table{Root: st.root, Gen: gen, IndexedAt: st.indexedAt, IndexWall: st.indexWall, SourceRoots: maps.Clone(st.roots), SourceFilters: maps.Clone(st.filters), Unasked: maps.Clone(st.unasked)}
	n := 0
	for _, rec := range st.files {
		n += len(rec.Syn) + len(rec.Exact)
	}
	recs, refs := make([]fileRec, 0, len(st.files)), make([]fragRef, 0, n)
	copied := func(rs []fragRef) []fragRef {
		if len(rs) == 0 {
			return nil
		}
		at := len(refs)
		refs = append(refs, rs...)
		return refs[at:len(refs):len(refs)]
	}
	for _, rec := range st.files {
		c := *rec
		c.Syn, c.Exact = copied(rec.Syn), copied(rec.Exact)
		recs = append(recs, c)
	}
	t.Files = make([]*fileRec, len(recs))
	for i := range recs {
		t.Files[i] = &recs[i]
	}
	for _, k := range slices.Sorted(maps.Keys(st.reports)) {
		r := *st.reports[k]
		t.Reports = append(t.Reports, &r)
	}
	for _, d := range slices.Sorted(maps.Keys(st.members)) {
		m := *st.members[d]
		m.Pending = m.Pending || st.running[d]
		// Written off the lock (persistLater), while a pass adds to the member's own.
		m.Env, m.By, m.Beside = maps.Clone(m.Env), maps.Clone(m.By), maps.Clone(m.Beside)
		t.Members = append(t.Members, &m)
	}
	return t
}

// blobs are the syntactic fragments the table names.
func (t *table) blobs() map[string]bool {
	named := map[string]bool{}
	for _, rec := range t.Files {
		for _, r := range rec.Syn {
			if r.Blob != "" {
				named[r.Blob] = true
			}
		}
	}
	return named
}

// settleStores forgets parse helpers done storing and deals with what they could not store
// (lostStores). It reports whether the table about to be written names a blob that is not there.
func (st *wsState) settleStores(done []*parser, named map[string]bool) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.parsers = slices.DeleteFunc(st.parsers, func(p *parser) bool { return slices.Contains(done, p) })
	lost, files := map[string]bool{}, map[string]bool{}
	for _, h := range done {
		for i, es := range h.got {
			for _, e := range es {
				if h.lost[e.blob] && !st.svc.blobs.has(e.blob) {
					lost[e.blob], files[h.paths[i]] = true, true
				}
			}
		}
	}
	if len(lost) == 0 {
		return false
	}
	st.lostStores(lost, files)
	for b := range lost {
		if named[b] {
			return true
		}
	}
	return false
}

// lostStores is fragments a parse helper reported that neither it nor this process could store
// (the disk is full): the facts linked from them stay in memory, but no table may name their
// blobs. Each file the helper spooled one for, and each whose fragments name one, is read again
// by the next refresh (its digest and stat are forgotten), and no table is written before
// (st.reread): by the helper's own record, since a linker rebuilt meanwhile (ensureLinker, for an
// exact pass) leaves such a file with no refs at all. The linker goes, so that refresh builds it
// from the cache. Caller holds st.mu.
func (st *wsState) lostStores(lost, files map[string]bool) {
	if !st.loaded {
		return
	}
	n := 0
	for p, rec := range st.files {
		if files[p] || slices.ContainsFunc(rec.Syn, func(r fragRef) bool { return lost[r.Blob] }) {
			rec.Digest, rec.Mod = "", 0
			if st.reread == nil {
				st.reread = map[string]bool{}
			}
			st.reread[p] = true
			n++
		}
	}
	st.svc.log.Warn("graph: fragments not stored; the next refresh reads their files again", "root", st.root, "blobs", len(lost), "files", n)
	if n > 0 {
		st.dropLinker()
		st.ahead = true
	}
}

// adoptDelta maps the delta just written of g and makes it the graph (and the linker's overlay)
// in place of g's heap copy, unless something newer took its place meanwhile.
func (st *wsState) adoptDelta(g *graph.Graph, gen uint64, path string) *graph.Graph {
	base, _ := g.Base()
	mapped, err := graph.MapDeltaFile(path, base)
	if err != nil {
		st.svc.log.Warn("graph: mapping the delta", "path", path, "err", err)
		return nil
	}
	mapped = mapped.StandIn(g)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.linker != nil && st.linker.AdoptDelta(mapped, g) {
		st.freeze(gen) // when never frozen, or many files linked since
	}
	if st.graph == g {
		st.graph = mapped
		st.warmLater()
	}
	st.dropColdLinker()
	st.measure()
	st.svc.releaseIfDone(st) // on disk now
	return mapped
}

// adoptSnapshot maps the snapshot just written of g: in the page cache rather than the heap, for
// queries and as the linker's base, unless something newer took its place meanwhile.
func (st *wsState) adoptSnapshot(g *graph.Graph, gen uint64, snap string) {
	mapped, err := graph.MapSnapshotFile(snap)
	if err != nil {
		st.svc.log.Warn("graph: mapping the snapshot", "path", snap, "err", err)
		return
	}
	// One stand-in for the graph and the linker's base: their memo is one, so the next edit's
	// indices lie over what the graph's questions computed.
	stand := mapped.StandIn(g)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.linker != nil && st.linker.AdoptBase(stand, g) {
		st.freeze(gen)
	}
	if st.graph == g || st.graph != nil && st.graph.StandsFor(g) {
		st.graph = stand
		st.warmLater()
	}
	// The merge read the whole of the old base: its pages would stay in jkd's resident set
	// until a collection unmaps it (150 MiB on jk's tree). A query still on it faults back in
	// what it reads.
	g.DropResident()
	st.dropColdLinker()
	st.measure()
	st.svc.releaseIfDone(st) // on disk now
}

// mergeRatio: an overlay with more edges than its base's 1/mergeRatio (and at least mergeMin)
// is merged into a new base snapshot on disk; below it every change writes only the delta.
var (
	mergeRatio = 8
	mergeMin   = 1 << 16
)

// writeMerge writes a merge's snapshot (tests hold it).
var writeMerge = graph.WriteSnapshotFile

// mergeDue reports whether g's overlay is large enough to merge into its base.
func (st *wsState) mergeDue(g *graph.Graph) bool {
	_, edges := g.Overlay()
	base, _ := g.Base()
	_, baseEdges := base.Size()
	return edges > max(mergeMin, baseEdges/mergeRatio)
}

// mergeReq is a generation due a merge into a new base: its graph and its table.
type mergeReq struct {
	gen uint64
	g   *graph.Graph
	t   []byte
}

// mergeLater merges g (generation gen, already persisted as a delta) into a new base snapshot
// (mergeOne), one merge at a time per workspace: while one runs, the newest generation due one
// waits for the slot, and when the merge ends (committed or overtaken) that generation's starts,
// unless a newer one was persisted meanwhile (its own persisting goroutine calls again). Edits
// faster than a merge (an agent editing in a loop on a busy machine) so never run more than one
// merge, a whole snapshot each, at once. Caller holds no lock; it runs on the persisting
// goroutine, which runs the queued merges too (inFlight counts them).
func (st *wsState) mergeLater(gen uint64, g *graph.Graph, t []byte) {
	st.pmu.Lock()
	if st.merging {
		if st.mergeNext == nil || gen > st.mergeNext.gen {
			st.mergeNext = &mergeReq{gen, g, t}
		}
		st.pmu.Unlock()
		return
	}
	st.merging = true
	st.pmu.Unlock()
	for {
		st.pmu.Lock()
		st.mergeRuns++
		st.pmu.Unlock()
		st.mergeOne(gen, g, t)
		st.pmu.Lock()
		next := st.mergeNext
		st.mergeNext = nil
		if next == nil || next.gen != st.persisted {
			st.merging = false
			st.pmu.Unlock()
			return
		}
		st.pmu.Unlock()
		gen, g, t = next.gen, next.g, next.t
	}
}

// mergeOne writes g (generation gen) as a new base snapshot, merging its overlay into its mapped
// base section by section at the lowest CPU priority, then commits the table naming it with no
// delta and adopts it: unless a newer generation was persisted meanwhile.
//
// The low-priority write holds no lock: st.pmu is taken by the next edit's write and by
// onDisk, which every question's refresh, status and unload calls under st.mu. Held across a
// merge on a thread at nice 19, it made them wait on that thread, which a busy machine starves
// (beside 3 busy threads a CPU it gets ~0.5% of one): a question waited behind work that yields
// to everything. Only the commit takes it, at the persisting goroutine's own priority.
//
// A merge overtaken by a newer delta cannot commit (that delta names the old base), so a steady
// stream of edits could overtake every merge while the delta grows: once one was, the next
// write is a whole snapshot (write, st.starved), at its own priority, and lands.
func (st *wsState) mergeOne(gen uint64, g *graph.Graph, t []byte) {
	st.pmu.Lock()
	due := st.persisted == gen
	st.pmu.Unlock()
	if !due {
		return
	}
	snap := filepath.Join(st.dir, fmt.Sprintf("snapshot-%d.bin", gen))
	var err error
	lowPriority(func() { err = writeMerge(snap, g) })
	if err != nil {
		st.svc.log.Warn("graph: merging the delta", "err", err)
		return
	}
	st.pmu.Lock()
	if st.persisted != gen {
		// A newer generation was committed while this one was written (its commit may have
		// removed this file already). Over the old base, it leaves the merge to the next write.
		st.starved = st.delta != ""
		st.pmu.Unlock()
		os.Remove(snap)
		return
	}
	if !st.commit(snap, "", t) {
		st.pmu.Unlock()
		return
	}
	st.merges++
	st.pmu.Unlock()
	st.adoptSnapshot(g, gen, snap)
}

// dropColdLinker drops a linker a background refresh built once the state is on disk, unless
// the workspace was asked about within Config.LinkerIdle since. Caller holds st.mu.
func (st *wsState) dropColdLinker() {
	if !st.coldLinker || st.linker == nil {
		return
	}
	idle := st.svc.linkerIdle()
	if idle < 0 || time.Since(st.used) < idle {
		st.coldLinker = false // asked about: an ordinary linker now
		return
	}
	if st.working || !st.onDisk() {
		return // the snapshot write that follows calls again
	}
	st.dropLinker()
	st.coldLinker = false
	st.svc.freeMemory(false)
}

// write persists g as generation gen, unless a newer one was written: as a delta over the
// snapshot on disk when g is an overlay of it, else as a whole
// snapshot (an overlay merged into its mapped base as it is written); then the table, the commit
// point. It returns the snapshot's path, the delta's ("" for none) and whether it wrote. Caller
// holds no lock.
func (st *wsState) write(gen uint64, g *graph.Graph, t []byte) (snap, delta string, ok bool) {
	st.pmu.Lock()
	defer st.pmu.Unlock()
	if gen <= st.persisted {
		return "", "", false
	}
	if err := os.MkdirAll(st.dir, 0o700); err != nil {
		st.svc.log.Warn("graph: state directory", "err", err)
		return "", "", false
	}
	// After a merge was overtaken (mergeOne), the overlay is written merged, whole.
	if sum, has := g.BaseSum(); has && !st.starved && st.snapshot != "" && sum == st.baseSum {
		if files, _ := g.Overlay(); files > 0 {
			name := fmt.Sprintf("delta-%d.bin", gen)
			delta = filepath.Join(st.dir, name)
			if err := graph.WriteDeltaFile(delta, g); err == nil {
				if !st.commit(st.snapshot, delta, t) {
					return "", "", false
				}
				st.persisted = gen
				return st.snapshot, delta, true
			} else {
				st.svc.log.Warn("graph: delta", "err", err)
			}
		}
	}
	name := fmt.Sprintf("snapshot-%d.bin", gen)
	snap = filepath.Join(st.dir, name)
	// A base the linker built on disk is already this snapshot: it is renamed, not written again.
	if f := g.SnapshotFile(); f == "" || filepath.Dir(f) != filepath.Clean(st.dir) || os.Rename(f, snap) != nil {
		if err := graph.WriteSnapshotFile(snap, g); err != nil {
			st.svc.log.Warn("graph: snapshot", "err", err)
			return "", "", false
		}
	}
	if !st.commit(snap, "", t) {
		return "", "", false
	}
	st.persisted = gen
	return snap, "", true
}

// commit writes the table t (JSON, naming neither) naming snapshot snap and delta (none when ""),
// then removes every other snapshot and delta: until the table is renamed into place, the
// previous one and the files it names stand. Caller holds st.pmu.
func (st *wsState) commit(snap, delta string, t []byte) bool {
	names := map[string]string{"snapshot": filepath.Base(snap)}
	if delta != "" {
		names["delta"] = filepath.Base(delta)
	}
	head, err := json.Marshal(names)
	if err == nil && (len(t) < 2 || t[0] != '{') {
		err = errors.New("not an object")
	}
	if err == nil {
		data := append(head[:len(head)-1:len(head)-1], ',')
		if len(t) == 2 {
			data = head
		} else {
			data = append(data, t[1:]...)
		}
		err = cas.WriteFileAtomic(filepath.Join(st.dir, "table.json"), data, 0o600)
	}
	if err != nil {
		st.svc.log.Warn("graph: table", "err", err)
		if snap != st.snapshot {
			os.Remove(snap)
		}
		if delta != "" {
			os.Remove(delta)
		}
		return false
	}
	for _, pat := range []string{"snapshot-*.bin", "delta-*.bin"} {
		olds, _ := filepath.Glob(filepath.Join(st.dir, pat))
		for _, o := range olds {
			if o != snap && o != delta {
				os.Remove(o)
			}
		}
	}
	if delta == "" {
		st.starved = false
	}
	if snap != st.snapshot {
		st.snapshot = snap
		st.baseSum, _ = graph.SnapshotSum(snap)
		st.removeOtherSearches()
	}
	st.delta, st.snapshotAt = delta, st.svc.cfg.Now()
	return true
}

// progress is member d's pending pass, if any. Caller holds st.mu.
func (st *wsState) progress(d string, now time.Time) (PassProgress, bool) {
	m := st.members[d]
	if m == nil || !m.Pending && !st.running[d] && !m.Deferred && !m.Behind {
		return PassProgress{}, false
	}
	p := PassProgress{Member: d, First: m.ExactAt.IsZero(), Deferred: m.Deferred && !m.Pending && !st.running[d], Behind: m.Behind && !m.Pending && !st.running[d]}
	if t, ok := st.started[d]; ok && st.running[d] {
		p.Running, p.Started, p.Elapsed = true, t, now.Sub(t)
	}
	// A daemon's first pass reads every package; later ones only what changed, so a slow cold
	// first pass is no estimate for them (no estimate: Answer takes a short look).
	if st.passes[d] == 0 {
		p.Expected = cmp.Or(m.FirstWall, m.ExactWall)
	} else {
		p.Expected = m.LaterWall
	}
	return p, true
}

// view is the current graph with the exact tier's state. Caller holds st.mu.
func (st *wsState) view() View {
	if st.graph != nil && !slices.EqualFunc(st.graph.Unread(), st.unread, func(a, b graph.UnreadFile) bool {
		return a.Path == b.Path && a.Reason == b.Reason && slices.Equal(a.Schemes, b.Schemes)
	}) {
		st.graph = st.graph.WithUnread(st.unread) // what the walk skipped changed, no file did
	}
	v := View{Graph: st.graph, Root: st.root, Members: st.ws.Members, Refactor: st.ws.Refactor, MemoryWait: st.memWait, st: st, gen: st.gen}
	if v.Graph == nil {
		v.Graph = graph.NewLinker(st.root).Graph().WithUnread(st.unread)
	}
	v.Graph = v.Graph.WithNoBuild(st.noBuildSet())
	if e := st.embedding(); e != nil {
		v.Graph = v.Graph.WithElsewhere(e)
	}
	if ws := st.ws; ws.Apart != nil {
		v.Graph = v.Graph.WithApart(func(a, b string) bool {
			ma, mb := ws.memberOf(a), ws.memberOf(b)
			return ma != "" && mb != "" && ws.Apart(ma, mb)
		})
	}
	if g, reg, out := v.Graph, st.reg, st.asideDirs; len(out) > 0 {
		v.Graph = v.Graph.WithAside(func(ids []string) []string {
			return aside(st.root, out, reg, func(p string) bool { _, ok := g.Node(graph.FileID(p)); return ok }, ids)
		})
	}
	dirs := make([]string, 0, len(st.members))
	for d := range st.members {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)
	now := time.Now()
	builds, counted := uint64(0), false // the passing builds, read once a member failed
	var notes []string
	v.rest = len(dirs) > 0
	for _, d := range dirs {
		m := st.members[d]
		if p, ok := st.progress(d, now); ok {
			v.Pending = append(v.Pending, d)
			v.Passes = append(v.Passes, p)
			v.rest = v.rest && (m.Rest || m.Deferred)
			v.envSet = v.envSet || st.envDropped[d]
		}
		if m.Err != "" {
			if v.Failed == nil {
				v.Failed = map[string]string{}
			}
			v.Failed[d] = m.Err
			if !counted {
				builds, counted = st.svc.buildsUnder(st.root), true
			}
			a, wait := st.failedAgain(d, m, builds, st.svc.cfg.Now())
			notes = append(notes, failedNote(d, m.Err, a, wait))
		} else if m.Diagnostics > 0 {
			notes = append(notes, fmt.Sprintf("the exact pass of member %s reported %d problem%s (first: %s); facts the checker could not bind are missing", d, m.Diagnostics, plural(m.Diagnostics), diagHead(m.FirstDiag)))
		}
	}
	built, stale, never := st.reportState()
	v.Uncompiled = never
	for _, ps := range never {
		for _, p := range ps {
			if rec := st.files[p]; rec != nil {
				if v.since == nil {
					v.since = map[string]time.Time{}
				}
				v.since[p] = time.Unix(0, rec.Since)
			}
		}
	}
	for d, ps := range stale {
		if len(never[d]) == len(ps) {
			continue // every one never compiled
		}
		for _, p := range ps {
			if _, no := slices.BinarySearch(never[d], p); !no {
				if v.Changed == nil {
					v.Changed = map[string][]string{}
				}
				v.Changed[d] = append(v.Changed[d], p)
			}
		}
	}
	for _, ps := range v.Changed {
		slices.Sort(ps)
	}
	for _, r := range st.reports {
		if !built[r.Dir] && !slices.Contains(v.Unbuilt, r.Dir) {
			v.Unbuilt = append(v.Unbuilt, r.Dir)
		}
		{
			if v.reports == nil {
				v.reports = map[string][]time.Time{}
			}
			var at time.Time
			if r.read() {
				at = r.Written
			}
			v.reports[r.Dir] = append(v.reports[r.Dir], at)
		}
	}
	slices.Sort(v.Unbuilt)
	if len(stale) > 0 {
		notes = append(notes, staleNote(stale))
	}
	v.Outdated = st.outdated
	if v.Unplanned = st.unplanned(); len(v.Unplanned) > 0 {
		notes = append(notes, unplannedNote(v.Unplanned))
	}
	if v.Unwritten = st.unwritten(); len(v.Unwritten) > 0 {
		notes = append(notes, unwrittenNote(v.Unwritten))
	}
	if v.Stopped = st.stopped(); len(v.Stopped) > 0 {
		notes = append(notes, stoppedNote(v.Stopped))
	}
	v.Exact = (len(dirs) > 0 || len(built) > 0) && len(v.Pending) == 0 && len(v.Failed) == 0 && len(stale) == 0
	switch {
	case v.Exact:
		v.Tier = "exact"
	case st.anyExact():
		v.Tier = "mixed"
	default:
		v.Tier = "syntactic"
	}
	v.rest = v.rest && len(v.Pending) > 0 && len(stale) == 0
	v.AskAgain = askAgain(v.Passes)
	v.exactTier, v.notes = len(dirs) > 0 || len(built) > 0 || len(v.Unplanned) > 0, notes
	v.Note = strings.Join(append([]string{tierLine(v, v.exactTier, false)}, notes...), "; ")
	return v
}

// askAgain is when asking again should find every pending pass landed: the longest expected time
// left, rounded up to a whole second; 0 when no pass is pending or some pass has no estimate (or
// is overdue).
func askAgain(passes []PassProgress) time.Duration {
	var most time.Duration
	for _, p := range passes {
		r := p.Remaining()
		if r <= 0 {
			return 0
		}
		most = max(most, r)
	}
	if most <= 0 {
		return 0
	}
	return (most + time.Second - 1).Truncate(time.Second)
}

// tierLine is the answer's tier in one sentence, with how far a pending exact pass is and when to
// ask again. exactTier: some member has a pack that offers the exact tier. own: every exact
// pass has landed, so what keeps the answer from exact is in its own files.
// outlineTierLine is the tier line of an answer resting on files only the outline tier read.
func outlineTierLine(c graph.Coverage) string {
	const what = "declarations and structure with line ranges, read by a file format's scanner, no references, so what uses them is matched by name"
	if c.Outline == c.Files {
		return "tier outline: " + what
	}
	return fmt.Sprintf("tier mixed: %d of %d files this answer rests on have only outline facts (%s)", c.Outline, c.Files, what)
}

func tierLine(v View, exactTier, own bool) string {
	var s string
	switch {
	case v.Tier == "exact":
		return "tier exact: type-checked facts"
	case own && v.Tier == "syntactic":
		return "tier syntactic: no type checker read the files this answer rests on, so its edges are graded declared, inferred or ambiguous, never bound"
	case own:
		return "tier mixed: some files this answer rests on have only syntactic facts, were skipped, or were not read whole"
	case !exactTier:
		return "tier syntactic: no pack offers type-checked facts here, so edges are graded declared, inferred or ambiguous, never bound"
	case v.envSet && len(v.Failed) == 0:
		s = "tier " + v.Tier + ": the type-checked facts were read in another environment, whose settings they depend on differ from this asker's, so they are set aside until the pass in this one lands"
	case v.Tier == "mixed" && v.rest:
		s = "tier mixed: the type-checked facts of what the build compiled have landed; the files they leave answer from syntactic facts until the rest of the pass lands"
	case v.Tier == "mixed":
		s = "tier mixed: files changed since the last exact pass answer from syntactic facts, and other files' exact facts may predate the change"
	case len(v.Failed) > 0:
		// The failure first, whatever runs again: what runs it again follows in the note.
		s = "tier syntactic: the type-checked pass failed (below), so edges are graded declared, inferred or ambiguous, never bound"
	default:
		s = "tier syntactic: no type-checked pass has landed yet, so edges are graded declared, inferred or ambiguous, never bound"
	}
	if len(v.Passes) == 0 {
		return s
	}
	var parts []string
	for _, p := range v.Passes {
		if len(v.Passes) == 1 && p.Member == "." {
			parts = append(parts, p.String())
		} else {
			parts = append(parts, "member "+p.Member+" "+p.String())
		}
	}
	s += "; exact pass " + strings.Join(parts, ", ")
	if v.AskAgain > 0 {
		return s + fmt.Sprintf(": ask again in ~%d s for the type-checked answer", int(v.AskAgain/time.Second))
	}
	return s + ": ask again shortly for the type-checked answer"
}

// anyExact reports whether some file has exact facts for its current content. Caller holds st.mu.
func (st *wsState) anyExact() bool {
	for _, rec := range st.files {
		for _, ref := range rec.Exact {
			if ref.Digest == rec.Digest {
				return true
			}
		}
	}
	return false
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// status is Status from the state in memory. Caller holds st.mu.
func (st *wsState) status(w Workspace) Status {
	s := Status{Root: st.root, Indexed: st.graph != nil || len(st.files) > 0, Files: len(st.files),
		IndexedAt: st.indexedAt, IndexWall: st.indexWall, RefreshedAt: st.refreshedAt, RefreshWall: st.refreshWall,
		Extracted: st.extracted, CacheHits: st.hits, StoppedFiles: st.stopped()}
	if fi, err := os.Stat(filepath.Join(st.dir, activeFile)); err == nil {
		s.LastActive = fi.ModTime()
		s.ActiveUntil = s.LastActive.Add(st.svc.activeWindow())
		s.Active = st.svc.cfg.Now().Before(s.ActiveUntil)
	}
	if st.graph != nil {
		s.Nodes, s.Edges = st.graph.Size()
		st.graph.IDPrefix("file:", func(n graph.Node) bool {
			if n.Tier == graph.Outline {
				s.OutlineFiles++
			} else if n.Partial {
				s.PartialFiles++ // a scanner's cut-off (a lock file past its bound) is no code unread
			}
			return true
		})
	}
	unplanned := st.unplanned()
	byDir := map[string]*MemberStatus{}
	for _, m := range w.Members {
		d := cleanDir(m.Dir)
		if byDir[d] != nil {
			continue
		}
		ms := &MemberStatus{Dir: d, Tiers: []string{"syntactic"}, ExactPacks: exactPacksOf(w, m)}
		for _, r := range st.reports {
			if r.Dir == d && len(r.Lines) > 0 && !slices.Contains(ms.ExactPacks, r.Pack) {
				ms.ExactPacks = append(ms.ExactPacks, r.Pack) // its exact facts come with its builds
			}
		}
		ms.Unplanned = len(unplanned[d]) > 0
		if len(ms.ExactPacks) > 0 {
			ms.Tiers = append(ms.Tiers, "exact")
		}
		if r := st.members[d]; r != nil {
			ms.Pending = r.Pending || st.running[d] || r.Deferred || r.Behind // a deferred rest: not exact yet
			ms.ExactAt, ms.ExactWall, ms.ExactErr, ms.Diagnostics, ms.FirstDiag = r.ExactAt, r.ExactWall, r.Err, r.Diagnostics, r.FirstDiag
			if r.Err != "" {
				ms.Again = failedStatus(st.failedAgain(d, r, st.svc.buildsUnder(st.root), st.svc.cfg.Now()))
			}
			if p, ok := st.progress(d, time.Now()); ok {
				ms.Pass, ms.Progress = p, "exact pass "+p.String()
			}
		}
		byDir[d] = ms
	}
	gave := map[[2]string]bool{} // the member and pack of every exact fact
	for p, rec := range st.files {
		ms := byDir[w.exactMemberOf(p)]
		if ms == nil {
			continue
		}
		ms.Files++
		exact := false
		for _, ref := range rec.Exact {
			if ref.Digest == rec.Digest {
				exact = true
				gave[[2]string{ms.Dir, ref.Pack}] = true
			}
		}
		if exact {
			ms.ExactFiles++
		}
	}
	if st.graph != nil {
		s.UncheckedFiles = len(query.Unchecked(st.graph.WithNoBuild(st.noBuildSet()), func(p string) bool {
			ms := byDir[w.exactMemberOf(p)]
			return ms != nil && slices.ContainsFunc(ms.ExactPacks, func(pack string) bool { return !gave[[2]string{ms.Dir, pack}] })
		}))
	}
	for _, ms := range byDir {
		s.Members = append(s.Members, *ms)
	}
	slices.SortFunc(s.Members, func(a, b MemberStatus) int { return strings.Compare(a.Dir, b.Dir) })
	st.pmu.Lock()
	s.Snapshot, s.SnapshotAt = st.snapshot, st.snapshotAt
	st.pmu.Unlock()
	return s
}

// pipeOrdered runs produce on its own goroutine; each work it emits runs on one of GOMAXPROCS
// goroutines, and apply gets the results on the calling goroutine in the order emitted. At most
// window works are emitted and not yet applied (emit blocks). It returns produce's error after
// every emitted work was applied.
func pipeOrdered[R any](window int, produce func(emit func(func() R)) error, apply func(R)) error {
	type slot struct {
		work func() R
		r    R
		done chan struct{}
	}
	order := make(chan *slot, max(window, 1))
	work := make(chan *slot, max(window, 1))
	var wg sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for s := range work {
				s.r = s.work()
				close(s.done)
			}
		}()
	}
	var perr error
	go func() {
		defer close(order)
		defer close(work)
		perr = produce(func(w func() R) {
			s := &slot{work: w, done: make(chan struct{})}
			order <- s // the window: blocks while window works wait to be applied
			work <- s
		})
	}()
	for s := range order {
		<-s.done
		apply(s.r)
	}
	wg.Wait()
	return perr
}

// diagHead is a checker's message as a note quotes it: its first line, at most 200 bytes (a
// type checker's chain of reasons runs over many lines that say nothing of the facts missing).
func diagHead(msg string) string {
	msg, _, _ = strings.Cut(strings.TrimSpace(msg), "\n")
	if len(msg) > 200 {
		i := 200
		for i > 0 && !utf8.RuneStart(msg[i]) {
			i--
		}
		msg = msg[:i] + "…"
	}
	return strings.TrimSpace(msg)
}
