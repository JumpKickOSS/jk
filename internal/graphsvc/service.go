package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Source resolves a directory to its workspace. The service calls it on every Graph, so members
// and packs may change between calls.
type Source interface {
	Workspace(ctx context.Context, dir string) (Workspace, error)
}

// Typed is a pack's graph/extract answer handed over typed (Workspace.ExtractFragments):
// protocol.ExtractResult with the fragments decoded.
type Typed struct {
	Fragments   []*graph.Fragment
	Diagnostics []protocol.Diagnostic
	Partial     bool
}

// Workspace is what the service needs to know about one workspace.
type Workspace struct {
	// Root is the workspace root; made absolute and clean.
	Root string
	// Members are the workspace's members. A file belongs to the member with the longest Dir
	// holding it.
	Members []Member
	// Extract asks a pack for exact-tier fragments (pack contract graph/extract); nil: no
	// exact tier.
	Extract func(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error)
	// ExtractFragments, when set, answers graph/extract for a pack running in this process with
	// typed fragments, skipping the JSON round-trip; typed false (a pack out of process) sends
	// the request to Extract instead. The service does not modify the fragments.
	ExtractFragments func(ctx context.Context, pack string, p protocol.ExtractParams) (r Typed, typed bool, err error)
	// ExactPacks are the packs whose descriptor lists graph/extract with the exact tier.
	ExactPacks []string
	// AskPacks are the packs whose descriptor lists graph/extract without the exact tier: their
	// exact facts come with their builds (Reports), and graph/extract answers a refactoring's
	// questions only (Moves, MoveType, Prove), through Extract. No pass runs on them.
	AskPacks []string
	// Syntax configures the syntactic extractors; nil derives it from the workspace's files
	// ([syntactic.Discover]).
	Syntax *syntactic.Options
	// PackEnv is the part of an asker's environment (NAME → value) a pack's exact pass is
	// handed (ExtractParams.Env): what the pack's descriptor asks for. env nil stands for an
	// asker that sent none (jkd's minimal environment). Its result's digest is the identity of
	// the pack's exact facts (env.go), unless EnvIdentity answers for the pack. nil: passes get no
	// environment.
	PackEnv func(pack string, env map[string]string) map[string]string
	// EnvIdentity is, for a pack whose descriptor says envIdentity, the identity of the exact facts
	// a pass under env (PackEnv's part) would read, as the pack resolves it (env.go); ok false for
	// a pack that answers none. nil: none does.
	EnvIdentity func(ctx context.Context, pack string, env map[string]string) (id string, ok bool, err error)
	// ExtractorBuild names the build of the code that reads pack's exact facts, in graph/extract or in
	// its compiles: another build may read the same source otherwise, so the facts one made do not
	// answer for another. "" when it is not known; nil: it is of no pack.
	ExtractorBuild func(pack string) string
	// Reports are the build reports of exact graph facts (protocol.ReportGraph) the workspace's
	// actions declare: a pack whose compile emits its facts needs no exact pass (reports.go).
	Reports []Report
	// ReportKey names the cache record holding the report output of action's last build, as build of
	// its pack (ExtractorBuild) writes it, "" when none is known.
	ReportKey func(action, output, build string) string
	// OpenReport opens the report the cache record key holds, fetching it from a remote cache when
	// this host lacks it, and says when it was made. An error: not available.
	OpenReport func(ctx context.Context, key string) (io.ReadCloser, time.Time, error)
	// SkipDirs are, by pack, the directory names a pack's descriptor says hold no member
	// sources (graph.skipDirs): not walked inside the members that pack builds.
	SkipDirs map[string][]string
	// AsideDirs are, by pack, the directory names its builds pass over but for what something
	// they compile imports (graph.asideDirs): not walked either (outside.go).
	AsideDirs map[string][]string
	// Installed are, by pack, the files that say which tools its exact pass reads a member with
	// (graph.installed, installed.go).
	Installed map[string][]string
	// Refactor are the packs' refactoring rules (graph.refactor in their descriptors), by pack.
	Refactor map[string]*protocol.RefactorRules
	// Unextracted are, by pack, the sources its members compile that no extractor reads
	// (graph.unextracted): answers count them as unread.
	Unextracted map[string]protocol.UnextractedSources
	// Embedded are, by pack, how code of its language is known in a file of another format
	// (graph.embedded): answers say where it writes what they are about.
	Embedded map[string]protocol.EmbeddedSources
	// Suffixes are, by pack, the file name endings of the sources it builds and reads exactly
	// (graph.suffixes); a pack without: every file of its members. They decide which member's
	// exact pass reads a file ([exactMemberOf]) and that a file no member takes is one no build
	// compiles.
	Suffixes map[string][]string
	// Apart reports whether no member uses both members a and b (by Dir), directly or not, itself
	// counted, so that no program holds the code of both ([graph.Graph.WithApart]). nil: what some
	// member uses is not known.
	Apart func(a, b string) bool

	index *memberIndex // of Members, made when the service resolves the workspace
}

// Member is one member of a workspace.
type Member struct {
	// Dir is workspace-relative and slash-separated, "." for the root.
	Dir string
	// Packs are the names of the packs that build it.
	Packs []string
	// SourceRoots are the directories whose files its builds compile, member-relative
	// (protocol.MemberReadResult.SourceRoots); nil: not said, the last ones said are kept, and
	// before any every code file may be compiled.
	SourceRoots []string
	// SourceFilters narrow SourceRoots (protocol.MemberReadResult.SourceFilters): files a root's
	// filters leave out are ones no build compiles. Kept and replaced with SourceRoots.
	SourceFilters []protocol.SourceFilter
}

