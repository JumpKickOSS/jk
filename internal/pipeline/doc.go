// Package pipeline is jkd's build pipeline: the daemon's JobRunner for the build-shaped verbs
// (build, test, compile, check/vet/lint, package/dist), its ProjectReader (project/info), its
// JobJournal, and the figures daemon/status reports about leases, pack hosts and workers.
//
// # A job
//
//  1. Locate and load the workspace holding the job's directory (internal/workspace), with claims
//     built from the packs' descriptors: the packs hosted in process (Config.InProcess, which
//     internal/daemoncmd fills), and every out-of-process pack found as <dir>/<pack>/pack.json under
//     Config.Packs (jk daemon run --packs, $JK_PACKS, <home>/packs), whose describe file gives its claims and
//     toolchain kinds before its host ever runs; an on-disk pack with an in-process pack's id is
//     refused. A host starts on a member's first use, so a workspace starts only the hosts of the
//     packs its members belong to. A loaded workspace is cached by root and
//     reused while its fingerprint holds; a directory seen before is answered without climbing.
//     Jobs on one workspace run one at a time (they share its output tree, <root>/target).
//  2. Select members: -m selectors (workspace.SelectFrom); none means the member holding the
//     directory, or every member at the root. A selector that names a directory inside a member
//     selects that member and restricts its tests to the directory ("./dir/..." container
//     selectors), so `jk test -m internal/cas` in a one-module repository tests one package.
//     Dependencies are added, prerequisites first.
//  3. Plan through internal/pack: member/read (core fields, the root's tables for inheritance, the
//     workspace's members), deps/resolve with each pack's section of <root>/jk-lock.toml (frozen
//     while the lock's recorded inputs match the manifests, lock mode otherwise and always for jk
//     lock, update when the request freshens the lock; a changed section is written back; jk lock
//     -F answers nothing from the plan cache), toolchain binding (below),
//     plan/actions. A resolution error exits 6. Pack diagnostics are emitted with
//     workspace-relative locations, and a diagnostic that names a manifest key is given that
//     key's file:line:col. A refused plan fails the job with its diagnostics.
//  4. Run the plan's graph on the daemon's one shared sched.Scheduler (one budget of slots for
//     every job) with the pack Executor as runner and cache; processes and workers take memory
//     leases from one proc.Leases. Keep going past a failure (what needs it is skipped), or fail
//     fast when asked; cancel through the job's context. A suspended job starts nothing new and
//     its exec actions' processes are stopped (SIGSTOP/SIGCONT to their process groups; threads
//     suspended on Windows, vetted only); actions on shared workers finish (procGroup).
//  5. Translate events into the client contract: plan, member-started/-finished, step-started,
//     -progress, -waiting, -finished (with the action key, and restored for a cache hit), output,
//     diagnostics, test cases and containers, progress with weights, and eta. The estimate prices
//     each step at the median of its recent walls in the journal's step history.
//  6. Settle the outcome: succeeded (noop "up to date" when every action was a cache hit),
//     cancelled, or failed with exit code 4 when only test steps failed for failing tests, 2 for a
//     project the workspace could not read, 1 otherwise.
//
// Every event is teed by the daemon into the journal (Begin), which writes the run's record,
// details transcript and results file (<root>/target/jk-results.md).
//
// # Toolchains
//
// A member's toolchain requests (from member/read; a toolchain key in its jk.toml wins) are bound
// by asking the pack's toolchain/select to choose among the installs jkd knows: the toolchain
// service's discovery under the pack's descriptor and jk's store. A pack that describes the kind
// as data and serves no toolchain/select is bound by the toolchain service itself, from the
// kind's catalog (the pack's toolchain/catalog when it says fromPack). A download is fetched,
// verified and installed into the store unless the job is offline. Discovery reads the kind's
// home variables (its descriptor's discover.env) from the job's environment as well as jkd's, so
// a home the client names is found though jkd runs in its minimal environment (toolchain.Hints);
// nothing else of the job's environment steers discovery. Bindings are remembered for the
// daemon's life while their home exists, per the values of those variables. A pack host's or a
// shared worker pool's runtime is the best installed match of its request, never downloaded,
// chosen with the asking job's hints; a job without them (MCP, HTTP) that finds none takes one an
// earlier job's hints found. A toolchain enters action keys by the identity its install was
// inspected as, wherever its home was found.
//
// # Packages
//
// Resolved package files are laid down by the pipeline's fetcher: from the CAS by digest, else
// read from a file: URL or downloaded (the toolchain service's retries) into the CAS, then
// materialised as <home>/cache/packages/<digest>/<name>. A realm is logged, not yet served (jkd
// keeps no credentials).
//
// # Environments
//
// A job's processes run in the environment its client sent with job/submit (jk sends its own; an
// MCP call, the one in its Jk-Env, which jk mcp fills with the agent's), and its env inputs are
// keyed on that same environment; a submit without one (HTTP, an MCP call without Jk-Env) gets
// Config.Env, jkd's minimal environment (internal/minenv), as do pack hosts and shared workers,
// which serve every job. A pack's plan/actions receives as much of the job's environment as its
// descriptor's planEnv names. An exact graph pass gets the asker's environment (the graph
// question's, or the build's after which the graph refreshes) as far as the descriptor's
// graph.env names, and none when it names none (GraphSource; internal/graphsvc keys the facts on
// it).
//
// # Caches offered to packs
//
// Every pack, hosted in process or not, is offered in pack/describe a directory of its own,
// <home>/cache/packs/<pack>, and the CAS root, for a helper that stores a build tool's blobs in
// jkd's CAS (the Go pack's GOCACHEPROG helper does, so the go command's cache and jk's action
// cache hold each blob once).
//
// # The code graph
//
// GraphSource is the graph service's view of a workspace (internal/graphsvc): its root, members and
// their packs, and graph/extract on the packs whose descriptor offers the exact tier, the
// fragments handed over typed by an in-process host that implements FragmentExtractor. Store is
// the CAS the service keeps fragments in.
//
// # State under the jk home
//
//	cache/cas        the CAS (blobs of the action cache and of the packs' cache helpers)
//	cache/actions    action records and task pointers
//	cache/packs      each pack's own cache directory (cache/packs/<pack>)
//	cache/packages   resolved package files laid down from the CAS, by digest
//	cache/images     which base image each name was last (its layers are in the CAS)
//	packs            installed out-of-process packs (<pack>/pack.json)
//	toolchains       the toolchain store
//	journal          build records, results, histories
//	graph            the graph service's tables, snapshots and fragment key index (internal/front)
//	anchors          the stale-name record of each workspace (internal/anchors)
package pipeline
