// Package pack is the daemon's side of the pack and worker contracts (protocol/README.md): it
// turns "member X belongs to pack P" into executed, cached actions. Nothing here knows a
// language; a pack is a descriptor, a host and workers.
//
// # Use
//
//	m := pack.New(pack.Config{WorkspaceRoot: root, Cache: cache, Leases: leases, Toolchains: store})
//	found, _ := pack.Find(dirs, "")             // <dir>/<pack>/pack.json
//	for _, d := range descs { m.Register(d) }
//	m.RegisterInProcess(pack.InProcess{Pack: "go", Host: gopack.Serve})
//
//	plan, err := m.Plan(ctx, pack.PlanRequest{Verb: "build", Members: members, Request: req})
//	x := m.Executor(plan, pack.RunOptions{Sink: events})
//	res, err := scheduler.Run(ctx, sched.Job{ID: id, Graph: plan.Graph, Runner: x, Cache: x, Sink: s})
//	...
//	m.Shutdown(ctx)                            // the drain
//
// Manager.Run is the same last two steps in one call.
//
// # Hosts
//
// A pack is registered from its on-disk descriptor (Descriptor, pack.json: how to start the host
// process, and optionally a describe file holding the host's pack/describe answer, which jkd reads
// for claims and toolchain kinds before any host runs) or in process (InProcess: a Serve function that speaks the contract over a pipe;
// the Go pack is one). Both go through the same JSON-RPC framing and code, so in-process and
// process hosts are indistinguishable to the rest of the package and to the conformance tests.
//
// A host is started on first use: a memory lease from the daemon's proc.Leases (the host is a
// resident helper, so the ledger may ask an idle one to exit), its own runtime found through the
// resolver's HostToolchainResolver (pack.json host.toolchain and host.toolchainRequest; the
// bootstrap of a pack whose host needs a toolchain, downloaded from host.toolchainDownloads when
// nothing installed satisfies it), argv with ${pack}, ${toolchain},
// ${memoryBytes} and ${memoryMiB} substituted, JK_MEMORY_BUDGET_BYTES set, containment applied,
// then pack/describe, whose answer is checked (contract version: the same major as
// protocol.ContractVersion, or none; name, depth, resolution, step kinds, worker launches). It is kept warm, shut down (pack/shutdown, end of input, then a stop) once idle past
// its descriptor's idleMs (Config.HostIdle by default), and started again on the next use. A
// host that dies fails the calls in flight with a *HostError naming how it ended and the last
// lines of its stderr; the next call starts a fresh one. Shutdown stops every host and worker.
//
// # Planning
//
// Plan reads each member through its pack (member/read: core fields, tables, root tables, native
// files, the workspace's members), resolves where the pack owns resolution or adapts a lock
// (deps/resolve, mode frozen unless asked, per pack through ResolveModes, with each pack's stored
// lock section), binds toolchains through
// an optional ToolchainBinder, and asks each pack to plan (plan/actions). A pack plans the
// members whose dependencies in other packs are already planned, and is told those members'
// outputs (PlanParams.upstream); a cycle across packs is refused. Actions are validated (see
// ValidateActions: ids unique across the plan, kinds declared, exactly one input source, known
// actions, outputs and packages, safe relative paths, one run, known pools, exec substitutions,
// key material, bases and stores against the pack's depth, tools) and no two outputs of a member,
// nor two in-tree outputs of the plan, may overlap. The result is one sched.Graph whose
// nodes carry *PlannedAction; dependencies are an action's deps plus the actions its inputs
// name, across members and packs alike.
//
// # Keys
//
// An action's key is computed when it is ready (its inputs include upstream outputs) with
// action.KeyBuilder: kind; the pack's key version as producer; the action id as task; the
// toolchain, by exact identity unless the action says toolchainSoft (then only by kind, the token
// "soft": any install the pack's key material admits may build and take hits, and the record
// names the toolchain so a reader prefers its own); for an action on a worker whose pool runs on
// a toolchain of its own, that install's exact identity too unless soft (the JDK a test really
// ran on, not the member's); each of its tools by exact identity; the target platform when
// declared; every input under its role and a checkout-stable name (member-relative path, "//" and
// a workspace-relative path, glob match, "<action>/<output>", "<package>@<version>/<file>")
// valued by its digest (a glob match that is a link by "link:<target>", plus the file's digest
// when it names a file); an action-output input marked interface is
// valued by the upstream output's interface digest instead of its content; environment inputs by
// value digest (or unset); key material values and digests. Digests are SHA-256: a file's bytes,
// a directory's sorted "<path>\x00<digest>" lines (a link's "<path>\x00link:<target>").
//
// # Execution
//
// Executor is the job's sched.Cache and sched.Runner. Check computes the key, asks the action
// cache whether a restore would succeed, and restores the outputs that are not already current
// (outputs.go: under the member's output directory, or in the tree for base member or
// workspace; a stale store-digest output is a miss); the record's DERIVED lines carry each
// output's content and interface digests, so dependents are keyed without re-hashing. Run checks
// each output resolves inside its base, clears it (not a store-digest one), then executes:
//
//   - worker: a worker of the pool from a proc.Pool keyed by the launch (pack, pool, toolchain
//     home, argv, env) and sized by the pool's memory spec (raised to the action's cost, within
//     min/max), started under a memory lease with worker/hello; worker/execute with materialised
//     inputs and output paths, the keyed environment and the action's toolchain activation;
//     worker/event becomes step progress and client events; a worker that accepted several slots
//     runs several executions at once, and a cancel sends $/cancel and gives the slot back (a
//     single-slot worker is killed); a worker that dies fails the action with a *WorkerError;
//     retire, single reuse and cancellation end the worker, otherwise it goes back warm.
//   - exec: the argv with ${toolchain}, ${pack}, ${memoryBytes}, ${memoryMiB}, ${output:<name>},
//     ${input:<name>}, ${env:<name>} (and ${state}) and the platform's ${exe}, ${os}, ${arch} and ${pathListSep}
//     substituted, under a slotted memory lease, in the job's environment with the action's
//     toolchains (Action.toolchain, then Action.tools) activated; a stream the exec names
//     (stdout, stderr) is written to that declared output, the others forwarded as output
//     lines; a jk:jsonl file report is tailed while it runs.
//
// An action that asks for state (Action.state) gets a directory kept across runs, <StateRoot>/<the
// action id as a file name> (default <OutputRoot>/.state): stateDir in worker/execute, ${state} in an
// exec. It is not an input or an output: never keyed, stored or restored, untouched by a hit.
// Package inputs are laid down by RunOptions.Packages (jkd's fetcher: CAS by digest, else the
// file's URL).
//
// The outputs are then digested (a reported interface comes from the worker's
// ProducedOutput.interfaceDigest), recorded for dependents, and stored in the cache by their
// store mode: files (a tree with links adds a link list), packed (one tar blob, tree.go) or
// digest (nothing but the digest); a verdict when nothing is stored. A failed store is logged,
// never a failed step.
//
// Events reach an EventSink in the client contract's vocabulary (step-label, output,
// diagnostic, test-case, test-container); step starts, finishes, hits and progress are the
// scheduler's events. An action's declared reports (Action.reports) are read after it runs,
// passed or failed: jk:jsonl by jkd itself (reports.go), any other format through the pack's
// test/collect, once per format; the diagnostics and neutral test results are forwarded; a failed exec's error names the first error diagnostic, from its output
// or its reports. A cache hit collects the restored reports again (replayedFrom set on diagnostics and test
// results). A report is kept, and digested, with marks where it names the checkout (checkout.go): what a
// hit lays down and replays names the checkout it is restored to. Executor.Key and Executor.Restored say what an action was keyed under and whether a
// hit laid its outputs down.
//
// # Not here
//
// Secrets handed to actions (a download's credential is the fetcher's, never an action's), the
// remote cache upload, SkipKinds filtering, unpacking fetched archives, a second pack planning a
// member, and hosts shared across workspaces are left to later work.
package pack