// Config configures a Service.
type Config struct {
	// StateDir holds the snapshots, tables and fragment key index (under graph/).
	StateDir string
	// StateKey, when set, is part of each workspace's state directory name: two daemons of one
	// home (an elevated jk's and an unelevated one's, on Windows) each rewrite and delete the
	// files of the state they serve, and keep apart what they would otherwise both rewrite. The
	// fragments, the key index and the blobs they share are content-addressed.
	StateKey string
	// Store holds fragment blobs; nil keeps them under StateDir/graph/blobs.
	Store *cas.Store
	// Logger receives index and refresh timings (debug) and failures (warn); nil discards.
	Logger *slog.Logger
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// OnForget, when set, is told each root whose graph was deleted (unused past the window, its
	// root gone, or taken for the cache limit): whatever is kept beside that graph goes too. It is
	// called with no lock held.
	OnForget func(root string)
	// OnRefresh, when set, is called after every refresh that changed files (and after the
	// first index, with before == nil), with the graph it replaced, the graph it made, and the
	// workspace-relative slash paths whose content changed (added and deleted included),
	// sorted. It runs on the refreshing goroutine with the workspace's lock held: it must not
	// call back into the Service. Exact passes that replace facts without file changes do not
	// call it.
	OnRefresh func(root string, before, after *graph.Graph, changed []string)
	// AnswerWait is how long after a question was asked ([WithAsked], else the call)
	// [Service.Answer] waits for a pending exact pass before it answers from what is ready: the
	// refresh counts against it. 0 is [DefaultAnswerWait], negative never waits. It does not wait at
	// all when the pass is expected to take longer than what is left of it (the member's last
	// recorded pass of the same kind); with no such record, AnswerWait bounds the wait alone.
	AnswerWait time.Duration
	// BuildWait is how long [Service.Answer] waits instead, whatever the estimate, when a
	// build-shaped job of the workspace passed since its passes last all landed (JobFinished):
	// the pass reads what that build compiled from the same build cache, so its facts are
	// seconds away, and a question asked as the build or test ends gets them rather than a
	// syntactic answer (helm: the first answer after jk test was syntactic, exact ~5 s later).
	// It still does not wait for a pass expected to take longer. 0 is [DefaultBuildWait];
	// negative: AnswerWait.
	BuildWait time.Duration
	// IdleUnload is the TTL of a loaded graph: unused this long (no question, and no refresh or
	// exact pass that updated it), it is dropped from memory (the next question maps the snapshot
	// and its delta again, milliseconds): 0 is [DefaultIdleUnload], negative never.
	IdleUnload time.Duration
	// MemoryBudget is the bytes the loaded graphs may hold together (each workspace's [Tally]):
	// loading or growing one past it unloads the least recently used others first, and heavy
	// refreshes take turns under it (memory.go, heavy.go). 0: no budget.
	MemoryBudget int64
	// MaxLoaded caps how many workspaces' graphs are in memory at once, the least recently used
	// unloaded first; 0 is no cap (the budget and the TTL bound them); [PerRequest] keeps none
	// loaded between requests.
	MaxLoaded int
	// QuietDrop is how long after its last question a loaded graph's mapped pages (the
	// snapshot, the delta, the frozen linker) leave the process's resident set: they stay in
	// the page cache, and a question faults back in what it reads. 0 is [DefaultQuietDrop],
	// negative never.
	QuietDrop time.Duration
	// LinkerIdle drops a workspace's linker (about half of what a loaded workspace holds) after
	// this long without a question, keeping the graph: the next edit rebuilds it from the
	// fragment cache (no parsing; ~0.6 s for 600 files). 0 is [DefaultLinkerIdle], negative never.
	LinkerIdle time.Duration
	// SweepEvery is how often fragment blobs and cache keys no tracked file still names are
	// deleted (the first sweep runs a minute after New): 0 is [DefaultSweepEvery], negative
	// never. SweepGrace spares what was written or used more recently than that (0: an hour;
	// negative: nothing is spared for its age, so only for a service no refresh runs in).
	SweepEvery, SweepGrace time.Duration
	// StoreSwept says the shared Store's own retention deletes the blobs no user of it names
	// (jkd's cache pass): Sweep then only drops its marks on the fragments no table names, and
	// that pass deletes each unless another user (an action record) names the same digest.
	// Unset, Sweep deletes them from Store itself, as the store's only user.
	StoreSwept bool
	// ActiveWindow is how long a workspace stays graph-active after the last event that
	// activated it (active.go): 0 is [DefaultActiveWindow].
	ActiveWindow time.Duration
	// IndexMemoryLimit is a soft memory limit (bytes) the process runs under while a refresh
	// reads many files (a first index); 0 is none. It only lowers a limit already set
	// (GOMEMLIMIT, jkd's own). On jk's Java tree 384 MiB holds the read near 430 MiB of heap and
	// stack against ~610 but slows the first answer by a quarter or more, and the base build and
	// snapshot write after it peak near 600 MiB either way (BENCH.md): not set by default.
	IndexMemoryLimit int64
	// ParseCommand, when set, is the command (argv) of a helper process that parses the files of
	// a bulk read (a first index, a branch switch: at least 256 files to read) into the fragment
	// cache ([ServeParse] on its standard input and output), so the parser's memory (most of a
	// first index's: tree-sitter's node arenas and GLR scratch) is the helper's, given back when
	// it exits, not this process's. The refresh links each file as soon as the helper has
	// parsed it. A helper that fails leaves the files it did not parse to this process. Unset:
	// every parse runs in this process. jkd runs itself (jk daemon graph-parse).
	ParseCommand []string
	// Extractors, when set, registers the host's further extractors (the harnesses built into
	// it) after the built-in ones. The parse helper must register the same ([ServeParse]'s
	// extra): a helper whose extractors differ parses nothing.
	Extractors func(r *graph.Registry) error
}

// Defaults of the Config durations.
const (
	// DefaultAnswerWait: a first question's pass (a TypeScript package of 10 to 400 files on a
	// fresh daemon, its host started) landed in 0.8 to 2 s; one more request costs an agent
	// seconds and its whole context again (JK-7Y9NK).
	DefaultAnswerWait = 3 * time.Second
	DefaultBuildWait  = 20 * time.Second
	DefaultIdleUnload = 2 * time.Minute
	DefaultQuietDrop  = 15 * time.Second
	DefaultLinkerIdle = 2 * time.Minute
	DefaultSweepEvery = 6 * time.Hour
	defaultSweepGrace = time.Hour
	// backgroundPassFiles: a cold graph-active workspace of at most this many files gets its
	// pending exact passes after a build, so the next question finds them (this repository's
	// 700 files with room; jk's Java tree, 7,500, waits for its question).
	backgroundPassFiles = 2000
)

