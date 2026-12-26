# Memory leases that learn

Status: design (2026-11-29, worker S10, branch `leaseslearn`, ticket JK-A0T07). Section 5 is what
this branch builds; section 7 holds the measurements.

The owner's direction: every runtime jkd starts with an initial lease (JVM, Node, .NET, others)
starts from a default shaped by the machine's memory, remembers what it actually used and uses
that next time, predicts how much bigger a changed run may be, and a run that died for lack of
memory is run again with more, automatically, a bounded number of times, so being conservative
never becomes the user's problem. The Java-only jk did most of this for JVMs. This note says
what it did, what jkd does today, and the language-neutral mechanism that replaces the
TypeScript design's flat "4 GiB default lease" (JK-PRY2J question 6: a ceiling is not a
reservation).

## 1. The Java-only jk, rule by rule

Paths are in the frozen Java-only jk, `~/src/oss/jk-java`, and many of the classes named here exist
only there (`packs/java/jvm` keeps what the pack host reaches); `E/` is `server/engine/src/main/java/cc/jumpkick/`, `O/` is
`server/test-orchestrator/src/main/java/cc/jumpkick/orchestrator/`.

**Default heap from free memory and concurrency (`E/engine/plugin/HeapPlan.java`).**
`compute(available, n)` (49-70): `buffer = max(10 % of available, 96 MiB)`, `usable = available −
buffer`; the JVM count drops while `usable / jvms < 512 MiB`; `-Xmx = max(32 MiB, usable / jvms)`,
`SoftMaxHeapSize = min(xmx, max(xmx / 2, 512 MiB))`. Its input is MemAvailable cached 5 s
(`MemoryProbe.java:63,71-85`), not total RAM; `requestedJvms` (38-43) is modules × workers when
tests run in parallel. Called at engine start, per workspace build and to clamp test workers
(`EngineStartup.java:90`, `WorkspaceResourcePhase.java:118`, `TestWorkers.java:146-155`).

**Flags from the plan (`E/engine/plugin/JvmOptions.java`).** `fitWorkerBudget` (403-446) clamps
`-Xmx` until `n × lease(xmx)` fits the budget; `-Xms/-Xmx/SoftMaxHeapSize` are written only when
the user pinned no heap (649-664; a pin is any of `-Xmx`, `-Xms`, `MaxRAM*`, … in `[jvm] args`,
490-496, 566-576); without a plan `MaxRAMPercentage = 50 / concurrency` (99-122). Batch JVMs get
`MaxMetaspaceSize=256m`, `-Xss512k` and `-XX:+ExitOnOutOfMemoryError` (686-715); test JVMs none
of that (78-83). The compiler worker: `MaxRAMPercentage=68` or `-Xmx` from `CompilerBudget`, G1,
periodic GC 30 s, free ratios 10/30, `MaxMetaspaceSize=1024m`, ExitOnOOM (286-328).

**Remembered actuals (`E/engine/plugin/LearnedHeaps.java`).** One file per project,
`<state>/worker-heaps/<project>` (85, 414-444), a row per (module, kind, JDK) (446-448) with the
last 10 peaks newest first (`WINDOW`, 50), a "good" heap and resident peaks; a host-wide row per
kind (79-82, 294). Kinds: java-compile, java-test-compile, kotlin-compile, groovy-compile, test,
test-list, native-image, format, plugin, kts-host (`HeapScope.java:18-45`).
- `size` (176-181): the heap is `max(peaks) × 1.3` (× 1.5 on CI, 53-58), rounded up to 64 MiB, at
  least 256 MiB, fitted to the budget.
- `firstHeap` (189-193): with no record, `min(budget / 4, 2 GiB)` for the "generous" kinds.
- `choose` (204-219): `max(size(max peaks), good)`; test heaps capped at `min(RAM / 4, budget)`
  (`testCeiling`, 134-149).
- `price` (303-319): the lease is the key's largest resident peak × 1.25 (native 1.3), else the
  kind's host-wide peak, else 512 MiB (native 3 GiB), at least 160 MiB. `LeaseDemand.java:48-60`
  charges `min(lease, price)` but keeps the full lease as the worst case: **a reservation apart
  from the ceiling**, the idea this design keeps.
- Peaks are measured by `WorkerGc` (`-Xlog:gc` to a file and RSS every 100 ms: heap peak = the
  largest pre-GC occupancy or RSS − 96 MiB; resident = max(RSS, cgroup `memory.peak` − file cache,
  tree peak), 141-282). A retry writes **the heap that ran out** as a peak
  (`WorkerCompileDriver.java:110`, `GraphRunner.java:664`, `FormatWorker.java:180`,
  `JUnitLauncher.java:957`), so the next plan starts at 1.3 × it. `good` only rises; `relax`
  (339-350, called only by JUnit) lowers it after a green run.

**A prediction for a changed run (`E/engine/plugin/NativeHeap.java`).** native-image only: no
learned peak, changed inputs or a classpath grown more than 25 % (34) take the generous heap
(0.85 × min(¾ budget, available), at least 2 GiB, 154-172); otherwise `max(2 GiB, peak × 2)` scaled
by the growth (98-117). Elsewhere the old jk had no growth prediction, only the 1.3 headroom.

**Size from the request (`E/compile/WorkerHeap.java`).** `384 MiB + 1 MiB × (classpath +
processor-path entries) + jar bytes / 8 + 96 × source bytes` (25-46). Used only to admit compiles
inside the resident compiler (`CompileWork.java:106`), never to size a heap.

**Out-of-memory recognised (`E/engine/plugin/WorkerFate.java`).** Heap exhausted: exit 3
(ExitOnOutOfMemoryError, 26) or output naming `java.lang.OutOfMemoryError: Java heap space` or `GC
overhead limit exceeded` (86-98; metaspace and direct buffers are not). Killed for memory: exit
137 with an `oom_kill` counted in the worker's cgroup, the workers' group, or the engine's
(`WorkerContainment.java:78,430-455`). Order: over the worker cap (never retried) > killed (one
rerun at the same heap) > heap (the ladder) (46-62). Test JVMs mark their own exhaustion with
`-XX:OnOutOfMemoryError=touch <tmp>/.jk-oom/oom-%p` (`E/test/SuiteHeapRun.java:93-107`), because
exit 3 or the words could come from a test (`SuiteRetry.java:109-116`, `O/RetryPolicy.java:36-43`).

**The retry (`E/engine/plugin/HeapLadder.java`).** `MAX_RETRIES = 3` (16): h, 2h, 4h, 8h, each
clamped to what the budget can lease and, for tests, to RAM / 4 (25-42, `JUnitLauncher.java:952`);
the climb stops when doubling gives no more. Wired into Kotlin/Groovy compiles
(`WorkerCompileDriver.java:100-132`), the graph worker, the formatter and test suites (only the
classes that ran out run again, `O/RetryLoop.java:107-169`); native-image retries once at the
generous heap (`PlannerNative.java:590-662`). **The resident Java compiler has no ladder**: a death
replays its in-flight compiles one at a time on a fresh worker and halves its concurrency for 5
minutes (`CompilerPool.java:340-380, 465-511`).

**What the user sees (`E/engine/plugin/HeapNotes.java`).** One warning per step, code
`heap-retry`: "retried with 1.0 GiB heap after running out of 512 MiB" (21-35); it never fails
the step and the build stays green (12, 62-65). A spent ladder fails the step naming the bound
("a quarter of this host's RAM", "the most the worker budget can lease", `HeapLadder.java:60-71`).

**Leases and admission (`E/engine/plugin/WorkerLeases.java`, `WorkerRss.java`).** A JVM's lease is
`Xmx + max(160 MiB, 12 %)` (99-171), against RAM less `max(2 GiB, 10 %)`, shared by every engine of
the user; admitted when a JVM slot is free, the worst cases held stay under 2 × budget (1.5 on
CI), and charged + new ≤ budget, else overbooked on PSI and free memory (939-995); RSS sampled
every 2 s charges `max(lease, RSS)` (1051-1097); far over (`> max(1 GiB, lease / 4)`) warns
once. A worker's cgroup cap is `min(budget, max(lease, ¾ budget))` (`WorkerRss.java:73-77`).

