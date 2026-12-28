# Runtime hosts: how jkd hosts a managed-runtime language

**Update (2026-11-29, branch `jvmtree`, `e2e/BENCH.md` "The JVM tree"):** option B is the Java
pack's default: one JVM, `jk-java`, plans and serves the `javac` and `junit` pools on its threads
(`servedBy: "host"`), launched as the compiler and sized as its worker (`memory.perSlotBytes` on the
host). Measured against the Java-only jk 0.60.0 in fresh homes, process tree against process tree,
it is at or under the old's JVM memory on every peak and at rest on jk's tree and commons-lang, where
the split (B′) was over it a minute after a build (943 against 774–876 MiB) and the commons-lang test
peaked 1.1–1.3 GiB over (mostly its six cold test JVMs, now two as under jk). The split stays behind
`JK_PACK_JAVA_ONE_HOST=0` for measuring.

Status: proposal (2026-11-27, worker Y1, branch `java-lean`). Nothing here is implemented yet
except the measurement prototypes named in "Prototypes". The question, from the owner: should
jkd keep resident runtime processes the way the Java jk engine did (a pool of warm workers that
idle out, threads where they fit, heap reused), and what shape carries over to C# and TypeScript?

Short answer: reuse, yes; the old engine's shape, no. Measured on jk's own tree, the old system
is not leaner than jkd: it peaks higher on every build (3.2–3.8 GiB against 2.4–2.6) and on the
test run (10.7–11.0 GiB against 6.5–7.7), and keeps 3 GiB resident a minute after the last
command (jkd 1.5). It is better after an idle spell (2.1–2.4 s for the next no-op against 7.1–9.8 s)
and it formats. The proposal: per pack and toolchain, a small capped planner process (Java:
Serial, 192 MiB) and one tools process that runs every tool on slots (compile, jar, drive tests,
format; Java: G1); the Go core keeps every decision about when, how many, how much memory and
how long; jkd caches plans so a no-op needs no runtime process. Only user code (test JVMs, `jk run`) and tools that need another runtime or isolation get
processes of their own. Measurements in section 3, the design in 5 (collectors per role in 5.7), the steps in 7.

## Scoreboard: the Java-only jk against jkd, jk's own tree