func (s *Service) indexMemoryLimit() int64 { return max(s.cfg.IndexMemoryLimit, 0) }

// MaxFileBytes is the size above which a file is not read (generated or minified code).
const MaxFileBytes = 4 << 20

// View is a workspace's graph as of the refresh a call made.
type View struct {
	// Graph is immutable and may be shared; nil never (an empty workspace has an empty graph).
	Graph *graph.Graph
	// Root is the absolute workspace root the graph's paths are relative to.
	Root string
	// Note is said after an answer: which tier answered, in one line, with a pending exact
	// pass's progress and when to ask again ("tier syntactic: …; exact pass running 1.2s of
	// about 4.1s: ask again in ~3 s for the type-checked answer"), then failed passes and the
	// problems a pass reported. Never empty.
	Note string
	// Lead is said before an answer, where its completeness line is: what keeps it from the facts
	// it is about to have (a compile running for its changed files, whose rows match by name
	// until it lands); "" for none.
	Lead string
	// Exact reports whether every member with an exact tier has exact facts for its current
	// content (no pass pending, none failed). False too when no member has an exact tier.
	Exact bool
	// Pending are the members whose exact pass is queued or running.
	Pending []string
	// Failed maps a member to the error of its last exact pass.
	Failed map[string]string
	// Tier says what answered: "exact" (every member with an exact tier has current exact
	// facts), "syntactic" (no file has exact facts) or "mixed" (some files answer from
	// syntactic facts: changed since the last exact pass, or never read by a type checker).
	Tier string
	// Passes are the exact passes queued or running, with their progress.
	Passes []PassProgress
	// AskAgain is how long until every pending pass should have landed (whole seconds, rounded
	// up); 0 when none is pending or one has no estimate.
	AskAgain time.Duration
	// Members are the workspace's members, and Refactor its packs' refactoring rules by pack,
	// as the last refresh found them.
	Members  []Member
	Refactor map[string]*protocol.RefactorRules
	// Uncompiled are, by member, the code files of members a build gave exact facts that no build
	// ever has (sources a plain build does not compile, such as tests under skip-tests): a build
	// that compiles them makes them exact. Files changed since their build are not listed.
	Uncompiled map[string][]string
	// Changed are, by member, the code files of members a build gave exact facts whose content
	// moved since the build read them (or that did not compile then): a build of those members
	// makes them exact again. Files no build ever compiled are in Uncompiled instead.
	Changed map[string][]string
	// Unbuilt are the members whose exact facts come from build reports that no build wrote yet.
	Unbuilt []string
	// Unplanned are, by member, the code files of members no build of this daemon planned though
	// a pack of theirs gives a sibling exact facts with its builds (left out of every build's
	// selection), and of those whose facts another build of their pack made (dropped: Outdated): a
	// build of those members makes them exact.
	Unplanned map[string][]string
	// Outdated is when this daemon last dropped facts another build of their pack made; zero: never.
	Outdated time.Time
	// Unwritten are, by member, the code files without exact facts of members whose planned
	// reports no build wrote (the compile failed, or has not run): named in the note.
	Unwritten map[string][]string
	// Stopped are the files whose last parse a limit stopped (graph.File.Stopped), in path order:
	// what they hold past that point is missing from every answer, which the note says.
	Stopped []string
	// MemoryWait is how long the refresh waited for its turn under the memory budget: another
	// workspace's heavy refresh or pass held it (heavy.go); 0 when it did not wait.
	MemoryWait time.Duration

	gen       uint64                 // which of its workspace's graphs it is (Digest)
	since     map[string]time.Time   // when each uncompiled file came to its path (fileRec.Since)
	reports   map[string][]time.Time // when each report member's plans declare was made, zero when none was read (FreshFor)
	exactTier bool                   // some member has a pack that offers the exact tier
	st        *wsState               // the workspace it is of (Search)
	rest      bool                   // every pending pass is the rest of a quick answer (memberRec.Rest)
	// envSet: exact facts were set aside because the asker's environment resolves differently
	// from the one they were read in, and the pass in the asker's has not landed (syncEnv).
	envSet bool
	notes  []string // the note's lines after the tier line
}

// Digest is the content digest (graph.Digest) of workspace file p the view's facts were read from;
// ok is false for a file it has no record of, or once a later refresh found other facts.
func (v View) Digest(p string) (d string, ok bool) {
	if v.st == nil {
		return "", false
	}
	v.st.mu.Lock()
	defer v.st.mu.Unlock()
	rec := v.st.files[p]
	if rec == nil || rec.Digest == "" || v.st.gen != v.gen {
		return "", false
	}
	return rec.Digest, true
}

// Root is the absolute root of the workspace holding dir, as every View of it names it; nothing is
// walked.
func (s *Service) Root(ctx context.Context, dir string) (string, error) {
	w, _, err := s.resolve(ctx, dir)
	return w.Root, err
}

// For is the view as one answer says it: Tier from the coverage of the files the answer rests
// on (exact only when every one has exact facts read whole and none was skipped), and the note's
// tier line to match. Tier and Note above describe the workspace; an answer about files no pack
// type-checks is syntactic beside an exact workspace. Coverage over no file keeps the view's.
func (v View) For(c graph.Coverage) View {
	t := c.Tier()
	if t == "" || t == v.Tier && c.Outline == 0 {
		return v
	}
	own := v.Tier == "exact" // the workspace's passes are done: the gap is in this answer's files
	v.Tier = t
	line := tierLine(v, v.exactTier, own)
	if c.Outline > 0 {
		line = outlineTierLine(c)
	}
	v.Note = strings.Join(append([]string{line}, v.notes...), "; ")
	return v
}

// AddNote adds a line to what the answer says after its tier line (kept by For).
func (v *View) AddNote(line string) {
	if line == "" {
		return
	}
	v.notes = append(slices.Clip(v.notes), line)
	v.Note += "; " + line
}

