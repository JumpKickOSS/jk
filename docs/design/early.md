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

- **When.** A job online (`pipeline.runsEarly`), unless jkd runs with `JK_EARLY=0`; however few
  CPUs it has: assertj gained 6–14 s on 1, 2, 4, 6, 8 and 24 CPUs alike (`e2e/BENCH.md`), its
  resolve waiting on the network, not the cores. Per pack (`pack.Manager.plan`): a lock-mode
  resolve of a plan that goes on to actions (never `jk lock`), and a descriptor with an early kind
  whose `verbs` name the plan's verb (`StepKindDecl.verbs`; none: any), so `jk format` or `audit`
  asks for nothing. Frozen (every warm build), offline and update resolves never ask, so a warm
  build does exactly what it did.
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
- **Panics.** Every early goroutine (the early event's handler, the planning, the run) recovers:
  a panic is logged with its stack and drops that member's early run (its actions forgotten, a
  sibling waiting on them released), never the process. The bind memo recovers a binder's panic
  into an error no one remembers (the plan's own bind tries again), so neither its lock nor its
  waiters are left behind. The scheduler already recovers a runner's and a cache check's.
- **What is not taken over.** Besides a key that differs: a run that saw an input move while it
  ran (`core:input-changed`, nothing stored: A, then B while it ran, then A again before the
  schedule would key it as A with B's classes), and a run whose worker reported reads beyond its
  key (`ExecuteResult.reads`) unless those reads, valued now by `readsWith` (the cache lookup's
  own code), give the key its result was kept under. In the Java pack only test and guard runs
  report reads; compiles report none.
- **Workers.** The early executor keeps its workers warm and trims nothing; the real executor is
  handed the processes the early runs used (`Early.handOver`) and trims them when its schedule is
  done with their pools, as if it had run there. A plan that fails trims them in `Early.Stop`.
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
| A panic binding, planning, starting or running a member early drops that member's early run, is logged, ends no process, holds no lock, leaves no waiter | `TestAPanicOnAnEarlyGoroutineDropsThatMembersEarlyRun`, `TestABinderThatAlwaysPanicsFailsThePlan` |
| A run that saw its input move is never taken over (A, B, A) | `TestAnEarlyRunThatSawItsInputMoveIsNotTakenOver` |
| A run's reads beyond its key are valued again at take-over | `TestAnEarlyRunWhoseReadsMovedIsNotTakenOver` |
| The early runs' workers are trimmed when the job is done with them, or when the plan fails | `TestEarlyRunsWorkersAreTrimmedWhenTheJobIsDone` |
| A verb no early kind names asks for nothing early | `TestNoEarlyResolutionsForAVerbNoEarlyKindNames` |
| Offline or `JK_EARLY=0`: nothing early; one CPU still runs early | `pipeline.TestRunsEarlyOnlyOnlineAndNotSwitchedOff` |
| The join says on screen what it waits for | `TestUnfinishedNamesWhatTheJoinWaitsFor` |
| Against the real Java pack (hermetic, a loopback Central): lib's and app's compiles taken over with equal keys; a source edited between compiled again; `--offline`, `jk lock`, `format`, `audit` ask nothing; declared processors, variants and a build plugin not early, their plain sibling early; a resolve failing after an early compile reports what `JK_EARLY=0` reports | `e2e.TestJavaEarlyCompiles` |

The lock is the resolve's answer, which the early path never touches; the Java pack's side is in
`packs/java/DESIGN.md` ("Early resolutions").

## Not done

- A per-key single flight in place of the join (JK-WFPVA): the real schedule waits for every early
  run before it starts anything (a note names what it waits for). Measured on assertj the early
  compile ends seconds before the resolve; a workspace whose early compile outlives its resolve delays the steps that do not need it.
- Early runs of other kinds (a jar, a test compile): only actions that read the main graph alone
  are byte-equal early.
- Few cores: measured, no hold-back. The last round's four-CPU pairs (−0.7 and +4.4 s) were taken
  at loads of 3–4 on shared cores; on quiet cores (loads 1–3) early runs gained at every count down
  to one CPU (`e2e/BENCH.md`), so nothing holds them back. A machine whose resolve is CPU-bound
  (a fast link, a slow CPU) is not measured (JK-NAKRG).
- The pack host's peak on few CPUs (JK-781AK): median 663 → 698 MiB with early runs under
  `taskset` (on higher in 6 of 10 pairs; the last round read 875 → 937), counted as a loss though
  within the run-to-run spread; at 24 CPUs against origin/main it was lower (994 → 893 MiB).
- Members that declare annotation processors (`[java.processor-dependencies]`: gson's Error Prone,
  every member) never run early: their processor path is solved with the test graph's versions
  (JK-8WFFK).
  **Processors discovered on the main classpath do run early**: a member that declares none
  compiles with processor discovery on, so a jar on its compile classpath that registers a
  processor (Lombok as a provided dependency, AutoService on main) runs inside the early compile,
  before the resolve has ended and while it may still fail. The output is keyed like any other
  (right, or compiled again); what is early is dependency code running.
