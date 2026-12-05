# Early runs: compiling while the resolve downloads (JK-R6WBR)

A cold build of a workspace fetches every member's dependencies before its first compile: assertj
fetches 172 MB (the Kotlin compiler 60 MB) at the workstation link's ~16 MB/s, and assertj-core's
compile, the build's critical chain, needs 7 of those jars. A member's main graph, which is its
whole compile classpath, is decided in the first half second of its solve and never moves after
(the test and processor graphs take main's versions as their own). An early run compiles on it
while the rest of the resolve downloads.

## The shape

```
pack host                                jkd (one job)
deps/resolve {early: true}  ─────────►   Manager.plan: deps/resolve, Early wired to its events
  member A: main graph decided
  its rows assembled (jars fetched,
  checksummed) on the solve thread
  pack/event {type: early, member: A,    ─►  Early.arrived(A): bind A's toolchains (once per plan)
              packages: A's main rows}       plan/actions {early: true, members: [A]}  (no plan cache)
  ... test graphs, other members ...         ◄── A's early actions (compile kinds only)
                                             validate; wait for the siblings' early compiles A reads;
                                             run on the job's scheduler, leases, context;
                                             what they say is kept, not shown
answer (the lock, every package)  ───────►  plan goes on: toolchains (A's bind reused), plan/actions
                                             Early.Wait(): the early runs end (a join)
                                             schedule: an action keyed as its early run was keyed
                                             is taken over (reported as run here, with its wall and
                                             what it said); any other is looked up and run as ever
```

## The contract (protocol)

- `StepKindDecl.early`: actions of this kind may run early. jkd asks a pack for early resolutions
  only when it declares such a kind, and runs only actions of such kinds early.
- `ResolveParams.early`: keep each member's early resolution as soon as it is decided, fetch and
  verify those packages first, and send `pack/event` `{type: "early", member, packages}`. Asked
  only for a lock-mode resolve, online, of a plan that goes on to actions (never `jk lock`), and
  never when the lock section adopts another lock (the pack checks that too). It is not part of
  the request's identity: the plan cache's key is the request without it, and the answer is the
  same with or without it.
- `PlanParams.early`: plan from the early resolutions while the resolve runs. The pack answers
  only actions that may run early, keyed as the final plan keys them, or none; it never resolves
  for it, and refuses a member it keeps no early resolution for. jkd shows none of the answer's
  diagnostics, and plans nothing early of a member whose answer holds an error.

## jkd (`internal/pack/early.go`, `internal/pipeline/run.go`)

- **When.** A job that builds (not `jk lock`), online, unless jkd runs with `JK_EARLY=0`. Per pack:
  lock mode, a descriptor with an early kind. Frozen (every warm build), offline and update
  resolves never ask, so a warm build does exactly what it did.
- **Planning.** Each early event plans its member once, outside the plan cache. Its toolchains go
  through the plan's bind memo: one binding per member per plan, one `Bind` at a time, the plan's
  own toolchain pass waiting for an early bind in flight (`TestEarlyAndRealPlansBindAMemberOnce`).
- **Chains.** A member whose early actions read another member's (a sibling's compile) waits until
  that member is planned early, and runs once its early runs succeeded; if that member never
  arrives or is dropped, it is dropped too.
- **Running.** On the job's scheduler (its slots, memory budget and leases), the job's context,
  `job.WaitRunnable` (suspension), the job's environment and package fetcher. Its executor keeps its
  workers warm for the real schedule. Events are recorded per action, never emitted.
- **Taking over.** `Early.Wait` seals the runs before the schedule. `Executor.Check` and `Run`
  prepare the action as always; when its stable key equals the early run's, the step takes the run
  over: its outputs (in place, and stored under that key when it succeeded), its recorded events
  replayed in order, `sched.Step.RanFor(wall)` so the step's elapsed time is the run's own (prices
  and the journal stay true), and its error. A failure is taken over only when the run said an
  error diagnostic (a compile error); one without (a lost worker) runs again. An early run that
  hit the cache leaves the step to hit it again, reported cached.
- **Failure and cancellation.** When the plan fails (any member's resolve, any later planning
  error), `Early.Stop` cancels the runs, waits for them and drops them before the failure is
  reported: the message and exit status are the plan's own. The job's cancel ends them through
  their context.

## Guarantees and their tests (`internal/pack/early_test.go`)

| Guarantee | Test |
|---|---|
| Runs during the resolve, chains a sibling, taken over as run with its wall and diagnostics once; early-plan diagnostics never shown; stored under the real keys | `TestEarlyCompilesRunDuringTheResolveAndAreTakenOver` |
| An early action keyed otherwise is run again, never hit | `TestEarlyCompileKeyedOtherwiseIsRunAgainNeverHit` |
| A resolve failure after an early compile started: the same `PlanError`, the run cancelled, nothing of it heard | `TestEarlyRunsStopWhenTheResolveFails` |
| A failing early compile fails the build once, with its diagnostics, without compiling again | `TestAFailingEarlyCompileFailsTheBuildOnce` |
| The job's cancel stops early runs | `TestCancellingTheJobStopsItsEarlyRuns` |
| Frozen, update, offline and lock-only resolves never run early | `TestNoEarlyRunsOutsideALockModeResolveOnline` |
| The early flag is outside the plan cache's key | `TestTheEarlyFlagIsOutsideThePlanCacheKey` |
| One binding per member, never two binds at once | `TestEarlyAndRealPlansBindAMemberOnce` |
| A taken-over step's elapsed time is the run's | `sched.TestAStepThatRanAheadReportsTheRunsOwnWall` |

The lock is the resolve's answer, which the early path never touches; the Java pack's side is in
`packs/java/DESIGN.md` ("Early resolutions").

## Not done

- A per-key single flight in place of the join: the real schedule waits for every early run before
  it starts anything. Measured on assertj the early compile ends seconds before the resolve; a
  workspace whose early compile outlives its resolve delays the steps that do not need it.
- Early runs of other kinds (a jar, a test compile): only actions that read the main graph alone
  are byte-equal early.
- Few cores: an early compile competes with the resolve for CPU. On four (shared) CPUs assertj's
  resolve is CPU-bound and two pairs read −0.7 and +4.4 s (`e2e/BENCH.md`, "Branch `early-build`");
  nothing yet holds early runs back when the cores are few.
- Members with annotation processors (gson's Error Prone, every member) never run early: their
  processor path is solved with the test graph's versions.