// FreshFor reports whether a build of members (every member when nil) would change no exact
// facts: none of their files changed since its build, each was planned (View.Unplanned), every
// report their plans declare was written, no exact pass of theirs is pending or failed, and every file no build compiled yet is
// one no build compiles: noBuild says so (a passing compile of the tests left it without facts),
// or it is not a test source and is older than every report of its member.
func (v View) FreshFor(members []string, noBuild func(p string) bool) bool {
	in := func(d string) bool { return members == nil || slices.Contains(members, d) }
	for d := range v.Changed {
		if in(d) {
			return false
		}
	}
	for d, ps := range v.Uncompiled {
		if in(d) && !v.noBuildCompiles(d, ps, noBuild) {
			return false
		}
	}
	for d := range v.Unplanned {
		if in(d) {
			return false
		}
	}
	for _, d := range v.Pending {
		if in(d) {
			return false
		}
	}
	for d := range v.Failed {
		if in(d) {
			return false
		}
	}
	for _, d := range v.Unbuilt {
		// No facts from the member's reports: never built, or built with no sources they cover
		// (every report it declares written, empty).
		if in(d) && !v.reportsWritten(d) {
			return false
		}
	}
	return true
}

// reportsWritten reports whether every report member d's plans declare was read from a build.
func (v View) reportsWritten(d string) bool {
	for _, at := range v.reports[d] {
		if at.IsZero() {
			return false
		}
	}
	return len(v.reports[d]) > 0
}

// noBuildCompiles reports whether member d's never-compiled files ps are ones no build compiles:
// every report the member's plan declares exists, and each file is older than the newest and was at
// its path before it, so a
// build of the member ran after it was written and still gave it no facts (fixtures, templates, sources of another tool).
func (v View) noBuildCompiles(d string, ps []string, noBuild func(string) bool) bool {
	var newest time.Time
	for _, at := range v.reports[d] {
		if at.IsZero() {
			return false // an action of the member that reports facts has not run (tests under -S)
		}
		if at.After(newest) {
			newest = at
		}
	}
	for _, p := range ps {
		if noBuild != nil && noBuild(p) {
			continue
		}
		if newest.IsZero() || query.TestPath(p) {
			return false // a test source may be one a build with the tests compiles
		}
		fi, err := os.Stat(filepath.Join(v.Root, filepath.FromSlash(p)))
		if err != nil || !fi.ModTime().Before(newest) || v.since[p].After(newest) {
			return false
		}
	}
	return true
}

// PassProgress is one member's exact pass that has not landed yet.
type PassProgress struct {
	Member string
	// Running: started (else queued behind another member's pass).
	Running bool
	// Started is when it started; Elapsed how long it has run.
	Started time.Time
	Elapsed time.Duration
	// Expected is how long it should take, from the member's last pass of the same kind (the
	// first pass of a daemon reads every package; later ones only what changed); 0 unknown.
	Expected time.Duration
	// First: no exact pass of this member ever landed (every file answers syntactically).
	First bool
	// Deferred: the rest of a background pass (memberRec.Deferred), which the next question
	// starts; nothing runs until then.
	Deferred bool
	// Behind: the last pass read a file that was changing (memberRec.Behind); the next question
	// runs it again, and nothing runs until then.
	Behind bool
}

// String is the progress in words: "running 1.2s of about 4.1s", "starting, about 4.1s
// expected" (queued behind another member's pass, or about to start).
func (p PassProgress) String() string {
	switch {
	case p.Behind:
		return "a file changed while it ran, the next question runs it again"
	case p.Deferred:
		return "the rest waits for a question (what no build compiled)"
	case !p.Running && p.Expected > 0:
		return fmt.Sprintf("starting, about %s expected", roundDur(p.Expected))
	case !p.Running:
		return "starting"
	case p.Expected > 0 && p.Elapsed < p.Expected:
		return fmt.Sprintf("running %s of about %s", roundDur(p.Elapsed), roundDur(p.Expected))
	case p.Expected > 0:
		return fmt.Sprintf("running %s, over the %s it took last time", roundDur(p.Elapsed), roundDur(p.Expected))
	default:
		return fmt.Sprintf("running %s, the first time", roundDur(p.Elapsed))
	}
}

// Remaining is the expected time left; 0 when unknown or overdue.
func (p PassProgress) Remaining() time.Duration {
	if p.Deferred || p.Behind {
		return 0
	}
	if !p.Running {
		return p.Expected
	}
	if p.Expected > p.Elapsed {
		return p.Expected - p.Elapsed
	}
	return 0
}