**Pressure.** `HeapPressure` (the engine's own heap past 75 % drops memos, `E/engine/HeapPressure.java:31-95`);
`HostPressure` (PSI some ≥ 10 sheds idle workers idle a minute, full ≥ 10 sheds every idle one,
`HostPressure.java:49-93`). `MemoryAdmission` (`E/engine/jobs/MemoryAdmission.java`) prices jobs
against the engine's own heap, not workers. `JobWorkers.java:305,317-321` applies the cap and the
price.

**Inconsistencies found.** Five reserve formulas (10 % of available, 2 GiB/10 % of total, …); a
retry that failed for another reason still records the bigger heap as good
(`WorkerCompileDriver.java:115`); nothing writes `good` for native-image although `NativeHeap`
reads it (112); the busiest JVM, the Java compiler, learns nothing.

## 2. jkd today

- **The ledger** (`internal/proc/lease.go`) already separates the two figures: `Demand.Bytes` is
  charged against the budget, `Demand.Ceiling` is the most the process may grow to and held
  ceilings stay under `Ceiling(budget)` (2 ×, 1.5 × cautious); `Sample` (1012-1065) charges each
  watched process `max(Bytes, tree RSS)` every 2 s (`internal/pipeline/pipeline.go:189`), and
  records `peak`, which nothing reads. `HeapLease` is the old `Xmx + max(160 MiB, 12 %)`.
- **Sizing** (`internal/pack/sizing.go:offerFor`): a worker is offered up to its pool's
  concurrency in slots, sized `defaultBytes + (n−1) × perSlotBytes`, held to `maxBytes`, slots cut
  to fit the pool's budget (`JK_WORKER_MEMORY`), free memory less `max(2 GiB, 10 %)`, and half the
  ledger. That size is both the lease (`Demand{Bytes: size}`, `worker.go:313`, no ceiling) and
  `${memoryBytes}`, so **the reservation is the ceiling**. An action's `cost.childBytes` is leased
  for the processes it starts (`exec.go:852-862`), `worker/lease` grows it (`exec.go:938-985`).
- **Nothing is remembered** and **nothing is retried**: a worker that dies fails every execution
  it ran with a `*WorkerError` (`exec.go:930`, `doc.go:87`), though the javac launch's comment
  says "jkd runs them again" (`PackHostMain.java:362`). The journal keeps step walls per
  workspace for the ETA model (`internal/journal/history.go:358-530`, `step-history.jsonl`), no
  memory.

## 3. The Java pack today, on its own

- Launch sizes (`PackHostMain.java:339-620`): javac 1 GiB + 192 MiB a slot, heap 70 % of it via
  `-XX:MaxRAM=${memoryBytes}`, ExitOnOutOfMemoryError; Kotlin/Groovy/Scala 1.5 GiB; the `junit`
  driver 192 MiB + 8 MiB a slot, heap 60 %.
- Test JVMs (`TestJvms.java`): 384 MiB heap unless the suite sets one (then the suite's, and jk
  adds no heap flag), leased `heap + max(160 MiB, heap / 8)` each as `cost.childBytes`. (Branch
  `ladder`: the old jk's first heap instead, section 8.)
- The test heap ladder (`CaseRun.java:430-540`, `packs/java/heapladder_test.go`): a test JVM that
  marked its own exhaustion (OnOutOfMemoryError marker) runs again on twice the heap, up to 3
  times and RAM / 4, after asking jkd for the difference (`worker/lease`); an info diagnostic
  "ran out of heap at 384 MiB; running it again at 768 MiB". It forgets: the next build starts at
  384 MiB and climbs again. (Branch `leaseslearn` made jkd remember the rung; branch `ladder`
  section 8.)

## 4. Other tools

- **Gradle**: worker daemons and test forks take a fixed `maxHeapSize` from the build; the daemon
  watches its own GC and expires itself when collection thrashes
  (`LowMemoryDaemonExpirationStrategy`); nothing is learned, an OOM is the user's.
- **Bazel**: an action's `resource_set` is an estimate for the scheduler, not a limit
  (`--local_resources`); persistent workers are killed past a memory limit and the pool shrinks
  under pressure; no learning, no retry with more memory.
- **Mill**: a worker JVM's heap is the build's `forkArgs`; nothing more.
- **Kubernetes' vertical pod autoscaler** is the closest match: it keeps a decaying histogram of
  observed peaks, recommends a high percentile plus a 15 % margin, and on an OOM kill records
  `max(basis + 100 MiB, basis × 1.2)`. Two ideas worth taking: a margin with an absolute floor,
  and an OOM that raises the record rather than only the next attempt.
- One idea worth keeping from GC-aware tools: the worker already reports `gcFraction` and heap use
  (`WorkerReport`); a worker thrashing near its ceiling could be retired before it dies. Not built
  here (a ticket).

None does better than the old jk's scheme; this design keeps its shape, moves it into jkd for every
runtime, and fixes its two gaps (the compiler learns nothing; a raised heap is forgotten by tests).

## 5. The mechanism in jkd

Everything below is in `internal/pack` (estimator, retry, wiring) and `internal/journal` (the
store); nothing names a language.

**Two figures per lease.** The *ceiling* is what the runtime is capped at: `${memoryBytes}` /
`${memoryMiB}` in the launch (the pack's flags turn it into `-XX:MaxRAM`, `--max-old-space-size`,
`GCHeapHardLimit`, `GOMEMLIMIT`), the worker's cgroup cap and `Demand.Ceiling`. It is what jkd
decides today (`offerFor`), raised after an out-of-memory death. The *reservation* is
`Demand.Bytes`, what admission sets aside. It starts from the remembered peak, and the ledger's
sampler already charges `max(reservation, RSS)` while the process runs, so the reservation follows
use upward; nothing ever charges less than what is resident. A generous ceiling costs nothing
but ceiling room (2 × budget), so other work is admitted beside it.

**What is remembered.** In the journal, a record per key, the last 10 samples newest first (the
old `WINDOW`), each `{peak, ceiling, scale, raised, at}`: what a process every workspace shares
held (a pack's host, a worker process) in the daemon's book, `<journal>/memory.json`; what one
action's processes held per workspace, beside the step walls,
`<journal>/workspaces/<key>/memory.json`. Keys:
- a worker process: `<pack>/<process or pool>`; `peak` is the process tree's own peak resident
  set (less what its executions' children leased), `ceiling` its size, `scale` the slots it ran;
  a pool declared `scope: "workspace"` (a process per workspace: the node pack's TypeScript host)
  is `<pack>/<process or pool>@<digest of the workspace's root>`, so each workspace's process
  reserves what it held and climbs from its own ceiling;
- the processes one action starts: `<pack>/<pool>/children/<action id>`; `peak` is what the worker
  reports they held together (`ExecuteResult.childPeakBytes`), `ceiling` what was leased for them
  (`cost.childBytes` plus what `worker/lease` granted), `scale` the action's `cost.scale`;
- a pack host that serves pools itself (`servedBy: host`; the Java pack's `jk-java` by default,
  branch `jvmtree`): `<pack>/<host name>` (`<pack>/host` when it names none), recorded as a worker
  is, its `ceiling` the size jkd launched it at (`hostMemory`: sized as its pools' worker) and
  `scale` that size; the pools it serves have no lease of their own, so their executions' deaths
  of memory are the host's (its `memory.outOfMemory` in `pack.json`, else the served pool's) and a
  retry starts the host again on twice its size, and the processes their executions start are
  charged out of the host's tree;
- `raised` marks a ceiling a retry raised past the declared one.
Samples older than 30 days are dropped. A host or worker process is the daemon's (one host per
pack, pack directory, toolchain home and launch serves every workspace, `pack.HostSet`; a pool's
worker identity names no workspace), so what it held, its phases and the ceilings a retry raised
are the daemon's too, whichever workspace's job launches it next (section 21).

**The estimator** (`reservation`, pure). No sample: the declared figure (today's behaviour, which
is the size-based estimate: `cost.memoryBytes` / `childBytes` from the pack's own reading of the
inputs, or the pool's default plus its slots; for a new worker, the `cost.reserveBytes` of the
action that starts it when it names one, under the pool's ceiling). With samples: for each, `peak × max(1, scale_now /
scale_then)` (the prediction for a bigger run: slots for a worker, the pack's size figure for an
action; a smaller run keeps the peak), the largest of those, plus `max(15 %, 64 MiB)` margin,
never above the ceiling and never below the pool's `minBytes`. The *ceiling* is the declared one,
or the newest raised ceiling when one is remembered (so a build that needed a retry once starts
where the retry ended). The default the machine shapes is today's `offerFor` (free memory, half
the ledger, the pool budget); the ledger's budget is RAM less `max(2 GiB, 10 %)`. Free memory
short at launch (memory other processes hold) never sizes a host or worker under its remembered
need, its largest remembered peak plus the margin, nor above what it is offered with the memory
free; the pool budget and half the ledger still bound it (section 21). Nor is it launched into the
squeeze: while the machine's available memory less its reserve (`proc.MachineReserve`, 5 %, at
least 512 MiB) is short of that need (held to its size), the launch sheds idle hosts and workers
and waits, its step held for memory, at most the machine gate's bound (2 minutes, the one a job
waits at), then starts at its size, saying why. A process started at its need into memory the
machine does not have is the kernel's to kill, and one started under it dies of it.

**Out of memory, recognised.** The pack says how its runtime dies of memory:
`memory.outOfMemory {exitCodes, signals, lines}` on a worker launch and on an exec action. A death
matches when its exit code or signal is listed, or one of its last lines contains a listed text
(its stderr, and for a host or worker the stdout lines that are not protocol: HotSpot's
ExitOnOutOfMemoryError prints "Terminating due to java.lang.OutOfMemoryError: …" there). Java:
`lines: ["java.lang.OutOfMemoryError"]`, `exitCodes: [3]` (ExitOnOutOfMemoryError),
`signals: ["killed"]` (exit 137: the kernel's or a cgroup's OOM kill). Node: `lines: ["JavaScript
heap out of memory"]`, `signals: ["aborted"]`. A cancelled step is never a memory death.

**Whose kill it was.** Where the kernel counts its kills (Linux: the cgroups' `memory.events`, or
the host's `vmstat`), a SIGKILL jkd did not send is read by them first
(`proc.Containment.MemoryKillOf`). At the process's own cap (its group counted `oom` and
`oom_kill`): never run again, on more or on as much, and the failure says it was the cap. For the
workers' group or the host, or by nobody the kernel counted (a person's `kill -9`, another memory
guard): its ceiling was not what ran out, so it runs again once at the same size
(`core:worker-replay`), and no raised ceiling is remembered; its own last lines saying it ran out
still count. Where nothing counts (macOS), the signal means what the pack declares.

**Limits apart from the ceiling.** `outOfMemory.limits` names the runtime's memory limits a
larger ceiling does not raise, each by the texts its death prints, the remedy a person applies,
and the launch argument that sets it (`{name, lines, remedy, arg}`). They are read first: a death
one names never climbs the ladder. When `arg` is set and exactly one argument of the launch sets
it (the pack's own; one a person added beside it, as `JK_PACK_HOST_JVM_ARGS` does, makes two), jkd
runs the work again once with that size doubled, a `core:memory-retry` info diagnostic ("jk-java ran out
of Metaspace at 1 GiB running app:java:compile; ran it again with -XX:MaxMetaspaceSize=2g"), and
launches the process at the doubled size for as long as the daemon runs (in memory: the journal's
samples hold one ceiling per key). Otherwise, and on a second death, the step fails saying what ran
out and the remedy. The Java pack declares Metaspace (its launches set `-XX:MaxMetaspaceSize=1024m`),
the compressed class space, direct buffer memory, native threads and the array limit, as its test
JVMs read them (section 19).

**The retry** (`nextCeiling`, pure). A worker execution whose worker died of memory, or an exec
action that did, runs again on a ceiling twice the one that ran out, at most 3 times, never past
the ledger's budget nor the pool's `JK_WORKER_MEMORY` budget; it stops when doubling gives
nothing more. Every in-flight execution of a shared worker that died retries (the old compiler
pool's replay), and they raise the pool's ceiling together (the largest wins). Each retry is one
info line on the step, code `core:memory-retry`: "worker java/javac ran out of memory at 1.2
GiB running app:java:compile; ran it again at 2.4 GiB (retry 1 of 3)". A retry that succeeds
leaves the step green and the ceiling remembered as raised. A spent ladder fails the step:
"… ran out of memory at 1.2, 2.4 and 4.8 GiB; giving up (the most this machine's budget leases)".
For child processes the pack keeps its own ladder (it alone knows which child died and why) and
jkd remembers its outcome: the next execution is leased the raised figure and told so
(`ExecuteParams.childBytes`), so it starts on the rung that worked. In the Java pack a suite with
`[java.test] classes-per-jvm` climbs as a split suite does (only the classes whose JVMs marked
their own exhaustion run again, one JVM each), a suite that sets its own `-Xmx` never climbs (every
per-class JVM keeps it), and a test JVM the `[test] idle-timeout` watch killed is a hang, never a
memory death: it is reported by name and not run again on more heap, even when it had also marked
an exhaustion before it went silent.

**What a pack supplies** (the hooks, nothing else):
1. how a ceiling becomes flags: `${memoryBytes}`/`${memoryMiB}` in its argv or env (exists);
2. how an out-of-memory death looks: `memory.outOfMemory` (new);
3. what predicts size: `cost.memoryBytes`, `cost.childBytes` (exist) and `cost.scale` (new: a
   number the action's memory grows with, in the pack's unit);
4. for actions that start processes: `childPeakBytes` in the result, and reading
   `childBytes` in the parameters to size what it starts (new, both optional).

**The Node host (JK-7NRBK) needs** to put `${memoryMiB}` into `--max-old-space-size` (and
`GOMEMLIMIT` for the native compiler), declare `outOfMemory {lines: ["JavaScript heap out of
memory"], signals: ["aborted", "killed"]}`, and drop the flat 4 GiB: declare a modest default
(the measured 2.0–2.5 GiB peak at 1,841 files) and let the remembered peak and the retry do the
rest. A runner that forks (Vitest, Jest) reports `childPeakBytes` if it wants its children's
reservation learned.

## 6. Not in this design

- Lowering a running process's ceiling (a JVM cannot shrink `-Xmx`; G1's free ratios give memory
  back, the ledger charges what is resident).
- Retiring a worker that thrashes near its ceiling before it dies (gcFraction): a ticket.

## 7. Built and measured

Status: built on branch `leaseslearn` as section 5 says, with three changes found while building:
the samples kept are ten (the old `WINDOW`), a raised ceiling is a floor on the whole worker (its
slots' memory is not added to it again: a 4.9 GiB compiler comes back at 9.9 GiB, not 14), and the
Java pack also reports how many test JVMs a suite runs as `cost.scale`. Measurement settings:
`JK_MEMORY_LEARN=0` (the old reservations), `JK_MEMORY_BUDGET=16g` (a smaller machine, no
overbooking), `JK_LEASE_TRACE` (reserved, charged and resident every 0.5 s).

`e2e/BENCH.md`, "Branch `leaseslearn`" (single runs, a loaded shared machine):

| | reserved at the peak, before → after | resident at the peak | wall |
|---|---|---|---|
| jk's tree, cold build, 10 GiB | 10.1 → 6.6 GiB | 2.1–2.3 GiB | 48.1 → 40.8 s |
| jk's tree, test suite, 10 GiB | 14.7 → 10.9 GiB; waiting 5 → 3 | 5.0 GiB | 91.1 → 91.9 s |
| jk's tree, test suite, 16 GiB | 11.2 → 9.7 GiB (room +1.5 GiB, +2.4 on average) | 4.8–4.9 GiB | 104.3 → 98.6 s |
| commons-lang, test run, 10 GiB | 10.1 → 5.1 GiB | 4.1 GiB | 86.7 → 86.7 s |

The retry: a compile whose processor needs more than the javac worker's heap ran out at 4.9 GiB and
passed at 9.9 GiB with one warning, the next build starting at 9.9 GiB (`TestJavaCompileRunsAgainWithMoreHeap`).

These figures were measured before the branch was rebased onto `jvmtree`, on the split shape (a
planner, a javac worker and a junit driver, `JK_PACK_JAVA_ONE_HOST=0` today). On `jvmtree`'s one
host the same mechanism applies to `jk-java` as section 5 says (its remembered peak, its retry);
not measured again.

Losses: the tree peak of jk's test suite is 0.3–0.4 GiB higher after in two of three pairs (more
admitted at once); the reservation is still about twice what is resident at the test peak (fixed
figures for the host and driver, test JVMs that exit between two reads).

## 8. Branch `ladder`: the first run, the reservation apart from the ceiling, the runner's peak

Status: built (2026-11-30, worker S18; tickets JK-PTRFF, JK-3ZXF3, JK-GJRWK, JK-6H5AZ, JK-E89A6).

**What the old jk started a test JVM with.** Read off its running test JVMs (commons-text, this
box: 30 GiB, 24 cores): `-Xms64m -Xmx2048m -XX:SoftMaxHeapSize=512m` on a first run, the listing
JVM too; `-Xmx2112m` on the second (the learned peak × 1.3). The 2 GiB is `LearnedHeaps.firstHeap`:
a quarter of the worker budget, at most 2 GiB, whole 64 MiB, at least 256 MiB, under the test
ceiling (a quarter of RAM); the `-Xms` and soft maximum come from its `HeapPlan`. It leased the
JVM at a 512 MiB prior (`PRIOR_BYTES`) until a peak was learned. So it never climbed where the
pack climbed (commons-text 384 → 768 → 1,536 MiB, commons-collections 384 → 768), and it re-ran
only the classes that ran out, never a class that passed.

**What the pack does now.**
- A suite that sets no heap starts on that first heap (`TestJvms.firstHeap`: the budget jkd gives
  the host in `pack/describe`, else RAM less jkd's reserve), with `-Xms64m` and
  `-XX:SoftMaxHeapSize=512m` (`TestJvms.heapFlags`). A suite's own `-Xmx` still stands and never
  climbs.
- The ceiling is not the reservation: the test action declares `cost.childBytes` (each JVM's heap
  and jk's overhead: the ceiling) and `cost.childReserveBytes` (512 MiB a JVM, the old prior, at
  most the ceiling). jkd reserves the latter until a peak is remembered, then the peak; the ledger
  charges what is resident when that is more.
- A suite in one JVM that runs out re-runs only the classes that JVM did not finish green
  (`CaseRun.finishedClean`); a split suite re-runs the class that ran out, as before.
- Where the ladder ended is remembered whether or not the climb asked jkd for more: the result's
  `childCeilingBytes` (the suite's JVMs at the rung) is remembered as a raised ceiling, and the next
  run starts there (JK-3ZXF3; before, a re-run that fit in what the split already held was lost).
- The test runner reports its own peak as it ends (`peak` event, Linux `VmHWM`), counted beside the
  JVMs alive with it (`ChildPeak.report`): a JVM that ends between two 0.2 s reads is no longer
  under-read (JK-GJRWK; macOS and Windows keep the reads).
- A host or worker with nothing remembered reserves its declared size for one slot
  (`firstReservation`: `defaultBytes`, at least `minBytes`), not its ceiling; a ceiling a retry
  raised is reserved whole. On an 8 GiB machine (6 GiB budget) a second `jk-java` for a
  planning-only command in another workspace is admitted beside a running build
  (`TestAPlanningHostIsAdmittedBesideABuildOnASmallMachine`; reserving its 2.3 GiB ceiling it
  waited) (JK-6H5AZ).
- A suite whose recorded class walls add up to 5 s or more splits as the old launcher split it
  (`ceil(sum/max)`, at most a quarter of the cores); the floor was 30 s, which ran commons-text's 20 s
  of walls in one JVM.

Measurements: `e2e/BENCH.md`, "Branch `ladder`". jk's taught test suite on 16 GiB now reserves
1.72 times what is resident at its peak (7.6 against 4.4 GiB; about 2.0 before). Not done: most of
the rest is `jk-java`'s reservation, its remembered peak from compiling held while it only drives
tests; a host that serves several pools could reserve by what it is doing (a ticket).


## 9. Branch `walls`: a serving host reserves by its phase

Status: built (2026-11-30, worker S21; ticket JK-PJQNW). Section 8 left `jk-java` reserving its
remembered peak, which its compiles set, through a test phase in which it only drives test JVMs.

**What jkd does now** (`internal/pack/hostphase.go`). A host that serves pools itself has phases:
the set of served pools with executions in flight (`java/javac`, `java/tools`, both, or none while
it only plans). The ledger keeps a second peak per lease, reset at each phase change
(`Grant.MarkPeak`; the memory the last phase left resident counts in the next, so a test phase
that starts on a compile's full heap remembers it). When the host's lease goes back each phase's
peak is remembered under `<host key>@<phase>`; a later host moves its reservation (`Grant.Resize`)
to that phase's remembered peak plus the margin as the phase changes, never above the host's whole
reservation, which a phase never run keeps. The ledger still charges what is resident when that
is more, so a lower reservation is never less than the host holds. Growing past what is free is
not refused (the process holds that memory either way), as for any resize.

**Measured** (`TestRuntimeHostsJkd`, `JK_RTB_TEACH=1 JK_RTB_UNTIL=tests JK_MEMORY_BUDGET=16g
JK_LEASE_TRACE`, the workstation, one run each, `main@7acc78c` then this branch, load 0.8 → 21 and 21 → 11):
jk's taught test suite reserves at most **6,867 MiB against main's 9,338** (mean 5,907 against
7,162) for resident peaks of 4,362 and 4,711 MiB: **1.57 times the resident peak against 1.98**
(S18 measured 1.72 the same way at load 8–18). Wall 107.7 against 107.3 s, tree peak 4,506 against
4,830 MiB, the same 17,456 cases (208 failing in this harness on both). Not the 1.3 the ticket
asks: what is left is outside the host (each test JVM's child reservation is its remembered peak
for its whole life; the trace does not split it by lease), a ticket.

## 10. Branch `leasewait`: no wait that cannot end, a clamped lease runs narrower

Status: built (2026-11-30, worker S27; tickets JK-TSJ01, JK-MRAHG). The owner's rule: being
conservative never becomes the user's problem; a request that cannot be met is clamped or run
narrower, retried with more only after a real out-of-memory, and never waits forever or fails for
a wait.

**The report** (S26, on `de4c329`, before branch `walls2`): a rerun of assertj's tests on a warm
home waited 600 s for "7.1 GiB (6.7 GiB free of the 8.0 GiB worker budget)" and failed. The 7.1 GiB
was the reservation of one test action's children: `assertj-core-tests`' first run split over two
JVMs and remembered their peak (`<pack>/<pool>/children/<action>`, `scale` 2); the rerun split over
six (its walls), and the estimator scaled the peak by 6 / 2 plus the margin. The only other holder
was `jk-java`, the host driving the suite, which holds its lease until the suite ends: the wait
could only end at the give-up. **On main it no longer happens**: branch `walls2`'s child clamp
(`TestAChildLeaseIsClampedToTheRoomItsParentLeaves`) grants a child the room its ancestors leave.
Measured through `TestRealProjects/assertj$` with `JK_E2E_SCOREBOARD_RETEST=1` and
`JK_MEMORY_BUDGET=8g` on `main@60236f7a`: the retest took 23.6 s, `assertj-core-tests`' children
13.5 GiB under a ceiling clamped to 12.0, 7.2 GiB reserved, no wait.

**What was still left, each with its test:**
- *A grant beside the requester's own leases.* A test JVM that ran out of heap asks for more
  (`worker/lease`) while its execution holds its children's lease; that lease goes only once the
  answer comes, so a demand it left too little room for waited `growWait` (2 min) and was refused:
  the ladder failed for a wait. `Demand.Holding` names the leases the requester holds while it
  waits; like ancestors their room is never waited for, and the grant is clamped to what they leave,
  with a line (`TestALeaseNeverWaitsForWhatItsRequesterHolds`,
  `TestWorkerLeaseNeverWaitsForItsOwnExecution`).
- *The ceiling beside the host.* The clamp held a child's ceiling at no less than its bytes, so
  beside the Java pack's `jk-java` (a 2.3 GiB ceiling under a 1.25 GiB budget: 2.5 GiB together) a
  256 MiB child waited for ceiling room only the host held, and the ledger asked that host, which
  serves it, to exit. A child, or a lease whose requester holds others, is admitted when what
  *other* holders take fits in the room its own leave, on bytes and ceiling
  (`fitsBesideItsOwn`); a parent resident past the whole budget no longer leaves it one byte that
  never fits; reclaim never asks a head's own ancestors or held leases to exit
  (`TestAChildBesideAParentCeilingIsGrantedAndTheParentNotAskedToExit`,
  `TestAChildOfAParentPastTheBudgetIsGrantedWhenNothingElseHolds`).
- *Running narrower.* When the children's reservation is clamped, jkd tells the worker the scale
  the lease pays for (`ExecuteParams.scale`: `cost.scale` × leased / wanted, at least 1) and says
  so ("… leased 3.2 GiB reserved under 6.1 GiB, for 4 of its 6 at once"); the Java pack starts no
  more test JVMs at once (`TestJvms.leased`, info `java:test-jvms`), the suite still one pull queue
  (`TestJavaTestRunsNarrowerOnAClampedLease`: 24 planned, 1 leased, every case run).
- *Measured beats predicted.* The estimator kept scaling a one- or two-JVM peak up to six JVMs for
  as long as that sample was remembered (ten runs), whatever six were measured to hold. Once a
  remembered run was at least this run's scale, the peaks are taken as measured (a smaller run's
  still counts, unscaled) (`TestReservation`).
- The executor's clamp line names what was reserved and what was leased
  (`TestChildrenRememberedPastTheRoomBesideTheirWorkerAreClamped`, which fails without walls2's
  clamp: the step failed at the give-up).

**Measured** (`TestRealProjects/assertj$`, `JK_E2E_SCOREBOARD_RETEST=1`, one run each on this
30 GiB, 24-core box, 2026-11-30, the one-minute load beside each step; test then `--rerun` on the
same home):

| | budget | first test: wall, peak (load) | rerun: wall, peak (load) | rerun failed | the rerun's two big suites |
|---|---|---|---|---|---|
| main `60236f7a` | 8 GiB | 31.7 s, 2,650 MiB (5.7) | 23.6 s, 3,203 MiB (6.6) | 75 | 7.2 and 4.5 GiB reserved, 6 JVMs each |
| this branch | 8 GiB | 30.2 s, 2,760 MiB (2.8) | 23.7 s, 3,207 MiB (4.3) | 77 | 6.3 and 5.3 GiB reserved, 6 JVMs each |
| main `60236f7a` | 4 GiB | 29.8 s, 2,088 MiB (2.5) | 24.6 s, 3,142 MiB (4.8) | 75 (3 in the first) | 3.5 and 3.4 GiB, 6 JVMs; jk-java asked to exit for its own child |
| this branch | 4 GiB | 30.0 s, 1,960 MiB (1.4) | 22.8 s, 2,260 MiB (4.5) | 71 | 3.5 and 3.5 GiB, 5 and 4 of 6 JVMs at once |

No run waited. Every failure is JK-MRAHG's race (below). Single runs: the walls say nothing either
way; the narrower rerun's peak is 0.9 GiB lower.

**Not changed: the linear prediction itself.** The first rerun at a larger split still reserves
the smaller run's peak times the JVM ratio (6.3 and 5.3 GiB for assertj's two big suites at 8 GiB,
whose six JVMs are resident nowhere near that); it is now clamped and run narrower instead of
waited for, and replaced by the measured peak from the next run on.

**JK-MRAHG (the 65–77 failures on a rerun) is not a memory question.** The rerun splits
`assertj-core` over six JVMs; `Convert_Junit_Assertions_To_Assertj_Test` and
`Convert_Junit5_Assertions_To_Assertj_Test` both write `target/convert-junit-assertions-to-assertj-test-temp-file.txt`
under the working directory (`ShellScriptInvoker`) and race. Surefire (assertj sets no
`forkCount`, so 1, `reuseForks` true) runs the module in one JVM; with `forkCount` above 1 its forks
share the module directory as working directory too, and `java.io.tmpdir` is not set per fork
(only a `${surefire.forkNumber}` the user writes into `argLine` or `workingDirectory` separates
them). The pack already gives each split JVM its own `java.io.tmpdir` (`CaseRun.runSplit`, `w<i>`),
as the Java-only jk's launcher did; that jk split by walls whatever the fork count too, so it had
the same exposure. A per-JVM working directory would break every test that reads
`src/test/resources` relatively, and honouring Maven's default fork count would put nearly every
Maven module in one JVM. Main's first run at 4 GiB, on the cold split's two JVMs, failed 3 of those cases too. Not fixed here (a ticket: a split suite whose failing classes pass when run again together in one JVM keeps those classes in one JVM).

## 11. Branch `testmem`: what is alive at a test step's peak (JK-EGXNS, JK-6P4WT)

Status: built (2026-12-01, worker S39). The scoreboard's test peaks over the project's own tool
were read as process trees (`JK_E2E_SCOREBOARD_TRACE=1`: every process, its command line and
resident set every 250 ms; `e2e/BENCH.md`, "Branch `testmem`"). None of them was a lease's
reservation; each was a process holding more than the work needed:

- **A failed build's tools ran on.** commons-io's build fails as imported on one PMD finding;
  jkd cancels the other steps, but a cancelled plugin step ran to its end, so Checkstyle (1.1 GiB)
  and SpotBugs (0.7 GiB) lived 4 s into the test step: its whole 1.7 GiB peak against Maven's 0.6.
  A plugin fork now watches its execution's `$/cancel` and kills its process tree
  (`PluginFork.killWhenCancelled`). Without them the step holds 0.6–0.7 GiB, Maven's figure.
- **Tool and test JVMs grew to their ceiling and kept it.** A forked tool with no heap flag
  (Checkstyle: a quarter of RAM) and a test JVM at the old jk's first heap (2 GiB) grow G1's heap
  at its own pace (GC time 1/13) and keep what a gigabyte test committed (70 % free kept). Test JVMs
  whose heap the pack plans, and the lint tools' JVMs, now run with `-XX:GCTimeRatio=4
  -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30`: the ceiling is unchanged (no new
  out-of-memory), the heap grows when collecting costs a fifth of the time and is given back after
  a spike. A suite that sets its own `-Xmx` keeps its build's settings (guava-testlib's JVM spent
  a third more CPU collecting for the same peak).
- **The host kept every parent of a million cases.** On guava the host's live heap was 488 MB
  after a full collection mid-run (1.7 million strings: the unique id of every case's parent,
  kept to recognise a Spock data-driven feature), and its heap grew to its 1.6 GiB maximum; on a
  smaller lease (1.2 GiB, a loaded machine) it ran out of memory and the whole step ran again on a
  doubled host, 387 s lost. Parents are now forgotten as each container ends: 109 MB live at the
  same point, the host at 0.5–1.0 GiB resident.

- **An import's Kotlin daemon outlived it.** mockito's Gradle model query compiles its Kotlin build
  logic, and Kotlin's Gradle plugin starts a compile daemon that stayed 1.2 GiB into `jk build`: its
  whole peak over the Java-only jk's. The query asks for the in-process strategy: the build's peak
  1,399 → 450 MiB, the import's 3.1 → 2.1 GiB at the same wall.

Not changed, still the leases' work: a remembered heap for a test JVM (the old jk's `max(peaks) ×
1.3`) is not built; every first and later run starts at the first heap. The footprint flags make
that ceiling cost little, and the learned heap is a ticket.

## 12. Branch `together`: classes that pass only apart from the split (JK-MRAHG, JK-PAVYR)

Status: built (2026-12-01, worker S48). The split of section 10 runs one suite's classes over
several test JVMs that share the member's directory as their working directory, as the old jk's
and Surefire's forks do: a test that reads `src/test/resources` by a relative path needs it. Two
classes that write the same relative file then race when two JVMs run them at once, where Maven's
one fork per module never overlaps them. assertj-core's `Convert_Junit_Assertions_To_Assertj_Test`
and `Convert_Junit5_Assertions_To_Assertj_Test` both write
`target/convert-junit-assertions-to-assertj-test-temp-file.txt` through `ShellScriptInvoker`: the
race hit every assertj test run measured on this branch (27 and 81 failures on main's pack).

Prevention was ruled out. A working directory per JVM breaks the relative reads; Maven's default
`forkCount` of one would put nearly every Maven module in one JVM (the split's whole gain); and
which classes write where cannot be read statically: assertj's write goes through a helper that
starts a shell script, and the file is named in a script and a string. So the pack answers the
failure instead (`PH/SplitRerun`):

- **When.** A suite that ran over two or more JVMs at once ended with failed classes, no JVM was
  taken for hung and every class ran. At most five failing classes (`SplitRerun.MAX_CLASSES`):
  more is not a race over a file, and the suite is reported failed as it ran.
- **What.** The failing classes run once more, in one JVM, with no other JVM of the suite running,
  in the same step, their output dropped. A class with no failure in that run is reported passed:
  its cases that had failed carry `attempt: 2`, its class container `passedOnRerun`; an info
  diagnostic `java:test-run-apart` names it ("passed when run apart from the other test JVMs of
  this module: they share state outside the JVM (or are flaky); kept together from now on"); jk
  test's success line counts it ("1 test container passed only on a rerun"); the run's record
  counts its cases in `tests.passedOnRerun`. A class that fails again keeps its first cases and
  output alone: it is reported once.
- **Remembered.** The classes that passed apart are written beside the class walls
  (`<reads>.apart`: each with a digest of its class files, nested ones included). Later splits run
  the other classes over their JVMs first, then those in one JVM, alone, saying so
  (`java:test-run-apart`, "kept apart …"); no rerun is needed. The memo is dropped when a class it
  names changes or is gone; a selection that leaves a class out keeps it.
- **Off.** `[java.test] rerun-apart = false` (keyed: another result) reports the failures as they
  ran; `[test] workers = 1` pins the suite to one JVM, never split (`[test] workers = N`, any N).

Cost: nothing on a suite without failures (one file read). On assertj (this machine, loads 2–15):
the first test run 34.0 s against main's 29.6 s red (the rerun of two classes), a second run
24.4 s against 20.7 s red: the two classes kept apart run after the others, about 4 s of serial
wall. Peaks unchanged within noise (3.2 / 3.3 GiB against 2.9 / 3.5).

## 13. Branch `stepcost`: a plugin step is one process, and the forks are sized for their life (JK-WH33T, JK-ZEN4B)

Status: built (2026-12-01, worker S57). The scoreboard's build peaks over the project's own tool
(ticket 62: commons-io 1,451 against Maven's 844 MiB, commons-lang 1,825 against 1,491) and
Quarkus's build wall (ticket 61: 38.8 against 24.2 s) were read as process trees, CPU included
(`JK_E2E_SCOREBOARD_TRACE=1` now writes each process's CPU beside its resident set), on
The quiet box (`e2e/BENCH.md`, "Branch `stepcost`"). None was a lease: each was a process the work
did not need, or a JVM sized for a life it does not have.

- **A plugin step was two JVMs.** jk's lint and Quarkus plugins only fork their tool (Checkstyle,
  PMD, SpotBugs; Quarkus's closure, augmentation and test model) and read what it wrote, yet each
  step forked a plugin worker (`PluginMain -Xmx512m`, 55-63 MiB idle) to fork the tool: three lint
  steps held 166 MiB of waiting JVMs on commons-io. The old jk did the same. These two plugins now
  run in the pack host (`PH/InHostPlugins`): their jars in a class loader of their own over the
  platform loader, loaded once and kept warm, the protocol stream read line by line as the fork's
  was, a download report routed to the step whose thread made it (the host's stdout is jkd's
  channel). `ChildEnv`, shared with the loader, tells the run of every process the plugin's code
  starts, on its thread or on any thread started from it (branch `exactness`, below), so a
  cancelled step still kills its tool (the `testmem` guarantee) and the step's
  memory is read. Once cancelled, a tool the plugin starts later is killed as it starts and the
  step's thread is interrupted, so a plugin waiting on anything else returns too and holds no
  thread or lease (`InHostCancelTest`, a fixture plugin loaded as lint's is). The list is closed:
  only jk's own `lint` and `quarkus`, from the jars laid down beside the pack; any other plugin,
  a third party's or a workspace's, is forked. An idle JVM costs 40-44 MiB whatever its flags (serial collector, C1, small
  stacks: 4 MiB less), so removing the process was the only lever. `JK_PACK_PLUGINS_IN_HOST=0`
  forks them as before.
- **A plugin step's processes are leased by what they held.** A plugin step reported no
  `childPeakBytes`, so jkd reserved its declared 704 MiB every time and learned nothing. It now
  reports the peak of the processes it started, descendants included (`ChildPeak(true)`), and the
  next run reserves that peak plus the margin, as a test run's JVMs (section 5): on a machine where
  the remembered figures say three tools do not fit beside the host they queue; on a 20 GiB box
  they run together, as before (`TestJavaLint`: the step's peak is in `memory.json`).
- **The lint tools collect serially.** Each tool allocates on one thread for seconds; G1's regions
  and workers cost memory and CPU and bought no wall. Alone on 7 cores (two rounds): Checkstyle,
  PMD and SpotBugs over commons-io 288, 247, 401 MiB against 439, 312, 422 under the previous
  G1 flags at the same walls; commons-lang's Checkstyle 450 against 475-481, SpotBugs 510-535
  against 501-676. C1 alone halved their CPU but cost commons-lang's Checkstyle 40-60 % wall, a
  smaller young generation or initial heap cost more memory, not less: neither is used.
- **Quarkus's forks run on the serial collector and C1.** They live 1-3 s loading and generating
  classes: the augmentation, four runs each, 2.12-2.19 s, 201-210 MiB and 4 s of CPU against
  2.63-2.69 s, 280-292 MiB and 10 s with the JVM's defaults.
- **The lock closure reads the store.** Quarkus's deployment closure of quarkus-getting-started is
  518 files; 450 were in the store's mirrors when it was asked (the lock's own resolve had just
  fetched them), but the seed holds only pinned files, no parent or BOM, so Quarkus's resolver
  fetched them again one request at a time: 13.8 s, then 4.5 s for the test closure. The worker is
  now told the store's mirrors (`lock-closure-held.<n>`) and reads them after the seed; a file read
  there is pinned by its bytes, never fetched (`LockClosuresTest`): 3.5 and 1.3 s.
- **The host collects before a tool starts.** A plugin step settles the pack host's heap (a
  collection, off the step's thread, at most every 10 s, only with no compile in flight; the
  compiler's warm state stays), as test runs did: commons-io's host 368 → 282 MiB at the lint peak
  (that figure is the whole branch's; the collection alone was not measured apart).
  Its floor is not the heap: at rest after a build it is 240-290 MiB, of which the heap is 64 MiB
  committed, metaspace 48 and code 20; the rest is the JVM's own (a ticket).

Measured: `e2e/BENCH.md`, "Branch `stepcost`". Not changed, and why: running the three lint tools
one after another would put commons-io under Maven's peak but costs 5-6 s of its 21 s build
(their CPU already fills five of seven cores), and the owner's rule is not slower; which verb runs
an imported lint is JK-42FVY's.

**Hardened on branch `exactness` (JK-P02ZZ, 2026-12-01).**

- **No plugin in the host can end it.** The plugin's class loader rewrites, as it defines each
  class, every `System.exit`, `Runtime.exit` and `Runtime.halt` call into a throw of an `Error`
  naming it (`InHostPlugins.NoExit`, with the JDK's class-file API; a class that holds a method
  handle to one is refused): the fork entry points (`PluginMain`, Quarkus's three `*Main`s) load in
  the host for their names and keep their exits for their own JVMs. JDK 25 has no security
  manager, so this is the runtime backstop; reflection is not covered. The repository's guard
  `in-host-plugins-never-exit` forbids those calls in `plugins/lint`, `plugins/quarkus`,
  `shared/plugin-sdk` and `shared/host` (what the plugins' jars carry) but in the four entry points.
  Tests: `InHostCancelTest.aPluginCannotEndTheHost` (the fixture plugin calls each; the test's JVM
  lives), `onlyCallsThatEndTheJvmAreRewritten`.
- **Every thread the plugin starts is the step's.** `ChildEnv.track` is now an inheritable
  per-thread tracking keyed by the plugin's class loader: a thread started from the step's thread
  while the run lasts inherits it, and only a process started by a class of that loader is the
  step's (jk's own code on an inherited thread is not). A process the plugin's code starts on a
  thread that inherited nothing (a pool made before the run, shared by concurrent steps) goes to
  the loader's runs in flight (`InHostPlugins.Runs`): one run takes it as its own; with several it
  is the plugin's, killed once every run in flight is cancelled and when the last one ends, and in
  no step's peak; with none it is killed as it starts. Test: `InHostCancelTest` modes `executor`
  (a thread the plugin starts) and `pool` (a pool thread that inherits nothing): killed within the
  bound and read by the step's `ChildPeak`.
- **A real Checkstyle cancelled through jkd.** `TestJavaLintCancel` (e2e): a rule set whose one
  line check backtracks for hours, Ctrl-C on `jk build` while Checkstyle runs; the tool is gone
  within 10 s, the next build (the rule set fixed) runs its Checkstyle at once, in the same pack
  host.
- **The settle is atomic with a compile's start.** The check that no compile or other tool run is
  in flight and the collection (and the dropping of the compiler's resident state, for a test
  run's settle and `worker/trim`) hold one lock that a tool run takes to count itself in
  (`HostSettle.begin`), so no compile starts between them; a compile that arrives during a
  collection waits for it, as the collection's stop-the-world pause held it anyway. A plugin step's
  settle (at its start, or when the last compile ends beside it) never runs during a test run; the
  test run's own settle at its start is kept as measured (`e2e/BENCH.md`, "The JVM tree"). What the
  plugin step's collection buys alone was not measured: kept, now sound (a ticket). Test:
  `PackWorkerMainTest.aSettleIsAtomicWithACompileStartAndKeepsOutOfTestRuns`.

## 14. Branch `testwall`: a test step that ends with its last JVM (JK-0ZGFY, JK-6X2VP, JK-9S1PZ)

Status: built (2026-12-01). Measured on the second quiet box (`e2e/BENCH.md`, "Branch `testwall`").

- **The results reach jkd while the suite runs.** A test action's cases were written to its report
  only after its last JVM ended (a split rerun or a heap retry may drop or replace them), and jkd
  read, journaled and sent them after that: on guava 864,000 cases of guava-tests' JVM, 44 s at
  half a core, paced by the client (`-O jsonl` prints every case; the job holds an emitter while an
  attached stream is behind), then 8 s of settling. A class whose every case passed or was
  skipped is final once its container ends: only failed classes run again apart, only what a JVM
  held when it ran out of heap runs again, and a selection of methods (which a heap retry runs
  whole) publishes nothing early. Such a class's cases and containers go to a second report, the
  test action's `test-live` output (`<results>.live.jsonl`, `jk:jsonl`), as it ends, read back
  from the spool by offset (holding them in memory ran guava's host out of heap on guava-testlib's
  classes of 100,000 cases); the results file keeps the rest. jkd now follows every action's
  `jk:jsonl` file reports while it runs, not only an exec action's (`internal/pack`
  `runWorker`), and does not read them again at the end; a cache hit replays both reports, the
  live one first. A worker that dies and runs again leaves out the outermost containers its report
  already named, as it leaves out what passed under the key before (their cases are in the
  ledger for the record's hits). guava's step ends 9 s after its last JVM (was 50 s).
- **A cold split counts every test root's Java sources.** With no recorded walls a suite is split one JVM per 40
  test sources (at most two); the count read `src/test/java` alone, and guava-tests, whose 600
  classes are all in its `extra-src` `test`, ran in one JVM for 497 s while six of seven cores
  idled. The count is now the Java sources under every language's test root and every `[java.test]
  extra-src` entry (Kotlin, Groovy and Scala sources are not counted, as before).
- **A split's list of JUnit 3 and 4 classes is the root's class files.** A split suite is listed
  in a JVM of its own before its pull JVMs start; for the Vintage engine that listing discovered
  every class, which builds its runner and runs every `suite()`: 66 s of guava-tests before its
  first test, and the plan's class containers include the classes a `suite()` built its tests
  from (guava's `@Ignore`d `*Tester` classes, from guava-testlib), which, queued as classes,
  ran on their own and reported 1,032 cases skipped that Maven never runs. The Vintage part of the
  list is now the root's top-level classes (nested ones when the build keeps them) the class
  filter admits and whose bytes say JUnit 3 or 4, each loaded once without initialising it so a
  class the loader cannot produce still fails the list (`VintageNames`,
  `DiscoveryFailures.loading`); a tag expression or a selection of methods is listed by a
  discovery as before. A class listed that holds no Vintage test runs nothing.
- **A split suite's further JVMs wait for the other suites' JVMs.** Its first JVM runs beside the
  other suites' as before; the rest start once no other suite of the host runs a test JVM
  (`TestJvmGate`), said as `java:test-jvms`. guava's two modules split at once held three JVMs of
  their own `-Xmx1536M` (6.1 GiB; Maven, one fork at a time, 4.5) and slowed guava-testlib's JVM
  from 172 to 226 s on 7 cores.
- **Classes kept together run beside the others.** Section 12's remembered classes ran after the
  split's other JVMs, alone: about 4 s of assertj's wall where it splits. They now run together in
  one JVM of their own (the last worker id) beside the others, one after another, so they no longer
  overlap each other; one that fails even so and passes alone is remembered `apart` and from then on
  runs after the others with no other JVM of the suite running. A class that raced with a partner
  the memo does not name (it won the first race) races again beside it, costs one more rerun, and
  is then kept apart.

Not changed, each measured:

- **guava-tests' JVM against Surefire's** (one JVM: 497 s on JDK 17, 461 s on JDK 21, Surefire
  382 s on JDK 21). jk runs guava's tests on 17, the import's reading of Surefire's
  `jdkToolchain` `${java.specification.version}`; Maven reads it as the JDK it runs on (21 in the
  scoreboard): 36 s of the gap. The rest is the runner: JFR on that JVM (one run) put 18% of its
  samples in discovery, a third of that the suites' own `suite()` methods, which Surefire pays as
  well, two thirds the Platform's and the Vintage engine's descriptors and plan, and 7% in jk's
  listener. Running JUnit 3 and 4 classes through JUnit 4's own runner, with Vintage's unique ids
  rebuilt exactly, is the remaining lever (a ticket).
- **assertj's critical path.** assertj-core's test compile, 30.7–34.3 s in the full run of 13
  members, is 14–18 s alone, 14–17 s beside assertj-core-kotlin's compile and 18–20 s beside
  assertj-core-tests' (same home, warm host, two rounds each): the Kotlin compile is not the cause;
  the other members' compiles and test JVMs in the first 20 s on 7 cores and a cold host are. It
  starts at the plan's start already. assertj-core's test runs in one JVM (the share of 7 cores
  over 13 suites); a share that counted only large suites split it in two and changed nothing
  (each JVM took as long as the one: the per-class pull round trips and each JVM's own JIT doubled
  the cases' time) and kept assertj-core-tests waiting for slots in the second run, so it was not
  kept.

## 15. Branch `hostmem`: the host's floor at rest and the spread of its cold peak (JK-R89G5, JK-DD7FJ)

Status: built (2026-12-01, worker S64). Measured on the 24-thread workstation (30 GiB, shared with
other workers; every self-host run started below load 3), Temurin 25.0.4.1; `e2e/BENCH.md`,
"Branch `hostmem`". Before is main `57475f43` with the diagnostic switch only (its launch is
main's), after this branch.

**Seeing it.** Neither `JK_PACK_JAVAC_JVM_ARGS` (the split's compiler) nor `JAVA_TOOL_OPTIONS`
(jkd's minimal environment drops it) reached the one host JVM. A pack's `pack.json` now names a
variable of jkd's environment whose words join the host's launch (`host.argsEnv`, before
`host.argsBefore`); the Java pack's is `JK_PACK_HOST_JVM_ARGS`, after its own flags so a flag given
there wins. It keys nothing. `TestJavaHostMemory` (`JK_E2E_HOSTMEM=1`) and the self-host test with
`JK_E2E_HOSTMEM_OUT` write Native Memory Tracking, the heap, metaspace, code cache, threads,
`smaps_rollup`, a live histogram, and on request a JFR old-object dump or a heap dump.

**What the floor was** (NMT, committed; the host at rest 45 s after a small build, before):
heap 64 MiB (13–16 used: `-Xms64m` was also the floor), GC structures 52 (32 of them G1's
concurrent mark stack, `MarkStackSize` 4M entries), metaspace and class space 43, code 18–20,
the CDS archive 14 (file-backed), symbols 7, the rest a few MiB each: 204–210 MiB resident. After a
self-host cold build, 10 s later: heap 486 committed with **331 MiB live**, code 100–107,
metaspace 73–77, GC 66, malloc 80 (and some 140 MiB of freed malloc not yet trimmed): 892–927 MiB.

**What was live after a build.** A heap dump walked from its roots (and JFR's old-object samples)
found every compile of the build reachable: 1,011 compilation units, 280,000 graph references,
javac's trees and symbols, through Error Prone's per-compile caches (`VisitorState`'s memoized
suppliers in static fields of checks such as NullAway's), which hold a javac type of their compile
in a `SoftReference`. HotSpot keeps a soft reference for `SoftRefLRUPolicyMSPerMB` (a second) per
free MiB of the heap's maximum since it was last read: with a 3.8 GiB maximum and 0.3 used, about
an hour. The build's own collection kept them; the next build's compiles replaced the caches,
which is why the live heap fell to 64–74 MiB only after the next build. Idle file managers also
held their last compile's log (its end-position tables are keyed by trees) and path memo, and an
idle Lombok loader its field-augment maps (weak maps whose values point at their keys).

**The spread of the cold peak.** Ten runs of main on one tip: 1,935–2,402 MiB, median 2,023. The
GC logs explain it: the host's live heap stays 250–550 MiB, but G1 grew the heap to 1,316–1,884
MiB, and the runs with the highest tree peaks are those with the largest heap (2,402 and 2,357 MiB
with 1,768 and 1,824 MiB of heap). JDK 25's G1 expands when collection pauses take more than its
threshold, which is scaled down to 1 % while the heap is small against its maximum, and with 24
compiles allocating at once that is crossed or not depending on where the collections fall against
the allocation bursts. `SoftMaxHeapSize` is not used by G1 in JDK 25 (only by ZGC and
Shenandoah). The host's memory then comes back at the build's end: jkd's trim (`trimProcess`, the
pool's last action) runs a full collection, and G1 returns the regions within 1–3 s.

**The 2.5 GiB that stayed through the no-op and the body edit.** Not reproduced in more than 50 self-host runs of the day. What
the code allowed: a run whose pool still had actions that neither ran nor came from the cache (a
step skipped after a failure, a cancelled job) never reached its pool's last action, so no trim
was sent at its end; the host kept its grown heap until the idle trim (5 s) or G1's periodic
collection (30 s), and a no-op 0.1 s and a body edit 3.5 s later both read it. A run now trims
every process it used when it ends (`Executor.Done`). The no-op right after a normal cold build
still reads 1.2–1.9 GiB in the host: the trim's collection is done, G1's uncommit is not yet.

**What changed.**
- Flags of the host (and the split's compiler, which share them): `-XX:InitialHeapSize=64m
  -XX:MinHeapSize=16m` (was `-Xms64m`): the heap may shrink below its start at rest;
  `-XX:MarkStackSize=512K` (4 MiB, growing on overflow, was 32); `-XX:SoftRefLRUPolicyMSPerMB=1`.
  `-XX:GCTimeRatio=4` (G1 grows the heap only when collecting costs a fifth of the time) was in the
  branch and is out again after the rebase's measurement (below): G1's own ratio, 12.
- A returned file manager is detached from its compile's context (`ReusedJavacFileManager`).
- The idle compiler closes its idle processor loaders 25 s after its trim and collects
  (`PH/CompilerSettle`): an edit within that window compiles on the warm loaders. When memory is
  wanted they close at once (`worker/trim` with `memoryWanted`, `PH/HostSettle.giveBack`): jkd
  sends it before an execution starts processes the budget is short for (their lease waited, was
  clamped or overbooked, or the ledger would pass the budget at their ceiling), to a busy host the
  ledger asks to yield, and to every worker under memory pressure (each at most every 30 s);
  `TestJavaHostClosesIdleLoadersWhenATestRunsJVMsAreShortOfMemory` (1 GiB against a roomy budget).
- Guards: the flags in the compiler's argv (`PackWorkerMainTest`); the host's flags at runtime and
  its heap below its first size within 45 s of a small build (`TestJavaHostGivesHeapBack`); the
  idle loader gone after the settle (`TestJavaHostClosesIdleProcessorLoaders`); a returned file
  manager keeps no tree of its compile (`ReusedJavacFileManagerTest`); a run that skipped a pool's
  actions trims it at its end (`TestPoolWithSkippedActionsIsTrimmedWhenTheRunEnds`). The two e2e
  guards and the trim test were run against main's code and failed there.

**Inside branch `exactness`'s settle lock** (rebased onto main `5bb124dd`). What the branch added
that gives memory back takes `PH/HostSettle`'s `SETTLE`, the lock a compile or tool run takes to
count itself in, and now a test run or plugin step too: the idle compiler's settle closes its
loaders and collects only under it, with nothing running in the JVM (no compile or tool run, no
test run, no plugin step) and the compiler untouched since its trim (`HostSettle.ifNothingRuns`).
`worker/trim` drops the compiler's resident state only when no compile or tool run of any pool is
in flight (main checked the trimmed worker's own count, so the `junit` worker's trim could drop it
under a `javac` compile). The trim `Executor.Done` sends says so (`worker/trim`'s `runEnded`): the
host then neither drops nor collects while anything else runs in it, another job's test run
included; an idle trim's wire and behaviour are main's. Guards: `PackWorkerMainTest`
(`theIdleSettleRunsOnlyWhenNothingRuns`: refused with a compile, a test run or a plugin step in
flight; a test run that starts meanwhile waits for it) and the skipped-actions trim test (the
trim carries `runEnded`).

**Measured** (single-tip runs alternated with before; `e2e/BENCH.md`, "Branch `hostmem`"):
- At rest after a small build 199–203 → 158–162 MiB (heap 64 → 24 committed, GC 52 → 22); 10 s
  after jk's cold build 892–927 → 495 MiB (heap 486/331 live → 106/66); the settled no-op's host
  835–1,068 → 432–643 MiB. The rest of the floor is the warm compiler's code cache (97–107 MiB
  after a cold build), metaspace (64–77) and malloc (75–86).
- jk's cold tree peak: before, ten runs 1,935/2,023/2,402 (min/median/max) and 2,023–2,454 in the
  alternated session; after, eight runs 1,513/1,721/1,937. The spread narrows from 470–430 MiB to
  420 and the median falls 300–480 MiB; the soft-reference flag alone is level on the peak (three
  runs without it: 1,538–1,630).
- Walls: the cold build is 0.4 s slower (median 37.1 against 36.7 s over every run of the day; more
  young collections, each stopping 24 compiling threads; `GCTimeRatio=7` cost the same and kept
  less of the peak); the ABI edit (10.07 against 10.25–10.39 s), the body edit (0.42 against 0.42)
  and the body edit after the idle-out (1.34–1.37 against 1.30–1.44) are level.
- Real projects, build only, single runs: commons-io 1,420 → 1,498 MiB against Maven's 1,537 on
  this 24-thread box, commons-text 1,178 → 1,099 against 1,042, Quarkus 687 → 671 against 697; the
  host at those peaks is busy (272–358 MiB), not at rest: the floor is not what decides them here.

**After the rebase: the wall kept, most of the peak given back** (`e2e/BENCH.md`, "Branch
`hostmem`", the last part; six alternated rounds against main `5bb124dd`, CPU from each run's
cgroup). With `GCTimeRatio=4` the cold tree peak was 492 MiB lower than main's (paired median) but
the cold build 1.7 s slower (0.5 s in the quiet rounds) and 3 % more CPU; with G1's own ratio the
peak is 89 MiB lower, the host after the build and at the settled no-op 849 → 490 MiB, the cold
wall level (37.93 against 37.95 s in the quiet rounds) and CPU +1 %. `ParallelGCThreads=16`
beside `GCTimeRatio=4` kept the peak (−455) and the quiet wall (37.60) for 5–6 % more CPU, and a
fixed count oversubscribes a small runner: not taken.

**Not done, each a ticket:** GC threads scaled with the cores during a build (a launch
substitution for the processor count, then `GCTimeRatio=4` with more threads measured on a small
runner and here); an AOT cache of the host's own classes (JDK 25 `-XX:AOTCache`; the
start after an idle-out is 1.33–1.44 s for a body edit; the launch needs a path that exists only
after a training run, which `pack.json`'s fixed argv cannot say yet); a heap ceiling from the
host's remembered peak (G1 ignores `SoftMaxHeapSize` until JDK 26; a hard `-Xmx` below the lease
risks an out-of-memory retry); the code cache (100 MiB after a cold build, the warm compiler's).

## 16. Branch `heapnotes`: a test JVM's heap learned, and the width of a fresh-JVM-per-class suite (JK-RM596)

Status: built (2026-12-02, worker S86). Section 11 left every test JVM whose heap the pack plans
on the first heap (a quarter of jkd's budget, at most 2 GiB) on every run; section 14 left a suite
of a fresh JVM per class (`[java.test] classes-per-jvm`) at half the cores at once.

**What the Java-only jk did** (section 1, read again in jk-java's `LearnedHeaps`,
`JUnitLauncher`, `WorkerGc`): per (project, module, kind, JDK feature) the last ten heap peaks, a peak being the
largest occupancy before a collection in the JVM's `-Xlog:gc` file (or resident less 96 MiB); the
next heap `max(peaks) × 1.3` (× 1.5 on CI), whole 64 MiB, at least 256 MiB, at most a quarter of RAM;
the first heap `min(budget / 4, 2 GiB)`; a run that ran out wrote the heap that ran out as a peak;
the ladder h, 2h, 4h, 8h, giving up with the bound it met; a suite's own `-Xmx` never touched. No
growth prediction for tests (only native-image), no invalidation beyond the window and the JDK in
the key. Measured on commons-collections (the second quiet box): its first run's two test JVMs at
`-Xmx2048m`, its second run's four at `-Xmx1344m` (one heap for the whole suite: the heaviest JVM's
peak × 1.3), test peaks 2,221 and 2,878 MiB.

**What is remembered, and where** (language-neutral, `internal/pack/learn.go`, the journal's
`memory.json`). A worker execution's result says what one of the processes it started needed of the
memory the worker sizes them by (`ExecuteResult.childDemandBytes`, the worker's own measure); the
action says what that grows with (`cost.childSize`, the pack's unit) and what it holds under
(`cost.childBasis`, the pack's words). jkd keeps them in the children's sample it already wrote
(`<pack>/<pool>/children/<action id>`: `demand`, `size`, and `basis`, a 12-hex digest), ten samples,
30 days, and hands the next execution `ExecuteParams.childDemandBytes`: the largest demand of the
samples under the same basis, each grown by `size_now / size_then` when this run is larger (at most
× 2: a run more than twice the size of a sample does not use it), a smaller run keeping it. Another
basis, or nothing usable, hands back nothing and the worker sizes its processes its first way. The
headroom is the pack's: it knows its runtime's collector. Nothing else of the lease changes (the
ceiling, the reservation from the remembered resident peak, the raised ceiling of a climb).

**The Java pack's hook.**
- *The measure* (`test-runner` `HeapWatch`): each test JVM listens to its collectors' notifications
  and says, with its resident peak as it ends, the most its heap pools held when a collection
  started (`heapBytes`, the old jk's measure, read in-process instead of from a log file), the most
  a collection left (`liveBytes`) and the most committed (`committedBytes`). The fullest, not the
  live set: a ceiling above everything the heap ever held cannot run the same work out of memory,
  and the live set leaves out the young generation the collector used (commons-collections'
  heaviest JVM: 822 MiB at its fullest, 524 MiB live, 842 MiB committed under a 2 GiB ceiling) and
  any short-lived large allocation. The pack keeps the largest over the suite's JVMs.
- *The key*: the test action (member, launch suffix: the suite or selection), under the basis "jdk
  <feature> jvm <the suite's JVM arguments> per-jvm <classes-per-jvm>". A note is dropped (not
  handed back) when the tests' JDK line, any JVM argument or the per-JVM class count changes, when
  the suite more than doubled its test sources, after ten newer runs, or after 30 days.
- *The heap* (`TestHeaps`): with a demand, `-Xmx` is 1.3 times it (the old jk's headroom: the
  fullest already holds the young generation), whole 64 MiB, at least 256 MiB, at most a quarter of
  RAM, above the first heap when the demand says so; the larger of that and the rung a climb past
  the first heap ended on (`childBytes` leased above the plan, as before). Said once per run, info
  `java:test-heap` ("the test JVMs start at 256 MiB of heap: 130 % of the 61 MiB an earlier run's held
  at most"). `-Xms64m`, the soft maximum and the footprint flags as before.
- *Growth*: `childSize` is the suite's Java test sources (every test root and `extra-src`), counted
  on every plan now (it was counted only for a cold split).
- *The ladder*: unchanged (`CaseRun.climb`: twice the heap, three times, a quarter of RAM; only what
  ran out runs again; the error names every heap tried and the bound). After a climb the demand
  said is at least the rung that sufficed less the headroom, so the next run starts on that rung
  (`TestHeaps.demand`), and the window keeps it for ten runs. The climb now counts what jkd already
  leased the suite (`childBytes`) as held, so a climb from a learned heap below the plan's asks jkd
  for nothing and is not remembered as a raised ceiling. A JVM the kernel killed is not a heap
  exhaustion and is not climbed, as before.
- *A suite's own `-Xmx`*: left alone; no demand is said or remembered for it (`childSize` and
  `childBasis` are not declared).

**The width of a fresh-JVM-per-class suite** (`TestJvms.perClassWidth`, recorded as the suite's
split after each run, read as a count by the next plan). One JVM more only while it shortens the
predicted wall by at least half a second per MiB it is expected to hold (its own heap and 160 MiB,
at most 512; 256 MiB for a heap the pack plans), the work being each recorded class's wall and
0.7 s to start and end its JVM, and never past the slowest class; cold, the cold split's two;
`[test] workers` now pins it too. commons-io (248 classes, 152 s of class walls, the slowest 35 s,
`-Xmx25M`): two at once on 7 cores and on 24, where it was three and twelve. Suites whose JVMs run
many classes keep the walls split of section 8 (commons-collections splits to four on its second
run and is three times faster than Maven for it).

**Measured** (`e2e/BENCH.md`, "Branch `heapnotes`": the second quiet box, three alternated pairs of six
rows, first and second run on one home, CPU from each step's process tree; the box's neighbour
inflated some rounds, marked there). Where the learning shows, on the second run, against main:
jackson-core 2,043–2,429 → 1,861–2,009 MiB (Maven 2,253), commons-collections 1,900–2,061 → 1,800–
1,832 (Maven 1,650, the Java-only jk 2,878), assertj 2,349–2,481 → 2,289–2,304 (Maven 2,039), at
equal walls and CPU. The width: commons-io 684–762 → 573–617 MiB on its first run and 822–1,169 →
580–611 on its second (Maven 579), CPU 834 → 722–729 s and 1,129–1,287 → 781–796 s; its wall 173 →
189 s on the quiet first-run pair (the cost of the third JVM's 16 s; 180 against 176–192 s on the
second), Maven 317 s. First runs of the other rows are unchanged within the spread (no note yet);
commons-lang (its own `-Xmx1G`) and guava (its own `-Xmx1536M`) unchanged by design.

**Still losing, and why.** Against Maven's test peak: gson (968–1,123 against 534 MiB: the host
compiling the tests and three test JVMs where Maven's run stops at test-jpms), assertj (2.3 GiB
against 2.0: assertj-core-tests' one JVM at 1.25 GiB resident for 1.05 GiB at its fullest is as
large as Maven's fork; the host 0.5–0.7 GiB beside it), commons-collections' second run (1.8 against
1.65 GiB: four JVMs where Maven runs one, three times faster), commons-lang (2.1–2.2 against 2.1 GiB
at half Maven's wall, the suite's own heaps). The heap note cannot reach those: what is left is the
JVM count of a reused split, a light JVM's own memory (130 MiB beside its heap), and the host.
jk's own suite through jkd (`TestRuntimeHostsJkd`): its test JVMs' peak sum 783 → 665 MiB on the
taught run (the largest 640 → 353 MiB), the tree 2,422 → 2,268 MiB, wall and CPU level. guava level
over three pairs. A loss not attributed: jackson-core's first run 40–210 MiB over main's in three
pairs. Not measured: the 24-core workstation's commons-io (the rule's two JVMs are a unit test
there).

## 17. Branch `test-heap`: what holds a test step's peak over the own tool's (JK-47RXW, JK-EGXNS)

Status: built (2026-12-03, worker w-heap). The session series' test steps over Maven's (petclinic
1.55 against 1.01 GiB, commons-io 1.27 against 0.88, gson 1.09 against 0.52, guava 1.67 against 1.15
on the second quiet box) were read again on main `b49764b9` as process trees (the session series now
traces each step, `JK_E2E_SCOREBOARD_TRACE=1`, and the pack host's heap and native memory were
sampled with `jcmd` beside it; `e2e/BENCH.md`, "Branch `test-heap`").

**No row is the learned heap.** commons-io's suite sets its own `-Xmx25M` and guava's its own
`-Xmx1536M`: nothing is learned for either (section 16). gson's and petclinic's test JVMs start on
the learned heap's floor, 256 MiB (130 % of 34-67 MiB and of 123 MiB), every run the same: the 130 %
rule does not ratchet them up. What holds each peak:

- **commons-io, `body-edit-test`: the imported lint beside the tests.** `jk test` is the build with
  tests, so a body edit reruns Checkstyle, PMD and SpotBugs, and the three ran at once beside the
  test JVMs: 1.1-1.3 GiB of tool JVMs (SpotBugs 604 MiB at most) over the host (416) and the test
  JVMs (324), 1,878 MiB against Maven's 1,438, whose `test` runs no lint. The `test` and
  `test-again` steps (no lint) peak 764-825 against Maven's 833-920.
- **gson, `test`: the host compiling six test modules.** The session's `jk build -S` compiles no
  tests and Maven's `package` does, so jk's first `test` compiles them, six at once in the host,
  beside the first suites' JVMs: the host 854-950 MiB resident (heap 520 committed, 180-450 used;
  metaspace and class space 142, code 88, GC 34, compiler arenas 20-60, about 100 not tracked), the
  test JVMs 130-190 MiB each. 1,292-1,448 against Maven's 855 on the workstation, 961 against 533 on
  a 7-CPU, 20 GiB cgroup (Maven's surefire fork takes a quarter of RAM as its heap ceiling, so its
  peak follows the machine). `body-edit-test` (nothing to compile but the edit) is under Maven's.
- **petclinic: not over any more.** 1,048-1,135 against 1,124 (`test`), 1,181-1,415 against 1,259
  (`body-edit-test`) on the workstation, 1,038 against 1,114 on the 7-CPU cgroup: the quiet box's
  1.55 GiB was its Checkstyle and test JVMs before the later branches. One Spring test JVM at
  256 MiB of heap is 620-760 MiB resident (metaspace, code, threads), as large as Maven's fork.

**Changed: check steps one at a time beside tests.** An action's cost may name locks
(`protocol.Cost.Locks`, the scheduler's named mutexes, not keyed). The Java pack's check steps take
`java:check-beside-tests` where the verb also runs the member's tests (`PH/CheckBesideTests`):
the tools run in turn while the suite runs, off the critical path; `jk guard` runs them
together, where they are the critical path (section 13). Since branch `lint-guard` (JK-42FVY) the
lint steps run only where the verb judges the code (`jk guard`, `jk test -g`) unless the table
writes `run-on = "build"`, so the lock applies under `jk test -g`, and under `jk test` and `jk build`
only with that key; the commons-io pair below was measured when `jk test` linted. Measured, three alternated pairs on commons-io (`e2e/BENCH.md`): `body-edit-test` 1,885-1,947 →
1,298-1,323 MiB (Maven 1,438) at 125.9-127.4 → 126.7-127.7 s (0.4 s on average, inside the base
runs' spread), CPU and counts equal; petclinic (one check step) within its spread.

**Tried and not kept.** The host at `-XX:GCTimeRatio=4`: gson's `test` peak 1,292-1,368 → 1,216-1,234
MiB at equal walls (three pairs), but on jk's tree it cost 0.5-1.7 s of cold wall (branch `hostmem`,
the comment in `PackHostMain.javacArgv`); not changed. The serial collector for test JVMs
(`JAVA_TOOL_OPTIONS`, two runs): 10-30 MiB less per small JVM, gson's `test` peak unchanged (the host
holds it); not changed.

**Left.** gson's `test` is the host's compile of the tests (which verb compiles tests is a product
decision: Maven's `package` does, `jk build -S` does not); lint runs under `jk guard` (JK-42FVY,
decided 2026-12-03), so `body-edit-test` under `jk test` no longer runs it at all.

## 18. Branch `sched-chain`: the critical chain keeps headroom (JK-V11NE)

Status: built (2026-12-04, worker w-sched). Slots are what the scheduler grants; cores are what a
step uses. A compile in the pack host or a Kotlin worker keeps two or more cores busy (JIT, collector,
the compiler) on one slot, and a test JVM as many on its two, so a full set of slots oversubscribes
the cores, and the step on the job's longest chain runs as slowly as the rest. On assertj that was
assertj-core's test compile: 30–31 s in the build, 18.5–19.1 s alone (the second quiet box), followed
by its 20 s test JVM (`e2e/BENCH.md`, "Branch `sched-chain`").

**Chain order** (`internal/sched/chain.go`). A job's ready nodes were admitted by weighted height,
and every Java action weighed 1, so heights counted nodes. A job may now carry a price model
(`sched.Job.Price`); the pipeline passes the remembered walls of the runs of each step that did the
work (`runOrder`, beside the ETA's model, which counts cache hits). Heights are then milliseconds:
a known node costs its median wall, an unknown one its weight times its kind's median rate (else every
kind's). A model that knows no node, with no weight declared, orders exactly as before. The Java pack
declares `cost.weight` for its compiles and suites (`PH/Weights`: 4 ms per source), so a first build
knows which chain is long.

**Headroom** (`Scheduler.leadOver`, `fitsBeside`; `Config.Headroom`, jkd: half its slots). A job's
*lead* is its running or ready node with the longest remaining chain, if that chain is at least twice
a waiting node's. While it has one, that node may take only what leaves `Headroom` slots free (at most
all but the lead's own and one), provided the job's work off the lead's chain (estimated slot-time of
what has not settled) fits in the remaining slots within the lead's chain: otherwise the off-chain work
is the longer part and takes everything, as before. A lead that ends keeps its headroom for the next
step of its chain through that step's cache check (`Scheduler.ready`/`settled`), so the test does not
wait for slots its compile just freed. Nothing waits longer than the lead runs; jobs share the budget
as before. Tests: `internal/sched/chain_test.go` (chain-first order, no history ordered as weights, an
unknown step priced by its kind's rate, off-chain steps beside the chain, the headroom, none without
estimates, none when off-chain work is the longer part, one slot always left, the handoff through the
check); `packs/java` `TestJavaActionsWeighTheirSources`.

**Memory.** The headroom bounds what overlaps: on jk's own tree (24 slots, a first build ordered by
the pack's weights) the host runs at most 12–13 compiles at once where main runs 17, and the host's
cold peak, which comes as `shared/core`'s compile starts after that burst, is level or lower (seven
alternated pairs rebased on 5e21c5f9: tree peak 2,089 → 2,030 MiB median; `e2e/BENCH.md`). The
~200 MiB rise first recorded (two runs against three) did not recur; no lease change was needed.

**Left.** Charging a step by the cores it keeps busy (a remembered CPU-per-wall per step, as memory is
remembered) would let the headroom follow the lead's real width rather than half the slots. Batching a
pull JVM's classes per `RUN` (section 14's split) takes about 3 ms a class but not the listing JVM nor
the apart run; tickets in the branch's report.

## 19. Branch `oom-shape`: how a test JVM's death by memory is read (JK-PW64Q)

**The fault.** CI run 47423121881 (`java pack (ubuntu)`, 4 vCPUs): `TestJavaTestHeapIsLearned`'s third
run holds 320 MiB in a static field on the learned 256 MiB heap and should climb once to 512 MiB.
The step failed instead: "the test JVM exited 1: | Exception: java.lang.OutOfMemoryError thrown from
the UncaughtExceptionHandler in thread "jk-test-runner" | *** java.lang.instrument ASSERTION FAILED
***: "!errorOutstanding" with message can't create name string … JPLISAgent.c line: 838". The ladder
(`CaseRun.climb`) read exactly one signal, the heap mark: a file HotSpot's `-XX:OnOutOfMemoryError=
touch …/oom-%p` leaves. There was none, and none of the others was read:

- *The mark.* HotSpot runs the command from `report_java_out_of_memory` (`utilities/debug.cpp`), once
  per JVM, and first prints on stdout `#`, `# java.lang.OutOfMemoryError: <what>`, `# -XX:OnOutOfMemoryError=
  …` and `#   Executing /bin/sh -c "touch …"`. The step's message keeps a JVM's last eight lines outside
  the protocol, stdout and stderr together; it held three, none of them the report. So HotSpot never
  ran the command in that JVM: no allocation it failed went through the reporting path. On JDK 25 the
  paths that fail without reporting are allocations inside an `InternalOOMEMark`
  (`memAllocator.cpp:123`): a deoptimisation reallocating scalar-replaced objects, and a C2 compile
  request's constant and signature-class loading (`compileBroker.cpp:1427`), whose class loads run the
  agent's `ClassFileLoadHook`; the JPLIS assertion ("can't create name string") is that hook failing
  to allocate. Which allocation killed the CI JVM without a report is not proven: 80 local runs of the
  test at 2–4 loaded CPUs (below) never died unmarked, and every experiment that exhausted the heap
  outside such a scope reported (below).
- *The exit code.* Not read for test JVMs (1 here: the `java` launcher's for an uncaught error in
  `main`; 70 when the runner's own catch prints; 3 under a suite's `ExitOnOutOfMemoryError`).
- *The words.* Not read: the pack matched no test-JVM text. The words were there: HotSpot's own line
  for an error the uncaught-exception handler itself could not print, with no message (the starved
  shape: the test kept the heap full, so neither the runner's header nor the stack trace could be
  allocated).
- *The runner's report.* The runner's catch prints `jk-test-runner: java.lang.OutOfMemoryError: …` when
  it can; starved, it could not, and the pack did not read it either.

**Experiments on JDK 25.0.4** (a 64 MiB JVM, `-XX:OnOutOfMemoryError=touch`, the test JVMs' collector
flags): a heap filled in `main` or in a thread, then `main` dying of it, gives exactly the CI's starved
line and is marked, with the report; Metaspace (`-XX:MaxMetaspaceSize`) and an array over the VM's
limit are marked too, with "Metaspace" and "Requested array size exceeds VM limit" in the report, and a
larger heap cures neither; direct buffer memory (`Bits.reserveMemory`, Java code) is not marked;
`ExitOnOutOfMemoryError` and `CrashOnOutOfMemoryError` are marked and add "Terminating due to …"
(exit 3) and "Aborting due to …"; ParallelGC's heap is marked as G1's.

**The reading** (`PH/TestJvmEnd`, fed every line a test JVM prints outside the protocol by the pumps,
per JVM). What ran out, in order: the message of the OutOfMemoryError the JVM died of, read only from
the JVM's own death lines at a line's start (`Exception in thread "…" java.lang.OutOfMemoryError…`,
HotSpot's starved `Exception: java.lang.OutOfMemoryError thrown from the UncaughtExceptionHandler…`,
`Terminating due to …`, `Aborting due to …`, the runner's `jk-test-runner: java.lang.OutOfMemoryError…`),
so a test printing an error it caught is no death; else what HotSpot's report named; else the heap when
the JVM marked or died of an OutOfMemoryError it could not name (a heap too full to print: Metaspace
and the array limit are always reported, and direct memory and threads leave the heap room to print
their message). "Java heap space" (with "… failed reallocation of scalar replaced objects"), "GC
overhead limit exceeded" and the runner's own "the tests' thread ended before its tests did" are the
heap. The death's message wins over the report because the report names only the first exhaustion
the VM threw, which a test may have provoked and caught. The heap climbs as before; a climb read
from words alone says so ("… running it again at 512 MiB (it left no heap mark: read from its last
words)"). Metaspace, direct buffer memory, native threads, the array limit and any other words are
not climbed: an error `java:test-memory` names what ran out and the flag that raises it ("the test
JVM ran out of Metaspace (more heap does not cure it: raise -XX:MaxMetaspaceSize in [java.test]
jvm-args)"). A JVM that printed nothing and left no mark (a kill) is not a memory death here, as
before (jkd's, JK-NMPPS). A JVM the idle watch killed is still a hang, never climbed.

**Tests.** `TestJvmEndTest` (pack-host: the CI's lines verbatim and the experiments'), and in
`packs/java`: `TestJavaTestHeapClimbsWithoutItsMark` (one JVM, and a JVM per class) reproduces the
CI's death every run, not by luck: the run's outputs, and the marks directory with them, sit under a
directory named `no;mark`, and HotSpot splits OnOutOfMemoryError's commands on `;`, so
`SuiteHeapRun.onOutOfMemory` gives the JVMs no mark flag at all (a real path: a workspace or output
directory with `;` or a quote never had a mark); 500 MiB
held on 384 MiB then dies with the CI's starved line and the JPLIS assertion. On main both fail (no
climb, the step fails); here both climb once to 768 MiB and pass. `TestJavaTestMemoryAHeapDoesNotCure`
(Metaspace, direct memory): on main the Metaspace suite climbed the heap ladder four times (384 MiB
to 3 GiB) and the direct one failed unnamed ("exited 70"); here each fails once, named. All skip
before doing any work under `-short`, without an assembled pack or without a JDK 25 (`setup`).

**Runs** (`TestJavaTestHeapIsLearned`, the workstation, the test pinned with `taskset` beside busy
loops on the same CPUs, other workers' load besides): main, 2 CPUs and 3 loops, 20 of 20 passed (load
5.7); this branch, 2 CPUs and 3 loops, 30 of 30 (load 5.4–6.0), and 4 CPUs and 4 loops, 30 of 30
(load 6.5–6.9). Every one of the 60 climbed once, 256 to 512 MiB, on its mark; none died unmarked,
so the CI's death did not recur here and the words were not needed (the test now logs run 3's
climb, and the JVM's whole output when the climb was read from words).

## 20. Branch `aimd`: a lease budget cut under memory pressure, measured and dropped (JK-6SH00, JK-WP3BG, JK-1TG12)

The question (the owner's): does cutting the lease budget multiplicatively under outside memory
pressure and recovering it additively (an AIMD loop) make builds better under contention, at no
cost on a quiet machine? The bar (JK-6SH00): contended median wall at least 15% lower or the
scenario's failures gone, no scenario worse; quiet within 2%, peak within noise, no new waits or
retries. **It does not clear it: dropped.** The rig and the measurements stay; the loop was built,
measured and reverted (commits `b8f30744`, `4fd9d84a`, reverted in `e15f7c86`).

**What jkd did before (main, unchanged).** The ledger's budget is fixed when jkd starts: RAM, or
the tightest enclosing cgroup `memory.max`, less max(2 GiB, 10%) (`pipeline.New`,
`proc.WorkersBudget`). Memory other processes hold is never charged against it. Pressure is PSI
(`proc.LivePressure`: this process's cgroup `memory.pressure`, else `/proc/pressure/memory`),
read at most every 5 s. `some avg10 >= 10%` is a warning, `full avg10 >= 10%` critical. Under a
warning idle workers and hosts idle a minute are shed; under critical pressure every idle one is,
and a new job waits at `MachineGate` (also while available memory is under 5%, at least 512 MiB)
for up to 2 minutes. Overbooking stops unless pressure is normal. A running job keeps being granted
leases up to the full budget. **And a worker or host is sized at launch to the machine's free
memory** (`pack/sizing.go:offerFor`: available less max(2 GiB, 10%)): that is a multiplicative cut
already, at launch, and it is what fails under contention (below).

**The rig** (`e2e/contention_bench_test.go`, `TestContention`). The whole test binary runs in one
scope, `systemd-run --user --scope -p MemoryMax=… -p MemorySwapMax=… -p OOMPolicy=continue`, so
jkd's budget, its available memory and its PSI are the scope's and nothing else on the machine is
squeezed (`OOMPolicy=continue`: by default systemd stops the whole scope at its first OOM kill).
jkd shares the scope with the test binary, so its containment is
`score-only (other processes share this cgroup)` and it reads the scope's `memory.pressure`.
A holder (the test binary re-run as `JK_E2E_HOLD_BYTES`) keeps N GiB of incompressible anonymous
memory from before the job to its end. Jobs: jk's Java tree cold `build -S`, assertj 3.27.6's
`test --continue` cold (20,504 cases), and both at once in one daemon. Each run starts from the same
state: jkd stopped, no action records or outputs, the journal as two teaching runs left it.
Recorded: success, wall, the jkd tree's peak, the scope's peak (`memory.peak`, reset per run),
OOM kills (`memory.events`), `core:memory-retry` lines, memory holds (`step-waiting` for
memory), give-ups, PSI stall seconds and the highest `avg10`, cuts. Alternated arms, the first arm
rotating from pair to pair. The workstation: 24 cores, 30 GiB, zram swap 8 GiB, other workers
beside (load 4–18 during the runs), every run under `/var/tmp/jkd-heavy.lock`.

**The loop that was measured** (`JK_LEASE_PRESSURE`, off by default). The bytes new leases are
granted from were multiplied by 0.75 on a warning and 0.5 on critical pressure, at most once per
10 s window, never under 25% nor the largest held lease. 5% came back every 5 s of normal
pressure. Ceilings, refusals and resizes kept the configured budget. A lease queued before a cut
was held to the cut room when it headed the line, so no wait outlived what was held; no
overbooking past a cut. The wait line and `jk daemon status` named the cut. Unit tests with a fake
pressure source and clock covered each of these; they went with the revert. A second setting,
`some=1,full=5`, cut at PSI avg10 of 1% and 5% instead of jkd's levels: the only tuning that
changed anything, since the factors matter only once a cut fires.

**Main's baseline** (the "off" arm; the same binary, switch off). A 6 GiB outside load in a 12 GiB
scope cost nothing (both jobs 51.6 vs 50.1 s quiet, PSI 0). The quiet peaks of the jkd tree: jk's
tree 1.8–2.2 GiB, assertj 2.8–3.5, both 4.0–4.6. What hurts main at 9 GiB beside the jobs:
- **The pack host launched small.** Quiet, `jk-java` starts at a remembered 4.0 GiB ceiling; with
  9 GiB held it starts at 1.0 GiB (sized to free memory), dies of `Java heap space` on the first
  large compile or test drive, and the steps it ran are rerun at 2.0 GiB
  (`core:memory-retry`; the raised ceiling is remembered). At 8 GiB the same at 1.8 GiB. This
  accounts for every memory retry in the matrices, and for the slow outliers (78.1, 67.0, 86.6 s
  against 45–56 s).
- **OOM kills at no measurable pressure.** With no swap the kernel killed test JVMs
  (`oom_score_adj` 800) while PSI `some avg10` read 0. With 3 GiB of zram swap the squeeze peaked
  at `some avg10` 1–8% (once 14%) with 0.4–0.7 s of stall per run: under jkd's 10% warning.
- Walls, both jobs: 44.1 → 50.7 s median at 9 GiB without swap (+15%), 46.1 → 60.4 with swap (+31%),
  45.5 → 56.2 in the tuning set (+24%). assertj alone and jk's tree alone: 0–15% slower.

**Run-to-run noise** (needed to read 2% or 15%). With the switch at jkd's levels, no cut fired in
any run, so its "on" arm ran main's code: those pairs measure noise. Medians of three differed by
up to 14.8% (both jobs quiet, 44.1 / 50.6 s) and single runs by up to 40% (a retry or not). The
2% quiet bar cannot be resolved on this shared machine with three or five pairs; the contended
failures come in one run of three to five.

**The table** (median of the pairs, range, n; "retries" is warnings in runs; holds, kills and cuts
summed over the runs; avg10 is the highest PSI `some avg10` seen, %):

| set | job | outside load | off | on | Δ median | retries off / on | OOM kills | memory holds | max avg10 | cuts |
|---|---|---|---|---|---|---|---|---|---|---|
| A: 12 GiB, no swap, jkd's levels | jk tree | quiet | 30.7 (30.5–32.7, 3) | 30.8 (30.6–31.6, 3) | +0.2% | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 | 0 |
| | | 9 GiB | 33.3 (32.3–34.2, 3) | 32.2 (32.1–32.3, 3) | −3.3% | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 | 0 |
| | assertj | quiet | 40.7 (38.1–41.9, 3) | 41.1 (38.0–43.0, 3) | +1.2% | 0 / 0 | 0 / 0 | 2 / 2 | 0 / 1 | 0 |
| | | 8 GiB | 42.1 (37.7–42.5, 3) | 38.5 (37.8–42.2, 3) | −8.7% | 0 / 0 | 0 / 0 | 2 / 1 | 0 / 0 | 0 |
| | | 9 GiB | 38.6 (38.3–39.0, 3) | 39.8 (37.5–40.0, 3) | +3.2% | 0 / 0 | 1 / 0 | 0 / 0 | 0 / 0 | 0 |
| | both | quiet | 44.1 (43.2–50.3, 3) | 50.6 (44.2–51.2, 3) | +14.8% | 0 / 0 | 0 / 0 | 1 / 2 | 0 / 0 | 0 |
| | | 8 GiB | 48.7 (45.3–67.0, 3) | 47.9 (44.8–67.2, 3) | −1.7% | 2 in 1 / 2 in 1 | 1 / 1 | 7 / 7 | 0 / 0 | 0 |
| | | 9 GiB | 50.7 (46.6–78.1, 3) | 47.9 (47.7–48.5, 3) | −5.5% | 4 in 1 / 0 | 2 / 0 | 4 / 0 | 0 / 0 | 0 |
| B: 10 GiB, 3 GiB zram swap, jkd's levels | jk tree | quiet | 31.7 (31.3–32.3, 3) | 30.8 (30.8–31.1, 3) | −2.7% | 0 / 0 | 0 / 0 | 0 / 0 | 0 / 0 | 0 |
| | | 9 GiB | 36.5 (36.0–37.2, 3) | 33.9 (33.5–35.3, 3) | −7.1% | 0 / 0 | 0 / 0 | 0 / 0 | 8 / 3 | 0 |
| | assertj | quiet | 41.0 (38.2–41.5, 3) | 42.2 (37.6–43.1, 3) | +2.9% | 0 / 0 | 0 / 0 | 6 / 6 | 0 / 1 | 0 |
| | | 8 GiB | 43.6 (39.4–44.0, 3) | 39.6 (38.7–41.9, 3) | −9.2% | 0 / 0 | 0 / 0 | 6 / 3 | 5 / 2 | 0 |
| | | 9 GiB | 41.9 (41.5–42.0, 3) | 41.8 (41.5–48.5, 3) | −0.3% | 0 / 2 in 1 | 0 / 3 | 0 / 0 | 3 / 4 | 0 |
| | both | quiet | 46.1 (44.4–49.3, 3) | 46.9 (43.7–50.2, 2) | +1.8% | 0 / 0 | 0 / 0 | 2 / 3 | 1 / 0 | 0 |
| | | 8 GiB | 48.5 (46.2–50.8, 2) | 50.4 (49.2–51.5, 2) | +3.8% | 0 / 0 | 0 / 0 | 3 / 3 | 3 / 3 | 0 |
| | | 9 GiB | 60.4 (59.7–61.1, 2) | 58.4 (58.3–58.5, 2) | −3.3% | 9 in 2 / 7 in 2 | 5 / 4 | 0 / 0 | 3 / 3 | 0 |
| C: as B, cut at some 1% / full 5% | assertj | quiet | 41.5 (36.9–41.9, 5) | 40.1 (37.4–41.8, 5) | −3.3% | 0 / 0 | 0 / 0 | 9 / 11 | 0 / 0 | 0 |
| | | 9 GiB | 44.0 (39.7–45.2, 5) | 40.8 (39.6–44.3, 5) | −7.2% | 0 / 0 | 1 / 0 | 15 / 16 | 14 / 3 | 14 |
| | both | quiet | 45.5 (42.7–50.2, 5) | 49.5 (43.9–49.9, 5) | +8.7% | 0 / 0 | 0 / 0 | 3 / 6 | 0 / 1 | 0 |
| | | 9 GiB | 56.2 (49.3–86.6, 5) | 51.9 (49.4–62.0, 5) | −7.6% | 3 in 1 / 0 | 0 / 0 | 10 / 22 | 3 / 6 | 15 |

(A's jk tree and assertj at 8 GiB, B's jk tree at 8 GiB: within 2% both ways, left out. Set B lost
its third pair of both jobs at 8 and 9 GiB, and one quiet run, to the harness's time limit; the
interrupted run is excluded. Every other run succeeded: assertj 20,504 cases passed, jk's tree
built.)

**Verdict, by the bar.**
- *At jkd's own levels the loop never acts:* 0 cuts in 51 runs. With no swap the kernel kills
  before PSI moves; with zram swap the squeeze that slows a build by 15–30% and costs retries
  reads 1–8% `some avg10`. Every off/on difference in sets A and B is noise.
- *Cutting at 1% / 5%* fires 2–4 times in each loaded run and never in a quiet one. Medians
  −7.2% (assertj) and −7.6% (both jobs): half the 15% asked, inside the noise measured above.
  The retries went from one run in five (3 retries) to none in five, which chance alone gives a
  third of the time at that rate. Memory holds doubled (10 → 22 for both jobs): the cut makes
  steps wait, a new wait the bar does not allow. The cuts come 12, 22 and 32 s into a 50 s job
  (a 10 s average read every 5 s), after most of a cold build's memory is taken.
- *Quiet:* no cut fires, so there is no mechanism for a cost; but 2% cannot be shown here.

**Why it cannot do much here.** What fails under outside load is a JVM sized too small at
launch, not too many leases at once: the cut lowers what is granted, and a host sized to free
memory still starts at 1.0 GiB. Leases that wait do not free the outside load's memory either.

**Outside CPU load, main at today's fixed slots** (JK-7WF2E, the cost only; `JK_E2E_CONTEND_BURN`:
busy threads in the same scope, 24 cores, slots `GOMAXPROCS` = 24; three rounds each, spreads under
1.5 s except jk's tree at 24 threads, 73.2–78.7 s):

| job | quiet | 12 busy threads | 24 busy threads |
|---|---|---|---|
| jk's tree, cold `build -S` | 30.1 s | 40.6 (+35%) | 74.2 (×2.47) |
| assertj, cold `test` | 41.6 s | 55.1 (+32%) | 88.8 (×2.13) |

Close to a fair share of the CPU: the job gets about half the machine beside 24 busy threads. Not
measured: whether fewer slots win any of it back (JK-7WF2E's hand-set slot counts need a knob jkd
does not have; `GOMAXPROCS` does not reach a spawned jkd), so the slot limiter (JK-BG5JS) stays
undecided.

**What would help instead (tickets to file).**
- *A host or worker is not launched below its remembered peak because free memory is short now*
  (`offerFor`): launch at the learned size and let it wait for room (the gate), or leave the
  ceiling and lower only the reservation; and an out-of-memory death of a host launched under its
  remembered size retries at that size, not twice the cut one. Measure on this rig: both jobs at
  9 GiB, retries and outliers.
- *In cgroup mode jkd reads the wrong pressure file* (read from the code, not run):
  `PlanContainment` moves jkd into `<own>/engine`, `ownCgroup` then names that group, and
  `readPressure` reads `<own>/engine/memory.pressure`: jkd's own stalls, not its workers'
  (`<own>/workers`) nor anything beside it. Shedding, the gate and overbooking go blind there;
  read `<own>/memory.pressure` (the group jkd governs). *Since (JK-5CYFN)*: `linuxPressure` takes
  the worst of the host's file, jkd's group's and those above it, and the workers' group's.

## 21. Branch `host-squeeze`: a host launched under what it is remembered to need (JK-91EC0)

The question: under outside memory load the Java pack host was sized to free memory at launch,
died of `Java heap space` and was rerun (section 20). Launch it at what it is remembered to need
instead, and retry from there, without slowing a quiet machine.

**Main, measured again first** (2026-12-06, `TestContention`, both jobs, 10 GiB scope with 3 GiB
of zram swap as set C, one arm, three rounds; the workstation's load 3–15 beside other workers):
quiet 49.5, 48.3, 44.8 s; 9 GiB held 89.5 (3 memory retries, 1 OOM kill), 58.7, 56.1 s. The loss
stood.

**Where it went, from jkd's log and the remembered figures** (the rig now keeps each run's
`memory.json` and each arm's teaching log). Two causes, the second hiding the first's obvious fix:
- `hostMemory` sized the host from free memory: `jk-java: 1.0 GiB ceiling, 512 MiB reserved`.
  The remembered peak set only the reservation, held under that ceiling.
- **The remembered peak was the wrong process's.** A pool's worker is shared by every workspace of
  the daemon (its identity names none), and so is the host that serves it (`worker java/tools
  served by the pack host (pid …)` for both workspaces). Only the workspace whose job launched a
  host remembered what it held. Teaching ran jk's tree first: its host served assertj's compiles
  too, and jk's book took the host's 1.6 GiB (`java/jk-java@javac`), while assertj's book held only
  its own planning host's 195–255 MiB with no compile phase. In the rig assertj's job starts
  first, so the host that then serves both builds was launched from a book that said it needed
  512 MiB. A launch floor at the remembered need alone does nothing there (measured: the jk host
  still started and died at 1.0 GiB).

**What changed.**
- `offerFor` takes the remembered need (`rememberedNeed`: the largest remembered peak plus the
  15%/64 MiB margin, at least `minBytes`). Free memory short now never sizes a host or worker under
  it, nor above what it is offered with the memory free; the pool budget and half the ledger still
  bound it. Quiet, nothing changes (the offer with the memory free is already at least that).
- A worker or host remembers what it held (its whole peak and each phase's, section 15) where
  every workspace's next launch reads it: since branch `planning-host` the daemon's book
  (`HostSet`, `<journal>/memory.json`), one host serving every workspace of its identity.
- Not changed: the retry ladder (twice the ceiling it died at). A host now dies, if at all, at
  its remembered size, so "twice the cut one" is gone with the cut.
- Tried and dropped: counting a process's own peak as never under its own resident set (the
  tree less its children's leases can read low when test JVMs lease more than they hold). It did
  not move the rig's figures and is unmeasured elsewhere (JK-4XQ5J, branch
  `host-squeeze-ownpeak`).

**The A/B** (one test binary, arms `JK_AB_NEED=0` (main's sizing and recording, a
measurement-only switch not on the branch) and on; each arm taught on its own journal; alternated
pairs, first arm rotating; every run's jobs checked, assertj 20,504 cases):

| both jobs | arm | walls (s) | median | memory retries | OOM kills | memory holds | failed |
|---|---|---|---|---|---|---|---|
| 9 GiB held | main | 653.6, 60.5, 49.4, 66.8, 51.9 | 60.5 | 10 in 3 runs | 5 | 12 | 1 (the 653.6 s run: JK-XCSYW) |
| | on | 51.7, 49.8, 71.5, 49.8, 50.0 | 50.0 (−17%) | 8 in 1 run | 7 | 9 | 0 (1 test case of 20,504 killed in the 71.5 s run) |
| quiet | main | 50.2, 50.4, 51.1, 50.5, 50.1 | 50.4 | 0 | 0 | 10 | 0 |
| | on | 50.3, 50.0, 50.3, 50.9, 50.7 | 50.3 (−0.2%) | 0 | 0 | 5 | 0 |

(Squeezed pairs 13:50–14:12, quiet 15:24–15:45, load 2–17 beside other workers. A first quiet
session was lost to Maven Central's HTTP 429 while teaching. jkd's tree peak, quiet: main
4383–5084 MiB (median 4484), on 4792–5230 (median 4829), +8% at the median with the ranges
overlapping; the ceilings were the same (4.0 GiB) and one host served the pool in both arms, and
the cause of the difference is not found: see the reading below.)

**Reading it.** Memory retries went from three runs in five to one in five, and the median from
60.5 to 50.0 s (49.4–66.8 to 49.8–71.5 without main's failed run, whose cause is another: a lease
waited 10 minutes for a host asked to exit while it was busy, JK-XCSYW). Five pairs on a shared
machine whose medians of three differed by up to 14.8% with identical code (section 20): a gain
in retries, the wall's within noise. The bar's "failures gone" is not met: in one run of five the
host, launched at its remembered 1.8 GiB, still died of heap. Its remembered peak came from
teaching, one job at a time; in the rig the one host serves both builds' compiles at once, and
under 9 GiB held the kernel then OOM-killed it at 3.7 GiB, which the retry read as a memory death
and doubled to 7.3 GiB (an OOM kill of the scope is not one of the process's ceiling: JK-NMPPS).
Outside the rig the raised ceiling and the larger peak are remembered after that one run; the rig
restores the taught journal before every run, so each run meets the squeeze afresh. Squeezed,
jkd's tree peak was no higher (on 2.3–3.0 GiB, main 2.7–3.0). Quiet, the walls are level and
nothing waits more, but the tree's peak median is 345 MiB higher: what is reserved moved (the
assertj workspace's host now reserves its shared host's 2.1 GiB, not 512 MiB) and nothing was
admitted later for it (memory holds 1 a run against 2), so more may run at once; not shown.

## 22. Branch `gap-sched`: a yield asked of a busy host is kept until it is idle (JK-XCSYW)

On the rig's main arm (section 21, 9 GiB held) `assertj-core:java:test` waited 593 s for a lease
and the run failed. jkd's log: the ledger asked jk's workspace host to exit for that lease while the
host was planning; the host's job ended 20 s later; the lease was granted ten minutes after the ask,
when the host's idle-out stopped it. The ledger asks each resident once (`reclaimFor` sets
`yieldAsked`, then counts the resident's bytes as coming back), and the contract says a resident
exits "once the request in flight, if any, ends"; the pack host's `Yield` instead returned without
doing anything while a request was in flight, so nothing ever acted on the ask. The pool's workers
kept the contract already (`retire`).

Now the host records the ask on the run it was made of (`hostConn.yield`) and `Host.release` stops
that run when its last request ends; a request that arrives meanwhile is served and the host stops
after it; a host started again later carries no ask. `TestYieldAskedOfABusyHostTakesEffectWhenItGoesIdle`
(`internal/pack/yield_test.go`: a 64 MiB ledger, the toy host holding 32 MiB busy with one or two
requests, a 48 MiB lease waiting): on main the lease is granted when the idle-out fires (2.009 s
with a 2 s idle-out; with the descriptor's ten minutes, ten minutes), now 1 ms after the host's last
request ends.

## 23. Branch `small-budget`: a lease that a held lease waits for goes first (JK-VEZWM)

At jk-examples' root (46 workspaces, every member's job at once) the first `jk build` with
`JK_MEMORY_BUDGET=4g`, about what an 8 GiB machine gets by default, stood still about 13 s in and
never moved again: the lease trace (`JK_LEASE_TRACE`) held 3.5–4.0 GiB reserved and 46 leases
waiting, unchanged for the next 320 s, nothing granted to anyone, about 0.5 GiB resident. A dump of
the ledger's line and holders taken during the stand (a debug build, not kept) showed the cycle:
four `jk-java` hosts held the 4 GiB, two idle and two serving executions; at the head of the line a
host start, for which `reclaimFor` had asked one of the busy hosts to yield and then counted that
host's room as coming back, so it asked neither idle one; behind it 27 more host starts, node
installs, and the children (`<action> (the processes it starts)`, 512–768 MiB, `Demand.Parent` the
host's grant) of the two busy hosts' executions. A host's lease goes only when it exits, it exits
only when its executions end, and they end only after their children are granted; the line grants
its head first. So the head waited for a host whose release waited for leases behind the head: a
deadlock, not slow progress (jkd's goroutine dump on SIGQUIT: 7 children waiting at
`exec.go:1225` under `runOnWorker`, 31 host starts, 6 exec leases, 2 worker starts, all in
`Leases.Acquire`). 10 GiB finished because the hosts and children all fit at once.

The same shape stands without a host start at the head: two hosts (or workers) each serving an
execution whose children need room the other holds; neither can be asked to yield, being busy.

**The rule.** A lease that serves held leases (a child, `Demand.Parent`, or one asked while its
requester holds others, `Demand.Holding`) is first in line, ahead of every lease that does not
(behind those of its kind already waiting), and never waits for room held by a lease that a queued
lease serves: its own ancestors, as before, and the held leases the other queued leases serve
(`stuck`). That room comes back only once the line moves, so waiting for it is waiting for itself.
Such a lease is admitted when what the other holders take fits in the room the stuck leases leave
(`fitsBesideItsOwn`), and `reclaimFor` asks idle residents for it, never a stuck one.

Why a build cannot wait on itself under it: take any moment when leases wait. A held lease is
either running work that ends on its own (an exec action, a granted child, a busy host or worker
whose executions are not waiting in the ledger), an idle resident (asked to yield when the head is
short of its room), or stuck (a queued lease serves it). If a serving lease waits, the first one is
the head; it waits only for room held by non-stuck holders, which end or are asked to yield, and
when they are gone it is granted even past the budget, as a child beside its own host already was.
Granted, its execution runs and ends, and its host's room comes back. If no serving lease waits,
nothing held is stuck, and the head (a host or worker start, an exec action) waits only for work
that ends and for residents that exit once idle. Every wait ends without a timeout. A grant past the
room is one at a time: once granted it is another holder for the next, and its room is waited for;
the ledger charges what is resident whatever was reserved.

Tests, each hanging on main and passing now: `TestABuildWhoseHostsWaitForTheirExecutionsChildrenAlwaysMovesOn`
(`internal/proc`, toy residents on the real ledger: the stand above with its sizes, a worker start
ahead of a child that fits beside its worker, two busy hosts each short of the other's room, three
busy hosts and a start) and `TestWorkersWaitingForTheirExecutionsChildrenUnderASmallBudgetFinish`
(`internal/pack`, two workspaces' toy workers as processes under one ledger, through the executor).

**Measured** (2026-12-08, the workstation: 24 threads, 30 GiB, other agents' work beside it, load
3–46 at the starts). `jk build` at a copy of jk-examples' root (46 default workspaces, the
javafx-desktop guard pin set to 0.71.1 in the copy), each run from an empty private `JK_HOME` and
store, the user home seeded with a copy of a primed Maven repository and npm cache, the toolchains
and catalogs fetched; main is `4c4940fa`, the fix the same tree with this branch; the pack
assembled once from the tree and shared by both arms. Peak is the summed resident set of jkd and
every process under it, every 0.5 s. Maven Central rate-limited the machine (HTTP 429) through
every run of both arms, which the seeded repository mostly covered.

| budget | main: wall, peak, workspaces built | fix: wall, peak, workspaces built |
|---|---|---|
| 4 GiB | stood still at 13 s, cut at 334 s twice; 1.0, 1.2 GiB; 0 of 46 | 189.2, 152.8 s; 3.40, 3.83 GiB; 46 of 46 |
| 6 GiB | 245.4, 138.9 s; 4.25, 4.04 GiB | 156.8, 83.0 s; 3.75, 6.00 GiB |
| 10 GiB | 232.7, 84.6 s; 4.91, 5.01 GiB | 206.5, 75.7 s; 5.01, 5.22 GiB |
| default (27.4 GiB) | 166.5, 107.1, 82.4, 91.6 s; 5.77, 7.55, 5.89, 6.53 GiB | 219.6, 102.8, 86.0, 85.0 s; 6.15, 7.18, 7.16, 7.77 GiB |

Every run that finished built 46 of 46. At 4 GiB the fix's charge went past the budget for at
most 3 s of a run (4.34 GiB charged at its top), the one grant past the room. The walls swing with
the network and the load in both arms (the default 82–220 s); single pairs say nothing about speed.
The default's peak: median 7.17 GiB against main's 6.21 (ranges 6.15–7.77 and 5.77–7.55,
overlapping), a possible loss of up to 1 GiB: children now go ahead of host starts and exec
leases, so more test JVMs may run at once. The self-host build, two pairs back to back: cold 30.9,
30.3 s against main's 30.7, 30.1; ABI edit 7.3, 8.0 s against 8.3, 8.0; cold peak 1,989, 1,962 MiB
against 1,925, 2,117.
