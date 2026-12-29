// Package graphsvc is the daemon's code-graph service: one graph per workspace, indexed on
// first use, kept warm in memory while it is asked about, refreshed incrementally before every
// query and persisted so a restart serves the last graph in milliseconds.
//
// # API
//
//	New(cfg Config, src Source) *Service
//	(*Service).Answer(ctx, dir) (View, error)   refresh, wait briefly for the exact tier, answer
//	(*Service).Graph(ctx, dir) (View, error)    refresh, then the current graph (never waits)
//	(*Service).Settled(ctx, dir) (View, error)  Graph, then wait for pending exact passes
//	(*Service).Background(ctx, dir) (View, bool, error)  a refresh nobody asked for, only when cheap
//	(*Service).Status(ctx, dir) (Status, error) figures and pass progress; never indexes
//	(*Service).Indexed(root) bool               a graph in memory or on disk
//	(*Service).Sweep(ctx) (SweepReport, error)  delete fragments no workspace uses
//	(*Service).Close() error
//
// A [Source] turns a directory into a [Workspace]: its absolute root, its members (directory
// and packs) and the exact tier, a function that asks a pack for exact fragments (the pack
// contract's graph/extract) plus the packs that offer it. The service knows no language: the
// syntactic extractors (internal/graph/extract/syntactic, extract/envconfig) read every file
// whose name they claim, and the exact tier is whatever the packs return. Config.OnRefresh
// hears every refresh that changed files: the graph before, the graph after, the changed paths.
//
// # Answering: which tier, and how long a question waits
//
// A question goes through [Service.Answer]. It refreshes (a walk and a stat per file, then the
// changed files' syntactic facts: milliseconds; a first index, seconds), and if an exact pass is
// pending it waits for the pass until Config.AnswerWait (default 3 s) after the question was asked
// (WithAsked: the refresh counts against it, and so do the other waits of the same question),
// and not at all when the pass is expected to take longer than what is left: the expectation is the member's last pass of the same kind (the first
// pass of a daemon reads every package, later ones only what changed) and is persisted, so a
// cold first index after a restart is known to be slow and is not waited for. With no earlier
// pass to estimate from (the workspace's first index) the bound alone holds: a small package's
// first pass lands within it, so an agent's first question is answered exact rather than told to
// ask again (another request costs it seconds and its context again; JK-7Y9NK). No pass pending
// costs nothing, and a pass that fails (no toolchain) answers at once with the reason. When a
// build-shaped job of the workspace passed since its passes last all landed (JobFinished), it waits
// Config.BuildWait instead (default 20 s, estimate or not, unless the pass is expected to take
// longer): the pass reads what that build compiled, so a question asked as the build or test ends
// gets the type-checked answer, and the note says how long it waited. Then it
// answers from what is ready, and says so: [View.Tier] is "exact", "mixed" (files changed since
// the last pass answer from syntactic facts) or "syntactic" (no exact pass landed yet);
// [View.Passes] carries each pending pass's state, elapsed time and expected duration;
// [View.AskAgain] when every pending pass should have landed; and View.Note leads with one line
// saying which tier answered, how far the pass is and when to ask again ("tier syntactic: …;
// exact pass running 1.2s of about 4.1s: ask again in ~3 s for the type-checked answer"). jkd's
// graph questions (graph/*, jk code, the MCP tools) all go through Answer and pass that line and
// the tier on (internal/front). Asking again is cheap, so
// an agent can follow up at once or keep working with the graded answer: syntactic facts are
// declared, inferred or ambiguous, never bound, and an answer that contains them is never
// called complete. [Service.Status] reports the same progress per member (MemberStatus.Pass,
// .Progress) without refreshing. Settled (wait for every pass) remains for callers that want
// only exact facts, such as a status refresh.
//
// # Indexing and refresh
//
// Every Graph call refreshes first, one refresh at a time per workspace: walk the root
// (skipping hidden directories, the root's [srctree.OutputDir], the directory names a member's packs
// list as holding none of its sources (Workspace.SkipDirs, from the descriptor's graph.skipDirs)
// or as passed over but for what their code imports (Workspace.AsideDirs, graph.asideDirs),
// files over [MaxFileBytes], symbolic links, and what the project's ignore files name: every
// .gitignore, each relative to its own directory, those above the root in its git checkout too, and
// .git/info/exclude, read as git reads them,
// repository or not). What the ignore files name is not a source: no answer counts it, as no
// search that honours them looks in it. What the walk left out for the size bound that an
// extractor would read is the graph's unread list ([graph.Graph.Unread]), and so is a file
// outside the walk that a pack's word (an exact answer's or a fact report's fragment) says a build
// compiles, without facts the graph could hold: answers count those against completeness. One an
// exact answer gives facts of is a file of the graph from then on (outside.go).
// Then stat every file the extractors claim, read and hash
// only those whose size or modification time moved (or whose time is within two seconds of
// when it was recorded, where a same-tick edit would hide), and extract only files whose content
// digest or extractor versions changed. The first Graph of a workspace is the same refresh from
// an empty table.
//
// Syntactic fragments are cached by [graph.CacheKey] (extractor name, version and tier, path,
// content digest) in a key index under StateDir pointing at the fragment's binary form in the
// blob store (Config.Store when set, else a directory under StateDir), so an unchanged file is
// never parsed again, across restarts and across workspaces holding the same file.
//
// # Exact tier
//
// After a refresh changes files of a member whose packs include an exact one, that member is
// marked pending and a background pass asks each of its exact packs for the facts of all the
// member's files (typed through Workspace.ExtractFragments for a pack in this process, the Go
// pack: no JSON; through Workspace.Extract, graph/extract on the wire, for the others) (one pass at a time per workspace; edits during a pass queue another). The
// pack is expected to answer incrementally (the Go pack's extractor, gograph.Member, re-checks
// only packages whose inputs changed). A fragment byte-identical to one of the member's last
// answer is not decoded or relinked again when every file of the member it covers still holds its
// facts from it; one laid in for only some of them (the others were written after the refresh the
// pass was for) is read again. The other fragments are split per file
// ([graph.Fragment.SplitByFile]) and each file's part replaces that file's previous exact facts,
// if the part was read from the file's current content.
//
// Until the pass lands, a changed file's old exact facts no longer match its digest, so the
// linker drops them and the file's syntactic facts answer ([graph.Graph.Stale] lists them);
// other files of the member keep their exact facts, which may be stale where they refer to
// something the edit changed. Re-asking the pack for the whole member rather than only the
// changed files is the honest rule: a type checker's facts in one file depend on others (a
// rename changes the bindings of every caller); the pack decides what it must re-check.
//
// A pass no question asked for (the refresh after a build, yield.go) runs with
// protocol.ExtractParams.Background: the pack answers from what the builds compiled and may leave
// the rest (the Go pack: modules nested in a member's tree that are not members, which no build
// compiles and whose dependency trees a cold pass would compile after the build returned), saying
// partial; the member is then Deferred (its tier mixed, its pass "waits for a question") until the
// next question, whose refresh makes it pending. Service.Work lists the passes running or queued
// for daemon/status (jk status: "Background").
//
// An exact fragment with no facts for a file (the Go pack's statement that the go command never
// builds it: a fixture under testdata) supersedes nothing: the file keeps its syntactic facts,
// declarations included, and counts as read by the exact tier.
//
// # The asker's environment
//
// An exact pass runs in its asker's environment ([WithEnv] on the question's context: jk code
// sends the client's, the refresh after a build carries the build's), as far as the pack's
// descriptor asks for it (Workspace.PackEnv). The workspace keeps the last environment it was
// given, in memory only, and runs every pass in it; a question without one (MCP, HTTP) takes
// those facts, and before any asker gave one, jkd's minimal environment. The digest of what a
// pack was handed is the identity of its exact facts of a member, persisted beside them: an
// asker whose part differs drops them at once (its answer is syntactic until the pass in its
// environment lands, never another asker's facts), and a pass that lands after the environment
// changed is discarded. One set of facts per workspace: two askers with different settings
// alternating re-check the member each time (env.go).
//
// An exact pass that fails (the pack errs, the code does not compile far enough) keeps the
// syntactic facts, which are separate units, and the previous exact facts of unchanged files;
// the failure is in View.Note and Status until a later pass succeeds. Problems a pack reports
// as diagnostics (type errors) are counted and the first one quoted.
//
// # Memory
//
// A refresh hands each file's facts to the linker as soon as that file and every earlier one
// (in path order) are read, through a window of 4×GOMAXPROCS results: parsing and linking
// overlap and a first index never holds every file's fragments. A refresh cancelled part way
// keeps what it applied; the next one publishes it and tells Config.OnRefresh about those files
// too.
//
// A refresh that reads at least 256 files (a first index, a branch switch) has them parsed by a
// helper process when Config.ParseCommand names one (jkd runs itself: jk daemon graph-parse,
// [ServeParse]): the helper parses them on every core, in the refresh's order, appends each
// fragment to a spool file and reports the file with where its fragments are; the refresh reads
// and links them as soon as they are reported. The helper stores them in the fragment cache
// behind its reports and exits once all are; until then a fragment the linker reads back comes
// from the spool, and no table naming one is written (spool.go). A store is a few file creates,
// renames and a directory per fragment, which beside a machine's worth of busy threads took
// three times what the parses did: the answer no longer waits for them. Every process writes
// fragments (blob and key) two at a time (writeSlots): the file system serializes those creates
// and renames, and on a busy machine more writers only queued behind a preempted lock holder. The
// parser's memory (tree-sitter's node arenas and GLR scratch, most of a first index's) is the
// helper's and goes back when it exits. A helper that fails leaves the rest to this process.
// Such a refresh runs the collector at GOGC 50 meanwhile and drains the tree-sitter runtime's
// arena pools after it ([syntactic.ReleaseMemory]). After such a refresh, after every exact pass
// and after every persist, freed memory goes back to the operating system (debug.FreeOSMemory,
// two seconds after the last such event). A freeze of the linker (its tables written to the state
// directory and mapped) gives back the heap tables it lets go at once: the heap goal the last
// collection set from them would otherwise let what runs next grow the heap to twice them. An
// exact pass runs at GOGC 25.
//
// No whole graph is built in the heap. The linker builds a base from nothing (a first index) on
// disk ([graph.Linker.BuildOnDisk]): the files in path order cut into batches, each batch's
// segment built (up to four at once, each with a fact reader of its own), written and mapped
// (one at a time: loading reads every page), the segments merged section by section into one snapshot
// file in the state directory, which becomes the snapshot by a rename. A change lays an overlay
// over the base: its segment, a graph in the snapshot's layout of only the changed files' edges
// and the nodes they name, a few words per edge. An overlay past an eighth of its base is built
// as a new base on disk the same way instead.
//
// Memory is a cache of the disk, bounded across workspaces by bytes, not by a count
// (memory.go). Each loaded workspace keeps a tally of what it holds ([Tally], [Service.Memory]):
// the resident pages of its mapped snapshot, delta and frozen linker (read from the page table,
// Linux; 0 elsewhere) and the heap it owns (file table, linker, overlay, the answers' memos),
// estimated from lengths and capacities by [graph.Footprint]. Against the process, loading and
// unloading jk's own tree moved RSS and live heap by what the tally said, within 5% with a
// linker (17 MiB) and a few MiB without one (e2e/BENCH.md). Graphs stay loaded while the tallies
// fit Config.MemoryBudget; before a graph is loaded or refreshed, and after it grew, the least
// recently used others are unloaded until it fits. The one asked about or refreshed is never
// unloaded for room, nor one that is locked, runs an exact pass, is in use by a request, or is
// not on disk yet; one that alone passes the budget still loads, and the log says so once.
// The budget defaults to half the daemon's memory limit (internal/front, the [daemon] settings).
// Config.MaxLoaded optionally caps the count as well: 0 (unset) no cap, N at most N, PerRequest
// none between requests: a graph is unloaded when its last request returns and no pass runs,
// written first. A graph not used for Config.IdleUnload (the TTL, default 2 minutes) is unloaded;
// a use is a question (Answer, Graph, Settled), a refresh after a build that changed the graph
// ([Service.Background]) and an exact pass that landed; a status is not. A workspace not asked
// about for Config.LinkerIdle (default 2 minutes) drops its linker; with its state on disk and no
// exact pass running, an unload drops graph, linker and file table, and the next question maps
// the snapshot and delta again
// (milliseconds). A loaded graph not asked about for Config.QuietDrop (default 15 s) lets the
// pages of its mapped snapshot, delta and frozen linker leave the resident set (madvise: they
// stay in the page cache; a question faults back in what it reads), so the resident set is what
// jkd holds. While the graph is worked on, mapped pages are held to a budget as well
// ([graph.MappedBudget], 24 MiB over the process's other file pages, Linux): a refresh, a write, a
// warm-up and a question nudge a trimmer ([graph.Nudge]) that lets every mapping's pages go once
// they pass it, so the scattered reads no pass of its own paces (an overlay's look at the base's
// edges of thousands of changed files, a frozen linker's lookups while facts are put) do not
// hold most of a snapshot resident through a refresh.
// Every new graph is warmed ([query.Warm]: every code file's schemes and packages, which an
// answer's coverage reads) from the file summaries the graph was built and written with
// ([graph.Graph.FileSummaries]): some words a file, not every file's edges and the ids they name
// scattered over the mapped base (75-140 MiB of its pages for 0.2 s on jk's Java tree, after
// every base and every edit, until the summaries were written with it).
//
// [Service.Background] is for work nobody asked for (the stale-anchor record after a passing
// build): it refreshes only a graph-active workspace (active.go: a question, a refactoring or an
// MCP session used it within 14 days), does not count as a question (though one that changed the
// graph starts its TTL again), and starts no exact pass on
// a large workspace whose linker is not in memory. There it rebuilds the linker from the fragment
// cache with the snapshot as its base (graph.Linker.AssumeBase: no parsing, no base build) and
// drops it again once the result is on disk. A workspace no client asks about is never indexed
// or kept in memory by builds, and its graph is deleted 14 days after its last use (Expire).
//
// Refreshes and exact passes of many files are bursts: 300-400 MiB for a moment on a large tree,
// which several workspaces refreshing at once (a build across worktrees) stack past the
// machine. Under a budget they take turns (heavy.go): one starts at once when nothing else runs,
// or when the tallies, the bursts running and its own expected burst fit the budget; else it
// waits in a queue, a question's work first, then in order of arrival, only the head starting.
// A burst is learned per workspace and kind from the process's peak over its base (sampled at 50
// ms), first guessed from the file count. A waiting refresh is "waiting" in the status's
// background work and graphs, an answer that waited says how long (memoryWaitMs; an MCP note
// line; an info line in jk code under -v), and the log has it. Alone, nothing waits.
//
// jkd runs with a soft memory limit (internal/daemoncmd: GOMEMLIMIT, --memory-limit, else
// a sixteenth of the host's memory within 768 MiB..2 GiB) so the collector works harder before
// the heap grows during a large pass.
//
// # Persistence
//
// Under StateDir/graph/<first 16 hex digits of sha256(root)>/: table.json (the root, the
// per-file stat, digest and fragment blobs, the members' exact state and pass walls, timings),
// snapshot-<generation>.bin (a base, [graph.WriteSnapshotFile]) and, when files changed since
// it, delta-<generation>.bin (the overlay of those files, [graph.WriteDeltaFile], naming its base
// by checksum: kilobytes for an edit). A refresh or exact pass that changed something writes in
// the background: the delta when the graph's base is the snapshot on disk, else a new snapshot;
// then the table, the commit point, naming both; files no table names are removed after it. Every
// file is written to a temporary name, synced and renamed, and checksummed: a torn write is never
// read, and a delta or snapshot that fails its checksum is not trusted (the graph is linked again
// from the cached fragments). The written files are mapped read-only (Unix; read into memory on
// Windows) and become the graph and the linker's base and overlay ([graph.Linker.AdoptDelta],
// [graph.Linker.AdoptBase]). A delta that grows past an eighth of its base's edges is merged
// into a new snapshot from the mapped files on a thread at the lowest CPU priority (nice 19,
// Linux), holding no lock, committed and adopted; one merge runs at a time, and once one was
// overtaken by a newer delta the next write is a whole snapshot, so a stream of edits still
// lands one. On the first use after a restart the table, snapshot and delta
// load; if no file changed they are the graph and no linker is built. The first change thaws
// the linker frozen beside them ([graph.ThawLinker], the units changed since put again) and
// gives it the snapshot with its delta ([graph.Linker.AssumeBase]), then applies the change.
//
// # Sweeping
//
// Fragment blobs and key-index entries outlive the files they were read from. [Service.Sweep]
// (run a minute after New, then every Config.SweepEvery, default 6 hours) deletes key-index
// entries no workspace table names (a key is live while some tracked file has the content and
// extractor versions that make it) and blobs no table or loaded workspace refers to, sparing
// anything younger than Config.SweepGrace. In the daemon's CAS it deletes only blobs it stored
// (each is marked under StateDir/graph/owned). No question waits for it: it lists what the
// workspaces use, walks the entries with no lock held, and looks at each dead one's age again as it
// deletes it, since a workspace that takes one up makes it young.
//
// # Units
//
// The linker's units are per file and per extractor: "syn:<extractor>:<path>",
// "outline:<extractor>:<path>" and "exact:<pack>:<path>"; the prefix names the unit's tier
// (unitTier). Syntactic and outline extractors name fragments by path, so two extractors
// claiming one file would otherwise replace each other; exact fragments come per compilation
// unit and are split so that one file's refresh replaces only its facts.
package graphsvc