func roundDur(d time.Duration) string {
	switch {
	case d < 10*time.Millisecond:
		return max(d, time.Millisecond).Round(time.Millisecond).String()
	case d < time.Second:
		return d.Round(10 * time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	default:
		return d.Round(time.Second).String()
	}
}

// Status describes a workspace's graph without refreshing it.
type Status struct {
	Root string
	// Indexed is false when the workspace was never indexed (nothing in memory or on disk).
	Indexed bool
	// Active says the workspace is graph-active (active.go); LastActive is its last activating
	// event (zero when never) and ActiveUntil when its graph is deleted unless activated again.
	Active                  bool
	LastActive, ActiveUntil time.Time
	Files                   int
	Nodes, Edges            int
	// PartialFiles counts the code files the graph holds that were not read whole: a parse
	// stopped early, an extractor could not follow a part ([graph.File.Gaps]), a type checker
	// reported problems. A file only the outline tier read (a lock file past the scanner's
	// bound) is counted in OutlineFiles alone, as answers count it.
	PartialFiles int
	// StoppedFiles are those of them whose last parse a limit stopped (View.Stopped).
	StoppedFiles []string
	// OutlineFiles counts the files only the outline tier read (graph.Outline).
	OutlineFiles int
	// UncheckedFiles counts the code files that lack the exact facts a type checker here gives
	// their language (query.Unchecked): not those no build compiles, nor those of a language no
	// checker of this workspace reads.
	UncheckedFiles int
	Members        []MemberStatus
	// IndexedAt and IndexWall are the first full index (from an empty table).
	IndexedAt time.Time
	IndexWall time.Duration
	// RefreshedAt and RefreshWall are the last refresh in this process.
	RefreshedAt time.Time
	RefreshWall time.Duration
	// Snapshot is the last snapshot written or loaded; SnapshotAt when.
	Snapshot   string
	SnapshotAt time.Time
	// Extracted and CacheHits count syntactic fragments parsed and read from the cache by this
	// process for the workspace.
	Extracted, CacheHits int64
}

// MemberStatus is one member's share of a workspace's graph.
type MemberStatus struct {
	Dir string
	// Files is how many tracked files belong to it; ExactFiles how many of them have exact facts
	// read from their current content.
	Files, ExactFiles int
	// Tiers is "syntactic", plus "exact" when one of its packs offers the exact tier.
	Tiers []string
	// ExactPacks are those packs.
	ExactPacks []string
	// Pending: an exact pass is queued or running. ExactAt and ExactWall are the last pass.
	Pending   bool
	ExactAt   time.Time
	ExactWall time.Duration
	// Pass is the pending pass's progress (zero when none); Progress says it in words
	// ("exact pass running 1.2 s of about 4.1 s").
	Pass     PassProgress
	Progress string
	// ExactErr is the last pass's failure; Diagnostics how many problems it reported, FirstDiag
	// the first of them.
	ExactErr    string
	Diagnostics int
	FirstDiag   string
	// Again, when the last pass failed, says what runs it again: running again on what changed,
	// the next question, a question after a while (a pass that did not reach its end), or only a
	// change of its files or settings or a passing build (failed.go).
	Again string
	// Unplanned: no build of this daemon planned the member, though a pack of its gives a
	// sibling exact facts with its builds (View.Unplanned).
	Unplanned bool
}

// ErrClosed is returned by calls on a closed Service.
var ErrClosed = errors.New("graph service closed")

// Service keeps one graph per workspace root.
type Service struct {
	// passFiles: backgroundPassFiles (tests lower it).
	passFiles int
	cfg       Config
	src       Source
	blobs     blobStore
	keys      keyIndex
	// pending are the blobs running parse helpers spooled and may not have stored yet, by digest;
	// spools the spools of those helpers (spool.go).
	pendMu  sync.Mutex
	pending map[string]pendingBlob
	spools  map[string]bool
	// useMu keeps the sweep from deleting a fragment while it is being stored or read from the
	// cache: those hold it for reading and leave the fragment young, the sweep takes it to look at
	// one file's age again and delete it (sweep.go).
	useMu  sync.RWMutex
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// register, in tests, adds extractors after the built-in ones.
	register func(r *graph.Registry) error
	// tallyHook, in tests, is a loaded workspace's tally in place of measuring it.
	tallyHook atomic.Pointer[func(st *wsState) Tally]
	// answerWaits, in tests, is told each time [Service.Answer] starts waiting for a pending pass.
	answerWaits atomic.Pointer[func()]
	// In tests: helperExited runs once a parse helper has exited, before this process stores what
	// it left; storesDone in a persisting goroutine once every fragment its table names is stored,
	// before it writes (the state on disk at those moments); storeRestHook is storeRest's answer
	// for each fragment before it stores it (a store that fails).
	helperExited, storesDone atomic.Pointer[func()]
	storeRestHook            atomic.Pointer[func() error]

	// envs is each workspace's last asker's environment, by root, as wsState.env holds it: read
	// by the builds jkd starts for the graph (Env) without waiting for a refresh's lock.
	envMu sync.Mutex
	envs  map[string]map[string]string

	mu     sync.Mutex
	closed bool
	ws     map[string]*wsState
	// id names this service among the daemons that wrote a workspace's state: a pass that
	// failed in another failed under other packs (failed.go).
	id string

	busyMu sync.Mutex
	busy   map[string]int       // directories build-shaped jobs run in (yield.go)
	passed map[string]time.Time // when a build-shaped job last passed, by its directory (yield.go)
	// builds counts the build-shaped jobs that passed; passedAt is, by directory, the count at
	// the last that passed there: an order no clock tick can blur (buildsUnder).
	builds   uint64
	passedAt map[string]uint64

	heavy heavyGate // heavy refreshes and passes taking turns under the memory budget (heavy.go)

	freeMu    sync.Mutex
	freeTimer *time.Timer // the debounced FreeOSMemory
	closed2   bool        // under freeMu: no more timers
	collect   func()      // under freeMu: what freeMemory runs (nil: debug.FreeOSMemory; tests record it)
}

// New is a Service over src.
func New(cfg Config, src Source) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	base := filepath.Join(cfg.StateDir, "graph")
	var blobs blobStore = dirBlobs{dir: filepath.Join(base, "blobs")}
	if cfg.Store != nil {
		blobs = casBlobs{s: cfg.Store, owned: filepath.Join(base, "owned")}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{cfg: cfg, src: src, blobs: blobs, keys: keyIndex{dir: filepath.Join(base, "keys")},
		log: log, ctx: ctx, cancel: cancel, ws: map[string]*wsState{}, passFiles: backgroundPassFiles, id: newServiceID()}
	s.goBackground(s.janitor)
	return s
}

func (s *Service) idleUnload() time.Duration {
	if s.cfg.IdleUnload == 0 {
		return DefaultIdleUnload
	}
	return s.cfg.IdleUnload
}

func (s *Service) quietDrop() time.Duration {
	if s.cfg.QuietDrop == 0 {
		return DefaultQuietDrop
	}
	return s.cfg.QuietDrop
}

func (s *Service) linkerIdle() time.Duration {
	if s.cfg.LinkerIdle == 0 {
		return DefaultLinkerIdle
	}
	return s.cfg.LinkerIdle
}

func (s *Service) sweepEvery() time.Duration {
	if s.cfg.SweepEvery == 0 {
		return DefaultSweepEvery
	}
	return s.cfg.SweepEvery
}

// sweepGrace is the age below which the sweep spares an entry.
func (s *Service) sweepGrace() time.Duration {
	if s.cfg.SweepGrace == 0 {
		return defaultSweepGrace
	}
	return s.cfg.SweepGrace
}

// janitor unloads idle workspaces and sweeps unreferenced fragments until Close.
func (s *Service) janitor() {
	idle, linker, every, quiet := s.idleUnload(), s.linkerIdle(), s.sweepEvery(), s.quietDrop()
	if idle < 0 && linker < 0 && every < 0 && quiet < 0 {
		return
	}
	tick := time.Minute
	for _, d := range []time.Duration{idle, linker, quiet} {
		if d > 0 {
			tick = min(tick, max(d/4, 10*time.Millisecond))
		}
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	nextSweep := time.Now().Add(min(time.Minute, max(every, 0)))
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-t.C:
			if linker > 0 {
				s.dropIdleLinkers(now, linker)
			}
			if idle > 0 {
				s.unloadIdle(now, idle)
			}
			if quiet > 0 {
				s.dropQuiet(now, quiet)
			}
			if every > 0 && now.After(nextSweep) {
				if r, err := s.Sweep(s.ctx); err != nil {
					s.log.Warn("graph: sweep", "err", err)
				} else if r.Keys+r.Blobs > 0 {
					s.log.Info("graph: swept unreferenced fragments", "keys", r.Keys, "blobs", r.Blobs, "bytes", r.Bytes)
				}
				nextSweep = now.Add(every)
			}
		}
	}
}