**Current: after wave D, integrated (branch `integ`, worker I5, 2026-11-29; `e2e/BENCH.md` "After
wave D, integrated").** A quiet machine (no other worker; load under 1 before each runtime-host run).
The runtime-host pair ran twice, alternating; cells give run 1 / run 2. This table supersedes the
ones below.

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build `-S`: wall; CPU; tree peak | 58.6 / 61.7 s; 339 s; 3,748 / 3,867 MiB | 36.7 / 38.8 s; 265 / 274 s; 2,461 / 2,591 MiB | wins |
| warm no-op / body edit | 0.6–0.7 / 1.6 s | 0.3 / 0.5 s | wins |
| ABI edit: wall; tree peak | 9.8 / 10.1 s; 3,954 / 3,689 MiB | 10.5 / 10.1 s; 1,974 / 1,494 MiB | **loses 0.7 s in run 1**, level in run 2 |
| whole test suite: wall; peak | 153.7 / 162.1 s; 11,908 / 10,209 MiB | 96.5 / 96.8 s; 6,418 / 6,215 MiB | wins; **peak over the 6.0 GiB target** |
| `format --check`: first / again | 8.9–9.0 / 0.4 s | 9.7–12.0 / 0.6 s | **loses 0.7–3.0 s, then 0.2 s** |
| `jk guard`, then again (19 rules, 114 sites) | 36.6 / 4.7 s | 20.2 / 1.7 s | wins |
| resident 1 / 15 min after; idle CPU | 3,062 / 327 MiB; 10 s | 1,408 / 96 MiB; 14 s | wins memory, **loses 4 idle CPU-s** |
| first no-op / body edit after 15 idle minutes | 1.8–1.9 / 2.7–2.9 s | 0.2 / 1.2 s | wins |
| rename `Hashing.sha256Hex(Path)`, just-built tree | 37.6 s, **leaves the tree uncompilable** | 51.1 s, proven | **loses 13.5 s**, wins correctness |
| the same rename, the graph's facts fresh | — | 15.6 s, proven | wins |
| rename a private overload | refused after 20.7 s | 1.1 s, proven | wins |
| `jk install -S` | 3.3 s, 3,059 MiB | 0.6 s, 1,580 MiB | wins |
| graph: first question; question types | 36.9 s; 1.6–2.1 s | 9.4 s; 0.13–0.34 s | wins |
| graph: answer after a one-file body edit | 10.2 s, not complete | 0.99 s, 880 of 882 sites verified | **wins** (lost in wave C) |
| graph: test sources exact | with its first answer (not verified) | ~55 s after the build (was 87) | **loses** |
| graph inside a cold build | none (pays 37 s at the first question) | +0.9 s, +369 MiB (one run) | mixed |
| jkd's own memory with a graph | — | 162–569 MiB | **over its 200 MiB target** |
| Kotlin member: cold, edits, resident | 13.4 s, 1.4–1.5 s, 1,200 MiB | 10.0 s, 0.9–1.1 s, 843 MiB | wins |
| Scala member: cold / edits / resident | 7.7 s / 2.8–3.2 s / 175 MiB | 10.5 s / 0.9 s / 382 MiB | **loses cold 2.7 s and 207 MiB**, wins edits |
| Groovy member: cold / edits / resident | 4.3 s / 1.7 s / 745 MiB | 5.2 s / 1.1–1.3 s / 650 MiB | **loses cold 1.0 s**, wins the rest |
| agent bench tier 0 | 2 of 2 | 2 of 2 (default list 2,972 bytes against 3,167) | level |

Still losing: `format --check` (both runs), the ABI edit in one run of two, idle CPU, the wide
rename on a just-built tree, the test suite's peak, test sources exact, jkd's memory with a graph,
the Scala and Groovy cold builds and Scala's resident memory.

**Previous: after wave C, integrated (branch `integ`, worker I4, 2026-11-28; `e2e/BENCH.md` "After
wave C, integrated").** One run of each system in one session on a shared machine (another worker
active; load 0.4–52 over the session, beside each cell in BENCH). This table supersedes the ones
below where they differ.

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build `-S`: wall; CPU; tree peak | 59.3 s; 351 s; 3,755 MiB | 39.1 s; 247 s; 2,184 MiB | wins |
| warm no-op / body edit | 0.7 / 1.6 s | 0.3 / 0.6 s | wins |
| ABI edit: wall; CPU; tree peak | 10.2 s; 54 s; 3,857 MiB | 12.5 s; 61 s; 1,501 MiB | **loses 2.3 s** (one run; 10.2–10.5 s in this session's other jkd runs) |
| whole test suite: wall; peak; processes | 145.9 s; 9,227 MiB; 21 | 104.4 s; 6,347 MiB; 18 | wins; **peak over the 6.0 GiB target** |
| `jk format --check` | 9.2 s; 3,579 MiB | 14.8 s the first time (with the network: the formatters fetched into a fresh store), 0.5 s again; 3,217 MiB | **loses the first run, findings differ**: both exit 1 on this tree, the old jk with 1 error, jkd with 36 files (not checked which is right) |
| `jk guard`, then again (both 101 sites) | 35.8 s, 250 CPU-s / 4.6 s, 24 CPU-s | 7.6 s, 128 CPU-s / 1.2 s, 11 CPU-s | wins |
| resident 1 / 15 min after | 3,048 / 324 MiB | 1,446 / 92 MiB | wins |
| first no-op / body edit after 15 idle minutes | 2.0 / 2.8 s | 0.1 / 1.3 s | wins |
| rename `Hashing.sha256Hex(Path)` | 39.8 s, 6,626 MiB, **leaves the tree uncompilable** | 55.0 s, 4,242 MiB, proven | **loses 15.2 s**, wins correctness and memory |
| rename a private overload | refused after 23.9 s | 1.5 s, proven | wins |
| `jk install -S` | 3.7 s, 4,685 MiB | 0.7 s, 1,579 MiB | wins |
| graph: first question from a built tree | 36.4–36.5 s; tree 7,430 MiB | 9.0 s; 2,645 MiB | wins |
| graph: all ten question types | 1.6–2.1 s | 0.11–0.31 s | wins |
| graph inside builds | cold build carries none; a rebuild with a graph +3.2 s | facts +1.4–1.9 s and ~120 MiB on a cold build; a rebuild with a graph level | mixed: jkd pays on every cold build, the old jk on the first question |
| graph: answer after a one-file body edit | compiles the module first, callers kept | 0.5 s, **but 43 of 881 sites** until the next build | **loses** (also on wave B's `main`) |
| graph: test sources exact | with its first answer (not verified) | ~87 s after the build (background test compile) | **loses** |
| jkd's own memory with a graph | — | 143–530 MiB (with the parse helper) | **over its 200 MiB target** |
| Kotlin / Groovy member: cold, edits, peak, resident | | | wins every cell |
| Scala member: cold, edits / resident 1 min after | 9.2 s, 3.4–3.7 s / 178 MiB | 8.9 s, 0.9 s / 689 MiB | wins walls, **loses 511 MiB resident** |
| agent bench tier 0 (scripted) | 2 of 2 green | 2 of 2 green | level |
| `jk new`, every template, offline | not run | 10 of 13 pass, no request sent; Kotlin Micronaut (no kapt/KSP) and both Scala ones (a listing no store holds) fail | **loses 3** |

Still losing: the wide rename's wall, the ABI edit in this run, the test suite's peak over 6.0 GiB,
jkd's memory with a graph, the edited file's uses dropping out of graph answers until a build, the
time until test sources are exact, Scala's resident memory, three templates (Kotlin annotation
processing, Scala offline), and `format --check` (a first run that needs the network for its tools, and findings that differ from the old jk's).

**Previous: after wave B, integrated (branch `integ`, worker I3, 2026-11-28; `e2e/BENCH.md` "After
wave B, integrated").** One run of each system in one session (load 2.4 before the old, 0.6 before
jkd; the later rows at 0.3–10.6, raised by the run before). This table supersedes the older ones
below where they differ; the wave A table follows it.

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build `-S`: wall; CPU; tree peak | 58.3 s; 340 s; 3,461 MiB | 36.7 s; 263 s; 2,332 MiB | wins |
| warm no-op / body edit | 0.6 / 1.6 s | 0.3 / 0.5 s | wins |
| ABI edit: wall; CPU; tree peak | 10.3 s; 54 s; 4,053 MiB | 9.9 s; 50 s; 1,571 MiB | wins (by 0.4 s, one run) |
| whole test suite: wall; peak; processes | 166.8 s; 11,020 MiB; 21 | 96.2 s; 7,018 MiB; 15 | wins; **peak up 974 MiB on wave A, over the 6.0 GiB target** |
| `jk format --check` | 9.0 s; 3,576 MiB | 9.8 s; 2,879 MiB | **loses 0.8 s**, wins memory |
| `jk guard`, then again | 38.7 s, 278 CPU-s / 4.7 s, 21 CPU-s | 21.3 s, 266 CPU-s / 4.4 s, **52 CPU-s** | wins wall; **the second run loses 31 CPU-s** |
| resident 1 / 15 min after | 3,027 / 329 MiB | 1,404 / 94 MiB | wins |
| first no-op / body edit after 15 idle minutes | 1.9 / 2.8 s | 0.2 / 1.2 s | wins |
| rename `Hashing.sha256Hex(Path)` | 37.0 s, 7,679 MiB, **leaves the tree uncompilable** | 53.7 s, 4,366 MiB, proven | **loses 16.7 s**, wins correctness and memory |
| rename a private overload | refused after 20.8 s | 1.3 s, proven | wins |
| `jk install -S` | 3.5 s, 2,863 MiB | 0.6 s, 1,537 MiB | wins |
| graph: first question; memory | 35.6 s; 7,346 MiB | 8.1 s; 1,755 MiB | wins |
| graph: all ten question types | 1.6–2.1 s | 0.10–0.31 s | wins (four lost after wave A) |
| a graph question on a `build -S` tree | — | background test compile: tree 2,283 MiB (was 3.2 GiB); jkd 635–686 MiB | within a cold build's peak; jkd over its 200 MiB target |
| agent bench tier 0 (scripted) | 2 of 2 green | 2 of 2 green | level |
| `jk new`, every template | not run | 1 of 11 passes (`java/spring-boot/hello`, 5 min); 4 fail on a Central listing; 6 Kotlin/Scala/Groovy exit 0 with no test run | **loses** (see BENCH) |

Still losing: `format --check` (0.8 s), the wide rename's wall (16.7 s), guard's second run's CPU, the
test suite's peak against wave A, jkd's memory with a graph, Spring Boot's first resolve (minutes),
templates in Kotlin, Scala and Groovy (no compile: a false green), and the template builds that
reach Maven Central under the offline setting.

**Previous: after wave A, integrated** (branch `integ`, worker I2, 2026-11-28; `e2e/BENCH.md` "After
wave A, integrated"). One run of each system in one session, load 0.6 before each.

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build `-S`: wall; CPU; tree peak | 62.3 s; 344 s; 3,017 MiB | 36.1 s; 262 s; 2,270 MiB | wins |
| warm no-op / body edit | 0.6 / 1.5 s | 0.2 / 0.5 s | wins |
| ABI edit: wall; CPU; tree peak | 9.6 s; 54 s; 3,298 MiB | 10.2 s; 57 s; 1,641 MiB | **loses 0.6 s, 3 CPU-s** (one run), wins memory |
| whole test suite: wall; peak; processes | 169.2 s; 12,047 MiB; 25 | 97.5 s; 6,044 MiB; 15 | wins (under 6.0 GiB, one run) |
| `jk format --check` | 9.1 s; 3,605 MiB | 10.6 s; 3,010 MiB | **loses 1.5 s**, wins memory |
| resident 1 / 15 min after | 3,028 / 328 MiB | 1,432 / 94 MiB | wins |
| first no-op / body edit after 15 idle minutes | 1.9 / 2.8 s | 0.1 / 1.2 s | wins |
| rename `Hashing.sha256Hex(Path)`, 153–154 files | 36.6 s, 6,495 MiB, **leaves the tree uncompilable** (a fixture use missed) | 53.0 s, 4,063 MiB, proven | **loses 16 s**, wins correctness and memory |
| rename a private overload (3 uses) | 37.3 s, 7,118 MiB (also renames a guard pattern and a doc link that name every overload) | 6.2 s, 1,826 MiB, proven | wins |
| `jk install -S` | 3.3 s, 2,858–3,884 MiB | 0.6 s, 1,532 MiB | wins (into `~/.m2`; jk's also writes a launcher) |
| graph: first question; memory | 35.5 s; 6,655 MiB | 10.5 s; 3,633 MiB | wins |
| graph: usages questions | 1.8–2.2 s | 0.34–0.54 s | wins |
| graph: find, outline, impact, a library symbol | 1.6–1.9 s | 2.0–5.6 s | **loses** (a background test compile ran beside them) |
| a graph question on a `build -S` tree | — | starts a background test compile: tree 3.2 GiB (capped at 4 actions; 4.3 GiB uncapped) | **a cost** |
| agent bench tier 0 (scripted) | 2 of 2 green | 2 of 2 green (rename was red) | level |

Still losing: the ABI edit by a hair, `format --check`, the wide rename's wall, four graph
questions' latency, and the background test compile's memory. Not compared: `jk publish
--dry-run` of jk's tree (both refused: the release key is not in the copy).


Measured on one machine and one tree (section 3, 5.7; `e2e/BENCH.md` "Runtime hosts"). Old: the
native client, its engine and the engine's workers. New: the Go client, jkd, the pack host and its
workers, as on this branch. Ranges are separate runs.

| | Java-only jk | jkd today | verdict | how the design closes it |
|---|---|---|---|---|
| client start (`jk --version`, 30 runs) | 0.8–1.1 ms | 2.4–3.1 ms | **loses ×3** | not by this design; Go's start-up is not profiled (inside jkd's 4 ms bar) |
| cold start to a built tree (`build -S`, nothing running) | 70–72 s | 38–45 s in 19 runs (matrix, self-host test); 48 and 79 s in the two full rounds | level or better | — |
| warm no-op | 0.7–0.8 s | 0.4 s (1.1 once) | wins | — |
| one-line body edit | 1.8–5.9 s | 0.6–0.8 s | wins | — |
| ABI edit, 53 compiles: wall | 11–21 s | 15–17 s | level | — |
| ABI edit: CPU | 62–78 s | 97–104 s | **loses 25–65 %** | compiler GC threads 8/2: 83–85 s, still 10–35 % more; not explained further |
| whole test suite: wall | 204–205 s | 112–115 s | wins | — |
| peak RSS: build / tests | 3.2–3.8 / 10.7–11.0 GiB | 2.3–2.6 / 6.5–7.7 GiB | wins | drivers on threads: tests ≤ 6 GiB (derived) |
| processes at the test peak | 20–22 | 27 | **loses by 5–7** | drivers on threads: about 15 (derived) |
| resident 1 min after the last command | 3.0 GiB in 4 | 1.5 GiB in 5 | wins | ≤ 1.0 GiB (derived) |
| resident with everything idle (15 min) | 0.33 GiB (engine) | 0.08 GiB (jkd) | wins | — |
| first no-op after 15 idle minutes | 2.1–2.4 s | 7.1–9.8 s | **loses ×3–4** | plan cache: ≤ 0.5 s (derived from the measured 9.68 s of planning in 9.79 s); else keep the host 30 min (+0.2 GiB) |
| `jk format --check` | 9.8–10.2 s, 1.2 GiB formatter kept 10 min | no format lane | **missing** | a format slot on the runtime host (not built, not measured) |

**Update, branch `hosts` (worker Z1, 2026-11-28; `e2e/BENCH.md` "Runtime hosts: branch hosts").**
Measured on a shared machine (load 1–22, each figure beside its load in BENCH; single noisy runs,
to be re-measured quiet):

| | Java-only jk | jkd, branch `hosts` | verdict |
|---|---|---|---|
| ABI edit: wall; CPU; files compiled | 9.5–10.7 s; 53–55 s; 204 | 8.3–9.1 s; 39–46 s; 205 (was 840) | **closed**: producer Zinc analyses (unkeyed `state` input), classes byte-equal to a rebuild without state |
| whole test suite: wall; peak; processes | 166.6 s; 10.2 GiB; 21 (quiet) | 93–118 s; 6.2–6.8 GiB; 14–16 (was 25 in the same session) | processes **met**; peak ≤ 6.0 GiB **not met** (drivers 1.3 GiB → 0.22 GiB, but the peak instant is test JVMs and a 3 GiB compiler) |
| `jk format --check` | 8.7 s, 108 CPU-s, a 1.2 GiB formatter JVM | 11.2 s, 94 CPU-s, compiler JVM +150 MiB, no formatter JVM; the same 53 files and 1 error | **loses 2.5 s**, wins memory |
| cold plan | — | 8.5–9.5 s (AOT cache: 7.5–7.9 s, not adopted) | **target < 3 s not met** |
| one tools process (`JK_PACK_JAVA_ONE_TOOLS=1`) | — | 93.4 s, 6,567 MiB, 14 processes against 96.7 s, 6,234 MiB, 15 split | not separable from noise; split stays the default |

Built: step 1 (drivers on threads, `cost.childBytes` with child leases in `internal/proc`), part of
step 3 (`WorkerLaunch.process`, the measured planner and compiler flags), a format lane. Not built:
planner and tools as one program with roles, a host that serves pools (`servedBy`), trim levels,
the AOT cache, the OOM ladder (step 4).

**After wave Z, integrated (branch `integ`, worker I1, 2026-11-28; `e2e/BENCH.md` "After wave Z,
integrated").** `plan-cache`, `hosts`, `java-facts` and `java-reach` together, the Java of
`wip/pack-host` with `wip/pack-graph` and `wip/pack-reach` merged. One run of each system, the same
session, no other worker on the machine (load 0.2 before the Java-only run, 3.6 before jkd's).
This table supersedes the two above where they differ:

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| client start (`--version`, 30 runs, both spawned from Python) | 3.9–4.7 ms | 1.7–2.1 ms | wins here; contradicts the 0.8–1.1 / 2.4–3.1 ms row above (another harness), not resolved |
| cold build `-S`: wall; CPU; tree peak | 61.9 s; 334 s; 4,863 MiB | 42.9 s; 313 s; 2,420 MiB | wins |
| warm no-op | 0.6 s | 0.2 s | wins |
| body edit | 1.6 s | 0.4 s | wins |
| ABI edit: wall; CPU; tree peak | 9.9 s; 56 s; 5,102 MiB | 9.5 s; 49 s; 2,806 MiB | **level on wall, wins CPU** (was 16.2 s, 104 s) |
| whole test suite: wall; CPU; tree peak | 167.2 s; 1,683 s; 12,359 MiB | 98.2 s; 1,510 s; 6,759 MiB | wins; the 6.0 GiB target **not met** |
| processes at the test peak | 17 | 20 | **loses by 3** |
| `jk format --check` | 8.9 s; 112 CPU-s; 3,651 MiB | 10.6 s; 104 CPU-s; 2,892 MiB; same files, same error | **loses 1.7 s**, wins CPU and memory |
| resident 1 / 15 min after the last command | 3,074 MiB in 4 / 326 MiB | 1,376 MiB in 4 / 89 MiB | wins |
| first no-op after 15 idle minutes | 1.9 s | 0.2 s, no JVM started | **closed** (plan cache) |
| body edit after that | 2.9 s | 1.2 s | wins |
| graph facts' cost (self-host, on against off) | — | cold +4.4 s (11 %), `javac` peak +450 MiB | **a cost**: the cold peak is 2.7 GiB with them, 2.3 without |

Still open from the losses: the format wall, the test-peak process count and memory target, the
graph facts' cold-build cost, the cold plan (8–9 s on `hosts`, not re-measured here; the plan
cache hides it after an idle-out but not on a first build). Single runs: the orchestrator's quiet
re-measure decides. A plan holding `java:test` (any `jk build` with tests) is still planned by the
host every time (`docs/plan.md`, plan cache).

Net RSS is lower than the Java-only system at every point measured, and Java walls are the same or
faster except the first command after an idle-out. Where jkd loses (client start, CPU on a wide
recompile, the post-idle no-op, processes during tests, formatting), only the post-idle no-op and
the process count have a measured path to closing; the CPU gap and the client start are open.

## 1. The Java jk engine, as its source says

Paths are in the frozen Java-only jk, `~/src/oss/jk-java` (`E` = `server/engine/src/main/java/cc/jumpkick`). Many of
the classes named here exist only there: `packs/java/jvm` keeps what the pack host reaches.

**Topology.** The native client spawns one engine JVM per (state directory, artifact store), so
one per user home, serving every workspace on the machine (`docs/contributors/architecture.md`
"Identity"; `shared/wire/.../EnginePaths.java:92`). Planning, resolution, scheduling, the action
cache, packaging (`E/compile/JarPackager.java` and friends fork nothing), test driving
(`E/test/JUnitLauncher.java`, `PullWorkerPool.java`) and the HTTP server run on its threads
(`shared/jk-api/.../run/JkThreads.java`: a ForkJoinPool of `max(cores, 8)` plus virtual threads).

**Engine heap.** `clamp(RAM/64, 256, 512)` MiB (`shared/core/.../JkEngineConfig.java:42-58,229`;
`-Xmx486m` here), SerialGC, `MaxHeapFreeRatio=25`, `-XX:TrimNativeHeapInterval=30000`
(`shared/host/.../EngineJvmFlags.java:31-54`). A JEP 514 AOT cache of the engine is recorded by a
background trainer once the engine has settled, and mapped on the next start
(`shared/core/.../EngineAotCache.java`, `E/engine/EngineAotTrainer.java`; its comment claims 0.69
s against 1.17 s for a petclinic no-op).

**No idle-out.** "Stays resident until `jk engine stop` or version-skew replacement. No idle
timeout" (`architecture.md:104-112`; `E/engine/DisplacementWatchdog.java:9-15`). The
remembered "about 29 minutes" is none of the engine's timers; the 30-minute ones near it are the
test-home engines' idle exit (`IdleHousekeeping.TEST_HOME_IDLE`), the warm-worker linger on CI
(10 min × 3, `E/engine/plugin/WarmLinger.java:30-33`) and the hung-suite kill
(`E/test/TestWorkerEnv.DEFAULT_SUITE_IDLE_MS`). What the engine does instead is give memory back:
at the idle boundary it prunes caches, `System.gc()` and `malloc_trim`; 30 s later
(`HeapTrim.SETTLE`) it drops the process-wide memos of every workspace but the last built one
(parsed manifests, TOML scans, file hashes, ABI tokens, effective POMs: `E/engine/MemoTrim.java`)
and collects again (`IdleHousekeeping.settledTrim`). A job entering another workspace drops the
others' memos first (`switchedWorkspace`).

**Resident workers.**
- *Compiler* (`E/compile/CompilerPool.java`, `JavaCompilerHost.java`, `CompilerWorker.java`;
  plugin `plugins/java-compiler`). One JVM per (worker JDK, worker jar, environment, a module's
  `-J` flags, tuning) (`JavaCompilerHost.residentKey`, :168): the classpath and processor path are
  not in the key, so one worker compiles every module on that JDK. It runs a compile per core on
  platform threads with 8 MiB stacks (`CompileServer.java:148-155`); processor-path class loaders
  are cached and shared across compiles (`ZincJavaCompiler.ProcessorLoad`, an LRU at :1064).
  Heap: `MaxRAMPercentage=68`, capped at `max(4 GiB, 512 MiB × compiles)` and by free memory
  (`CompilerBudget.plan`; `-Xmx12288m` here); G1 with a 30 s periodic collection,
  `MaxHeapFreeRatio=30`, `MaxMetaspaceSize=1024m`, `ExitOnOutOfMemoryError`
  (`E/engine/plugin/JvmOptions.compilerWorkerFlags`, :296-330), and a JEP 514 AOT cache per
  tool and JDK (`E/engine/plugin/WorkerAotCache.java`). After 5 s idle the engine sends a trim
  (`CompilerPool.TRIM_AFTER_IDLE`): the worker drops Zinc stamps and its producer cache and
  collects (`CompileServer.java:244-256`). It lingers 10 minutes after the project's last
  activity, sliding (`WarmLinger.DEFAULT`, `KeepWarm`). A worker death replays its in-flight
  compiles once, one at a time, on a fresh worker (`CompilerPool` class comment).
- *Warm plugin workers* (`E/engine/plugin/WarmWorkers.java`): the formatter, Kotlin and Groovy
  compilers and the graph extractor. Keyed by command line and environment less heap flags; one
  per concurrent run of a key, smaller idle siblings exit when a larger one idles; heap learned
  from past peaks (`LearnedHeaps`); 10-minute linger. The graph worker uses G1 with a 5 s
  periodic collection (`JvmOptions.RESIDENT_IDLE_GC_MS`).
- *The `.kts` host* (`E/runtime/base/KtsSession.java`), one per engine, same linger.

**Fresh JVMs.** Tests never run in the engine (`docs/user/test.md`). A suite runs in one test JVM,
or in a discovery JVM plus N pull workers draining one class queue (`PullWorkerPool`), N from
the recorded class walls and the job's share, widened every 2 s while the lease ledger grants
(`WIDEN_EVERY_MS`). A pull worker serves many classes of one suite run, then exits; nothing is
reused across suites or runs. Heaps are learned per suite (peak × 1.3, `LearnedHeaps`), with an
OOM ladder of three doublings (`HeapLadder`). Framework and third-party plugins, auditor,
publisher, image builder, native-image, javadoc and jlink are fresh forks per step.

**Memory accounting.** A JVM's lease is `Xmx + max(160 MiB, 12 %)`
(`E/engine/plugin/WorkerLeases.java:99-171`), against a budget of RAM less `max(2 GiB, 10 %)`,
shared by every engine of the user through a `worker-leases` file; RSS sampled every 2 s
charges `max(lease, RSS)` (`WorkerRss`); idle residents are asked to exit when the queue's head
would fit without them; memory pressure (PSI, `HostPressure`, every 5 s) sheds idle workers, never
busy ones. Workers get their own cgroup and `oom_score_adj` 800.

## 2. jkd and the Java pack today

Paths are in this repository (`P` = `packs/java/jvm/server/pack-host/src/main/java/cc/jumpkick/pack`).

**Topology.** jkd (Go) owns scheduling, the action cache, leases, admission, containment and
every process's life. Per **workspace** it has a pack manager with its own hosts and worker pools
(`internal/pipeline/pipeline.go:265-283`, `internal/pack/manager.go:103-110`); the lease ledger
and scheduler are per jkd. The Java pack is three kinds of JVM:
- the **pack host** (`packs/java/pack.json`): `pack/describe`, `member/read`, `deps/resolve`,
  `plan/actions`, `test/collect` (`P/PackHostMain.java:139-157`); SerialGC, `-Xmx512m`, a 48 MiB
  young generation, `MALLOC_ARENA_MAX=2`; it idles out after 10 minutes (`idleMs`) and is
  restarted on the next use (`internal/pack/host.go:390-416`);
- the **`javac` worker**: compiles and writes every jar (`P/PackWorkerMain.java:119-126`); one
  JVM serves up to a compile per core (slots); sized `1 GiB + 192 MiB` a slot past the first
  (`internal/pack/sizing.go`), heap 70 % of that, G1 with jk's compiler flags; `worker/trim` after
  5 s idle runs `System.gc()` (`internal/pack/worker.go:144-163`, `P/PackWorkerMain.java:73-76`);
  lingers 10 minutes (`internal/proc/pool.go:15`);
- the **`junit` driver**: one JVM (`-Xmx128m`, SerialGC) per test action running at once, which
  forks the suite's test JVMs (one, or a listing JVM plus pull workers split by class) on the
  member's JDK, 384 MiB heap each unless the suite sets one, two run slots per test JVM
  (`P/TestJvms.java:29-49`, `P/CaseRun.java:102-114`); the driver lingers 2 minutes.

**Contracts.** A pool is a process kind: `WorkerLaunch` (`protocol/worker.go:16-33`) declares
argv, memory (`defaultBytes`, `perSlotBytes`, min, max), `concurrency`, `reuse`, `idleMs`. A host
cannot run actions (`Run` is `worker` or `exec`, `protocol/pack.go:728-752`), and a worker serves
one pool (`worker/hello`). Trim is fixed by jkd at 5 s. Pressure shedding and overbooking exist in
`internal/proc` but nothing wires them (`ShedFor`, `Overbook` have no callers); admission gates
jobs against jkd's own heap only.

**What it costs that the engine did not.** Per workspace instead of per machine (until branch
`planning-host`, 5.1): a second workspace started a second host and a second `javac` JVM. A test
driver is a process per test action where the engine used a thread. Hosts and workers idle out
where the engine stayed. Since JK-4FR0Y the daemon keeps at most two idle hosts of a pack
(`pack.HostSet`, `JK_PACK_IDLE_HOSTS`), the least recently used idle one shut down past that;
before, every workspace built kept its host for the whole idle-out (51 after the examples run).
A host serves every workspace, and past four drops what it was told of one idle for 20 s; jkd holds
the workspace of a job, a plan or a question (`workspace/hold`, `internal/pack/hold.go`) from before
its first request until it ends, so what it told the host is there however long it waits between two.

## 2b. How other build tools do it

From their documentation and source (read 2026-11-28; links in the notes below the table).

| Tool | Resident | Reused, keyed by | Tests forked | Default heap / GC | Idle-out | Memory pressure |
|---|---|---|---|---|---|---|
| Gradle | daemon; worker daemons; Kotlin daemon | daemon: exact Java version, JVM args, Gradle version; workers: java, classpath, at least the heap | one JVM per `Test` task reused for every class (`forkEvery=0`, `maxParallelForks=1`) | daemon `-Xmx512m -Xms256m -XX:MaxMetaspaceSize=384m`; workers and test JVMs `-Xmx512m`; GC never set | daemon 3 h; Kotlin daemon 2 h | stops at 5 % free memory; GC thrashing expires the daemon at once, heap/metaspace exhaustion after the build |
| Maven Surefire | nothing | one fork per module (`forkCount=1`, `reuseForks=true`) | per module; `reuseForks=false` per class | the JVM's own | — | — |
| Mill | daemon; Zinc in process (a subprocess per `javaHome`+options) | Zinc subprocesses keyed (javaHome, options), up to `jobs` | a claim queue of classes over up to `jobs` JVMs, reused within one `test` run | none added | 30 min | not found |
| Amper | none | — | one JUnit console JVM per module, on the module's JDK | CLI `-XX:+UseCompactObjectHeaders`; tests `-ea` | — | not found |
| Bazel | server; persistent and multiplex workers | mnemonic + startup flags + env | a process per test target or shard | server: JVM default | 3 h (`--max_idle_secs`) | opt-in worker memory limits, default off |
| sbt | server; Zinc in process | opt-in test worker pool (new, default off) | `fork := false` by default; with fork, one JVM for all tests | launcher `-Xms=-Xmx=1024m` | 7 days | not found |
| Bleep | compile server; a pool of test JVMs | test JVMs keyed by classpath, options, env, cwd | pooled, evicted under memory pressure | forks `-Xmx2048m` | 60 min | memory budget, idle eviction |

Notes: Gradle `DaemonParameters.java` (`DEFAULT_IDLE_TIMEOUT`, `DEFAULT_JVM_ARGS`),
`HealthExpirationStrategy.java`, `LowMemoryDaemonExpirationStrategy(0.05)`,
`DefaultWorkerProcessBuilder.java` (512m), the `Test` DSL reference; a test JVM that exits non-zero
fails the task ("Process 'Gradle Test Executor N' finished with non-zero exit value"). Surefire's
fork-options page and FAQ ("does not support tests … calling System.exit()"; the crash message "The
forked VM terminated without properly saying goodbye"). Mill `MillDaemonMain0.scala`,
`JvmWorkerImpl.scala`, `TestModule.scala`, `TestModuleUtil.scala` (commit 0cfedc7). Amper
`JvmTestTask.kt`, `jvmArgsFile.kt` (JetBrains/kotlin-toolchain 3e041b7). Bazel's persistent and
multiplex worker pages and flag reference, `startup_options.cc`. sbt `Defaults.scala`, `Keys.scala`,
the `sbt` launcher script (6f97eda). Bleep `MachineResources.scala`, `JvmPool.scala` (8d15714).

What jk takes: per-module or per-suite forks with a claim queue inside one run (Surefire, Mill,
the Java-only jk's `PullWorkerPool`), never reuse across runs by default (everyone but Bleep and sbt's new
opt-in); a heap for every test fork rather than the JVM's 25 % of RAM each (Gradle, Bleep);
health-based expiry and a low-memory stop for its own resident JVMs (Gradle); reuse keyed on the
exact runtime and flags (Gradle, Bazel); a JVM per toolchain, not per workspace (Mill's Zinc
subprocesses). What it does not take: fixed `-Xms=-Xmx` heaps (sbt), memory limits that are off by
default (Bazel), a compiler in the planner with no limit (Amper), multi-hour idle-outs for
gigabyte processes.

## 3. Measurements

Measured 2026-11-27/28 by `TestRuntimeHostsOldJk` and `TestRuntimeHostsJkd`
(`e2e/runtimehosts_bench_test.go`; raw figures in `e2e/BENCH.md`, "Runtime hosts"). Same machine
(24 threads, 30 GiB), same tree (`wip/pack-host` at `379a36c117`), each system in a private home
on a fresh copy with its own git repository. The old system is the installed Java jk
(0.60.1-SNAPSHOT) with its own private engine, store and Maven repository reflinked from the
owner's (so it downloads nothing; jkd's stores are seeded from the tree's lock); its copy builds
no native image and no IntelliJ plugin, which jkd does not build either. jkd is this branch with
the pack assembled from `wip/pack-host`. Both trees' samplers read `/proc` four times a second:
peak RSS of the whole tree at one instant, and CPU seconds of the daemon's tree (the clients use
under 2 s). Two clean runs each, alternating; other agents' work kept the load at 12–40 (24
threads). A third pair ran under a synthetic 14-thread load and is in BENCH only.

| | old jk, run 1 / run 2 | jkd, run 1 / run 2 |
|---|---|---|
| cold build: wall | 72.0 / 69.9 s | 78.9 / 48.0 s |
| cold build: CPU; peak RSS | 380 / 378 s; 3.79 / 3.19 GiB | 357 / 328 s; 2.38 / 2.45 GiB |
| warm no-op | 0.7 / 0.8 s | 1.1 / 0.4 s |
| body edit in `shared/host` | 1.8 / 5.9 s (3 modules) | 0.7 / 0.8 s (1 compile) |
| ABI edit (53–55 modules): wall; CPU; peak | 11.2 / 21.1 s; 62 / 78 s; 3.53 / 2.78 GiB | 19.6 / 16.8 s; 101 / 104 s; 2.45 / 2.58 GiB |
| whole test suite: wall; CPU | 204 / 205 s; 1,853 / 1,834 s | 112 / 115 s; 1,451 / 1,670 s |
| whole test suite: peak RSS; processes at the peak | 11.0 / 10.7 GiB; 20 / 22 | 7.7 / 6.5 GiB; 27 / 27 |
| format check (`jk format --check`) | 10.2 / 9.8 s, formatter JVM 1.19 GiB | no format lane |
| resident 1 min after the last command | 3.00 / 3.02 GiB in 4 (formatter 1.18, compiler 1.08–1.11, `.kts` host 0.40, engine 0.34) | 1.50 / 1.48 GiB in 5 (`javac` 0.85–0.87, host 0.21, two `junit` drivers 0.34, jkd 0.08) |
| resident 15 min after | 332 / 337 MiB (engine) | 78 / 77 MiB (jkd) |
| CPU while idle, minute 1 to 15 | 13.2 / 12.5 s | 10.2 / 9.3 s |
| first no-op after the 15 idle minutes | 2.4 / 2.1 s | 9.8 / 7.1 s (run 1: 9.68 s of it planning on a restarted host) |
| body edit after that | 4.3 / 3.5 s | 1.6 / 1.5 s |

jkd's run 1 had no git repository in its copy (jk's tests then fail fast instead of running git);
its test wall matches run 2's, which had one. jkd ran 18,089–18,091 cases with 63–64 failures (the harness's, `e2e/BENCH.md`); the
old system failed tests in 3 members (`jk-core`, `jk-engine`, `jk-cli`).

Where the processes are, at the peaks:
- *Build.* Old: engine 0.65–0.71 GiB, compiler 2.6–3.2 GiB (`-Xmx12288m`: it may grow to 68 % of
  RAM), the `.kts` host 0.39 GiB (resident from the first build on). jkd: `javac` worker 2.1–2.3
  GiB, pack host 0.20–0.30 GiB, jkd 65–70 MiB.
- *Tests.* Old: the compiler grows to 5.1–5.9 GiB while test compiles overlap the suites; test
  JVMs 4.2–4.8 GiB in up to 16–17, the largest 1.3–1.6 GiB (learned heaps). jkd: `javac` 3.0 GiB,
  test JVMs up to 4.4 GiB in 12 pull workers plus 2.9–3.1 GiB of single-JVM suites, the
  **`junit` drivers 1.3–1.5 GiB in 12–14** (about 110–125 MiB each), the host 0.27–0.31 GiB.

**The prototype** (`packs/java/proto/JavacWarm.java`: `shared/host` and `shared/jk-api`, 207
files with Lombok, plain javac, G1 2 GiB; two sessions of three runs):

| | wall |
|---|---|
| fresh JVM, one compile | 2.6–3.0 s |
| fresh JVM with a JEP 514 AOT cache (40 MB, one training run) | 1.9–2.1 s |
| the same compile again in a warm JVM (rounds 2–6) | 0.95–1.85 s |
| four such compiles at once in one warm JVM | 1.6–2.3 s, at 0.8–1.05 GiB RSS |

**Reading.**
- *The owner's premise is half right.* Reusing processes matters (a warm compile is about twice
  as fast as a fresh one, an AOT cache recovers about a third of the difference), and jkd already
  reuses its compiler. But the old system is not leaner: it peaks higher on every build and on
  the test run (10.7–11.0 GiB against 6.5–7.7), keeps 3 GiB resident a minute after the last
  command (jkd 1.5) and 330 MiB forever (jkd 78 MiB). Its pool of warm workers is what costs: a
  1.2 GiB formatter, a 0.4 GiB `.kts` host, a compiler allowed 12 GiB, an engine that never exits.
- *The old system is better at* the first command after an idle spell (2.1–2.4 s against 7.1–9.8 s:
  jkd restarts the pack host and re-reads every member; the engine kept its process and the last
  workspace's manifests), at formatting (jkd has none), and jkd spent 30–70 % more CPU on the ABI
  edit (62–78 s against 101–104 s; jkd's walls were 17–20 s against 11–21 s; not profiled).
- *jkd is better at* edits (0.7–0.8 s against 1.8–5.9 s), the test run (115 s against 205 s,
  less CPU), memory everywhere, and idle (it gives everything back).
- *What jkd's split costs*: a `junit` driver JVM per running test action (1.3–1.5 GiB at the test
  peak), a pack host beside the compiler (0.2–0.3 GiB at every peak and while idle), and a host
  restart after its idle-out (7–10 s of planning).

## 4. Options weighed

| Option | Build peak | Test peak | Idle | After idle-out | Risk |
|---|---|---|---|---|---|
| **A. Today** (host + `javac` worker + a `junit` driver per test action) | 2.4–2.6 GiB | 6.5–7.7 GiB | 1.5 GiB, then 78 MiB | 7.1–9.8 s no-op | measured |
| **B. One runtime host per pack and JDK** (planning, compile, jar, test driving on threads; test JVMs separate) | about 2.2–2.4 GiB (no separate host) | about 5.0–6.4 GiB (no drivers) | about 1.0 GiB, then 78 MiB | 7.1–9.8 s, or about 0.5 s with the plan cache | a compile OOM restarts planning too |
| **C. The old design**: a Java engine does everything, Go is a client | 3.2–3.8 GiB | 10.7–11.0 GiB | 3.0 GiB, then 0.33 GiB forever | 2.1–2.4 s | not polyglot: the budget, cache and scheduling for C# and TypeScript would live in a JVM |
| **D. Fresh process per action** (no workers) | lower resident, slower | — | lowest | — | a compile costs 2.6–3.0 s instead of 1.0–1.4 s (prototype); the pre-slot jkd held 11–13.5 GiB in 19–20 compiler JVMs (BENCH) |
| **B′. B, but planning stays a small separate JVM** (recommended) | 2.24 GiB cold, 2.0–2.4 GiB ABI edit (measured with the 5.7 flags) | about 5.2–6.4 GiB (no drivers) | about 0.6 GiB, then 78 MiB (planner 177 + tools host 432–441 settled, measured) | as B | one more process than B |

B's figures are A's measured ones less the measured class that disappears (the `junit` drivers'
1.3–1.5 GiB; the host's 0.20–0.30 GiB); they are not measured as such, and the class peaks
were not simultaneous, so the real saving at the tree's peak may be smaller. The plan-cache
figure is the measured no-op less its measured planning (9.68 of 9.79 s), plus jkd's warm
no-op (0.4 s).

C is rejected: it loses on memory everywhere it was measured, and it puts the language-neutral
decisions inside one language's runtime. D is what jkd had before slots, and the prototype says
what it costs per compile. Between B and B′ the difference is one process of 0.2–0.3 GiB against
coupling planning to the compiler's heap. **B′ is recommended**: its planner is measured (Serial,
192 MiB heap, 5.7: planning within 5 % of today at 175–180 MiB settled), it is what the owner
asked for in a companion process, and it keeps planning out of a compiler's OOM and GC pauses;
B is unmeasured and saves only that planner's 0.2–0.3 GiB. B stays a later experiment.

## 5. The design

### 5.1 Topology: a planner and a tools host per pack and toolchain, per jkd

A pack's runtime is hosted in two resident processes (option B′ of section 4):
- the **planner**: the pack's planning methods (`member/read`, `deps/resolve`, `plan/actions`,
  `test/collect`) on threads, in a small capped heap (Java: Serial, compact headers, 192 MiB);
- the **tools host**: every tool action of the pack on slots, sharing one heap, one JIT and one
  set of loaded classes (compile, package, drive tests, format, graph facts; Java: G1, sized from
  its lease). For Java that is today's `javac` worker taking the `junit` driver's work as well.

The rest of this section calls either a runtime host where the rule is the same.

There is one runtime host per (pack, toolchain identity, launch) per jkd, not per workspace. The
key is what the engine's compiler key was: the runtime it runs on, the pack's own jars, the
environment, the launch flags (jk-java's `JavaCompilerHost.residentKey`). Classpaths, processor paths and
workspaces are not in it; the host keeps what depends on them in its own caches (processor class
loaders are already shared this way, `ZincJavaCompiler.ProcessorLoad`).

**As built (branch `planning-host`, JK-FWEA7).** The identity is the simplest rule that keeps it
honest (`pack.hostIdentity`): the pack, its directory, the toolchain home it runs on and its
launch for the platform (argv and environment of `pack.json`'s `host`). The home is resolved from
the job's hints (`ResolveHost`, cached per hint key) when a workspace's handle has no running
process, so a job whose environment picks another JDK reaches another process; anything else that
differs (another pack directory, another launch) is another process too, and nothing is shared
between them. `pack.HostSet` owns the processes; each workspace's manager holds a handle
(`pack.Host`) that stays on the process it reached while that one runs (a background call with no
job's hints, which would resolve to jkd's own JDK, does not start a second host). Once it is gone a
call with a job's hints resolves the home again; a call without them (`project/info`, a background
graph pass) keeps the home of the process the handle reached last while that home exists
(`Host.lastHome`): two installs of one version, one named by the client's `JAVA_HOME` and one found
by discovery, otherwise gave one workspace two identities after an idle-out, and the plan cache
dropped every answer and a host was started for what it knew. Every request about a workspace names its root (`pack/3`), and the
host keeps each workspace's state under it (the Java pack: `Workspaces`, `packs/java/DESIGN.md`).
What jkd learns of a process's memory (its peak, each phase's, a raised ceiling) is the daemon's
(`<journal>/memory.json`), whichever workspace's job launches it. A host's `fetch/get` names the
workspace of the request it serves and is answered with that workspace's logins; one that names
none, the last workspace's. A plan whose host went away mid-way (a crash, a death of memory, which
may be another workspace's work) is made again once from the start on a fresh host; a second death
is the job's error, naming how the host ended. In-process hosts (the Go and node packs) stay one
per workspace's manager: there is no process to share, and their state is per workspace by
construction. A host only one workspace used is stopped when that workspace's manager shuts down;
one others use goes on serving them.

What stays a separate process, and why:

| Process | Why separate |
|---|---|
| Test JVMs, `jk run` | User code: `System.exit`, static state, threads it leaves, JVM-wide properties, native crashes, its own JDK and flags. Never in the host. |
| A runtime host on another toolchain | A member pinned to a JDK the host does not run on (newer than the host's, or a vendor pin that `--release` cannot stand for). Same jars, same contract, its own key. |
| A tool that declares isolation | A tool known to leak or crash (native-image, a processor that leaks class loaders, a third-party plugin): `reuse: single` or a pool of its own, as today. |
| jkd | Owns everything durable; a host crash costs only its memos and its in-flight actions, which jkd re-runs once on a fresh host (the engine's compiler revive rule). |

Why two and not one or many: the planning side is small and latency-bound, the tool side large
and throughput-bound, and the measured collectors differ by role (5.7: Serial for a capped
planner, G1 for the compiler). Putting the test drivers, the jar writer and a formatter on the
tools host's slots instead of their own JVMs is where the memory is (1.3–1.5 GiB of drivers at the
test peak). One process for both (option B) would save the planner's 0.2–0.3 GiB more; it is
possible because the durable state is in Go (a host that exits on OOM loses nothing jkd cannot
rebuild), and is left as a measured experiment for later. The figures in section 3 say what the split costs: 0.2–0.3 GiB for the separate host at every
peak and while idle, 1.3–1.5 GiB of driver JVMs at the test peak, and a second JIT warm-up.

### 5.2 Who decides what

The Go core decides, for every language, with no language word:
- **when and how much runs**: scheduling, run slots, the lease ledger, admission, the memory
  budget (one per host machine, shared by every jkd as today);
- **process life**: start on first use, trim after idle, idle-out, restart after a death, replay of
  in-flight actions once, shedding idle hosts under pressure (PSI, as `HostPressure`; to be wired:
  `ShedFor` exists and has no caller), containment (cgroups, `oom_score_adj`);
- **the cache**: action keys, outputs, replay, and the plan cache (5.4).

The runtime host decides only what needs the runtime: how to run a compile on its threads, what
it keeps in memory between requests (memos keyed by file stamps, class loaders, file managers'
jar indexes), and how to give memory back when told (`worker/trim`).

Is that an "engine-lite"? It is today's pack host plus the workers' execute method, and nothing
durable. Its state, and how long it lives:

| State | Kept until |
|---|---|
| Members read, the lock's rows, sibling closures (stamped) | a stamp changes; dropped for every workspace but the last used at trim level `drop` |
| Processor and plugin class loaders (by path digest), `ct.sym` and jar indexes | LRU of a few paths; dropped at `drop` |
| Zinc stamps and producer caches | dropped at every trim (as the engine's compiler did) |
| JIT code, loaded classes | the process's life (this is the warmth worth keeping) |

### 5.3 Reuse, sizing and giving memory back

- **Threads, not processes, for tool work.** A compile, a jar, a test suite's driving, a format
  run is a slot on a host thread. The host accepts slots per pool in its hello (today's
  `concurrency`), and jkd leases memory per slot in use rather than per process up front.
- **Heap.** One elastic heap: G1 with compact headers and 8/2 GC threads, `-XX:MaxRAM=<budget>`,
  `MaxRAMPercentage=70`, periodic collection 30 s, `MaxHeapFreeRatio=30`, `MALLOC_ARENA_MAX`
  small (5.7 has the measured choice per role; a separate planner, B′, is Serial at 192 MiB). The lease follows the host's reported RSS (`worker/report` every second
  while busy, which the contract already says and the Java side does not do), not a fixed size.
- **Trim, two levels.** After 5 s idle, `gc` (collect; G1 uncommits). After the settle time
  (30 s, the engine's `HeapTrim.SETTLE`) or under pressure, `drop` (memos of other workspaces,
  class-loader caches, Zinc stamps, then collect and trim the native heap).
- **Idle-out.** 10 minutes for the runtime host (today's linger), 3 hours for jkd (since 2026-12-10: ten minutes after jkd last held a client, a job, a host, a worker, a graph in memory or an HTTP request; `docs/plan.md`, Status). The old engine
  never exited and kept 330 MiB for it; jkd idles at 78 MiB. What made the idle-out expensive is
  the 7–10 s of planning on a fresh host, which the plan cache (5.4) takes off a no-op; an edit
  after an idle-out then pays only a fresh compiler (1.6 s measured for a body edit). With the
  plan cache the default can stay short; without it, 30 minutes would be the better trade.
- **Start-up.** A JEP 514 AOT cache per (host jars, JDK), recorded once in the background as the
  engine does (`WorkerAotCache`), mapped on every later start. The prototype: a fresh javac
  JVM's compile 2.6–3.0 s, with the cache 1.9–2.1 s, warm 1.0–1.4 s; not measured on the pack
  host's planning, which is where the 7–10 s after an idle-out went.
- **Test JVMs** (the owner's constraints, fixed): a test JVM runs on the JDK its member asks for;
  a crash, an OOM, a hang or a `System.exit()` in one suite cuts no other suite and the result names
  the suite and case; jk does not choose or tune the collector; pooling across suites is not
  assumed safe. jk's own launcher, Surefire, Gradle, Mill and Bazel all fork per suite or per
  module and reuse a JVM only within one run of one suite (2b); reuse across suites carries
  environment variables, system properties, `user.dir`, static state, class loaders and threads
  from one suite into the next, and its failures are silent and order-dependent. So no reuse.
  What jk adds to a test JVM today (`CaseRun.argfile`, `Planner.forkSpec`): `-Xmx384m` unless the
  suite sets a heap (the size the lease charges; it does not change the collector, G1 stays the
  default on this host); `-Djava.io.tmpdir` and `-Djqwik.database` under a per-suite temp root;
  `-Duser.dir`; a JFR recording (`SuiteReads`, to key what the suite read); jk's launcher's
  `SandboxJvmFlags` (`--enable-native-access=ALL-UNNAMED`, JUnit extension autodetection, jk's
  `@TempDir` factory and cleanup mode, jk's test cache and store properties); `-Djk.<worker>.plugin.jar`;
  the fork spec's `-ea`; the suite's own `jvm-args`. The e2e harness adds `-Duser.home` through
  `JAVA_TOOL_OPTIONS` (harness only; it causes 22 of the 60 failures). What should go: the
  `SandboxJvmFlags` and `-Djk.*` properties for a workspace that is not jk's own (they are jk's
  test conventions, and JUnit autodetection changes behaviour for anyone); `JAVA_TOOL_OPTIONS` in
  the harness, once the private home can be given another way. What stays: the heap (admission
  needs a number; Gradle and Bleep set one too), the temp root and `user.dir` (isolation), `-ea`
  (the fork spec asks for it), the recording (the cache key's correctness).
  The levers that remain, and what they are worth on this tree: how many JVMs run at once (12
  pull workers plus 10–11 single-JVM suites at the peak, two run slots each); the split (by class
  over pull workers for suites of 30 s or more, slowest first, as now); start-up per JVM (the
  argument file is already used; an AOT cache recorded per suite classpath would leave the
  collector alone, not measured); and the driver: today a 110–125 MiB JVM per running suite
  (1.3–1.5 GiB at the peak), which becomes a thread of the runtime host. The test peak, class by
  class (classes peak at different instants, so they do not add up to the tree's 6.5–7.7 GiB):
  pull workers ≤ 4.4 GiB in 12 (about 370 MiB each), single-JVM suites ≤ 2.9–3.1 GiB, the `javac`
  worker 3.0 GiB (test compiles overlap the first suites), `junit` drivers 1.3–1.5 GiB, the host
  0.27–0.31 GiB, what the tests start (git, node, helper JVMs) about 1 GiB. The drivers are the
  one class the design removes; the compiler's share falls a little with the collector choice (5.7).
- **No persistent test driver process.** Driving a suite (list, queue, read JFR, report) is a
  thread of the runtime host, bounded by a slot.

### 5.4 The no-op after idle

Both systems pay for an idle-out on the next command (section 3): jkd restarts the host and
reads every member again; the engine had dropped its memos. jkd can avoid the host entirely on a
no-op: the plan is a function of the manifests, the lock, the pack's version and the job's
planning environment, all of which jkd can stamp. Caching `plan/actions` (and `member/read`) in
the core under those stamps lets a no-op after any idle run without a runtime host, and makes a
short idle-out cheap. The pack declares which files its plan reads (it already declares its
manifest and lock names); a pack that cannot say opts out.

### 5.5 Contract changes (`protocol/`, `docs/writing-a-pack.md`)

All additive within `pack/1`, no language words:
1. **A host that serves pools.** `WorkerLaunch.servedBy: "host"` (or the host descriptor's
   `serves: ["javac", "junit"]`): jkd sends that pool's `worker/execute` to the host process over
   its existing connection. The host's describe answer carries per-pool `concurrency`. Pools not
   served by the host keep today's separate processes.
2. **Scope.** `host.scope: "daemon" | "workspace"` (default `workspace`, today's behaviour). A
   daemon-scoped host gets `workspaceRoot` on every request instead of once in `pack/describe`.
3. **Memory per slot.** `memory.baseBytes` for the process and `perSlotBytes` per pool; jkd grows
   and shrinks the host's lease as slots are taken and returned, and a slot may name extra bytes
   for the child processes it starts (a test action's JVMs, today `cost.memoryBytes`).
4. **Trim levels and hints.** `worker/trim {level: "gc" | "drop"}`; the descriptor may set
   `trimAfterMs` and `settleMs`; `idleMs` stays.
5. **Reports.** `worker/report` at least every second while busy (already the rule; the Java side
   must follow it), so the ledger charges RSS, not a guess.
6. **Plan stamps.** `plan/actions` answers the files and variables the plan read (`planReads`),
   so jkd can reuse a plan without the host (5.4).

**Measured (branch `solid`, 2026-11-28, `e2e/BENCH.md` "Branch `solid`").** Item 1 exists as
`WorkerLaunch.servedBy: "host"` (`internal/pack/worker.go` `hostServed`, `TestHostServesItsPool`): the
host's own connection carries worker/hello and worker/execute, the worker takes no lease of its own
(the host's follows the one process's RSS), and closing it leaves the host. The Java pack serves its
tools pools so under `JK_PACK_JAVA_ONE_HOST=1`, launched with the compiler's flags (a pack.json
variant; not the default). Two alternating pairs on jk's tree, loads 10–29: merged saves 190–230 MiB
at the cold peak and 390–740 MiB at the test peak, walls level, except one merged ABI edit at twice
the split's wall, unexplained. Recommendation: make merged the default for the Java pack once a
quiet machine confirms the ABI edit is level (three pairs), keeping the split launch behind the
same switch; until then the split stays. The cost of merging is the planner on a G1 heap sized for
compiles while it is the only role in use, which the plan cache (5.4) and the 10-minute idle-out make
rare, and one crash taking both roles, which jkd recovers from as it does a host's today.

### 5.6 The same shape for C# and TypeScript

**C#/.NET.** The runtime host is a .NET process that evaluates projects (the MSBuild API: the
expensive, cacheable part of a .NET build) and compiles with Roslyn in process
(`Microsoft.CodeAnalysis`), sharing metadata references across compiles the way the JVM shares
jar indexes. Roslyn's own answer is the same shape: `VBCSCompiler`, a resident compiler server
shared by every `csc` call, which exits after an idle keep-alive of 10 minutes
(`ServerDispatcher.DefaultServerKeepAlive` in dotnet/roslyn) and which is "always safe to kill"
(`docs/compilers/Compiler Server.md` in dotnet/roslyn). MSBuild keeps worker nodes 15 minutes
after a build (`MSBUILDNODECONNECTIONTIMEOUT`, 900 s in its source). Separate processes: test
hosts (`testhost` per test assembly per run, as `dotnet test` does; same reuse rule as JVM
tests), and a host per SDK when a `global.json` pins another. Analyzers and source generators load
in `AssemblyLoadContext`s, the analogue of processor class loaders. Heap: Workstation GC,
`GCHeapHardLimit` from the lease, `GCConserveMemory`; trim is `GC.Collect` with compaction. A
resident Roslyn host should stay on workstation GC (the default, `DOTNET_gcServer=0`): server GC
keeps a heap per core, the analogue of ZGC's and Shenandoah's doubled peaks in 5.7, and .NET 9's
DATAS only partly offsets it. The knobs map one to one: `DOTNET_GCHeapHardLimit` for `-XX:MaxRAM`,
`GCConserveMemory` for the free ratios, `DOTNET_GCgen0size` for `-Xmn`; start-up
is ReadyToRun images. Where it does not carry: MSBuild tasks can run arbitrary user code in the
evaluating process, so a project with custom tasks is user code and needs its own process.

**TypeScript/Node.** The runtime host is a Node process holding `tsc`'s incremental builder
programs (the `tsbuildinfo` state in memory, as `tsc -b --watch` and `tsserver` keep it). Threads
are `worker_threads`, which do not share a heap: a host gains JIT warmth and its own caches, not
one heap for parallel compiles, so for parallel type-checking the gain over separate processes is
small. TypeScript 7 (the native port) is a multi-threaded native binary: it fits "exec" or a
plain worker, and its warm state is its own. Test runners (Vitest, Jest) already reuse worker
processes across test files with a fresh module graph per file (`isolate`); jkd runs them as one
action per member, delegate depth, and lets the runner own its pool. Heap: `--max-old-space-size`
from the lease (each worker thread its own `resourceLimits.maxOldGenerationSizeMb`, since worker
threads do not share a heap); trim is `global.gc()` under `--expose-gc`; start-up is Node's
compile cache. Jest recycles a worker past `workerIdleMemoryLimit`; Vitest forks by default with
a fresh module graph per file.

**As built for TypeScript (2026-12-11).** The node pack's TypeScript host (`packs/node/tshost`) is
a worker pool, `node/ts`, with no code of its own in the core: one Node process per workspace
(`scope: "workspace"` in the pool's launch, so the pool's identity and its remembered memory carry
the workspace root), on the Node the project's members are bound to, loading the project's own
TypeScript from its `node_modules`. jkd starts it for a member's `tsc --noEmit` script (its
type-check step), keeps it warm between builds (idle-out ten minutes; `JK_PACK_HOST_IDLE_MS` sets
it, as for the pack hosts), trims it after each run (`gc`) and when memory is wanted (it drops its
programs and asks to retire), and runs an execution whose host died of anything but memory once
more on a fresh one (`core:worker-replay`, for every worker pool). Its ceiling is
`--max-old-space-size=${memoryMiB}`: 4 GiB, or half of a smaller budget, never under 256 MiB, of
which it reserves nothing up front: the type-check action names its first reservation
(`cost.reserveBytes`: 512 MiB and 1 MiB per source file), and jkd's book replaces it with the
peak it learns. A death of its heap limit (`JavaScript heap out of memory`, `aborted`, `killed`)
runs the check again at twice the ceiling, a warning. No `worker_threads`: one isolate holds the
workspace's programs and shares parsed declaration files among projects of the same
parse-affecting options; executions queue on its one thread. What `gc` gives back is the JS heap,
not the resident set: V8 keeps the pages it committed and malloc its arenas (a ky check: heap
used 167 MiB to 29 MiB with its program dropped, resident 343 MiB to 338 MiB), so the host gives
memory back by retiring when asked. TypeScript 7 (the native compiler) runs its `tsc` as a child
per check (cold each time); its exact facts come from its API session, the native `tsc --api` a
child of the host (`typescript.md` section 8, "TypeScript 7.0's own API").

What carries over unchanged: the core's decisions (slots, leases, trim, idle-out, replay,
containment), the reuse rule for user code, the plan cache. What does not: "threads share one
heap" holds for the JVM and .NET, not for Node.

### 5.7 Collectors and flags, per role (measured)

`TestRuntimeHostsGC` (prototype): a wrapper JDK whose `java` swaps the collector and heap-shape
flags of the pack host and the `javac` worker only (test JVMs and the `junit` driver run as
asked), on jk's tree: cold build, no-op, body edit, ABI edit, and the resident size 60 s after
(both trimmed). Two runs per cell, same machine, load under 5. Ranges are the two runs; raw rows
in `e2e/BENCH.md`, "Runtime hosts: collectors". Host and compiler cells were paired (8 pairs);
the compiler dominates cold and ABI walls and peaks, the host the plan phase and its own RSS.

The compiler (`javac` worker, 24 slots):

| collector and flags | ABI edit wall; CPU | ABI peak (worker) | cold wall; peak (worker) | settled 60 s after |
|---|---|---|---|---|
| G1, `MaxHeapFreeRatio=30`, periodic 30 s (today) | 15.9–16.9 s; 97–100 s | 2.04–2.16 GiB | 38–42 s; 2.06–2.09 GiB | 418–427 MiB |
| the same + compact headers | 15.9–16.5 s; 104 s | 1.73–2.04 GiB | 38–39 s; 1.78–2.05 GiB | 428–481 MiB |
| the same + COH + `ParallelGCThreads=8 ConcGCThreads=2` | 15.3–16.8 s; 83–93 s | 1.59–2.30 GiB | 39–45 s; 1.96–2.14 GiB | 432–456 MiB |
| Parallel + COH | 14.5 s; 85–87 s | 1.67–1.73 GiB | 38 s; 1.36–1.37 GiB | **1,366–1,438 MiB** (never shrinks) |
| Serial + COH | 17.7–18.0 s; 79–82 s | 1.42–1.48 GiB | 44–45 s; 1.25–1.27 GiB | 517–523 MiB |
| ZGC (generational) + COH | 16.0–16.2 s; 94–95 s | 4.33–5.22 GiB | 40–41 s; 3.94–4.60 GiB | 2,403–2,678 MiB |
| Shenandoah + COH | 16.0–16.1 s; 72–74 s | 4.28–4.41 GiB | 45 s; 4.24–4.35 GiB | 649–695 MiB |
| the old engine's compiler flags (G1, `MaxRAMPercentage=68`, `-Xmx12288m`) | 15.0–15.2 s; 87–88 s | 2.45–2.62 GiB | 38–39 s; 2.42–2.75 GiB | 677–712 MiB |

The host (planning 65 members; the cold plan phase includes the JVM's start):

| collector and flags | cold plan | warm plan (no-op) | host peak; settled |
|---|---|---|---|
| Serial, `-Xmx512m -Xmn48m`, free ratios 10/30, native trim 5 s (today) | 8.3–9.0 s | 255–260 ms | 275–300; 196–204 MiB |
| the same + compact headers | 8.4 s | 256–260 ms | 291–300; 198–200 MiB |
| Serial + COH, **`-Xmx192m`** | 9.0–9.2 s | 264–272 ms | 247–263; 175–177 MiB |
| Serial + COH, **`-Xmx128m`** | 8.9–9.2 s | 270–271 ms | 234–248; 178–181 MiB |
| the old engine's flags (Serial, `-Xmx486m`, ratios 10/25, `-XX:-ShrinkHeapInSteps`, `CICompilerCount=4`, `-Xss512k`, COH) | 11.8–12.3 s | 274–294 ms | 445–463; 189 MiB |
| G1 + COH | 7.7–9.4 s | 241–243 ms | 436–462; 180–183 MiB |
| Parallel + COH | 8.3–8.5 s | 253–257 ms | 346–351; 264–268 MiB |
| Serial + COH, C1 only (`TieredStopAtLevel=1`) | 13.6–13.7 s | 300–310 ms | 149–184; 163–164 MiB |

What I pick, per role:
- **Host (planning, small heap): Serial, compact headers, `-Xmx192m`** (free ratios 10/30, native
  trim 5 s, `MALLOC_ARENA_MAX=2` as now). 192 MiB holds the 65 members' models, the lock's rows and
  the sibling closures (the heap held 30–136 MiB live, BENCH "compiler JVMs"); it plans the tree
  within 4–6 % of today's 512 MiB heap warm (264–272 ms against 255–260) and 1–10 % cold, at 25–40
  MiB less resident. 128 MiB also fits, with no further saving. G1 and Parallel cost 150–250 MiB
  more for no planning gain; C1-only saves 100 MiB for 20–60 % slower planning; the old engine's
  flags plan 40 % slower cold (fewer compiler threads, smaller stacks). Measured as a separate
  process; merged with the compiler (option B) the planner shares the compiler's G1 heap and this
  row does not apply, which is one more reason B′ stays open.
- **Compiler (allocation-heavy, 24 threads, gigabytes): G1, compact headers, 8 parallel and 2
  concurrent GC threads**, free ratios 10/30, periodic collection 30 s, heap 70 % of its lease.
  It takes 13–15 % less CPU than today on the ABI edit at the same wall, peaks no higher, and
  shrinks to 430–455 MiB after a trim. Parallel is 1–2 s faster and peaks lower but keeps 1.4 GiB
  for as long as the worker lives (it did not shrink after `worker/trim`'s `System.gc()`); it would
  fit only with a short idle-out. Serial peaks lowest and spends least, and is 10–15 % slower.
  ZGC and Shenandoah double the peak. The old engine's compiler flags (`-Xmx12288m`) peak 15–25 %
  higher and keep 60 % more settled.
- **Test JVMs: the JVM's default collector** (the owner's rule), heap 384 MiB unless the suite
  sets one.
- **Not measured** (no time in this run): `SoftMaxHeapSize` on G1, `MALLOC_ARENA_MAX` on the
  compiler beyond BENCH's earlier "no difference two noisy runs could show", an AOT cache on the
  host or the worker (the prototype measured plain javac), class data sharing for test JVMs, the
  15-minute resident per cell (every cell's host and worker idle out at 10 minutes, so it is jkd
  alone, 77–78 MiB, whatever the flags).

## 6. Targets

Each target is tied to the measurement it is derived from. The flag rows are measured in the
matrix (5.7); the rest are derived and not measured as a whole.

| | today (jkd, measured) | target | from |
|---|---|---|---|
| cold build | 38–45 s (48–79 in the full rounds), peak 2.3–2.5 GiB | same wall, peak ≤ 2.3 GiB | measured: 2.24 GiB with the 5.7 flags (c8, two runs) |
| warm no-op / body edit | 0.4–1.1 s / 0.7–0.8 s | unchanged | |
| ABI edit | 15–20 s, 97–104 CPU-s | ≤ 17 s, ≤ 85 CPU-s | measured: 15.6–16.8 s, 83–85 CPU-s with the 5.7 flags; the old engine's 62–78 s is not reached |
| whole test suite | 112–115 s, peak 6.5–7.7 GiB | same wall, peak ≤ 6.0 GiB | the drivers' 1.3–1.5 GiB gone |
| resident 1 min after | 1.5 GiB in 5 | ≤ 1.0 GiB in 3 (jkd, planner, tools host) | drivers' 0.34 GiB gone; planner 177 MiB at 192 MiB heap (measured) |
| resident 15 min after | 78 MiB | 78 MiB | unchanged |
| first no-op after 15 idle minutes | 7.1–9.8 s | ≤ 0.5 s, no JVM started | plan cache: planning was 9.68 of 9.79 s |
| first body edit after idle-out | 1.5–1.6 s | ≤ 1.2 s | AOT cache, prototype 2.6–3.0 → 1.9–2.1 s |

The honest alternative: on the measured axes jkd plus a runtime host already matches or beats
the old engine except four: client start (×3, not addressed here), the first command after an
idle-out, CPU on a wide recompile, and formatting. The first command after an idle-out (2.1–2.4 s against 7.1–9.8 s) is
recoverable only with the plan cache; without it, only by never letting the host go, which costs
jkd 0.2–1.1 GiB resident (the host, and the compiler if it stays too) where it now keeps 78 MiB. CPU on a wide recompile is 30–70 % above the old engine's today and
10–35 % above with the 5.7 flags; the rest is not explained (Shenandoah reached 72–74 s at twice
the memory, so part of it is GC work). Formatting has no lane yet; the old engine's warm formatter took 10 s and
kept 1.2 GiB for ten minutes, and a formatter on a runtime host's thread should cost its heap
only while it runs (not measured).

## 7. Implementation plan

Each step ends with the full check list green and a measurement in `e2e/BENCH.md`
(`TestRuntimeHostsJkd` and `TestSelfHostJavaTree`).

1. **Test driving on threads.** One `junit` driver JVM takes several test actions at once
   (`concurrency` > 1, `CaseRun` on a thread per suite, the JFR reads bounded by a semaphore).
   It needs one contract item first: an execution's lease for the child JVMs it starts, separate
   from the driver's own size (5.5 item 3; today the test action's whole cost becomes the
   driver's size). Measure: whole-suite peak and wall; expected 1.1–1.3 GiB off the drivers'
   class peak.
2. **Plan cache in the core** (5.5 item 6): a no-op without a host. Measure: the no-op after a
   15-minute idle (7.1–9.8 s today).
3. **One tools host** (contract 5.5 items 1, 3, 4, 5): one process serves the `javac` and
   `junit` pools (and later a formatter); the planner takes Serial, compact headers, `-Xmx192m`;
   the tools host G1 with compact headers and 8/2 GC threads (5.7). Measure: build and test
   peaks, process count, idle resident.
4. **Test-JVM OOM ladder**: a suite that died of heap exhaustion runs again at double the heap,
   up to three times (the engine's `HeapLadder`). Measure: a fixture suite that needs 600 MiB.
   Built (branch `lean2`), and since branch `leaseslearn` remembered: jkd keeps where the ladder
   ended and the test JVMs' peak, and the next run starts there (`docs/design/leases.md`).
5. **Daemon scope** (item 2) and pools keyed without the workspace. Measure: two workspaces built
   one after the other (processes and resident).
6. **AOT cache** for the host, recorded in the background after the first settled idle. Measure:
   first command after an idle-out.
7. **Pressure shedding wired** (`ShedFor` from PSI) and the idle-out default decided from the
   measured restart cost.

## 8. Open questions for the owner

1. **A small separate planner (B′, recommended) or one JVM for planning and tools (B)?** B′ is
   measured and is the capped Serial companion you asked for; B would save its 0.2–0.3 GiB and one
   process, coupling planning to the compiler's heap and pauses. Worth a later experiment?
2. **Daemon scope.** One host serving every workspace (as the engine did) needs per-workspace
   memos and their eviction (the engine's `MemoTrim`/`switchedWorkspace`). Worth it if you build
   several workspaces at once; not measured here (one workspace).
3. **Idle-out.** 10 minutes with the plan cache, or 30 minutes without it? The old engine never
   exited; is 330 MiB held forever acceptable to you on a laptop?
4. **Plan cache.** It needs every input of a plan to be stampable by jkd (manifests, lock,
   environment the plan reads, the pack's version). A plan that resolves over the network is not;
   should such a plan bypass the cache, or be keyed on the lock alone?
5. **Test JVM reuse.** I recommend never across suites. An opt-in per suite
   (`[java.test] reuse = true`) would save JVM starts for suites of many small classes; worth it?
6. **Learned test heaps.** The old engine learned heaps and its test JVMs peaked larger (largest
   1.3–1.6 GiB against jkd's 0.6 GiB at a fixed 384 MiB heap). Keep the fixed default with an OOM
   ladder, or learn? *Answered (owner, 2026-11-29, JK-A0T07): learn, in jkd for every runtime;
   `docs/design/leases.md`. The fixed 384 MiB stays the first offer; the ladder's outcome and the
   measured peak are remembered.*

## 9. Prototypes

- `e2e/runtimehosts_bench_test.go` (`TestRuntimeHostsJkd`): the
  measurement harness of section 3. Opt-in (`JK_E2E_RTBENCH=jkd`), skipped otherwise.
- `packs/java/proto/JavacWarm.java`: the same sources compiled in a fresh JVM, with and without
  an AOT cache, and repeatedly in one JVM.
- `TestRuntimeHostsGC` (same file as the harness, `JK_E2E_RTBENCH=gc`, `JK_RTB_CELL`,
  `JK_RTB_HOST`, `JK_RTB_JAVAC`): the collector matrix of 5.7, through a wrapper JDK that swaps the
  host's and the compiler's flags and leaves every other JVM alone.