// unloadIdle drops from memory the graphs of workspaces unused for idle (the TTL), once their
// state is on disk, no exact pass runs and no request uses them.
func (s *Service) unloadIdle(now time.Time, idle time.Duration) {
	freed := false
	for _, st := range s.states() {
		st.mu.Lock()
		if st.isLoaded() && !st.working && st.inUse == 0 && now.Sub(st.touched) >= idle && st.onDisk() {
			st.unload("idle")
			freed = true
		}
		st.mu.Unlock()
	}
	if freed {
		s.freeMemory(true)
	}
}

// dropQuiet lets the mapped pages of graphs not asked about for quiet leave the resident set,
// once per quiet spell.
func (s *Service) dropQuiet(now time.Time, quiet time.Duration) {
	s.mu.Lock()
	states := make([]*wsState, 0, len(s.ws))
	for _, st := range s.ws {
		states = append(states, st)
	}
	s.mu.Unlock()
	for _, st := range states {
		st.mu.Lock()
		if st.loaded && !st.working && now.Sub(st.used) >= quiet && st.dropped.Before(st.used) {
			if st.graph != nil {
				st.graph.DropResident()
			}
			if st.linker != nil {
				st.linker.DropResident()
			}
			st.dropped = now
		}
		st.mu.Unlock()
	}
}

// dropIdleLinkers drops the linkers of workspaces not asked about for idle (their graphs stay).
func (s *Service) dropIdleLinkers(now time.Time, idle time.Duration) {
	s.mu.Lock()
	states := make([]*wsState, 0, len(s.ws))
	for _, st := range s.ws {
		states = append(states, st)
	}
	s.mu.Unlock()
	freed := false
	for _, st := range states {
		st.mu.Lock()
		if st.linker != nil && st.graph != nil && !st.working && now.Sub(st.used) >= idle && st.onDisk() {
			st.dropLinker()
			freed = true
		}
		st.mu.Unlock()
	}
	if freed {
		s.freeMemory(true)
	}
}

// freeMemory returns freed heap to the operating system (a forced collection and scavenge, tens
// of milliseconds). force does it now; otherwise it is debounced: freeDelay after the last call,
// so the garbage of what follows a pass (the snapshot write, a background compaction of the
// linker's overlay) goes back too.
func (s *Service) freeMemory(force bool) {
	if force {
		s.collectNow()
		return
	}
	s.freeMu.Lock()
	defer s.freeMu.Unlock()
	if s.closed2 {
		return
	}
	if s.freeTimer == nil {
		s.freeTimer = time.AfterFunc(freeDelay, s.collectNow)
		return
	}
	s.freeTimer.Reset(freeDelay)
}

// collectNow collects and returns freed heap to the operating system.
func (s *Service) collectNow() {
	s.freeMu.Lock()
	f := s.collect
	s.freeMu.Unlock()
	if f == nil {
		f = debug.FreeOSMemory
	}
	f()
}

// freeDelay is how long after a big pass its memory goes back to the operating system.
const freeDelay = 2 * time.Second

// Graph refreshes the workspace holding dir (indexing it on first use) and returns its graph.
// The view is taken under the refresh's own lock: the graph OnRefresh was handed, not one a
// background snapshot write adopted in its place between the two.
func (s *Service) Graph(ctx context.Context, dir string) (View, error) {
	var v View
	_, release, err := s.refresh(ctx, dir, func(st *wsState) { v = st.view() })
	if err != nil {
		return View{}, err
	}
	release()
	return v, nil
}

// Answer is the graph a question should be answered from, without blocking on the exact tier:
// Graph, then, while an exact pass is pending, wait for it until Config.AnswerWait after the
// question was asked ([WithAsked]; the refresh counts against it), not at all when the pass is
// expected to take longer than what is left (with no earlier pass to estimate from, the bound
// alone), then return what is ready. No pass pending, or one that fails (no toolchain), answers
// at once. The view says which tier answered (View.Tier), the pending passes with their progress (View.Passes) and,
// in View.Note, that asking again returns the exact answer once the pass lands. Graph is
// immediate, so asking again is cheap: the refresh is a walk and a stat per file.
func (s *Service) Answer(ctx context.Context, dir string) (View, error) {
	asked := AskedOf(ctx)
	graph.Nudge() // a question reads the mapped graph after this returns
	st, release, err := s.refresh(ctx, dir, nil)
	if err != nil {
		return View{}, err
	}
	defer release()
	wait := s.cfg.AnswerWait
	if wait == 0 {
		wait = DefaultAnswerWait
	}
	// Right after a passing build or test the pass is reading what it compiled: wait for it.
	st.mu.Lock()
	settled := st.settled
	st.mu.Unlock()
	afterBuild := false
	if bw := s.cfg.BuildWait; bw >= 0 {
		if bw == 0 {
			bw = DefaultBuildWait
		}
		if t := s.passedUnder(st.root); !t.IsZero() && t.After(settled) && bw > wait {
			wait, afterBuild = bw, true
		}
	}
	// One deadline for the question, from when it was asked: the refresh before (a first index
	// takes seconds) counts against it, so a slow index leaves no wait beside it.
	start := time.Now()
	deadline := asked.Add(wait)
	for {
		st.mu.Lock()
		v := st.view()
		idle := st.idle
		working := st.working
		st.mu.Unlock()
		left := time.Until(deadline)
		if !working || left <= 0 || slowerThan(v.Passes, left) {
			if waited := time.Since(start); afterBuild && waited >= afterBuildSaid {
				if v.Tier == "exact" {
					v.AddNote(fmt.Sprintf("waited %s for the type-checked pass over what the last build compiled", roundDur(waited)))
				} else {
					v.AddNote(fmt.Sprintf("waited %s for the type-checked pass over what the last build compiled; it has not landed", roundDur(waited)))
				}
			}
			return v, nil
		}
		t := time.NewTimer(left)
		if h := s.answerWaits.Load(); h != nil {
			(*h)()
		}
		select {
		case <-idle:
			t.Stop()
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return v, nil
		case <-s.ctx.Done():
			t.Stop()
			return v, ErrClosed
		}
	}
}

type askedCtxKey struct{}

// WithAsked is ctx saying the question arrived at t: every [Service.Answer] made for it waits
// until one deadline counted from t, not each its own from when it was called, so the steps of
// one question (the refresh, a compile it waits for, the answer after it) share the bound.
func WithAsked(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, askedCtxKey{}, t)
}

// AskedOf is when ctx's question arrived (WithAsked), else now.
func AskedOf(ctx context.Context) time.Time {
	if t, ok := ctx.Value(askedCtxKey{}).(time.Time); ok {
		return t
	}
	return time.Now()
}

// afterBuildSaid: a wait after a build shorter than this goes unsaid (a pass that was all but
// done).
const afterBuildSaid = 100 * time.Millisecond

// slowerThan reports whether some pending pass is expected to need more than left.
func slowerThan(passes []PassProgress, left time.Duration) bool {
	for _, p := range passes {
		if p.Remaining() > left {
			return true
		}
	}
	return false
}

// Settled is Graph, then waits until no exact pass of the workspace is pending; the view is
// the graph after the last one. ctx ending returns the latest view with ctx's error.
func (s *Service) Settled(ctx context.Context, dir string) (View, error) {
	st, release, err := s.refresh(ctx, dir, nil)
	if err != nil {
		return View{}, err
	}
	defer release()
	for {
		st.mu.Lock()
		if !st.working {
			v := st.view()
			st.mu.Unlock()
			return v, nil
		}
		idle := st.idle
		v := st.view()
		st.mu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return v, ctx.Err()
		case <-s.ctx.Done():
			return v, ErrClosed
		}
	}
}

// refresh brings the workspace holding dir up to date and starts its pending exact passes;
// then, still under the lock, it calls then (when not nil). The workspace is in use (by this
// request) until release is called. A question is a use: the graph's TTL starts again.
func (s *Service) refresh(ctx context.Context, dir string, then func(*wsState)) (*wsState, func(), error) {
	w, st, release, err := s.hold(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	s.makeRoom(st)
	st.mu.Lock()
	st.used = time.Now()
	st.touch()
	if err := st.activate(); err != nil { // a question makes the workspace graph-active
		s.log.Warn("graph: marking the workspace active", "root", st.root, "err", err)
	}
	st.asked = true
	err = st.refresh(ctx, w)
	st.asked = false
	if err != nil {
		st.mu.Unlock()
		release()
		return nil, nil, err
	}
	st.bg, st.loopBg = false, false // a question's pass does not yield to jobs
	builds := s.buildsUnder(st.root)
	for _, m := range st.members {
		if m.Deferred {
			// What the background pass left (memberRec.Deferred): a question reads it.
			m.Deferred, m.Pending = false, true
		}
		if m.Err != "" {
			if a, _ := st.failedAgain(m.Dir, m, builds, s.cfg.Now()); a == againNext {
				// What could change a failed pass's outcome has (failed.go): a question runs it again.
				m.Pending = true
			}
		}
	}
	st.kick()
	st.measure()
	if then != nil {
		then(st)
	}
	st.mu.Unlock()
	s.makeRoom(st) // the refresh may have grown it past the budget beside the others
	return st, release, nil
}

// Background is a refresh for a caller that is not asking a question (the stale-anchor record
// after a passing build): it brings the graph of a graph-active workspace (active.go) up to date
// and returns it, ran true, and does nothing (ran false, no error) for any other workspace: a
// build never indexes a workspace nobody asked about. It does not count as a question (the linker
// keeps its clock, the mark its time), though a refresh that changed the graph is a use that
// starts its TTL (Config.IdleUnload) again, and starts the pending exact passes of a
// workspace whose linker is in memory or that is small (backgroundPassFiles). Without a linker in memory it thaws the linker frozen with
// the snapshot (else rebuilds it from the fragment cache over the snapshot: no parsing, no base
// build) and drops it again once the result is on disk and no pass runs, unless a question came
// meanwhile.
func (s *Service) Background(ctx context.Context, dir string) (v View, ran bool, err error) {
	w, st, release, err := s.hold(ctx, dir)
	if err != nil {
		return View{}, false, err
	}
	defer release()
	if !s.Active(st.root) {
		return View{}, false, nil
	}
	s.makeRoom(st)
	defer s.makeRoom(st) // after the lock below is let go: it may have grown
	st.mu.Lock()
	defer st.mu.Unlock()
	warm := st.loaded && st.linker != nil
	gen := st.gen
	// A refresh after a build runs beside the next one, off any answer's path: a lower heap goal
	// keeps the relink's garbage from doubling jkd's heap for a few percent of CPU.
	restore := lowGC(exactGOGC)
	err = st.refresh(ctx, w)
	restore()
	if err != nil {
		return View{}, false, err
	}
	if !warm && st.linker != nil {
		st.coldLinker = true
	}
	if st.gen != gen {
		st.touch() // it updated the graph: a use, though no question
	}
	if warm || st.size() <= s.passFiles {
		if !st.working {
			st.bg = true // a pass no question asked for: it yields to jobs (yield.go)
		}
		st.kick()
	}
	st.dropColdLinker() // not while a pass runs: its write calls again
	return st.view(), true, nil
}

// Status describes the workspace holding dir: from memory, else from its table and snapshot on
// disk; Indexed false when there is neither. It never walks or extracts.
func (s *Service) Status(ctx context.Context, dir string) (Status, error) {
	w, st, release, err := s.hold(ctx, dir)
	if err != nil {
		return Status{}, err
	}
	defer release()
	s.makeRoom(st)
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded {
		st.load()
	}
	return st.status(w), nil
}

// hold is resolve with the workspace in use by the caller until release is called (use): it is
// neither unloaded nor deleted (expel) meanwhile. A state deleted between the two is resolved
// again.
func (s *Service) hold(ctx context.Context, dir string) (w Workspace, st *wsState, release func(), err error) {
	for {
		if w, st, err = s.resolve(ctx, dir); err != nil {
			return Workspace{}, nil, nil, err
		}
		if release, ok := s.use(st); ok {
			return w, st, release, nil
		}
	}
}

func (s *Service) resolve(ctx context.Context, dir string) (Workspace, *wsState, error) {
	if err := s.ctx.Err(); err != nil {
		return Workspace{}, nil, ErrClosed
	}
	w, err := s.src.Workspace(ctx, dir)
	if err != nil {
		return Workspace{}, nil, err
	}
	if w.Root == "" {
		return Workspace{}, nil, fmt.Errorf("graph: workspace of %s has no root", dir)
	}
	root, err := filepath.Abs(w.Root)
	if err != nil {
		return Workspace{}, nil, err
	}
	w.Root, w.index = filepath.Clean(root), indexMembers(w.Members)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Workspace{}, nil, ErrClosed
	}
	st := s.ws[w.Root]
	if st == nil {
		st = newState(s, w.Root)
		s.ws[w.Root] = st
	}
	return w, st, nil
}

// Indexed reports whether the workspace at root (absolute) has a graph: in memory, or a table
// on disk from an earlier process. It does not call the Source or read the table.
func (s *Service) Indexed(root string) bool {
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	// The pipeline's Source names a workspace by its real path (pipeline.workspace), so a root an
	// asker spells through a link is that state too.
	for _, r := range []string{filepath.Clean(root), osfile.RealPath(root)} {
		if s.indexed(r) {
			return true
		}
	}
	return false
}

func (s *Service) indexed(root string) bool {
	s.mu.Lock()
	st := s.ws[root]
	s.mu.Unlock()
	if st != nil {
		st.mu.Lock()
		in := st.graph != nil || len(st.files) > 0
		st.mu.Unlock()
		if in {
			return true
		}
	}
	_, err := os.Stat(filepath.Join(s.stateDirOf(root), "table.json"))
	return err == nil
}

// Close stops exact passes, waits for snapshot writes in flight and drops the graphs.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.freeMu.Lock()
	s.closed2 = true
	if s.freeTimer != nil {
		s.freeTimer.Stop()
	}
	s.freeMu.Unlock()
	s.cancel()
	s.wg.Wait()
	s.mu.Lock()
	s.ws = map[string]*wsState{}
	s.mu.Unlock()
	return nil
}

// stateDirOf is the directory under Config.StateDir holding the graph state of the workspace at
// root (Config.StateKey kept apart).
func (s *Service) stateDirOf(root string) string {
	if key := s.cfg.StateKey; key != "" {
		root = key + "\x00" + root
	}
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(s.cfg.StateDir, "graph", hex.EncodeToString(sum[:8]))
}

// ElevatedKey is the Config.StateKey of an elevated daemon (Windows), whose graph state is its
// own beside the unelevated daemon's of the same home. (A container's is the container's id.)
const ElevatedKey = "elevated"

func cleanDir(d string) string {
	d = strings.Trim(filepath.ToSlash(d), "/")
	if d == "" {
		return "."
	}
	return strings.TrimPrefix(d, "./")
}

// exactPacksOf are m's packs that offer the exact tier, sorted.
func exactPacksOf(w Workspace, m Member) []string {
	if w.Extract == nil {
		return nil
	}
	var out []string
	for _, p := range m.Packs {
		if slices.Contains(w.ExactPacks, p) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// walkOpts are the walk's rules for workspace w: the state directory, and the directory names
// the packs of the member holding a directory say to skip.
func (s *Service) walkOpts(w Workspace) walkOpts {
	o := walkOpts{state: s.skipDir()}
	named := func(dirs map[string][]string) func(rel, name string) bool {
		if len(dirs) == 0 {
			return nil
		}
		return func(rel, name string) bool {
			m, ok := w.memberAt(rel)
			return ok && slices.ContainsFunc(m.Packs, func(p string) bool { return slices.Contains(dirs[p], name) })
		}
	}
	o.packSkip, o.aside = named(w.SkipDirs), named(w.AsideDirs)
	return o
}

// skipDir is the state directory, never walked when it lies inside a workspace.
func (s *Service) skipDir() string {
	if s.cfg.StateDir == "" {
		return ""
	}
	d, err := filepath.Abs(s.cfg.StateDir)
	if err != nil {
		return ""
	}
	return filepath.Clean(d)
}

// goBackground runs f on a goroutine Close waits for; false (f not run) once closed.
func (s *Service) goBackground(f func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		f()
	}()
	return true
}

// Files is the workspace holding dir as a walk finds it now: its root, its members and every
// file the walk keeps (the ignore rules, size bound and skipped directories of an index). It
// neither loads nor indexes the graph: stats only.
func (s *Service) Files(ctx context.Context, dir string) (root string, members []Member, paths []string, err error) {
	w, _, err := s.resolve(ctx, dir)
	if err != nil {
		return "", nil, nil, err
	}
	all, _, _, err := walk(w.Root, s.walkOpts(w))
	if err != nil {
		return "", nil, nil, err
	}
	paths = make([]string, 0, len(all))
	for p := range all {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	return w.Root, w.Members, paths, nil
}

// InMemory is how many workspaces' graphs are in memory or being worked on now: what the janitor
// has not unloaded yet ([Config.IdleUnload]). It waits for none: a workspace whose lock is held is
// being worked on.
func (s *Service) InMemory() int {
	n := 0
	for _, st := range s.states() {
		if !st.mu.TryLock() {
			n++
			continue
		}
		if st.working || st.loaded && (st.graph != nil || st.linker != nil) {
			n++
		}
		st.mu.Unlock()
	}
	return n
}
