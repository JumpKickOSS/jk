# jk against plain go, on this repository

Measured 2026-11-26 by `TestBenchRepository` (`TMPDIR=/var/tmp/... JK_E2E_BENCH=1 go test -run
TestBenchRepository -v ./e2e`). AMD Ryzen 9 7900X (24 threads), Linux 7.3, btrfs on NVMe, Go 1.27.3.
The tree measured is a copy of this repository's working tree (about 40 packages with tests, 1,963
test cases), made by the test in a temporary directory. `jk`, `jkd` and `jk-gocacheprog` are built
from the same tree; every run uses `GOPROXY=off GOTOOLCHAIN=local`, dependencies already in the
module cache. Plain go and jk each get their own empty `GOCACHE` (and jk its own empty jk home), so
"cold" is cold for both. Warm is the median of 5 runs. The one-file edit appends a comment to
`internal/cas/digest.go` (a package most of the repository imports).

`jk build` runs, for the one Go member, `go build ./...`, `go vet ./...`, `go build -o` for each
of the 4 main packages and `go test` per package (about 40 test actions), under one scheduler. The
plain go baseline is the sequential equivalent: `go build ./... && go vet ./... && go test ./...`.

| Command | cold | warm no-op (median, min–max) | one-file edit |
|---|---|---|---|
| `go build && go vet && go test ./...` | 33.88 s | 1.013 s (1.012–1.025) | 3.86 s |
| `jk build` | 39.02 s | 1.041 s (1.035–1.166) | 1.93 s |
| `go test ./internal/cas` | 0.10 s* | 0.095 s (0.095–0.096) | 0.17 s |
| `jk test -m internal/cas` | 0.13 s* | 0.126 s (0.125–0.131) | 0.35 s |

\* Run after the row above it, so the package was already compiled: "first run", not cold.

## Machines

Every table below names the machine by role. All are Linux unless stated.

- **The workstation**: AMD Ryzen 9 7900X, 24 threads, 30 GiB, Fedora 45, btrfs on NVMe. Shared: other workers' runs
  beside these (the one-minute load is stated per row).
- **The quiet box**: a container on a shared i7-12700H host (P- and E-cores), capped at 7 CPUs by cgroup (20 visible),
  about 20 GiB. Loads are host-wide.
- **The second quiet box**: a second container of the same kind on that host (7 CPUs, about 20 GiB).
- **The macOS test host**: Apple M4 (10 cores), 16 GiB.
- **The Windows test host**: Intel i7-12700H (14 cores, 20 threads), 32 GiB, Windows 11 Pro.
- **The signing host**: WSL (Ubuntu 26.04, 8 CPUs, 12 GiB) on a Windows machine.

## Reading

- **Warm no-op overhead of jk over raw go: +28 ms on the whole build (1.041 s against 1.013 s,
  +3 %) and +31 ms on one package's tests (0.126 s against 0.095 s, +33 %).** It is the client
  start and its round trip to the resident `jkd`, a stat of every file the workspace fingerprint
  and the cached `go list` answer stamp (about 400 files), one `go` process per action (the action
  cache answers build, vet and link; test actions always run `go test`, whose own cache, kept in
  jk's CAS through `GOCACHEPROG`, answers `(cached)`), and reading each test report back.
- The first working version measured +140 ms on the one-package case: the Go pack ran `go list
  -deps -test ./...` (0.12 s here) on every plan. The pack now caches the answer per member and
  reuses it while a stat fingerprint holds (go.mod, go.sum, every listed file of every local
  package, every package directory and its ancestors up to the module root). An edit invalidates
  it, which is most of jk's extra cost on the one-package edit (0.35 s against 0.17 s).
- **Cold, jk is 5.1 s (15 %) slower** on the whole build. Every compile result goes through
  `GOCACHEPROG` into the CAS (internal/gopack/BENCH.md measured that at 3 to 12 % on its own), and
  each of the ~40 test actions is its own `go test` process, where `go test ./...` shares one.
- **After a one-file edit, jk is about twice as fast (1.93 s against 3.86 s).** This is the
  scheduler, not the cache: jk runs build, vet, the links and the affected tests at the same time,
  where the baseline chain runs `go build`, then `go vet`, then `go test` one after another. Links
  of main packages that do not import the edited package stay action-cache hits.
- `jk build` of this repository from cold, end to end, including every test: 38.9 s in
  `TestRepository` (39.0 s here).

## Not measured

macOS and Windows; a remote cache; the TCP transport; machines with fewer cores, where
running ~40 test processes side by side helps less.

# The code graph, on this repository

## Before (2026-11-26, `41a5898`)

Measured by the old `TestCodeGraphOnRepository`, one run, other agents building at the same time
(±20 %). `jk code …` against a fresh `jkd`, empty jk home, empty `GOCACHE`; 636 tracked files.
Every question went through `Settled` under a 60 s timeout.

| What | Time |
|---|---|
| `jk code status --refresh` from nothing: syntactic index (1.4 s inside the daemon) plus every exact pass (host, then linux/darwin/windows/freebsd/solaris/plan9 for the files only they build, a build-tag pass, the nested testdata modules), cold `GOCACHE` | 70.7 s |
| `jk code usages Store.PutBytes` after that (client start, refresh with nothing changed, query, render) | 30 ms |
| `jk code usages` right after a one-file edit (refresh, the member's exact pass again, query) | 4.1 s |
| `jk code status` after `jkd` was stopped (new daemon, table and snapshot loaded, no walk) | 29 ms |
| first `jk code usages` after that restart (refresh rebuilds the linker from cached fragments and re-runs the member's exact pass) | 2.9 s |
| `jkd` RSS with the graph loaded (55.5k nodes, 285k edges) | 381 MiB |

## After (2026-11-27)

Measured by `TestBenchCodeGraph` (`TMPDIR=/var/tmp/... JK_E2E_BENCH=1 go test -run TestBenchCodeGraph
-v ./e2e`), through the real `jk`, `jkd` and `jk-gocacheprog` built from this tree, on a copy of the
working tree (682 tracked files), each arm with a fresh jk home and an empty `GOCACHE`. Same machine
(Ryzen 9 7900X, 31 GiB, Fedora 45, btrfs on NVMe, go1.27.3); another agent was building at the same
time: load average 14 at the start of the run, ~10 during the after-build arm, so figures are good to
about ±25 %. Two runs of the cold arm (the first earlier the same night at load 1–4) agree within
that; the table gives the second, and the first where it differs. jkd's soft memory limit was 1,946
MiB (auto: a sixteenth of 31 GiB), which no phase reached.

| What | Before | After |
|---|---|---|
| First `jk code usages Store.PutBytes` on a never-indexed tree (client wall) | 60 s, then syntactic, 1 use | **2.37 s** (2.23 s first run), tier `syntactic`, **24 of 24** uses, `complete false`, note "exact pass running 250ms (no earlier pass to estimate from): ask again shortly for the type-checked answer" |
| …of which the syntactic index inside jkd | 1.4 s | 2.11 s (682 files parsed) |
| First exact pass, cold `GOCACHE` and empty `GOCACHEPROG` cache (landed after the answer / its wall in the log) | 70.7 s (and blocked the question) | **17.2 s / 17.5 s** (19.4 / 19.6 s first run); in the pack 16.8 s, applying 0.63 s |
| Same question once the pass landed | 30 ms | **13 ms**, tier `exact`, 24 uses, `complete true` |
| Query latency, client wall, median of 7 (`usages`, `find Put*`, `impact --hops 2`) | — | 10.8 / 10.9 / 10.9 ms |
| One-file edit in `internal/cas` (a new caller), next answer | 4.1 s (waited for the pass) | **266 ms** then 36 ms, tier `mixed`, the new caller found (25 uses); exact **2.0–2.2 s** later (pass wall 1.99–2.02 s, of it 1.94–1.97 s in the pack) |
| Edit of a leaf main package (`cmd/jk-gocacheprog`), next answer | — | 42 ms, tier `mixed`; exact 0.77 s later (pass 0.56 s) |
| First exact pass right after a cold `jk build` (the build's `GOCACHEPROG` cache warm) | not measured | 13.2 s before the pass used the build's go binary; **6.9 s landed / 7.2 s wall** after (below) |
| Restart: `jk code status` (daemon start, table + snapshot) | 29 ms | 27 ms |
| Restart: first `jk code usages` | 2.9 s | **31 ms**, tier `exact`; second 12 ms |
| Restart: first edit (linker rebuilt from cached fragments) | — | answer 734 ms, tier `mixed`; exact 2.4 s later |
| `jkd` RSS idle, nothing indexed | 10.8 MiB (older figure) | 24 MiB |
| …peak during the first index and exact pass (sampled every 50 ms) | — | 926 MiB (947 first run; 875–896 MiB in the after-build arm) |
| …settled, 3 s after the pass | 381 MiB (graph loaded) | **203 MiB** (206 first run) |
| …after a restart and two questions (snapshot only, no linker) | — | 75 MiB |
| …after an edit and its pass (linker rebuilt) | — | 178 MiB |
| …after the idle linker drop (2 min without a question) | — | 115 MiB |

## Reading

- **No question waits for the exact tier any more.** `internal/front` answers through
  `graphsvc.Answer`: a refresh (milliseconds once indexed), then at most a one-second look at a pending
  pass, none when the pass is expected to take longer. Every answer says its tier and, while a pass
  runs, its progress and when to ask again, in `jk code` text, `-O jsonl` (`tier`, `passes`,
  `askAgainMs`, `note`), the `graph/*` results and the MCP tools' last line. Recall on the first
  answer is the syntactic tier's (24 of 24 here), graded and never called complete.
- **The pass after an edit is not waited for when it is slow.** The estimate for a daemon's later
  passes is now the last later pass (`LaterWall`), not the first (cold) one; with no later pass yet
  the answer takes the short look. An edit to `internal/cas` (imported by most packages) changes its
  export data, so go list recompiles dependents' export data and the extractor re-checks them: ~2 s,
  more than the 0.4–0.7 s graphsvc/BENCH.md measured in-process for narrower edits. A leaf edit is
  0.56 s. Not profiled further.
- **After `jk build`**, the exact pass now runs go list with the build's `GOCACHEPROG` and, after this
  run showed 13.2 s, with the go binary the member's last plan was bound to (it had used the newest
  installed go, a different version, so no compile matched). That gave 7.2 s. The rest was not
  profiled; the likely share is the nested modules (testdata fixtures and spikes, one with cgo) that
  `jk build` never compiles, so their export data is cold (graphsvc/BENCH.md: the cgo one took 12.5 s
  cold). The in-process figure of 1.08 s was measured after `go build ./...` and `go test -run XXX ./...`
  of the main module only.
- **Restart: the old 2.9 s is gone.** The first question after a restart loads the table and snapshot
  and answers exact in 31 ms; nothing re-runs because nothing changed. The old figure came from
  `Settled` waiting on a pass the reloaded state still marked pending (graphsvc/BENCH.md section 5);
  it was not re-measured on the old code here.
- **Memory**: the peak is the first index plus the first exact pass, both in jkd's process (~0.9
  GiB); it returns to ~200 MiB within seconds, ~75 MiB on a restart that loads only the snapshot,
  and ~115 MiB once an idle workspace drops its linker. The idle-unload step (15 min) was not waited
  for.
- **Typed fragments**: the in-process Go pack now hands fragments to the graph service without the
  JSON round-trip; "take" (identify unchanged fragments by their binary digest) is 43–58 ms per pass
  over ~560 fragments. The before figure for that step (JSON encode + decode) was ~0.3 s in-process.

## Honest answers (2026-11-27, branch `fix-surfaces`)

`TestCodeGraphOnRepository`, two runs each of the old code (`65ffd2b`) and the new, on a host shared
with other agents: first answer 2.6 / 3.4 s old, 3.2 / 4.5 s new; exact pass landed 26.9 / 27.1 s
after it old, 22.1 / 19.0 s new; after a one-file edit 267 / 274 ms old, 301 / 280 ms new; first
query after a restart 52 / 40 ms old, 133 / 33 ms new; RSS 77 MiB both. The spread is the host's:
the new walk and its unread scan take 3.5 ms and 0.07 ms on this tree (710 files). The answer is
still exact and complete here, now because the Go pack skips `testdata` (the go command never builds
it): before that, the fixture module with deliberate type errors made every Go answer "not read
whole". What changed in what an answer may claim: files the walk skips that an extractor would read
(gitignored, over 4 MiB, inside a gitignored directory of a member with an exact tier, a file whose
extract failed) count as unread; a file the type checker reported problems in is partial; calls
through an interface method count for `usages` and `impact`; anchors are never complete; the tier is
each answer's own. MCP `tools/list` as jkd wires it: 3,157 → 1,898 bytes (pinned 3,037 → 1,826),
every tool 11,837 → 7,221, instructions 666 → 637.

# Java through jkd, against the installed Java jk

Measured 2026-11-27 by `TestBenchJava` (`TMPDIR=/var/tmp/... JK_E2E_BENCH=1 go test -tags bench -run
TestBenchJava -v ./e2e`), two runs, same machine as above (other agents building on it; figures
about ±20 %). The module is generated by the test: 300 classes in 10 packages (each class calls the
one before it and commons-lang3), 10 JUnit 6 test classes, `[java] version = 25` (the installed Java jk builds a copy in its flat format, `java = 25`). `jk`, `jkd` are built from
this tree; jkd loads `packs/java` (assembled from `wip/pack-host`) through `JK_PACKS`, with an empty
private jk home; dependencies resolved offline from the local jk store and `~/.m2` (since 2026-11-27 the tests use private copies of the fixtures' packages instead, `packs/java/javatest`; not re-measured). The Java pack's
host and workers run on Temurin 25.0.4.1, found by jkd's own toolchain discovery from the pack's
describe file. `jk build` here is compile, test compile, tests and jar.

The comparison (since 2026-11-27 only with `JK_E2E_BENCH_INSTALLED_JK=1`: it is the one child process that runs with the owner's own jk home) is the same generated module, in its own copy, built by the installed Java `jk`
(0.60.1-SNAPSHOT) with its normal home and its resident engine, which was already running and was
neither stopped nor reinstalled. So its "first build" is a new project on a warm engine; jkd has both
numbers.

| | run 1 | run 2 |
|---|---|---|
| jkd cold: daemon, JVM pack host and workers start, resolve, compile 300 classes, tests, jar | 3.00 s | 3.58 s |
| jkd new project, daemon and Java host already warm | 0.45 s | 0.50 s |
| installed jk new project, engine already warm | 2.20 s | 1.71 s |
| jkd warm no-op (median of 5) | 23 ms | 24 ms |
| installed jk warm no-op (median of 5) | 90 ms | 79 ms |
| jkd one-file body edit, incremental: "compiled 1 of 300 files" (median of 3) | 512 ms | 508 ms |
| jkd one-file body edit, full compile: action state removed first, "compiled 300 of 300" (median of 3) | 1.05 s | 0.79 s |
| installed jk one-file body edit (median of 3) | 1.32 s | 1.25 s |

| Process | RSS |
|---|---|
| jkd right after the cold build | 30 MiB |
| jkd at the end (after the code graph service indexed the two 300-class workspaces) | 370–425 MiB |
| Java pack host | 152–206 MiB |
| Java `javac` workers (two warm: compile and test compile ran side by side) | 470 + 255 MiB |

## Reading

- **Cold, jkd is slower than the warm Java engine: 3.0–3.6 s against 1.7–2.2 s.** jkd's cold number
  pays for starting itself, the JVM pack host (describe, resolve) and two JVM workers; the Java
  engine was already up. Once jkd's daemon and host are warm, a new project builds in 0.45–0.50 s,
  about four times faster than the warm Java engine's new-project build.
- **Warm no-op: 23 ms against 80–90 ms.** The warm JVM host still answers member/read, a frozen
  deps/resolve (the lock's inputs match, so it parses the stored lock and solves nothing) and
  plan/actions; no worker runs, and every action key hits.
- **One-file edit: 0.51 s with incremental state against 0.79–1.05 s without it, and 1.25–1.32 s for
  the installed jk.** `Action.state` keeps Zinc's analysis and classes per member and action, so the
  edit recompiles one file of 300. The rest of the 0.5 s is the test JVM (the class's content
  changed, so the tests run again) and the jar; the split was not measured.
- jkd's own RSS grows from 30 MiB to ~330 MiB in the seconds after the first build, when the graph
  service indexes the workspace (two `graph: indexed` passes in the daemon log; attributed by timing,
  not profiled). The Java processes are the bulk otherwise: host plus two warm compilers ~0.9 GiB,
  where the Java jk keeps all of that in one engine heap.

Not measured: a multi-module workspace's walls (the e2e tests run one: lib, service with Lombok,
app); Windows and macOS; a cold Java engine (not stopped, by rule).

# jk's own Java tree through jkd, against the installed Java jk

Measured 2026-11-27 on jk's Java tree (branch `wip/pack-host`, 65 workspace members, about 6,000
main source files, ErrorProne and NullAway on 60 members, Lombok on 12), one run each, same
machine (30 GiB, other work on it; figures about ±15 %). `jk build -S`: every member compiled and
packaged (jars, the engine's and the CLI's fat jars, pack-host's lib dir), no tests.

How (repeatable; scripts kept in `/var/tmp/jkd-selfhost`, see below): a scratch copy of the tree
(`rsync` without `.git` and `target/`), the Go `jk`/`jkd` from this repository, `packs/java`
assembled from the worktree, and a private jk home at `/var/tmp/jkd-selfhost/home` whose store and
Maven repository are copies of the owner's (`cp --reflink`; nothing the owner's processes read was
written). The Java pack reads the tree's own `jk-lock.toml`, so nothing was resolved; one jar the
owner's stores did not hold (`com.android.tools.build:apksig:9.4.1`, Google's repository) was
fetched once. "Cold" for jkd: daemon stopped, action records, `target/` and incremental state
removed, package files kept (so the JVM host and every worker start inside the wall). The Java jk
column is the installed jk (0.60.1-SNAPSHOT) with its normal home and its resident engine, already
running, on the same scratch tree: its first build is a new project on a warm engine with a warm
action cache (not a cold Java engine, which the rules forbid stopping).

| | jkd | installed jk |
|---|---|---|
| first build (see above for what "cold" means on each side) | 53.4 s | 43.4 s |
| warm no-op | 0.56–0.65 s | 0.61–1.08 s |
| one-file body edit in a leaf (`plugins/javafx`) | 0.76 s | 0.90 s |
| one-file body edit in `shared/host` (every member depends on it) | 1.03 s | 1.44 s |
| new public method in `shared/host` (an ABI edit: 53 members recompile) | 29.8 s | 38.5 s |
| a no-op on the real worktree right after building it | 0.59 s | not measured |

| Process (peak RSS while building) | cold build | body edit | ABI edit |
|---|---|---|---|
| jkd | 51 MiB | 284 MiB | 978 MiB |
| Java pack host | 413 MiB | 417 MiB | 418 MiB |
| one `javac` worker | 1.2 GiB | 1.2 GiB | 1.2 GiB |
| all `javac` workers together | 12.2 GiB | 12.2 GiB | 15.2 GiB |

`TestSelfHostJavaTree` (`JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test -run TestSelfHostJavaTree -v
./e2e`) repeats the cold build, a no-op and a body edit in `shared/host` on a fresh copy and fresh
stores seeded from the tree's lock (`javatest.SeedLock`): 54 s, 1.8 s, 2.6 s. Since the manifest
format change (2026-11-27) the copy first goes through `packs/java/cmd/jk-manifest-rewrite` and the
pack host reads it through its translation to jk's flat text: 57–58 s, 1.6 s, 2.3–2.8 s (two runs;
without the host's member/read memo the no-op was 2.05 s). The table above was measured on the
flat-format worktree, which jkd no longer reads. Its no-op runs right
after the cold build, so every output is inside the two-second window in which jkd does not trust a
file's stamp for its digest (it hashes them again), and the graph service is still indexing the new
tree.

Scripts: `/var/tmp/jkd-selfhost/jk.sh <dir> <args>` (the Go jk with only the private home),
`bench.sh` (the jkd column and the RSS samples), `javabench.sh` (the installed jk column).

## Reading

- **Warm work is level with or faster than the Java engine:** no-op 0.6 s against 0.6–1.1 s,
  body edits 0.76 s and 1.03 s against 0.90 s and 1.44 s, the ABI edit 29.8 s against 38.5 s.
  Interface digests keep a body edit in `shared/host` to one compile; the ABI edit re-runs 53
  compiles, each incremental from its Zinc state.
- **The no-op came down from 5.8 s to 0.6 s** by three caches: the pack host keeps each member's
  rows from the workspace lock, and jk's sibling closures, while the lock and every manifest keep
  their size and mtime, and memoizes the digests of `~/.m2` jars; jkd remembers a file's digest under
  its size and mtime (inputs and outputs of the cache check) and the parse of `jk-lock.toml` under
  its stamp (it is jk's 280 KB lock, which jkd's TOML reader took 0.3 s to refuse each run). What is
  left: the host's member/read of 65 members (~160 ms, serial), the cache check's stats, the plan.
  After every build the graph service walks the whole tree again (about 0.3 s of CPU, off the wall).
- **Cold is slower: 53 s against 43 s,** and costs memory: jkd starts one JVM `javac` worker per
  parallel compile (concurrency 1 each), each about 1.2 GiB resident with ErrorProne loaded, so a
  wide build holds 12–15 GiB in compiler JVMs where the Java engine compiles in one. The Java side
  also had a warm action cache for some of the tree.
- **jkd's own RSS reached 978 MiB during the ABI edit** (284 MiB on a body edit); not profiled. The
  graph service indexing the tree and the CAS writes of 53 compiles' outputs are the suspects.

# The Java pack's compiler JVMs: one shared worker instead of one per compile

Measured 2026-11-27 with `TestSelfHostJavaTree` (`JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test -run
TestSelfHostJavaTree -v ./e2e`, under `flock -o /var/tmp/jkd-selfhost.lock`), which now also makes an
ABI edit (a new public method in `shared/host`: 53 members recompile) and samples the resident
memory of jkd's process tree four times a second from `/proc`, by class: jkd, the pack host, the
`javac` workers summed, and the tree. Each build gets its own sampler; a peak is the largest
instant. Two rounds, alternating before and after, same machine (24 threads, 30 GiB, other
agents' work running beside it, load 9–17). "Before" is this repository's HEAD (`bfd8001`) with the
pack jars as assembled then, run from a `git archive` copy with only the new test file; "after" is
the working tree with the pack assembled from `wip/pack-host`. Both build the same tree.

| | before (2 runs) | after (2 runs) |
|---|---|---|
| cold build wall | 57.5 s, 56.2 s | 38.7 s, 38.9 s |
| warm no-op wall | 1.60 s, 1.58 s | 1.46 s, 1.50 s |
| body edit in `shared/host` wall | 2.16 s, 2.29 s | 1.80 s, 1.80 s |
| ABI edit in `shared/host` (53 compiles) wall | 34.5 s, 34.4 s | 17.9 s, 17.3 s |
| `javac` JVMs at once | 19, 20 | 1, 1 |
| peak RSS, cold: jkd / host / `javac` summed / whole tree | 52 / 482 / 11,226 / 11,761 MiB; 53 / 446 / 11,656 / 12,155 MiB | 56 / 298 / 1,918 / 2,183 MiB; 57 / 328 / 2,012 / 2,274 MiB |
| peak RSS, no-op | 175 / 483 / 11,219 / 11,930 MiB; 174 / 447 / 11,658 / 12,365 MiB | 533 / 240 / 1,293 / 1,970 MiB; 614 / 239 / 1,197 / 1,918 MiB |
| peak RSS, body edit | 268 / 483 / 11,242 / 12,035 MiB; 255 / 447 / 11,687 / 12,412 MiB | 787 / 247 / 1,168 / 2,201 MiB; 852 / 236 / 1,088 / 2,177 MiB |
| peak RSS, ABI edit | 857 / 490 / 13,048 / 14,176 MiB; 860 / 454 / 13,502 / 14,626 MiB | 1,459 / 258 / 2,665 / 4,006 MiB; 1,487 / 248 / 2,208 / 3,844 MiB |

The no-op and edit rows of "before" carry the cold build's 19–20 idle workers (they linger ten
minutes); "after" carries one, trimmed five seconds after its last compile.

What changed: jkd's worker pool (`internal/proc/pool.go`) gives a worker slots, as many runs at
once as it accepted in `worker/hello`; a run joins the busiest worker with a free slot (or one
still starting) before a new one starts. jkd offers a new worker up to the pool's `concurrency`,
no more than its run slots (24 here), fewer when the pool's budget (`JK_WORKER_MEMORY`), the host's
free memory less a reserve, or half the lease ledger allow, and sizes it at `defaultBytes` plus
`perSlotBytes` per slot past the first (`internal/pack/sizing.go`). The Java pack's `javac` worker
accepts up to a compile per core and starts as jk's resident compiler does: G1 with a periodic
collection and `MaxHeapFreeRatio=30`, heap 70 % of its budget (`-XX:MaxRAM=${memoryBytes}`), 8 MiB
stacks, `ExitOnOutOfMemoryError`, `MALLOC_ARENA_MAX=4`. The pack host keeps a 48 MiB young
generation and two malloc arenas. Measured inside: the shared worker, 24 compiles at once, held at
most 640 MiB live after a collection and 1.95 GiB committed (GC log), so its declared size is
1 GiB + 192 MiB a slot (5.3 GiB at 24) rather than the 9.6 GiB first tried; the host held 30–136
MiB live, but SerialGC kept up to 471 MiB committed, and native memory tracking accounted for only
about 225 MiB of its 424 MiB resident: the rest was glibc malloc arenas, which `MALLOC_ARENA_MAX=2`
took away (host 414–444 → 189–328 MiB).

## Reading

- **The compiler JVMs went from 11–13.5 GiB to 1.9–2.7 GiB, the whole tree from 12–14.6 GiB to
  1.9–4.0 GiB, and the walls went down too:** cold 57 → 39 s, ABI edit 34 → 18 s, body edit and
  no-op a little. One JVM shares the JIT-compiled javac and Error Prone, the file managers' jar
  indexes and `ct.sym`; twenty JVMs each warmed their own.
- **jkd's own peak went up:** 175 → 530–610 MiB on the no-op and 860 MiB → 1.46–1.49 GiB on the ABI
  edit. Not profiled. The builds now end sooner, so the graph service's indexing after the cold
  build overlaps the next ones ("graph: indexed" landed 9 s into the ABI edit in one run); that is
  the suspect, not proven. Also in this change: a captured line no longer allocates its 64 MiB
  bound up front (`proc.readLines`, found by profiling jkd: 46 such buffers of 2.9 GB of heap with
  a worker per compile).
- Tried and not kept: 16 slots (a second JVM started past 16 compiles in flight; 24 is one JVM,
  2.4 GiB against 2.3 + 0.4); a 9.6 GiB declared size (no lower RSS than 5.3 GiB, only a larger
  lease and fewer slots on a small host). `MALLOC_ARENA_MAX=4` on the compiler worker made no
  difference that two noisy runs could show; it is kept for the idle worker's sake (unproven).
  Editing `describe.json` changes nothing once the host runs: jkd takes the live describe.
- Not measured: a host short of memory (the free-memory and budget rules are unit-tested only),
  `JK_WORKER_MEMORY` end to end, macOS and Windows, the test JVMs (unchanged: the `junit` pool still
  runs one execution per process).
# jkd's own memory (2026-11-27, branch `mem-daemon`)

Measured with heap profiles of the daemon (`JKD_HEAP_PEAKS=<dir>`: a profile at every new heap
high; `JKD_PPROF=127.0.0.1:<port>`: `net/http/pprof`; both opt-in, `cmd/jkd/debug.go`) and its RSS
from `/proc/<pid>/status` every 100 ms (50 ms for the graph rows), through the real `jk` and `jkd`,
private homes under `/var/tmp`. Same machine as above, shared: load 3–22 during these runs, so walls
are good to about ±20 %; memory figures repeat within ~10 %. "After" is this branch built with
worker A's `internal/proc/lines.go` fix (below) through `go build -overlay`, as the merged tree
has it.

**jk's Java tree** (`wip/pack-host` at `5c41f23766`, rewritten to the new manifest format, 7,455
files the graph claims; `jk build -S`; each build followed by 20 s in which the post-build work
runs; the daemon's peak is over the build and those 20 s; "settled" is the RSS 20 s after). One
run each.

| | before: wall | before: jkd peak / settled | after: wall | after: jkd peak / settled |
|---|---|---|---|---|
| cold build | 57.3 s | 199 MiB during the build, then **861 MiB** while the graph indexed (33.5 s) / 567 MiB | **50.5 s** | **64 MiB** (73 MiB after) / 73 MiB |
| no-op | 0.66 s | 761 MiB (the index still running) | **0.23 s** | 81 MiB |
| one-line body edit (`shared/host`) | 0.95 s | **1,121 MiB** / 572 MiB | **0.53 s** | **87 MiB** / 87 MiB |
| ABI edit (53 members recompile) | 23.4 s | **1,117 MiB** / 573 MiB | 22.4 s | **92 MiB** / 92 MiB |
| first graph question on the tree (`jk code usages Hashing`) | — | — | 10.2 s, syntactic | 1,543–1,610 MiB / 619 MiB |
| ABI edit with that graph in memory | — | — | 21.4 s | 1,925 MiB / 721 MiB |

**This repository's graph** (the `TestBenchCodeGraph` cold arm by script: a copy of the tree, a
fresh home, an empty `GOCACHE`; `jk code usages Store.PutBytes` on the never-indexed tree, then
asked again until the answer is exact). Two runs of each, alternated.

| | before (`main`, `bfd8001`) | after |
|---|---|---|
| first answer (syntactic, 24 uses) | 2.25 / 2.36 s | 2.27 / 2.36 s |
| exact answer after it (cold exact pass) | 19.8 / 19.8 s | 19.5 / 19.3 s |
| peak while indexing (before the first answer) | 774 / 760 MiB | 666 / 673 MiB |
| peak during the exact pass | **933 / 953 MiB** | **417 / 413 MiB** |
| settled, 30 s after the pass | 200 / 203 MiB | 184 / 178 MiB |

## Where the memory was

- **64 MiB of heap per child process stream** (2.88 GB of a 3.7 GiB heap during the Java tree's
  build, 46 buffers): `internal/pack/endpoint.go` passes `rpc.DefaultMaxLine` (64 MiB) as
  `proc.Spec.MaxLine` and `proc.readLines` allocated a `bufio.Reader` of that size. Mostly never
  touched, so RSS showed only part of it, but the heap sat above the soft limit (1.9 GiB) and the
  collector ran without pause: the 33.5 s index and the 0.66 s no-op were that. Fixed by worker A
  (64 KiB reader, a line buffer that grows only to the line); measured here through the overlay.
- **The post-build graph refresh** (the stale-anchor push, `internal/front/anchors.go`): the first
  passing build indexed the whole workspace in the background and every later one refreshed it, so
  jk's tree kept its linker (~250 MB live), graph (~140 MB) and the snapshot write's second copy
  (~130 MB) live, with the heap at twice that under GOGC 100. Now through `graphsvc.Background`:
  only a workspace whose linker is in memory (asked about within `LinkerIdle`) or of at most 2,000
  files. A large tree nobody asks about is never indexed by builds. The rest of the table's
  "after" is the build pipeline itself: 64–92 MiB.
- **A first index held every file's facts** (408 MB of fragments for 7,455 Java files) until it
  linked them: results now stream into the linker in path order through a bounded window.
- **The exact pass kept every dependency tree** of six platform passes (the source loader parses
  imports from source, shared across platforms, bodies included; 163 MB): bodies and sources are
  dropped and each package check parses its own files and lets them go (−120 MB). The pass runs at
  GOGC 25 (−90 MB at its peak; its wall did not change).

## What did not help, or was not taken

- A low soft memory limit: `GOMEMLIMIT=320MiB` took this repository's graph peak from 742 to 452 MiB
  but the first answer from 3.2 to 4.3 s (one run under load). Not taken; the default stays.
- The index peak is tree-sitter's: a parse holds about 240× its source on Go (up to 2,500× on the
  largest files), 90× on Java, so the peak is the bytes parsed at once times that. In-process, three
  runs each: 128 KiB in flight at GOGC 50 (today) 2.05–2.15 s and 647–729 MiB; GOGC 25 2.29 s, 583–635
  MiB; 64 KiB 2.8 s, 477–501 MiB; both 3.1 s, 396–427 MiB. Every step costs the first answer, so none
  was taken. A fresh parser per parse instead of pooled ones: no better (693–785 MiB).
- Fewer type checks at once in the exact pass (8 or 4 instead of 24): 569–579 against 599 MiB; not
  taken.

## Not met, not measured

The targets of 300 MiB while indexing this repository (666–673 MiB) and 100 MiB settled after its
exact pass (178–184 MiB; ~115 MiB after the two-minute linker drop) are not met; nor is anything
for a large tree someone asks about (1.5–1.9 GiB on jk's). macOS and Windows were not measured. The
"after" Java column ran with worker A's line-reader fix; this branch without it was not measured
separately.

# The outline tier (2026-12-10, branch `tk-outline`)

This compares the tip of `tk-outline` with its base (`origin/main` at `16672451`, no outline tier)
on one host, an AMD Ryzen 9 7900X with 24 threads, shared with other agents. Each run took
`flock /var/tmp/jkd-heavy.lock`. `uptime` at the start of the runs gave a load of 17.0 (5 min
27.7), and at the end 6.0. Walls under that load are good to about ±10 %.

Binary size uses `CGO_ENABLED=0 go build -trimpath`, then the same with `-ldflags='-s -w'`:

| | base | tip | change |
|---|---|---|---|
| `jkd` | 73,239,795 B | 73,557,983 B | +318,188 B (+0.43 %) |
| `jkd` stripped | 58,056,864 B | 58,269,856 B | +212,992 B (+0.37 %) |
| `jk` | 15,303,315 B | 15,304,843 B | +1,528 B |
| `jk` stripped | 10,518,688 B | 10,518,688 B | 0 |

Indexing time and peak memory come from the first question (the whole index) of `TestMemoryPhases`
(`internal/graphsvc/mem_bench_test.go`, syntactic tier, no exact pass). It ran in process, on
copies under `/var/tmp`, with a private state directory, and base and tip alternated, two runs
each. The trees:
- **This repository**, at the tip: 6,951 files, 523 of them of an outline format.
- **A larger mixed tree**: the Java-only jk's checkout at its `HEAD`, read only. It has 8,726
  files: 7,106 Java, and 870 of an outline format (314 TOML, 262 Markdown, 113 shell, 75 YAML,
  64 properties, 42 JSON).

| | base | tip |
|---|---|---|
| this repository: first question, wall | 6.93 / 7.21 s | 7.28 / 6.96 s |
| …peak RSS / peak heap | 650 / 625, 615 / 608 MiB | 648 / 628, 634 / 618 MiB |
| …nodes / edges | 324,820 / 1,534,378 | 336,082 / 1,545,802 (+3.5 % / +0.7 %) |
| …settled, linker dropped | 80–82 MiB | 83–85 MiB |
| larger mixed tree: first question, wall | 9.26 / 9.68 s | 9.51 / 9.88 s |
| …peak RSS / peak heap | 669 / 654, 588 / 601 MiB | 674 / 649, 621 / 695 MiB |
| …nodes / edges | 333,067 / 1,544,045 | 355,308 / 1,567,438 (+6.7 % / +1.5 %) |
| …settled, linker dropped | 68–70 MiB | 69–70 MiB |

## Reading

- **Index wall:** the same within noise on this repository (−3 % to +5 %), and +2–3 % on the
  larger tree. That is the cost of reading 870 more files, at 29–149 MB/s
  (`docs/spikes/outline.md`).
- **Peak heap: a regression, +2 % to +16 %.** On the larger tree it was +33 and +94 MiB, the
  second run's 695 MiB being the highest figure, while peak RSS did not move (649–674 MiB both
  ways). The cause is the outline facts held until the linker compacts them: 22,000 more nodes
  and 23,000 more edges on that tree, from its 870 outline files (which formats give most of them
  was not measured). On this repository peak heap rose 3 % for 11,000 more nodes.
- **Settled memory** is the same, or within 3 MiB higher.
- **Binary:** jkd grows by 0.4 %. That is the scanners' code; no grammar is linked.
- Not measured: through the real binaries, macOS, Windows.

# The graph's memory (2026-11-27, branch `graph-disk`)

In-process, through the graph service as jkd runs it (`TestMemoryPhases`,
`internal/graphsvc/mem_bench_test.go`: a phase at a time, peak RSS sampled every 20 ms, peak heap
from `runtime/metrics`, settled figures 2.5 s after the phase; `TestParsePeak` for the parsers
alone), copies of the trees under `/var/tmp`, private state, 24 cores shared with other agents
(walls good to ±20 %; memory repeats within ~10 %). "Before" is
`graph-disk`'s base (`8cb2da3`, `main`), same harness, same host. The exact tier is the Go pack's
in-process extractor with a warm `GOCACHE`; jk's Java tree has no exact tier here.

Base and final binaries alternated, two runs each (load 5–17).

**This repository** (650 Go files, 4.7 MB):

| | before | after |
|---|---|---|
| first question (index, syntactic answer): wall | 2.85–3.30 s | **1.15–1.23 s** |
| first question: peak RSS / heap | 682–734 / 634–791 MiB | **247–258** / 226–250 MiB |
| exact pass: wall / peak RSS | 2.08–2.74 s / 459–462 MiB | 1.90–2.02 s / 424 MiB |
| settled, linker held | 175–178 MiB | 137–139 MiB |
| settled, linker dropped (graph usable) | 134–136 MiB | **89 MiB** (anon 73) |
| an edit with the linker held (and its exact pass): wall / peak RSS | 0.96–1.24 s / 417–524 MiB | 0.89–0.94 s / 315–318 MiB |
| relink with no linker in memory: wall / peak RSS | 1.73–2.11 s / 486–511 MiB (a question, with its exact pass) | 0.39–0.40 s / 169–221 MiB (`Background`, no exact pass), then 89–90 MiB |

**jk's Java tree** (`wip/pack-host` at `816ed1e719`, 7,133 Java files of 50 MB, 340,013 nodes and
1.58 M edges; no exact tier):

| | before | after |
|---|---|---|
| first question: wall | 12.6–16.0 s | **11.3–11.4 s** |
| first question: peak RSS / heap | 1,421–1,503 / 1,173–1,183 MiB | 913–948 / 791–828 MiB |
| settled, linker held | 588–589 MiB | 406–409 MiB |
| settled, linker dropped (graph usable) | 237–239 MiB | **69–70 MiB** (anon 54) |
| an edit with the linker held: wall / peak RSS (and while its snapshot is written) | 0.51 s / 1,132–1,165 (1,853–1,863) MiB | 0.43–0.44 s / 631–653 (822–824) MiB |
| relink with no linker in memory: wall / peak RSS | 6.2 s / 1,922–1,947 MiB (a question) | 3.4 s / 591–596 MiB (`Background`, bound lifted), then 71–74 MiB |

## What changed, by what it saved

- **Go's syntactic tier parses with `go/parser`** (`internal/graph/extract/syntactic/golang.go`, over
  `go/ast`): the 650 files parse in 128–167 ms with a 17–20 MiB heap peak against tree-sitter's
  1.53–1.65 s and 870–963 MiB (three runs each). The facts are tree-sitter's but for fixes (573 doc
  comments, a file tree-sitter misparsed, calls of generic functions graded as calls); a file
  with a syntax error is partial. Java and TypeScript stay on tree-sitter.
- **A base is built from the linker's string ids** (`internal/graph/gbuild.go`): no node and edge
  specs of strings (286 MB on the Java tree) and no string maps; the snapshots of both trees are
  byte for byte the old builder's.
- **Snapshots are mapped** (`graph.MapSnapshotFile`, Unix; Windows reads them, since a mapped file
  there cannot be replaced): after each write the service maps the snapshot and puts it in place
  of the heap graph and of the linker's base (`Linker.AdoptBase`); strings leave a mapped graph as
  copies (a test faults without them), and full scans read through `Graph.FileTargets`, which
  copies nothing. Java tree, linker dropped: live heap 175 → 30 MiB.
- **An overlaid graph's snapshot is merged as written** (`internal/graph/snapmerge.go`): the
  overlay is merged into the mapped base section by section, holding an integer per base string,
  node and edge, instead of building the whole graph again (the 146 MB second copy); byte for byte
  the materialised graph's snapshot at every step of `TestOverlayMatchesScratch`.
- **The linker's string table** keeps its bytes in 1 MiB chunks behind an open-addressing table of
  ids: 51 against 87 MB on the Java tree, and no million small objects; dropping a linker now
  leaves no fragmented heap (Java tree, linker dropped: RSS 132 → 71 MiB at equal live heap).
- **A linker rebuilt from the cache takes the snapshot as its base** (`Linker.AssumeBase`) when the
  graph in memory is the snapshot of exactly the cached fragments, instead of building one.
- **The stale-anchor refresh** (`graphsvc.Background`) with no linker in memory relinks from the
  cache over the snapshot and drops the linker once the result is on disk, unless a question came
  meanwhile.

## Not met, not measured

- **The 2,000-file bound on the stale-anchor refresh stays.** Lifted, the self-host test
  (`TestSelfHostJavaTree`) had jkd at 554 MiB on the no-op, 596 MiB on the body edit and 922 MiB on
  the ABI edit (the first build's refresh indexed the whole tree, later ones relinked it), and the
  no-op and body edit took 1.86 and 1.81 s. Restored, the same test on this branch and on its base
  (`8cb2da3`), one run each: cold build 39.9 / 39.1 s, no-op 1.43 / 1.42 s, body edit 1.33 / 1.34 s,
  ABI edit 16.0 / 16.3 s; jkd 61–82 / 60–83 MiB; the process tree 2,188–2,437 / 2,201–2,807 MiB.
- **Peak while indexing jk's Java tree: 913–948 MiB** (target 300). Tree-sitter's Java parse alone
  peaks at 579–648 MiB on 24 cores (191 MiB on one core, 24 s); a 300 MiB soft limit holds it at
  274–298 MiB for 5.3–6.3 s against 5.0–5.5 s (parse only), but the linker it streams into is
  ~310 MB live at the end (fact records 197, strings 51, indices 33), so the limit was not taken.
  Encoding the linker's per-file facts compactly (or keeping them on disk) is the next lever.
- **Settled with the linker held** is the linker: 137–139 MiB here, 406–409 MiB on the Java tree;
  under 100 only after `Config.LinkerIdle` (2 minutes) drops it.
- **This repository's exact pass still peaks at 424 MiB** (target 300): its other-platform passes
  parse every dependency's source, bodies included, before stripping them (100 MB of the 317 MB
  heap at the peak); export data from the build for those platforms was not tried.
- Through the real binaries (`jk code`), macOS and Windows: not measured.

## Cache keys and environments (review C1, C3, C5–C8; 2026-11-27)

What the stricter keys cost, measured A/B against `main` (65ffd2b) on the shared 24-core host
under load from other agents (load average ~29), each variant with a private `JK_HOME`.

`TestSelfHostJavaTree`, two runs each, under the self-host lock:

| Phase | `main` | this change |
|---|---|---|
| cold build | 50.8 s, 44.5 s | 55.3 s, 40.7 s |
| warm no-op (first after the cold build) | 1.27 s, 1.09 s (1.22 s in a third run) | 1.42 s, 1.41 s (1.41 s) |
| eight further no-ops | 1.10–1.21 s | 1.04–1.08 s |
| body edit in shared/host | 1.65 s, 1.34 s | 1.32 s, 1.35 s |
| ABI edit (53 compiles) | 17.2 s, 16.8 s | 19.2 s, 16.5 s |
| peak RSS, whole tree | 2.22–2.63 GiB | 2.15–2.68 GiB |
| peak RSS, jkd | 60–81 MiB | 60–83 MiB |

The first no-op after a cold build is ~0.2 s slower: the racy rule now counts the change time, so
files the build wrote (or the test copied) within two seconds of hashing them are hashed again
once rather than trusted by an mtime. Later no-ops are no slower; a CPU profile of eight no-ops
shows no time in the new stamp, re-check or worker-identity code (`Executor.Check` 1.25 s of
samples against 1.44 s on `main`). Cold and ABI walls moved both ways between runs; nothing here
separates them from the host's load.

The `tiny` fixture (three interleaved rounds of 20, medians): `jk build -S` no-op 7.9–11.7 ms on
`main`, 8.8–10.4 ms here; `jk build` no-op (one `go test` always runs) 63–97 ms and 64–75 ms; jkd
RSS 49–72 MiB and 73–75 MiB after the rounds. Not measured: Windows, where a stamp opens each file
for its index and change time (one `CreateFile` per input and output file per check) and the cost
on a large tree may be real; macOS.
# A daemon that survives crashes (2026-11-27, branch `fix-daemon`)

`TestSelfHostJavaTree` under `flock -o /var/tmp/jkd-selfhost.lock`, alternating `main` (`65ffd2b`,
from `git archive`, same pack jars) and the branch, seven runs; other agents' builds and tests ran
beside them (two held the lock between runs), so walls are noisy.

| | `main` (passing runs) | branch (passing runs) |
|---|---|---|
| cold build | 58.5 s, 50.1 s | 56.2 s, 39.7 s, 39.6 s |
| warm no-op | 2.44 s, 1.61 s | 1.22 s, 1.10 s, 1.11 s |
| body edit in `shared/host` | 1.71 s, 1.88 s | 1.66 s, 1.39 s, 1.34 s |
| ABI edit (53 compiles) | 32.8 s, 21.3 s | 21.1 s, 16.9 s, 16.3 s |
| peak RSS, whole tree, worst build | 2.32 GiB, 2.30 GiB | 2.88 GiB, 2.48 GiB, 2.31 GiB |
| peak RSS, jkd, worst build | 80 MiB, 79 MiB | 80 MiB, 80 MiB, 80 MiB |

## Reading

- **No wall or memory regression shows**; the branch's walls are as fast or faster, which the noise
  does not let me credit to the change. jkd stays at 59–80 MiB; the tree's 2.88 GiB peak was one
  ABI edit with the `javac` worker at 2.56 GiB, inside the range measured before.
- **Not clean:** one branch run of four failed: its second build was not a no-op (a step of
  `server/engine` ran). It did not recur in three more runs, and the test now lists the steps that
  ran when it happens; the cause is not known. One `main` run of three failed its cold build
  (exit 1, no output), also not explained.
- What is on in these runs that was not: containment (score-only on this host), the lease file
  shared by the home's daemons, heap admission, the child registry and parent-death signal, the
  idle retention pass (it did not run inside these tests: each build follows the last within 10 s),
  the private user home in the harness.
- Measured apart, on a private home after building this repository (1,937 blobs, 2,399 Go cache
  entries): the retention pass took 68–327 ms and about 4 MiB. `kill -9` of jkd during `jk build -F`
  there left none of its 55 child processes running after 2 s; `main` left `go` and
  `jk-gocacheprog` running, and its client printed `rpc: connection closed: peer closed`.
# jk's own tests through jkd (2026-11-27, branch `fix-javapack`)

`TestSelfHostJavaTests` on a rewritten copy of jk's tree (`wip/pack-host`), private home and stores,
24-core host shared with other agents. `JK_E2E_SELFHOST_TESTS=whole`: `jk build -S`, then one
`jk test --continue` of the whole tree, counted per member from its events; then the same twice more.
`=all` runs `jk test --continue -m <member>` one member at a time instead (each also runs its
prerequisites' suites).

The first `jk test` of the whole tree on the final pack (before the stdin fix), 18 min 28 s:

| member | tests | passed | failed | skipped | why |
|---|---|---|---|---|---|
| shared/host | 462 | 449 | 0 | 13 |  |
| shared/plugin-sdk | 98 | 97 | 0 | 1 |  |
| shared/jk-api | 272 | 272 | 0 | 0 |  |
| shared/core | 2587 | 2583 | 1 | 3 | `SelfHostingTomlTest` parses the copy's rewritten root manifest |
| shared/client-io | 926 | 918 | 0 | 8 |  |
| shared/dynamic-surface | 48 | 48 | 0 | 0 |  |
| shared/guard-api | 202 | 184 | 0 | 18 |  |
| shared/code-graph | 122 | 122 | 0 | 0 |  |
| shared/sigstore | 4 | 4 | 0 | 0 |  |
| server/io | 359 | 359 | 0 | 0 |  |
| server/resolver | 623 | 623 | 0 | 0 |  |
| shared/toolchain-jdk | 601 | 596 | 0 | 5 |  |
| server/toolchain | 536 | 536 | 0 | 0 |  |
| shared/wire | 323 | 323 | 0 | 0 |  |
| shared/ide | 23 | 23 | 0 | 0 |  |
| server/guard | 358 | 358 | 0 | 0 |  |
| server/test-orchestrator | 45 | 45 | 0 | 0 |  |
| server/engine | 5190 | 5085 | 92 | 13 | 67 no POM beside a worker jar; 17 `git` in the checkout (jk's hermetic fence); 4 jk's `target/test-classes` layout; 2 the rewritten root manifest; 2 not examined |
| server/pack-host | 44 | 44 | 0 | 0 |  |
| server/guard/packs/spring | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/quarkus | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/helidon | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/android | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/library | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/monorepo | 0 | 0 | 0 | 0 | no tests |
| clients/cli | 3682 | 3661 | 1 | 20 | `TerminalHandoffTest`: the test JVM's stdin was an open pipe (fixed after this run: the pack's own test passes; not rerun on the tree) |
| clients/cli-terminal | 105 | 103 | 0 | 2 |  |
| clients/web | 41 | 40 | 0 | 1 |  |
| clients/intellij | 0 | 0 | 0 | 0 | not built (`[java.intellij]`) |
| clients/maven-spy | 7 | 7 | 0 | 0 |  |
| e2e/cli | 25 | 25 | 0 | 0 |  |
| plugins/test-runner | 134 | 131 | 0 | 3 |  |
| plugins/java-compiler | 121 | 121 | 0 | 0 |  |
| plugins/kotlin-compiler | 19 | 19 | 0 | 0 |  |
| plugins/groovy-compiler | 15 | 15 | 0 | 0 |  |
| plugins/auditor | 36 | 36 | 0 | 0 |  |
| plugins/publisher | 83 | 83 | 0 | 0 |  |
| plugins/image-builder | 92 | 92 | 0 | 0 |  |
| plugins/minified | 24 | 24 | 0 | 0 |  |
| plugins/formatter | 125 | 123 | 0 | 2 |  |
| plugins/spring-boot | 33 | 33 | 0 | 0 |  |
| plugins/quarkus | 59 | 59 | 0 | 0 |  |
| plugins/grails | 1 | 1 | 0 | 0 |  |
| plugins/protobuf | 21 | 21 | 0 | 0 |  |
| plugins/generator | 47 | 47 | 0 | 0 |  |
| plugins/openapi | 11 | 11 | 0 | 0 |  |
| plugins/localizer | 3 | 3 | 0 | 0 |  |
| plugins/antlr | 8 | 8 | 0 | 0 |  |
| plugins/taglib | 5 | 5 | 0 | 0 |  |
| plugins/jenkins-test | 3 | 3 | 0 | 0 |  |
| plugins/avro | 10 | 10 | 0 | 0 |  |
| plugins/schema-registry | 0 | 0 | 0 | 0 | no tests |
| plugins/json-schema | 4 | 4 | 0 | 0 |  |
| plugins/asyncapi | 8 | 8 | 0 | 0 |  |
| plugins/jaxb | 4 | 4 | 0 | 0 |  |
| plugins/jooq | 15 | 15 | 0 | 0 |  |
| plugins/lint | 37 | 37 | 0 | 0 |  |
| plugins/android | 144 | 144 | 0 | 0 |  |
| plugins/micronaut | 21 | 21 | 0 | 0 |  |
| plugins/hibernate | 6 | 6 | 0 | 0 |  |
| plugins/intellij | 11 | 11 | 0 | 0 |  |
| plugins/javafx | 0 | 0 | 0 | 0 | no tests |
| plugins/helidon | 11 | 11 | 0 | 0 |  |
| plugins/graph | 238 | 238 | 0 | 0 |  |
| e2e/engine | 47 | 47 | 0 | 0 |  |
| **all 65** | 18079 | 17896 | 94 | 89 | |

## Test JVMs and memory

Each `java:test` action is one fresh `junit` worker (`-Xmx128m`, about 70–170 MiB resident: it reads
the run's JFR recording) forking one test JVM on the member's JDK (or the pack's, for a member below
it) with three quarters of the worker's 512 MiB budget as its heap (384 MiB) unless the suite's own
`jvm-args` set one; neither JVM is reused. A test action takes a quarter of the run slots (6 of 24
here), so at most four suites run at once: before that, `jk test -m server/engine` ran its 17
prerequisites' suites together, up to 15 workers and 17 test JVMs, and the tree peaked at 7.0–7.4 GiB.
The whole-tree runs: the first 18 min 28 s, peak 4.46 GiB for the whole process tree (jkd 143 MiB,
pack host 300 MiB, the `javac` worker 3.66 GiB while test compiles overlap the first suites, `junit`
workers 348 MiB in at most 4, test JVMs and what they start 2.1 GiB in at most 10, the largest
799 MiB); the second and third 18 min 15 s and 17 min 54 s, peak 2.92 and 2.97 GiB (no compiles).
jkd's own resident size grew over the three runs, 143 → 209 → 239 MiB (not profiled; outside this
branch's area). The self-host build test is unchanged by this branch: cold 40 s at 2.28 GiB, the
53-member ABI edit 16.6 s at 2.46 GiB, jkd 60–80 MiB.

## Reading

- What a suite reads keys its result (`packs/java/DESIGN.md`), so a suite stores nothing on its first
  run (it finds its reads) and caches from its second. Over the three whole-tree runs
  the second ran 40 suites and replayed 16, the third ran 15 and replayed 41. What keeps a suite
  running is what it does: the worker reported 28 suites finding new reads (keyed from the next run),
  5 listing the environment's names, 4 starting programs (`server/engine` among them: jk's
  `CheckoutUntouched` runs `git` after every class, so its 18 minutes recur on every run), one reaching
  Maven Central, and `plugins/test-runner`, whose classes are the probe's own.
- The engine's suite runs in one test JVM, serially, for about 18 minutes: jk's own launcher splits a
  suite over several JVMs (`JUnitLauncher` workers), which the pack does not.
- Before the pack handed suites jk's launcher's sandbox flags, `shared/core` failed 5 `HermeticReads`
  tests (`@TempDir` landed inside the sandbox's own `test-homes`); before it named jk's worker jars
  (`-Djk.<worker>.plugin.jar`), the engine failed 182; before tests ran on the pack's JDK for members
  below it, `plugins/java-compiler` failed 60 on JDK 17.

# Big trees: how an in-tree output like node_modules is kept (2026-11-27, branch `contracts`)

Review K5 asked whether a large tree should be stored file by file or as one packed object.
`JK_BENCH_TREE=3000 go test ./internal/pack -run TestBenchBigTree -v` generates a pnpm-shaped
`node_modules` (3,000 packages: 30,000 small files, 72.5 MiB, 9,300 symbolic links) and drives the
real collect, store and restore path of an action whose output is that tree at the workspace
root. Two runs on the shared 24-core host (other agents' builds running), ms:

| What | files (+ link list) | packed (one tar blob) |
|---|---|---|
| store, empty CAS | 1,382 / 2,194 | 756 / 868 |
| store again, blobs present (a rerun after a small install change) | 157 / 192 | 755 / 941 |
| CAS after | 30,001 blobs, 73.8 MiB | 1 blob, 105.4 MiB |
| restore into an empty tree (another checkout, a deleted `node_modules`) | 1,408 / 1,786 | 1,306 / 1,649 |
| digest walk of the tree, memo warm (what a hit or a `digest` output costs on a no-op) | 214 / 237 | same |
| digest walk, cold | 516 / 604 | same |
| removing the tree first (a stale restore) | 1,037 / 1,179 | same |

## Reading

- Packing is not measurably better where it matters: restoring is 7–8% faster, storing a warm
  tree is four to five times slower (the archive is rebuilt and rehashed each time, where per-file
  blobs are only hashed), it is 43% larger (tar's 512-byte headers on 30,000 small files), and it
  shares nothing between two installs that differ in one package. So `store: files` is the
  default, a tree with links gets a small list of them beside its file blobs (made after the
  files on restore), and `packed` is there for a pack that wants one CAS object per tree.
- The floor is the filesystem: ~1.4–1.8 s to create 30,000 files and 9,300 links either way, and
  ~1 s to remove them. A pack whose tool updates its tree in place cheaper than that should use
  `store: digest` (nothing stored; a hit costs the ~0.2 s warm walk).
- Not measured: a real `pnpm install` against these numbers, macOS (APFS clones) and Windows.
# jk's own tests through jkd: POMs, split suites, the caller's environment (2026-11-27, branch `java-tests`)

`TestSelfHostJavaTests` with `JK_E2E_SELFHOST_TESTS=whole` as above (private home and stores; the
host shared with other agents' work). Before is the section above (18 min 28 s, 4.46 GiB); `main`
at `8cb2da3` gave `server/engine` 104 failures in 20 min 17 s on its own (`=server/engine`).

| whole-tree `jk test` | wall | peak RSS, whole tree | jkd | `junit` workers | test JVMs and what they start |
|---|---|---|---|---|---|
| before, run 1 / 2 / 3 | 18:28 / 18:15 / 17:54 | 4.46 / 2.92 / 2.97 GiB | 143 / 209 / 239 MiB | 348 MiB in ≤ 4 | 2.1 GiB in ≤ 10 |
| one run slot per test JVM, run 1 / 2 / 3 | 4:33 / 4:09 / 4:15 | 10.4 / 9.0 / 8.1 GiB | 144 / 242 / 257 MiB | 2.1–2.7 GiB in ≤ 26 | 6.9–7.9 GiB in ≤ 37 |
| **two run slots per test JVM** (the branch), run 1 / 2 / 3 | **4:29 / 4:15 / 3:55** | **7.3 / 7.4 / 7.8 GiB** | 156 / 205 / 247 MiB | 1.2–1.3 GiB in ≤ 13 | 5.1–6.1 GiB in ≤ 27 |

`TestSelfHostJavaTree` on the branch (after the per-workspace memo of POMs and vendored siblings):
cold 50.1–51.5 s, no-op 1.43–1.45 s, body edit 1.34–1.40 s, ABI edit 16.9–17.8 s, peak 2.17–3.04 GiB
(the `javac` worker), jkd 60–85 MiB; `main` on the same host the same hour: cold 39.7–39.9 s, no-op
1.42–1.44 s, body edit 1.32–1.36 s, ABI edit 16.5–16.7 s, peak 2.15–2.73 GiB. The cold build is
about 10 s slower and that is not explained: the POMs take 0.6 s of the first plan in all, and the
vendored-sibling lookup that took 10.8 s per plan is now done once over the members already read.

The `javac` worker is 3.0 GiB of the first run's peak (test compiles overlap the first suites), as
before (3.66 GiB). The build test is unchanged by this branch: `build -S` 2.19–2.45 GiB, jkd 61–63 MiB.
Runs 2 and 3 ran 40 and 15–16 suites and replayed 16 and 40–41, as before.

The first whole-tree run on the branch, by member (18,089 cases, 17,932 passed, 60 failed, 97 skipped;
before 18,079, 17,896, 94, 89):

| member | tests | passed | failed | skipped | why |
|---|---|---|---|---|---|
| shared/host | 462 | 449 | 0 | 13 |  |
| shared/plugin-sdk | 98 | 93 | 4 | 1 | 4 `Picked up JAVA_TOOL_OPTIONS` (also on `main`) |
| shared/jk-api | 272 | 272 | 0 | 0 |  |
| shared/core | 2587 | 2574 | 10 | 3 | 9 `Picked up JAVA_TOOL_OPTIONS`; 1 `SelfHostingTomlTest`, the rewritten root manifest (all 10 also fail on `main`) |
| shared/client-io | 926 | 918 | 0 | 8 |  |
| shared/dynamic-surface | 48 | 48 | 0 | 0 |  |
| shared/guard-api | 202 | 184 | 0 | 18 |  |
| shared/code-graph | 122 | 122 | 0 | 0 |  |
| shared/sigstore | 4 | 4 | 0 | 0 |  |
| server/io | 359 | 359 | 0 | 0 |  |
| server/resolver | 623 | 623 | 0 | 0 |  |
| shared/toolchain-jdk | 601 | 596 | 0 | 5 |  |
| server/toolchain | 536 | 536 | 0 | 0 |  |
| shared/wire | 323 | 323 | 0 | 0 |  |
| shared/ide | 23 | 23 | 0 | 0 |  |
| server/guard | 358 | 357 | 1 | 0 | 1 `Picked up JAVA_TOOL_OPTIONS` (also on `main`) |
| server/test-orchestrator | 45 | 45 | 0 | 0 |  |
| server/engine | 5190 | 5141 | 36 | 13 | 17 `git` in the checkout: jk resolves the copy's identity through `[workspace] modules`, which the rewritten root spells `members`, and HermeticReads fences it; 8 `Picked up JAVA_TOOL_OPTIONS` in a child JVM's output; 5 Unix sockets past 102 bytes under the private `user.home`; 4 jk's `target/test-classes` layout; 2 the rewritten root manifest |
| server/pack-host | 54 | 54 | 0 | 0 |  |
| server/guard/packs/spring | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/quarkus | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/helidon | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/android | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/library | 0 | 0 | 0 | 0 | no tests |
| server/guard/packs/monorepo | 0 | 0 | 0 | 0 | no tests |
| clients/cli | 3682 | 3645 | 9 | 28 | 9 `EngineSpawnSilentPeerTest`: Unix sockets past 102 bytes under the private `user.home` (`ShortTempDirs`); not rerun on `main` |
| clients/cli-terminal | 105 | 103 | 0 | 2 |  |
| clients/web | 41 | 40 | 0 | 1 |  |
| clients/intellij | 0 | 0 | 0 | 0 | not built (`[java.intellij]`) |
| clients/maven-spy | 7 | 7 | 0 | 0 |  |
| e2e/cli | 25 | 25 | 0 | 0 |  |
| plugins/test-runner | 134 | 131 | 0 | 3 |  |
| plugins/java-compiler | 121 | 121 | 0 | 0 |  |
| plugins/kotlin-compiler | 19 | 19 | 0 | 0 |  |
| plugins/groovy-compiler | 15 | 15 | 0 | 0 |  |
| plugins/auditor | 36 | 36 | 0 | 0 |  |
| plugins/publisher | 83 | 83 | 0 | 0 |  |
| plugins/image-builder | 92 | 92 | 0 | 0 |  |
| plugins/minified | 24 | 24 | 0 | 0 |  |
| plugins/formatter | 125 | 123 | 0 | 2 |  |
| plugins/spring-boot | 33 | 33 | 0 | 0 |  |
| plugins/quarkus | 59 | 59 | 0 | 0 |  |
| plugins/grails | 1 | 1 | 0 | 0 |  |
| plugins/protobuf | 21 | 21 | 0 | 0 |  |
| plugins/generator | 47 | 47 | 0 | 0 |  |
| plugins/openapi | 11 | 11 | 0 | 0 |  |
| plugins/localizer | 3 | 3 | 0 | 0 |  |
| plugins/antlr | 8 | 8 | 0 | 0 |  |
| plugins/taglib | 5 | 5 | 0 | 0 |  |
| plugins/jenkins-test | 3 | 3 | 0 | 0 |  |
| plugins/avro | 10 | 10 | 0 | 0 |  |
| plugins/schema-registry | 0 | 0 | 0 | 0 | no tests |
| plugins/json-schema | 4 | 4 | 0 | 0 |  |
| plugins/asyncapi | 8 | 8 | 0 | 0 |  |
| plugins/jaxb | 4 | 4 | 0 | 0 |  |
| plugins/jooq | 15 | 15 | 0 | 0 |  |
| plugins/lint | 37 | 37 | 0 | 0 |  |
| plugins/android | 144 | 144 | 0 | 0 |  |
| plugins/micronaut | 21 | 21 | 0 | 0 |  |
| plugins/hibernate | 6 | 6 | 0 | 0 |  |
| plugins/intellij | 11 | 11 | 0 | 0 |  |
| plugins/javafx | 0 | 0 | 0 | 0 | no tests |
| plugins/helidon | 11 | 11 | 0 | 0 |  |
| plugins/graph | 238 | 238 | 0 | 0 |  |
| e2e/engine | 47 | 47 | 0 | 0 |  |

## Reading

- **The wall is the engine's suite.** It runs split by class over 6 JVMs (`TestRunner --pull`, jk's
  `PullWorkerPool` protocol: one queue, the slowest recorded class first), 4–6 minutes where one JVM
  took 18–20; everything else runs beside it.
- **The memory went up.** Admission against the host is a lease per test action (each JVM's heap
  plus jk's overhead, 544 MiB at the default 384 MiB heap, plus 192 MiB for the driver), against
  jkd's budget of about 27 GB on this 30 GB host, which does not bind: with one run slot per test JVM
  (memory alone limiting) 33 test JVMs and 21 drivers ran at once and the tree peaked at 10.4 GiB.
  A test JVM now takes two run slots (`TestJvms.SLOTS_PER_JVM`), so at most 12 run at once on 24
  cores: 7.3–7.8 GiB, for the same wall. Not tried: three slots, or a `JK_WORKER_MEMORY=junit=…`
  budget, which `offerFor` would apply to the drivers' leases.
- **What was the pack's, and fixed:** 64 engine cases found no POM beside a sibling's worker jar
  (jk's `PackageSteps.writeSidecarPom`; the pack now writes `InstallPlans.renderedPomBytes` beside
  every jk workspace member's jar); with the POM there, 48 more could not resolve its parents and
  BOMs (`javatest.SeedLock` now copies each seeded POM's parent and import chain, as jk's store holds
  them); then 10 found no `PluginMain` in a worker jar (jk vendors a worker module's sibling classes
  into its jar, `PackagingKeys.packagedContributions`; the pack's jar action now does too). The
  engine went 104 → 46 → 36. `shared/host` and `shared/client-io` lost 4 socket-length failures to a
  shorter temp root for the test's homes (`e2e`: `shortTempDir`).
- **What is not the pack's** (the 60 left): 22 are `Picked up JAVA_TOOL_OPTIONS: -Duser.home=…` in a
  child JVM's output, and 14 are Unix sockets that do not fit the JDK's 102 bytes under the
  private home: both follow from the harness giving every child a private `user.home` through
  `JAVA_TOOL_OPTIONS` (the JVM takes `user.home` from the password database, not `HOME`), which
  jk's own runs do not have; `shared/core`, `shared/plugin-sdk` and `server/guard` fail the same 15
  on `main`. 17 engine cases run `git` in the copy because jk's `WorkspaceScan` reads
  `[workspace] modules` and the rewritten root says `members` (jkd refuses `modules`), so
  `ProjectIdentity` falls back to git and `HermeticReads` fences it; 3 parse the rewritten root
  manifest; 4 expect jk's `<module>/target/test-classes` layout. Each would pass on jk's own tree and
  home; none was bent to pass here.
- **jkd's memory over three runs:** heap profiles after each run (`JKD_PPROF`, `heap?gc=1`) showed the
  live heap 66 → 83 → 115 MB, the growth in the settled jobs: each kept its whole event log and its
  journal recorder's accumulator, every case of its run. A settled recorder now drops its
  accumulator, and settled jobs are forgotten past 32 MiB of events (`daemon.Config.RetainBytes`)
  as well as past 64: live heap 55 → 78 → 81 MB. RSS still rose 156 → 205 → 247 MiB: what the
  runtime has not returned after the run's own peak (not measured further); about 21–25 MB of the
  last run's prepared actions (`Executor.prepare`) stays live, not growing, its holder not found.
- Several cold `build -S` runs failed `clients/maven-spy:java:compile`: `maven-core-3.10.0.jar` is
  a lock row on neither store of this machine, so every cold run in a fresh home fetches it, and
  after a day of such runs Maven Central answered HTTP 429 (wait 18 minutes). Network, not the pack.

# The graph's memory, part two (2026-11-27, branch `graph-lean`)

Same harnesses as part one (`TestMemoryPhases` in-process; peak anon RSS now logged beside the
total, since a mapped snapshot's or frozen linker's pages count in RSS but are page cache), plus
`TestBenchGraphMemory` (`e2e/graphmem_test.go`: `jk code usages` through the real `jk` and `jkd`
against a private home, jkd's RSS sampled four times a second) and `TestSelfHostJavaTree` with
`JK_E2E_SELFHOST_GRAPH=1` (a graph question after the cold build, then the linker's two-minute idle
drop, each later build's figure including the 15 s after it). "Before" is `wave-x` (`03d46bc`),
same host. The host was shared and loaded (another agent's e2e loops and a 14-core busy loop for
part of the time: load 16–80): walls are good to ±25 %; memory under load runs high (the collector
lags), so before/after pairs were run back to back.

**jk's Java tree, in-process** (7,136 Java files, 340,306 nodes, 1.58 M edges; no exact tier):

| | before | after |
|---|---|---|
| first question (index): wall / peak RSS | 10.8–11.2 s / 888–964 MiB | 11.0–13.7 s / 626–658 MiB (anon 606–642) |
| settled, linker held | 407–413 MiB (live heap 311 MB) | **70–81 MiB** (anon 54–65, live 27–29 MB) |
| an edit with the linker held: wall / settled | 0.51–0.54 s / 410–413 MiB | 0.41–0.64 s / 95–107 MiB |
| settled, linker dropped | 71–72 MiB | 65–68 MiB |
| background refresh, no linker in memory: wall / peak | 3.7–7.2 s / 607–624 MiB | **0.46–0.66 s / 118–188 MiB** (anon 62–85) |
| the snapshot write after it: peak | 803–852 MiB | 300 MiB (anon 132) |

Snapshots byte for byte equal to before's (whole-tree `cmp`, both trees).

**Through `jk code`** (`TestBenchGraphMemory`, jkd's peaks, one run each):

| jk's Java tree | before | after |
|---|---|---|
| first question (index) | 15.1 s, 897 MiB | 12.0 s, 627 MiB |
| the 10 s after it (base build, snapshot write, first freeze) | 1,040 MiB | 692 MiB |
| an edit and its question / the 10 s after | 0.83 s, 615 / 750 MiB | 0.55 s, 253 / 266 MiB |
| the idle drop window | 425 MiB | 128 MiB |
| after the drop: an edit and its question / the 10 s after | 3.84 s, 732 / 754 MiB | **0.49 s, 84** / 265 MiB |

| this repository (exact tier, a fresh home: cold build cache) | before | after |
|---|---|---|
| first question | 1.33 s, 218 MiB | 1.26 s, 188 MiB |
| the 10 s after it (the exact pass starts) | 155 MiB | 115 MiB |
| an edit and its question / the 10 s after | 0.36 s, 120 / 131 MiB | 0.33 s, 88 / 277 MiB |
| the idle drop window (exact passes finish) | 407 MiB | 330 MiB |
| after the drop: an edit and its question | 1.58 s, 193 MiB | **0.10 s, 72 MiB** |

On a cold cache the other-platform listings now compile their dependencies for five platforms: the
first run's go processes reached a 2.0–5.1 GiB process tree here (all five at once before the
listings were bounded to two; 3.0 GiB before this branch, whose source passes compiled nothing).

**Self-host with a graph** (`JK_E2E_SELFHOST_GRAPH=1`, jkd's peaks; before skipped the refresh of
a tree over 2,000 files whose linker was dropped, so its later rows hold no refresh):

| | before | after (two runs) |
|---|---|---|
| first graph question | 18.1 s, 891 MiB | 11.8–12.9 s, 628–692 MiB |
| warm no-op (+15 s) | 126 MiB | 129–132 MiB |
| body edit (+15 s) | 137 MiB | 322–341 MiB |
| ABI edit (+15 s) | 142 MiB | 345–374 MiB |

Without a graph (the plain self-host test) jkd stays at 63–87 MiB and the tree at 2,220–2,432 MiB
(2,188–2,437 in part one): no first index runs unasked on a tree that large.

## What changed, by what it saved

- **Facts as packed blobs, spilled** (`internal/graph/facts.go`): a file's facts are three
  varint blobs (fragments' facts; type-level and member resolution) in an unnamed file read back
  with pread; signatures and doc comments left the string table for the blobs. Java tree, linker
  held: live heap 311 → 115 MB.
- **Frozen linker** (`internal/graph/frozen.go`): the string table, per-id tables and indices as
  sorted arrays in a mapped file, the heap holding later ids, written pages and index differences;
  a linker thaws from the last frozen files and puts again only the units whose blobs changed.
  Held linker 115 → 27 MB live; a cold refresh no longer relinks the tree. A freeze writes ~160 MB
  on the Java tree, streamed.
- **Export data for Go's other platforms** (`internal/gopack/gograph/member.go`): facts equal on
  all 682 files here (`TestExportMatchesSource`); the pass's peak 414 → 326–342 MiB in-process. The
  platform passes now type-check after the host pass, not beside it.
- **Mapped pages let go as read** by the merged snapshot write and the warm scan: 408 → 300 MiB
  after a background refresh.

## What did not help, or was not taken

- **Tree-sitter's Java parse** peaks at 580–690 MiB parse-only however the parse slots (6–24), the
  bytes in flight (32–128 KiB), GOGC (25–100), the arena drain (256 KiB–1 MiB) or a soft limit are
  set (1.7–1.8 GiB under a 14-core busy loop): ~370 MB live at a collection is per-parser GLR
  scratch and node arenas, and the rest garbage made faster than a collection marks.
- **A soft memory limit during the index read** (`Config.IndexMemoryLimit`): 384 MiB held the read
  at 426–428 MiB anon but the first answer took 14.2–19.2 s against 12.0–12.4 (448 MiB: 13.2–13.6
  s, 470 anon), and the base build, snapshot write and freeze after the answer peak at ~560–600 MiB
  anon either way. Off by default.

## Not met, not measured

- The refresh after a build on jk's tree with a graph: jkd 129–374 MiB (target 100). The refresh
  itself is ~120–190 MiB; a full snapshot rewrite follows every change (the merge's arrays are
  sized by the base graph). An incremental snapshot format would be the next lever.
- Indexing jk's Java tree: ~630 MiB in-process (target 400); first answer 0–10 % slower than
  before here (+7–8 % in the back-to-back pairs; faster through `jk code`).
- A held linker on this repository: ~97 MiB (target 60); with no linker the process holds 65–88.
- This repository's exact pass: 326–342 MiB in-process, 277–330 MiB in jkd (target 200).
- macOS and Windows (Windows reads frozen files and snapshots instead of mapping them): not run.
# Runtime hosts: the Java jk engine against jkd on jk's tree (2026-11-27/28, branch `java-lean`)

For `docs/design/runtime-hosts.md`. `TestRuntimeHostsOldJk` and `TestRuntimeHostsJkd`
(`e2e/runtimehosts_bench_test.go`, prototype, Linux):

```
JK_E2E_RTBENCH=old JK_E2E_SELFHOST=1 go test -tags bench ./e2e -run TestRuntimeHostsOldJk -v -timeout 3h
JK_E2E_RTBENCH=jkd JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test -tags bench ./e2e -run TestRuntimeHostsJkd -v -timeout 3h
```

Each copies `wip/pack-host` (`379a36c117`), makes it a git repository of its own, and runs: cold
build, no-op, a body edit and an ABI edit in `shared/host` (`build -S`), the whole default test
suite (`test --continue`; the old jk with `-b`, no guard scripts), `jk format --check` (old jk
only), the resident tree 1 and 15 minutes after the last command, then a no-op and a body edit.
Each takes `/var/tmp/jkd-selfhost.lock` (close-on-exec) for its commands and drops it for the
idle wait. The old jk is the installed 0.60.1-SNAPSHOT client with a private `JK_HOME` (bin and
lib copied; store, `~/.m2` and the JDKs reflinked; no action cache or state), its own engine on a
private port, `HOME`/`user.home` private; its copy builds no CLI native image (`[native] enabled
= true` instead of `"always"`: it took minutes and 4 GiB, and jkd builds none) and lists no
`clients/intellij`. Columns: wall, CPU of the daemon's process tree (live processes and reaped
children, from `/proc/<pid>/stat`), the clients' CPU, the tree's peak RSS at one instant, the
processes then, and per class the peak sum (count, largest) and CPU of the processes the sampler
saw (short-lived ones mostly unattributed). Load averages are in each block (24 threads).

```
== old jk, run 1 (22:39)
load before: 27.59 32.12 35.68 8/2767 2835240
| cold build | 72.0 s | 380 s | 0.4 s | 3792 MiB | 4 | compiler (pull) 3199 MiB; engine 710 MiB; JkKtsHostKt 398 MiB; plugin or test JVM (one-shot) 397 MiB; java 269 MiB; javac 93 MiB; ProbeJunitMain 78 MiB; systemd-inhibit 5 MiB; cat 2 MiB; . 0 MiB || CPU by class: compiler (pull) 272 s; engine 81 s; JkKtsHostKt 12 s; plugin or
| warm no-op | 0.7 s | 3 s | 0.0 s | 2998 MiB | 3 | compiler (pull) 2062 MiB; engine 544 MiB; JkKtsHostKt 398 MiB || CPU by class: engine 2 s |
| body edit | 1.8 s | 9 s | 0.1 s | 2168 MiB | 4 | compiler (pull) 1178 MiB; engine 582 MiB; JkKtsHostKt 398 MiB; git 8 MiB || CPU by class: engine 9 s |
| ABI edit | 11.2 s | 62 s | 0.2 s | 3525 MiB | 5 | compiler (pull) 2508 MiB; engine 616 MiB; JkKtsHostKt 398 MiB; systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: compiler (pull) 47 s; engine 15 s |
| whole test suite | 204.2 s | 1853 s | 0.9 s | 11000 MiB | 20 | compiler (pull) 5068 MiB; test JVM (pull) 4762 MiB in up to 17 (largest 1321); plugin or test JVM (one-shot) 1062 MiB in up to 6 (largest 808); engine 726 MiB; JkKtsHostKt 398 MiB; ProjectIdentityTest$WriterMain 241 MiB in up to 4 (largest 60); InstallLockHolderMai
| format check | 10.2 s | 125 s | 0.1 s | 3584 MiB | 6 | warm plugin (serve) 1187 MiB; compiler (pull) 1094 MiB; engine 523 MiB; JkKtsHostKt 398 MiB; plugin or test JVM (one-shot) 348 MiB; java 240 MiB || CPU by class: warm plugin (serve) 115 s; plugin or test JVM (one-shot) 4 s; engine 3 s; java 2 s |
load after: 24.03 31.57 34.72 6/3019 3099152
idle +1 min: tree 2995 MiB in 4 processes (warm plugin (serve) 1178, compiler (pull) 1082, JkKtsHostKt 398, engine 335 MiB)
idle +15 min: tree 332 MiB in 1 processes (engine 332 MiB)
idle CPU from +1 to +15 min: 13.2 s
load before the commands after idle: 16.93 18.11 24.09 7/2807 3850905
| no-op after 15 min idle | 2.4 s | 8 s | 0.0 s | 633 MiB | 11 | engine 450 MiB; git 119 MiB in up to 4 (largest 37); JkKtsHostKt 80 MiB; git-lfs 76 MiB in up to 4 (largest 19); systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: engine 5 s; git 2 s |
| body edit after idle | 4.3 s | 18 s | 0.2 s | 885 MiB | 9 | engine 450 MiB; compiler (pull) 253 MiB; JkKtsHostKt 81 MiB; git 78 MiB in up to 3 (largest 37); git-lfs 38 MiB in up to 2 (largest 19); . 0 MiB || CPU by class: engine 12 s; compiler (pull) 4 s; git 2 s |
== old jk, run 2 (23:21)
load before: 18.09 15.37 19.83 5/2618 599497
| cold build | 69.9 s | 378 s | 0.4 s | 3190 MiB | 5 | compiler (pull) 2605 MiB; engine 652 MiB; JkKtsHostKt 392 MiB; plugin or test JVM (one-shot) 391 MiB; java 283 MiB; javac 94 MiB; ProbeJunitMain 62 MiB; EmptyMain 35 MiB; systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: compiler (pull) 271 s; engine 80 s; JkKtsHostKt 12 s; 
| warm no-op | 0.8 s | 2 s | 0.0 s | 2519 MiB | 3 | compiler (pull) 1721 MiB; engine 418 MiB; JkKtsHostKt 393 MiB || CPU by class: engine 2 s |
| body edit | 5.9 s | 12 s | 0.2 s | 1938 MiB | 7 | compiler (pull) 1060 MiB; engine 451 MiB; JkKtsHostKt 393 MiB; git 34 MiB in up to 4 (largest 8) || CPU by class: engine 10 s |
| ABI edit | 21.1 s | 78 s | 0.2 s | 2775 MiB | 5 | compiler (pull) 1977 MiB; engine 468 MiB; JkKtsHostKt 394 MiB; systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: compiler (pull) 62 s; engine 15 s |
| whole test suite | 205.4 s | 1834 s | 0.9 s | 10690 MiB | 22 | compiler (pull) 5939 MiB in up to 2 (largest 5939); test JVM (pull) 4165 MiB in up to 16 (largest 1619); plugin or test JVM (one-shot) 1011 MiB in up to 7 (largest 755); engine 753 MiB; JkKtsHostKt 394 MiB; ProjectIdentityTest$WriterMain 219 MiB in up to 4 (largest
| format check | 9.8 s | 120 s | 0.1 s | 3625 MiB | 6 | warm plugin (serve) 1196 MiB; compiler (pull) 1121 MiB; engine 477 MiB; JkKtsHostKt 394 MiB; plugin or test JVM (one-shot) 348 MiB; java 242 MiB; systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: warm plugin (serve) 111 s; plugin or test JVM (one-shot) 4 s; engine 3 s; java
load after: 17.37 22.49 22.16 9/2970 866399
idle +1 min: tree 3021 MiB in 4 processes (warm plugin (serve) 1179, compiler (pull) 1106, JkKtsHostKt 394, engine 341 MiB)
idle +15 min: tree 337 MiB in 1 processes (engine 337 MiB)
idle CPU from +1 to +15 min: 12.5 s
load before the commands after idle: 19.43 18.07 20.15 7/2879 1631658
| no-op after 15 min idle | 2.1 s | 7 s | 0.0 s | 606 MiB | 10 | engine 451 MiB; git 106 MiB in up to 4 (largest 34); JkKtsHostKt 79 MiB; git-lfs 58 MiB in up to 3 (largest 19); systemd-inhibit 5 MiB; cat 2 MiB || CPU by class: engine 5 s; git 1 s |
| body edit after idle | 3.5 s | 17 s | 0.2 s | 877 MiB | 7 | engine 453 MiB; compiler (pull) 253 MiB; JkKtsHostKt 80 MiB; git 62 MiB in up to 2 (largest 37); git-lfs 38 MiB in up to 2 (largest 19) || CPU by class: engine 11 s; compiler (pull) 3 s; git 1 s |
== jkd, run 1 (23:02; copy without a git repository)
load before: 19.72 18.64 24.14 20/2955 3866793
| cold build | 78.9 s | 357 s | 0.1 s | 2381 MiB | 3 | worker javac 2140 MiB; PackHostMain 235 MiB; jkd 66 MiB || CPU by class: worker javac 301 s; PackHostMain 52 s; jkd 4 s |
| warm no-op | 1.1 s | 2 s | 0.0 s | 2403 MiB | 3 | worker javac 2140 MiB; PackHostMain 196 MiB; jkd 66 MiB || CPU by class: jkd 1 s |
| body edit | 0.7 s | 1 s | 0.0 s | 2430 MiB | 3 | worker javac 2145 MiB; PackHostMain 216 MiB; jkd 67 MiB || CPU by class:  |
| ABI edit | 19.6 s | 101 s | 0.1 s | 2445 MiB | 3 | worker javac 2160 MiB; PackHostMain 216 MiB; jkd 68 MiB || CPU by class: worker javac 99 s; jkd 1 s |
tests: 18089 cases, 63 failed (exit 4)
| whole test suite | 112.4 s | 1451 s | 1.5 s | 7722 MiB | 27 | test JVM (pull) 4405 MiB in up to 12 (largest 612); plugin or test JVM (one-shot) 3140 MiB in up to 11 (largest 581); worker javac 3047 MiB; worker junit 1499 MiB in up to 14 (largest 177); java 481 MiB in up to 3 (largest 351); compiler (pull) 454 MiB in up to 2 (l
load after: 39.63 31.11 28.07 5/3007 4052035
idle +1 min: tree 1500 MiB in 5 processes (worker javac 873, PackHostMain 212, worker junit 172, worker junit 163, jkd 78 MiB)
idle +15 min: tree 78 MiB in 1 processes (jkd 78 MiB)
idle CPU from +1 to +15 min: 10.2 s
load before the commands after idle: 15.93 14.85 19.80 39/2826 585415
| no-op after 15 min idle | 9.8 s | 46 s | 0.0 s | 316 MiB | 2 | PackHostMain 234 MiB; jkd 100 MiB || CPU by class: PackHostMain 46 s |
| body edit after idle | 1.6 s | 5 s | 0.0 s | 505 MiB | 3 | worker javac 242 MiB; PackHostMain 202 MiB; jkd 101 MiB || CPU by class: worker javac 4 s |
== jkd, run 2 (23:41)
load before: 16.81 17.56 19.94 6/2738 1646883
| cold build | 48.0 s | 328 s | 0.1 s | 2453 MiB | 3 | worker javac 2206 MiB; PackHostMain 296 MiB; jkd 65 MiB || CPU by class: worker javac 278 s; PackHostMain 47 s; jkd 3 s |
| warm no-op | 0.4 s | 1 s | 0.0 s | 2493 MiB | 3 | worker javac 2206 MiB; PackHostMain 219 MiB; jkd 66 MiB || CPU by class:  |
| body edit | 0.8 s | 2 s | 0.0 s | 2511 MiB | 3 | worker javac 2210 MiB; PackHostMain 231 MiB; jkd 70 MiB; git 8 MiB || CPU by class:  |
| ABI edit | 16.8 s | 104 s | 0.0 s | 2580 MiB | 3 | worker javac 2313 MiB; PackHostMain 240 MiB; jkd 68 MiB || CPU by class: worker javac 102 s; jkd 1 s |
tests: 18091 cases, 64 failed (exit 4)
| whole test suite | 114.5 s | 1670 s | 1.4 s | 6497 MiB | 27 | test JVM (pull) 4426 MiB in up to 12 (largest 611); worker javac 3021 MiB; plugin or test JVM (one-shot) 2900 MiB in up to 10 (largest 586); worker junit 1324 MiB in up to 12 (largest 179); compiler (pull) 406 MiB in up to 2 (largest 243); java 357 MiB in up to 2 (l
load after: 24.09 21.93 21.18 4/2845 1872275
idle +1 min: tree 1483 MiB in 5 processes (worker javac 854, PackHostMain 212, worker junit 178, worker junit 158, jkd 77 MiB)
idle +15 min: tree 77 MiB in 1 processes (jkd 77 MiB)
idle CPU from +1 to +15 min: 9.3 s
load before the commands after idle: 0.42 2.62 10.34 1/2375 2101099
| no-op after 15 min idle | 7.1 s | 38 s | 0.0 s | 316 MiB | 2 | PackHostMain 218 MiB; jkd 98 MiB || CPU by class: PackHostMain 38 s |
| body edit after idle | 1.5 s | 4 s | 0.0 s | 576 MiB | 3 | worker javac 247 MiB; PackHostMain 226 MiB; jkd 102 MiB || CPU by class: worker javac 3 s |
```

A first pair ran while another agent held 14 threads busy (load 50–73): old jk cold 123.5 s,
tests 341 s at 10.3 GiB, no-op after idle 11.0 s; jkd cold 73.0 s, ABI edit 35.6 s, tests 395 s
at 7.3 GiB (its copy still held the worktree's `.git` file, below), no-op after idle 14.1 s. Not
used in the design's table.

The javac prototype (`packs/java/proto/JavacWarm.java`; `shared/host` and `shared/jk-api`, 207
files, Lombok on the processor path, `--release 25`, G1 `-Xmx2g`, JDK 25.0.4.1; two sessions in
the idle windows above):

| | session 1 | session 2 |
|---|---|---|
| fresh JVM, one compile, wall | 2.61, 2.70, 2.78 s | 2.63, 2.78, 2.88, 2.67, 2.76, 2.97 s |
| fresh JVM with `-XX:AOTCache` (40 MB, from one `-XX:AOTCacheOutput` run) | 1.97, 1.97, 2.00 s | 2.07, 1.87, 2.12, 1.99, 1.99, 1.90 s |
| one JVM, rounds 1–6 | 3.26, 1.65, 1.85, 1.36, 1.26, 1.45 s | 2.69, 1.37, 1.36, 1.39, 0.95, 1.03 s |
| one JVM, 4 compiles at once, rounds 1–4 | 5.16, 2.35, 2.20, 1.98 s; 0.81–1.05 GiB | 4.06, 1.84, 1.69, 1.59 s; 0.79–0.89 GiB |

## Reading

- **The old system peaks higher everywhere:** builds 3.2–3.8 GiB against 2.4–2.6, tests
  10.7–11.0 GiB against 6.5–7.7, a minute idle 3.0 GiB against 1.5, after 15 minutes 330 MiB
  (the engine never exits) against 77–78 MiB. Its compiler JVM (`-Xmx12288m`) grows to 5–6 GiB
  during the test run; its formatter (1.2 GiB) and `.kts` host (0.4 GiB) stay ten minutes.
- **It is faster after an idle spell:** the first no-op 2.1–2.4 s against 7.1–9.8 s. jkd's pack
  host has idled out (10 minutes) and the plan phase is all of it (run 1: 9,682 of 9,790 ms,
  38–46 CPU-seconds in the restarted host).
- **It spends less CPU on the ABI edit:** 62–78 s against 101–104 s (the `javac` worker, which also
  writes the jars); walls 11–21 s against 17–20 s. Not profiled.
- **jkd runs the tests in 112–115 s against 204–205 s,** with less CPU (1,451–1,670 s against
  1,834–1,853 s). jkd's `junit` drivers are 1.3–1.5 GiB of its test peak (12–14 JVMs).
- **The whole-suite wall in "POMs, split suites, the caller's environment" (4.5 minutes) was
  inflated by a harness bug:** `copySource` copied the worktree's `.git` file, so jk's tests that
  run git after every class (`CheckoutUntouched`) ran it against the real `wip/pack-host`
  checkout. The copy now leaves the file out (and the measurement harness committed twice onto
  `wip/pack-host` through it before that was found; reset). With the copy's own repository the
  suite takes 115 s.
- The cold builds vary (jkd 48 and 79 s; old 70 and 72 s): jkd's run 1 spent 16 s planning on a
  cold host, then compiled along `server/engine` (23 s) and `clients/cli` (19 s).
- Not measured: two workspaces, macOS and Windows, a host short of memory, the AOT cache on the pack
  host itself, the old engine with its AOT caches already recorded (each home was fresh).

## Runtime hosts: collectors and flags per role (2026-11-28, branch `java-lean`)

`TestRuntimeHostsGC` (prototype, `e2e/runtimehosts_bench_test.go`): a wrapper JDK (the real JDK's
files linked; `bin/java` and `bin/javac` scripts, the wrapper's `bin` first on the children's PATH
and no other JDK on it, since jkd discovers JDKs by `javac` on PATH through links) whose `java`
replaces the collector and heap-shape flags of the pack host (`JK_RTB_HOST`) and the `javac`
worker (`JK_RTB_JAVAC`) and runs every other JVM as asked. Each run: a fresh copy and stores, cold
`build -S`, no-op, body edit, ABI edit, then the resident tree 60 s later. Columns: cell, command,
wall, CPU of jkd's tree, client CPU, the tree's peak, processes, the plan phase, per class peak.
Load under 5 throughout. The first try of c4 failed on my flag (Shenandoah's uncommit delay is
experimental); c4 and c8 ran after the other cells.

Cells (the flags given; the wrapper drops the descriptor's `-XX:+Use*GC`, G1 periodic, free
ratio, `-Xmn`, `ShrinkHeapInSteps` and native-trim flags first; a later `-Xmx` wins):

- cell c0-today: host `-XX:+UseSerialGC -Xmn48m -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000`; javac `-XX:+UseG1GC -XX:G1PeriodicGCInterval=30000 -XX:-G1PeriodicGCInvokesConcurrent -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000`
- cell c1-coh: host `-XX:+UseSerialGC -Xmn48m -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000 -XX:+UseCompactObjectHeaders`; javac `-XX:+UseG1GC -XX:G1PeriodicGCInterval=30000 -XX:-G1PeriodicGCInvokesConcurrent -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000 -XX:+UseCompactObjectHeaders`
- cell c2-serial192_parallel: host `-XX:+UseSerialGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000 -Xmx192m`; javac `-XX:+UseParallelGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000`
- cell c3-serial128_zgc: host `-XX:+UseSerialGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000 -Xmx128m`; javac `-XX:+UseZGC -XX:+UseCompactObjectHeaders -XX:ZUncommitDelay=30 -XX:TrimNativeHeapInterval=10000`
- cell c5-g1_serial: host `-XX:+UseG1GC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:G1PeriodicGCInterval=30000 -XX:TrimNativeHeapInterval=5000`; javac `-XX:+UseSerialGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000`
- cell c6-parallel_oldcompiler: host `-XX:+UseParallelGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000`; javac `-XX:+UseG1GC -XX:G1PeriodicGCInterval=30000 -XX:-G1PeriodicGCInvokesConcurrent -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:MaxRAMPercentage=68 -Xmx12288m`
- cell c7-c1only_g1threads: host `-XX:+UseSerialGC -Xmn48m -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000 -XX:+UseCompactObjectHeaders -XX:TieredStopAtLevel=1`; javac `-XX:+UseG1GC -XX:G1PeriodicGCInterval=30000 -XX:-G1PeriodicGCInvokesConcurrent -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000 -XX:+UseCompactObjectHeaders -XX:ParallelGCThreads=8 -XX:ConcGCThreads=2`
- cell c4-oldengine_shenandoah: host `-XX:+UseSerialGC -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=25 -XX:-ShrinkHeapInSteps -XX:TrimNativeHeapInterval=30000 -XX:+UseCompactObjectHeaders -XX:CICompilerCount=4 -XX:MaxMetaspaceSize=256m -Xss512k -Xms8m -Xmx486m`; javac `-XX:+UnlockExperimentalVMOptions -XX:+UseShenandoahGC -XX:+UseCompactObjectHeaders -XX:ShenandoahUncommitDelay=30000 -XX:TrimNativeHeapInterval=10000`
- cell c8-proposed: host `-XX:+UseSerialGC -XX:+UseCompactObjectHeaders -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=5000 -Xmx192m`; javac `-XX:+UseG1GC -XX:G1PeriodicGCInterval=30000 -XX:-G1PeriodicGCInvokesConcurrent -XX:MinHeapFreeRatio=10 -XX:MaxHeapFreeRatio=30 -XX:TrimNativeHeapInterval=10000 -XX:+UseCompactObjectHeaders -XX:ParallelGCThreads=8 -XX:ConcGCThreads=2`

```
| c0-today | cold build | 38.2 s | 277 s | 0.1 s | 2281 MiB | 3 | plan: 131 actions in 8304 ms | worker javac 2056 MiB; PackHostMain 300 MiB; jkd 65 MiB; git 8 MiB |
| c0-today | warm no-op | 0.4 s | 1 s | 0.0 s | 1409 MiB | 3 | plan: 131 actions in 260 ms | worker javac 1166 MiB; PackHostMain 209 MiB; jkd 65 MiB |
| c0-today | body edit | 0.7 s | 2 s | 0.0 s | 1338 MiB | 3 | plan: 131 actions in 254 ms | worker javac 1053 MiB; PackHostMain 219 MiB; jkd 68 MiB |
| c0-today | ABI edit | 16.9 s | 100 s | 0.0 s | 2421 MiB | 3 | plan: 131 actions in 250 ms | worker javac 2160 MiB; PackHostMain 231 MiB; jkd 67 MiB |
| c0-today | settled +60 s | jkd 49, PackHostMain 196, worker javac 418 MiB |
| c1-coh | cold build | 39.2 s | 295 s | 0.1 s | 2286 MiB | 3 | plan: 131 actions in 8369 ms | worker javac 2054 MiB; PackHostMain 291 MiB; jkd 65 MiB |
| c1-coh | warm no-op | 0.4 s | 1 s | 0.0 s | 1340 MiB | 3 | plan: 131 actions in 260 ms | worker javac 1059 MiB; PackHostMain 214 MiB; jkd 65 MiB |
| c1-coh | body edit | 0.7 s | 2 s | 0.0 s | 1379 MiB | 3 | plan: 131 actions in 250 ms | worker javac 1088 MiB; PackHostMain 225 MiB; jkd 68 MiB |
| c1-coh | ABI edit | 15.9 s | 104 s | 0.0 s | 2305 MiB | 3 | plan: 131 actions in 249 ms | worker javac 2037 MiB; PackHostMain 225 MiB; jkd 67 MiB |
| c1-coh | settled +60 s | jkd 50, PackHostMain 198, worker javac 481 MiB |
| c2-serial192_parallel | cold build | 38.1 s | 274 s | 0.1 s | 1579 MiB | 3 | plan: 131 actions in 9150 ms | worker javac 1355 MiB; PackHostMain 247 MiB; jkd 64 MiB |
| c2-serial192_parallel | warm no-op | 0.4 s | 1 s | 0.0 s | 1608 MiB | 3 | plan: 131 actions in 272 ms | worker javac 1355 MiB; PackHostMain 189 MiB; jkd 64 MiB |
| c2-serial192_parallel | body edit | 0.6 s | 1 s | 0.0 s | 1630 MiB | 3 | plan: 131 actions in 258 ms | worker javac 1364 MiB; PackHostMain 198 MiB; jkd 66 MiB |
| c2-serial192_parallel | ABI edit | 14.5 s | 87 s | 0.0 s | 1912 MiB | 3 | plan: 131 actions in 255 ms | worker javac 1667 MiB; PackHostMain 208 MiB; jkd 70 MiB |
| c2-serial192_parallel | settled +60 s | worker javac 1366, jkd 48, PackHostMain 177 MiB |
| c3-serial128_zgc | cold build | 40.6 s | 290 s | 0.1 s | 4157 MiB | 3 | plan: 131 actions in 9206 ms | worker javac 3939 MiB; PackHostMain 248 MiB; jkd 65 MiB |
| c3-serial128_zgc | warm no-op | 0.4 s | 1 s | 0.0 s | 3960 MiB | 3 | plan: 131 actions in 271 ms | worker javac 3701 MiB; PackHostMain 195 MiB; jkd 65 MiB |
| c3-serial128_zgc | body edit | 0.7 s | 2 s | 0.0 s | 3981 MiB | 3 | plan: 131 actions in 261 ms | worker javac 3711 MiB; PackHostMain 205 MiB; jkd 65 MiB |
| c3-serial128_zgc | ABI edit | 16.0 s | 95 s | 0.0 s | 4580 MiB | 3 | plan: 131 actions in 261 ms | worker javac 4327 MiB; PackHostMain 218 MiB; jkd 71 MiB |
| c3-serial128_zgc | settled +60 s | jkd 49, worker javac 2403, PackHostMain 178 MiB |
| c5-g1_serial | cold build | 43.7 s | 274 s | 0.1 s | 1721 MiB | 3 | plan: 131 actions in 7741 ms | worker javac 1267 MiB; PackHostMain 462 MiB; jkd 64 MiB; git 8 MiB |
| c5-g1_serial | warm no-op | 0.4 s | 1 s | 0.0 s | 1580 MiB | 3 | plan: 131 actions in 243 ms | worker javac 1151 MiB; PackHostMain 365 MiB; jkd 64 MiB |
| c5-g1_serial | body edit | 0.6 s | 1 s | 0.0 s | 1602 MiB | 3 | plan: 131 actions in 236 ms | worker javac 1160 MiB; PackHostMain 379 MiB; jkd 64 MiB |
| c5-g1_serial | ABI edit | 18.0 s | 82 s | 0.0 s | 1888 MiB | 3 | plan: 131 actions in 238 ms | worker javac 1482 MiB; PackHostMain 383 MiB; jkd 71 MiB |
| c5-g1_serial | settled +60 s | PackHostMain 180, jkd 49, worker javac 523 MiB |
| c6-parallel_oldcompiler | cold build | 38.5 s | 275 s | 0.1 s | 3052 MiB | 3 | plan: 131 actions in 8539 ms | worker javac 2750 MiB; PackHostMain 351 MiB; jkd 64 MiB; git 8 MiB |
| c6-parallel_oldcompiler | warm no-op | 0.4 s | 1 s | 0.0 s | 1873 MiB | 3 | plan: 131 actions in 253 ms | worker javac 1535 MiB; PackHostMain 274 MiB; jkd 64 MiB |
| c6-parallel_oldcompiler | body edit | 0.6 s | 1 s | 0.0 s | 1905 MiB | 3 | plan: 131 actions in 243 ms | worker javac 1552 MiB; PackHostMain 286 MiB; jkd 66 MiB |
| c6-parallel_oldcompiler | ABI edit | 15.2 s | 87 s | 0.0 s | 2787 MiB | 3 | plan: 131 actions in 243 ms | worker javac 2447 MiB; PackHostMain 302 MiB; jkd 71 MiB |
| c6-parallel_oldcompiler | settled +60 s | jkd 48, worker javac 677, PackHostMain 268 MiB |
| c7-c1only_g1threads | cold build | 43.5 s | 284 s | 0.1 s | 2157 MiB | 3 | plan: 131 actions in 13618 ms | worker javac 1962 MiB; PackHostMain 149 MiB; jkd 64 MiB |
| c7-c1only_g1threads | warm no-op | 0.4 s | 1 s | 0.0 s | 1454 MiB | 3 | plan: 131 actions in 310 ms | worker javac 1242 MiB; PackHostMain 155 MiB; jkd 66 MiB |
| c7-c1only_g1threads | body edit | 0.7 s | 2 s | 0.0 s | 1368 MiB | 3 | plan: 131 actions in 300 ms | worker javac 1141 MiB; PackHostMain 163 MiB; jkd 66 MiB |
| c7-c1only_g1threads | ABI edit | 15.3 s | 85 s | 0.0 s | 2531 MiB | 3 | plan: 131 actions in 299 ms | worker javac 2300 MiB; PackHostMain 184 MiB; jkd 68 MiB |
| c7-c1only_g1threads | settled +60 s | jkd 49, PackHostMain 164, worker javac 456 MiB |
| c0-today | cold build | 41.6 s | 286 s | 0.1 s | 2344 MiB | 3 | plan: 131 actions in 8961 ms | worker javac 2086 MiB; PackHostMain 275 MiB; jkd 64 MiB |
| c0-today | warm no-op | 0.4 s | 1 s | 0.0 s | 1618 MiB | 3 | plan: 131 actions in 259 ms | worker javac 1339 MiB; PackHostMain 216 MiB; jkd 64 MiB |
| c0-today | body edit | 0.6 s | 2 s | 0.0 s | 1664 MiB | 3 | plan: 131 actions in 250 ms | worker javac 1373 MiB; PackHostMain 225 MiB; jkd 65 MiB |
| c0-today | ABI edit | 15.9 s | 97 s | 0.0 s | 2317 MiB | 3 | plan: 131 actions in 254 ms | worker javac 2043 MiB; PackHostMain 235 MiB; jkd 71 MiB |
| c0-today | settled +60 s | jkd 49, PackHostMain 204, worker javac 427 MiB |
| c1-coh | cold build | 38.4 s | 273 s | 0.1 s | 2012 MiB | 3 | plan: 131 actions in 8405 ms | worker javac 1777 MiB; PackHostMain 300 MiB; jkd 65 MiB |
| c1-coh | warm no-op | 0.4 s | 1 s | 0.0 s | 1369 MiB | 3 | plan: 131 actions in 256 ms | worker javac 1118 MiB; PackHostMain 219 MiB; jkd 65 MiB |
| c1-coh | body edit | 0.6 s | 2 s | 0.0 s | 1290 MiB | 3 | plan: 131 actions in 252 ms | worker javac 991 MiB; PackHostMain 235 MiB; jkd 67 MiB |
| c1-coh | ABI edit | 16.5 s | 104 s | 0.0 s | 1993 MiB | 3 | plan: 131 actions in 244 ms | worker javac 1726 MiB; PackHostMain 241 MiB; jkd 66 MiB |
| c1-coh | settled +60 s | PackHostMain 200, jkd 48, worker javac 428 MiB |
| c2-serial192_parallel | cold build | 38.1 s | 278 s | 0.1 s | 1577 MiB | 3 | plan: 131 actions in 8966 ms | worker javac 1368 MiB; PackHostMain 263 MiB; jkd 64 MiB |
| c2-serial192_parallel | warm no-op | 0.4 s | 1 s | 0.0 s | 1534 MiB | 3 | plan: 131 actions in 270 ms | worker javac 1285 MiB; PackHostMain 185 MiB; jkd 64 MiB |
| c2-serial192_parallel | body edit | 0.7 s | 2 s | 0.0 s | 1549 MiB | 3 | plan: 131 actions in 263 ms | worker javac 1290 MiB; PackHostMain 193 MiB; jkd 65 MiB |
| c2-serial192_parallel | ABI edit | 14.5 s | 85 s | 0.0 s | 1977 MiB | 3 | plan: 131 actions in 263 ms | worker javac 1734 MiB; PackHostMain 206 MiB; jkd 69 MiB |
| c2-serial192_parallel | settled +60 s | jkd 49, PackHostMain 175, worker javac 1438 MiB |
| c3-serial128_zgc | cold build | 39.5 s | 285 s | 0.1 s | 4811 MiB | 3 | plan: 131 actions in 8920 ms | worker javac 4598 MiB; PackHostMain 234 MiB; jkd 64 MiB |
| c3-serial128_zgc | warm no-op | 0.4 s | 1 s | 0.0 s | 4568 MiB | 3 | plan: 131 actions in 270 ms | worker javac 4312 MiB; PackHostMain 193 MiB; jkd 64 MiB |
| c3-serial128_zgc | body edit | 0.7 s | 2 s | 0.0 s | 4619 MiB | 3 | plan: 131 actions in 257 ms | worker javac 4374 MiB; PackHostMain 204 MiB; jkd 66 MiB |
| c3-serial128_zgc | ABI edit | 16.2 s | 94 s | 0.0 s | 5476 MiB | 3 | plan: 131 actions in 259 ms | worker javac 5219 MiB; PackHostMain 205 MiB; jkd 71 MiB |
| c3-serial128_zgc | settled +60 s | worker javac 2678, jkd 49, PackHostMain 181 MiB |
| c5-g1_serial | cold build | 45.2 s | 272 s | 0.1 s | 1639 MiB | 3 | plan: 131 actions in 9353 ms | worker javac 1247 MiB; PackHostMain 436 MiB; jkd 65 MiB |
| c5-g1_serial | warm no-op | 0.4 s | 1 s | 0.0 s | 1518 MiB | 3 | plan: 131 actions in 241 ms | worker javac 1100 MiB; PackHostMain 354 MiB; jkd 65 MiB |
| c5-g1_serial | body edit | 0.6 s | 1 s | 0.0 s | 1533 MiB | 3 | plan: 131 actions in 238 ms | worker javac 1104 MiB; PackHostMain 365 MiB; jkd 63 MiB |
| c5-g1_serial | ABI edit | 17.7 s | 79 s | 0.0 s | 1853 MiB | 3 | plan: 131 actions in 238 ms | worker javac 1416 MiB; PackHostMain 371 MiB; jkd 67 MiB |
| c5-g1_serial | settled +60 s | worker javac 517, jkd 48, PackHostMain 183 MiB |
| c6-parallel_oldcompiler | cold build | 38.6 s | 282 s | 0.1 s | 2727 MiB | 3 | plan: 131 actions in 8257 ms | worker javac 2423 MiB; PackHostMain 346 MiB; jkd 63 MiB; git 8 MiB |
| c6-parallel_oldcompiler | warm no-op | 0.4 s | 1 s | 0.0 s | 2761 MiB | 3 | plan: 131 actions in 257 ms | worker javac 2423 MiB; PackHostMain 275 MiB; jkd 63 MiB |
| c6-parallel_oldcompiler | body edit | 0.6 s | 1 s | 0.0 s | 2779 MiB | 3 | plan: 131 actions in 240 ms | worker javac 2424 MiB; PackHostMain 289 MiB; jkd 66 MiB |
| c6-parallel_oldcompiler | ABI edit | 15.0 s | 88 s | 0.0 s | 2957 MiB | 3 | plan: 131 actions in 241 ms | worker javac 2618 MiB; PackHostMain 302 MiB; jkd 70 MiB |
| c6-parallel_oldcompiler | settled +60 s | PackHostMain 264, jkd 49, worker javac 712 MiB |
| c7-c1only_g1threads | cold build | 44.8 s | 296 s | 0.1 s | 2338 MiB | 3 | plan: 131 actions in 13655 ms | worker javac 2142 MiB; PackHostMain 150 MiB; jkd 65 MiB |
| c7-c1only_g1threads | warm no-op | 0.4 s | 1 s | 0.0 s | 1347 MiB | 3 | plan: 131 actions in 306 ms | worker javac 1127 MiB; PackHostMain 155 MiB; jkd 65 MiB |
| c7-c1only_g1threads | body edit | 0.7 s | 2 s | 0.0 s | 1368 MiB | 3 | plan: 131 actions in 300 ms | worker javac 1142 MiB; PackHostMain 162 MiB; jkd 65 MiB |
| c7-c1only_g1threads | ABI edit | 15.9 s | 93 s | 0.0 s | 1827 MiB | 3 | plan: 131 actions in 303 ms | worker javac 1593 MiB; PackHostMain 183 MiB; jkd 70 MiB |
| c7-c1only_g1threads | settled +60 s | PackHostMain 163, worker javac 435, jkd 49 MiB |
| c4-oldengine_shenandoah | cold build | 45.0 s | 332 s | 0.1 s | 4579 MiB | 3 | plan: 131 actions in 11796 ms | worker javac 4351 MiB; PackHostMain 445 MiB; jkd 64 MiB |
| c4-oldengine_shenandoah | warm no-op | 0.4 s | 1 s | 0.0 s | 4519 MiB | 3 | plan: 131 actions in 274 ms | worker javac 4259 MiB; PackHostMain 195 MiB; jkd 64 MiB |
| c4-oldengine_shenandoah | body edit | 0.7 s | 1 s | 0.0 s | 4533 MiB | 3 | plan: 131 actions in 263 ms | worker javac 4263 MiB; PackHostMain 205 MiB; jkd 65 MiB |
| c4-oldengine_shenandoah | ABI edit | 16.1 s | 74 s | 0.0 s | 4693 MiB | 3 | plan: 131 actions in 268 ms | worker javac 4412 MiB; PackHostMain 216 MiB; jkd 68 MiB |
| c4-oldengine_shenandoah | settled +60 s | PackHostMain 189, jkd 49, worker javac 695 MiB |
| c8-proposed | cold build | 41.6 s | 245 s | 0.1 s | 2240 MiB | 3 | plan: 131 actions in 9915 ms | worker javac 2023 MiB; PackHostMain 210 MiB; jkd 64 MiB |
| c8-proposed | warm no-op | 0.4 s | 1 s | 0.0 s | 1454 MiB | 3 | plan: 131 actions in 286 ms | worker javac 1203 MiB; PackHostMain 187 MiB; jkd 64 MiB |
| c8-proposed | body edit | 0.7 s | 2 s | 0.0 s | 1470 MiB | 3 | plan: 131 actions in 265 ms | worker javac 1210 MiB; PackHostMain 194 MiB; jkd 66 MiB |
| c8-proposed | ABI edit | 16.8 s | 83 s | 0.0 s | 1995 MiB | 3 | plan: 131 actions in 257 ms | worker javac 1736 MiB; PackHostMain 203 MiB; jkd 68 MiB |
| c8-proposed | settled +60 s | worker javac 441, PackHostMain 177, jkd 48 MiB |
| c4-oldengine_shenandoah | cold build | 45.3 s | 286 s | 0.1 s | 4480 MiB | 3 | plan: 131 actions in 12256 ms | worker javac 4243 MiB; PackHostMain 463 MiB; jkd 65 MiB |
| c4-oldengine_shenandoah | warm no-op | 0.4 s | 1 s | 0.0 s | 4337 MiB | 3 | plan: 131 actions in 294 ms | worker javac 4077 MiB; PackHostMain 200 MiB; jkd 64 MiB |
| c4-oldengine_shenandoah | body edit | 0.7 s | 2 s | 0.0 s | 4361 MiB | 3 | plan: 131 actions in 265 ms | worker javac 4089 MiB; PackHostMain 208 MiB; jkd 66 MiB |
| c4-oldengine_shenandoah | ABI edit | 16.0 s | 73 s | 0.0 s | 4565 MiB | 3 | plan: 131 actions in 265 ms | worker javac 4281 MiB; PackHostMain 219 MiB; jkd 67 MiB |
| c4-oldengine_shenandoah | settled +60 s | PackHostMain 189, worker javac 649, jkd 48 MiB |
| c8-proposed | cold build | 38.8 s | 274 s | 0.1 s | 2242 MiB | 3 | plan: 131 actions in 9224 ms | worker javac 2031 MiB; PackHostMain 250 MiB; jkd 65 MiB |
| c8-proposed | warm no-op | 0.4 s | 1 s | 0.0 s | 2260 MiB | 3 | plan: 131 actions in 264 ms | worker javac 2010 MiB; PackHostMain 186 MiB; jkd 66 MiB |
| c8-proposed | body edit | 0.6 s | 1 s | 0.0 s | 2261 MiB | 3 | plan: 131 actions in 255 ms | worker javac 2010 MiB; PackHostMain 197 MiB; jkd 65 MiB |
| c8-proposed | ABI edit | 15.6 s | 85 s | 0.0 s | 2440 MiB | 3 | plan: 131 actions in 259 ms | worker javac 2191 MiB; PackHostMain 209 MiB; jkd 71 MiB |
| c8-proposed | settled +60 s | worker javac 432, jkd 50, PackHostMain 178 MiB |
```

Read in `docs/design/runtime-hosts.md` 5.7. In short: the compiler on G1 with compact headers
and 8/2 GC threads spends 13–15 % less CPU on the ABI edit than today at the same wall and shrinks
as far; Parallel is fastest but never gives its 1.4 GiB back; Serial peaks lowest but is 10–15 %
slower; ZGC and Shenandoah double the peak. The host plans the 65-member tree in a 128 or 192 MiB
Serial heap within 5 % of today's 512 MiB.

# Runtime hosts: the orchestrator's confirmation run (2026-11-28, load under 4 before each)

One run each of `TestRuntimeHostsOldJk` and `TestRuntimeHostsJkd` on a quiet machine, branch `java-lean` at its merge.

| | Java-only jk | jkd |
|---|---|---|
| cold build: wall; CPU; tree peak | 58.6 s; 283 s; 4,063 MiB | 38.7 s; 279 s; 2,158 MiB |
| warm no-op | 0.6 s | 0.4 s |
| body edit | 1.5 s (3 modules) | 0.7 s |
| ABI edit: wall; CPU; tree peak | 10.0 s; 54 s; 4,147 MiB (55 modules) | 16.2 s; 104 s; 2,260 MiB |
| whole test suite: wall; CPU; tree peak; processes | 166.6 s; 1,680 s; 10,152 MiB; 21 | 98.3 s; 1,559 s; 6,724 MiB; 22 |
| format check | 8.8 s, tree 3,503 MiB | no format lane |
| resident +1 min | 2,939 MiB in 4 | 1,465 MiB in 5 |
| resident +15 min | 320 MiB (engine) | 76 MiB (jkd) |
| no-op after 15 idle minutes | 1.9 s | 7.3 s (41 CPU-s in the restarted pack host) |
| body edit after that | 2.7 s | 1.4 s |

The ABI edit is the one clear loss on a quiet machine: 1.6 times the wall and twice the CPU, all in the `javac` worker (103 s). Not explained yet.

# The plan cache, shared pools (2026-11-28, branch `plan-cache`, worker Z2)

`TestSelfHostJavaTree` now waits for the pack host to idle out (`JK_PACK_HOST_IDLE_MS=15000`) and
measures the no-op after it. Same tree (`wip/pack-host`), same hour, the machine shared with three
other workers; the load average beside each run. `JK_PLAN_CACHE=0` is the same branch without the
cache.

| run | load | cold | warm no-op (plan) | no-op after the idle-out (plan) | body edit | ABI edit (53) | jkd peak |
|---|---|---|---|---|---|---|---|
| cache off | 4.7–8.1 | 43.4 s | 0.60 s (454 ms) | **7.04 s** (6,927 ms; host restarted) | 0.54 s | 16.6 s | 63–72 MiB |
| cache on, before two fixes | 5–9.5 | 40.0–54.6 s | 0.63–0.81 s (497–609 ms) | 0.22–0.33 s (126–217 ms) | 0.47–0.57 s | 15.6–16.0 s | 84–121 MiB |
| cache on | 5.3–7.1 | 40.5 s | 0.46 s (328 ms) | **0.20 s** (21 ms), no JVM started | 0.36 s | 15.5 s | 55–74 MiB |

The two fixes: the Java declaration first named the root's `plugins/` as a tree, so each of the
67 entries stamped every directory of 33 plugin modules (40 MiB more in jkd, half a second per
check); and entries stored by the cold build, right after the copy was written, were racy and
re-read on every check until they are now stamped afresh once verified. The first warm no-op
after a cold build still pays that one re-read (328 ms of plan). Single runs on a loaded machine:
the orchestrator's quiet re-measure decides the warm no-op against its 0.4 s bar (not shown met
here). The cache holds 0.9 MB for the tree (67 planning answers, 64 collect answers).

Two workspaces built one after the other (`TestTwoJavaWorkspacesShareWorkers`, the three-member
fixture twice with one source changed, load 13–18, one run each): pools per workspace
(`JK_POOLS_PER_WORKSPACE=1`) 5 processes (jkd, two hosts, two `javac`), 767 MiB resident after;
shared pools 4 processes (one `javac`), 536 MiB. Hosts stay one per workspace.

# Runtime hosts: branch `hosts` (2026-11-28, worker Z1)

`TestRuntimeHostsJkd` / `TestRuntimeHostsOldJk` with the switches added here: `JK_RTB_JFR=<dir>`
(JFR of every JVM around the ABI edit), `JK_RTB_UNTIL=cold|abi|tests|format`, `JK_RTB_VERIFY=1`
(every class file against a rebuild with no state and no action cache), `JK_RTB_SKIP_TESTS=1`,
`JK_RTB_OLD_JSONL=1`; `JK_PACK_*` reach the pack (`JK_PACK_TIMINGS=1`: host method times). Shared
machine, four workers; load (1-minute) beside each row. One run per row unless a range.

**The ABI edit (shared/host, 53 compiles).** JFR of both compilers: jkd 1,679 samples against
622, Error Prone 784 against 299, Lombok 204 against 35; the Java jk's timeline: 204 of 3,285
files compiled, jkd's labels 840 of 3,349 (jk-engine 97 against 400, shared/core 6 against 184).
Cause: jkd handed Zinc no producer analyses (`JavaCompileJob.classpathAnalyses` empty), the old
engine does (`ProducerAnalyses`). After (producer-state inputs, analyses checked against the copy):

| | load | wall | CPU | files |
|---|---|---|---|---|
| jkd before | 2–6 | 16.2 s | 94 s | 840 |
| Java jk | 4–6 | 9.5 / 10.7 s | 55 / 53 s | 204 |
| jkd after | 4–5 | 8.9 / 9.1 / 8.3 s | 46 / 43 / 39 s | 205 |
| jkd after, with the 5.7 GC flags | 18–21 | 8.7 s | 45 s | — |

Verify: 6,701 class files, 0 differ from a rebuild with no state and no action cache (38.8 s).

**Cold plan** (`JK_PACK_TIMINGS=1`, load 5–8): 8.3–8.8 s = toolchain/catalog 0.7, 65 × member/read
1.5–1.7, deps/resolve 3.5–3.9, plan/actions 2.0–2.1 s. JEP 514 AOT cache (41 MB, one training
run): 7.5–7.9 s. Resolve and plan over members in parallel: slower (resolve 5.3 s, host at its
512 MiB heap). The workspace lock parsed once instead of 2–3 times a member: no change (3.9 s).
None adopted. Host at a 192 MiB heap (adopted): cold plan 9.5–10.4 s at load 18–21, RSS 262–297 MiB.

**Whole test suite** (one driver on threads, `cost.childBytes`):

| | load | wall | peak tree | processes at peak | `junit` drivers |
|---|---|---|---|---|---|
| before (main's pack) | 22 | 107.7 s | 6,967 MiB | 25 | 1,301 MiB in 12 |
| after | 5→22 | 117.7 s | 6,752 MiB | 16 | 224 MiB in 1 |
| after, split | 15 | 96.7 s | 6,234 MiB | 15 | 228 MiB in 1 |
| after, one tools process | 1→16 | 93.4 s | 6,567 MiB | 14 | (in `javac`) |

**`jk format --check`** (after the ABI edit, fresh stores): Java jk 8.7 s, 108 CPU-s, tree 3,984
MiB with a 1,178 MiB formatter (load 3); jkd 11.2 s, 94 CPU-s, tree 2,468 MiB, the `javac` worker
2.05 → 2.19 GiB (load 1–7). Again with stamps: 0.4 s both. The same 53 files and the same error.

**Self-host test** (`TestSelfHostJavaTree`, load 12–15): cold 39.8 s, tree 2,416 MiB (jkd 64 MiB,
host 297 MiB, javac 2,144 MiB); no-op 0.6 s; body edit 0.56 s; ABI edit 8.3 s, tree 2,184 MiB.

Not measured: quiet-machine repeats of any of this, the first no-op after an idle-out, resident
after a minute.

# Java exact graph facts (branch `java-facts`, 2026-11-28)

The compile's `jk:graph` report against no facts (`JK_GRAPH_FACTS=0` writes every report empty;
the compile is otherwise the same). `TestJavaFactsCost` (`JK_E2E_FACTSBENCH=1`) runs both on
jk's tree in fresh homes under the self-host lock. These are single runs on a machine shared
with three other workers, load in the last column, so read them as indications. jkd's own
anonymous and file-backed peaks are in the class column from the third run on.

| facts | step | wall | tree CPU | tree peak | by class | load |
|---|---|---|---|---|---|---|
| on | cold build | 41.4 s | 306 s | 2413 MiB | javac 2165, host 285, jkd 63 MiB; javac CPU 254 s | 5.3 |
| off | cold build | 39.1 s | 284 s | 2521 MiB | javac 2248, host 316, jkd 64 MiB; javac CPU 232 s | 6.8 |
| on | first graph question (index) | 10.7 s | 44 s | — | jkd 582 MiB, 43 CPU-s | 6.4 |
| off | first graph question (index) | 10.6 s | 64 s | — | jkd 643 MiB, 63 CPU-s | 7.8 |
| on | ABI edit (53 compiles) | 19.1 s | 140 s | 2953 MiB | jkd **1016 MiB** | 5.3 |
| off | ABI edit | 18.4 s | 138 s | 2385 MiB | jkd 385 MiB | 6.8 |
| on (run 3) | ABI edit | 17.6 s | 109 s | 3292 MiB | jkd 1020 MiB: anon 774, file 253 | 8.6 |
| off (run 3) | ABI edit | 18.8 s | 112 s | 2145 MiB | jkd 394 MiB: anon 179, file 199 | 18.3 |

- **Build cost.** Cold build +6 % wall and +8 % CPU, all of it in the javac worker (+22 s of
  232). ABI edit +4 % wall in the first pair and −6 % in the second (noise at these loads). The
  target was under 5 % wall: the cold build is just over it, and a quiet-machine run is needed.
- **The reports.** 64 reports, 97–98 MiB, covering 3,351 sources.
- **The index.** It takes the same wall with the facts. jkd peaks 61–68 MiB lower and spends a
  third less CPU: 3,351 compiled sources are not parsed by tree-sitter, and 4,116 files still
  are (test sources, which `build -S` does not compile; bench fixtures in no member; non-Java
  files). Settled 10 s after the question: jkd 112 MiB against 92.
- **Loss: jkd during the ABI edit's build.** With a graph in memory, jkd's peak rises from
  ~390 MiB to ~1 GiB.
  - Cause: the refresh after the body edit before it marks 213 of the 360 files that use
    `Hashing` changed. A probe showed this, with only `Hashing.java` read and one report line
    decoded. The large overlay starts a background compaction, which is a whole base build.
  - Ruled out: report reading (now streamed, one line decoded), declared-state flips (probed),
    and the fixture and linker unit reproductions (neither shows it). Not fixed.
- Without a graph question no graph is built, and jkd stays at 63–65 MiB through the builds,
  as before.

## Parity: the Java-only jk's MCP graph tools against jkd's, on jk's tree

Run with `TestGraphParityJava` (`JK_E2E_PARITY=1`). Each system built a fresh copy (`build -S`),
then answered the same questions over its own `jk mcp`. The old jk ran on a private home and
port. One run each, load 5–8.

| question | old: wall | old: answer | jkd: wall | jkd: answer |
|---|---|---|---|---|
| first question (indexes) | 35.7 s | (compiles the tests first) | 10.5 s | (index from reports + tree-sitter) |
| usages `Hashing.sha256Hex` (3 overloads) | 2.65 s | 230 uses in main, 442 in tests; not complete (dynamic Groovy) | 0.57 s | 2,034 sites in 360 files; not complete (3,792 files syntactic) |
| usages `Hashing.sha256Hex(Path)` | 1.83 s | the parameter list is ignored: the same answer as all overloads | 0.33 s | that overload only: 682 sites in 260 files |
| usages `CodeGraphTool.call` (an implementation) | 2.03 s | 2 uses (through `McpTool.call`) | 0.34 s | 2 sites in 2 files, through `McpTool.call` |
| usages `McpTool.call` (interface method) | 1.96 s | 2 uses | 0.33 s | 34 in this run, of which 32 were the implementations; fixed after the run (an override is not a use): 2 |
| usages `@Guard` | 1.80 s | 8 in main, 70 in tests, 5 doc links | 0.33 s | 78 in 19 files |
| find `annotated=Guard` | 1.63 s | 67 declarations | 1.51 s | 73 declarations (the 6 extra not identified: lists truncated) |
| find `implements=McpTool` | 1.64 s | 36 | 1.27 s | 36 |
| read `ZincJavaCompiler` structure | 1.66 s | 96 lines, source order with line numbers | 0.33 s | 64 lines, a different order and selection |
| usages `ZincJavaCompiler.compileJava` transitive | 1.73 s | 97 methods (8 main, 89 tests), the chain ends at 5 hops | 0.33 s | 140 dependents in 31 files, stopped at 8 hops (follows type and field uses too, not only calls) |
| usages `org.jspecify.annotations.Nullable` (a library) | 1.77 s | refused: no such method, field or type | 0.50 s | 14,595 sites in 2,094 files, artifact named (`jar jspecify-1.0.1.jar`: the jar has no pom.properties) |

**Memory while answering.**
- Old: tree peak 7,339 MiB and 314 CPU-s. Of that, the compiler worker took 6,472 MiB (the
  engine compiles stale code and tests before it answers), the warm plugin 937 MiB and the
  engine 577 MiB.
- jkd: tree peak 2,850 MiB and 50 CPU-s. jkd itself peaked at 629 MiB; the rest is the javac
  worker resident from the build (2,046 MiB).

**Differences, explained or open.**
- *Completeness.* Neither system calls any answer complete. The old one stops at 8 dynamic
  Groovy sources; jkd stops at the 3,792 files with only syntactic facts.
- *Loss: test sources.* The old engine compiles the tests before it answers, so its test uses
  are exact. jkd's are exact only after a build that compiles tests (`jk build` without `-S`,
  or `jk test`). Under `-S` they are name-matched, and their member mentions link ambiguous to
  every overload.
- *Counts.* Superseded below: jkd now counts sites and holders split main/tests.
- *jkd ahead.* It picks one overload, finds library symbols with their artifact, and answers
  4–8× faster per question and 3.4× faster on the first one.
- *Outline and transitive usages.* Fixed below.

**Re-run after branch `refactor-answers` (2026-11-28).** The same test, one run at the default
budget (load 9.0 before, 12.0 between, 11.3 after) and one with `JK_E2E_PARITY_BUDGET=32000`
(whole lists, compared item by item). Walls from the first run:

| question | old: wall | old: answer | jkd: wall | jkd: answer |
|---|---|---|---|---|
| usages `Hashing.sha256Hex` | 2.07 s | 230 holders in main, 442 in tests | 0.66 s | 858 sites in 360 files; 682 holders: 233 main, 449 tests |
| usages `Hashing.sha256Hex(Path)` | 1.79 s | (all overloads) | 0.35 s | 682 sites in 260 files; 531 holders: 87 main, 444 tests |
| usages `@Guard` | 2.08 s | 8 in main, 70 in tests, 5 doc links | 0.43 s | 67 sites in 17 files; 67 holders: 50 main, 17 tests |
| find `annotated=Guard` | 1.77 s | 67 | 1.92 s | **67, the same declarations** |
| read `ZincJavaCompiler` structure | 1.66 s | 99 lines, source order | 0.38 s | 108 lines, source order, the same lines and 9 more |
| usages `compileJava` transitive | 1.70 s | 100 methods (9 main, 91 tests), 5 hops | 0.39 s | 102 callers (10 main, 92 tests), 6 hops; **the same 101 holder names** |

What changed and why (each with a test that failed before):
- *The 6 extra `annotated=Guard`* were GuardExtension's five methods (main sources, exact) and
  `GuardApiTest.the_prd_examples_are_readable_guards` (syntactic): each reads `Guard.class` or
  declares a `Guard` variable in its body. `query.Annotated` counted any use of an annotation
  type that was not marked, and an annotation on a parameter or local counted for its method.
  Now only an edge marked as an annotation, before the declaration's name, counts; the
  tree-sitter Java walker marks annotation uses as javac's facts do
  (`TestAnnotatedOnlyOnTheDeclaration`, `TestJavaAnnotationContext`).
- *`@Guard` usages, 67 against 78.* The same fix drops those 6 holders' 11 body sites from
  jkd's answer. The old answer's 78 counts them: its "uses of @Guard" include
  `getAnnotation(Guard.class)`. jkd's 67 are the annotations themselves, the same set its and
  the old `find annotated` give; that is the better answer to "@Guard". Its main/tests split
  differs (50/17 against 8/70): the old engine counts `src/guard` sources as tests; jkd splits
  by path (`query.TestPath`: a `test`/`tests`/`testFixtures`/`it` directory or a `*Test` name).
- *Sites against holders.* jkd counted edges: a name a syntactic file matched to three
  overloads was three uses (2,034 for `sha256Hex`). It now counts places, and the declarations
  holding them split main/tests (`TestUsagesCountsPlacesAndHolders`): 682 holders against 672.
  The 10 more are the uncompiled tests' ambiguous matches; those tests are syntactic under `-S`.
- *Structure view.* It listed direct members in id order with a path each. Now every
  declaration inside the type, nested, in source order at its line, the file and range once
  (`code.go` `structure`; `TestGraphTools`). The 9 more lines are declarations the old view
  misses: `sharedStamper` (a `volatile` field), three compact record constructors and five
  fields of nested classes. One header is cut by the pack's signature: `@Nullable` between
  modifiers drops `private final` (`URLClassLoader loader`, line 973), not fixed.
- *Transitive usages.* `Impact` follows every use (type uses, method references read as
  values). A method's transitive usages now follow calls only (`query.Callers`,
  `TestCallersFollowCallsOnly`), as the old engine's; `jk code impact` keeps every relation.
  The holder sets are equal; jkd's 6th hop is one chain the old engine stops at 5.

## Branch java-reach: test selection, repositories through jkd, dependency verbs (2026-11-28)

`TestSelfHostJavaTree` on the copy of `wip/pack-reach`, one run under `/var/tmp/jkd-selfhost.lock`,
load average about 9 at the start and up to about 39 while other workers' tests ran beside it (one
noisy run, no evidence of a change either way): cold 40.6 s, peak 2248 MiB for the process tree (jkd
63 MiB, host 289 MiB, javac 1988 MiB); no-op 0.68 s; body edit 0.62 s; ABI edit of `shared/host`
(53 compiles) 18.7 s at 2343 MiB. The default suite's plan and keys are what they were (a selection
adds key material only when one is asked for); jk's tree resolves from its own lock, so routing the
solve through jkd's `fetch/get` does not touch it.

# After wave Z, integrated (2026-11-28, branch `integ`, worker I1)

`plan-cache`, `hosts`, `java-facts` and `java-reach` merged on `integ`; `wip/pack-graph` and
`wip/pack-reach` merged into `wip/pack-host` and the pack assembled from it. The machine had no
other worker: load before each run beside it. One run of each, the same session, beside the
orchestrator's confirmation run above (`java-lean`).

| | Java-only jk (load 0.2) | jkd `integ` (load 3.6) | jkd `java-lean`, quiet (above) |
|---|---|---|---|
| cold build: wall; CPU; tree peak | 61.9 s; 334 s; 4,863 MiB | 42.9 s; 313 s; 2,420 MiB | 38.7 s; 279 s; 2,158 MiB |
| warm no-op | 0.6 s | 0.2 s | 0.4 s |
| body edit | 1.6 s (3 modules) | 0.4 s | 0.7 s |
| ABI edit: wall; CPU; tree peak | 9.9 s; 56 s; 5,102 MiB | 9.5 s; 49 s; 2,806 MiB | 16.2 s; 104 s; 2,260 MiB |
| whole test suite: wall; CPU; tree peak; processes | 167.2 s; 1,683 s; 12,359 MiB; 17 | 98.2 s; 1,510 s; 6,759 MiB; 20 | 98.3 s; 1,559 s; 6,724 MiB; 22 |
| `format --check`: wall; CPU; tree peak | 8.9 s; 112 s; 3,651 MiB (a 1.2 GiB formatter JVM) | 10.6 s; 104 s; 2,892 MiB (no formatter JVM) | no format lane |
| resident +1 min | 3,074 MiB in 4 | 1,376 MiB in 4 | 1,465 MiB in 5 |
| resident +15 min | 326 MiB (engine) | 89 MiB (jkd) | 76 MiB (jkd) |
| no-op after 15 idle minutes | 1.9 s | **0.2 s**, no JVM started (plan cache) | 7.3 s |
| body edit after that | 2.9 s | 1.2 s | 1.4 s |

Tests: jkd 18,099 cases, 63 failed (the same known failures of the rewritten copy as before, 63–64);
the old jk failed 3 modules, as in its earlier runs. Format: both flag the same 54 files and the
same error (`MiniJsonTest.java`: the formatter's "unclosed string literal"); jkd reports each file
as an error, the old jk as "unformatted" and counts one error. Losses in this pair: `format --check`
1.7 s slower (CPU and memory lower), and 3 more processes at the test peak (20 against 17). jkd's
cold build and ABI-edit peaks rose over `java-lean` (2,158 → 2,420, 2,260 → 2,806 MiB): the
graph facts, below. jkd's own peak 73–80 MiB on builds, 154 MiB during the format check (not looked
into).

**Self-host test** (`TestSelfHostJavaTree`, under the lock), the graph facts on (default) and off
(`JK_GRAPH_FACTS=0`, every report empty), one run each:

| | load | cold; tree peak (javac) | warm no-op | no-op after the idle-out | body edit | ABI edit; tree peak | jkd |
|---|---|---|---|---|---|---|---|
| facts on | 2.1 | 43.3 s; 2,739 MiB (2,466) | 0.49 s | 0.14 s, host not running | 0.40 s | 9.5 s; 1,518 MiB | 56–75 MiB |
| facts off | 3.5 | 38.9 s; 2,293 MiB (2,013) | 0.46 s | 0.13 s | 0.37 s | 8.6 s; 1,603 MiB | 63–79 MiB |

So the facts cost the cold build about 4.4 s (11 %) and 450 MiB of `javac` peak in this pair (Z3
measured +6 % wall on a busy machine). Not profiled. The 2.4 GiB whole-tree mark holds only with
the facts off.

**Client start** (`--version`, 30 runs after 3, spawned from Python, so both include its fork and
exec): Go `jk` 1.7–2.1 ms (median 1.8), the old native client 3.9–4.7 ms (median 4.5). This
contradicts the scoreboard's 0.8–1.1 against 2.4–3.1 ms (another harness); not resolved.

**By hand on jk's tree** (`TestSelfHostVerbs`, opt-in `JK_E2E_SELFHOST_VERBS=1`, private home,
after `build -S`, load 0.6): `jk format --check` exit 1 in 10.9 s (the 54 files and the error);
`jk deps -m shared/host` printed the resolved tree in 11 ms; `jk test -m shared/host -S
cc.jumpkick.host.AtomicWritesTest` passed in 3.6 s (one member, its results not cached on the first
run: "the tests read 3 input(s) their key did not hold yet"); `jk code usages
'Hashing.sha256Hex(Path)'` answered in 10.3 s (the first question indexes) with 509 lines of callers (not checked one by
one), tier mixed: 3,289 files "changed since their last build or did not compile" answer from
syntactic facts (the first named is a `package-info.java`; most are presumably the test sources
`build -S` does not compile, since shared/host, whose tests had just compiled, is not among the
members listed; not checked).

**Classes against a rebuild** (`JK_RTB_VERIFY=1 JK_RTB_UNTIL=abi`, load 5.7, graph facts and the
plan cache on, producers' state hints in every compile): after cold, no-op, body and ABI edits,
6,721 class files, 0 differ from a full rebuild with no state and no action cache (40.4 s). ABI
edit 9.4 s, 47 CPU-s.

# Lean 2: the Java side's measured losses (2026-11-28, branch `lean2`, worker A1)

Shared machine (three other workers), load average beside each figure; single runs unless a range.
The Java is `wip/pack-host` at `d0b84f991c`.

**Cold plan, the host alone.** `TestSelfHostPlanCapture` (opt-in) records a cold build's host
streams (`JK_E2E_PLAN_WRAP`: a script that `tee`s the host's stdin and stdout); a replay (a scratch
script, not kept: start the host with the recorded argv and environment, send the recorded requests
one at a time as jkd does, answer the host's own requests from the recording) times each method.
Same capture, alternating runs:

| jars | load | describe; 65 reads; resolve; catalog; plan | total | host CPU |
|---|---|---|---|---|
| `main`'s | 10 | 0.1; 1.7–2.0; 4.5–5.0; 0.1; 2.0–2.3 s | 9.0 s | 40 s |
| this branch | 15 | 0.1; 0.86–0.98; 0.74–0.97; 0.1–0.2; 0.31–0.49 s | 2.2–3.1 s | 9.5–10.9 s |
| this branch, JEP 514 AOT cache (37 MB, one training run) | 15 | 0.08; 0.71–0.77; 0.68–0.80; 0.05; 0.32–0.36 s | 1.9–2.2 s | 7.8–8.3 s |
| warm, the same host asked again | 15 | —; 0.04–0.06; 0.02; 0.01–0.02; 0.14–0.20 s | 0.22 s (was 0.32) | — |

Found by JFR (allocation and 1 ms execution samples), in this order of size: (1) `JkBuildParser`
parsed a manifest read through a bound `ManifestOverlay` every time (its memo was for disk reads),
and the host binds one on every call: 65 member reads parsed the workspace's 65 manifests each.
(2) `RequestScope` remembered nothing under an overlay, and no host call was a job request, so
`WorkspaceClasspath`'s index and units were rebuilt per member per classpath. (3) jk's 33 plugin
descriptors were registered per member directory. (4) A warm plan re-read every manifest with tomlj
(`Unsupported`). Every reply but the pack's code digest is byte-equal to `main`'s. The host stays at
`-Xmx192m` (206–264 MB resident). Still in the cold plan: SHA-256 of the Maven repository's jars the
lock names (530 MB here, about a third of the resolve; the host re-hashes on every start), and
C2 compiling (9 of its 10 CPU-s are JIT). The AOT cache is not adopted: 0.3–0.9 s for a training
step and a cache file per JDK and jar set nobody manages yet.

Through jkd, a test plan of the whole tree (254 actions) on a restarted host: 3.5 s at load 14–19
(`TestSelfHostJavaTests`, runs 2–3); 1.5–1.7 s on a warm host (load 11–15).

**Graph facts.** `GraphFacts.write` held each member's report whole (a UTF-16 builder, its string,
its bytes): 1.8 of the 3.0 GB the facts allocated in a cold build, and the `javac` peak's extra
when large members ended together. Now streamed. Cold build, facts on against off
(`TestSelfHostPlanCapture`, load 9–29): `javac` peak 1,998 / 2,060 / 2,090 MiB on, 2,003 / 2,133 /
1,976 off; walls 64.2 / 49.8 / 43.1 s on, 41.7 / 69.9 / 41.5 off. The memory cost is gone (was
+450 MiB); the wall cost is not separable from this noise (the facts are about 5 % of the
compiler's CPU samples); every report byte-equal to the old writer's.

**Whole test suite** (`TestSelfHostJavaTests` whole, run 1; processes = jkd, host, compiler, driver
and every other process in the tree):

| | load | wall | tree peak | processes at the peak | most at once | compiler at the peak |
|---|---|---|---|---|---|---|
| before the early trim | 7–15 | 101 s | 7,011 MiB | 28 | 28 | 1,839 MiB |
| early trim | 1–14 | 90 s | 6,715 MiB | 15 | 26 | 2,698 MiB |
| early trim | 19 | 93 s | 6,627 MiB | 15 | 25 | 3,349 MiB |
| early trim | 9–15 | 103 s | 6,622 MiB | 15 | 25 | 2,641 MiB |
| early trim, one tools process (`JK_PACK_JAVA_ONE_TOOLS=1`) | 11–15 | 91 s | 6,519 MiB | 15 | 21 | 1,977 MiB |

The early trim: when a run has nothing left for a pool, its idle workers get `worker/trim` at
once, not after 5 s idle; the compiler then sits at about 0.9 GiB beside the suites instead of
1.9 GiB. The peak moved to the start, where test compiles overlap the first suites (the compiler
at 2.6–3.3 GiB). The 6.0 GiB target is **not met** (6.5–6.7 GiB); the pack starts at most 12 test
JVMs at once (2 run slots each), and the rest at the peak are what the suites start themselves.
One tools process is within the noise of split; split stays the default.

**Test plans cached.** Plans holding `java:test` are now kept (`PlanReads.listings`, the host's
test reads). On jk's tree two more things kept them from being reused, both found with
`JK_PLAN_CACHE_DEBUG=1`: the class walls the plan read (rewritten after every run; the plan now
reads only the split, a count) and member/read's package order, which differed between host
processes, so every replay to a restarted host failed and re-planned without the cache. After
both fixes (load 10–16, host idle-out 15 s between runs): runs 2 and 3 reuse 66 of 67 answers and
ask the host only `plan/actions` (3.4 s with the host restart), because a suite's read record
changed between them (`suite-reads/test-inputs-…` of one member: an input that did move, the
suite's reads not yet settled). **Target "`jk test` with nothing changed starts no planner" not met
on jk's tree**; met on the fixture (`TestJavaTestPlanCached`). Run 1 of that session: 90 s, 6,487
MiB.

**Format.** `jk format --check` (`TestSelfHostVerbs`, load 9–14): 11.2 s; was 10.6 s (load 3.6) and
the Java-only jk 8.9 s. Not profiled further: both run jk's `CodeFormatter` on 8 threads (its cap).
**Not closed.**

## Branch refactor: the wide-recompile memory, tests exact under -S, rename and delete (2026-11-28, worker A2)

Shared machine (three other workers), one run per row unless a range is given, load beside each.
Java of `wip/pack-refactor`.

**jkd with a graph in memory during an ABI-edit build** (`TestJavaFactsCost`, mode on; jkd's
own peak RSS, anonymous and file-backed apart):

| | jkd peak | anon | file | load |
|---|---|---|---|---|
| before (`integ`) | 934–993 MiB | 724–798 | 209 | 8.5 |
| no background compaction | 600–602 MiB | 396 | 311–328 | 11–15 |
| + GOGC 25 in post-build refreshes and snapshot writes, old base's pages dropped | 454–479 MiB | 240–260 | 225–320 | 16–36 |

Cause: a graph question or the anchors refresh of the previous build ran after the bench had
edited `Hashing.java` and before its compile wrote the new report, so that one refresh parsed it
with tree-sitter (its `sha256Hex(+1)`-style ids stood in for the exact ones). The next build's
refresh brought the exact ids back, and the 213 test and fixture files that call `sha256Hex` by
name (ambiguous to every overload) changed targets: an overlay past base/32, which started a
background compaction (a second whole graph in the heap) beside the snapshot merge that every
change already writes and the linker adopts. Profiled with `JKD_HEAP_PEAKS` and a per-mapping
smaps sampler. **Target 200 MiB not met**: what is left is the overlay (39 MB index for 213 files),
the merge's arrays, and file-backed pages of the old and new snapshots and the frozen linker.

**Tests exact without slowing `build -S`** (`TestJavaTestsExactCost`):

| | figure | load |
|---|---|---|
| first question after a cold `build -S` | 10.7 s, starts the background compile (59 members) | 8.5–10.2 |
| `build -S` asked while it runs | 0.2–0.3 s; the compile yields (cancelled) and starts again when idle | 10.2–14.6 |
| background compile, first round | 31–42 s with one yield, 31–34 s alone; passed | 7–22 |
| files left without exact facts | 297 that no build compiles (package-info, JS, resources templates, guard fixtures): logged, not retried | — |
| jkd peak during it | 979–1,005 MiB (3,400 test files turn exact in one refresh) | 7–14 |

Found on the way: a cancelled build left every next compile in the same worker failing with
`bad class file … ClosedChannelException` (an interrupt closed the channels of javac's cached
jars; 4,899 errors in the next `server/engine` build). The worker no longer interrupts a
compile on cancel. `package-info.java` now gets its package as an exact fragment.

**Not met:** jkd's peak near 1 GiB while 3,400 files flip tier at once. A synchronous compaction
threshold at the base's size was tried and made it 1,557 MiB (answers read the huge overlay until
the snapshot replaced it); the overlay's out-edge index is now built only for queries (the merge
reads none). After those 297 files the tier stays `mixed` (guard sources and templates).

**Rename on jk's tree** (`TestJavaRenameOnTree`, through `jk mcp`, after a cold `build -S`):

| rename | wall | CPU | tree peak | jkd | load |
|---|---|---|---|---|---|
| `Hashing.sha256Hex(Path)` → `sha256HexOf`: 362 edits in 153 files, guard uses listed as candidates | 55.1 s (the first test compile is ~30 s of it) | 370 s | 4,524 MiB | 870 MiB | 7.0 |
| `ZincJavaCompiler.compileJava` (2 overloads) → `compileJavaSources`: 43 edits in 17 files | 5.4–6.4 s | 13–19 s | 1.9–2.8 GiB | 561–806 MiB | 6.6–7.6 |

Each passed its proof. The Java-only jk's rename was not run on the same tree: no comparison.

# Agent benches: tier 0 and graph retrieval on both systems (2026-11-28, branch `agents`, worker A3)

The earlier repository's two agent-facing benches, made runnable against jkd and against the
Java-only jk, each on a private home, with one command each. The earlier repository is read, never
written. Nothing here called a model.

**What tier 0 is.** In the earlier bench every tier drives a real coding agent, tier 0 included
(`bench/agent-loop/smoke-test`: two tasks on a 166-line Java fixture, `smoke/tasks.toml`). So "tier 0
with no model calls" is that tier with the agent replaced by the scripted oracle the bench's own
harness has (`harness --driver scripted`): the same fixture, tasks, preflight (jk's AGENTS.md
section; an MCP `tools/list` that offers `usages`) and grading (recall and precision of the answer's
`Type.method` lines), with the one call each task's prescription names made over `jk mcp` and its
answer taken as written. It measures the tools and the wiring, not an agent.

```
JK_E2E_AGENTBENCH=1 TMPDIR=/var/tmp/x go test -tags bench ./e2e -run TestAgentBenchTier0 -v       # tier 0, scripted, both systems
JK_E2E_AGENTBENCH=1 TMPDIR=/var/tmp/x go test -tags bench ./e2e -run TestGraphRetrievalBench -v   # graph-retrieval questions over MCP
  # JK_GR_REPOS=commons-cli,commons-lang picks corpus repositories; JK_E2E_NETWORK=1 lets jkd fetch what its seeded store lacks
e2e/agentbench/run --system jkd  --preflight      # the earlier harness's prepare + preflight on jkd, no model
e2e/agentbench/run --system java --preflight
```

The Java-only arm copies the installed client and engine (`~/.jk/bin`, `lib`, its plugins' part of
the store and its short-name catalog, about 470 MB) and a JDK 25 into a private home with its own
HTTP port, and stops only that home's engine. The jkd arm is the e2e harness's (this tree's jk, jkd
and Java pack).

**Tier 0, scripted, three runs** (load 31, 28 and 24 at their starts; walls are single noisy runs):

| arm | task | outcome | prepare (build -S, jk agents) | preflight | the call | verify |
|---|---|---|---|---|---|---|
| Java-only jk | smoke-callers | green: recall 1.00, precision 1.00, 861 bytes | 7.9 / 6.0 / 10.9 s (engine start) | 0.10 / 0.09 / 0.11 s | usages 0.42 / 0.42 / 0.64 s | |
| Java-only jk | smoke-rename | green: renamed, built | 0.5 / 0.4 / 1.3 s | 0.03 s | rename 1.1 / 0.9 / 5.1 s | 0.07 / 0.07 / 0.34 s |
| jkd | smoke-callers | green: recall 1.00, precision 1.00, 423 bytes | 1.8 / 1.3 / 4.3 s (daemon start) | 0.01 s | usages 0.00–0.01 s | |
| jkd | smoke-rename | **red: rename is not on tools/list** | 0.6 / 0.5 / 1.1 s | 0.01 s | | |

Both name exactly `Billing.charge`, `Ledger.transfer` and `Refunds.refund` and not the decoy
`Journal.post`. **Loss: the rename task**, until the refactoring engine (worker A2) serves `rename`.
`tools/list` on the wire: the Java-only jk's default list is 6 tools in 3,167 bytes, extended 41 in
19,671; jkd's 5 in 2,390 and 23 in 8,852 (fewer tools: no rename, run or the other absent ones).

**The harness's own preflight** (`e2e/agentbench/run --preflight`, load about 30): the Java-only jk
passes both smoke tasks (72 edges); jkd passes smoke-callers (255 edges) and failed smoke-rename's
baseline twice, on Maven Central answering HTTP 429 to a metadata fetch
(`org/opentest4j/opentest4j/maven-metadata.xml`) that the Java-only jk did not make (its store copy
answered). Not investigated: whether jkd's resolution should have had that answer cached (plan
Status: "the metadata TTL cache for a repository routed through jkd" is not done).

**Graph retrieval** (`TestGraphRetrievalBench`; the earlier bench's questions and truth, its corpus
under `~/.cache/jk-bench/graph-retrieval`, its `grade()` ported; its `jk-tool` arm's calls made over
MCP on both systems because the Go CLI has no `code find -I` or `code read`): commons-cli, 37
questions, load 43:

| arm | kind | questions | recall | precision | tokens (median) | wall (median) |
|---|---|---|---|---|---|---|
| Java-only jk | (build -S 9.9 s; first question 3.1 s, the index) | | | | | |
| Java-only jk | callers | 20 | 1.00 | 0.47 | 429 | 0.03 s |
| Java-only jk | implementers | 4 | 1.00 | 0.88 | 141 | 0.02 s |
| Java-only jk | overrides | 3 | 1.00 | 0.48 | 214 | 0.02 s |
| Java-only jk | definition | 10 | 1.00 | 0.93 | 44 | 0.04 s |
| jkd | not built: Central answered 429 for `commons-parent-105.pom.sha1` (5 of the lock's packages are not on this machine for the seeded store) | | | | | |

gs-multi-module: the Java-only jk answered its 4 definition questions (recall 1.00, precision 1.00,
32 tokens); **jkd cannot build it**: the Java pack refuses the `[spring-boot]` table (§2 of
`docs/parity.md`). commons-lang: 10 packages missing locally, not run. So the graph-retrieval
comparison is **not made yet**; the command is ready for a machine where Central answers or the
corpus' packages are in the store.

**Tiers 1 and 2** call models and were not run. The commands, each on a private home (the base is
`$JKD_AGENTBENCH_BASE/<system>`, default `/var/tmp/jkd-agentbench/<system>`; the corpus is the
earlier bench's, set up once with its `bench/graph-retrieval/bench setup`):

```
# tier 1, the screen: night-plan's TIER1, every agent, one run per cell, on each system
T1="--task petclinic-callers-addpet --task cl-impact-ispackage --task petclinic-rename-telephone \
  --task petclinic-delete-dead-code --task petclinic-move-phone-format --task petclinic-pullup-display-name \
  --task petclinic-extract-interface-contact --task commons-lang-delete-dead-code --task commons-lang-move-clip \
  --task commons-lang-pullup-same-sides --task commons-lang-extract-interface-elapsed \
  --task cl-library-text-interfaces --task petclinic-depdiff-data-commons"
e2e/agentbench/run --system java screen-ff --series 50 $T1
e2e/agentbench/run --system jkd  screen-ff --series 51 --baseline 50 $T1
# tier 2, the collection: every other task of tasks.toml, the no-graph arm three times
e2e/agentbench/run --system jkd  change-tasks --list                     # the task names
e2e/agentbench/run --system java screen-ff --series 52 --task <each remaining task> …
e2e/agentbench/run --system jkd  screen-ff --series 53 --baseline 52 --task <each remaining task> …
e2e/agentbench/run --system jkd  screen-ff --series 54 --arm codex=jk-nograph --runs 3 --task …
# tier 0 with a real agent, one agent, minutes
e2e/agentbench/run --system jkd  smoke-test --driver codex --arm jk
e2e/agentbench/run --system java smoke-test --driver codex --arm jk
```

On jkd the launcher rewrites each sandbox's manifests to jkd's format (folded into the baseline
commit), runs `jk code status --refresh` for the harness's `jk graph build`, drops only the
preflight's `target/graph/graph.bin` check (the edge count is still checked) and reports jkd's
build id; every other line of the harness is the earlier repository's. Expect the rename and
refactoring tasks to fail on jkd until A2's engine is wired, and the Spring tasks (petclinic) not to
build until the Java pack builds `[spring-boot]`.

## Branch ship: what a Java member ships (2026-11-28, worker A4)

At first a library's `jk build` also wrote its `-sources` jar, as jk's build does, so jk's tree
planned 193 actions where `main` plans 131 (62 sources jars; the jk-workspace members' POMs were
already the jar's). The first three runs below are that shape; the A/B after them moved the sources
jar to `package`, `install` and `publish`. `TestSelfHostJavaTree` under `/var/tmp/jkd-selfhost.lock`, the Java of
`wip/pack-ship`, beside `main` with `wip/pack-host` run in between; three single runs on a shared
machine, load beside each:

| | `ship`, load 30–38 | `main`, load 25 → 9 | `ship`, load 9 → 5 |
|---|---|---|---|
| cold: wall; tree peak (javac) | 86.6 s; 2,316 MiB (2,018) | 47.5 s; 2,273 MiB (1,983) | 42.6 s; 2,751 MiB (2,462) |
| warm no-op | 0.67 s | 0.61 s | 0.55 s |
| no-op after the idle-out | 0.16 s | 0.18 s | 0.14 s |
| body edit | 0.51 s | 0.39 s | 0.43 s |
| ABI edit: wall; tree peak | 11.6 s; 1,498 MiB | 9.9 s; 1,578 MiB | 10.7 s; 1,770 MiB |
| jkd | 69–82 MiB | 64–77 MiB | 63–80 MiB |

Noise covers any difference: the quietest `ship` run is the fastest cold build of the three, and
its 2,751 MiB peak sits inside the facts-on range already recorded above (2,739 MiB); the first
`ship` run doubled its wall at load 30–38. Not measured: the 62 sources jars' own CPU, and a quiet
A/B. An earlier `ship` run, before `jk native` became the only way to a native image, linked the
CLI's native image (`enabled = "always"`) inside the cold build: 79.7 s, a 4,281 MiB tree peak
(native-image 2,925 MiB); that run is why no build plans one now.

The new e2e tests (load 11–23): `TestJavaShip` (install, a refused and a signed publish of 45 files
to a loopback repository through jkd's `fetch/put`, a Central dry run) 4.8–7.1 s; `jk publish`
itself 0.45–0.50 s. `TestJavaAppOutputs` (fat jar, lib dir and archive, jlink image trained and
started, jlink archive, all replayed by the second build, `jk run` with jvm-args) 8.4–9.5 s.
`TestJavaNativeImage` (opt-in): `jk native` of a hello-world main 15.9 and 20.4 s with GraalVM 25.

**The sources jars' cost, A/B** (load 5–14, one run each, the same session): the 62 sources jars on
the shared `javac` worker beside the compiles took the cold build's tree peak from 2,308 MiB
(javac 2,037; sources switched off by a temporary knob, 45.8 s) to 2,844 MiB (javac 2,561; 43.3 s),
in line with the 2,751 MiB run above. With the sources jar planned only under `package`, `install`
and `publish` (132 actions: `main`'s 131 and pack-host's lib-dir archive), the final run: cold
46.0 s, tree peak 2,386 MiB (javac 2,097), warm no-op 0.53 s, no-op after the idle-out 0.22 s, body
edit 0.41 s, ABI edit 10.2 s at 1,934 MiB, jkd 62–78 MiB (load 5–7). Why a sources jar costs the
compiler JVM that much was not looked into (G1 growing the heap for the zip buffers is a guess).

## After wave A, integrated (2026-11-28, worker I2, branch `integ`)

`lean2`, `refactor` (with `refactor-answers`), `agents` and `ship` merged into `integ`; the Java of
`wip/pack-refactor` and `wip/pack-ship` merged into `wip/pack-host`. No other worker ran; the load
is given beside each run (the owner's own work came and went: 0.1–12). Single runs unless a range
is given: the orchestrator re-measures quietly.

**The two systems, one session** (`TestRuntimeHostsOldJk` at load 0.6, then `TestRuntimeHostsJkd`
at load 0.6; jk's tree, `build -S` for the builds):

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build: wall; CPU; tree peak | 62.3 s; 344 s; 3,017 MiB | 36.1 s; 262 s; 2,270 MiB | wins |
| warm no-op | 0.6 s | 0.2 s | wins |
| body edit in shared/host | 1.5 s | 0.5 s | wins |
| ABI edit: wall; CPU; tree peak | 9.6 s; 54 s; 3,298 MiB | 10.2 s; 57 s; 1,641 MiB | **loses 0.6 s and 3 CPU-s** (one run each), wins memory |
| whole test suite: wall; CPU; peak; processes | 169.2 s; 1,726 s; 12,047 MiB; 25 | 97.5 s; 1,547 s; 6,044 MiB; 15 | wins; under the 6.0 GiB target (5.9 GiB, one run) |
| `format --check` | 9.1 s; 111 CPU-s; 3,605 MiB | 10.6 s; 98 CPU-s; 3,010 MiB | **loses 1.5 s**, wins CPU and memory |
| resident 1 / 15 min after the last command | 3,028 MiB in 4 / 328 MiB | 1,432 MiB in 4 / 94 MiB | wins |
| first no-op after 15 idle minutes | 1.9 s | 0.1 s, no JVM | wins |
| body edit after that | 2.8 s | 1.2 s | wins |

**The self-host test** (`TestSelfHostJavaTree` under the lock, the final jars, load 10 → 7): cold
36.4 s at a 2,390 MiB tree peak (javac 2,141, jkd 77), warm no-op 0.57 s, no-op after the idle-out
0.15 s with no JVM, body edit 0.40 s, ABI edit 10.3 s; jkd 67–81 MiB throughout.

**The sources jars back in `jk build`.** Branch `ship` had moved a library's `-sources` jar out of
`jk build` for +536 MiB of cold peak (2,308 → 2,844 MiB). On the merged tree, three A/B pairs of the
self-host test (a temporary `JK_PACK_SOURCES_IN_BUILD` knob, load 3–5, 193 actions against 132):
with the 62 jars 2,485 / 2,279 / 2,341 MiB (javac 2,239 / 2,040 / 2,101), without 2,314 / 2,330 /
2,314 MiB (javac 2,069 / 2,051 / 2,024); cold walls 35.7–36.2 s against 36.2–37.6 s. The median
cost is 27 MiB, within the 100 MiB bar, so the jar is in every build again, as jk's, and the knob
is gone. The javac worker's G1 log shows no larger heap with them (1,490 against 1,600 MiB
committed at most). Why `ship` measured 536 MiB was not established; its branch did not have
`lean2`'s streamed graph facts writer (1.8 GB of report held in the compiler), a plausible cause,
unverified.

**A graph in memory** (`JK_E2E_SELFHOST_GRAPH=1`, load 0.9): the first graph question 10.6 s with
jkd at 590 MiB; then the background test compile it starts (59 members' tests) ran during the 130 s
wait: with every slot the javac worker reached **3,901 MiB and the tree 4,271 MiB**; with the
compile capped at 4 actions (`testCompileWorkers`, this branch) 2,820 and 3,204 MiB. Still above the
2.4 GiB of a cold build: **a cost** of asking a graph question on a `build -S` tree. After it, with
the graph held: warm no-op 0.17 s (jkd 168 MiB), no-op after the idle-out 0.16 s (141 MiB), body
edit 0.41 s (250 MiB), ABI edit 10.0 s (254 MiB). The uncapped run before: body edit 0.82 s
(317 MiB), ABI edit 12.2 s (358 MiB).

**Rename, both systems on the same tree** (`TestJavaRenameOnTree` with `JK_E2E_RENAMEBENCH=1`,
`TestJavaRenameOldJk` with `JK_E2E_RENAMEBENCH=old`; each a cold `build -S` of its own copy, then
the MCP `rename` with `check=false`, the edits counted by git, then `build -S`; load 3.0–7.4):

| | Java-only jk | jkd |
|---|---|---|
| `Hashing.sha256Hex(Path)` → `sha256HexOf`: wall; CPU; tree peak | 36.6 s; 290 s; 6,495 MiB | 53.0 s; 361 s; 4,063 MiB (javac 3,761, jkd 872) |
| its edits | 154 files, 356 lines: 359 calls, 2 doc links, 4 comment mentions | 153 files, 352 lines: 1 declaration, 361 uses |
| verified | **no**: it missed `clients/cli/src/fixtures/.../EngineTestSupport.java:63`, and `build -S` after it fails there | yes: built, the compiler finds the new name at every planned site and the old one nowhere; `build -S` after passes |
| `Hashing.fileHex(MessageDigest, Path)` (private) → `digestFileHex` | refused after the first rename ("5 sources edited since the last build"); alone on a fresh copy: 37.3 s; 311 s; 7,118 MiB | 6.2 s; 15 s; 1,826 MiB |
| its edits | 2 files, 5 lines: the 3 uses, plus `jk-guards.toml`'s `Hashing#fileHex(**)` and a `{@link #fileHex}`, which name every overload (the public `fileHex(String, Path)` keeps its name) | 1 file, 3 lines: the declaration and its 2 calls; proven |

jkd is slower on the wide rename (**loses 16.4 s**: about 30 s is the build that compiles every
member's tests first, uncapped, which is also why javac reaches 3.8 GiB) and faster on the small
one; it uses less memory on both, and its answer is proven where the Java-only jk's left the tree
failing to compile. The old one's comment and doc-link edits are things jkd does not do (no text
or prose candidates).

**`jk install` and `jk publish --dry-run` of jk's tree** (after the cold build, same runs): `jk
install -S` 0.6 s at a 1,532 MiB tree peak through jkd (into the private Maven repository) against
3.3–3.4 s at 2,858–3,884 MiB through the Java-only jk (which also writes its launcher into the jk
home's `bin`). `jk publish --dry-run -S` compares nothing yet: jkd refuses in 0.3 s because the
tree's `[publish] key-file` (`target/central-release-key.asc`) is not there; the Java-only jk
exits 2 in under 0.1 s with no output (not looked into).

**Graph questions** (`TestGraphParityJava`, under the lock, load 4.3 → 6.9): the first question,
index included, 35.5 s on the Java-only jk and 10.5 s on jkd; memory while answering 6,655 MiB
against 3,633 (jkd itself 811). Per question (wall, old against jkd): usages of an overloaded
method 2.16 / 0.54 s, one overload 1.77 / 0.35, an implementation through its interface 2.01 /
0.34, an interface method 1.97 / 0.34, an annotation's uses 1.79 / 0.35, declarations annotated
1.63 / **1.96**, a type's implementations 1.65 / **5.59**, an outline 1.67 / **4.13**, impact 1.62 /
**3.12**, a library symbol 1.88 / **5.59** (the old jk does not answer it; jkd does). jkd **loses the
last five**; the background test compile its first answer started was running beside them (not
separated).

**Agent bench tier 0** (`TestAgentBenchTier0`, scripted, load 4.6): all four green. Callers:
recall and precision 1.00 on both, 861 bytes and 0.46 s against 471 bytes and 0.01 s. Rename (red
on jkd before this merge): renamed and built on both, 0.90 s against 0.18 s. `tools/list`: default
6 tools in 3,167 bytes against 6 in 3,066 (rename now listed); extended 41 in 19,671 against 26 in
10,419 (publish, rename and delete added).

**Checks on `integ`:** `gofmt -l .` empty; `go vet ./...` on linux, windows and darwin; `go test
-race -short ./...`; `go test ./e2e ./packs/java/...` plain, with `JK_E2E_NETWORK=1
JK_PACK_JAVA_NETWORK=1` and with `JK_PACK_JAVA_ONE_TOOLS=1` (no test skipped for want of packages:
see `javatest.Seed` and `JkdFetch` below); `TestJavaNativeImage` with GraalVM 25 (jk native 14.0 s);
`jk test -m server/pack-host -X` through the installed jk on a private home with jk's guards (69
tests).

**Why Java e2e tests were skipping.** With jkd's transport the pack's `MavenRepo` has no HTTP client,
so jk's one-day version-list cache (`<store>/metadata`, `MavenMetadataCache`) was never used: every
first lock asked Maven Central for each package's `maven-metadata.xml`, and Central's rate limit
(HTTP 429) made `firstJavaBuild` skip the test, or fail it under `JK_E2E_NETWORK=1`. `JkdFetch` now
keeps that cache in jk's layout (a day fresh, a stale copy on a refusal, never for a loopback
repository; `JkdFetchTest`), and `javatest.Seed` copies the real store's cache stamped fresh, as
jk's `TestStoreSeed` does.

# Lean 3: graph answers, the background compile, the rename's scope, overlaps (2026-11-28, branch `lean3`, worker B4)

Shared machine (three other workers; load 4–28, beside each figure); single runs unless a range is
given. jkd alone on jk's tree (the `wip/pack-host` tree), `TestGraphParityJava` with
`JK_E2E_PARITY=jkd` (new: jkd alone, the questions twice, during and after the background test
compile; `JKD_PPROF` and `JK_E2E_PARITY_OUT` keep a CPU profile per round and jkd's log;
`JK_E2E_PARITY_FIRST=1` profiles the first question instead).

**Graph questions** (wall per question; before = `integ` at load 3–9, after = `lean3` at load 7–9):

| | before: during / after the compile | after: during / after |
|---|---|---|
| usages (5 questions) | 0.34–0.46 / 0.33–0.35 s | 0.10–0.36 / 0.09–0.11 s |
| declarations annotated | 2.38 / 1.70 s | 0.11 / 0.10 s |
| a type's implementations | 7.34 / 1.27 s | 0.10 / 0.10 s |
| outline of a large file | 6.12 / 0.33 s | 0.10 / 0.10 s |
| impact | 3.79 / 0.34 s | 0.11 / 0.10 s |
| a library symbol's uses | 6.76 / 0.54 s | 0.29 / 0.33 s |
| first question (index) | 10.3–10.8 s | 8.0–10.1 s |

The Java-only jk: 1.6–2.2 s per question, 35.5 s first (BENCH "After wave A"). What the profiles
showed and what changed: every question's refresh walked the tree through `path.Match` for each
`.gitignore` rule with `**` backtracking (11.6 → 0.7 µs a path, compiled segments) and the
extractor registry's globs (compiled suffix and literal matchers); `find` scanned 340,000 nodes with
a memoised glob for `implements=`/`annotated=` (now from the target's incoming edges, the same
filters after: `query.Referrers`, `FindAmong`; the glob is linear and allocation-free). During the
compile the slow answers were questions queued behind the refresh that applies the compile's
reports: that refresh is 4.2–6.2 s (report lines 1.6–3.5 s, the base rebuild 2.4–2.9 s), and a
question arriving during it still waits for it (not fixed). The first index: report lines 3.3 →
1.2 s (decoded and stored on every core, linked in order: `pipeOrdered`); the parse (~4 s for 4,110
files) and the base build (2.8 s) remain, so the 5 s target is not met. Did not help: the parse's
byte bound at 512 KiB (7.9 against 8.0 s, +120 MiB), a read window of 16 per core (3–8 % faster,
+50–100 MiB in-process).

**Memory with a graph** (the same runs; the compile's window now sampled 20 s past its end, so its
refresh is in it): jkd 720–760 MiB in the minute after the first index (base build, snapshot,
freeze) and 640 MiB while 3,181 test files turn exact in one refresh (the overlay is over the
linker's ratio, so it rebuilds the base in the heap: 334 MiB heap at the peak). The target of 200
MiB is **not met**; the incremental snapshot format it needs is not built. The background test
compile at 1 action instead of 4: tree 2,364 MiB (javac 1,825) against 3,598 (javac 3,090), 64 s
against 30 s, 175 against 218 CPU-s; 2 actions 2,660 MiB in 42 s. Taken: within a cold build's
2.4 GiB.

**Rename** (`TestJavaRenameOnTree`, under the lock): with the Java pack's new `usesSpellName`
rule, the exact build and the check build cover the members whose files spell the old or new name:
`Hashing.sha256Hex(Path)` 24 of 65 members, 58.4 s at load 9 (81.3 s at load 28; 53.0 s unscoped at
load 3–7 before), still proven, `build -S` after passes. **Not faster**: its timeline is 8 s of
first index, 33 s for the 24 members' tests (the largest members' test compiles are the critical
path, all in scope), 17 s for the check build and proof. The private `Hashing.fileHex` rename: 4
members, 1.5–2.1 s (6.2 s before). Delete keeps building every member (a lambda passed to a method
implements an interface its file never names).

**ABI edit** (`TestRuntimeHostsJkd`, `JK_RTB_UNTIL=abi`, load 8–15): 10.2–12.3 s, unchanged. Its
critical path (from the run's step events): shared/host 0.5 s → jk-api → core → client-io →
io → resolver → toolchain → server/engine 3.4 s → pack-host 0.4 s → `lib-dir-archive` **1.0 s**,
a zip that deflates 53 MB of already-compressed jars again. Storing them would take ~0.1 s and make
the archive 8 % larger (an owner's call, not made); a parallel gzip (Zinc's, tried and reverted)
does not apply: it is a zip. The javac worker's profile: ErrorProne and NullAway 30 % of samples,
Zinc 5 %, the graph facts 4 %.

**Overlaps**: `TestOverlapsAcrossSessions` (two MCP sessions on the anchors fixture): b's verdict
after editing the Dockerfile that reads `APP_PORT` ends `W claude-code be39 is also editing
env:APP_PORT`, said once; both editing `.env` names the file.

## Branch `verbs`: the verbs around a build (2026-11-28)

Nothing on this branch runs inside a build except the remote tier (off unless configured) and the
workspace entry noting the packs' member edges, so the measure is "no regression". One run of each
branch in one session, `TestSelfHostJavaTree` under the lock; the machine shared with four workers.

| | `main` (5a7fe28), load 17 → 7 | `verbs`, load 12 | `verbs`, load 6.6 |
|---|---|---|---|
| cold build `-S`: wall; tree peak; jkd peak | 38.3 s; 2,702 MiB; 78 MiB | 43.4 s; 2,612 MiB; 81 MiB | 37.8 s; 2,472 MiB; 81 MiB |
| warm no-op | 0.56 s | 0.71 s | 0.57 s |
| no-op after the host idled out | 0.15 s | 0.16 s | 0.15 s |
| body edit | 0.43 s | 0.45 s | 0.41 s |
| ABI edit (53 compiles): wall; tree peak | 10.9 s; 1,456 MiB | 12.7 s; 1,365 MiB | 10.3 s; 1,619 MiB |

Level: the 43 s and 12.7 s ran at a higher load, and the quieter run matches `main`. jkd's peak is
81–83 MiB against 78–82 on `main`, inside the 60–80 MiB band's noise, not shown to differ.

The client: 13.19 MB on `main`, 13.99 MB here (+0.8 MB: the release archive, zip and ed25519 code
of `jk self update`); `jk --version` 2.4–2.7 ms on both (30 runs each, load 8: indistinguishable).
jkd: 42.25 → 42.72 MB. The shell hook (`jk hook-env -s bash` at every prompt): 3.5 ms with no
daemon, 4.0 ms against a running daemon in a Go workspace (20 runs, load 11), the same as
`jk version`; a Java workspace (a toolchain selection per request) was not measured.

## The plugin bridge (branch `plugins`, worker B1, 2026-11-28)

jk's build plugins through the Java pack's bridge (`docs/plan.md` Status, "The plugin bridge"). One
run of each, a shared machine (load 7–11 beside each figure); single noisy runs, to be re-measured.

**ANTLR fixture** (`e2e/testdata/javaantlr`; the Java-only jk on a flat-format copy, private home,
its engine stopped before the cold run): cold build 3.40 s (Java-only jk, engine started) against
1.97 s twice (jkd: jkd, host and worker started, the plugin described by a fork, its tool closure
pinned and fetched, the step 0.6 s, the compile 1.1 s); no-op 0.094 s against 0.023 s; a grammar
edit 1.28 and 0.73 s against 0.58 and 0.58 s (`TestJavaPluginAntlr` logs jkd's walls). jkd wins
each, as the generic build does; the plugin step itself is a JVM fork on both systems.

**Spring Boot fixture** (`TestJavaPluginSpringBoot`): the first build plans for 78 s, inside jk's
resolver (`ArtifactMaterializer` waiting on downloads: the private store the test seeds from jk's
lock lacks a file jk's resolver asks a remote for first), with and without a network; not the
bridge (the packager step takes 1.5 s), not measured against the Java-only jk.

**What the bridge costs a build without plugins** (the host reads the manifests of 12 plugin jars at
start, and each planned member asks jk's registry for active plugins): `TestSelfHostJavaTree`, an
A/B in one session under the lock, `main`'s pack on `wip/pack-host` first, then this branch on
`wip/pack-plugins` (load 5.7 → 23.5 → 19.3: other workers' runs between, so noisy):

| | `main` | `plugins` |
|---|---|---|
| cold build: wall; tree peak; jkd; host | 50.5 s; 2,326 MiB; 79 MiB; 251 MiB | 47.8 s; 2,287 MiB; 79 MiB; 261 MiB |
| warm no-op | 0.85 s | 0.60 s |
| no-op after the host idled out | 0.64 s | 0.15 s |
| body edit | 1.18 s | 0.58 s |
| ABI edit (53 compiles): wall; tree peak | 18.1 s; 1,442 MiB | 11.8 s; 1,368 MiB |

No regression to see beyond the noise (the host's peak +10 MiB, one run). An earlier run of this
branch alone at load 6–15: cold 37.3 s, tree peak 2,506 MiB (javac 2,268), jkd 80 MiB, no-op 0.57 s,
body edit 0.48 s, ABI edit 10.2 s.

## Branch quality: guard, audit, deny, coverage, debug, format styles, SBOM (2026-11-28, worker B3)

**`jk guard` on jk's tree, both systems** (`TestRuntimeHostsJkd` / `TestRuntimeHostsOldJk` with
`JK_RTB_UNTIL=guard`: a cold `build -S`, then `guard` twice; the copy of `wip/pack-quality`; the old
jk runs `guard --continue`, since without it it stops after `jk-engine`'s red suite and never runs
the workspace and tree lanes; single runs on a shared machine):

| | Java-only jk (load 10–12) | jkd (load 4.9) |
|---|---|---|
| `guard`: wall; CPU; tree peak | 45.8 s; 272 s; 4,843 MiB | 26.6 s; 303 s; 2,543 MiB |
| `guard` again: wall; tree peak | 7.7 s; 3,546 MiB | 4.1 s; 2,065 MiB |
| red | 16 rules, 63 sites | 14 rules, 60 sites |

jkd's run includes the format pass `[format] enforce` asks for (the old jk's `GuardFormat` does
the same; without it jkd's tree lane read unformatted code and counted 13 more `no-fqcn` files).
Every declared rule is red at the same sites in both. The difference is `server/engine`'s
`src/guard` suite (`key-contract-recorded` 2 sites, `test-env-forwarded` 1), which jkd does not run.
**Loss: CPU** (303 against 272 CPU-s, one run each at different loads; not looked into). An
earlier jkd run at load 7 took 20.0 s, 238 CPU-s, 2,471 MiB.

Fixture e2e walls (load 5–15): `TestJavaAuditDeny` 2.0 s, `TestJavaGuard` 2.0 s,
`TestJavaDebugTestJVM` 3.1 s, `TestJavaTestSelection` 5.0 s, `TestJavaCoverage` 4.2 s and
`TestJavaFormatStyles` 5.8 s (both need `JK_E2E_NETWORK=1`: JaCoCo's CLI and the formatters'
jars are not in the machine's Maven repository). `jk publish` to the loopback repository now sends
75 files (45 before: the SBOM pair and the provenance envelope, each signed and checksummed).
Not measured: the format lane's wall loss (10.6 against 9.1 s) was not profiled on this branch.

**Self-host test** (`TestSelfHostJavaTree` under the lock, `wip/pack-quality`, load 16 → 9, one
run): cold 37.5 s at a 2,381 MiB tree peak (javac 2,138, jkd 79), warm no-op 0.57 s, no-op after
the idle-out 0.21 s with no JVM, body edit 0.40 s, ABI edit 10.2 s at 1,711 MiB; jkd 67–83 MiB.
Inside the ranges recorded after wave A: the quality lanes plan nothing in `jk build`.

## Branch lifecycle: jk new, import and repository logins (2026-11-28, worker B5)

`jk new -t app` on a small private home (`/var/tmp`, offline), one series each, load about 8 (a
shared machine; to be re-measured quiet):

| | Java-only jk (its engine warm, private home) | jkd `lifecycle` |
|---|---|---|
| `jk new -t app`, warm | 0.81, 0.44, 0.44 s | 0.25, 0.27, 0.29 s |
| `jk new -t app`, no daemon running | not measured | 0.81 s (jkd, the pack host's start and the render) |

The template is jk's (`NewProjectOps` in the pack host); jkd adds the rewrite of the flat `jk.toml`
by the pack's Go rewriter (a process per project, not timed apart) and the agent wiring. `jk
import` of a one-module POM and the `jk test` of the result take 2.5–3.1 s in `TestJavaImport`
(everything cold: jkd, the host, the compiler and the test JVM); the Java jk's import was not
timed. Nothing here runs in a build: the cold build, no-op, edits and resident memory are the
self-host test's, below.

`TestSelfHostJavaTree` on this branch (pack from `jk-wt/pack-life`, under the lock, load 11–17,
one run): cold build 40.2 s, tree peak 2,306 MiB (jkd 78, host 255, javac 2,060); warm no-op 0.62 s
(plan cache); no-op after the host idled out 0.15 s; body edit 0.53 s; ABI edit 10.9 s, 1,404 MiB;
jkd 65–81 MiB throughout. Level with "After wave A, integrated" within this load's noise; the
branch changes nothing a build runs (the pipeline's manager construction moved into a function).

# After wave B, integrated (2026-11-28, worker I3, branch `integ`)

`lean3`, `verbs`, `plugins`, `quality` and `lifecycle` merged into `integ`; the Java of
`wip/pack-plugins`, `wip/pack-quality` and `wip/pack-life` into `wip/pack-host` (B4's Java was
already there). No other worker ran. Every run below is one run, back to back in one session
(`/var/tmp/i3/bin/measure.sh`); the load is the 1-minute average when each started, raised by the
run before it (the owner's work was idle). The orchestrator re-measures quietly.

**The two systems, one session** (`TestRuntimeHostsOldJk` at load 2.4, then `TestRuntimeHostsJkd`
at load 0.6; jk's tree, `build -S` for the builds):

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build: wall; CPU; tree peak | 58.3 s; 340 s; 3,461 MiB | 36.7 s; 263 s; 2,332 MiB | wins |
| warm no-op | 0.6 s | 0.3 s | wins |
| body edit in shared/host | 1.6 s | 0.5 s | wins |
| ABI edit: wall; CPU; tree peak | 10.3 s; 54 s; 4,053 MiB | 9.9 s; 50 s; 1,571 MiB | wins by 0.4 s (one run each; it lost by 0.6 s after wave A) |
| whole test suite: wall; CPU; peak; processes | 166.8 s; 1,673 s; 11,020 MiB; 21 | 96.2 s; 1,536 s; 7,018 MiB; 15 | wins; **but the peak is 974 MiB above wave A's 6,044 and over the 6.0 GiB target** (one run, not profiled) |
| `format --check`: wall; CPU; peak | 9.0 s; 113 s; 3,576 MiB | 9.8 s; 105 s; 2,879 MiB | **loses 0.8 s**, wins CPU and memory |
| resident 1 / 15 min after | 3,027 MiB in 4 / 329 MiB | 1,404 MiB in 4 / 94 MiB | wins |
| first no-op / body edit after 15 idle minutes | 1.9 / 2.8 s | 0.2 / 1.2 s | wins |

**`jk guard` on jk's tree, both systems** (`JK_RTB_UNTIL=guard`: a cold `build -S`, then `guard`
twice; old at load 0.3, jkd at load 7.2 just after it):

| | Java-only jk | jkd |
|---|---|---|
| `guard`: wall; CPU; tree peak | 38.7 s; 278 s; 4,839 MiB | 21.3 s; 266 s; 2,538 MiB |
| `guard` again: wall; CPU; tree peak | 4.7 s; 21 s; 3,515 MiB | 4.4 s; **52 s**; 2,415 MiB |

B3 saw jkd spend 31 CPU-s more on the first run (at uneven loads); here the first run costs 12
CPU-s less, and the **second costs 31 CPU-s more** (not profiled; jkd's includes the format pass
`[format] enforce` asks for). The sites are B3's: the same red rules and sites for every declared
rule, minus `server/engine`'s `src/guard` suite, which jkd does not run.

**Graph questions** (`TestGraphParityJava`, `JK_E2E_PARITY=1`, under the lock, load 10.6 → 5.4):
first question, index included, 35.6 s on the Java-only jk and 8.1 s on jkd; memory while answering
7,346 MiB against 1,755 (jkd 766). Per question, old / jkd: usages of an overloaded method 2.12 /
0.31 s, one overload 1.83 / 0.11, through an interface 2.04 / 0.10, an interface method 1.98 / 0.10,
an annotation's uses 1.78 / 0.10, declarations annotated 1.62 / 0.11, a type's implementations
1.62 / 0.10, an outline 1.66 / 0.10, impact 1.60 / 0.11, a library symbol 1.90 / 0.28 (the old jk does
not answer it). jkd wins all ten; the four it lost after wave A are B4's.

**A graph in memory** (`TestSelfHostJavaTree`, `JK_E2E_SELFHOST_GRAPH=1`, under the lock, load
6.8 → 1.1): cold build 37.1 s at 2,318 MiB; the first graph question 8.1 s (jkd 635 MiB); the
background test compile it starts, one action at a time since B4, peaks the tree at **2,283 MiB**
(javac 1,983, jkd 686) against 3,204 MiB after wave A: within a cold build's 2.4 GiB. With the graph
held: warm no-op 0.15 s (jkd 171 MiB), no-op after the idle-out 0.16 s (131 MiB), body edit 0.38 s
(257 MiB), ABI edit 9.9 s (371 MiB). jkd's 635–686 MiB with a graph is still over the 200 MiB target
(B4: the linker rebuilds the base in the heap).

**Rename, both systems on the same tree** (`TestJavaRenameOldJk` at load 4.9, `TestJavaRenameOnTree`
at load 5.9):

| | Java-only jk | jkd |
|---|---|---|
| `Hashing.sha256Hex(Path)` → `sha256HexOf`: wall; CPU; tree peak | 37.0 s; 296 s; 7,679 MiB | 53.7 s; 396 s; 4,366 MiB (javac 3,958, jkd 891) |
| verified | **no**: `EngineTestSupport.java:63` missed again, `build -S` after fails | yes; `build -S` after passes (1.8 s) |
| `Hashing.fileHex(MessageDigest, Path)` (private) | refused ("5 sources edited since the last build") after 20.8 s, 5,176 MiB | 1.3 s; 4 s; 1,843 MiB, 3 lines |

jkd **loses 16.7 s** on the wide rename (the tests' compiles of the 24 members that spell the name
set the pace, B4) and wins the private one; its answer is proven where the old one breaks the tree.
`jk install -S`: 0.6 s, 1,537 MiB against 3.5 s, 2,863 MiB.

**Agent bench tier 0** (`TestAgentBenchTier0`, scripted, load 5.1): all four green. Callers: recall
and precision 1.00 on both, 471 bytes and 0.01 s (jkd) against 861 bytes and 0.39 s. Rename: renamed
and built on both, 0.17 s against 1.42 s. `tools/list`: default 6 tools in 3,083 bytes against 3,167;
extended 34 tools in 14,496 bytes against 41 in 19,671.

**Every template `jk new` offers** (`TestJavaNewEveryTemplate`, `JK_E2E_TEMPLATES_SEED=all`, a
private home seeded with copies of the real Maven repository; Maven Central answered HTTP 429 to
every request that afternoon): `java/spring-boot/hello` passes (1 case) but takes **5 min 0 s**,
nearly all of it resolving Boot's BOM (B1 measured 78 s; not compared with the Java-only jk);
`java/app`, `java/library`, `java/spring-boot/webmvc` and `kotlin/spring-boot/webmvc` fail resolving
because a version listing (`maven-metadata.xml`) is asked of Central although the test runs with the
pack's offline setting; `kotlin/spring-boot/hello`, `kotlin/app`, `kotlin/library`, `scala/*` and
`groovy/app` exit 0 with **no test run** (the pack compiles no Kotlin, Scala or Groovy: a false green,
where it should refuse).

**Checks on `integ`** (final tree): `gofmt -l .` empty; `go vet ./...` on linux, windows and darwin;
`go test -race -short ./...`; `go test ./e2e ./packs/java/...` plain (93 passed, the 24 skips all
opt-in benches or network-gated) and with `JK_PACK_JAVA_ONE_TOOLS=1`: pass; with `JK_E2E_NETWORK=1
JK_PACK_JAVA_NETWORK=1`: two failures, `TestJavaNew` and `TestJavaCoverage`, both HTTP 429 from
Maven Central (`jspecify-1.0.1.pom.sha1`, JaCoCo's `maven-metadata.xml`), so `jk test -T` and a
template built with `[java.nullness]` are unverified on the merged tree. `TestSelfHostJavaTree` under
the lock (load 5.0): cold 37.3 s at 2,156 MiB (javac 1,906, jkd 77), no-op 0.57 s, after the
idle-out 0.15 s, body edit 0.40 s, ABI edit 10.0 s; jkd 68–80 MiB. `jk test -m server/pack-host -X`
with jk's guards on a private home: 73 tests; `shared/plugin-sdk`: 99; eleven plugin modules: 591;
`server/engine`'s `KeyContractTest`: 11.

# The graph on disk: segments, deltas, a parse helper, a budget (2026-11-28, branch `graph-disk2`, worker C1)

Shared machine (four workers; the 1-minute load beside each figure, 1–63 over the session); one
run per cell unless a range is given, so walls are good to ±25 % at best. jkd's RSS sampled five
times a second from `/proc/<jkd>/status` (RSS and its anonymous part; the rest is mapped snapshot,
delta and frozen-linker pages, page cache). "main" is `a8a771f` (wave B), run in a detached worktree
where a cell says so.

**What changed.** The overlay of changed files is a segment graph in the snapshot's own layout (a
few words per edge) instead of maps of strings; a change is persisted as a delta file of the files
changed since the base snapshot (`graph.WriteDeltaFile`, kilobytes for an edit) and the snapshot is
rewritten only when merged; a base from nothing, and an overlay past an eighth of its base, is
built on disk in file-batch segments merged k ways (`graph.Linker.BuildOnDisk`, `writeUnion`),
never as a graph in the heap; a bulk read's parsing runs in a helper process (`jkd graph-parse`);
at most two workspaces' graphs are loaded, an idle one unloaded after 2 minutes (was 15), mapped
pages let go 15 s after the last question; a rename's scoped build starts before the graph has
indexed.

**Equality.** `TestAnswersEqualOnTree` (graphsvc): after the first index (built on disk), three
edits (a delta), a restart (snapshot and delta read back), a change of every 40th file (a delta)
and of every 4th (a base rebuilt on disk), the service's graph against the graph linked at once in
the heap from the same fragments: snapshot bytes equal, and 3,370–3,410 questions per stage equal
(Node, Outgoing, Incoming, Members, Implementations, Reach, ShortestPath, Find, Prefix, IDPrefix,
FileEdges, FileDecls; query's Usages, Impact, Callers, Resolve, Find, FileOutline, FileAnchors). Run
on this repository's tree and on jk's Java tree (`JK_GRAPHSVC_EQUAL=<copy>`, the run before the
last stage was split in two): both pass. `TestDiskBuildMatchesHeap` (graph): a disk build's file is
byte for byte the heap build's at every batch size; `TestOverlayMatchesScratch` gained delta and
disk-build modes.

**jkd on jk's tree, `TestGraphParityJava` with `JK_E2E_PARITY=jkd`** (cold `build -S`, the first
question, the questions during the background test compile, its exact refresh of 3,184 files,
the questions after). The test's own sampler gives jkd's peak RSS per window (on this branch it
counts the parse helper, a child of jkd, as jkd: "498 MiB in 2, largest 415" is the helper); this
branch's jkd alone is from the 5 Hz sampler (RSS / anonymous):

| | main (load 6–8) | `graph-disk2` (load 10–30) |
|---|---|---|
| first question: wall; jkd peak | 9.7 s; 626 MiB | 9.6 s; jkd 273 / 248 MiB (helper 394 MiB for ~2 s) |
| the 15 s after it (base renamed into place, freeze) | in the windows below | 299–334 / 122–156 MiB, then RSS 180 when the pages go |
| questions during the background compile: jkd peak | 582 MiB | 338 MiB |
| the compile and its exact refresh of 3,184 files (+20 s) | 672 MiB | 346 MiB (the refresh itself: 311 / 155) |
| at rest while the compile runs | — | 180–204 / 157–181 MiB |
| questions after: jkd peak | 393 MiB | **407 MiB** (pages faulted back in: a loss of 14) |
| questions during / after: walls | 0.11–0.34 / 0.13–0.82 s | 0.10–0.38 / 0.10–0.42 s |

**Self-host with a graph** (`TestSelfHostJavaTree`, `JK_E2E_SELFHOST_GRAPH=1`, load 8 → 1.5; wave
B's figures from "After wave B, integrated" in brackets): first graph question 9.8 s, jkd 340 MiB
(8.1 s, 635); the linker's idle drop window with the background compile and its refresh: jkd 335
MiB (686); warm no-op 0.11 s, jkd 140 MiB (0.15 s, 171); no-op after the host idled out 0.11 s, 130
MiB (0.16 s, 131); body edit 0.42 s, 225 MiB (0.38 s, 257); ABI edit 10.8 s, 110 MiB (9.9 s, 371).
Without a graph (plain, load 16.9): cold 42.4 s, tree 2,684 MiB (javac 2,444), jkd 65–82 MiB.

**Cold on disk** (`TestBenchGraphCold`, new: jk's tree through `jk code`, syntactic only, no build;
after the first index and the 2-minute unload every file of the private home and of the tree is
evicted from the page cache with `posix_fadvise(DONTNEED)`, which needs no root; then each
question once cold, then once warm; this branch at load 7.6 → 1.0, main at load 22–24 just before):

| | main | `graph-disk2` |
|---|---|---|
| first index: wall; jkd peak | 10.4 s; 643 MiB | 12.6 s; 438 MiB (helper 439) |
| idle window (150 s) | 97 MiB, graph kept (15-minute unload) | 114 MiB, then unloaded |
| cold: usages Hashing (the first after the idle window) | 319 ms (graph still loaded) | 374 ms, jkd 62 MiB (snapshot mapped again) |
| cold: usages Hashing.sha256Hex / find *Tool / outline / impact / usages McpTool.call | 175 / 260 / 104 / 507 / 145 ms | 180 / 252 / 99 / 393 / 95 ms |
| warm: usages Hashing and the same five | 129 / 152 / 203 / 97 / 601 / 131 ms | 109 / 131 / 170 / 87 / 384 / 90 ms |

An earlier run of this branch at load 8–17 gave 1.5–2× those walls (find 568 ms and impact 762 ms
cold, impact 1,033 ms warm); a back-to-back in-process profile of 20 usages+impact questions (main
3.0 s, this branch 3.8 s at load 22) showed the same functions in the same shares, the identical
directory walk 25 % slower too: load, not the change. Every cold question of the quiet run is under
0.5 s; the first index is 2.2 s slower than main's in that pair (at a lower load: a loss).

**Wide rename** (`TestJavaRenameOnTree`, back to back): `Hashing.sha256Hex(Path)` → `sha256HexOf`
50.0 s, 422 CPU-s, jkd 566 MiB at load 7.7, against main's 72.7 s, 454 CPU-s, jkd 883 MiB at load
10 rising to 20; proven, `build -S` after passes (1.8 s). The private `fileHex` rename 1.4 s (2.0).
Its timeline from jkd's log: the scoped build of the 24 members starts at once (the bare names'
text scan found all 24), the index runs beside it (15.1 s, slowed by javac); the build 28.9 s,
applying its reports (3,386 lines; the base rebuilt on disk) 5.7 s, the check build 14.1 s, the
proof 0.8 s.

## Not met

- jkd under 200 MiB: not met during a first index (273 MiB with build reports, 438 without), at
  rest while the background test compile runs (anon 157–181 MiB, 180–204 RSS), on a body edit's
  refresh with a graph (225 MiB), or right after questions (mapped pages faulted in: 407 MiB, until
  the 15 s quiet drop). Met on the exact refresh's anon (155; its RSS 311), on the ABI edit (110)
  and the no-ops (130–140).
- Within 20 MiB of the no-graph baseline with a graph idle: only after the 2-minute unload (jkd 62
  MiB right after one); before it a loaded graph holds 50–100 MiB more.
- The first question under 5 s: 9.6–12.6 s (the parse left jkd; linking and the disk build remain).
- The wide rename under 35 s: 50.0 s; its two javac builds alone are 43 s (the Java pack's).
- The live heap at rest was not profiled cleanly (a heap profile is as of the last collection);
  macOS and Windows were not run (Windows reads deltas and snapshots into memory instead of mapping
  them; vet passes for both).

## Branch `solid`: offline, Central's refusals, logins, templates, the test peak, guard and format, one program (2026-11-28, worker C3)

Shared machine: four workers ran beside this one; loads are the 1-minute average when each run
began (13–62). Walls at these loads are no evidence; CPU-seconds and peaks are compared only between
runs in this session.

**Offline is offline.** `TestJavaNewEveryTemplate` (seeded stores, `JK_PACK_JAVA_OFFLINE`) routes
every child through a recording proxy and fails on any request: with the wave B pack it caught
`repo.maven.apache.org`, `dl.google.com` and `jumpkick.build`; with this branch's, none. The four
Java templates `jk new` lists pass their tests (`java/app` 3.4 s, `java/library` 1.9 s,
`java/spring-boot/hello` 2.5 s, `java/spring-boot/webmvc` 4 cases 9.0 s), also inside a network
namespace with no network (`unshare -n`). The Kotlin, Scala and Groovy rows (C2's) are now failures,
not false greens.

**Online, Central refusing this machine.** `TestJavaNew` with the network: 8.4 s pass (was a failure
after 85 s of 429s: a jar asked of Central, which said "wait 30 min"); `TestJavaCoverage`: pass (was a
429 on JaCoCo's version list). Spring Boot hello's first `jk test` from an empty store, both systems
warm, scripted (`/var/tmp/c3/sbbench.sh`): jkd 7.1 and 8.3 s, the Java-only jk 8.5 and 7.8 s (load
14). The 5 min after wave B was the 429 path, not resolution.

**The test-suite peak** (`TestRuntimeHostsJkd`, `JK_RTB_UNTIL=tests`, one fixed source snapshot,
wave A = jkd `5a7fe28` + pack `20e85210fe`, alternating):

| run | load | wall | peak |
|---|---|---|---|
| this branch 1 | 15 | 177.7 s | 5,949 MiB |
| wave A 1 | 42 | 189.3 s | 5,957 MiB |
| this branch 2 | 48 | 198.7 s | 5,906 MiB |
| wave A 2 | 42 | 108.1 s | 6,196 MiB |

No wave B change is shown to have raised it: in this alternating pair both are 5.9–6.2 GiB, and the
7,018 MiB after wave B was one run. Two later runs on this branch peaked at 6,718 and 6,522 MiB
(below), so the spread on identical code is about 0.8 GiB and the target is not met. The javac worker is 2.7–3.5 GiB of
it (test compiles overlapping the first suites), the pull test JVMs up to 11 at 3.2–3.5 GiB.

**`jk guard` again** (`JK_RTB_UNTIL=guard`, load 62, before this branch's guard changes): 23.7 s,
65 CPU-s, all in the javac worker. JFR: 16–25 % of samples rescanning the root manifest
(`LibraryCatalog.workspaceModulePaths` → `WorkspaceScan.modulesListed`, which skipped its stamp memo
under the pack's manifest overlay), 18 % source metrics of the tree lane (red on jk's tree, so
judged again by both systems), and every green lane judged again where jk's engine replays its
verdict (`PlannerGuards`, `GuardVerdicts`).

**`jk format --check`** (after a cold build, load ~45): 13.4 s, 127 CPU-s; again 0.9 s (jk's stamps).
JFR: the time is jk's formatter (palantir, jk's text passes), the same work as the Java-only jk's,
plus 118 young collections and 0.9 s of pauses in the compiler worker's compact heap (1.7 GiB
committed, `MaxHeapFreeRatio=30`) where the Java-only jk forks a fresh JVM with default sizing.

**`jk guard`, after this branch's two guard changes** (same bench, fixed source snapshot):

| | load | guard | guard again |
|---|---|---|---|
| before (wave B code) | 42 | 44.7 s, 288 CPU-s | 23.7 s, 65 CPU-s |
| the overlay memo and one jk request per run | 25 | 23.6 s, 274 CPU-s | 4.0 s, 29 CPU-s |
| plus jk's green-lane verdicts | 18 | 24.0 s, 265 CPU-s | **1.9 s, 17 CPU-s** |

The Java-only jk's second run was 4.7 s and 21 CPU-s (wave B session, load 0.3): jkd now wins it.
Red lanes are judged again on every run, as under jk; `TestJavaGuard` checks a kept verdict never
answers for a new site.

**`jk format --check`** (no test suite before it): 9.6 s, 98 CPU-s at load 6.6; with
`-XX:GCTimeRatio=24` on the javac worker 10.1 s, 102 CPU-s at load 14.5 and a higher cold peak (2,764
MiB): not adopted. Against the Java-only jk's 9.0 s (load ~1, wave B session) this is level within
the load's noise or a few tenths behind; not closed, not re-measured on a quiet machine.

**Planner and tools host as one program** (`servedBy: "host"`, `JK_PACK_JAVA_ONE_HOST=1` with the
compiler's launch for the host, `/var/tmp/c3/packs-merged`), alternating with the split default:

| | split 1 | merged 1 | split 2 | merged 2 |
|---|---|---|---|---|
| load | 29 | 17 | 10 | 11 |
| cold build: wall; tree peak | 50.6 s; 2,316 MiB | 48.7 s; 2,089 MiB | 43.2 s; 2,387 MiB | 44.2 s; 2,201 MiB |
| warm no-op / body edit | 0.3 / 0.5 s | 0.4 / 0.6 s | — | 0.3 / 0.6 s |
| ABI edit: wall; CPU | 13.6 s; 61 s | 25.6 s; 76 s | 11.3 s; 60 s | 11.4 s; 55 s |
| test suite: wall; peak | 147.7 s; 6,718 MiB | 114.2 s; 5,977 MiB | 110.1 s; 6,522 MiB | 102.5 s; 6,130 MiB |

Merged saves the second JVM (190–230 MiB at the cold peak, 390–740 MiB at the test peak in these
two pairs) at level walls, but for one ABI edit twice as slow (not explained; the other pair is
level). Recommendation in `docs/design/runtime-hosts.md` 5.5.

**The test-suite peak, all six runs of this session on current code**: 5,949, 5,906, 6,718,
6,522 MiB split; 5,977, 6,130 merged; wave A 5,957 and 6,196. The 6.0 GiB target is met in some runs
and missed in others by up to 0.7 GiB on identical code, so it is not met. Learned test heaps were
not tried.

**Self-host test** (`TestSelfHostJavaTree` under the lock, the final jars, source snapshot of
`wip/pack-host`): cold 64.8 s, tree peak 2,665 MiB (javac 2,428, jkd 75); warm no-op 0.55 s; after the
host idled out 0.21 s; body edit 0.52 s; ABI edit 12.3 s; jkd 65–83 MiB. The cold peak is over the
2.4 GiB of the last integration; cold peaks in this session's bench runs ranged 2,089–2,764 MiB with
no compile change on the branch, so it is noise or load until a quiet re-measure says otherwise.

## Branch `langs`: Kotlin, Scala and Groovy (2026-11-28, worker C2)

What was measured: `TestBenchLangsOldJk` against `TestBenchLangsJkd` (`e2e/langs_bench_test.go`,
`JK_E2E_LANGBENCH=old|jkd`), one generated member per language: 150 classes in the language, each
calling the one before (an interface edit reaches every later file), 11 Java classes that the
language calls and that call it, 10 test classes in the language (JUnit Jupiter). `jk build` each
step (compile, test, jar); the old jk on a private home (copies of the client, engine, store, Maven
repository and JDKs), jkd from a cold daemon per language. Two rounds on a shared machine; the load
average is beside each figure and swings 2 to 51, so a single figure is no evidence and only a
difference that holds in both rounds is called a win or a loss. Walls in seconds; peak and resident
are the whole process tree.

| Kotlin | old jk (round 1 / 2) | jkd (round 1 / 2) | verdict |
|---|---|---|---|
| load | 37–45 / 12–13 | 45–51 / 27–28 | |
| cold build: wall; tree CPU; peak | 32.1, 95 s, 2,076 MiB / 17.8, 71 s, 2,021 MiB | 17.6, 61 s, 1,067 MiB / 16.0, 62 s, 1,055 MiB | wins (wall by 1.8–14.5 s, memory by half) |
| no-op | 0.79 / 0.08 | 0.25 / 0.09 | level (0.01 s slower in round 2) |
| body edit (one file) | 6.07, 14 s / 1.66, 11 s | 2.83, 9 s / 1.78, 6 s | not settled: wins round 1 by 3.2 s, **loses round 2 by 0.1 s**; CPU and memory win |
| interface edit | 14.08, 15 s / 1.69, 12 s | 2.30, 8 s / 1.33, 6 s | wins |
| peak during edits | 1,744–1,953 MiB | 1,079–1,165 MiB | wins |
| resident 1 min after | 1,227 / 1,217 MiB in 3 | 815 / 801 MiB in 5 | wins |

| Scala | old jk (round 1 / 2) | jkd (round 1 / 2) | verdict |
|---|---|---|---|
| load | 31–41 / 31–35 | 49–51 / 13 | |
| cold build | 20.1, 97 s, 1,446 MiB / 17.5, 69 s, 1,175 MiB | 23.7, 59 s, 891 MiB / 9.3, 50 s, 890 MiB | **wall not settled** (jkd 3.6 s slower at load 50, 8.2 s faster at 13); CPU and memory win |
| no-op | 0.51 / 0.18 | 0.23 / 0.08 | wins |
| body edit | 8.55 / 6.27 | 2.23 / 1.05 | wins |
| interface edit | 14.57 / 7.78 | 2.89 / 1.16 | wins |
| resident 1 min after | 201 / 170 MiB (the engine alone) | 663 / 669 MiB in 5 | **loses ~480 MiB**: the `langs` worker (305–309 MiB), `javac`, `junit` and the host stay for their idle times, where the old compiler worker had exited |

| Groovy | old jk (round 1 / 2) | jkd (round 1 / 2) | verdict |
|---|---|---|---|
| load | 42–44 / 26–44 | 34–41 / 7 | |
| cold build | 10.4, 36 s, 1,347 MiB / 15.2, 36 s, 1,079 MiB | 15.0, 32 s, 809 MiB / 4.4, 29 s, 953 MiB | **wall not settled** (4.6 s slower at load 34, 10.8 s faster at 7); memory wins |
| no-op | 0.17 / 0.19 | **1.05** / 0.07 | not settled (one slow run at load 41) |
| body edit | 3.79 / 6.16 | **6.73** / 1.25 | not settled |
| interface edit | 3.92 / 4.78 | **4.74** / 1.19 | not settled |
| resident 1 min after | 760 / 764 MiB | 639 / 661 MiB | wins |

Round 1 of jkd's Groovy ran right after the fix it needed (the compiler's context class loader) at
load 34–41; its three losses did not hold in round 2 at load 7. Groovy, like jk's, compiles every
file on every change (no incremental state). The orchestrator's quiet re-measure decides the
three unsettled rows.

How jkd runs them (`PH/Langs.java`): jk's own `KotlinCompiler` and `GroovyCompiler` plugins, in
process on a `langs` worker pool (G1 with the `javac` worker's flags, 1.5 GiB, one compile per JVM,
a JVM per compile at once, 10 minutes idle), each compiler closure in a child-first class loader
kept for the next compile; Scala as jk's joint Zinc compile there. The collector and heap were not
varied: the `langs` worker peaked at 274–596 MiB on these members, under its 1.5 GiB lease. A
larger member or a Kotlin compiler plugin may need more; not measured.

Templates (`TestJavaNewEveryTemplate`, `JK_E2E_TEMPLATES_SEED=all`, Central at HTTP 429, load
13–40): `groovy/app` (2.5 s), `kotlin/app` (4.7 s), `kotlin/library` (1.9 s), `scala/app` (4.5 s),
`scala/library` (3.3 s) and `kotlin/spring-boot/hello` (4 min 42 s, nearly all resolving Boot's
BOM) pass with their test run; `kotlin/spring-boot/webmvc`, `java/micronaut/hello` and
`kotlin/micronaut/hello` stop on a version listing asked of Central under the offline setting
(HTTP 429), as `java/app` did after wave B. The run's "FAIL" was its temporary directory's cleanup
(`directory not empty`), not a template.

`TestSelfHostJavaTree`, one A/B pair under the lock (load 16–27, a language bench running beside
it): baseline (main and `wip/pack-host`) against `langs` (and `wip/pack-langs`): cold 48.3 s at
2,412 MiB (javac 2,175) against 40.9 s at 2,435 MiB (javac 2,197); no-op 0.56 against 0.58 s;
after the idle-out 0.17 against 0.23 s; body edit 0.47 against 0.47 s; ABI edit 11.1 against
10.8 s; jkd 65–85 MiB in both. A Java-only member plans one more walk of each source root (the
languages a compile's roots hold); no difference beyond noise was seen.

`jk format --check` on jk's tree (`TestSelfHostVerbs`, two A/B pairs under the lock, load 4–8):
jk's own source walk holds two Kotlin files outside the `.g8` templates
(`server/engine/src/main/resources/cc/jumpkick/runtime/JkKtsHost.kt`, `bench/jar-size/…/Main.kt`),
which branch `langs` now formats with ktfmt, as the Java-only jk does. First run: baseline 9.87 and
9.35 s, `langs` 14.76 and 13.16 s: **loses 3.8–4.9 s**. The test's private store is seeded from the
tree's lock, which names no formatter, so that first run also fetches ktfmt and the Kotlin compiler
closure it runs on from Central (the owner's store, which the Java-only jk was measured with, holds
them); this harness does not separate the fetch from ktfmt's own cold run (on a 7-file fixture
with ktfmt seeded the whole `format --check`, worker start included, took 1.8 s). Second run (the
formatter's stamps warm): 0.60 against 0.76 s.

## IDE model, sync and BSP (branch `ide`, worker C4, 2026-11-28)

jk's own tree (`TestSelfHostJavaTree` with `JK_E2E_SELFHOST_IDE=1`, the tree of
`~/src/oss/jk-wt/pack-ide`; one run each, the load beside each):

| | Java-only jk (private home, engine warm) | jkd `ide` |
|---|---|---|
| `jk ide --print-model`, first | 2.25 s (load 14) | 2.27 s, tree 1,681 MiB, jkd 91 MiB (load 10–15); 3.73 s in a second run (load ~15) |
| the same again | 1.39 s | 0.21–0.25 s |
| modules / libraries in the model | 65 / 787 | 65 / 354 |

The libraries jkd's model lacks: 418 are the IntelliJ battery's provided jars of the one plugin
module (`ProvidedJars.NONE`: a loss), 15 the old model gives to 61–65 modules from its one
workspace lock that jkd's per-member resolution gives to none (as lombok on `javatrio`, where the
IntelliJ plugin's own `JkProjectGraph` is otherwise the same: `TestJavaIdeIntellijGraph`). Every
library jkd lists, the old one lists. The old engine held 311 MiB resident after its model. Not
measured: `jk ide` writing the files on the tree, sources fetched (both runs without them), BSP on
the tree.

The branch's build figures against `main` at the same load (4–6, one run each): cold `build -S`
37.6 s, tree 2,213 MiB against 36.7 s, 2,254 MiB; no-op 0.58 s both; body edit 0.44 s against
0.41 s; ABI edit 10.5 s against 12.7 s; jkd 65–83 MiB throughout. At load 40 the same cold build
peaked at 3,074 MiB (46.3 s): load, not the branch.

# After wave C, integrated (2026-11-28, worker I4, branch `integ`)

`graph-disk2`, `solid`, `langs`, `ide` and `rest` merged into `integ`; `wip/pack-langs`,
`wip/pack-ide` and `wip/pack-rest` into `wip/pack-host`. One run of each cell, back to back in one
session (each cell names its test and switches); the 1-minute load beside each, raised by the run before
it. Another worker's agent (`jkd-G1`) was active on the machine the whole time (load 0.4–52), so
walls are ±25 % at best; the orchestrator re-measures quietly. Every jk process of both systems ran
on private homes (`packs/java/build-home.sh`, the harness's own).

**The two systems, one session** (`TestRuntimeHostsOldJk` at load 4.4, then `TestRuntimeHostsJkd`
at load 3.2 after the seed fix below; jk's tree, `build -S`):

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build: wall; CPU; tree peak | 59.3 s; 351 s; 3,755 MiB | 39.1 s; 247 s; 2,184 MiB | wins |
| warm no-op / body edit | 0.7 / 1.6 s | 0.3 / 0.6 s | wins |
| ABI edit: wall; CPU; tree peak | 10.2 s; 54 s; 3,857 MiB | 12.5 s; 61 s; 1,501 MiB | **loses 2.3 s, 7 CPU-s** (one run; the same edit took 10.2–10.5 s in this session's other jkd runs) |
| whole test suite: wall; CPU; peak; processes | 145.9 s; 1,631 s; 9,227 MiB; 21 | 104.4 s; 1,561 s; 6,347 MiB; 18 | wins; the peak is 6,347 MiB, **over the 6.0 GiB target** (load rose to 25 during it) |
| `format --check` | 9.2 s; 114 s; 3,579 MiB; 1 error | 14.8 s first (tools fetched), 0.5 s again; 36 files | **loses the first run; findings differ** (below) |
| resident 1 / 15 min after | 3,048 / 324 MiB | 1,446 / 92 MiB | wins |
| first no-op / body edit after 15 idle minutes | 2.0 / 2.8 s | 0.1 / 1.3 s | wins |
| `guard` / again (both: 19 rules, 101 sites) | 35.8 s, 250 CPU-s / 4.6 s, 24 CPU-s | 7.6 s, 128 CPU-s / 1.2 s, 11 CPU-s | wins (old at load 0.6, jkd 5.3) |
| rename `Hashing.sha256Hex(Path)` | 39.8 s, 297 CPU-s, 6,626 MiB, **leaves the tree uncompilable** | 55.0 s, 440 CPU-s, 4,242 MiB, proven, `build -S` after passes | **loses 15.2 s**, wins correctness and memory |
| rename a private overload | refused after 23.9 s | 1.5 s, proven | wins |
| `jk install -S` | 3.7 s, 4,685 MiB | 0.7 s, 1,579 MiB | wins |
| graph: first question; tree while answering | 36.5 s; 7,430 MiB | 9.0 s; 2,645 MiB | wins |
| graph: all ten question types | 1.6–2.1 s | 0.11–0.31 s | wins |
| agent bench tier 0 (scripted) | 2 of 2 green | 2 of 2 green; callers 471 against 861 bytes | level |

The first jkd run of the session skipped: `apksig` 9.4.1 (Google's Maven) lives only in the jk
store's `repos/google` tree, which `javatest.SeedLock` did not read, so every self-host bench skipped
as "1 package not on this machine"; fixed (`SeedLock` reads `repos/*`), then run again.

**`format --check` is no longer comparable as before.** Offline from the seeded stores it fails on
jkd: the formatter's jars (google-java-format, palantir, ktfmt) are in no store the seed copies, and
since wave C's offline gate jkd does not fetch them. Wave A's and B's 9.8–10.6 s were runs that
reached Maven Central past the gate. With the network (`JK_RTB_UNTIL=format`, load 15, another
worker busy): the first `format --check` 14.8 s, 100 CPU-s, 3,217 MiB (the formatters fetched into
the fresh store), the second 0.5 s. Both systems exit 1 on this tree, but differently: the old jk
with 1 error, jkd with 36 files "not formatted" (which is right was not checked). The old jk's
9.2 s is a run with its tools already in its store; jkd's warm 0.5 s replays unchanged files.

**Graph creation, old against new** (`TestGraphCreation`, new: the same sequence on each system's
copy of jk's tree; the question is usages of `Hashing.sha256Hex`, which tests use too):

| | Java-only jk (load 6.8) | jkd (load 6.5) |
|---|---|---|
| cold build `-S` | 54.7 s | 36.8 s |
| full rebuild `-r` before any graph (2 runs) | 27.4 / 28.5 s | 29.7 / 28.9 s |
| (a) first question on the built tree, the graph made | 36.4 s | 9.0 s |
| full rebuild `-r` with the graph kept current (2 runs) | 31.9 / 30.3 s (+3.2 s: the old jk refreshes its graph after every build) | 29.5 / 29.7 s (level) |
| the question after each of those rebuilds | 1.6 / 1.6 s | 0.3 / 0.3 s |
| (c) first answer after a one-file body edit | not logged (it never said complete) | 0.5 s, **but 43 of 881 sites**: the edited file is syntactic until the next build, and other files' exact uses of its methods drop out of the answer (also on wave B's `main`, by the javagraph fixture: 10 sites → 5); the old jk compiles the module before it answers |
| (c) first answer after the ABI edit (a method added) | not logged | 0.45 s, names the new method |
| (d) test sources exact | with the first answer (its `build -S` compiles them; not verified) | 78 s after the first question (`TestJavaTestsExactCost`: the background test compile, then its refresh), so about 87 s after the build: **a loss** |
| tree peak; daemon CPU over the whole sequence | 8,443 MiB; 2,330 s | 2,791 MiB; 1,418 s |

Neither system ever says complete on jk's tree, so the "until complete" waits ran their 3 minutes:
the old jk names 8 dynamic Groovy sources that can see `Hashing` and a module with no compiled
classes; jkd ends with 606 files no build compiles (fixtures, templates, the agent bench's sources),
which only a parser read. The graph's cost inside a cold build is jkd's facts (`TestJavaFactsCost`,
facts on/off, two runs each, load 2.7–5.2): on 35.9 / 36.1 s, 259 / 260 CPU-s, 2,469 / 2,457 MiB;
off 34.5 / 34.2 s, 251 / 249 CPU-s, 2,342 / 2,352 MiB. So **+1.4–1.9 s, +8–11 CPU-s and ~120 MiB on
a cold build**, which buy a first question 2.3–2.5 s faster (8.8–9.0 s against 11.3 s) and a
question after the ABI edit 0.5 s faster. The old jk's cold build carries no graph; it pays 36 s at
its first question instead.

**jkd's memory with a graph** (C1's target: under 200 MiB). `TestGraphParityJava` with
`JK_E2E_PARITY=jkd` (load 7.3): first index 8.9 s, jkd and its parse helper 530 MiB (largest 448);
during the background test compile 348 MiB; the compile and its exact refresh 391 MiB; after 386 MiB.
`TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1` (load 3.3): jkd 396 MiB at the first question
(the helper 456 MiB beside it), 287 MiB in the linker's idle window, 143 MiB on a warm no-op, 281
MiB on the no-op after the host idled out, 220 MiB on a body edit, 243 MiB on the ABI edit. **Not
met** in any window but the warm no-op. Without a graph jkd stays at 76–85 MiB; the cold build's
tree peak was 2,184–2,469 MiB across this session's runs (the bar: about 2.4 GiB).

**Languages** (`TestBenchLangs*`, a generated 150-file member per language, one round; jkd's Scala
online, since its compiler's resolve needs a version listing no store here holds, at load 52):

| | Java-only jk | jkd | |
|---|---|---|---|
| Kotlin: cold / body / interface edit | 13.1 / 1.4 / 1.6 s | 9.3 / 1.0 / 0.9 s | wins |
| Kotlin: peak; resident 1 min after | 2,111; 1,219 MiB | 1,131; 812 MiB | wins |
| Scala: cold / body / interface edit | 9.2 / 3.4 / 3.7 s | 8.9 / 0.9 / 0.9 s | wins |
| Scala: resident 1 min after | 178 MiB | 689 MiB (the `langs` JVM idles 10 min) | **loses 511 MiB** |
| Groovy: cold / body / interface edit | 4.7 / 1.9 / 1.9 s | 4.4 / 1.3 / 1.3 s | wins |
| Groovy: peak; resident 1 min after | 1,370; 731 MiB | 1,093; 637 MiB | wins |

**Templates** (`TestJavaNewEveryTemplate`, offline from copies of this machine's stores, every
request to a recording proxy; load 1.2): 10 of the 13 `jk new` lists pass with no request sent;
`kotlin/micronaut/hello` fails its test (its beans come from kapt or KSP, which the pack does not
run; the plan warns now); `scala/app` and `scala/library` cannot resolve Scala 3.10.0 offline. Before
the integration's fixes the same run sent 489 requests (all from the Scala templates: jk's
`ScalaCompile.prepare` built its own repositories) and `kotlin/spring-boot/webmvc` asked for a
default Kotlin (members did not inherit `kotlin` from the root).

**Offline, every verb** (`TestJavaOfflineEveryVerb`, new: 26 verbs of waves B and C with
`--offline` in a Java and Kotlin member behind the recording proxy): none sent a request. `audit`
and `image` refuse offline, saying so; `format --check` fails offline with a raw worker error
(`ArtifactNotFoundException` for the formatter), which says nothing about being offline: a loss of
clarity, not of safety.

## Branch `ports`: macOS and Windows (2026-11-28, worker D6)

The first runs off Linux. `scripts/remote-check.sh <ssh host>` (`-J` for a jump host) builds, vets
and tests the tree on the host in one scratch directory, `jkd-ports-scratch` (`/var/tmp` on Unix,
`%LOCALAPPDATA%\Temp` on Windows), with private homes, removed at the end. Its `bench` stage is
`TestPortsBench` (`JK_E2E_PORTSBENCH=1`): a copy of this repository built by `jk build` (which runs
its tests) with a fresh home and an empty GOCACHE, again with nothing changed, again after a
one-line edit; a graph question before and after the exact pass; the `javatrio` fixture cold and
warm; jkd's resident set sampled every 50 ms (`ps` on macOS, the working set on Windows). One run
each, on machines in use by their owner: single runs, not evidence of a difference.

Hosts: **the macOS test host**, a Mac mini, Apple M4 (10 cores), 16 GiB, macOS 27.2 (Darwin 27.2.0 arm64), Go 1.27.4,
Temurin 25.0.5; **the Windows test host**, Intel i7-12700H (14 cores, 20 threads), 32 GiB, Windows 11 Pro
10.0.26300 (native, not WSL), Go 1.27.3 (sent by the script), Microsoft JDK 25.0.4.

| | macOS arm64 (load 13–18) | Windows 11 (CPU 0–11%) |
|---|---|---|
| this repository, cold `jk build` (tests included) | 2 min 51 s, jkd peak 68 MiB | not measured: a test fails under jk there (below) |
| the same, nothing changed | 39.3 s, jkd peak 191 MiB | — |
| the same, one-line edit in `internal/cas` | 2 min 10 s, jkd peak 129 MiB | — |
| jkd idle after the builds | 191 MiB | — |
| first `code usages Store.PutBytes`, never-indexed tree | 337 ms, syntactic, 30 uses | — |
| exact pass lands after it; jkd peak | 56 s; 487 MiB | — |
| `code usages` after the pass (median of 7) | 12.2 ms | — |
| jkd settled with the graph | 476 MiB | — |
| `javatrio` cold build (pack host and javac JVMs start) | 2.70 s, jkd peak 31 MiB | 5.55 s, jkd peak 28 MiB |
| `javatrio` warm build | 80 ms | 620 ms |
| jkd idle with the Java pack | 35 MiB | 29 MiB |

What this shows, and what it does not:
- jkd's own memory on both is the Linux figure's size (30–35 MiB idle with the Java pack, under
  70 MiB through a cold build). With the graph it is 476–487 MiB on the Mac: the open loss the
  Linux scoreboard has (143–530 MiB against a 200 MiB target), not a platform one.
- The warm build of this repository is not a no-op on any platform (39 s here, 66 s on the Linux
  host at load 41 in this session): some of its steps are not cached. Not looked into here.
- The Windows `javatrio` warm build takes 620 ms against the Mac's 80 ms; before the plan cache read
  Windows `file:///C:/…` package URLs (this branch) every resolve answer was asked again there.
  The rest of the gap is not explained.
- Not measured on Windows: this repository's build, because `TestExtractUsesGraphCacheProg` fails
  there (below), and the graph, because the tree's cgo spike has no C compiler on that host.
- No Java-only jk comparison on these hosts: the owner's installed jk there was not touched.

## Branch `release`: the e2e suite's wall, the release build, the self-host under the gate (2026-11-28, worker D3)

All on the shared 24-core machine with four other workers busy; the load average is beside each
figure, and none of these runs is quiet-machine evidence.

**`go test ./e2e`, the default run.**

| | wall | load | result |
|---|---|---|---|
| before (serial; the task's figure) | 10.5 min, past Go's 10-minute default timeout | — | — |
| before, this branch's first run (serial; the pack copy lacked `plugins/` and `bin/`, so about 10 Java tests failed in seconds) | 474 s | 12–18 | 11 failed |
| parallel, two pools (general 6, JVM 3), `-parallel` still go test's 24 | 340 s | 13–37 | 2 failed (a flag collision, since fixed) |
| the same with `-parallel` lifted, at a load of 52 | 584 s | 18–73 | 2 failed (`TestCodeGraphOnRepository` starved: no exact tier in 5 min) |
| **after**: lifted `-parallel`, the three slow tests behind `-tags slow` | **345 s** | mean 48 (38–52) | **all pass**, 34 skipped (env-gated benches) |
| after, the final commit, beside `go test ./packs/java/...` in the same command | 214 s (both: 219 s) | 22–45 | all pass |

- **Peak memory.** The default run's process tree peaked at 3,953 MiB, with up to 15 JVMs (3 tests
  at a time). The samples summed the RSS of every process whose environment or command line named
  the run's `TMPDIR`, every 2 s.
- **The slow tests**, alone, at load 39–49:
  - `TestReleaseShipsJavaPack`: 45 s.
  - `TestCodeGraphOnRepository`: 199 s.
  - `TestRepository`: 253 s, passing (cold `jk build` of the repository 2 min 56 s, warm 1 min 14 s,
    load 15–44). Before the graphsvc test change it failed in 171–189 s (plan Status, "Release
    engineering").
- **Not measured:**
  - a serial run of the final suite on a quiet machine;
  - the suite on macOS or Windows.

**The release build** (`scripts/release/build.sh`): six platforms built twice, from two paths:
- **Time.** 1 min 53 s at load 34: 64 s for the first build, 47 s for the second (warm Go build cache).
- **Result.** The same `SHA256SUMS` both times.
- **Archive size.** About 125 MiB each, of which the Java pack's jars are 110 MiB.
- **Installed size.** 350 MiB (the pack is copied twice).

**The self-host build** (`TestSelfHostJavaTree` under `/var/tmp/jkd-selfhost.lock`, `JK_E2E_METRICS`
on, load 44–54):

| step | wall | tree peak | jkd peak |
|---|---|---|---|
| cold build | 87.9 s | 2,464 MiB | 83 MiB |
| warm no-op | 1.0 s | 1,797 MiB | 84 MiB |
| body edit | 0.93 s | 1,005 MiB | 82 MiB |
| ABI edit (53 compiles) | 20.4 s | 1,773 MiB | 84 MiB |

- **Memory.** The tree peak (2,464 MiB) is at the 2.4 GiB bar (2,458 MiB) and jkd at 83 MiB. Both
  are at the top of their ranges, at load 54.
- **Walls.** All are 2× the quiet-machine figures above, except the no-op.
- **The gate** (`go run ./e2e/perfgate`) on these figures:
  - fails `selfhost.cold.wall` (87.9 s against 60 s) and `selfhost.abi-edit.wall` (20.4 s against
    20 s);
  - shows the no-op as a loss to the Java-only jk's 0.7 s;
  - passes with `-scale 2`.

  That is the gate doing its job on a machine this loaded. The budgets are not raised.

## The agent surface's fixed bytes (branch `surface`, worker D4, 2026-11-28)

What an agent pays on every turn, measured by the golden test (`internal/mcp/tools/testdata/sizes.txt`,
`TestCardsGolden`) and the agents test (`TestSectionWithShippedPacks`), before (main `38fff3d`) and
after this branch. Bytes, not timings: the load average does not matter here.

| What | Before | After | Ceiling, headroom kept |
|---|---:|---:|---|
| default `tools/list` (6 tools) | 3,139 | 3,208 | 3,600, 200 |
| default `tools/list`, pinned | 3,019 | 3,088 | 3,600, 200 |
| every tool's cards (30 tools) | 13,711 | 14,424 | 15,000, 400 (new) |
| as jkd wires it (26 tools) | 11,521 | 11,751 | — |
| instructions, as jkd wires it | 998 | 958 | 1,000, 40 |
| instructions, pinned | 960 | 924 | 1,000, 40 |
| skill card | 243 | 285 | any card 1,024, 32 |
| rename card | 684 | 711 | 760, 48 |
| AGENTS.md section, Java project | 1,346 | 1,419 | 1,600, 64 |
| skill `code` topic | 1,938 | 1,962 | 2,000, 32 |

The default list grew 69 bytes (skill's `tool` and `args`, 42; rename's `base_sha`, 27) and the
instructions shrank 40, so the fixed context is 29 bytes larger. In return every off-list tool is
reachable from any host. A Java project's AGENTS.md section grew 73 bytes: the dependency row moved
out of the neutral table into the Java harness's lines, with a pointer to its packaging page; a
project without the Java harness no longer reads the dependency row. Every ceiling now keeps a
literal headroom (`internal/mcp/mcptest.Ceiling`): the text must stay that many bytes under it.
Not measured: whether the added bytes cost or save turns (no model tier was run).

## Fresh facts on ask, unread files, verified counts (2026-11-28, branch `fresh`, worker D2)

Shared machine (five other workers), the 1-minute load beside each figure; one run per cell, so
walls are good to ±25 % at best. `TestJavaFreshOnTree` (new, `JK_E2E_FRESHBENCH=1`, under the
lock): jk's tree, `build -S`, the first question and the background test compile, a body edit of
`Hashing.java` that moves every line down one, `usages Hashing.sha256Hex` with `--no-fresh` and
fresh, then the wide rename. jkd's resident peak from the test's 4 Hz sampler. Six runs while the
branch moved; the last (`fresh-bench6`, load 43–47) unless a cell says otherwise.

| | before (wave C, `integ`) | `fresh` |
|---|---|---|
| after the body edit, no build: sites | 43 of 881 | `--no-fresh` 885 of 886, 877 bound (3 missing, 2 extra against the built answer; earlier runs 965 of 966) |
| after the body edit: the fresh answer | — | 886 sites, 880 bound, in 3.4 s at load 43 (1.3–1.6 s at load 16–39 in runs 2–4); the compile of `shared/host` 0.4–1.6 s; "jkd compiled member shared/host for this answer (build #3, 1.6s; no tests run)" |
| nothing stale: usages wall | 0.11–0.31 s | 0.16–0.53 s fresh, 0.15–0.32 s `--no-fresh` (no compile, a map lookup; the spread is load) |
| background test compile covers | 59 + 20 members, 2 runs | 62 members, one run (members of tests alone, whose report is written empty, are now uncompiled) |
| wide rename `Hashing.sha256Hex(Path)` | 55.0 s (first build + check build) | 31.8 s at load 46, proven, `build -S` after passes; its first build skipped (facts fresh); timeline: plan and edits 0.2 s, check build 29.1 s, refresh 1.7 s, proof |
| jkd peak: first question and test compile window | 348–530 MiB | 514–584 MiB (largest single process; runs 1–6, load 45–52) |
| jkd while answering after the edit | 386 MiB | 297–382 MiB |

The "1 missing, 1 extra" of the fresh answer is very likely the comparison's own line shift (it
moves every built site in `Hashing.java` down one line, including any above the inserted comment);
not checked site by site. With the first build (runs 1–2, before `FreshFor` knew files no build
compiles) the rename was 21.7–22.9 s at load 16; run 3, the same code, 55.4 s at load 25: the
rename's wall is the check build's, and at these loads a single run says little. Run 4 skipped the
first build and **failed its proof build**: `e2e/engine`'s test source calls `sha256Hex`, and its
member (tests alone) was neither built nor uncompiled, so its facts counted as fresh; fixed (an
empty written report makes the member's code files uncompiled; `TestEmptyReportMemberIsUncompiled`)
and run 6 passed.

**Not met: jkd under 200 MiB.** No change here lowers it. One attempt measured and reverted: the
report refresh of 3,388 lines under the exact pass's GOGC and memory limit (jkd 584 MiB against 548
the run before, loads 52 and 46: no evidence it helps). The target needs the batched on-disk merge
of a large refresh; not built.

## Branch `jvmfacts`: Kotlin and Groovy facts, the JVM side's losses (2026-11-28, worker D1)

A machine shared with three other workers: the 1-minute load is beside each figure (20–71), so
these are indications; single runs.

**Kotlin and Groovy exact facts** (`PH/LangFacts.java`): the member's javac compile reads the
classes the Kotlin or Groovy compile wrote and reports their facts beside Java's.
`TestJavaGraphKotlinExact` and `TestJavaGraphGroovyExact` (load 12–50): every answer complete and
exact; renames across the boundary proven by rebuild (a Kotlin method used from Java and a Kotlin
test, a Kotlin property with its accessor `getCount` used from Java, a Java method Kotlin calls, a
Groovy method Java calls); a dynamic Groovy call is listed `(inferred)` and the answer says not
complete. Cost not measured on a large Kotlin member: 3–22 ms for the fixtures' sources (one to
three files). The Kotlin bench's member (150 files, load 25–43): cold 17.1 s, body edit 1.64 s,
interface edit 1.77 s, the javac worker 231–282 MiB (it reads the Kotlin classes now); no
facts-off run beside it, so the facts' share is **unmeasured**.

**Scala's worker a minute after** (`TestBenchLangsJkd`, scala, network for Scala's first resolve):

| | before (load 44–47) | after (load 37–39) | Java-only jk |
|---|---|---|---|
| tree resident 1 min after | 679 MiB: langs 311, host 146, javac 88, junit 67, jkd 65 | **368 MiB**: host 147, javac 88, junit 66, jkd 66 (langs retired) | 178 MiB (C2's figure) |
| body / interface edit | 1.92 / 1.80 s | 1.20 / 1.33 s | 3.4 / 3.7 s |

The langs worker drops its Scala compilers 25 s after its trim and, holding no Kotlin or Groovy
compiler, asks to be retired (`WorkerReport.Retire`). Still **190 MiB over the old figure**: the
host, javac and junit workers and jkd stay for their idle times. Kotlin (load 27–43): 831 MiB a
minute after (langs 400; Kotlin's compiler is kept warm, as jk kept it), against the old 1,219.

**Test sources exact sooner** (`TestJavaTestsExactCost`, `JK_E2E_TESTSEXACT_ALONE=1`, jk's tree, one
run each under the self-host lock, `JK_TEST_COMPILE_WORKERS` the background compile's actions):

| actions | load | cold build peak | compile wall | exact after the first question | tree peak while compiling |
|---|---|---|---|---|---|
| 1 (default) | 39–49 | 2,341 MiB | 173 s | 195 s | 2,290 MiB (javac 1,782, jkd 609) |
| 2 | 41–45 | 2,207 MiB | 77 s | 105 s | 2,759 MiB (javac 2,280, jkd 539): **+552 over the cold build** |
| 4 | 39–43 | 2,287 MiB | 67 s | 98 s | 3,220 MiB (javac 2,735, jkd 553): **+933** |

Again on a quiet machine (load 4–7, one run each, under the lock):

| actions | cold build peak | compile wall | exact after the first question (9.4–9.5 s) | tree peak while compiling |
|---|---|---|---|---|
| 1 (before) | 2,502 MiB | 63 s | 81 s | 2,743 MiB (javac 2,157, jkd 585): +241 over the cold build |
| 2 (now) | 2,488 MiB | 38 s | 55 s | 2,855 MiB (javac 2,414, jkd 533): +367 |
| 3 | 2,528 MiB | 32 s | 50 s | 3,157 MiB (javac 2,572, jkd 650): +629 |

Even one action exceeds the cold build's peak once jkd holds a graph (530–650 MiB). Two actions are
the knee (25 s sooner for about 112 MiB): the default is now 2. **Not met**: everything exact within
45 s (55 s from the question), the question's members within 10 s (the compile is not ordered by
the question's scope; not built), the tree's peak at or under a cold build's (+367 MiB).

**`format --check`**: the Java-only jk (its client and engine copied into a private home) on the
same tree copy reports the same 37 unformatted files (30 agent-bench fixtures under
`bench/agent-loop/tasks`, 3 `clients/vscode/jdtls`, 4 of this branch's Java before formatting) and
the same parse error (`MiniJsonTest.java`); its summary line counts only the error. First runs at
load 30–45: the old 15.8 s with its tools in its store, jkd 21.4 s fetching them into a fresh one.
The self-host format runs now seed the formatters' closure (`javatest.FormatterPackages`) as the
old jk's store holds its own; google-java-format 1.34.1 (the pack's; the old jk runs 1.28.0) is in
no store on this machine, so its jar is still fetched once. `TestSelfHostVerbs` so seeded, under the
lock at load 3: first `format --check` **10.7 s** (that one jar fetched), again 0.44 s, 34 files
(this branch's four formatted): against the old jk's 9.2 s with its tools in its store, **still 1.5 s
slower**, the fetch not separated.

`TestSelfHostJavaTree` after the branch (under the lock, load 3): cold 37.0 s, tree peak 2,334 MiB
(javac 2,092, host 233, jkd 72–80); no-op 0.59 s; after the host's idle-out 0.16 s; body edit 0.45 s;
ABI edit (53 compiles) 10.3 s, 1,480 MiB; jkd 69–84 MiB throughout. Within the 2.4 GiB bar.

**Templates** (`TestJavaNewEveryTemplate`, offline, every request to a recording proxy, load 23):
13 of 13 pass with no request sent (was 10): `kotlin/micronaut/hello` through KSP, `scala/app`
and `scala/library` with their closures planned offline.

# After wave D, integrated (2026-11-28/29, worker I5, branch `integ`)

`ports`, `release`, `zero`, `surface`, `fresh` and `jvmfacts` merged into `integ`; `wip/pack-zero`
into `wip/pack-host`, the pack assembled from `wip/pack-host` 3bdf502438. **The machine was quiet:
no other worker ran**; the 1-minute load is beside each cell (under 1 at the start of each
runtime-host run, up to 10 inside a step from the step's own JVMs). Every jk process of both systems
ran on private homes. These are the numbers the release quotes; the runtime-host pair ran twice,
alternating (old, jkd, old, jkd).

**The two systems** (`TestRuntimeHostsOldJk` / `TestRuntimeHostsJkd`, jk's tree, `build -S`; run 1 /
run 2; load before each run 7.5 (left by the self-host check), 1.0, 0.7, 0.6):

| | Java-only jk | jkd `integ` | verdict |
|---|---|---|---|
| cold build: wall; CPU; tree peak | 58.6 / 61.7 s; 339 / 339 s; 3,748 / 3,867 MiB | 36.7 / 38.8 s; 265 / 274 s; 2,461 / 2,591 MiB | wins |
| warm no-op / body edit | 0.6–0.7 / 1.6 s | 0.3 / 0.5 s | wins |
| ABI edit: wall; CPU; tree peak | 9.8 / 10.1 s; 51 / 56 s; 3,954 / 3,689 MiB | 10.5 / 10.1 s; 57 / 50 s; 1,974 / 1,494 MiB | **loses 0.7 s in run 1, level in run 2**; wins memory |
| whole test suite: wall; CPU; peak | 153.7 / 162.1 s; 1,624 / 1,681 s; 11,908 / 10,209 MiB | 96.5 / 96.8 s; 1,539 / 1,547 s; 6,418 / 6,215 MiB | wins; the peak is **over the 6.0 GiB target** |
| `format --check`, first | 9.0 / 9.0 s (8.9 s in the format run) | 11.3 / 12.0 s (9.7 s in the format run, load 24 before it) | **loses 0.7–3.0 s** |
| `format --check` again (`JK_RTB_UNTIL=format`) | 0.4 s | 0.6 s | **loses 0.2 s** |
| findings | exit 1, "1 error" | exit 1, 39 diagnostics | not re-checked here; D1 found the files the same |
| resident 1 / 15 min after | 3,062 / 327, 3,030 / 330 MiB | 1,408 / 96, 1,399 / 95 MiB | wins |
| idle CPU from +1 to +15 min | 10.1 / 9.8 s | 13.8 / 13.8 s | **loses 4 CPU-s** |
| first no-op / body edit after 15 idle minutes | 1.9 / 2.9, 1.8 / 2.7 s | 0.2 / 1.2, 0.2 / 1.2 s | wins |
| `guard` / again (`JK_RTB_UNTIL=guard`; both 19 rules, 114 sites) | 36.6 s, 253 CPU-s / 4.7 s, 21 CPU-s | 20.2 s, 244 CPU-s / 1.7 s, 18 CPU-s | wins |
| rename `Hashing.sha256Hex(Path)` on a just-built tree (`TestJavaRenameOldJk` / `TestJavaRenameOnTree`) | 37.6 s, 295 CPU-s, 6,750 MiB, **leaves the tree uncompilable** (the test's rebuild fails) | 51.1 s, 451 CPU-s, 4,391 MiB, proven | **loses 13.5 s**, wins correctness and memory |
| the same rename with the graph's facts fresh (`TestJavaFreshOnTree`) | — | 15.6 s, 91 CPU-s, 2,606 MiB, proven (load 7.9) | wins |
| rename `Hashing.fileHex(MessageDigest, Path)` | refused after 20.7 s ("5 sources edited since the last build") | 1.1 s, proven | wins |
| `jk install -S` | 3.3 s, 3,059 MiB | 0.6 s, 1,580 MiB | wins |
| agent bench tier 0 (`TestAgentBenchTier0`, load 5.9) | 2 of 2; default list 6 tools, 3,167 bytes; callers 861 bytes | 2 of 2; default list 6 tools, 2,972 bytes; callers 578 bytes | level; jkd's callers answer grew from 471 bytes (wave C) with D2's verified counts |

The self-host check before them (`TestSelfHostJavaTree`, under the lock, load 11.8 from the e2e run
before it): cold 36.5 s, tree peak 2,364 MiB, jkd 80 MiB; no-op 0.58 s; body edit 0.42 s; ABI edit
10.4 s, 1,732 MiB. The bar holds: 2,325–2,591 MiB across this session's cold builds, jkd 79–87 MiB.

**Graph creation, old against new** (`TestGraphCreation`, load 6–10 for the old jk, 3.5–5 for jkd):

| | Java-only jk | jkd |
|---|---|---|
| cold build `-S` | 56.7 s | 37.4 s |
| rebuild `-r` before any graph (2) | 27.6 / 29.5 s | 30.6 / 28.6 s (level within noise) |
| first question on the built tree | 36.9 s | 9.4 s |
| rebuild `-r` with the graph current (2) / the question after | 31.4 / 28.5 s / 1.6 s | 29.8 / 29.6 s / 0.4 s |
| first answer after a one-file body edit | 10.2 s (it never says complete) | 0.99 s, 882 sites, 880 verified: **the wave C loss (43 of 881) is closed** by the fresh-facts step |
| first answer after the ABI edit | 8.4 s | 1.3 s, names the new method |
| test sources exact | with its first answer (not verified) | the answer's verified count reached 880 of 882 45 s after the first question (about 55 s after the build; was 87 s); `TestJavaTestsExactCost`: 59 s (load 8–10) | **loses** |
| tree peak; daemon CPU over the sequence | 6,784 MiB; 2,308 s | 2,973 MiB; 1,459 s |

Neither system says complete on jk's tree within 3 minutes (the old jk: 8 dynamic Groovy sources;
jkd: 461 of 7,240 files only a parser read, fixtures and templates no build compiles). The graph's
cost inside a cold build (`TestJavaFactsCost`, one run each, load 0.5–5): facts on 37.0 s, 262
CPU-s, 2,579 MiB; off 36.1 s, 264 CPU-s, 2,210 MiB. So +0.9 s and **+369 MiB of tree peak** (wave C:
~120 MiB; one run, not explained), for a first question of 9.4 s against 11.7 s.

**Graph parity** (`TestGraphParityJava`, `JK_E2E_PARITY=1`, load 7): first question 35.2 s against
9.6 s; the ten question types 1.6–2.1 s against 0.13–0.34 s; the old jk's tree peaked at 7,682 MiB
answering.

**jkd's memory with a graph** (`TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`, load 0.7–1.9):
569 MiB at the first question (was 396 with the parse helper beside it), 388 MiB peak in the
linker's idle window (194 after), 162 MiB on a warm no-op (143), 179 MiB on a body edit (220), 250
MiB on the ABI edit (243). **Not met** (the target is 200 MiB) at the first question, the idle window
and the ABI edit; the first question's figure is jkd alone and grew.

**Fresh facts on jk's tree** (`TestJavaFreshOnTree`, load 7.9): a body edit asked with `--no-fresh`
1.06 s (885 sites, 877 bound, mixed); asked fresh 0.98 s (886 sites, 880 bound); nothing stale
0.16 s.

**Languages** (`TestBenchLangs*`, a 150-file member per language, load 0.4–3.9):

| | Java-only jk | jkd | |
|---|---|---|---|
| Kotlin: cold / no-op / body / interface edit | 13.4 / 1.19 / 1.36 / 1.54 s | 9.97 / 0.11 / 1.07 / 0.92 s | wins |
| Kotlin: peak; resident 1 min after | 2,043; 1,200 MiB | 1,222; 843 MiB | wins |
| Scala: cold / no-op / body / interface edit | 7.73 / 0.08 / 2.77 / 3.16 s | 10.47 / 0.09 / 0.89 / 0.88 s | **loses the cold build by 2.7 s**; wins the edits |
| Scala: resident 1 min after | 175 MiB | 382 MiB | **loses 207 MiB** (was 511) |
| Groovy: cold / no-op / body / interface edit | 4.25 / 0.10 / 1.70 / 1.73 s | 5.23 / 0.11 / 1.30 / 1.09 s | **loses the cold build by 1.0 s**; wins the edits |
| Groovy: resident 1 min after | 745 MiB | 650 MiB | wins |

**The e2e suite** (`scripts/ci/e2e.sh`, `./e2e ./packs/java/...`, every test of every branch): 196 s
wall, load 21 → 17 over it (its own JVMs), passing; `scripts/ci/checks.sh` 173 s at load 0.6.
`TestShellHookPowerShell` skips here: this machine's pwsh is a .NET tool shim that needs
`DOTNET_ROOT`, which the harness's private environment drops.

Still losing after wave D: the ABI edit (0.7 s in one run of two), `format --check` (first run
0.7–3.0 s, second 0.2 s), idle CPU (4 s over 14 minutes), the wide rename on a just-built tree
(13.5 s; it wins once the graph's facts are fresh), the test suite's peak over 6.0 GiB, test
sources exact (about 55 s after a build), jkd's memory with a graph, and the Scala and Groovy cold
builds (2.7 and 1.0 s) with Scala's resident memory.

## The repository cutover, from a clean clone (2026-11-29)

The cut tree (`docs/design/cutover.md`) cloned fresh, with the old trees and the owner's `~/.jk`,
`~/.m2`, `~/.gradle`, `~/.jdks` hidden (bwrap, empty tmpfs), the pack built by the pinned Java jk
0.60.0 from an empty store and Maven repository. One run each on the shared machine; the load
(1 min) beside each. Not evidence of a change against `main` either way.

- `assemble.sh`, everything downloaded (the release, Temurin 25.0.5.1, every package): 1 min 16 s
  wall, `Built 28 modules - took 52.0s` (load 2.7 → 5.0).
- `TestSelfHostJavaTree` on `packs/java/jvm` (43 members), under the lock: cold 35.0 s, tree peak
  2,024 MiB (javac 1,795, host 225, jkd 72), no-op 0.35 s, after the idle-out 0.17 s, body edit
  0.39 s, ABI edit 10.4 s, jkd 62–76 MiB (load 17.3 → 8.2). The pass before: cold 35.1 s, tree
  2,056 MiB, jkd at most 70 MiB (load 16 → 8).
- `go test ./e2e ./packs/java/...` offline 3 min (202 passed, 47 skipped), with the network 3 min
  18 s (210 passed, 39 skipped), load 17–20.
- `jk test -m server/pack-host -X --redo` with 0.60.0: 81 tests pass; the run fails on house-rule
  guards of `jk-cli` and `jk-engine` that scan parts of the old repository.

## Branch `ports2`: macOS and Windows after the cut, Linux arm64 (2026-11-29, worker P1)

`scripts/remote-check.sh` on the repository as cut, with three new stages: `checks`
(`scripts/ci/checks.sh`; Git for Windows' bash there), `assemble` (the Java pack built on the host
from `packs/java/jvm` by the pinned Java jk 0.60.0 in a build home inside the scratch, everything
downloaded) and `selfhost` (`TestSelfHostJavaTree`, online into private stores). One run each on
machines in use by their owner: single runs, not evidence of a difference. Hosts: **the macOS test host**, a Mac mini,
Apple M4 (10 cores), 16 GiB, macOS 27.2, Go 1.27.4 for the first run (1.27.3 sent for the last
`checks`); **the Windows test host**, Intel i7-12700H (14 cores, 20 threads), 32 GiB, Windows 11 Pro (native),
Go 1.27.3 (sent), Microsoft JDK 25.0.4. Load: the macOS test host's 1-minute load average; Windows' CPU %
sampled at each stage's end.

| stage (wall) | macOS arm64 | Windows 11 |
|---|---|---|
| `checks.sh` (race tests where a C compiler is; Windows has none) | 283–298 s (load 15–24), green on the last run | 227–248 s (CPU 1–5 %), green on the last run |
| `go test ./e2e` without the pack | 107–109 s, ok (load 20–27) | 121–125 s, ok |
| `assemble.sh`, cold (release, JDK, packages downloaded) | 49 s (load 12–16) | 92–100 s; 21 s with the build home warm |
| `go test ./packs/java/...` | 63 s, ok | 103 s, ok |
| Java e2e tests (`-run Java`, online) | 149–163 s, ok on the last run | 245–265 s, ok on the last run |

`TestSelfHostJavaTree` (43 members), against the last Linux figures above (cutover):

| | Linux (cutover) | macOS arm64, run 1 / run 2 | Windows 11 |
|---|---|---|---|
| cold build | 35.0 s | 39.3 s / 39.4 s | 102.6 s |
| no-op | 0.35 s | 0.43 s / 0.42 s | 1.70 s |
| no-op after the host idled out | 0.17 s | 0.19 s / 0.18 s | 0.93 s |
| body edit in `shared/host` | 0.39 s | 0.55 s / 0.74 s | 1.64 s |
| ABI edit (42 compiles) | 10.4 s | 10.4 s / 12.6 s | 30.0 s |

What this shows, and what it does not:
- The Mac is within a few tenths of the Linux host everywhere but the second ABI edit; the Windows test host
  (a budget machine) is 2.9× the Linux cold build and 3–5× its no-ops. Not looked into: whether
  Defender's scanning of the fresh outputs or the plan cache's reads account for it.
- Neither host reads the tree's peak RSS or the load in this test (`sampleTree` is Linux's
  `/proc`): no memory figures here, a loss against Linux's report.
- **Linux arm64** (no host of its own): `GOARCH=arm64` builds `jk`, `jkd`, `jk-gocacheprog`;
  under qemu-user emulation (no binfmt, so no arm64 child can start) `go test -short` passes 63
  packages and fails 8 only where a test starts an arm64 child (`exec format error`); `jk` and
  `jkd` for arm64 built and tested a Go module through the daemon (with an x86 GOCACHEPROG
  helper). Not a native run.
- **User services, run for real** (a unit for a scratch home, in the owner's session, removed
  after): launchd installs, `jk status` shows it active, `kill -9` brings jkd back in 2 s, `jk
  daemon stop` stays stopped, uninstall leaves nothing (`plutil -lint` OK). Task Scheduler
  installs (after this branch's fix), the task runs jkd, `jk status` reaches it, uninstall removes
  it; **a forced kill is not restarted** (158 s, last result -1): `RestartOnFailure` covers a task
  that fails to start, not a process that dies.
- `TestCodeGraphOnRepository` (`-tags slow`) fails its 20 s budget for the first answer on every
  platform since the cut: 24.5 s on Windows (idle), 28.3 s on Linux (load 64).
- This branch on the Linux host, under the lock, one run (load 22 → 10): cold 37.3 s, no-op
  0.33 s, after the idle-out 0.14 s, body edit 0.40 s, ABI edit 10.2 s, jkd 63–75 MiB; tree peak
  2,470 MiB (javac 2,232) against the cutover's 2,024 MiB. The cold wall and the tree peak are
  worse in this run; nothing here changes the compile's memory, but one run does not tell.

# Agent bench, tier 1 (2026-11-29, branch `bench070`, worker P3)

**Method.** The earlier repository's change-task harness (`bench/agent-loop/change-tasks`: its Claude Code
driver, prompts, preflight, grading, hidden tests), run unchanged through `e2e/agentbench/run`, with this
port's arms, tasks and measures over it (`e2e/agentbench/arms.py`) and one command for the tiers
(`e2e/agentbench/bench`). Host: the signing host's WSL (Ubuntu 26.04, 8 CPUs, 12 GiB), quiet (load 0.1–4 at cell
starts), one run at a time; every tool on a private home under `/var/tmp/p3` there, `JK_FORGE_CLI=0`.
Agent: Claude Code 2.1.332, `claude-opus-5-5`, effort medium, file tools only (Read, Edit, Write, Glob,
Grep; no shell), 60-turn cap, on the owner's second subscription through its launcher (`claude2`, which
reads its own token file; the harness's throwaway config directory per run). Dollars are Claude Code's
`total_cost_usd` (list price; the subscription was billed): **24.03 USD for this task**, all tiers.
Tokens in = input + cache read + cache write, so prompt caching does not move them; cost does.

**Arms**, on the same sandboxes (fixture or corpus at its commit, built once, copied per run):

| arm | what the agent has |
|---|---|
| vanilla | the Go jk's build loop over MCP (build, diagnostics, skill, call) with every graph tool gone from the list, refused on every route (`call(tool=usages)` too) and scrubbed from the server's instructions (`e2e/agentbench/mcp-nograph`), and the graph lines out of AGENTS.md |
| standard LSP | vanilla + Claude Code's official plugin (claude-plugins-official 0fbfda5: `jdtls-lsp`, `gopls-lsp`, their `lspServers` verbatim, `--plugin-dir`) and the LSP tool; jdtls 1.64.0 with the Eclipse model `jk ide -s` writes (every jar on `.classpath`), gopls built from `@latest` |
| Gortex | vanilla + `gortex init --yes --agents claude-code` (v0.64.11, engine built from source at 25b4fd322; its `.mcp.json`, CLAUDE.md, AGENTS.md block, skills, and its hooks in `.claude/settings.local.json`, loaded with setting sources `project,local`), a daemon of its own per run, the sandbox indexed before the agent starts |
| Java-only jk | the installed Java-only jk 0.61.0-SNAPSHOT (copied into a private home) as its `jk agents` wires Claude Code |
| Go jk | this tree's jk as `jk agents` wires Claude Code (CLAUDE.md, `.mcp.json`, `.claude/settings.json` and its PreToolUse hook) |

Adoption is the share of navigation calls (Grep, Glob, Read, and the arm's code tools: jk's graph tools,
`mcp__gortex__*`, `LSP`) that used the arm's code tools. A hook denial is a tool call a hook turned back
(an error result naming the hook); "next" is the call after it.

**Tier 0**, the smoke tasks (Java: the earlier 166-line fixture; Go: `fixtures/goledger`, 305 lines, a
same-name decoy), one run per cell, series `t0b`: **18 of 18 green.**

| task | arm | turns | tokens in | tokens out | wall s | adoption | hook denials (next) | USD |
|---|---|---|---|---|---|---|---|---|
| smoke-callers | vanilla / LSP / Gortex | 4 / 7 / 5 | 26.5k / 31.2k / 78.0k | 406 / 791 / 442 | 12 / 14 / 15 | 0 / 0 / 0.67 | Gortex 1 (search) | 0.03 / 0.05 / 0.06 |
| smoke-callers | Java-only jk / Go jk | 4 / 3 | 29.4k / 20.9k | 427 / 225 | 11 / 7 | 0.50 / 1.00 | 0 | 0.02 / 0.01 |
| smoke-rename | vanilla / LSP / Gortex | 17 / 18 / 13 | 71.2k / 87.4k / 197k | 2558 / 2626 / 1962 | 33 / 42 / 32 | 0 / 0 / 0.50 | Gortex 4 (Read 2, refactor, search) | 0.11 / 0.12 / 0.19 |
| smoke-rename | Java-only jk / Go jk | 2 / 2 | 13.5k / 13.3k | 142 / 343 | 6 / 8 | 1.00 / 1.00 | 0 | 0.01 / 0.01 |
| go0-callers | vanilla / LSP / Gortex / Go jk | 9 / 8 / 8 / 3 | 39.7k / 34.2k / 106k / 20.2k | 1009 / 883 / 896 / 231 | 18 / 14 / 20 / 10 | 0 / 0 / 0.83 / 1.00 | Gortex 1 (search) | 0.07 / 0.06 / 0.12 / 0.01 |
| go0-rename | vanilla / LSP / Gortex / Go jk | 15 / 16 / 11 / 2 | 51.0k / 56.1k / 206k / 12.9k | 2277 / 2133 / 1783 / 355 | 26 / 27 / 37 / 6 | 0 / 0.12 / 0.67 / 1.00 | Gortex 3 (Read, search 2) | 0.11 / 0.11 / 0.20 / 0.01 |

**Tier 1**, six tasks, three runs per task and arm, run 1 of every cell first, series `t1`: **81 of 81
green.** Median [min–max]:

| task | arm | F1 | turns | tokens in | tokens out | wall s | adoption | denials, 3 runs (next) | USD (3 runs) |
|---|---|---|---|---|---|---|---|---|---|
| cl-impact-ispackage (Java impact, 21 methods) | vanilla | 1.00 | 15 [14–19] | 499k [325k–553k] | 3434 | 55 [50–70] | 0 | 0 | 1.66 |
| | standard LSP | 1.00 | 16 [14–33] | 385k [287k–441k] | 3552 | 58 [57–95] | 0 [0–0.61] | 0 | 1.44 |
| | Gortex | 1.00 | 25 [18–29] | 1358k [865k–1398k] | 6232 | 95 [66–113] | 0.91 | 6 (search 5, read 1) | 3.49 |
| | Java-only jk | 1.00 | 3 [3–3] | 24.5k [24.4k–24.5k] | 650 | 12 [12–12] | 1.00 | 0 | 0.20 |
| | **Go jk** | 1.00 | 5 [4–7] | 96.0k [68.7k–150k] | 1250 | 25 [17–26] | 0.67 | 0 | 0.71 |
| j1-edit-ask-containsonce (Java edit, then ask) | vanilla | 1.00 | 36 [27–37] | 593k [420k–768k] | 7902 | 137 [103–340] | 0 | 0 | 1.42 |
| | standard LSP | 1.00 | 29 [26–30] | 378k [316k–433k] | 5962 | 100 [99–111] | 0 | 0 | 1.06 |
| | Gortex | 1.00 | 29 [24–35] | 785k [699k–902k] | 6726 | 133 [110–337] | 0.75 | 8 (search 3, read 3, Grep 2) | 1.54 |
| | Java-only jk | 1.00 | 13 [11–13] | 83.8k [73.3k–83.8k] | 3482 | 150 [144–162] | 0.14 | 0 | 0.45 |
| | **Go jk** | 1.00 | 27 [25–35] | 350k [275k–493k] | 5940 | 100 [91–386] | 0.18 | 0 | 1.02 |
| smoke-rename-field (Java trap rename) | vanilla | – | 13 [10–14] | 51.5k [43.4k–62.4k] | 2312 | 32 [28–36] | 0 | 0 | 0.28 |
| | standard LSP | – | 12 [11–14] | 68.1k [39.8k–80.4k] | 2018 | 33 [24–40] | 0 | 0 | 0.28 |
| | Gortex | – | 17 [16–18] | 302k [276k–312k] | 2664 | 47 [41–47] | 0.58 | 9 (Read 5, search 3, read 1) | 0.74 |
| | Java-only jk | – | 7 [4–8] | 39.2k [28.8k–45.8k] | 1279 | 18 [14–26] | 0.67 | 0 | 0.18 |
| | **Go jk** | – | 9 [7–9] | 47.4k [30.2k–48.0k] | 1493 | 23 [16–24] | 0.25 | 0 | 0.22 |
| go1-impact-pflag (Go impact, pflag v1.1.0, 15) | vanilla | 1.00 | 8 [7–9] | 70.5k [60.1k–77.8k] | 1416 | 31 [28–33] | 0 | 0 | 0.36 |
| | standard LSP | 1.00 | 8 [7–10] | 69.2k [62.9k–111k] | 1663 | 27 [25–37] | 0 | 0 | 0.42 |
| | Gortex | 0.97 [0.97–1.00] | 19 [15–22] | 445k [444k–506k] | 3151 | 60 [44–61] | 0.94 | 3 (search 3) | 1.79 |
| | **Go jk** | 1.00 | 4 [4–6] | 57.0k [56.9k–69.4k] | 952 | 19 [15–19] | 1.00 | 0 | 0.48 |
| go1-rename-total (Go trap rename: template, decoy) | vanilla | – | 8 [8–9] | 38.6k [31.7k–39.3k] | 1107 | 16 [16–21] | 0 | 0 | 0.18 |
| | standard LSP | – | 8 [8–9] | 43.7k [43.5k–44.3k] | 1127 | 22 [21–25] | 0 | 0 | 0.18 |
| | Gortex | – | 17 [14–19] | 243k [211k–248k] | 2295 | 41 [36–41] | 0.69 | 10 (search 6, Read 2, read, refactor) | 0.62 |
| | **Go jk** | – | 7 [7–9] | 42.3k [34.7k–43.3k] | 862 | 16 [14–20] | 0.25 | 0 | 0.16 |
| go1-edit-ask-bonus (Go edit, then ask) | vanilla | 1.00 | 13 [13–14] | 31.6k [31.5k–42.5k] | 1679 | 22 [21–27] | 0 | 0 | 0.30 |
| | standard LSP | 1.00 | 14 [14–14] | 46.7k [46.7k–46.8k] | 1995 | 24 [24–28] | 0 | 0 | 0.32 |
| | Gortex | 1.00 | 25 [18–26] | 237k [211k–266k] | 3083 | 44 [41–49] | 0.57 | 19 (Read 14, explore 3, read 2) | 0.80 |
| | **Go jk** | 1.00 | 9 [8–9] | 48.2k [39.4k–49.8k] | 1303 | 21 [18–23] | 0.25 | 0 | 0.23 |

Resident peaks while the agent ran (per run; jk's is the system's shared daemon and pack hosts): jdtls
1,226 MiB median (max 1,459), gopls 237 (max 666), Gortex's proxy and daemon 241–256 (max 996 on
commons-lang), the Go jk 180–420 (max 1,236). Gortex's index before the agent: 1.2 s and 175 nodes on
goledger, 12.7 s and 6,141 nodes on pflag, 58–62 s and 24,431 nodes / 216,728 edges on commons-lang.
LSP start-up is not separated from the agent's first turns (not measured).

**Reading.**
- **The Go jk wins every Go task** against vanilla, the standard LSP and Gortex on turns, and on tokens
  out and wall: pflag impact 4 turns against 8 / 8 / 19; tier 0 2–3 turns against 8–17. All arms were
  green, so the claim is cost and time, not success.
- **The fresh-facts step works on Go**: in go1-edit-ask-bonus the Go jk's runs edit, call
  `usages(transitive=true)` at once and get a complete answer that already holds the new `Bonus`, with
  no build in between (9 turns against vanilla's 13). It does not work on commons-lang (below).
- **The YouTuber's claim, for Claude Code: refuted with Gortex's hooks, confirmed without them.** With
  `gortex init`'s hooks, Claude Code called Gortex in every run (22 of 22, adoption 0.50–0.95); the hook
  denied Grep, Glob or Read 1–9 times a run (64 in all), and the next call was a Gortex tool after 38 of
  them and another Read (24) or Grep (2) after the rest. With `gortex init --no-hooks` (tier 0, one run each, series `t0n`) adoption was **0.00 in
  4 of 4**: the agent never called Gortex. The Go jk without its hook kept 0.50–1.00 (its MCP
  instructions carry the prescription), 2–3 turns.
- **The standard LSP was barely used**: LSP calls in 2 of 22 runs; with the plugin installed the agent
  still greps. Its rows are vanilla's within noise, at 1.2 GiB more memory for jdtls.

**Losses, named with their task:**
- **Go jk against the Java-only jk, cl-impact-ispackage**: 5 turns against 3, 96k tokens in against
  24k, 25 s against 12 s. The transitive `usages` answer is truncated at its token budget, then says
  "Not complete: 365 of 629 files": commons-lang's test sources do not compile on the Go jk (the JMH
  annotation processor fails with `NoClassDefFoundError: org/openjdk/jmh/generators/core/GeneratorSource`),
  so the facts are unverified and the agent greps to confirm.
- **Go jk against the Java-only jk, j1-edit-ask-containsonce**: 27 turns against 13, 350k tokens in
  against 84k (wall 100 s against 150 s, a win). The same cause: `usages` says "13 unverified: matched by
  name only", and `build()` fails on the JMH compile, after which the agent removes the JMH dependency and
  the full test run fails with `OutOfMemoryError` in the JUnit worker (90 s a try). Here the Go jk is
  level with the standard LSP and better than vanilla only on turns.
- **Go jk against the Java-only jk, smoke-rename-field**: 9 turns against 7, 47k tokens in against 39k,
  23 s against 18 s.
- **Go jk against vanilla, go1-edit-ask-bonus tokens in**: 48k against 32k (turns and wall better), and
  **go1-rename-total tokens in**: 42k against 39k (level on turns and wall). Both are the larger MCP
  surface's fixed bytes on a 305-line fixture.
- **Gortex** costs 3–10 times vanilla's tokens in on every task, and its pflag answer named
  `pflag.ParseSkippedFlags` (a call to the standard library's `flag.FlagSet.Parse`, matched by name) in 2
  of 3 runs. Nothing on these tasks did Gortex do better than the Go jk.
- **Not run on the Go jk**: the earlier tier 1's petclinic tasks (its manifest's Spring Boot table is
  refused: "add the plugin under [plugins]"), so the Java trap rename is the smoke fixture's.
- Tier 0 series `t0` (the first pass) is void for vanilla, LSP and Gortex: Gortex's daemon answered for
  a deleted sandbox (0 nodes) and the no-graph arms were still told about `usages` by the server's
  instructions; both fixed, rerun as `t0b`.

**Commands.** On the bench host, with the environment of `/var/tmp/p3/env.sh` there (private HOME,
JK_HOME per system, `JK_FORGE_CLI=0`, `JK_BENCH_CLAUDE` the second-account launcher,
`JK_AGENTBENCH_OWNER_HOME` the home the Java-only jk is copied from, `CLAUDE_PLUGINS_OFFICIAL` a clone of
anthropics/claude-plugins-official, gortex, gopls and a `jdtls` wrapper on PATH):

```
e2e/agentbench/bench setup                                   # pflag into the corpus; reports missing tools
e2e/agentbench/bench tier0 --series t0b                      # 18 cells
e2e/agentbench/bench tier1 --series t1 --runs 3              # 81 cells, about 2 h, about 20 USD
e2e/agentbench/bench tier0 --series t0n --arm gortex-nohooks --arm jk-agents-nohook   # the no-hook arms
e2e/agentbench/bench report --series t1 --findings
# larger: five runs, a new series; then a sliver of tier 2 from the earlier tasks.toml
e2e/agentbench/bench tier1 --series t1b --runs 5
e2e/agentbench/run --system jkd change-tasks --task cl-callers-csu-indexof --task commons-lang-rename-indexof \
  --arm vanilla --arm lsp --arm gortex --arm jk-agents --runs 3 --out $JKD_AGENTBENCH_BASE/results/t2/jkd
# Codex: not wired yet (see the tickets); once it is: e2e/agentbench/bench tier0 --driver codex
```

## Branch `safety`: the agent channel's gates, JAVA_HOME from the client, quiet JFR (2026-11-29, worker Q2)

`TestSelfHostJavaTree`, under the locks, alternating with a worktree at `c55d7c3` (its pack built
from that commit) on the shared machine; the load (1 min) beside each.

| | `c55d7c3` (load 8.2 → 5.9) | `safety`, run 1 (load 3.8 → 5.4) | `safety`, run 3 (load 7.9 → 6.2) |
|---|---|---|---|
| cold build; tree peak | 36.6 s; 2,112 MiB | 36.8 s; 2,403 MiB | 35.7 s; 1,967 MiB |
| warm no-op / after the host's idle-out | 0.33 / 0.14 s | 0.32 / 0.17 s | 0.33 / 0.15 s |
| body edit / ABI edit (42 compiles) | 0.40 / 10.1 s | 0.50 / 11.4 s | 0.39 / 10.1 s |
| jkd peak | 73 MiB | 72–76 MiB | 72–76 MiB |

Level: run 1's body and ABI edits were 0.1 and 1.3 s slower, run 3 matches the baseline on every
row, and the tree peak swings 1,967–2,403 MiB between identical runs. Run 2 is not counted: another
worker's cleanup removed the test's `jk` binary from `/var/tmp` mid-run; run 3 used a private
`TMPDIR`. `go test ./e2e ./packs/java/...`: 139 passed, 38 skipped (all opt-in), 214 s + 118 s,
load 5 → 16.

## Branch `graphlean`: the graph's memory, tests exact, the wide rename, the fresh-facts race (2026-11-29, worker Q1)

Old/new pairs on jk's tree, one run each, back to back after the machine's 15:04 out-of-memory
reset (base = `main` c55d7c3 in a detached worktree; new = `graphlean` 5aadf35); the 1-minute load
beside each. jkd's RSS also sampled at 5 Hz from `/proc/<pid>/status` (RSS / anon / file pages;
the parse helper, another `jkd` process, apart). Earlier runs the same day at load 23–60 (swap
full) gave the same direction and are not quoted.

| `TestSelfHostJavaTree`, `JK_E2E_SELFHOST_GRAPH=1` | base (load 4.4 → 2.1) | new (load 10 → 2) |
|---|---|---|
| first graph question: wall; jkd (test sampler) | 8.7 s; 593 MiB | **9.7 s** (a loss of 1.0 s, load 10); 251 MiB, helper 472 MiB apart |
| jkd's whole run at 5 Hz: RSS / anon / file peak | 601 / 574 / 168 MiB | 275 / 174 / 130 MiB |
| idle window (background test compile, its 3,056-line refresh) | 252 MiB | **271 MiB** |
| warm no-op / after the host idled out | 142 / 145 MiB, 0.09 s | 139 / 147 MiB, 0.09 s |
| body edit / ABI edit | 175 / 215 MiB; 0.41 / 10.6 s | 178 / **226** MiB; 0.40 / **11.1** s |

What moved it: the parse helper had been refused on every JVM tree since the compiled-only
extractor (Kotlin, Scala suffixes) was registered in jkd but not in the helper ("another set of
extractors than the asker's"): jkd parsed the whole first index itself (`TestParseHelper/
compiled-only_sources`). Then whole passes over mapped files let their pages go every 8 MiB: a
snapshot's load (checksum, bounds check), a mapped graph written as a snapshot (the delta merge),
the on-disk base build's node and string merges, the frozen linker's tables after a freeze and
during a base build. A bulk read beside the helper runs at GOGC 25. Above 200 MiB remain file
pages a question and the graph's warm-up read (100–130 MiB at the end of the first index and of
the 3,000-line refresh) over 150–174 MiB of anon; after that refresh every step stays under 200
at 5 Hz (base: 207–237). Idle: unchanged rule, the graph unloads after 2 minutes: jkd then 78–96
MiB (anon 54–72) against 70–73 MiB with no graph, within 20 MiB only part of the time.

| `TestJavaTestsExactCost`, `JK_E2E_TESTSEXACT_ALONE=1` | base (load 6–7) | new (load 13–35) |
|---|---|---|
| first question | 8.3 s | 8.5 s |
| everything exact, after the first question | 47 s | 46 s |
| the question's members (16 of 43, compiled first on new) | — | **33 s** (target 10) |
| tree peak (cold build's) | 3,285 MiB (2,130) | 2,494 MiB (1,990) |
| jkd during it (5 Hz) | — | 386 MiB (anon 217) |

The question (`usages Hashing.sha256Hex(Path)`) touches the members that hold most of the test
sources: their build is 33 s, the other 27 members then 3.7 s. Its answer said "mixed" to the end
in both (210 files no build compiles), so the test's tier check never fired.

| `TestJavaRenameOnTree`: `Hashing.sha256Hex(Path)` → `sha256HexOf` | base (load 5.3) | new (load 14) |
|---|---|---|
| wall, CPU, tree peak | 48.6 s, 393 CPU-s, 3,993 MiB | 47.0 s, 374 CPU-s, 3,813 MiB |
| built first | 21 members | 16 (5 whose main sources alone spell the names were fresh) |
| proven; `build -S` after | yes; 1.7 s | yes; 1.7 s |

Not met: the 35 s target; the build-first of 16 members' tests is 26.5 s of it. Not run: the
Java-only jk beside it in this session.

Did not help (measured, reverted): a cap on the file-backed resident set (pages dropped at each
question past 80 MiB): one question on jk's tree reads 66–130 MiB of the 169 MiB snapshot by
itself (a glob find scans every name; a usages answer ~66 MiB), so a burst of six questions
peaked at 131 MiB of file pages with it, 134 without.

## Day-one audit (branch `audit`, worker Q3, 2026-11-29)

One heavy run on the machine at a time (`/var/tmp/jkd-heavy.lock`); one run each, the 1-minute load
beside it. The results are tables in `docs/parity-audit.md`.

- `TestJavaNewEveryTemplate` (now also `jk build`, `jk run` and, recorded, `jk guard`): 13 of 13
  offline from copies of this machine's stores, no request sent, 424 s (load 19.8 → 0.9); 13 of 13
  from empty stores with Central, 465 s (load 5.5 → 1.3); `jk guard` fails on 11 of 13 (474 s,
  load 35.7 → 2.0).
- `TestJavaDayOneExamples` (49 jk-examples scenarios): 953 s (load 13.0 → 2.1).
- `TestSelfHostJavaTree` under the lock (load 17.9 → 8.2): cold 36.3 s, tree peak 2,261 MiB
  (javac 2,034, host 228, jkd 71); no-op 0.33 s; after the idle-out 0.20 s; body edit 0.42 s; ABI
  edit (42 compiles) 10.2 s, 1,762 MiB; jkd 59–75 MiB. Against the cutover's 35.0 s and
  2,024 MiB: **1.3 s and 237 MiB worse cold** in one run at a higher load (wave D's cold peaks
  spread 2,325–2,591 MiB); the edits level.
- `go test ./e2e ./packs/java/...`: pass, 3 min 29 s (load 2.0 → 15.5). `scripts/ci/checks.sh`: pass.

## commons-lang on the Go jk: the test compile and the full test run (branch `commonslang`, worker S1, 2026-11-29)

Apache commons-lang at `rel/commons-lang-3.21.0` (`155db038d`), its manifest written by the Java-only
jk 0.60.0's `jk import pom.xml` and then, as the bench's harness does when a build fails on them,
without `[lint]` (checkstyle's jar needs Java 21, the toolchain is 17) and without the javadoc jar
(11 broken `{@link}`s); the Go jk's copy rewritten by `jk-manifest-rewrite`. Private homes under
`/var/tmp/s1`; the Go jk's store seeded with the registry file the Java-only jk had fetched
(`libs.global.toml`: the import writes `easymock = "5.6.0"`, which the pack refuses on a fresh home;
a ticket). The workstation, other workers' runs beside these (load stated per row). Peak: the sum of the
resident sets of every process of the run's home (jk, jkd, pack host, workers, test JVMs), sampled
every 0.5 s.

**The two causes.**
- *Test compile*: the pack's compile worker handed javac only the classpath entries that register a
  processor (`jmh-generator-annprocess`), so the worker's own `ServiceLoader` pass could not link
  JMH's `BenchmarkProcessor` without `jmh-core`: `NoClassDefFoundError:
  org/openjdk/jmh/generators/core/GeneratorSource`. javac without `-processorpath`, and the old
  engine (`PlannerCompile.effectiveProcessorPath`), use the whole classpath. commons-parent passes
  `-proc:none`, so neither Maven nor the Java-only jk runs JMH; the Java-only jk still loads it, on
  the whole classpath, where it links. Now: the whole classpath when any entry registers a processor
  (`ClasspathProcessors.discoveredPath`); under `-proc:none` no processor is loaded at all; a processor
  that does not link is a named compile failure.
- *Test run*: with the compile fixed, the run died with `OutOfMemoryError: Java heap space` in the warm
  `junit` driver (leased 376 MiB, heap 60% of it), in `CaseRun.write`: 85,502 cases held as maps and
  the whole results file (31.6 MB, UTF-16 once a display name leaves Latin-1) built in one
  `StringBuilder`. Not a policy gap in the test JVMs (`-Xmx1G` from the POM's `argLine` is kept, as
  the Java-only jk keeps it). Now the cases spool to a file beside the results and the report is
  written from it line by line (`CaseSpool`).
- *Collecting the results* (found by the e2e test below): `test/collect` sent the whole report back
  to jkd in one JSON-RPC message; for 100,000 long-named cases it passed jkd's 64 MiB line bound, the
  collect failed into jkd's log and the step went green with no cases reported. The report is now
  `jk:jsonl`, which jkd reads itself line by line; the test key carries the format.

| commons-lang 3.21.0 | wall | peak | load (1 min) | result |
|---|---|---|---|---|
| Go jk, main's pack: `jk build` | 6.8 s | 0.8 GiB | 7.7 | test compile fails: `NoClassDefFoundError` (as on the bench) |
| Go jk, the processor fix alone: `jk build` | 91.6 s | 3.8 GiB | 8.0 | `OutOfMemoryError` in the `junit` driver |
| Go jk, the spool, the old collect: `jk -r test`, cold daemon, run 1 / 2 | 89.3 s / 89.6 s | 3.5 / 4.1 GiB | 6.8 / 4.3 | green: 95,954 cases, 15 skipped |
| Go jk, this branch (`01d87c1`): `jk -r test`, cold daemon, run 1 / 2 | 90.0 s / 90.2 s | 4.0 / 4.0 GiB | 6.6 / 4.2 | green: 95,954 cases, 15 skipped (the summary line says 17) |
| Java-only jk 0.60.0: `jk -r test`, cold engine, run 1 / 2 / 3 | 91.5 s / 93.0 s / 92.1 s | 2.7 / 2.8 / 2.9 GiB | 3.0 / 2.4 / 2.0 | green: 85,502 tests, 15 skipped |

The first two Go and Java runs alternated; the last three ran after the self-host test. **Loss:
peak**, 1.1–1.3 GiB above the Java-only jk's (the pack host, the shared compiler worker and the
driver beside six 1 GiB test JVMs; jkd 38 MiB); wall level. The case
counts differ without a failure on either side: the locale- and time-zone-parameterized suites see
more locales on the pack's test JVM (FastDateParserTest 49,861 against 43,798, ExtendedMessageFormatTest
30,118 against 26,452, five more), and nested classes count under their top-level class; no test fails
on either system, so there is none to name.

**The graph answer the bench needs** (`jk code usages`, the same trees, before and after):

| question | main's pack | this branch |
|---|---|---|
| `CharSequenceUtils.indexOf` | 11 sites, 0 verified, "Not complete: 629 of 629 files have only syntactic facts" | 12 sites, all verified, test callers `CharSequenceUtilsTest.testNewIndexOf` and `testNewIndexOfSingleSingle` |
| `MemberUtils.isPackage -t` | 168 callers by name, 629 of 629 files syntactic | 133 callers type-checked (89 in tests), 2 of 629 files syntactic |

Still "Not complete" on two files: `src/test/resources/org/apache/commons/lang3/reflect/testbed9/*.java`
are resources (never compiled), the walk counts them as Java sources, and the answer says jkd is
compiling the tests to make them exact, which it never can (a ticket: the pack names its members'
source roots and the graph stops expecting exact facts outside them).

**The same class elsewhere.** commons-text 1.15.0 (JMH on its test classpath, `-proc:none` from
commons-parent): main's pack fails the test compile with the same `NoClassDefFoundError`; this branch's
`jk test` is green in 26.3 s (cold daemon, load 3.5) against the Java-only jk's 15.9 s (a warm engine
after its import, load 2.4): **a loss on wall** not separated into start-up and run; `usages
StringSubstitutor.replace` answers "Complete", 96 sites verified, 53 holders in tests. commons-io
2.22.0 and commons-collections 4.6.0 add JMH only in a `benchmark` profile: not on the default test
classpath, not affected. Netty 4.1.139's port (`jk-examples/ports/netty`): `common` has `log4j-core`
on its test side, whose processors load without `log4j-api` (checked: a `ServiceLoader` pass over the
jar alone) and fail only on a `@Plugin` (checked: javac with the jar alone as the processor path; with
the classpath it runs), and `common`'s tests declare none: not affected; `microbench` has JMH on its
main side, the same cause, not run on the Go jk (netty's tree is not ported to the Go jk's manifests).

Tests: `e2e/TestJavaTestProcessorWithItsOwnDependencies` (`testdata/javaprocdeps`: a test-side
processor whose helper is another member; fails on main's pack with `compile-test failed`),
`e2e/TestJavaTestDriverHoldsNoCases` (`testdata/javamanycases`: 100,000 long-named cases; on the pack
with the processor fix alone the run exits 1; with the spool and the old collect it is green with 0
cases reported), `ClasspathProcessorsTest`, `PackWorkerMainTest`,
`CaseSpoolTest`.

The self-host test on `01d87c1` (under the lock, two runs, load 11.2 → 6.1): cold 35.8 s / 35.7 s,
tree peak 2,273 / 2,080 MiB, no-op 0.33 s, body edit 0.43 / 0.40 s, ABI edit 10.2 / 10.1 s; a run
on the branch's first commits (load 10.4 → 7.7): cold 38.7 s, tree 1,992 MiB, ABI edit 11.6 s. Against
the last (cold 35.0 s, tree 2,024 MiB, ABI edit 10.4 s): level within the runs' spread, the tree peak
up to 249 MiB higher in one of three (**a loss not shown to be the branch's**: the self-host tree has
no processor on a classpath and no suite near the driver's size).

Bench rows that should move when the orchestrator re-runs tier 1: **cl-impact-ispackage** and
**j1-edit-ask-containsonce** on the Go jk (the facts are now type-checked and the build and test
run are green; the j1 task's check could become `jk test`); smoke-rename-field is on the smoke
fixture, not commons-lang, and should not move.

## Branch `sqlstatic`: the SQL harness's cost (2026-11-29, worker S4)

Linux amd64, 24 cores, 30 GiB, other workers running beside this one (load average 9–17 throughout).
"main" is 4fdd472.

**jkd binary** (release flags: `CGO_ENABLED=0 -trimpath -ldflags "-s -w -buildid="`):

| platform | main | sqlstatic | added |
|---|---|---|---|
| linux/amd64 | 52,867,196 | 55,722,108 | +2,854,912 (+5.4 %) |
| darwin/arm64 | 51,038,146 | 53,823,874 | +2,785,728 |
| windows/amd64 | 53,520,384 | 56,449,536 | +2,929,152 |

The design estimated about +2.1 MB, so this is **0.75 MB worse than the estimate**. By symbols:
wazero 1.11 MB, `packs/sql` 0.29 MB (the 159 KB xz module included), and the rest runtime tables.
The module is 1,211,392 bytes (159 KB xz), down from the design's 2.7 MB because only the JSON
parse and split are exported.

**First parse in a fresh process** (`TestMeasureFirstParse` under `/usr/bin/time`, three rounds,
load 11–15):

| | wall | peak RSS |
|---|---|---|
| cold (compiling the module) | 0.26–0.33 s | 115 MB |
| from wazero's cache (2.6 MB on disk) | 0.02–0.04 s | 27 MB |

The design measured 0.78 s / 310 MB cold and 0.30 s / 36 MB cached with its larger module.

**A large schema, statement by statement** (`TestCorpus`, GitLab's `db/structure.sql`, master on
2026-11-29, 2.9 MB). All 15,603 statements parse, the splitter equals libpg_query's, and static
mode builds 1,487 tables and 14,914 columns with nothing refused: 1.28 s parsing (82 µs a
statement), 2.8 s with the catalog, **peak RSS 152 MB**. pagila: 388 statements and 79 tables, none
refused. Smaq's corpus: 503 files and 1,066 statements, of which 1 is rejected (a syntax error);
3 statements are not followed (a DO block, CREATE TYPE … AS RANGE, since fixed, and the syntax error).

**jkd idle memory** (`jk code status --refresh` on a copy of the workspace, `/proc/<pid>/status`;
three pairs on `e2e/testdata/tiny` and one pair on `e2e/testdata/sqlschema`):

| workspace | when | main RssAnon / RssFile | sqlstatic RssAnon / RssFile |
|---|---|---|---|
| tiny (no SQL) | 10 s after the index | 122–124 MB / 24.0–24.2 MB | 122–124 MB / 25.7–25.9 MB |
| sqlschema | 10 s after the index | 123 MB / 24.0 MB | 122 MB / 25.9 MB |
| sqlschema | 135 s (the parser idled out) | 54.7 MB / 24.0 MB | 54.1 MB / 25.9 MB |

With no SQL, the heap costs nothing. The cost is **+1.7–1.9 MB of file-backed pages** (the larger
binary). Once the parser has idled out, a workspace with SQL holds no more than main does.

**Memory incident.** At 20:06 this worker was killed at its 12 GiB cap. The cause was the opt-in
corpus test, not the product: it converted the 2.9 MB file to a string once per statement and kept
a substring of each copy, about 46 GB live. Fixed (the file is converted once); the GitLab run now
peaks at 152 MB.

## Node front ends in Java builds (branch `nodefront`, worker S7, 2026-11-29)

The eight jk-examples scenarios the audit found blocked by Node, on the Go jk with the node pack
(`packs/node`, in jkd) against the Java-only jk 0.60.0, both on **the second quiet box** (7 CPUs, about 20
GiB; nothing else running but these series, under the box's `jkd-heavy.lock`). Private homes for
both. Each scenario was copied from `jk-examples@8e647d8` without `node_modules`, `target` or build
outputs; the Go jk's copy rewritten by `jk-manifest-rewrite` (this branch's), the Java-only jk's
after its own `jk update` (the scenarios' guard pins, 0.50.2, are gone from its repository). One
warm-up per tool filled the package stores, the npm cache and the installed Node (24.22.3 on the Go
jk, downloaded by it from nodejs.org and checked against `SHASUMS256.txt`), then three series of:
**cold** (a fresh copy, the daemon or engine stopped, the action cache and plan cache cleared;
packages, toolchains and npm's cache kept), **no-op** (again), **edit** (a comment appended to one
front-end source: `web/src/api.ts`, `src/main.ts`, `app/page.tsx`, …). Wall and peak are
`/var/tmp/s7/tools/meas` (summed RSS of every process tied to the private home, 50 ms samples:
client, jkd or engine, JVMs, npm and its children). hotel-reservations is built with `-S` on both
(the box has no Docker for its Testcontainers tests and no libglib for Playwright's Chromium).

| scenario | Java-only jk cold / no-op / edit | Go jk cold / no-op / edit | peak cold, Java-only / Go | load (1 min) |
|---|---|---|---|---|
| vite-react | 8.8–9.3 / 0.14–0.15 / 0.68–0.72 s | 7.9–8.9 / **2.9–3.4** / **3.3–3.8** s | 788–793 / 755–782 MiB | 3.2–3.6 |
| angular | 8.4–10.8 / 0.07–0.13 / 2.5–3.2 s | 7.6–9.4 / 0.04 / 2.4–2.7 s | 1,521–1,536 / 1,376–1,406 MiB | 4.5–4.9 |
| next-standalone | 13.8–16.9 / 0.08–0.12 / 3.1–3.6 s | 12.7–15.5 / 0.08–0.11 / **4.8–5.6** s | 1,735–1,747 / 1,380–1,595 MiB | 3.6–5.3 |
| sveltekit-node | 5.2–5.5 / 0.08 / 2.5–2.7 s | 4.2–4.8 / 0.01–0.02 / 2.4 s | 1,514–1,535 / 1,340–1,387 MiB | 5.0–5.8 |
| spring-boot-spa | 8.2–10.8 / 0.14–0.17 / 0.68–0.72 s | 7.1–7.6 / **2.4** / **2.8** s | 780–816 / 746–774 MiB | 3.7–5.2 |
| two-frontends | 16.8–21.3 / 0.14–0.15 / 0.67–0.78 s | 15.4–18.8 / **3.0–3.9** / **3.5–4.3** s | 1,672–1,929 / 1,851–1,886 MiB | 3.1–5.8 |
| vite-sidecar | **4.2–4.5** / 0.09 / 0.42–0.48 s | 4.7–5.2 / 0.05–0.06 / 0.33–0.42 s | 611–620 / 629–630 MiB | 5.3–5.9 |
| hotel-reservations (`-S`) | 24.0–38.8 / 0.21–0.26 / 3.8–4.1 s | 16.9–17.0 / 0.16–0.21 / 3.6–3.7 s | 1,816–1,868 / 1,647–1,682 MiB | 4.2–5.0 |

Before this branch (main, the same box, one run each): vite-react built in 13.0 s with `web`'s jar
holding no `static/` entry and "built without node", exit 0, and its no-op took 2.8 s; angular
"built" in 0.11 s, an empty jar, exit 0.

What the numbers say, losses first:

- **No-op of the three Spring Boot workspaces** (vite-react, spring-boot-spa, two-frontends): 2.4–3.9
  s against 0.14–0.17 s. Not the front end: no Node step runs (`npm`, the build and the tests are all
  cache hits); the app's Spring tests run again on every build ("test results not cached: its tests
  listed the environment's names"), as on main (2.8 s on vite-react before this branch). The
  Java-only jk caches them (it warns that Spring reads the whole environment). A Java-pack ticket.
- **A front-end edit under a Java member** (vite-react, spring-boot-spa, two-frontends): 2.8–4.3 s
  against 0.7 s. The front end's build reruns (as on the Java-only jk), and so do the consuming
  member's compile, jar and its (uncached) Spring tests: the static files are laid below its
  classes by its compile, so the jar, Spring Boot's jar, the tests and `jk run` all see them from one
  place. The compile's share is about 0.4–0.5 s over the no-op; the rest is the tests above. The
  Java-only jk re-jarred only `web`.
- **next-standalone edit**: 4.8–5.6 s against 3.1–3.6 s: the build output `.next` (74 MiB, its
  `cache/` included) is stored in the action cache after each build. Not separated further.
- **vite-sidecar cold**: 4.7–5.2 s against 4.2–4.5 s (a member split off, two plans).
- Otherwise level or better: cold 0.4–22 s faster (hotel's `-S` most), the Node-only no-ops at or
  under the Java-only jk's, peaks 30–360 MiB lower but for vite-sidecar (+10–20 MiB) and two-frontends
  (level within its spread).

Checked by hand on the same box: `jk run` serves vite-react's UI and `/api/hello`, spring-boot-spa's
and two-frontends' `app` (`-m app`) UI from `classpath:static`, two-frontends' storefront (`-m
storefront`) and next-standalone from the staged standalone server (its `/_next/static` chunks
answer 200; the Java-only jk's own command, `node .next/standalone/server.js` in place, answers
them 404), sveltekit-node's adapter-node server, vite-sidecar's API (its UI is Vite's, under `jk
dev`); angular says it builds static files and has no server, and exits 2, as the Java-only jk
refused (exit 64). A deleted `node_modules` reruns only `npm ci` (0.47 s on vite-sidecar's `web`), a
deleted `dist` is restored from the cache with no script run.

The self-host build (`TestSelfHostJavaTree`, under both locks) on the same box, this branch and main
(`git archive main` with main's assembled pack) alternating, two runs each (load 2.2–6.0; the box is
slower than the workstation, whose numbers above are not comparable): cold 58.0 / 63.4 s against main's 71.4 /
61.7 s; no-op 0.37 / 0.43 s against 0.41 / 0.37 s; body edit 0.53 / 0.56 s against 0.59 / 0.55 s; ABI
edit 14.3 / 18.8 s against 16.0 / 14.9 s; cold tree peak 2,179 / **2,408** MiB against 2,146 / 2,135 MiB.
Level within the runs' spread; the cold peak one run in two 260 MiB higher, **a loss not shown to be
the branch's** (jk's tree has no front end; the node pack plans nothing there). An earlier run during
another worker's load (load 145) passed with cold 112.8 s: not a measurement.

## The JVM tree, old against new (branch `jvmtree`, worker S6, 2026-11-29)

The owner's rule: for the same work the Go product uses no more JVM memory than the Java-only jk,
at peak and at rest. Measured with `e2e/jvmtree` (new): every process of one jk home's tree (its
environment names the home, or its parent is in the tree) sampled five times a second (once a
second while idle): role, launch line, lifetime, RSS, and for a JVM its heap committed and used
from HotSpot's own counters (hsperfdata, nothing attached). `TestJVMTree` (`JK_E2E_JVMTREE=jkd|old`,
`JK_JVMTREE_CASE=self|cl`) runs the same steps on both systems and keeps every sample file and a
report per step. The Java-only jk is the 0.60.0 that `packs/java/build-home.sh` pins, in a **fresh
home per run** copied from that template (its store and AOT caches; no action cache, test ledger,
learned heaps or walls; a home kept across runs replayed the run before's test classes: those runs
are not counted). jkd's home is fresh per run as always. Figures are the JVMs' RSS summed (MiB);
`jk`, `jkd` and helpers are beside them in the reports. The workstation (24 cores, 30 GiB), other workers'
unlocked work beside these (1-minute load per row in the reports: 0.2–7.6 for every row here, 22–25
for one split commons-lang cold build). Single runs unless the cell lists several.

**Who is in the tree.**

| | Java-only jk 0.60.0 | jkd before (main) | jkd after (this branch) |
|---|---|---|---|
| client | `jk` (native, 40–64 MiB) + `systemd-inhibit` | `jk` (Go, 14–17 MiB) | same |
| daemon | the engine: Serial, `-Xmx486m`, free ratios 10/25, `-XX:-ShrinkHeapInSteps`, native trim 30 s, compact headers, `CICompilerCount=4`, `-Xss512k`, AOT cache; lives until stopped | `jkd` (Go, 38–70 MiB; 123 MiB right after collecting 96k cases) | same |
| planner | in the engine | pack host: Serial, `-Xmx192m -Xmn48m`, free ratios 10/30, native trim 5 s; 10 min idle-out; 127–161 MiB | **`jk-java`** (the host, named in `jk status` and jkd's log): plans, compiles and drives tests in one JVM, launched as the compiler (below), sized as the `javac` worker was; 10 min idle-out |
| compiler | `compiler (pull)`: G1, `MaxRAMPercentage=68` (heap max 9.5–19 GiB), periodic GC 30 s, `MaxHeapFreeRatio=30`, AOT cache; 10 min linger | `worker javac`: G1, `MaxRAM` 5.3 GiB (1 GiB + 192 MiB × 23 slots) × 70 %, compact headers, 8/2 GC threads, periodic GC 30 s, `MaxHeapFreeRatio=30`; 10 min | in `jk-java` |
| test driver | threads of the engine | `worker junit`: Serial, `MaxRAM` 376 MiB × 60 %; 2 min; 66–119 MiB | threads of `jk-java` |
| test JVMs | per suite: a listing JVM, pull JVMs; on the member's JDK (commons-lang: **17**); `-ea -Duser.language=en -Duser.country=US -Duser.timezone=UTC`, the suite's `-Xmx1G`, an env-probe agent, JFR; jk's own suites `-Xms64m -Xmx320m…2048m -XX:SoftMaxHeapSize=…` | the same split, on the compiler's JDK when the member's is older (commons-lang: **25**); `-ea`, the suite's `-Xmx1G` or 384 MiB, JFR, `OnOutOfMemoryError`; no locale or time-zone pin | unchanged flags; how many changed (below) |

**jk's own tree** (`packs/java/jvm`, 43 modules): a cold `build -S`, the five minutes after it, then
`test -X -m shared/wire,server/guard,plugins/java-compiler` (their test compiles and run), the minute
after. The old jk's test-three figures are from its three fresh-home runs; its first two cold builds ran
before the template home was copied per run (the second and third with `-r`: no action cache), so
they count for the build rows.

| | Java-only jk | jkd main | jkd split, this branch's code | jkd `jk-java` |
|---|---|---|---|---|
| cold build: JVMs' peak; wall | 3,305 / 3,073 / 2,510 / 3,321 / 2,955; 38.5 / 31.5 / 32.4 / 37.7 / 37.8 s | 2,062; 37.0 s | 2,082; 34.8 s | **1,907**; 35.3 s |
| a minute after the build | 870 / 845 / 774 / 855 / 876 | 949 | 943 | **843** |
| five minutes after | 844 / 822 / 802 / 831 / 398 (its compiler gone) | 949 | 928 | **831** |
| test of three members: JVMs' peak; wall | 4,162 / 3,972 / 3,593; 18.8 / 18.3 / 20.9 s | 3,564; 9.6 s | 2,847; 11.5 s | **2,722**; 11.8 s |
| a minute after the test | 1,011 / 1,001 / 848 | 766 | 748 | **606** |

**commons-lang 3.21.0** (as the last section set it up): a cold `build -S`, the minute after, the full
`test`, the minute after, then `-r test` on a cold daemon (planned from the walls the first run
recorded). Old: two fresh-home runs for the test rows (the first also built from its import's cache,
so its build rows are not counted).

| | Java-only jk | jkd main | jkd split, this branch | jkd `jk-java` |
|---|---|---|---|---|
| cold build: JVMs' peak; wall | 1,422; 8.1 s | 649; 7.3 s | 645; 6.4 s | **517**; 6.5 s |
| a minute after the build | 432 | 365 | 372 | **252** |
| test: JVMs' peak; wall | 2,762 / 2,734; 89.1 / 89.4 s | 3,483; 89.3 s | 2,483; 96.0 s | **2,248**; 96.6 s |
| a minute after the test | 507 / 513 | 465 | 460 | **270** |
| `-r test`, cold daemon: JVMs' peak; wall | 2,841 / 3,025; 91.2 / 91.3 s | 3,898; 90.8 s | 2,097; 91.0 s | **2,402**; 96.3 s |
| test JVMs at once (pull) | 2 | 6, then 4 | 2 | 2 |

At the commons-lang peaks the test JVMs are 2.0–3.4 GiB of it and their size at the peak instant
moves ±400 MiB between runs (the slow class's JVM is 1.5–1.7 GiB); what jk adds beside them is the
engine and compiler, 780 MiB, against main's pack host, javac worker and driver, 468 MiB, and
`jk-java`'s 256–293 MiB.

**Every gap, one line each** (old against main):
- *More test JVMs* (commons-lang's 1 GiB heaps): the pack's cold rule forked `min(cores/4,
  classes/40)` = 6 where jk's launcher forks 2 until walls are recorded; then the recorded walls (209 s
  of class walls that ran in 2 JVMs within 90 s: they overlap) asked `ceil(sum/max)` = 3–4 where the
  old asked 2. **Fixed**: at most 2 cold (`TestJvms.COLD_MAX_JVMS`); a run that took no longer than
  its slowest class and a quarter records no more JVMs than it ran in (`TestJvms.splitAfter`).
- *Processes the old tree did not have*: the pack host (127–161 MiB) and the `junit` driver
  (66–119 MiB). **Fixed**: one JVM, `jk-java` (`servedBy: "host"` by default; a host whose memory spec
  has `perSlotBytes` is sized as that pool's worker, `internal/pack` `hostMemory`).
- *Headroom kept during a test run*: the idle trim never reaches a pool kept busy by a test run, and
  test compiles run just before the suites fork. **Fixed** in `jk-java`: before a test run forks its
  JVMs with no compile in flight, what `worker/trim` does (`settleBeforeTestJvms`, at most every 10 s).
  Not when another member's test compile is still in flight: the test-three peak is `jk-java` at
  2.2 GiB (heap 1.5 GiB committed) compiling while the first suites start.
- *Resident after a build*: the old compiler keeps 651 MiB RSS on 104/62 MiB of heap, the engine
  194 on 34/17; `jk-java` keeps 843 on 466/321. Its live heap after a build is 323 MiB, after a test
  run 133–144 MiB (a class histogram after a full collection: 137 MiB, javac trees, zip indexes):
  some 180 MiB a build leaves referenced. **Not found**: a ticket.
- *Heap caps and collectors*: the old engine Serial at 486 MiB against the pack host's 192 MiB; the
  old compiler G1 at 68 % of RAM against the worker's 70 % of 5.3 GiB; the same free ratios. Not a
  cause of any gap measured here. An earlier `jk-java` launch with only the host's 1 GiB default
  capped its heap at 718 MiB (670 committed at the cold build's peak, 1,220 MiB RSS): too close to
  the edge; now sized as the worker.
- *Lifetimes*: the old engine never exits, its compiler lingers 10 minutes; the pack host and javac
  worker 10 minutes, the driver 2: none of them outlived its use in these runs beyond what the old's
  did.
- *Test JVMs' flags*: two differences, neither a memory one. The pack runs a `java = 17` project's
  tests on JDK 25 (the planner's rule: the compiler's JDK when the member's is older), the old on 17;
  and the old pins `-Duser.language=en -Duser.country=US -Duser.timezone=UTC`, the pack does not.
  The first is the likely reason the pack's runs see more locales (95,954 cases against 85,502: FastDateParserTest's
  locale walk) and likely the 5–7 s of wall; both are tickets (test semantics, not this branch's).

**Targets**: commons-lang full test at or under 2.7 GiB: **met** (2,248 warm, 2,402 cold daemon). Cold
build peak at or under the old: **met** on both trees. jk's tree a minute after a build at or under
178 MiB: **not met**, 843 MiB, and the Java-only jk itself holds 774–876 there (the 178 MiB is its
Scala member's figure); under the old's median (855), and the 180 MiB above is the ticket. Wall: **level or
better** on jk's tree (cold 35.3 against the old's median 37.7 s; test three members 11.8 against
18.8 s; `TestSelfHostJavaTree` below), **loses** on commons-lang's test (96 against 89–91 s, in the
split as well: 91–96 s; the JDK and its locales, above).

**The gate**: `e2e/perf-budgets.toml` holds every `jvmtree.*` memory figure to the old jk's
(`reference`, the median of its runs, the lower of two) with `tolerance = 0.10`, the old's own spread
between runs; `perfgate` fails above it (`TestJudgeTolerance`), and `TestJVMTree` fails itself
(`jvmTreeGate`). Held to main's figures it fails four rows (a minute and five minutes after jk's
tree's build, 949 against 855 and 822; commons-lang's test, 3,483 and 3,898 against 2,734 and
2,841); to the split with this branch's other changes, two (943, 928); to `jk-java`'s, none (the
five-minute figure, 831 against 822, is a loss within the tolerance).

**`TestSelfHostJavaTree`, `jk-java` against the split** (this branch's code both, the split launched
through a `pack.json` variant with `JK_PACK_JAVA_ONE_HOST=0`; alternating, under the self-host lock):

| run | shape | load | cold: wall; tree peak | no-op | body edit | ABI edit: wall; tree peak |
|---|---|---|---|---|---|---|
| 1 | `jk-java` | 3.6 | 35.3 s; 1,966 MiB | 0.31 s | 1.29 s | 12.6 s; 1,199 MiB |
| 2 | split | 4.4 | 36.3 s; 1,938 MiB | 0.33 s | 0.45 s | 10.5 s; 1,303 MiB |
| 3 | `jk-java` | 4.9 | 35.6 s; 2,035 MiB | 0.33 s | 1.35 s | 12.6 s; 1,156 MiB |
| 4 | split | 5.2 | 35.2 s; 2,161 MiB | 0.33 s | 0.39 s | 10.1 s; 1,516 MiB |

Cold and no-op level; **the edits lose** in this test: it forces the host's idle-out to 15 s before
them (to measure the no-op after an idle-out, still 0.2–0.3 s from the plan cache, no JVM), which in
the split took only the planner while the `javac` worker stayed warm for its 10 minutes; `jk-java` is
the compiler, so the body edit starts a fresh JVM (1.3 s, against the Java-only jk's 2.7–2.9 s after
15 idle minutes) and the ABI edit after it runs on a JIT not yet warm. With the production idle-outs
(10 minutes for the host and the `javac` pool alike) both shapes restart the same. The same test with
the host kept warm (`JK_E2E_SELFHOST_KEEP_HOST=1`, new):

| run | shape | load (1 / 5 min) | cold: wall; tree peak | no-op | body edit | ABI edit: wall; tree peak |
|---|---|---|---|---|---|---|
| 1 | `jk-java` | 5.2 / 12.9 | 73.2 s; 1,798 MiB | 0.24 s | 0.81 s | 29.2 s; 1,344 MiB |
| 2 | split | 5.3 / 10.4 | 34.9 s; 2,033 MiB | 0.33 s | 0.44 s | 10.2 s; 1,461 MiB |
| 3 | `jk-java` | 5.7 / 9.8 | 35.1 s; 1,937 MiB | 0.34 s | 0.45 s | 10.2 s; 1,521 MiB |
| 4 | split | 5.2 / 9.1 | 36.4 s; 2,005 MiB | 0.32 s | 0.45 s | 9.7 s; 1,332 MiB |
| 5 | `jk-java` | 15.9 / 16.5 | 35.1 s; 1,986 MiB | 0.33 s | 0.44 s | 10.2 s; 1,537 MiB |

Run 1 was starved as a whole (its cold build 2.1 times the others', the 5-minute load 12.9 as another
worker's run ended); runs 3 and 5 are level with the split on every step, and with this file's last
self-host figures (cold 35.0 s, tree 2,024 MiB, ABI edit 10.4 s). So the warm edit loop is level; the
loss is only after the forced 15 s idle-out, where `jk-java` restarts as the compiler.

Tests: `e2e/jvmtree` (`TestParsePerf`, `TestRole`, `TestArgfileArgs`, `TestSummarize`),
`e2e/perfgate` `TestJudgeTolerance`, `internal/pack` `TestHostMemory`, `TestHostProcessName`,
`packs/java` `TestJavaHostLaunchIsTheCompilers`, `TestJvmsTest` (the cold split,
`aRunBoundByItsSlowestClassKeepsItsJvmCount`), `PackWorkerMainTest`
(`jkJavaServesTheCompilerAndTestPoolsInItsOwnJvm`); `TestJVMTree` is the measurement and the gate.

## Branch `guardlock`: the starter guard packs read jkd's lock (2026-11-29, worker S2)

One heavy run on the machine at a time (`/var/tmp/jkd-heavy.lock`, and the self-host lock for the
tree builds); one run each, the 1-minute load beside it.

- `TestSelfHostJavaTree` (load 16.7 → 8.1): cold 37.4 s, tree peak 2,105 MiB (javac 1,864, host
  226, jkd 72); no-op 0.33 s; after the idle-out 0.21 s; body edit 0.39 s; ABI edit (42 compiles)
  10.4 s, 1,280 MiB; jkd 63–77 MiB. Against the last entry's 36.3 s and 2,261 MiB: **1.1 s slower
  cold** in one run (the `safety` runs spread 35.7–36.8 s), 156 MiB less at peak; the edits level
  (0.39 against 0.42 s, 10.4 against 10.2 s).
  The self-host build ran at `0690b80`; what came after it touches no build path (the shipped
  pack's jar writer and the guard's lock read).
- `TestJavaNewEveryTemplate` (`JK_E2E_TEMPLATES_SEED=all`, offline, now judging `jk guard`): 13 of
  13 pass new, test, build, run and guard, no request sent: 430 s at `0690b80` (load 8.1 → 2.1),
  428 s at the final code (load 17.0 → 0.9); each guard 0.1–0.5 s (library 5 rules, spring 7,
  spring and monorepo 14 over 3 members).
- `TestJavaDayOneExamples`, the 10 scenarios that failed on guard: 9 offline in 502–504 s (load
  0.9 → 3.1) and `openapi` with Central in 78–83 s; `jk guard` passes in all 10, 0.1–1.2 s.
- `go test ./e2e ./packs/java/...`: pass at `0690b80`, e2e 209 s, packs/java 128 s (load 31 → 17);
  pass at the final code (`37f14e2`), e2e 210 s, packs/java 122 s (load 7.0 → 15.7).
  `scripts/ci/checks.sh`: pass at `0690b80` and at the final code.
- `jk guard` over `packs/java/jvm` with the pinned Java jk: clean (7 checks); two `jk build -S`
  leave `git status` empty.

## A fresh home: the library registry on demand, and files no build compiles (branch `freshhome`, worker S5, 2026-11-29/30)

commons-lang 3.21.0 (`155db038d`) from **empty private homes** under `/var/tmp/s5` (no store, no
Maven repository, no JDK 17: jkd downloaded it; a JDK 25 on `PATH` for the pack host, as a user has
one), packages from Maven Central, the workstation with other workers' runs beside these (load per row).
Peak: the sum of the resident sets of jkd's process tree and every process naming the home,
sampled every 0.5 s (S1's measure). One run each unless two are shown: no row is evidence of a gain.

**Before** (main's pack, `eeef62a`), the bench's manifest (the Java-only jk 0.60.0's import,
rewritten; `easymock = "5.6.0"`, `commons-text = "1.15.0"`): `jk build` refused in 0.36 s (load 2.2),
`test-dependencies.easymock: unknown library 'easymock'; write it as "group:artifact:1.2.3"`. S1 had
seeded the store with the Java-only jk's registry file to get past it.

| commons-lang 3.21.0, this branch | wall | peak | load (1 min) | result |
|---|---|---|---|---|
| the bench's manifest, empty home: `jk build` (cold daemon, every package and the JDK fetched) | 106.7 s | 3.58 GiB | 12.7 | green; the registry fetched once through jkd into `<store>/libs.global.toml` (82 KB) |
| the same home: `jk -r test`, cold daemon, run 1 / 2 | 94.8 s / 95.9 s | 3.95 / 4.10 GiB | 7.1 / 6.4 | green, 17 skipped |
| Go `jk import pom.xml`, empty home | 1.0 s | — | 1.1 | writes full coordinates (`easymock = "org.easymock:easymock:5.6.0"`): the registry is not needed |
| that import (without `[java.lint]`, `javadoc = false`, as the bench's harness): `jk build`, cold | 93.9 s | not measured | 1.5 | green |
| the same: `jk -r test`, cold daemon | 90.5 s | not measured | 5.5 | green, 17 skipped |
| `jk new hello`, then `jk test`, empty home | 0.7 s, 5.2 s | not measured | 4.9 | green; the template names only the bundled catalog's libraries |

The "not measured" peaks: those runs' sampler counted only processes naming the home, not the
test JVMs; the bench-manifest rows count jkd's whole tree. Against S1's last (`jk -r test` 90.0 /
90.2 s, 4.0 / 4.0 GiB at load 6.6 / 4.2): 4.8–5.7 s slower at a higher load, peak level; **not
separated from the load, so a possible loss**: nothing in this branch runs during a test.

**The graph answer** (the bench's home, after `jk test`), before (S1's table) and after:

| question | before | after |
|---|---|---|
| `usages CharSequenceUtils.indexOf` | 12 sites, all verified; "Not complete: 2 of 629 files have only syntactic facts" | **Complete**: 12 sites in 3 files, all verified, 10 holders (8 main, 2 tests); names the 2 files no build compiles |
| `usages -t MemberUtils.isPackage` | 133 callers type-checked (89 in tests), 2 of 629 files syntactic, not complete | **Complete**: 133 callers in 14 files (44 main, 89 tests), the same 2 files named |

The two files are `src/test/resources/org/apache/commons/lang3/reflect/testbed9/*.java`: the pack
now names each member's source roots (`member/read`'s `sourceRoots`), and a code file outside them
is graded as one no build compiles (`coverage.noBuild`): read by a parser, named, final, and no
background compile is started for it.

Tests: `e2e/TestJavaLibraryRegistryFromAnEmptyHome` (a loopback registry through
`JK_LIBRARIES_DIST_MIRROR`, the seed's registry removed: offline refused naming the file, its URL
and "jk is offline", nothing asked; online one GET, green; a restart and a typo ask nothing more;
2.9 s), `e2e/TestJavaResourceSourcesNoBuildCompiles` (a `.java` under `src/test/resources`: complete,
named, no background compile; 2.7 s), `graphsvc.TestNoBuildFiles` (roots named or not, a root
outside the workspace, a later daemon not told the roots), `pack.TestOfflineAndFetchReachTheResolvingPack`
(`member/read` carries the job's offline), `LibraryRegistryTest` (pack host: 88 tests green, 65 s).

**jk's own tree** (`e289255`, under both locks, one run each). `TestJavaTestsExactCost` (load 7.2 →
6.0): the answer to `usages Hashing.sha256Hex(Path)` now ends **exact and complete** (it stayed
"mixed" on `graphlean` for the 210 files no build compiles; jkd no longer logs any). Exact after 46 s
(was 46), the question's 16 members compiled in 32.3 s, all 43 in 36.3 s; build -S beside it 0.4 s.
Tree peak 2,975 MiB against `graphlean`'s 2,494 (cold build 2,158): **a loss in one run, not
shown to be the branch's** (nothing here runs in the compile; the peak is javac's 2,523 MiB in two
JVMs and jkd's 563 MiB with its parse helper). Self-host (`TestSelfHostJavaTree`, load 13.3 →
8.9): cold 36.4 s, tree 2,064 MiB, no-op 0.33 s, body edit 0.41 s, ABI edit 9.9 s; against the last
(35.8 / 35.7 s, 2,273 / 2,080 MiB, 0.33 s, 0.43 / 0.40 s, 10.2 / 10.1 s): level.

## Real projects scoreboard (branch `scoreboard`, worker S9, 2026-11-29/30)

`docs/scoreboard.md` (`TestRealProjects`): 18 pinned open-source projects on the Go jk, their own
tool and the Java-only jk 0.60.0, fresh homes, on the quiet box (7 CPUs by cgroup over 20 shown,
about 20 GiB), one run per cell; another worker ran on the same box (its heavy lock was on another
mount, so the shared lock did not serialize us).

**jkd's slots from `GOMAXPROCS` (the cgroup's 7) instead of `NumCPU` (20)**, alternating builds of
jkd without and with it, two rounds: caddy's `jk test --continue` 85.1/90.4 s → 43.7/49.2 s, peak
12.0/11.3 → 5.0/5.0 GiB; helm's 132.5/114.6 → 88.0/75.4 s, 13.1/12.2 → 6.9/6.8 GiB; the builds
level. Still behind `go test ./...` (caddy 20.7–33.0 s, 2.6–3.0 GiB; helm 43.6–46.3 s, 3.9–4.1 GiB).

**Self-host** (`TestSelfHostJavaTree`, under both locks), `main@e9ca266` with its own pack against
this branch with its pack, alternating, three runs each, the box at load 3.8–5.9:

| | main: cold | branch: cold | main: tree peak | branch: tree peak | main: no-op / body / ABI edit | branch: no-op / body / ABI edit |
|---|---|---|---|---|---|---|
| run 1 | 62.8 s | 56.4 s | 2,497 MiB | 1,491 MiB | 0.39 / 0.53 / 15.0 s | 0.41 / 0.52 / 13.6 s |
| run 2 | 67.4 s | 71.6 s | 2,050 MiB | 1,417 MiB | 0.52 / 0.53 / 16.2 s | 0.67 / 0.75 / 18.9 s |
| run 3 | 67.3 s | 87.8 s | 1,889 MiB | 1,416 MiB | 0.38 / 0.55 / 16.9 s | 0.45 / 0.61 / 17.9 s |

The tree's peak is 25–40% lower on the branch (fewer actions at once on 7 CPUs). **Loss, likely**:
the cold build's median is 4.3 s worse (71.6 against 67.3 s) with a wider spread, the ABI edit's
1.7 s, the no-op's 0.07 s; the box's P- and E-cores make one run twice as slow as the next, so this
is not settled, and the workstation (no CPU quota: `GOMAXPROCS` = `NumCPU`) is not affected by the change.
These numbers are not comparable to the workstation rows above (other hardware: main's own cold here is
63–67 s against 35.8 s there).

## Import fixes (branch `importfix`, worker S12, 2026-11-30)

**Self-host** (`TestSelfHostJavaTree`, under both locks on the quiet box), `main@cc87681` with its
own pack against this branch with its pack, alternating, two runs each, load 3.0–5.0 (another
worker's runs held off by agreement):

| | cold | tree peak | no-op | body edit | ABI edit |
|---|---|---|---|---|---|
| main, run 1 | 56.3 s | 1,322 MiB | 0.38 s | 1.87 s | 17.8 s |
| branch, run 1 | 54.6 s | 1,266 MiB | 0.39 s | 1.84 s | 18.0 s |
| main, run 2 | 54.6 s | 1,443 MiB | 0.39 s | 1.86 s | 18.1 s |
| branch, run 2 | 53.4 s | 1,221 MiB | 0.40 s | 1.88 s | 17.7 s |

Level with main (the branch adds a `java:source-templates` action only where a member declares
templates, and an `-api-version` only for Kotlin below the floor; the tree declares neither). Not
comparable with the scoreboard section's table above: body edits there were 0.52–0.75 s, 1.86 s
here for main too.

**Scoreboard rows** (`docs/scoreboard.md`, fixes 6 to 11): jackson-core green (test 20.7 s, 0.9
GiB against Maven's 29.6 s, 1.9 GiB), spring-petclinic green as imported (11.3 s, 0.9 GiB), gson,
hoplite and commons-io build as imported; one run each.

## Branch `testparity`: the test JDK, Spring's no-op, guard's failed format pass (2026-11-30, worker S11)

The workstation (24 cores, 30 GiB), every run under `/var/tmp/jkd-heavy.lock` (one heavy run on the machine
at a time), the 1-minute load beside each. Three systems, alternating: **branch** (this branch's
pack and binaries), **base** (`69869d6`, this branch's base, from `git archive` with its own
assembled pack: the "before" on the same box and hour), **old** (the Java-only jk 0.60.0 that
`packs/java/build-home.sh` pins, a fresh home per run copied from that template). Old's template home
got the owner's `libs.global.toml` (read, copied): without it its `jk sync` refuses commons-lang's
`easymock = "5.6.0"` (its first run failed so and is not counted).

**commons-lang 3.21.0 (`java = 17`), `TestJVMTree` `cl`** (the tree S1 set up; `JK_JVMTREE_JDKS`
new: jkd's private user home gets `~/.jdks/temurin-17.0.20.1`, as the old jk's home holds its 17;
without it jkd's e2e home sees only PATH's JDK 25 and a soft `java = 17` binds that). JVMs' peak
in MiB.

| | test: wall; JVMs' peak | test on a cold daemon: wall; JVMs' peak | cases | test JVMs on | load (1 min) |
|---|---|---|---|---|---|
| branch, run 1 / 2 / 3 / 4 | 89.6 / 89.0 / 89.3 / 89.4 s; 2,446 / 2,671 / 2,413 / 2,458 | 90.8 / 90.5 / 90.7 / 90.6 s; 2,263 / 2,172 / 2,131 / 2,150 | 85,502 | JDK 17, pinned | 0.9–2.0 |
| base, run 1 / 2 | 95.6 / 89.5 s; 2,230 / 2,374 | 91.8 / 96.6 s; 1,990 / 2,365 | 95,954 | JDK 25 | 2.3–4.7 |
| old, run 2 / 3 / 4 | 88.4 / 89.0 / 88.9 s; 2,851 / 2,861 / 2,877 | 91.0 / 91.3 / 91.2 s; 2,954 / 3,081 / 2,970 | (85,502, S1) | JDK 17, pinned | 1.1–3.3 |

- **Cases: the old jk's count.** The branch runs 85,502 cases in every run (the count S1 and S6
  recorded for the Java-only jk; this harness's old output prints no count), on
  `temurin-17.0.20.1/bin/java` with `-Duser.language=en -Duser.country=US -Duser.timezone=UTC`
  (the sampler's launch lines); base runs 95,954 on JDK 25 with no pin.
- **Wall**: the test on a cold daemon is **met** (90.5–90.8 against the old's 91.0–91.3 s);
  the warm test **loses by 0.3–0.5 s** (89.0–89.6 against 88.4–89.0 s, medians 89.35 and 88.9: four
  runs and three, the spreads touching at 89.0). Base's 95.6 s first run is the loss S6 recorded;
  its second, 89.5 s, says the JDK was not all of it; the branch's slowest class is
  `LockingVisitorsTest` at 78 s of the 89; the rest of the gap was not separated.
- **Memory**: under the old jk's at every peak (test 2,413–2,671 against 2,851–2,877 MiB; cold daemon
  2,131–2,263 against 2,954–3,081) and inside the `jvmtree.cl.*` budgets (the gate passed in every
  run), but **up 40–300 MiB on base's** (2,230–2,374 / 1,990–2,365): the JDK 17 test JVMs
  running the old's case set hold more at the peak instant; not separated further.

**Spring Boot workspaces with a front end, `TestSpringNoop`** (new: `jk-examples@8e647d8`
`03-fullstack`, each a fresh copy and home; a cold build, a second build, three no-ops, then a
front-end edit that changes the bundle: a `console.log` appended to `web/src/api.ts`, or to
`storefront/app/page.tsx`). Two runs per system, alternating; load 1.3–4.3.

| scenario | branch: cold / no-ops / edit | base: cold / no-ops / edit | old: cold / no-ops / edit |
|---|---|---|---|
| vite-react | 6.7, 6.6 / **0.02–0.04** / 2.49, 2.53 s | 6.4, 6.5 / 2.05–2.08 / 2.50, 2.54 s | 8.2, 8.3 / 0.11–0.12 / 0.60, 0.64 s |
| spring-boot-spa | 6.1, 5.8 / **0.03–0.05** / 2.00, 2.07 s | 5.9, 5.7 / 1.59–1.62 / 2.01, 2.03 s | 7.6, 7.7 / 0.11–0.12 / 0.62, 0.54 s |
| two-frontends | 10.2, 10.2 / **0.05–0.10** / 3.72, 3.72 s | 11.2, 10.3 / 2.04–2.11 / 4.05, 4.05 s | 9.9, 9.6 / 0.12–0.13 / 2.47, 2.47 s |

- **No-op: met**, at or under the old jk's on all three (0.02–0.10 against 0.11–0.13 s); base reran
  the app's Spring tests on every no-op ("its tests listed the environment's names"). Now such a
  suite is keyed, as jk's engine keys it, on the names the caller's shell holds plus the values it
  read; the runner's `System.getenv()` view records a value read through the map (it handed out the
  raw map when no broker delivers, which is always under the pack, so those reads went unrecorded).
  `TestListingTestsAreCachedOnTheNamesAndTheValuesRead`: a variable the suite never read changing
  its value replays the result, the one it read changing reruns it (and fails it), a variable newly
  set reruns it.
- **Front-end edit: a loss**, 2.0–3.7 s against 0.5–2.5 s, unchanged from base: the static files
  land in the app's classes, so its compile, jar and Spring tests run again (the app step 2.1 s of
  vite-react's 2.5). The old jk rebuilds `web` alone ("Built 1 module", 0.56 s): its app takes
  web's resource jar as a dependency, and nothing of the app ran again (which of its keys kept the
  app's tests, its class cones or the jar's classes alone, was not checked). A resource step for the
  static files (JK-1RNTQ) would save the compile (about 0.4 s), not the tests, whose classpath holds
  the files: not done here; a ticket below.
- Cold: the branch 0.5–1.9 s faster on vite-react and spring-boot-spa, 0.3–0.6 s slower on
  two-frontends (one series each way).

**`jk guard` after a failed format pass**: offline with the formatters' jars not in the store,
`TestJavaGuardOfflineFormatFails` (`langmixed` with `[format] enforce = true`): the format step
fails saying why, the rules run, `jk guard` exits 1 (it exited 0 before, as the ticket found and
as the Java-only jk's `GuardFormat` does: it counts the pass's errors and goes on; base not rerun
here). `TestAFailedFormatPassFailsTheVerb` covers rewrite and CI
(a failed check still stops the guard before its rules).

**Suites.** `go test ./e2e ./packs/java/...`: pass (e2e 219 s, packs/java 123 s, load 9.6 → 11.8);
the first run failed `TestJavaNew`, whose offline `jk guard` now fails on the format pass the
machine's stores cannot feed (google-java-format 1.34.1 is in none): offline, `TestJavaNew`,
`TestJavaNewEveryTemplate` and `TestJavaDayOneExamples` turn `[format] enforce` off and say so
(`noFormatFirstOffline`). `scripts/ci/checks.sh`: pass (190 s; pwsh did not start, `install.ps1` not
parsed), at the commit before that e2e-only change. `jk guard` over `packs/java/jvm` with the pinned
Java jk: clean (48 checks, after recording `KeyContract`'s SUITE token); two `jk build -S` leave
`git status` empty; `jk test -X` of `server/pack-host` (93) and `plugins/test-runner` (135) green.
The self-host build was not rerun: nothing here is on its path (tests, test keys, guard).

## The Java pack's test run: a JVM per class, a hung test cut, multi-release jars (branch `testrun`, worker S13, 2026-11-30)

All on the second quiet box (7 CPUs, about 20 GiB, P- and E-cores), one heavy run at a time once worker
S12's runs there had ended (the box's `flock` files are not shared between the two workers'
sandboxes; we agreed to wait on each other's processes instead). One-minute load in brackets.

**commons-io 2.22.0 at `java = 8`** (set by hand; `jk test --continue` from a home that had built it):

| | wall | passed / failed / skipped |
|---|---|---|
| before (`main` pack) | hung: `TailerTest.testLongFile` spun 8+ min, old gen 98.75 %, killed by hand | — |
| one JVM per class, one at a time | 315 s (3.4) | 6272 / 0 / 29 |
| one JVM per class, half the cores at once (`TestJvms.perClass`: 3) | 156 s (4.6) | 6272 / 0 / 29 |
| Maven (S9's row, the quiet box) | 328.0 s | 6274 / 0 / 26 |

**Self-host** (`TestSelfHostJavaTree`, under the self-host lock), `main@cc87681` with its own pack
against this branch with its pack, alternating, two runs each (load 2.5–4.8):

| | cold | tree peak | no-op | body edit | ABI edit |
|---|---|---|---|---|---|
| main 1 | 54.7 s | 1,346 MiB | 0.366 s | 1.81 s | 17.7 s |
| branch 1 | 55.0 s | 1,268 MiB | 0.402 s | 1.82 s | 17.5 s |
| main 2 | 55.5 s | 1,263 MiB | 0.386 s | 1.83 s | 17.7 s |
| branch 2 | 54.3 s | 1,230 MiB | 0.403 s | 1.81 s | 17.5 s |

Level within the noise, but the warm no-op is 0.02–0.04 s slower on the branch in both rounds
(**a loss, small and unexplained**: the plan is the same 130 actions from the plan cache; the main
compile's key now carries an absent `versions` value, and each test JVM gets a watch thread,
neither of which a no-op runs). Not comparable with S9's the quiet box rows (other box).

## Branch `leaseslearn`: leases that learn (2026-11-30, worker S10, JK-A0T07)

`docs/design/leases.md`. Every pair below is the same branch with `JK_MEMORY_LEARN=0` (before:
every lease reserves what was declared, as on `main`) against learning on (after), each after a
*teaching* pass (`JK_RTB_TEACH=1`: a cold build and the whole test suite once, unmeasured, then the
daemon stopped and the action cache dropped; the journal's memory file is all that is kept). A
single run each, the workstation, other workers' runs beside them (load beside each). Reserved: the bytes
the ledger set aside (`Demand.Bytes` summed); resident: the leased processes' sampled resident sets;
both from jkd's own trace (`JK_LEASE_TRACE`, every 0.5 s; MiB, peak / mean over the command).
Tree peak: every process of the home, as the runtime-hosts bench samples it.

**jk's own Java tree** (`TestRuntimeHostsJkd`, `JK_RTB_UNTIL=tests`), the budget this group's
memory cap gives (10 GiB, overbooking on). The teaching pass's reset kept the outputs and the
compilers' incremental state in this pair, so its builds are not cold (the fix is in; the cold pair
is the next table):

| jk tree, 10 GiB | before (load 16.2) | after (load 19.3) |
|---|---|---|
| whole test suite: wall; tree peak | 74.5 s; 4,170 MiB | 72.3 s; 4,506 MiB |
| test suite: reserved, peak / mean | 16,664 / 6,708 | **10,157** / 7,766 |
| test suite: resident, peak / mean | 3,913 / 2,747 | 4,307 / 3,001 |
| test suite: leases waiting at most | 7 | **3** |
| incremental build: reserved peak; resident peak | 10,304; 1,070 | **6,329**; 967 |

The same at 10 GiB with the builds cold (the reset fixed; session 2):

| jk tree, 10 GiB, cold | before (load 17.2) | after (load 21.0) |
|---|---|---|
| cold build: wall; tree peak | 48.1 s; 2,363 MiB | 40.8 s; 2,459 MiB |
| cold build: reserved; resident peak | 10,304; 2,190 | **6,779**; 2,396 |
| body edit / ABI edit | 0.5 / 10.8 s | 0.5 / 10.0 s |
| whole test suite: wall; tree peak | 91.1 s; 5,316 MiB | 91.9 s; **5,742 MiB** |
| test suite: reserved, peak / mean | 15,032 / 8,031 | **11,133** / 8,751 |
| test suite: resident, peak / mean | 5,137 / 3,253 | 5,143 / 3,529 |
| test suite: leases waiting at most | 5 | 3 |

**jk's tree on a 16 GiB budget** (`JK_MEMORY_BUDGET=16g`: no overbooking into this machine's free
memory), the builds cold:

| jk tree, 16 GiB | before (load 16.1) | after (load 18.3) |
|---|---|---|
| cold build: wall; tree peak | 48.3 s; 2,069 MiB | 49.6 s; 2,181 MiB |
| cold build: reserved; resident peak | 5,632; 1,981 | **3,757**; 2,118 |
| ABI edit | 24.1 s | 20.7 s |
| whole test suite: wall; tree peak | 104.3 s; 5,590 MiB | 98.6 s; 5,299 MiB |
| test suite: reserved, peak / mean | 11,448 / 9,625 | **9,896 / 7,198** |
| test suite: resident, peak / mean | 5,034 / 3,848 | 4,964 / 3,565 |
| room left for more work at the suite's peak / on average | 4,936 / 6,759 | **6,488 / 9,186** |
| leases waiting at most | 0 | 0 |

On 16 GiB the suite never waited for memory either way (it is bound by run slots there), so the
gain shows as room: 1.5 GiB more at the peak and 2.4 GiB more on average; at the 350–400 MiB a
test JVM of jk's suites now reserves (544 declared), room for about four more of them at the peak
and six on average (derived from the trace, not run).

**commons-lang 3.21.0** (`TestLeasesBench`, the tree of the section above: the Java-only jk's
`jk import`, rewritten), 10 GiB:

| commons-lang | before (load 5.6) | after (load 4.9) |
|---|---|---|
| cold build: wall; reserved; resident peak | 4.2 s; 5,248; 481 | 4.1 s; **1,182**; 505 |
| test run: wall; tree peak | 86.7 s; 4,251 MiB | 86.7 s; 4,290 MiB |
| test run: reserved, peak / mean | 10,360 / 9,955 | **5,217 / 4,919** |
| test run: resident, peak / mean | 4,208 / 2,265 | 4,163 / 2,302 |

What the book held after commons-lang's teaching pass (`memory.json`): the javac worker's peaks
389–926 MiB under its 5.3 GiB size (it reserved 1.1 GiB, not 4.9); the test driver 80–140 MiB; the
suite's test JVMs 3.5 GiB over six JVMs, 4.0 GiB over four (the split moved between runs; the
reservation keeps the larger, `cost.scale` scales only up).

Walls are level (within one run's noise at these loads); the tree peaks move by ±0.3 GiB, up where
more ran at once. **Loss**: the tree peak of jk's test suite at 10 GiB is 336 MiB higher after (one
run; more test JVMs admitted beside the compiler), and the reservation is still 2–2.5 times what is
resident at the test peak (the fixed driver, host and compiler figures, and test JVMs whose short
life escaped the 0.5 s reads of the assembled pack these runs used: now 0.2 s).

**The self-host test** (`TestSelfHostJavaTree`), this branch against its base (`bef9dbe`), ten runs
in two sessions, alternating (the second session's order: branch, base, branch with
`JK_MEMORY_LEARN=0`, base, branch, branch off), load 4.5–18.1:

| self-host | base (4 runs) | branch (4) | branch, learning off (2) |
|---|---|---|---|
| cold build | 35.7, 35.8, 46.6 (load 18.1), 38.2 s | 35.4, 34.7, 35.5, 36.9 s | 37.7, 36.2 s |
| cold tree peak | 2,379, 2,339 MiB | 2,073, 2,297 MiB | — |
| no-op | 0.33–0.35 s | 0.32–0.35 s | 0.32–0.34 s |
| body edit | 0.40, 0.42, 0.47, 0.43 s | 0.54, 0.53, 0.39, 0.39 s | 0.43, 0.69 s |
| ABI edit (42 compiles) | 10.1, 10.2, 11.0, 12.9 s | 11.0, 11.9, 12.1, 10.2 s | 10.8, 11.9 s |

Against the last section's (cold 35.7–35.8 s, ABI edit 10.1–10.2 s): the cold build level, the
body edit level over the four. **A possible loss**: the ABI edit's median is 11.5 s on the branch
against 10.6 s on the base, the ranges overlapping (10.2–12.1 against 10.1–12.9) and the branch
with learning off in between; not separated from the machine's load. A self-host build learns
nothing before its edits (a fresh home: the javac worker's first lease is the declared one in both).

The retry: `TestJavaCompileRunsAgainWithMoreHeap` (a processor that asks for an array larger than
the heap): "worker java/javac ran out of memory at 4.9 GiB running app:java:compile; ran it again
at 9.9 GiB (retry 1 of 3)", the compiler's heap 3,540 then 7,080 MiB, the build green, the next
build on a restarted daemon at 9.9 GiB with no retry. `TestOutOfMemoryRunsAgainWithMore` (toy pack,
64 → 128 MiB), `TestOutOfMemoryGivesUp` (64, 128, 256, 512 MiB, then a failure naming them).

## Branch `resolvefix`: resolution, packaging and import for the scoreboard (2026-11-30, worker S16)

**Self-host** (`TestSelfHostJavaTree`, under both locks on the quiet box), `main@da1f334` with its
own pack against this branch with its pack, alternating, two runs each. The box was shared with
another worker's scoreboard runs that the heavy lock did not hold off (scoreboard ticket 16): load
6–14, so these walls are not comparable with the quiet rows above (54–56 s cold at load 3–5).

| | cold | tree peak | warm no-op | body edit | ABI edit (load) |
|---|---|---|---|---|---|
| main 1 | 94.8 s | 1,219 MiB | 0.52 s | 3.35 s | 31.6 s (14 / 12 / 11) |
| branch 1 | 86.9 s | 1,327 MiB | 0.47 s | 2.76 s | 28.8 s (10 / 10 / 10) |
| main 2 | 72.2 s | 1,289 MiB | 0.42 s | 3.31 s | 28.5 s (8 / 6 / 7) |
| branch 2 | 73.1 s | 1,273 MiB | 0.42 s | 3.48 s | 28.3 s (7 / 6 / 7) |

Level with main within the noise, in each round the pair ran at the same load. The tree's own
build takes none of this branch's new paths (no `source-target`, no test protos, no member's
coordinate on a processor path; the default suite of a module with declared suites now leaves
their classes out, as the pack's selection did), and jkd swaps a manager only when a root's
output tree moves. One ABI-edit peak (branch 2: 1,182 MiB against 841–892) is a single run.

**Scoreboard rows** (`docs/scoreboard.md`, fixes 18 to 27, one run each, Maven 3.9.11 beside):
commons-io green as imported (173 s, 0.7 GiB against Maven's 393 s, 0.7 GiB), jackson-core still
green (21 s, 0.9 GiB against 33 s, 2.2 GiB), gson at Maven's counts but its JPMS and ProGuard
cases, assertj builds and tests (57.8 s against 67.5 s; 51 failures, tickets 30–31), guava
builds as imported and its test JVMs run out of heap (ticket 33).

## Branch `testjdk`: the tests' JDK fetched, hoplite, mockito-core, Kotlin pins (2026-11-30, worker S17)

All on the second quiet box (7 CPUs, about 20 GiB), each run from a fresh home; another worker's runs
shared the box part of the time (loads in brackets). One run each unless said; a single run is no
evidence for a wall.

**Scoreboard rows** (`TestRealProjects`, Go jk; the reference tools re-run on the same box):

| project | test cases (jk / reference) | JDK of the tests | test wall: jk / reference | test peak: jk / reference |
|---|---|---|---|---|
| commons-lang | 85,478/9/15 (was 95,930/9/15 on 25) / Maven 85,475/9/17 | temurin-17.0.21.1, downloaded | 190.9 s (4.1) / 180.2 s (6.5) | 1.7 / 2.3 GiB |
| commons-io | 6274/0/26 (was 6272/0/29 on 25) / Maven 6274/0/26 | temurin-17.0.21.1, downloaded | 198.6 s (5.3) / 388.0 s (1.6) | 0.7 / 0.6 GiB |
| hoplite | 263/4/0 (was 241/26/0) / Gradle 263/4/0 | temurin-17.0.21.1, downloaded | 31.3 s (5.2), 44.2 s (9.9) / 25.2 s (5.1) | 2.5 / 3.1 GiB |
| mockito-core | 2213/1/74 (was 404/1825/58) / Gradle 2199/0/75 | temurin-17.0.21.1, downloaded | 71.4 s (7.5) / 77.8 s (6.4) | 1.0 / 4.6 GiB |

Losses: commons-lang's test wall (+10.7 s against Maven, ticket 15 of `docs/scoreboard.md`);
commons-io's test peak (+111 MiB against Maven's); hoplite's test wall against Gradle's (+6.1 s at
like load; the second run at load 9.9); mockito-core one failing case (the dispatcher class Gradle's
jar excludes stays in jk's classes).

**Self-host** (`TestSelfHostJavaTree`, under both locks), `main@da1f334` with its own pack against
this branch with its pack, alternating, two runs each (load 2.6–4.5):

| | cold | tree peak | no-op | body edit | ABI edit |
|---|---|---|---|---|---|
| main 1 | 56.7 s | 1,397 MiB | 0.405 s | 1.87 s | 18.4 s |
| branch 1 | 62.7 s | 1,462 MiB | 0.406 s | 1.85 s | 18.3 s |
| main 2 | 56.6 s | 1,336 MiB | 0.399 s | 1.88 s | 18.1 s |
| branch 2 | 62.8 s | 1,236 MiB | 0.403 s | 1.86 s | 18.5 s |

**A loss: the cold build of a fresh home, +6.0–6.2 s.** jk's own tree has two `java = 17` members
(`plugins/java-compiler`, `plugins/test-runner`): their tests' JDK 17 is bound on every plan, so a
home without one downloads it (about 190 MB) on its first build, `jk build -S` included; the e2e
home sees only PATH's JDK 25. Attributed, not traced (the harness does not print the job's notes).
The Java-only jk's `ensureJdk` downloads the level's JDK on a first build in the same way; main
skipped it by running those tests on 25. The other figures are level. Earlier runs here at load
7–9 (another worker's runs beside them): cold 79.7 and 83.5 s, ABI edit 28.1 and 26.1 s.

## Branch `ladder`: a test JVM's first heap, the reservation apart from the ceiling (2026-11-30, worker S18)

`docs/design/leases.md` section 8; tickets JK-PTRFF, JK-3ZXF3, JK-GJRWK, JK-6H5AZ, JK-E89A6.

**What the Java-only jk starts a test JVM with**, read off its running JVMs (commons-text, this box):
`-Xms64m -Xmx2048m -XX:SoftMaxHeapSize=512m` on a first run (`LearnedHeaps.firstHeap`: a quarter of
the budget, at most 2 GiB), `-Xmx2112m` on the second (its learned peak × 1.3). The pack started
at 384 MiB and climbed: commons-text 384 → 768 → 1,536 MiB, commons-collections 384 → 768.

**`TestRealProjects`** (`JK_E2E_SCOREBOARD_OLD=1 JK_E2E_SCOREBOARD_RETEST=1`, new: `test` from a
fresh home is the first run, `retest` is `test --rerun` on the same home), main (`a7bfa9e` plus the
retest step, assembled from a `git archive`) against this branch, two rounds each, alternating
projects, the Java-only jk 0.60.0 beside each; wall s / tree peak MiB; 1-minute load 2.4–9.6:

| | main | old jk (main's rounds) | branch | old jk (branch's rounds) |
|---|---|---|---|---|
| commons-text, first run | 27.3, 27.5 / 1,425, 1,510 | 15.1, 14.7 / 2,914, 2,992 | **19.4, 18.7** / **3,714, 3,669** | 15.0, 15.3 / 3,049, 3,503 |
| commons-text, second run | 24.0, 23.6 / 2,403, 2,398 | 9.6, 8.9 / 4,596, 4,538 | **14.0, 12.9** / 3,038, 3,155 | 8.5, 9.5 / 4,719, 5,279 |
| commons-collections, first run | 74.8, 73.3 / 1,228, 1,383 | 48.2, 47.6 / 2,795, 2,590 | **47.2, 48.2** / 2,449, 2,376 | 48.1, 47.9 / 2,547, 2,572 |
| commons-collections, second run | 28.0, 28.6 / 1,871, 1,695 | 31.5, 32.9 / 3,556, 3,561 | 26.9, 27.6 / 2,627, 2,399 | 31.8, 31.6 / 3,178, 3,394 |

commons-collections is now level with the old jk on its first run (47.2–48.2 against 47.9–48.1 s;
main 73–75) and ahead on the second, under the old's peak on both. commons-text gains 8–11 s on
both runs but **still loses**: 18.7–19.4 against 15.0–15.3 s first, 12.9–14.0 against 8.5–9.5 s
second, and **its first-run peak is 3,669–3,714 MiB against the old's 3,049–3,503** (a sampled run:
one test JVM at 2,408 MiB, the one running `TextStringBuilderTest`, which filled 1.5 GiB before; the
old jk gives it the same 2 GiB). The wall left is one case: `ExtendedMessageFormatTest#
testBuiltInDateTimeFormat` takes 10.1–11.0 s here, where the old's whole class takes 3.8–5.4 s; it
formats dates in every locale, the pack runs it on JDK 25 (the e2e home sees no 17) and the old jk
on 17, and a locale-formatting loop is 1.75 times slower on 25 than on 17 on this box (1,404 against
797 ms, 1,158 against 1,017 locales). Not measured on a 17. The second run splits in 2 JVMs, as a
run bound by its slowest class records (`TestJvms.splitAfter`); the old's 4.

**`TestJVMTree`, jk's tree** (`JK_JVMTREE_CASE=self`, one run, load 5.6 → 1.4), against this file's
`jk-java` column (main): cold 1,816 MiB, 35.0 s (1,907, 35.3); a minute and five minutes after
825 / 813 MiB (843 / 831); three members' tests **2,583 MiB, 10.9 s** (2,722, 11.8 s); the minute
after 579 (606). Every `jvmtree.self.*` budget holds. The commons-lang case was not run (its suite
sets `-Xmx1G`, which the first heap leaves alone).

**`TestSelfHostJavaTree`** with the steps reordered (JK-E89A6: the edits run warm, as production's
10-minute idle-out leaves them; the forced 15 s idle-out comes last, then a no-op and a body edit
after it), one run, load 2.7: cold 36.2 s, 1,750 MiB; no-op 0.33 s; body edit **0.45 s** (was 1.29–1.35
after the forced idle-out; the old jk 0.4); ABI edit **9.9 s** (12.6; the old 9.8–10.1); no-op after
the idle-out 0.25 s; body edit after the idle-out 1.51 s, the host started again (the old jk 2.7–2.9 s
after its own idle-out); a new budget, `selfhost.body-edit-after-idle.wall`.

**Reservation against use** (`TestRuntimeHostsJkd`, `JK_RTB_TEACH=1 JK_RTB_UNTIL=tests
JK_MEMORY_BUDGET=16g JK_LEASE_TRACE`, one run, load 8–18; the `leaseslearn` section's 16 GiB "after"
column beside): jk's whole test suite 109.3 s, tree peak 4,670 MiB (98.6 s, 5,299 MiB); reserved
peak / mean **7,751 / 6,486 MiB** (9,896 / 7,198); resident 4,504 / 3,045 (4,964 / 3,565); at the
resident peak **1.72 times** what is resident (about 2.0). Not the 1.3 the ticket asked: most of what
is left is `jk-java`'s reservation, its remembered peak from compiling (2,498 MiB, held through the
test phase while it holds about 1 GiB). The teaching pass, nothing remembered (first runs at the
declared priors): reserved 6,656 at a resident 5,623 (1.18). The wall is one run at a load of 14–18
against 18.3: not separated.

Tests: `packs/java` `TestJavaTestHeapLadder` (a 1.5 GiB budget's 384 MiB first heap; the class the
JVM finished green before it ran out is not run again), `TestJavaSplitSuiteRemembersItsRung` (a JVM
per class re-run at 768 MiB within the 1,088 MiB the split held, no lease: jkd remembers 2 × 928 MiB
raised and the next run starts at 768), `TestJavaTestFirstHeapIsTheMachines` (500 MiB on the default
budget's 1 GiB, no climb; the remembered peak at least 500 MiB); `internal/pack`
`TestFirstReservation`, `TestAPlanningHostIsAdmittedBesideABuildOnASmallMachine`,
`TestChildReserveAndALadderEndRemembered`; pack-host `TestJvmsTest`, `ChildPeakTest`,
`CaseSpoolTest`; test runner `LauncherPathTest.thePeakIsReadFromTheStatusFile`.

## Lint, build variants and build logic (branch `exrows`, worker S19, 2026-11-30)

**Scenarios against the Java-only jk 0.60.0**, the workstation, the same box and stores: a fresh copy of
the jk-examples scenario, the daemon (or the old jk's engine) stopped and its action cache
emptied, the store warm from a warm-up build; peak is the sum of the resident sets of every
process naming the private home (daemon, pack host, forked tools), sampled every 0.25 s. Two runs
each, alternating tools, load 4.3–7.2:

| scenario (`jk build`) | jkd: wall | jkd: peak | Java-only jk: wall | Java-only jk: peak |
|---|---|---|---|---|
| lint/checkstyle | 2.07, 2.06 s | 500, 481 MiB | 3.28, 3.29 s | 584, 598 MiB |
| build-logic/line-count | 2.51, 2.13 s | 568, 355 MiB | 3.16, 3.12 s | 582, 582 MiB |
| packaging/variants (`-S --variant contentType=demo`) | 1.30, 1.30 s | 330, 332 MiB | 1.91, 1.85 s | 510, 446 MiB |

No-ops: jkd 0.03–0.44 s (one 0.44 s line-count, the next 0.045 s), the Java-only jk 0.06–0.07 s.

**Self-host** (`TestSelfHostJavaTree`, under both locks), this branch with its pack against its base
(`5777f42f`) with its own, alternating, two runs each, load 3.3–7.5. The branch's tree holds one
more module (`plugins/lint`: 133 actions against 130, 43 compiles on the ABI edit against 42):

| | base | branch |
|---|---|---|
| cold build | 35.9, 36.4 s | 35.6, 35.7 s |
| cold tree peak | 1,945, 2,331 MiB | 2,126, 1,856 MiB |
| no-op | 0.327, 0.325 s | 0.343, 0.340 s |
| body edit | 1.30, 1.30 s | 1.32, 1.32 s |
| ABI edit | 13.4, 12.7 s | 12.8, 12.6 s |

Level with the base side by side; the no-op is 15 ms slower (three more actions planned from the
plan cache). Against the last section, both sides' body edit (1.3 s against 0.39–0.54 s) and ABI
edit (12.6–13.4 s against 10.2–12.1 s) are slower on base and branch alike: not this branch's.

## Branch `walls`: the tests' JDK and dependencies off the build's path, a host's phase reservation (2026-11-30, worker S21)

All on the workstation (24 cores, 30 GiB) under `/var/tmp/jkd-heavy.lock` (and the self-host lock), other
workers' runs between mine; one-minute load beside each. "main" is `7acc78c` from a `git archive`
with its own assembled pack (the e2e self-host check below added to it, so its runs fail on it).

**The tests' JDK on a `build -S` (JK-2A4BQ), traced.** The self-host test now fails a cold
`build -S` that prints `installing toolchain:jdk:…-17.`: main's runs print `installing
toolchain:jdk:temurin-17.0.21.1` (the two `java = 17` members' tests' JDK), so S17's inferred cause
holds. A toolchain role request now names the stage it serves (`stage = "test"`); jkd binds it from
what is installed, starts its download in the background when nothing is, and waits for it only in
a job whose plan holds that member's actions of the stage (it plans again with it bound). A role
left unbound stays so for later jobs until one runs the stage, so their planning inputs, and the
plan cache, do not move when the download lands.

| `TestSelfHostJavaTree` | cold | tree peak | warm no-op | body edit | ABI edit | load |
|---|---|---|---|---|---|---|
| main 1 | 44.5 s | 1,828 MiB | 0.318 s | 0.444 s | 10.33 s | 2.3–3.6 |
| main 2 | 41.6 s | 1,673 MiB | 0.338 s | 0.447 s | 10.38 s | 10.8–6.5 |
| main 3 | 43.5 s | 1,741 MiB | 0.328 s | 0.441 s | 10.12 s | 4.9–4.8 |
| main 4 | 42.5 s | 1,797 MiB | 0.324 s | 0.459 s | 10.54 s | 4.7–3.9 |
| main 5 | 42.8 s | 1,861 MiB | 0.331 s | 0.493 s | 9.82 s | 7.3–4.4 |
| branch, final code 1 | 36.1 s | 1,783 MiB | 0.327 s | 0.467 s | 10.25 s | 3.9–3.8 |
| branch, final code 2 | 36.7 s | 2,068 MiB | 0.328 s | 0.432 s | 9.75 s | 4.4–3.4 |
| branch, before the no-op fix | 37.5 s | 2,056 MiB | **0.635 s** (planned again) | 0.426 s | 10.00 s | 4.8–4.7 |
| branch, before the background fetch | 36.6 s | 1,743 MiB | 0.328 s | 0.444 s | 10.25 s | 6.5–5.1 |

The cold build is **6–7 s faster** than main's on the same box (36.1–37.5 against 41.6–44.5 s); the
edits are level. **A possible loss**: the cold build's tree peak, 1,743–2,068 MiB on the branch
(five runs, mean about 1,880) against 1,673–1,861 on main (five, about 1,780), the ranges
overlapping; it is the host's own (1,996 against 1,793 at the worst pair), not jkd's (72–74 MiB) nor
a JDK download; not separated. Losses found and fixed on the way, each with a test: a staged role nothing
installed satisfied was asked of the host on every plan (the warm no-op 2.7 s, the no-op after the
idle-out started the host; a negative memo), and the background download landing after the cold
build changed the next no-op's plan (0.64 s, now a self-host check: a warm no-op must come from
the plan cache).

**commons-text (JK-PTRFF)**, `TestRealProjects` with the Java-only jk 0.60.0 beside (`OLD=1
RETEST=1`), fresh homes; wall s / tree peak MiB. With the tests now on JDK 17, S18's suspect (one
locale case 10–11 s on 25) is gone; what was left, traced in jkd's log and the pack's timings
(`JK_PACK_TIMINGS=1`), was downloads the Go jk made inside `jk test` and the old jk inside its build:
the tests' JDK 17 (10–19 s here) and the 37 test-dependency jars (2.2 s of a 3.8 s test compile whose
javac took 1.5 s). The graph facts are not it (`JK_GRAPH_FACTS=0`: test compile 3.6 s either way).

| | jk first test | jk retest | old first test | old retest | load |
|---|---|---|---|---|---|
| main (JDK fetched by `build -S`, 12.5 s) | 15.6 / 2,548 | 7.4 / 3,110 | — | — | 11 |
| branch, JDK fetched inside the test | 22.2, 23.1 / 3,161, 2,891 | **failed** twice (below) | 14.7, 15.0 / 2,943, 2,976 | 10.6, 10.6 / 4,479, 4,485 | 4–6 |
| branch, both fetched in the background | 22.6, 27.8 / 3,090, 2,776 | 6.7, 6.7 / 3,155, 3,817 | 14.3, 14.7 / 3,276, 2,958 | 8.8, 10.4 / 3,588, 4,582 | 3–7 |

In the last row the test job's own steps beat the old jk's: test compile **1.7 s** (old 2.4), tests
**11.7 s** (old 12.5), the jars having arrived during the build; the first test still **loses** by
the JDK download it waits for (14 s of the 27.8, Maven Central rate-limiting this machine with 429s
meanwhile; the old jk pays its download in its 19.6–23.3 s build). The retest is **met** (6.7 against
8.8–10.4 s) and both peaks are at or under the old's. The retest that failed ("worker java/tools was
replaced by a restarted host", 0.6 s, two runs of three before the background fetch, none of five
after) was not reproduced with a log; not explained (ticket).

**hoplite (JK-84XSP)**, Gradle beside (`REF=1`, `--no-scan`; its settings apply only the foojay
toolchain resolver), fresh homes: jk's test 34.0 and 26.9 s against Gradle's 26.9 and 26.6 before the
package prefetch (rounds 1–2; peaks 3,381 and 3,554 against 3,823 and 3,939 MiB), **22.2 s against
31.7 s** after it (round 3, load 4.1 / 1.7), but **a loss in memory**: 4,711 against 3,551 MiB, eight
JVMs at the peak against Gradle's five, the tests overlapping the other members' Kotlin test
compiles, each in a `java/langs` JVM of its own where Gradle has one Kotlin daemon. On jk's side the
critical path is hoplite-core's Kotlin test compile (11.7 s in round 1, on a cold fourth worker) then
its tests (21.9 s); not separated further.

**commons-lang against Maven, commons-io's peak (JK-84XSP, JK-88XEW): not measured here** (Maven
Central answering 429 to this machine for half an hour, and the lock shared): tickets.

**Reservation against use (JK-PJQNW)**: `docs/design/leases.md` section 9 (main 9,338 → 6,867 MiB
reserved at most for 4,711 / 4,362 resident; 1.98 → 1.57 times).

Tests: `internal/pipeline` `TestBinderFetchesAStagedRoleOnlyForItsStage`,
`TestPrefetchPackagesFetchesWhatTheStoreLacks`, `TestTwoFetchersShareOneDownload` (fails without the
shared lock: two downloads); `internal/pack` `TestAHostReservesWhatItsPhaseHeld`; `packs/java`
`TestTestsRunOnTheirOwnLine` (the request's stage; failed on the pack before the change);
`e2e` `TestSelfHostJavaTree` (no JDK 17 installed by the cold `build -S`; the warm no-op from the plan
cache). `jk guard` over `packs/java/jvm`: `KeyContract` SUITE re-recorded (`fe3e46197bd6`).

## The audit again; `--aot-cache`, features, netty (branch `audit2`, worker S22, 2026-11-30)

**Scenarios against the Java-only jk 0.60.0**, the workstation, the same box and stores: a fresh copy of
the scenario (rewritten for jkd, as written for the Java-only jk), the daemon or engine stopped
and its `cache` directory removed, the store warm from a warm-up build (not counted); peak is the
sum of VmRSS of every process whose environment holds the run's `JK_HOME` (daemon or engine, pack
host, workers, training and test JVMs), sampled every 0.25 s. Two runs each, alternating tools;
the 1-minute load beside each pair:

| scenario, command | jkd: wall | jkd: peak | Java-only jk: wall | Java-only jk: peak | load |
|---|---|---|---|---|---|
| 01-start/java-cli, `jk build --aot-cache` | 1.78, 1.81 s | 284, 285 MiB | 3.01, 2.35 s | 991, 445 MiB | 8.4–9.2 |
| packaging/profiles-vs-variants, `jk build --skip-tests` | 1.37, 1.36 s | 317, 293 MiB | 1.85, 1.88 s | 414, 418 MiB | 6.8–7.7 |
| packaging/profiles-vs-variants, `jk tree --no-default-features` (after the build) | 0.03, 0.04 s | 314, 290 MiB | 0.02, 0.02 s | 415, 418 MiB | 6.8–7.7 |
| ports/netty, `jk build --skip-tests` (40 members) | 16.98, 16.52 s | 1,763, 1,338 MiB | 16.81, 16.64 s | 2,141, 2,423 MiB | 6.4–6.9 (jkd), 9.0–11.3 (old) |

`jk tree --no-default-features` **loses 10–20 ms** to the Java-only jk's (a deps/tree round trip
through jkd and the pack against the engine's in-process answer); every other row is at or under
the Java-only jk's wall and peak. The netty rows ran at different loads (the Java-only jk's in the
next batch, at 9–11) and its first run was refused until its guard pin was moved off `0.20.0`, which
Central no longer has, so they are level at best evidence. Both tools train the AOT cache with the
same JDK 25.0.4.1; jkd's three training JVMs count in its peak as the Java-only jk's one does in
its own.

**mockito, every module** (the Go jk only, from a home seeded with this machine's stores, after
`jk import` and `jk build -S`): `jk test --continue` 41.4 s, 2,607 MiB peak, load 10.7: 2,422
passed, 20 failed, 96 skipped across 21 members (mockito-core 2,213/1/74 as before; 14 failures in
mockito-errorprone, whose tests need the `--add-exports jdk.compiler/…` Gradle passes them; 4 in
mockito-junit-jupiter's `StrictnessTest`; OsgiTest's initialization). No Gradle reference run.

**Self-host** (`TestSelfHostJavaTree`, under both locks), this branch (`e7166fc`) against its base
(`6467e2d`), each with its own pack, alternating, two runs each, load 3.6–10.7 (both sides' cold
builds are 7–8 s over the last section's 35.6–36.4 s on this box today):

| | base | branch |
|---|---|---|
| cold build | 42.8, 43.4 s | 43.3, 44.0 s |
| cold tree peak | 1,825, 2,152 MiB | 2,266, 1,925 MiB |
| no-op | 0.341, 0.339 s | 0.333, 0.337 s |
| body edit | 0.471, 0.455 s | 0.451, 0.446 s |
| ABI edit | 10.1, 10.1 s | 9.9, 10.3 s |

The branch's cold build **loses 0.6 s in both pairs** (1.4%; unread: the build-logic host's
packages and the fixtures edges are planned for every member, and the tree has neither); the peaks
overlap; the edits and the no-op are level.

## Branch `runnerview`: the test JVM's launch, Vintage class by class (2026-11-30, worker S20)

Tickets JK-3YFP7, JK-29YTA; `docs/scoreboard.md` fixes 33–35. All on the quiet box.

**Self-host** (`TestSelfHostJavaTree`, under both locks), this branch with its pack, one run, load
5.2: cold 63.2 s, tree peak 1,288 MiB; warm no-op 0.43 s; body edit 0.65 s; ABI edit 14.2 s. Against
branch `testjdk`'s (62.7–62.8 s cold on the second quiet box, its fresh home downloading the tests' JDK
17) level; this box's quiet rows of branch `resolvefix` (54–56 s cold) predate that download. One
run: no evidence either way beyond "not worse by more than its noise".

**assertj's test step** (`TestRealProjects/assertj`, `JK_E2E_PACKS` switching `main@7acc78c1`'s pack
and this branch's, the same jk and jkd): wall 42.4, 43.5, 45.3 s before against 42.7, 43.9, 44.0,
44.2 s after (loads 0.7–3.2); the sampled peak 2.07, 2.36, 2.47 GiB before against 2.98–3.04 GiB in
six runs after: **a loss**, all of it `assertj-core-tests`' JVM, which keeps 2.1 GiB resident to its
end after a test's two 1 GiB arrays where `main`'s gave it back (allocation the same 3.36 GB by JFR;
alone that JVM's high-water 525 → 552 MB). Maven 3.9.11 here: 55.8 s, 3.6 GiB (load 4).

**guava's test JVMs**: guava-testlib out of heap at 96,393 cases (a class histogram at one minute:
1.1 million `VintageTestDescriptor`/`Description`/`TestIdentifier`, 450 MB of names) → 859,128/0/1,
its JVM's resident set at most 1.85 GB under `-Xmx1536M`; guava-tests alone → 864,696/8/519 in a
630 s test step, its JVM at most 2.0 GB, jkd at 6.7 GiB; both members at once: 879 s, jkd killed at
7.5–10 GiB by the box's 10 GiB cgroup (scoreboard ticket 37). Maven (S9's run here): 509 s, 4.5 GiB.

## Branch `walls2`: the tests' JDK, a suite's share of the cores, one Kotlin compiler JVM (2026-11-30, worker S24)

The scoreboard's projects through `TestRealProjects`, the Go jk alone, this branch's pack against
the one before each change (swapped in place between runs, alternating), two runs each, the
one-minute load beside each. The workstation; the 7-CPU rows under `taskset -c 0-6` (every process of
the run, jkd's and the JVMs' `availableProcessors` 7, as on the second quiet box). Wall and peak are
the step's (`docs/scoreboard.md` "How it runs").

| project, step | before | after | load |
|---|---|---|---|
| hoplite, `build -S` (four Kotlin members) | 23.2, 19.2 s; 1,645, 1,711 MiB | 20.6, 17.0 s; 1,155, 1,223 MiB | 2.1–4.3 |
| hoplite, `test` | 21.9, 22.2 s; 4,455, 3,288 MiB | 20.9, 19.3 s; 3,474, 3,123 MiB | 2.9–4.6 |
| hoplite, `guard` | 42.8, 33.3 s; 3,479, 3,073 MiB | 25.5, 26.5 s; 1,746, 1,927 MiB | 0.9–1.2 |
| commons-text, first `test`, 7 CPUs | 20.1, 19.3 s; 2,098, 2,093 MiB | 12.4, 13.3 s; 2,334, 2,113 MiB | 4.0–4.3 |
| commons-collections, first `test`, 7 CPUs | 82.8, 81.3 s; 1,489, 1,515 MiB | 46.4, 45.3 s; 1,749, 1,712 MiB | 1.3–5.6 |

hoplite is the Kotlin change (one `langs` JVM for the build's Kotlin compiles; before, four, idle
beside the test JVMs afterwards); Gradle's test on the same box earlier: 29.4 s, 3,029 MiB, so
the test peak is still **94–445 MiB over Gradle's** (the Java-only jk does not build hoplite:
`kotlinc worker exited 70`). The commons rows are the split (a suite's share of the cores is the
cores over the plan's suites, never below a quarter; before, the quarter: one JVM on 7 cores);
their peaks rise with the second JVM (**+20 to +260 MiB**), under the Java-only jk's on
The second quiet box (commons-text 17.7 s, 2,782 MiB; commons-collections 62.5 s, 2,275 MiB, main's
scoreboard run).

## Branch `casemem`: jkd's memory and time per test case (2026-11-30, worker S25)

JK-DJ9N1, JK-ABQ0W. guava's tests are 1.7 million cases; with its test JVMs at their own heap
(branch `runnerview`) jkd itself grew to 7.5–10 GiB and was killed. Reproduced without guava:

- `TestManyTestCases`: a toy pack (`e2e/casepack`) whose workers report a generated suite as fast
  as they can, half as worker events, half in a `jk:jsonl` report jkd reads when the run ends (the
  Java pack's test driver reports so), through the real `jk` and `jkd`; jkd's resident growth and
  CPU, the client's CPU and the wall per case. 50,000 cases by default and under `-short`, 1,000,000 under `-tags slow`.
- `TestJavaManyCasesCostJkdLittle`: a generated JUnit suite of 300,000 parameterized cases in three
  classes, one failing, through the Java pack (its size from a test resource, so a warm-up run of
  three cases a class has indexed the sources first: the graph's parse is not counted).

Both assert jkd's growth at most 16 MiB plus 48 bytes a case; both fail on main.

**What held the bytes on main** (heap profiles at the peak, `JKD_HEAP_PEAKS`, 300,000 cases, live
heap 307 MB at the last collection, resident 785 MiB): the job's replay log, every event as
encoded, 112 MB (373 bytes a case); the journal's accumulator, every case whole and a key string
each, 112 MB; the test ledger's watch, every case of every container kept in case the run went red,
54 MB (180 bytes); jkd's own 29 MB. At settle tests.jsonl, the rewritten test history and the
ledger were each built whole in memory on top (not profiled: the last profile is the 684 MiB one),
and the collector doubled the rest. The client stream's buffer (one message), the results file's
renderers (bounded) and the SSE ring (bounded) held nothing per case; the graph is the Java test's
first phase, not the cases'.

**What holds them now**: a passed or skipped case is a 16-byte entry in the journal (its key's
hash, its duration, its container, its outcome) and a line in a spill file in the run directory
(`internal/journal/spill.go`); failed and aborted cases stay whole. When the run settles the spill
becomes tests.jsonl (a case reported twice keeps its last report, as before), the counts come from
the entries, the history is rewritten line by line (an existing line takes the run's mark by key
or hash; a new one is sliced from the spill's bytes), and the readers of tests.jsonl (MCP's verdict
and problems) and of the history (flaky, slowest, quarantine) stream. The details transcript no
longer holds passed and skipped cases (tests.jsonl does). The test ledger spills to a file of its
own, its lines kept by container without decoding. The job lets a passed case, and a nested
container that failed nothing, go once every attached stream has sent it and keeps no slot for it
(the log is compacted into a new array); an emitter waits while an attached stream lags more than
8 MiB behind (a client slower than the run slows it, as a pipe would; one that sends nothing for
10 s is no longer waited for); a stream writes in batches of up to 512 events in one write and is
woken only when it waits; and a client may ask for failed cases only (`failedCasesOnly` on
job/submit and job/attach; jk's renderers do, `-O jsonl` does not). At the peak of a million cases jkd's live heap is 19 MB, 14 of
them the entries.

**Measured on the quiet box** (7 CPUs, 20 GiB; another worker's Java e2e shared it, so the load
is beside each figure). `TestManyTestCases` at 300,000 cases, one member (the first version of the
test), main and the branch alternating, three rounds each:

| | main | branch |
|---|---|---|
| jkd peak (from 35 MiB) | 783.0, 784.2, 783.7 MiB | 75.6, 75.6, 76.0 MiB |
| wall, µs a case | 33.5, 33.4, 34.6 | 31.4, 32.4, 32.3 |
| jkd CPU | 18.2, 18.6, 18.7 s | 14.0, 14.6, 14.3 s |
| client CPU | 6.8, 6.9, 7.0 s | 0.13, 0.13, 0.13 s |
| load | 7.8–8.4, 6.4 | 7.1–8.4, 6.9 |

(An earlier three rounds at load 1.0–2.1, before the client's opt-out and the batched stream:
main 18.6–20.1 µs a case, the spill alone 19.5–20.5, **3% slower**; the batching and the opt-out
took it under main.) At a million cases, both members (half reported in a file): jkd 35.0 →
88.5 MiB (56 bytes a case), 18.4 µs a case, jkd CPU 30.7 s, the client's 0.43 s, load 8.3; main
would hold about 2.6 GB (not run: it shares the box).

`TestJavaManyCasesCostJkdLittle`, 300,000 JUnit cases, alternating, three rounds each:

| | main | branch |
|---|---|---|
| jkd peak (from 31–32 MiB) | 741.3, 717.7, 722.5 MiB | 53.7, 54.2, 52.8 MiB |
| `jk test` | 31.4, 36.9, 36.9 s | 32.2, 38.0, 36.2 s |
| jkd CPU | 5.2, 7.3, 6.4 s | 3.0, 3.8, 3.2 s |
| load | 2.6, 2.6, 5.8 | 2.3, 3.7, 4.9 |

The wall is the test JVM's (jkd's CPU is a tenth of it): level within the load's noise.

**Where jkd's time per case goes** (CPU profiles, `JKD_CPU_PROFILE`, a million cases): the worker
connection's read loop decoding each event twice (the rpc frame, then the event's result) 7–10 s;
the job's encoding of each event 3–5 s; the journal's and the ledger's spill lines 4.4 s (these
replace the in-memory copies); before the batching, the stream to the client 8 s (a write and a
re-encoding of the raw event per case) and the wakeups of the follower 5 s. Per case jkd now
spends about 31 µs of CPU over several cores and the run 18 µs of wall; a report read after the run
(the Java pack's) is decoded, encoded for the event and encoded twice for the spills, on one
goroutine.

**guava on the quiet box** (`TestRealProjects/guava$`, guava-testlib and guava-tests, this branch's
jkd with main's Java pack at `de4c329b`, which holds branch `runnerview`, assembled in scratch; the
harness runs `jk -O jsonl test --continue`; another worker's scoreboard ran beside it, outside this
lock, loads 1–9):

| | Go jk (this branch) | Maven 3.9.11 | Java-only jk 0.60.0 |
|---|---|---|---|
| test step | 850.9 s, exit 4 | 482.3 s | not run: its build stops at "JDK 24 is not installed and could not be installed" (its feed has no 24) |
| cases | 1,723,824 / 8 / 520 | 1,723,780 / 0 / 519 | — |
| peak, every process | 5,228 MiB (the test JVMs) | 4,454 MiB | — |
| load at the start | 2.5 | 6.8 | — |

The first run of it was killed: this test binary, not jkd, at 9.3 GiB in the 10 GiB memory group
it runs in (`dmesg`: `oom_memcg … task=e2e.test`): the harness held the client's 1.7 million
`-O jsonl` lines as text and as a map each. The scoreboard now writes the test step's events to a
file and counts them line by line. In the run that completed, jkd's heap reached 630 MiB: the
job's log held guava's 518,762 nested containers (structural then); a nested container that failed
nothing is now let go once sent, as a passed case is.

Where guava-tests' 804 s went (the events' times): its test JVMs ran 711 s before the pack read
the suite's reads (a JFR recording parsed in a child JVM) and wrote its report, 8 s; the report's
865,000 cases and 260,000 containers then streamed for 77 s at the pace of the `-O jsonl` client
(about 56 µs an event: it decodes, encodes and prints each), which the job now waits for rather
than buffer; 7 s settling. guava-testlib likewise: 421 s of JVMs, 48 s of cases, 13 s. Maven's
module times, its compile phases included: guava-testlib 105 s, guava-tests 372 s, one after the
other. **The gap to Maven is in the test JVMs** (about 316 and 339 s more per member; where in the
runner is JK-ABQ0W's next step, not measured here); jkd's own share is the report read (about 10 µs
an event of its CPU) and, with `-O jsonl`, the client's pace (about 115 s over both members).

**guava again, the branch's tip** (nested containers let go, the emitter waiting for a lagging
stream; the Go jk only, load 2.2 at the start, the other worker's runs beside it): `jk test`
886.1 s, 1,723,824 / 8 / 520, every process's peak 5,287 MiB; **jkd's resident peak 210 MiB**
(sampled each second from `/proc`, its heap's highest profile 103 MiB) where main's reached 7.5–10
GiB and was killed. The test step is **35 s slower than the first run's 850.9 s**: one run each,
on a shared box; the client-paced stream of the containers (now waited for, not buffered) may
account for part of it, not measured apart.

## Branch `testjar`: test modules, nested classes, declared engines (2026-11-30, worker S26)

Tickets JK-7AMX9, JK-JEMQR, JK-QY4HQ, JK-QS0B3; `docs/scoreboard.md` fixes 36–38, tickets 43–49. The workstation.

**assertj's test step, A/B** (fresh `JK_HOME` and project copy per round, the store kept; the
pre-`runnerview` pack against main's, same jk and jkd): peak 2.82, 3.23, 2.86 GiB before against
3.09, 2.82, 2.95 after (loads 3–7); no loss to find here. Both peaks are the pack host plus
assertj-core-tests' busiest JVM, which returns the 1 GiB arrays within 0.5 s on both packs
(scoreboard ticket 43). Through the harness on this branch: 45.8 s, 3.0 GiB (load 4.9), 20511/0/36.

**gson** 19.0 s then 15.1 s after the test compile change, 1.3 GiB (loads 6.9, 9.1), 4631/2/489; **mockito-core** 33.2 s, 1.9 GiB (load 4.5),
2213/1/74, one run each through `TestRealProjects`.

**Edit-test loop**: a member whose tests declare no module plans exactly the inputs it planned
before (siblings' classes trees), so jk's own tree (no test module) is unchanged by construction;
not measured as a body-edit-then-test wall. The self-host run below is the build's.

**Self-host** (`TestSelfHostJavaTree`, both locks, one run, load 8–9; the pack before the last
commit, which changes only members whose tests declare a module): cold 37.3 s, tree peak 1,643 MiB;
warm no-op 0.35 s; body edit 0.47 s; ABI edit 10.3 s. The workstation, not `runnerview`'s
The quiet box (63.2 s cold there): not comparable across boxes, no loss visible.

## Branch `excludes`: a build's declared test selection, tests on the jar (2026-11-30, worker S29)

Tickets JK-FDN50, JK-JEMQR; `docs/scoreboard.md` fix 39, tickets 50–51. The workstation (24 cores, 30
GiB), `TestRealProjects`, the Go jk only after the fix (Maven's reference run once, before),
every run under `/var/tmp/jkd-heavy.lock`, other workers' runs beside it outside the lock; one run
per cell: no timing claim beyond "not visibly worse".

| row, `jk test` step | main (`28318dc5`, its pack) | this branch | reference |
|---|---|---|---|
| guava (guava-testlib + guava-tests) | 1,723,824 / 8 / 520, 518.4 s, 5,386 MiB (load 3.3) | 1,723,779 / 1 / 519, 522.7 s, 5,354 MiB (load 1.9) | Maven 3.9.11: 1,723,780 / 0 / 519, 363.9 s, 4,764 MiB (load 1.8) |
| mockito-core | 2,213 / 1 / 74, exit 4, 31.2 s, 2,019 MiB (load 3.7) | 2,213 / 0 / 74, exit 0, 30.4 s, 2,164 MiB (load 4.8) | Gradle 2,199 / 0 / 75 (S17's run, not rerun) |

guava's 7 failures and 53 cases more on main were the classes its Surefire `<excludes>` leave out
(`PackageSanityTests`, the `*Tester` helpers); with them out and nested classes run (its own
excludes replace Surefire's default `**/*$*`) the 1,724,299 cases are Maven's count exactly, all passing or skipped as Maven's but one:
`WriteReplaceOverridesTest` fails on jk only (an older Guava on the test class path, ticket 50).
mockito-core's one failure was its jar test: the tests now read the jar, which leaves the
dispatcher class out. **Possible loss**: mockito-core's sampled peak 145 MiB higher (the jar
action now runs before the tests read it; one run each at different loads, not settled). The
test-runner change keys every suite anew once (KeyContract SUITE recorded).

## Branch `member-wins`: a sibling member serves a published edge onto its coordinate (2026-11-30, worker S33)

Ticket JK-W9QVV; `docs/scoreboard.md` fix 40, ticket 50. The workstation (24 cores, 30 GiB),
`TestRealProjects`, the Go jk only, every run under `/var/tmp/jkd-heavy.lock`, other workers'
runs beside it outside the lock; one run per cell: no timing claim beyond "not visibly worse".

| row, `jk test` step | before (branch `excludes`, S29's run) | this branch | reference |
|---|---|---|---|
| guava (guava-testlib + guava-tests) | 1,723,779 / 1 / 519, 522.7 s, 5,354 MiB (load 1.9) | 1,723,780 / 0 / 519, 527.5 s, 5,572 MiB (load 3.8; tests on temurin-17.0.20.1) | Maven 3.9.11: 1,723,780 / 0 / 519, 363.9 s, 4,764 MiB (load 1.8) |
| gson (regression check) | 4631 / 2 / 489, 15.1 s, 1.3 GiB (scoreboard row) | 4631 / 2 / 489, 9.8 s, 1,304 MiB (load 1.0) | Maven fails 4621 / 0 / 19 |

The one guava failure was `WriteReplaceOverridesTest`: guava-tests' test class path held
`guava-33.4.8-jre.jar` (from Truth 1.4.5, Caliper 1.0-beta-3 and its modules, Jimfs 1.3.1 and
dagger-producers) after the member guava's classes, and the test loads every class its loader can
list, `ImmutableMultisetGwtSerializationDependencies` included, which only that jar has. Now absent
from the class path; a fresh lock's guava-tests section keeps one published Guava, 32.1.3, for the
processor path only (Error Prone's; it was 33.4.8 there, raised by the test graph). **Possible loss**: the sampled tree peak 218 MiB higher (one run each, loads 3.8 against
1.9; nothing in the change adds to the test JVMs). guava's guard step fails on guava-gwt's
`ForceGuavaCompilationEntryPoint` (gwt-user is a test dependency; guava's POM excludes that source
from compilation, import note 23; scoreboard ticket 53, JK-XZP48), as before.

## Branch `board`: the clean scoreboard on main `96a567b8` (2026-12-01, worker S30)

`TestRealProjects`, all eighteen, every system (Go jk, the project's own tool, the Java-only jk
0.60.0), one project at a time from fresh private homes on the second quiet box (7 CPUs, about 20 GiB,
nothing else running: loads 1–5 for the JVM rows, 2–8 for the Go rows), 2026-11-30 22:51 –
2026-12-01 00:26 UTC; Maven 3.9.11, Temurin 17.0.21, 21.0.12.1 and 25.0.5, Gradle `--no-scan`.
The table is `docs/scoreboard.md`'s, rendered by `TestRealProjectsTable`; **one run each** (the
reference and Java-only jk arms of assertj, guava, mockito, hoplite and spock-example run twice:
the Go jk's jkd had kept indexing beside the first). The test step, Go jk / own tool / Java-only jk:

| project | test wall, s | test peak, MiB | cases, Go jk (own tool) |
|---|---|---|---|
| commons-lang | 93.7† / 168.5† / 92.7† | 2,316 / 2,377 / 2,580 | 85477/10/15 (85475/9/17) |
| commons-text | 18.5 / 28.3 / 17.8 | 2,305 / 3,155 / 3,043 | 1832/0/6 (1833/0/5) |
| commons-io | 174.3 / 300.4 / red | 1,754 / 622 / — | 6274/0/26 (6274/0/26) |
| commons-collections | 57.0 / 121.5 / 59.3 | 1,802 / 1,585 / 2,119 | 17949/0/82 (17949/0/75) |
| jackson-core | 18.2 / 29.3 / red | 2,214 / 1,997 / — | 1472/0/2 (1472/0/2) |
| assertj | 44.8 / 60.2, 60.6 / 48.7†, 50.0† | 2,972 / 2,596, 3,291 / 2,475†, 2,657† | 20511/0/36 (20498/0/46) |
| guava | 744.3† / 474.1, 473.9 / red | 5,143 / 4,656, 4,774 / — | 1723824/8/520 (1723780/0/519) |
| spring-petclinic | 10.3 / 16.6 / 12.3 | 904 / 961 / 1,659 | 77/0/3 (77/0/0) |
| mockito-core | 44.5† / 70.7, 68.7 / red | 1,401 / 4,761, 4,740 / — | 2213/1/74 (2199/0/75) |
| hoplite | 17.4† / 22.1†, 21.3† / red | 2,362 / 3,214, 3,231 / — | 263/4/0 (263/4/0) |
| spock-example | 2.5 / 6.2, 7.0 / 4.7, 4.5 | 572 / 953, 973 / 1,269, 1,204 | 40/0/0 (40/0/0) |

The Go rows (test wall, Go jk / `go test`): cobra 3.1 / 2.8 s, go-sqlite3 29.7 / 29.4, sentry-go
4.5† / 4.3†, caddy 16.1† / 15.2†, helm 45.2 / 43.9† (one timing case of helm's failed under
`go test` at load 7). Losses and the run's judgment: `docs/scoreboard.md` "What this run says".
This run is main `96a567b8`, before branches `excludes` and `member-wins` (above, the workstation): guava's
8 failures and mockito-core's 1 here are fixed on main since (guava 1,723,780/0/519, mockito-core
2,213/0/74 on the workstation), re-measured on the second quiet box in branch `board2` (below).

## Branch `jdkpick`: the tests' JDK is never older than their line; `-S` reads `extra-src` (2026-11-30, worker S34)

Tickets JK-TP786, JK-P2FBR. The workstation (24 cores, 30 GiB), guava v33.5.0 imported as
`TestRealProjects` does (private home and stores, `~/.jdks` linked: temurin 17, 21, 25, 26, 27, no
24), `jk build -S` then `jk -O jsonl test -m guava,guava-testlib,guava-tests --continue` on the same
daemon, under `/var/tmp/jkd-heavy.lock`, other workers outside it; one run, the tree peak sampled
every 250 ms over every process naming the private home.

| guava `jk test` step | before (branch `member-wins`) | this branch |
|---|---|---|
| cases (passed / failed / skipped) | 1,723,780 / 0 / 519 | 1,723,780 / 0 / 519 (Maven's exactly) |
| test JDK | temurin-17.0.20.1 (`no jdk satisfies >=24 <25`) | temurin-25.0.4.1 (the nearest installed above 24) |
| wall | 527.5 s (load 3.8) | 484.0 s (load 4.2 at the start) |
| tree peak | 5,572 MiB | 5,540 MiB (the three JVMs 5,441) |

No case fails on JDK 25 that passed on 17. The JetBrains feed jkd's catalog reads holds no JDK 24
for linux-amd64, which is why the old exact request found nothing. `jk test -m guava-tests -S
com.google.common.collect.WriteReplaceOverridesTest`, "No Tests Matched" in 58 ms before, now runs
the class and passes (14.1 s with jk's start, the step 2.1 s); with `--case testClassesHaveOverrides`
the same.

## Branch `importfacts`: the compiler's source globs and lint as Maven runs it (2026-12-01, worker S41)

Tickets JK-XZP48, JK-179XN. The workstation (24 visible CPUs, 30 GiB, other workers beside it),
each project at its scoreboard tag copied fresh, `jk import` then `jk build -S` from one private home
per round (a fresh one for "after"), under `/var/tmp/jkd-heavy.lock`; one run each, the one-minute
load at the start beside each wall. "Before" is main `a71f1e2f` (its pack assembled from main).

| step | before (main) | after (this branch) |
|---|---|---|
| guava-gwt `jk build -S -m guava-gwt` | fails, 28.9 s (load 2.7): `ForceGuavaCompilationEntryPoint.java:19: cannot find symbol class EntryPoint` | passes, 43.6 s (load 4.3; guava, guava-testlib, guava-tests, guava-gwt) |
| guava `jk guard` (after that build) | fails on the same compile (scoreboard row) | passes, 1.0 s (load 4.6; every member up to date but guava-bom) |
| commons-text `jk build -S` as imported | fails, 19.0 s (load 3.6): lint-checkstyle 2,643 findings (its suppressions file ignored) | passes, 15.6 s (load 4.2): lint-checkstyle and lint-spotbugs succeeded |
| commons-io `jk build -S` as imported | fails, 8.4 s (load 5.8): lint-pmd 213 findings, all in `src/test` | passes, 11.1 s (load 4.1): lint-checkstyle, lint-pmd, lint-spotbugs succeeded |
| commons-lang `jk build -S` as imported (regression check) | builds with its lint (scoreboard row) | passes, 12.0 s (load 4.2; measured one commit earlier, which differed only in graph facts): lint-checkstyle and lint-spotbugs succeeded |

The reference, Maven 3.9.11 on Temurin 17 from a private repository (no extensions in these
projects, no telemetry), `-DskipTests package checkstyle:check pmd:check spotbugs:check`: commons-text
BUILD SUCCESS, "You have 0 Checkstyle violations", 78 s with downloads; commons-io BUILD SUCCESS,
0 Checkstyle violations, 31 s. Their effective POMs bind none of the three tools to a phase: the
projects run them from `<defaultGoal>`. The before walls are the time to the lint failure, so the
walls do not compare; the after walls include each project's lint, which the scoreboard's Maven
`package` column does not run (scoreboard ticket 54). After: tip `9c404ad7`. `jk code find` on the
built guava answers the two left-out classes (1 match each, syntactic).

## Branch `graphdone`: why the graph answer stayed "not complete" (2026-12-01, ticket JK-YRDZ4)

The clean scoreboard (main `96a567b8`) recorded the usages answer as not complete after two
minutes of asking on assertj, guava, mockito and hoplite, and spock-example's as exact with 0 of 3
sites verified. Reproduced on the second quiet box with main's product (`85762da1`) and a harness that
keeps, after every ask, `jk code status` and every process of the run (CPU time, resident set),
and asks once more in plain text for the completeness line. **Nothing was indexing**: over the
two minutes jkd's CPU rose 0.4–7 s (the asks' own work) and the pack host's 0.1–1.3 s; no pass
was pending; the answers were the same at ask 1 and ask 25. "Not complete" was permanent and the
answer did not say why beyond "some files … have only syntactic facts" (status said "no pack
offers exact facts" for Java members that were simply not built). Causes, per project:

| project | before (main) | cause |
|---|---|---|
| assertj | mixed, 7,802 sites all bound, 14 syntactic files | assertj-core-groovy and -kotlin are modules only a Maven profile activated by `<jdk>(,24)</jdk>` adds; the import leaves them out, so their files sit outside every member and nothing compiles them |
| guava | mixed, 610 sites (601 bound, 9 declared), 1,644 syntactic files | `android/` is a second Maven reactor (outside every member); guava-gwt is outside the scoreboard's `-m` (never built); the two `module-info.java` files are excluded from guava's default compile, so they waited "for the next build" forever |
| mockito | mixed, 2,041 edges (672 bound, 1,344 ambiguous), 104 syntactic + 6 unread | 21 of 22 members outside the scoreboard's `-m mockito-core` (never built); buildSrc's Kotlin outside every member; then 832 ambiguous edges: `import static org.mockito.Mockito.mock` (8 overloads), where javac resolves no single element, so the syntactic tier's name match at the import stayed beside the exact facts |
| hoplite | mixed, 21 sites all bound, 89 syntactic + 86 unread | 20 of 24 members outside the scoreboard's `-m` (never built) |
| spock-example | exact, 3 sites, 3 inferred | `def pub = new Publisher()`: dynamic Groovy, called by name at run time; the Java-only jk says the same (below) |

Fixed (each with a test that fails on main's code):

1. A member no build planned, whose pack gives a sibling exact facts with its builds, is named
   (`View.Unplanned`: the note says "N files of members …, which no build here compiled yet",
   status "not built here yet") and compiled by the idle-only background build a question starts
   (the one that compiled skipped tests: it yields to any job, compiles tests and runs none); facts
   are not fresh for it (`TestUnplannedMembers`, `TestTestCompilesUnplannedMembers`,
   `TestJavaGraphUnplannedMember`: on main the fixture's answer stays mixed for 3 minutes).
2. A code file outside every member of a planned workspace is one no build compiles: named as
   read by a parser only, not against completeness (`TestOutsideEveryMemberIsNoBuild`).
3. A code file a passing compile read the directory of and left out (no report covers it, a report
   of its member covers its directory or below, written after the file changed) is one no build
   compiles (`TestLeftOutByTheCompileIsNoBuild`; guava's `module-info.java`, guava-gwt's
   super-source).
4. A member whose planned build wrote no facts (a failed compile) is named in the note, with how
   jkd's background compile of it ended (`TestUnwrittenMembers`, `TestTestCompilesFailedOver`).
5. The usages answer carries its completeness line (`completeness`: what it lacks, by file) in the
   result and the `-O jsonl` summary, whatever the budget cut from the text.
6. Java facts: a static import of a member name is an import fact of each static member of that
   name (overloads, inherited ones), up to 8 (the linker's `MaxAmbiguous`, past which the
   syntactic tier links the name to nothing); without the cap assertj's 109 `assertThat` overloads
   made 174,640 import edges, its answer 11.8 s and jkd 762 MiB (`GraphFactsTest`,
   `TestJavaGraphStaticImportOverloads`: on main's pack 3 ambiguous import rows, not complete).

After, the same harness on this branch's tip (Java pack assembled from it), one run each on
The second quiet box, 2026-12-01 03:01–03:41 UTC. **Loads 3–11**: another worker's guava suite ran in
the neighbouring container on the same host throughout (guava's own test step took 1,568 s
here against 738 s before). Time to answer is from the first ask after `jk test`; peaks are sampled
every 250 ms while asking (the background compile a question starts included). Before: the
reproduction on main's product, quieter (loads 1–2.7), jkd's resident set sampled once per ask.

| project | before: answer after 2 min (asks) | after: answer | time to it (asks) | verified sites | jkd peak, MiB (before) | tree peak, MiB |
|---|---|---|---|---|---|---|
| assertj | mixed, not complete (23) | exact, complete | 3.9 s (1) | 8,394 of 8,394 (static imports now bound; was 7,802) | 144 (167) | 475 |
| guava | mixed, not complete (24) | mixed, not complete: 4 guava-gwt files whose compile fails (JK-XZP48), named with the background compile's outcome | — (23) | 601 of 601 counted (9 declared edges were in `android/`, now no-build) | 342 (163) | 573 |
| mockito | mixed, not complete (25) | exact, complete (21 members compiled in the background, 20.5 s) | 21.6 s (5) | 1,578 of 1,578 (was 672 bound, 1,344 ambiguous) | 101 (86) | 1,006 |
| hoplite | mixed, not complete (25) | exact, complete (the question's 2 members first, 12.3 s; then 20, 68.5 s) | 70.7 s (15) | 26 of 26 (was 21) | 81 (53) | 1,807 |
| spock-example | exact, 0 of 3 verified | unchanged: dynamic Groovy (`def` receivers), matched by name | 0.02 s (1) | 0 of 3 | 36 (37) | 400 |

The Java-only jk 0.60.0, the same question once after its test step (same box, run 5 of this
branch): assertj 12.9 s, "Usages of Assertions.assertThat() (2 overloads): 67 in main sources,
4052 in tests. Not complete: dynamic Groovy (3 sources …)" (its test compile had failed); mockito
5.5 s, "6 in main sources, 0 in tests", not complete (dynamic Groovy); spock-example 1.5 s, "0 in
main sources, 0 in tests", not complete (dynamic Groovy); guava and hoplite: its build fails (no
answer). Its first graph question on these trees is 1.5–12.9 s; the Go jk's is 0.02–3.9 s where no
member is left to compile.

Losses: guava's jkd peak 342 MiB and assertj's tree peak are over the 200 MiB jkd target while
asking (the before figures were sampled once per ask, so the comparison is not like for like);
hoplite's tree reaches 1.8 GiB while jkd compiles its twenty Kotlin members in the background
(idle-only, it yields to any job). Not fixed here: guava-gwt's compile (JK-XZP48: the import dropped
the POM's compiler `<excludes>`; branch `importfacts`, above, imports them and guava-gwt compiles;
guava's answer is not re-asked with both; after the rebase onto it a file `exclude-src` leaves
out, and a package it leaves out whole, are classed no-build and found by `jk code find`,
`TestJavaExcludedSourceIsNoBuild`); assertj's profile modules (the import does not activate a
`<jdk>` profile); spock-example's dynamic Groovy; `[multi-release]` source roots get no facts
(assertj's `src/main/java9/module-info.java` is counted no-build).

## Branch `quarkus`: the Quarkus battery carried (2026-12-01, worker S42)

The workstation (24 cores, 30 GiB), one run each, other workers beside, load 1.6–2.5 (scoreboard run
4–5). Fresh private homes and empty stores for every system; wall and peak are the summed resident
memory of every process of that home, sampled every 250 ms (`/var/tmp` sampler for the jk-examples
and release-25 rows, `TestRealProjects`' own for the scoreboard row). "lock+build" for the Go jk is
`jk lock` (every download, the extensions' closure asked of Quarkus's resolver) then `jk build`;
the Java-only jk's `jk build` does both. Every `jk build` runs the unit tier. "edit" is one string
literal changed in a resource class, then `jk build` (compile, augmentation, jar, tests).

| project | system | lock+build | build peak | first `jk test` | edit + build | edit peak |
|---|---|---|---|---|---|---|
| jk-examples quarkus-rest (Quarkus 3.40, Java 25) | Go jk | 32.7 + 8.0 s | 1.57 GiB | 1.0 s (cached) | 4.6 s | 1.42 GiB |
| | jk 0.60.0 | 28.2 s (its committed lock kept) | 2.56 GiB | 0.3 s (cached) | 4.9 s | 2.26 GiB |
| getting-started at release 25 (Quarkus 4.0.1) | Go jk | 23.8 + 7.5 s | 1.41 GiB | 2.8 s (re-run) | 4.6 s | 1.32 GiB |
| | jk 0.60.0 | 32.2 s | 2.07 GiB | 0.3 s (cached) | 4.9 s | 1.48 GiB |
| quarkus-getting-started (scoreboard, Java 21; two runs) | Go jk | 28.4–29.3 s (import's lock included) | 780–926 MiB | 3.9–4.0 s, 2/0/0 | — | — |
| | Maven 3.9.11 | 35.6 s (`package`) | 685 MiB | 5.2 s, 2/0/0 (`test`) | — | — |
| | jk 0.60.0 | fails: the closure fork runs the plugin's Java 25 classes on the project's JDK 21 | | | | |

- **Memory: met.** Every Go jk peak is below the Java-only jk's for the same work (build 1.41–1.57
  against 2.07–2.56 GiB, edit 1.32–1.42 against 1.48–2.26 GiB). Alive at the Go jk's build peak:
  jkd (50 MiB), the pack host, the javac worker, the augmentation's fork and the test JVM (java,
  1.3–1.5 GiB together); at the Java-only jk's, its one engine JVM. Against Maven the scoreboard
  build peak is a loss, 780–926 against 685 MiB; the test peak a win, 806–882 against 911 MiB.
- **Wall.** The edit-and-build loop is faster (4.6 against 4.9 s on both). The cold path where
  both resolve from nothing (getting-started at 25) is 31.3 against 32.2 s. On quarkus-rest the Go
  jk's 40.7 s against 28.2 s is not the same work: jkd relocks from the manifest (the Java-only
  jk's lock is not a lock jkd reads) where the Java-only jk kept its committed one. **Loss:** the
  first `jk test` after a build re-runs a suite that listed the environment's names (2.8 s against
  0.3 s cached), as on every project since tests key the names they read; the second is cached
  (0.26 s, equal).
- jk-examples `TestJavaDayOneExamples` on 02-services/quarkus-rest: rewrite, lock, build (27.4 s),
  test (3 cases), `jk test -g` (8 cases, `@QuarkusTest` on a Dev Services PostgreSQL in Podman,
  9.1 s), guard, image pass; `jk run` exits 1 as under the Java-only jk (the `%prod` profile needs
  `DATABASE_URL`).
- **Self-host** (`TestSelfHostJavaTree`, both locks, the gate's two runs, the second on tip
  `a171e5f2`, load 8.8 and 9.5): cold 36.9 and 36.7 s, tree peak 2,110 and 2,225 MiB (the host
  2,156 MiB at the peak), warm no-op 0.38–0.39 s, body edit 0.44–0.45 s, ABI edit 10.2–10.3 s.
  Against the last recorded run (cold 37.3 s, 1,643 MiB at load 8–9) the walls are level and the
  **tree peak is higher**; the tree builds one more member now (`plugins/quarkus`, its bootstrap
  closure on the compile classpath), and the pack's own planning adds nothing for a member without
  a `[java.quarkus]` table, but no A/B against main was run on a quiet machine, so the cause is
  not shown.

## Branch `testmem`: what is alive at a test step's peak, and where guava's wall goes (2026-12-01, worker S39)

Tickets JK-EGXNS (test-step peaks over the project's own tool and the Java-only jk) and JK-6P4WT
(guava's test wall). Every figure below is a process tree: `JK_E2E_SCOREBOARD_TRACE=1` (new on
this branch) writes each step's processes every 250 ms with their command lines, and the guava
runs used the same sampler around `jk test` plus JFR on the host and on guava-tests' JVM for 90 s.
Machines: this box (30 GiB, 24 threads; the scoreboard runs pinned to 7 CPUs with `taskset`, other
workers beside it) and the quiet box (7 CPUs by cgroup, about 20 GiB; another worker's runs
beside some of them: loads stated). Single runs unless said.

**What held each peak on main** (`88709581`, this box, 7 CPUs):

| project | jk test peak | alive at jk's peak | own tool's peak | alive at its peak |
|---|---|---|---|---|
| commons-io | 2,378 MiB at 1.8 s | Checkstyle 1,075 + SpotBugs 678 + two lint plugin JVMs 113 (all from the *failed* build before) + host 437 + jkd 59 | 657 MiB | Maven 530 + one Surefire fork (`-Xmx25M`) 127 |
| commons-collections | 1,925 MiB | two test JVMs 1,057 + 521 (2 GiB ceiling each) + host 273 + jkd 57 | 1,658 MiB | fork 1,149 + Maven 508 |
| jackson-core | 2,092 MiB | test JVMs 1,190 + 530 + host 313 | 3,037 MiB (2,214 vs 1,997 on the second quiet box) | fork 2,434 + Maven 602 |
| gson | 996 MiB at 2.5 s | host 679 compiling the tests (`build -S` compiles none) + test JVMs 254 | 644 MiB | Maven 301 + fork 343 (its run stops at test-jpms: less work) |

Without the lint JVMs commons-io's step is 600–700 MiB all through (host 260, three per-class
JVMs of about 110 MiB, jkd 50), Maven's figure, in 107 s against Maven's 220 s. The rest is two
test JVMs where Maven forks one (the cold split, as the Java-only jk's: halving it would lose the
wall, commons-collections 46 against Maven's 126 s and the old jk's 59) each growing toward its
2 GiB ceiling at G1's pace and keeping what a gigabyte test committed.

**guava on main** (the quiet box, quiet, loads 1–3, 762 s; the first run at loads 3–9, 932 s):
the step is guava-tests' test compile (37–49 s: `build -S` compiles no tests, Maven's
`-DskipTests package` did), guava-testlib's JVM (359 s, 559 s of CPU) beside guava-tests' (683 s,
800 s of CPU), then 33–43 s after the last JVM ends: the host writing 864k results (4 s) and jkd
reading, journaling and sending them (30–38 s at 0.7 of a core). Maven: guava-testlib 105 s then
guava-tests 372 s in one fork each. Peak 4,950 MiB: both test JVMs (1,780 + 1,779, guava's own
`-Xmx1536M`) and the host at 1,321 MiB. JFR on guava-tests' JVM: **57% of its samples were jk's
listener, 42% parsing unique ids** (`UniqueId.parse` for every start and finish, then the Vintage
walk's backtracking pattern over every segment of a dozen-deep suite), 11% writing the protocol,
16% the tests themselves; the host's two output readers took 0.36 and 0.22 of a core (a third of
it the unique-id segment regex), and its G1 marked concurrently for 59 s of CPU: a full collection
mid-run left **488 MB live, 1.7 million strings** (the parent id of every case, kept to spot a Spock
data-driven feature). On a loaded box where jkd leased the host 1.2 GiB the host ran out of heap at
387 s and the whole step ran again on a doubled host. The JUnit Platform's own JFR events (one per
test) were recorded into the suites' reads recording too.

**Changes**, each with its test (`PluginForkTest`, `LauncherPathTest`, `JUnitUniqueIdsTest`,
`TestWatchTest`, `SuiteReadsTest`, `CaseRunTest`, `TestJvmsTest`, `GradleModelQueryTest`): the
Gradle import compiles a build's Kotlin logic in Gradle's own daemon; a cancelled plugin step kills its
fork and the tools it started; a start event carries the id, display name and type unparsed and a
Vintage id skips the platform parse, its walk reading from the innermost segment without a regex;
the recording turns the JUnit Platform's events off; the host forgets a parent when its container
ends, shares container names in the spool and reads segments by hand; test JVMs whose heap the pack
plans and the lint tools' JVMs run with `-XX:GCTimeRatio=4 -XX:MinHeapFreeRatio=10
-XX:MaxHeapFreeRatio=30` (same ceilings).

A/B of those collector settings (the quiet box, two rounds alternating, loads 3–8, test step):

| | commons-collections: peak, wall | jackson-core: peak, wall |
|---|---|---|
| as main | 2,100 / 1,806 MiB, 74.7 / 80.9 s | 2,109 / 2,057 MiB, 25.3 / 23.2 s |
| free ratios only | 1,561 / 1,673 MiB, 61.8 / 68.9 s | 2,085 / 2,220 MiB, 24.5 / 26.2 s |
| `GCTimeRatio=4` and free ratios | 1,464 / 1,499 MiB, 67.3 / 75.8 s | 1,602 / 1,633 MiB, 25.9 / 20.3 s |

commons-collections' build with its `[java.lint]` (Checkstyle's JVM), as main and with the
settings: 1,273 / 1,237 against 1,001 / 1,015 MiB, 19.5 / 17.3 against 17.1 / 17.7 s. On guava,
whose suites set their own heap, the settings made guava-testlib's JVM take 503 s of CPU where
367 sufficed, for the same 1.8 GiB: a suite's own `-Xmx` keeps its build's settings.

**guava after** (the quiet box, loads 1–5): **594 s against main's 762, peak 3,393 against 4,950
MiB** (Maven on the same box, the scoreboard's reference arm: 473.7 s, 4,591 MiB, guava-testlib
1:29 and guava-tests 6:20 min). guava-testlib's JVM 175 s (295 s of CPU, was 359
and 559), guava-tests' 519 s (660 s of CPU, was 683 and 800), the host 345 s of CPU (was 565) and at
most 959 MiB (was 1,647), 114 MB live after the same mid-run collection; the same 1,724,299 cases.
JFR on guava-tests' JVM now: the listener 17–22% of samples, unique-id parsing 3%, Vintage
discovery 45% (58% of that is the suites' own `suite()` methods building JUnit 3 `TestSuite`s,
which Surefire's JUnit 4 provider pays too; the rest the Platform's Vintage descriptors and
reflection). **Still a loss of 120 s against Maven**: guava-tests' JVM 519 against Maven's 380 s,
its test compile in the test step (36 s), and jkd's 33 s reading the results after the JVM ends.
The tests themselves are not slower: the runner's class containers add up to 358 s in guava-tests
(Surefire's per-class times, both members: 416 s); the JVM's other 161 s are between classes, the
Vintage engine discovering each class through the Platform before it runs (guava-testlib: 29 s in
its classes, 175 s alive).

**The scoreboard's JVM rows again** (`TestRealProjects`, traced, the quiet box, fresh homes, one
project at a time, loads 0.2–4; Temurin 17.0.21 for the tests, 21.0.12.1 and 25.0.5, Maven 3.9.11;
the jk arm on main's pack first, then this branch's pack with the project's own tool and the
Java-only jk 0.60.0). Test step, peak and wall; † a failing step (it did other work):

| project | jk on main | jk on this branch | own tool | Java-only jk | at jk's peak now |
|---|---|---|---|---|---|
| commons-io | 1,733 MiB, 175.3 s | **718 MiB**, 169.1 s | 601 MiB, 305.8 s | red | host, three per-class JVMs (`-Xmx25M`), jkd |
| commons-collections | 1,890 MiB, 62.8 s | **1,450 MiB**, 58.8 s | 1,953 MiB, 118.4 s | 2,222 MiB, 61.5 s | two test JVMs and the host |
| jackson-core | 2,182 MiB, 18.8 s | **1,582 MiB**, 18.2 s | 2,100 MiB, 25.2 s | red | two test JVMs and the host |
| gson | 910 MiB†, 16.1 s† | 1,029 MiB†, 14.9 s† | its build failed here | red | the host compiling the tests (754 MiB), two test JVMs |
| commons-lang | 2,226 MiB†, 94.4 s† | 2,296 MiB†, 93.7 s† | 2,046 MiB†, 218.3 s† | 2,563 MiB†, 92.7 s† | the suite's own `-Xmx1G` JVMs (no change applies) |
| assertj | 2,074 MiB, 45.5 s | 2,053 MiB, 44.6 s | 2,424 MiB, 59.3 s | 2,461 MiB†, 51.8 s† | assertj-core-tests' JVM 1,245, host 728 |
| mockito-core | 1,698 MiB, 46.5 s | **1,197 MiB**, 42.4 s | its build failed here | red | host and test JVMs |

Build step (`build -S`, `[java.lint]` included where the import's builds): commons-lang 1,737 →
1,631 MiB (Maven's `package`, which lints nothing, 1,352; its lint JVMs 783 + 533 + 287 → 434 +
344 + 337 MiB), commons-collections 1,295 → 1,009 MiB (Maven 858), mockito 1,394 → 1,399 MiB (the
Java-only jk 1,413 here): mockito's peak was a Kotlin compile daemon (1,210 MiB) that `jk import`'s
Gradle model query started (mockito's build logic is Kotlin) and that outlived it into the build.
The query now compiles it in Gradle's own single-use daemon (`kotlin.compiler.execution.strategy
=in-process`): mockito's build **450 MiB** (12.6 s), its import 3,199 / 3,113 → 2,116 MiB at the
same wall (109.5 / 106.1 → 109.1 s), its test 1,395 MiB (a third run; 1,197 and 1,698 above).

## Branch `import2`: which JDK `jk import` reads a Maven build as; Surefire's `jdkToolchain`; jar and source-set excludes (2026-12-01, worker S44)

Tickets JK-JADQ7, JK-REZ06, JK-7Q6WE, JK-FH06R. The workstation (24 cores, 30 GiB), the real binaries
from this branch, the pack assembled from it, private homes and stores, `~/.jdks` linked (temurin
17, 21, 25, 26, 27), every heavy step under `/var/tmp/jkd-heavy.lock` (other workers' gates queued
beside it). Single runs; one-minute load in brackets. Before: main `5d88f462` through the same
binaries (the imports and the guava-gwt jar on the workstation this session; assertj's figures are main's
last scoreboard row, the second quiet box, Maven on temurin-21).

**The rule** (`ImportJdk`): the runtime the project names (`.sdkmanrc` `java=`, `.java-version`,
`.tool-versions` `java`), else the oldest LTS at or above every compiler level and enforcer
`requireJavaVersion` lower bound its modules declare (a module a `<toolchains>` JDK compiles does
not count) and 17, held under an enforcer upper bound. Never the JDK the pack host runs on, nor the
JDKs installed here. `<jdk>` activations, `${java.version}` and `${java.specification.version}`
see it; the report's first line says which JDK and why, and the profiles an import JDK, the OS or a
property activated (an ancestor's once, with its coordinates). The proposed "newest installed LTS"
was rejected on the evidence: on this machine it is 25, which is the very cause of JK-JADQ7
(assertj's `(,24)` modules out) and JK-REZ06 (commons-parent's `[21,)` Checkstyle 13.4.0).

| what | before (main) | after (this branch) |
|---|---|---|
| assertj: JDK evaluated as | the pack host's (25) | 21 (`assertj-tests`' `maven.compiler.release` 21; its CI builds on 21) |
| assertj: members | 10 (no groovy, kotlin, osgi) | 13: `assertj-core-groovy`, `-kotlin`, `-osgi` added, as Maven on 21 builds them |
| assertj: `jk import` | 4.1 s (2.7, the second quiet box) | 4.0 s (3.5): the reactor is walked twice (once on 17 to read its levels) |
| assertj: `jk build -S` | green, 23.2 s (2.5) | green, 13 members, 21.3 s (3.2), peak 795 MiB |
| assertj: `jk test` (passed / failed / skipped) | 20,511 / 0 / 36 | 20,480 / 24 / 45, 34.3 s (2.8), peak 3,289 MiB |
| assertj: Maven on temurin-21 (same run) | 20,498 / 0 / 46 | 20,498 / 0 / 46; build 142.8 s (5.5), test 42.8 s (1.3) |
| assertj: graph, `Assertions.assertThat` | exact, complete, 8,394 sites (`graphdone`) | exact, **not complete**: 8,405 bound + 291 ambiguous, all in `assertj-core-groovy`'s 3 Groovy files; 2.1 s, 1 ask, jkd 162 MiB |
| commons-io: imported `checkstyle-version` | 13.4.0 (`java-21-up` of commons-parent, read on 25) | 12.3.1 (`java-17-20`, read on 17, as Maven on 17) |
| commons-io: `jk build -S` as imported (lint included) | — | green, 20.5 s; Checkstyle 4.0 s, PMD 2.1 s, SpotBugs 5.8 s steps |
| guava: JDK evaluated as | 25 | 17 (`<target>` 8, the toolchain's 24 compiles and does not count) |
| guava-tests: tests' JDK | temurin-25.0.4.1 (`jdk = { version = "24" }` read as the tests' line) | temurin-17.0.20.1: `[java.test] jdk = 17` from Surefire's `jdkToolchain` = `${java.specification.version}`; `[java] jdk` 24 stays the compile's |
| guava-gwt jar | 36 entries, with `ForceGuavaCompilation.gwt.xml`, `ForceGuavaCompilationEntryPoint.java`, `DummyJavadocClass.java` | 33 entries, none of the three (`[java.jar] exclude` from the jar plugin's `<excludes>`) |
| Gradle `sourceSets { main { java { exclude(…) } } }` | not imported: the excluded file compiled and failed the build | `[java.build] exclude-src`; the build passes (`TestJavaImportGradleBuild`) |

assertj's counts module by module against Maven's on 21: equal everywhere (groovy 5, kotlin 14/2,
junit4 5, spring-boot 2, testng 5, core-tests 2,785/4, guava-tests 366, performance 2/11) but three:
- `assertj-core`: 17,341 cases against Maven's 17,343, 27 skipped against 29: jk runs its tests on
  17 (its level 8, the runner's floor), Maven on the JDK it runs on (21); not changed here.
- `assertj-core`'s 24 failures are all `Convert_Junit_Assertions_To_Assertj_Test` and
  `Convert_Junit5_Assertions_To_Assertj_Test` (12 each): the known race of the two writing one temp
  file when the suite is split over JVMs (JK-MRAHG, `docs/design/leases.md`), not a new member's.
- `assertj-core-osgi`: Maven's Surefire skips it (`<skipTests>`; its tests run inside an OSGi
  framework under bnd-testing at `integration-test`); jk runs its 7 cases on the class path (6
  pass, 1 skipped). The import reports the skip ("maven-surefire-plugin skips tests: not
  imported").

Losses: the graph answer on assertj is no longer complete (Groovy calls to the overloaded
`assertThat` are matched by name: a follow-up), assertj-core's two cases on 17, and the import's
second reactor walk (within noise here: 4.0 s).

**Self-host** (`TestSelfHostJavaTree`, both locks, one run at the tip, load 13 against 8–9 for the
last the workstation run): cold 36.5 s (37.3), warm no-op 0.34 s (0.35), body edit 0.47 s (0.47), ABI edit
10.2 s (10.3); tree peak 1,994 MiB against 1,643 MiB: a loss on this run, at a higher load, with
nothing of this branch on the self-host build's path but the `[java.test] jdk` read (the tree's
manifests set none).

## Branch `together` (2026-12-01): classes that pass only apart from the split (JK-MRAHG, JK-PAVYR)

`TestRealProjects/assertj` with `JK_E2E_SCOREBOARD_RETEST=1` (a fresh home per run, then `jk test
--rerun` on the same home), the workstation (24 threads, 30 GiB, other workers beside; load at
each step in brackets), single runs, Temurin 17.0.20.1 / 21.0.12.1 / 25.0.4.1 for the tests. Main's
pack is `main@2097b56e`'s assembled pack (the race is the same on `0552c2ce`); this branch's pack
is the worktree's. Test step wall, tree peak and counts (Maven 20,498/0/46; the scoreboard row's
44.8 s and 2.9 GiB are the quiet box's, not comparable with this machine's):

| run | first test | second test (`--rerun`, same home) |
|---|---|---|
| main 1 | 29.6 s, 2,894 MiB, **20452/27/42** (1.7) | 20.7 s, 3,486 MiB, **20398/81/42** (4.3) |
| main 2 | 29.7 s, 2,617 MiB, **20449/30/42** (3.4) | 21.0 s, 3,501 MiB, **20397/82/42** (4.3) |
| this branch 1 | 34.0 s, 3,196 MiB, 20479/0/42 (5.7) | 24.4 s, 3,320 MiB, 20479/0/42 (6.4) |
| this branch 2 | 34.0 s, 3,204 MiB, 20479/0/42 (2.6) | 24.6 s, 3,321 MiB, 20479/0/42 (5.0) |
| this branch 3 | 33.7 s, 2,749 MiB, 20479/0/42 (12.2) | 24.0 s, 3,313 MiB, 20479/0/42 (10.3) |

The race hit every test run on main's pack (4 of 4) and every first run on this branch (3 of 3:
both converter classes failed in the split, 22–35 of their cases, then passed when run apart, the
diagnostic naming both); no second run reran anything (the two classes were kept apart from the
start, said). Every failure on main's side is those two classes
(`org.assertj.scripts.Convert_Junit_Assertions_To_Assertj_Test` and `…Junit5…`). Totals match
(20,521 cases each side).

After the rebase onto main `5b35188b` (branch `import2`'s Groovy, Kotlin and OSGi members of
assertj), main's pack assembled from that commit against this branch's tip, the same machine:

| run | first test | second test (`--rerun`, same home) |
|---|---|---|
| main `5b35188b` | 34.4 s, 3,246 MiB, **20476/28/45** (5.3) | 21.0 s, 4,990 MiB, **20431/73/45** (6.6) |
| tip 1 | 38.3 s, 3,453 MiB, 20504/0/45 (5.0) | 25.6 s, 5,269 MiB, 20504/0/45 (6.7) |
| tip 2 | 37.8 s, 3,076 MiB, 20504/0/45 (10.3) | 26.1 s, 5,236 MiB, 20504/0/45 (9.7) |
| tip 3 | 37.4 s, 3,108 MiB, 20504/0/45 (14.8) | 26.1 s, 5,350 MiB, 20504/0/45 (13.2) |

Maven 20,498/0/46. The race hit main's both runs and every first run here (3 of 3); no second run
reran. The second runs' peak (about 5 GiB, 14–15 Java processes at it) is `import2`'s added
members' test JVMs at once, on main as here.

**Loss: about 4 s of wall per run.** A first run pays for the rerun (one JVM, the two classes,
about 4 s: 29.6–29.7 → 33.7–34.0 s); every later run pays for running the two classes after the
other JVMs instead of beside them (20.7–21.0 → 24.0–24.6 s). Main's figures are red runs. Peaks
unchanged within noise. A suite without failures pays one file read. A follow-up (keep the classes
together in one JVM beside the others, apart only if that still races) could win the 4 s back.

**Self-host** (`TestSelfHostJavaTree`, both locks, one run at the tip, load 8–13): cold 36.6 s
(`import2`'s 36.5), warm no-op 0.39 s (0.34), body edit 0.44 s (0.47), ABI edit 9.8 s (10.2),
body edit after the idle-out 1.3 s; tree peak 2,052 MiB against 1,994: within this machine's noise,
nothing of this branch on the build's path.

## Branch `batteries2`: Hibernate and JavaFX carried (2026-12-01, worker S49)

The workstation (24 cores, 30 GiB), one run each, other workers beside: the jk 0.60.0 runs at load
3.2–3.6, the Go jk's at 4.5–9.5 (a noisy single run; no claim rests on a small difference). Fresh
private homes with empty stores, the jk-examples scenarios as on branch `go-jk-pins`; JAVA_HOME
Temurin 25.0.4 for both. Wall is the command's; peak is the summed resident memory of every process
of that home, sampled every 250 ms (`/var/tmp` sampler). The Go jk's cold path is `jk lock` then
`jk build` (the scenario's committed lock is jk 0.60.0's, which jkd does not read); jk 0.60.0's
`jk build` resolves and builds in one (it kept spring-boot-jpa-enhanced's committed lock and locked
javafx-desktop, whose lock is not committed). Every `jk build` runs the tests.

| scenario | system | cold lock + build | cold peak | tests | no-op build | `jk test` after | `jk run` |
|---|---|---|---|---|---|---|---|
| 02-services/spring-boot-jpa-enhanced | Go jk | 4.5 + 6.6 s | 762 MiB | 6/0/0 | 3.2 s (tests re-run) | <0.1 s | `/articles` answers |
| | jk 0.60.0 | 17.9 s | 1,966 MiB | 6/0/0 | 0.2 s | 0.2 s | `/articles` answers |
| 04-clients/javafx-desktop | Go jk | 2.4 + 2.4 s | 518 MiB | 3/0/0 | <0.1 s | <0.1 s | "Unable to open DISPLAY" (no display here) |
| | jk 0.60.0 | 6.6 s | 808 MiB | 3/0/0 | 0.1 s | 0.1 s | "Unable to open DISPLAY" |

- **Memory: met.** Both peaks are below jk 0.60.0's for the same work (762 against 1,966 MiB; 518
  against 808 MiB). Alive at the Go jk's build peak: the pack host (373 / 318 MiB), the test JVM
  (332 / 145 MiB), jkd (44 MiB) and the client; the enhancer's fork (on the javac slot, 704 MiB
  leased) had ended. At jk 0.60.0's: its engine (312 MiB), three plugin worker JVMs at once
  (604, 494 and 356 MiB) and a Byte Buddy attacher (154 MiB).
- **Wall: met on the cold path** (11.1 against 17.9 s; 4.8 against 6.6 s). **Loss:** the second
  `jk build` of spring-boot-jpa-enhanced re-runs its 6 tests (3.2 s against 0.2 s): every step but
  the tests replays, `hibernate-enhance` among them, and the suite, which lists the environment's
  names, runs again as on every project since tests key the names they read (as noted for Quarkus).
- At rest, 30 s after the last command: jkd (43–45 MiB) and the pack host (233–243 MiB, idling out
  after its 10 minutes); no fork or test JVM.
- `TestJavaDayOneExamples` on both: rewrite, lock, build, test and guard pass; spring-boot-jpa-enhanced's
  `jk run` serves (Started JournalApplication in 2.0 s); javafx-desktop's stops at "Unable to open
  DISPLAY" from module `javafx.graphics`, loaded from `target/launch/modules/`, as jk 0.60.0's does.
- On main (`5b35188b`) both scenarios fail every step with exit 6, "not built: the [hibernate] /
  [javafx] battery (jk's … plugin) is not supported by the Java pack yet".
- **Self-host** (`TestSelfHostJavaTree`, one run in the verification at tip `b18b2128`, load 12.5):
  cold 37.0 s, tree peak 2,134 MiB (the host 2,071 MiB at the peak), warm no-op 0.39 s, body edit
  0.49 s, ABI edit 10.2 s. The tree builds two more members (`plugins/hibernate`, 2 classes;
  `plugins/javafx`, 1 class; their compile classpath is the plugin SDK, Hibernate and H2 are test
  dependencies the self-host build does not compile). Against the last clean A/B on this box at
  load below 2.5 (36.5–36.6 s, 1,983–2,052 MiB) the wall is level and the peak 82–151 MiB higher,
  at five times the load; no quiet A/B was run, so whether the two members cost anything at the
  peak is not shown.

## Branch `board2`: the clean scoreboard on main `60b6e0ed` (2026-12-01, worker S52)

`TestRealProjects`, all eighteen, every system (Go jk, the project's own tool, the Java-only jk
0.60.0), traced (`JK_E2E_SCOREBOARD_TRACE=1`), one project at a time from fresh private homes on
The second quiet box (7 CPUs, about 20 GiB, nothing else running: idle at the start, loads 1–5 for the
JVM rows, 1–8 for the Go rows), 2026-12-01 08:44 – 10:16 UTC; Maven 3.9.11, Temurin 17.0.21,
21.0.12.1 and 25.0.5, Gradle `--no-scan`. The table is `docs/scoreboard.md`'s, rendered by
`TestRealProjectsTable`; **one run each**, no harness change. The test step, Go jk / own tool /
Java-only jk (`96a567b8`'s run of 2026-11-30 in brackets where it moved beyond noise):

| project | test wall, s | test peak, MiB | cases, Go jk (own tool) |
|---|---|---|---|
| commons-lang | 95.1† / 167.2† / 92.0† | 2,244 / 2,343 / 2,467 | 85478/9/15 (85475/9/17) (was 85477/10/15) |
| commons-text | 16.8 / 27.8 / 19.3 (18.5 / 28.3 / 17.8) | 2,374 / 3,116 / 3,159 | 1832/0/6 (1833/0/5) |
| commons-io | 168.2 / 297.9 / red | 737 / 599 / — (1,754 / 622) | 6274/0/26 (6274/0/26) |
| commons-collections | 58.0 / 119.1 / 59.0 | 1,506 / 1,750 / 2,265 (1,802 / 1,585) | 17949/0/82 (17949/0/75) |
| gson | 14.8† / 9.1† / red | 1,073† / 549† / — | 4631/2/19 (4621/0/19) |
| jackson-core | 18.3 / 29.2 / red | 1,626 / 2,207 / — (2,214 / 1,997) | 1472/0/2 (1472/0/2) |
| assertj | **54.3** / 60.0 / 48.3† (44.8 / 60.2) | 2,318 / 3,308 / 2,668† (2,972) | 20504/0/45 (20498/0/46) (was 20511/0/36, 10 members) |
| guava | 588.8 / 474.2 / red (744.3† / 474.1) | 3,729 / 4,526 / — (5,143 / 4,656) | 1723780/0/519 (1723780/0/519) (was 1723824/8/520) |
| spring-petclinic | 10.3 / 16.5 / 12.2 | 836 / 949 / 1,636 | 77/0/3 (77/0/0) |
| quarkus-getting-started | 5.3 / 6.4 / 5.9 (not built) | 648 / 631 / 991 | 2/0/0 (2/0/0) |
| mockito-core | 46.5 / 72.9 / red | 1,379 / 5,090 / — | 2213/0/74 (2199/0/75) (was 2213/1/74) |
| hoplite | 17.3† / 22.1† / red | 2,120† / 3,221† / — | 263/4/0 (263/4/0) |
| spock-example | 2.4 / 6.6 / 4.6 | 572 / 986 / 1,178 | 40/0/0 (40/0/0) |

The Go rows (test wall, Go jk / `go test`): cobra 3.1 / 2.9 s, go-sqlite3 29.4 / 29.2, sentry-go
4.4† / 4.2†, caddy 16.0† / 14.6†, helm 45.0 / 42.9 (`go test` green on helm this time); build
cobra 4.5 / 4.0, go-sqlite3 29.5 / 28.6, sentry-go 8.4 / 8.2, caddy 35.8 / 34.3, helm 47.1 / 45.2 s.
Every row builds as imported, guard is green on all eighteen, no row is red where its own tool is
green. The one regression beyond noise is assertj's test wall (+21%): 13 members now (fix 43), the
critical path assertj-core's test compile (30.7 s) then its test (20.5 s), with
assertj-core-kotlin's test compile (16.4 s) beside it; whether the Kotlin compile slows the core's
is unread. jkd stayed at most 180 MiB resident over guava's 1.7 million cases (scoreboard ticket
37 not seen). Losses, the three largest memory losses read from the traces, and the tickets
(60–62): `docs/scoreboard.md` "What this run says".

## Branch `testkeys`: the first `jk test` after `jk build` replays (2026-12-01, worker S50)

Tickets JK-AW9NE (the first test after a build ran again) and JK-BV59S (`TestJavaDebugTestJVM`'s
hang). The workstation (24 threads, 30 GiB), other workers beside, one run per cell, the one-minute
load in brackets. Fresh private homes and empty stores per system and project (network on, nothing
seeded); `env -i` with a private `HOME`; walls are the client's. Systems: **main** (`5b35188b`, its
assembled pack), **tip** (this branch before the rebase onto `60b6e0ed`, its pack), **old** (the
Java-only jk 0.60.0 that `packs/java/build-home.sh` pins). Script `/var/tmp/s50/scripts/measure.sh`
(removed with the scratch).

**Same work.** The old jk's `jk build` runs the unit tests (its `run-tests` task, 4 tests on the
fixture), as the Go jk's does (`java:test`); its `jk test` after it says "tests up-to-date". So
the comparison below is of the same suite, run once by the build, then asked for again.

Fixture: `e2e/testdata/javaapp` with a suite that reads a data file and looks up one variable
(`ReplayReadsTest`, the old jk's copy with its flat manifest). spring-petclinic at the scoreboard's
pin, imported, its H2 suite (the MySQL and Postgres Testcontainers classes removed, as the
scoreboard's Maven run excludes them; with them the suite fails without Docker and no system
caches a red run). Spring Boot lists the environment's names and reads values through the map.

| project | system | `jk build` (tests run) | first `jk test` | second `jk test` |
|---|---|---|---|---|
| fixture | main | 2.78 s | 0.44 s, **ran** (7.6) | 0.03 s, cached |
| | tip | 2.65 s | 0.03 s, cached (7.6) | 0.02 s, cached |
| | old | 6.24 s | 0.16 s, replayed (7.4) | 0.09 s, replayed |
| fixture, from clean (`test`, `test`) | main | — | 2.66 s, ran | 0.44 s, **ran again** (7.4) |
| | tip | — | 2.89 s, ran | 0.03 s, cached (6.9) |
| | old | — | 6.22 s, ran | 0.17 s, replayed (6.7) |
| spring-petclinic (H2 suite) | main | 30.1 s | 6.9 s, **ran** (6.8) | 7.3 s, **ran** (8.1) |
| | tip | 33.6 s | 0.46 s, cached (5.0) | 0.36 s, cached |
| | old | 22.1 s | 0.18 s, replayed (5.0) | 0.15 s, replayed |
| spring-petclinic, from clean | tip | — | 23.8 s, ran | 0.44 s, cached (3.7) |

- **Cause (main).** A test result's key held what earlier runs had recorded the suite to read
  (`TestInputs`: the variables as env inputs, the files' digest, the names token for a listing
  suite); a run that read anything its key did not hold reported `uncacheable` and jkd stored
  nothing. The record of reads only exists after a run, so the build's run was never stored and
  the first `jk test` ran again. On petclinic it took three runs: the build's found the listing,
  the next a value read through the map ("the tests read 1 input(s) their key did not hold yet"),
  the third said nothing of the kind, so it was stored (a fourth request was not run): main runs
  petclinic's suite three times where the old jk ran it once.
- **Fix (tip).** A two-level key in jkd: the worker reports what a run read beyond the planned
  key (`ExecuteResult.reads`), jkd values those reads now and stores the result under the planned
  key's material plus them, keeping the read set under the planned key; a lookup values each kept
  set again. The planned key holds none of what was discovered.
- **Against the old jk.** Every second request now replays, as the old's did. The replay's wall
  is 0.03 s on the fixture (old 0.16 s) and 0.36–0.46 s on petclinic (old 0.15–0.18 s: a loss of
  about 0.3 s on a replay there, jkd's plan of an imported Spring Boot member, not looked into).
  petclinic's build: 33.6 s against the old's 22.1 s on a cold home is a resolve and import
  difference, not this branch's (main 30.1 s; one run each).

**`TestJavaDebugTestJVM`'s hang (JK-BV59S).** Reproduced, and the cause is the test's JDWP client
racing the JDK's agent, not jk. The test connected, exchanged the handshake and closed at once.
With `suspend=y` the agent suspends every thread for the debugger when it reports the VM's start;
a detach resets the agent and resumes them. When the detach's reset ran before the start event's
suspend, the main thread stayed suspended in the agent's `initialize` (native stack:
`ThreadSelfSuspensionHandshake` under `enqueueCommand` under `initialize` under `cbEarlyVMInit`,
the JDWP listener back in `accept`, the JVM answering no `jcmd`), and every waiter above it waited
for ever: `jk` on `job/submit`, jkd on the worker execution, the pack host's `CaseRun` on the test
JVM's exit. The same with a bare `java -agentlib:jdwp=…,suspend=y` and a client that closes after
the handshake: 3 hangs in about 220 runs on this machine, quiet; with a client that reads the start
event, sends `VirtualMachine.Resume` and waits for its reply before closing, 0 in 300. Through jk,
`TestJavaDebugTestJVM` looped under 20 CPU burners (load 10–24): main's test hung at run 11 (the
stack above, from the hung run's test JVM); this branch's 100 of 100 passed, 4.3–4.5 s each. The
test now does what a debugger does, and has a minute after the attach, past which it logs each
home process's threads (state, kernel wait), a `jcmd` thread dump of each JVM that answers, and
jkd's log, then fails (that path was not forced).

**Self-host** (`TestSelfHostJavaTree`, both locks, one run at `245d4fc0`, load 8–11): cold 36.4 s,
tree peak 1,957 MiB, warm no-op 0.38 s, body edit 0.47 s, ABI edit 10.1 s, body edit after the
idle-out 1.3 s; against `together`'s last run (36.6 s, 2,052 MiB, 0.39, 0.44,
9.8 s) level. Its builds skip the tests (`build -S`), so nothing of this branch is on their path.

## Branch `noop`: the self-host no-op back under 0.34 s (JK-SDWVW, 2026-12-01)

The warm no-op (`selfhost.noop.wall`) read 0.33–0.34 s on every tip through `5d88f462` and 0.39 s
from `e550f696` (branch `quarkus`) on. A/B on the workstation under the heavy and self-host locks, each run
started when the 1-minute load was under 3 (it read 3–5 by the no-op), each tree with its own
assembled pack, rounds alternating:

| tip | warm no-op | its plan | no-op tree peak | body edit | cold |
|---|---|---|---|---|---|
| `5d88f462` (before quarkus) | 0.339 / 0.332 / 0.339 s | 124–132 ms | 1,327–1,643 MiB | 0.41–0.43 s | 35.5–36.3 s |
| `e550f696` (quarkus) | 0.385 / 0.377 / 0.383 s | 167–175 ms | 1,359–1,825 MiB | 0.41–0.44 s | 35.7–36.8 s |
| main `60b6e0ed` | 0.383 / 0.386 / 0.386 s | 173–177 ms | 1,330–1,588 MiB | 0.43–0.44 s | 36.0–36.4 s |
| this branch | **0.204 / 0.205 / 0.200 s** | **24–30 ms** | 1,343–1,462 MiB | 0.41–0.45 s | 35.9–37.6 s |

The step was real at low load and lay wholly in the plan (+46 ms; the actions' part, 213–215 ms,
was the same on both sides), and only on the first no-op after the cold build: later no-ops planned
in 16–17 ms on both. Timed by phase in a traced jkd (both sides run the same Go code):

- **Reading `jk-lock.toml`: 72 ms before, 127 ms after.** The cold build writes the lock, so the
  next build reads it again, and the TOML index asked go-toml's `Shape` for every key's position,
  which scans the file from its first byte each time: quadratic, and the Quarkus plugin's pinned
  closures grew the lock by a third (3,443 → 4,588 lines). Positions now come from a line index:
  a 312 KB lock reads in 7 ms (530 ms before), 1.26 MB in 26 ms (9 s). Guard:
  `TestParseLockIsLinear` (fails at 17×, passes at about 4×).
- **Plan-cache entries re-verified by content: 43 ms on both sides.** The tree is copied just
  before the cold build, so 45 entries' stamps were racy and the first no-op re-hashed the lock in
  each and re-listed every source directory (1,361). Entries with racy stamps are now checked once
  more in the background once the 2 s window has passed. Guard: `TestPlanCacheSettlesRacyInputs`.
- **Every output of the cold build hashed again: 7,110 files, 320 MB, on both sides.** An action's
  outputs are hashed the moment it writes them, inside the window, so their digests were not
  remembered and the next build hashed them all. Such files are now hashed again in the
  background after the window and remembered. Guard: `TestRacyDigestIsSettled`.

Not a cause: 45 members instead of 44, plugin forks or shape queries (a no-op from the plan cache
asks the host nothing; zero actions ran on both sides, all 133/136 steps `cached`), the packager's
declared outputs.

Left: outputs written in the cold build's last 2 s (the pack host's 57 MB zip, the engine's
assembly, the lib-dir jars: 277 files, 148 MB) are still racy for a no-op started at once, and
each back-to-back no-op in that window hashes them (the extra no-ops here, 0.14 s each, the 5th
0.11 s on the old tips once the window passed); by hand, seconds later, a no-op of this tree is
0.09 s.

## Branch `graph3`: the last three red graph cells (2026-12-01, tickets JK-GJY04, JK-9MPQK, JK-3NRXM)

The clean scoreboard (main `60b6e0ed`) left the graph column red on guava, assertj and
spock-example. Causes, from that run's kept `jk code status`, jkd log and answers, then reproduced
by e2e fixtures of the projects' own shapes, which fail on main's code (`cda85f77`, its pack
assembled from it, the second quiet box) exactly as the projects did:

| project | before (main) | cause |
|---|---|---|
| guava | mixed after 24 asks over 124 s: "2 files of member guava-gwt changed since its last build or did not compile" | guava-gwt is built by jkd's background compile, not the user's `-m`. Its main root `src` holds only the two files its POM excludes (`ForceGuavaCompilationEntryPoint`, `DummyJavadocClass`, imported as `[java.build] exclude-src`), so its main compile had no input; the one report written covered its two `test` files (status: "2 of 59 files exact"). The left-out rule of branch `graphdone` infers an exclude from a report covering the file's directory or root, and no report covered either; the old fixture had compiled files beside the excluded ones. Not the 2 s margin, not who built it. |
| assertj | exact, 8,696 sites, 8,405 bound + 291 ambiguous: not complete | 3 Groovy calls `assertThat(actual)` × 97 one-argument overloads. Groovy compiles them as `invokedynamic` on `Assertions`' class literal with the argument typed `Object` (`def actual = '''…'''`); the pack's class reader matched by name and arity only, and did not read argument types even where the call site declares them (`assertThat("lit")`). |
| spock-example | exact, 3 sites, all inferred: not complete, the cause unnamed | `def pub = new Publisher()` is a field typed `Object` (with a generated `setPub`): `pub.send(...)` is an `invokedynamic` on `Object`, left to the linker's name match. The answer said only "matched by name"; the Java-only jk says "dynamic Groovy". |

Fixed (each with tests that fail on main's code):

1. `member/read` carries `sourceFilters`: each source root's declared includes and excludes (the
   Java pack: `[java.build]`/`[java.test]` `include-src`/`exclude-src`, `.java` files). A file a root's
   filters leave out, and no other root takes, is one no build compiles from the member's read
   alone, whoever built the member and whenever, no report needed; it stays findable (`jk code
   find`) and named in the completeness line (`TestFilteredOutFilesAreNoBuild`, `MembersTest`, e2e
   `TestJavaExcludedRootIsNoBuild`: on main, mixed for 3 minutes with "2 files of member gwt changed
   since its last build").
2. Groovy's dynamic calls are bound when the compiled code decides them (`PH/GroovyTypes.java`): the
   receiver's run-time class is known (a class literal's static call; `new T()`; a local with one
   store in its method, or a field with one write in the whole compile and no setter call or
   dynamic write of its name, from one of those), and the method is decided (the only one of its
   name and arity, or the overload whose parameters are exactly the arguments' run-time classes: a
   string literal, a box's `valueOf`, a local or field typed so). Otherwise the candidates are the
   overloads the arguments' known types allow (assertj's `assertThat(actual, 3)` style: 4 of 97),
   graded inferred or ambiguous, and every such call carries the context `dynamic Groovy`.
   `@CompileStatic` calls were bound before. (`GroovyCallsTest`, Groovy 4's bytecode written with ASM;
   e2e `TestJavaGraphGroovyDynamicCalls`: on main 3 ambiguous and 3 inferred sites.)
3. The completeness line counts those calls: "N calls are dynamic Groovy (resolved at run time),
   listed as inferred" (`TestUsagesNamesDynamicCalls`); the core reads the context's words, the pack
   names the language.
4. The rule, decided against the Java-only jk's: an answer with dynamic calls it lists is **not
   complete** (such a call may reach the method whatever its receiver is, which is why the Java-only
   jk says "Not complete: dynamic Groovy … calls methods by name at run time"); one whose every call
   is bound is complete, as a Java answer is beside reflection. The scoreboard judges both jks by
   one function (`sbGraphVerdict`: complete / not complete: dynamic calls named / not complete), the
   Java-only jk's verdict now beside the Go jk's in the graph cell.

After: the Go jk's rows of the scoreboard on this branch (the second quiet box, 7 CPUs, one run each,
2026-12-01 11:04–11:25 UTC, nothing else running there; `TestRealProjects` with tests, traced,
pack assembled from the branch). Before: the clean scoreboard's run on the same box (main
`60b6e0ed`, no graph change since). jkd and tree peaks are sampled every 250 ms while asking.

| project | before: answer (asks, time to it) | after: answer | asks, time to it | bound / inferred / ambiguous | jkd peak, MiB before → after | tree peak while asking, MiB | Java-only jk 0.60.0, same question |
|---|---|---|---|---|---|---|---|
| guava | mixed, not complete (24, 124 s, then stopped) | exact, **complete** (1,642 files no build compiles named, guava-gwt's two among them) | 4, 23.1 s | 601 / 0 / 0 of 610 sites (9 in `android/`, not counted) | 343 → 350 | 722 → 763 | no answer: its build fails |
| assertj | exact, not complete (1, 2.8 s) | exact, **complete** | 1, 3.2 s | 8,408 / 0 / 0 (was 8,405 + 291 ambiguous edges on 3 sites) | 151 → 168 | 808 → 829 | 12.2 s: "Not complete: dynamic Groovy (3 sources …)": not complete, dynamic calls named |
| spock-example | exact, not complete (1, 0.01 s) | exact, **complete** | 1, 0.02 s | 3 / 0 / 0 (was 0 / 3 / 0) | 37 → 37 | 398 → 410 | 1.1 s: "0 in main sources, 0 in tests. Not complete: dynamic Groovy (13 sources …)": not complete, dynamic calls named |
| mockito (check) | exact, complete (4, 16.1 s) | exact, complete | 5, 21.5 s | 1,578 bound of 1,667 sites | 101 → 104 | 1,087 → 1,275 | 4.7 s: "6 in main sources … Not complete: dynamic Groovy (2 sources …)" |
| hoplite (check) | exact, complete (12, 55.4 s) | exact, complete | 12, 55.4 s | 26 / 0 / 0 | 82 → 83 | 1,974 → 2,097 | no answer: its build fails |

Build and test, the same rows (wall s and peak MiB, load in brackets), before → after: guava build
44.8 (3.1) → 48.3 (4.2), test 588.8 (4.1) → 629.7 (5.1), 3,729 → 3,552 MiB; assertj build 22.1 (1.7)
→ 22.9 (2.7), test 54.3 (2.0) → 58.1 (3.1); spock-example build 3.9 → 3.6, test 2.4 → 2.8 (5);
mockito build 11.9 (2.5) → 13.0 (6.0), test 46.5 → 46.5; hoplite build 23.4 (1.8) → 28.0 (4.7), test
17.3 → 19.7 (5.3). The after runs ran at loads 2.7–6 against 1.3–4 (the previous row's processes
winding down), single runs: no slowdown is shown and none is ruled out. The build-path change is a
list in each member read and, for Groovy classes only, a backwards walk of the operand stack at
each dynamic call; the compile's field-write index is read only when a field's type is asked
(commit `1d8d60b3`, after these runs), so a Kotlin compile (hoplite's) reads nothing more.

Memory: jkd's peak while asking is level (guava 343 → 350, assertj 151 → 168 MiB, single runs); the
bound calls replace 291 ambiguous edges with 3, nothing is expanded. Losses: assertj's jkd peak 17
MiB higher and its tree 21 MiB (one run each, not shown to be the change); mockito's time to complete
16.1 → 21.5 s (one more ask; its background compile of 21 members at load 6). The answers for
spock-example and assertj are now complete where the Java-only jk's are not: the same rule, the
calls bound here and listed there.

## Branch `fastpaths`: a replayed test and the no-op after a build (JK-3BPTM, JK-G1B2K, JK-485Y9, 2026-12-01, worker S58)

The workstation (24 threads, 30 GiB), other workers beside; every replay started at a one-minute
load under 3, builds under the heavy lock. Fresh private homes and empty stores per system and
project (network on); `env -i`, private `HOME`. Systems: **before** (main `79cbe5b3` plus the phase
trace, which changes nothing), **after** (this branch), **old** (the Java-only jk that
`packs/java/build-home.sh` pins, `0.60.1-SNAPSHOT`). Each run: import, `jk build` (tests run), five
`jk test` (default output to a file), one `jk test -O jsonl`. Walls are the client's.
`JK_PHASES=<file>` (new, `internal/phases`) writes jk's and jkd's phases: the job, plan, sched, each
cache check (prepare, lookup, read sets, restore, reports, ledger), the journal's settle, the files
hashed.

| project | system | first `jk test` after the build | replays 2–5 | `-O jsonl` replay |
|---|---|---|---|---|
| fixture (`javaapp` + 8 cases, 10 cases) | before | 0.033 s | 0.024 s | 0.023 s |
| | after | 0.065 s | **0.009–0.010 s** | **0.009 s** |
| | old | 0.107 s | 0.095–0.107 s | 0.087 s |
| spring-petclinic (H2 suite, 77 cases) | before | 0.416 s | 0.364–0.373 s | 0.356 s |
| | after | 0.065 s | **0.014–0.015 s** | **0.017 s** |
| | old | 0.180 s | 0.167–0.203 s | 0.171 s |
| commons-collections (17,949 cases) | before | 0.384 s | 0.179–0.203 s | 0.343 s |
| | after | 0.081 s | **0.035–0.036 s** | **0.142–0.151 s** |
| | old | 45.3 s (ran: its build had failed) | 0.254–0.311 s | 0.242 s |

jkd's job on a replay, by phase (replays 2–5; ms):

| project | system | job | plan | sched (checks) | journal | events to a default client | files hashed |
|---|---|---|---|---|---|---|---|
| fixture | before | 19 | 11 (re-asked) | 2 | 5.2 (fsync) | 24 of 34 | 22 |
| | after | 4.5 | 1.6 | 1.5 | 0.7 | 24 | 0 |
| petclinic | before | 368 | 56 (re-asked) | 304 (lint ran, 293) | 6.5 | 48 of 125 | 31 |
| | after | 9.3 | 3.5 | 4.3 | 0.7 | 45 | 1 |
| collections | before | 173 | 21 | 106 (reports 83) | 45 (history 29) | 836 of 18,867 | 8 |
| | after | 30 | 2.3 | 25 (reports 7.8) | 1.5 | 836 | 0 |

What cost, and the fix for each (guard test in brackets):

- **petclinic's lint step ran on every `jk test` (293 ms).** Its input is `**` over the member,
  which is the workspace root, so the walk went into jkd's output directory and keyed the step on
  `target/jk-results.md`, rewritten by the journal after every run (and on the actions' state
  there). No input glob walks the output root now; no in-tree output may overlap it anyway
  (`TestGlobsSkipTheOutputRoot`).
- **The fixed 2 s racy window.** A file written within 2 s of being stamped was hashed again on the
  next read and a plan answer that reported reading one was not kept: the fixture's replay hashed
  22 files each time, petclinic's and the fixture's test plans were asked of the host on every
  replay (the suite's `.split` note, written by the build's run), and the self-host no-op right
  after the cold build hashed 338 outputs (155 MB). jkd now probes the file system's timestamp
  tick once per device (`fstamp.Probe`: a scratch file in the workspace's output directory and in
  jkd's cache, written and stat'ed for up to 40 ms) and uses four times the longest span over
  which the time stood still, at least 50 ms (here: 50 ms on btrfs, multigrain timestamps). Two
  seconds stay where nothing was probed (a device not seen, a platform without device numbers),
  when the times read have no fraction of a second (ext4 with small inodes, HFS+, FAT), when
  fewer than four ticks passed in the probe, or when the probe cannot write; a file system clock
  off from this one (NFS) adds the skew (`TestWindowOfSamples`, `TestProbe`,
  `TestProbeUnwritable`, `TestRacyWindowIsTheFileSystems`, `TestReadSetLookupSeesEveryChange`:
  a same-size rewrite with its old modification time put back, inside the window and after it, is
  seen).
- **Every replayed case pushed through the live path.** A replay decoded each line of the
  restored report, made an event of it, encoded it for the job's log and spilled it into the
  journal, for a client that shows failures only (it received 836 of 18,867). For a submitter that
  streams failed cases only, a replayed test step now sends its containers (they carry the
  counts: the replay's record still reads 18,031 tests, 17,949 passed, 82 skipped, "18031 passed
  earlier under the same inputs, not re-run"), its
  diagnostics and any case that did not pass; passed and skipped lines of the report are dropped
  before decoding. The cases stay in the restored report; `-O jsonl` (which asks for every event)
  gets every case as before (`TestReplayCountsLeavesPassedCasesOut`, `TestJSONLReplayForCounts`).
- **The test history rewritten on a replay (29 ms).** A run whose every outcome was replayed gives
  the history no mark, but the history file (a line per test) was read and rewritten whole; now
  it is left alone (`TestReplayLeavesTheHistoryAlone`).
- **The run record's fsync on the answer's path (4–13 ms a job, 60–70 ms after the self-host
  build's writes).** It ran inside the job's settle, before the client heard the job finish; the
  record is now written atomically there and synced in the background (`Journal.Synced` at
  shutdown); a power loss before the sync leaves it "running", which `Open` settles from the
  transcript (`TestSettleDoesNotWaitForTheSync`).
- **The graph's fact-report pass after a build (208–243 ms of every core)** ran beside the next
  command (the jk test right after a jk build). Its substance is unchanged (`internal/graphsvc`);
  only when it starts moved: `internal/front/anchors.go` waits until the workspace has run no
  build-shaped job for 150 ms (`TestRefreshAfterABuildWaitsForTheNextJob`).
- **`-O jsonl` on the client (190 ms for 18,867 lines).** Each line was a write call, and each
  event was parsed into a map to check its keys and encoded again. Lines now go out in batches
  (64 KiB, or 10 ms after the first held), and a job event's line is cut out of its bytes
  (`TestLagWriterBatchesLines`, `TestMachineFastPathWritesTheSameLines`; the output of a replay
  is the same lines as before, timestamps aside).
- **The read-set lookup.** The ticket's "no stat shortcut" was half true: a read file goes through
  the digest memo (by stamp), but each of up to eight sets valued its files again, and every
  listing was read and hashed on every lookup. One lookup now values each file and listing once,
  an unchanged directory past its window is listed by its stamp, and the set that matched last is
  tried first (`TestReadSetsValueEachFileOncePerLookup`, `TestReadSetLookupSeesEveryChange`). It
  was never the cost here (0.6–2.3 ms a lookup).
- **Report digests** for `test/collect` (JUnit XML packs) go through the digest memo too.

**The plan-cache "doubling" (JK-485Y9) is not a key mismatch.** After the cold self-host build the
cache holds 96 entries, and every later job of the run reads 96: 49 planning answers and 47
`test/collect` answers (the compile steps' diagnostics reports), which the cold build stores after
its plan logged 49. No entry is added by a no-op (`planCacheEntries`/`reportEntries` in the
phase trace, at plan time and at the job's end).

**Self-host** (`TestSelfHostJavaTree`, both locks, one run each, load 1.6–7.9 at the start):

| | cold | warm no-op (right after) | no-op 3 s later (new) | body edit | ABI edit | no-op after idle-out | body edit after idle-out |
|---|---|---|---|---|---|---|---|
| before | 37.0 s | 0.205 s (hashed 338 files) | 0.149 s (journal 65 ms) | 0.396 s | 10.0 s | 0.155 s | 1.31 s |
| after | 37.2 s | **0.139 s** (0 hashed) | **0.082 s** | 0.433 s | 10.2 s | **0.087 s** | 1.31 s |

Against the old jk's 0.6 s no-op of jk's tree, both no-ops win. Left: the no-op right after the
cold build is 55 ms slower than the settled one (plan 28 against 17 ms, checks 89 against 57 ms),
with nothing hashed; not found.

Still losing or open: nothing in these tables loses to the old jk. The first `jk test` after a
`jk build` plans the test request afresh (45–55 ms asking the host: its request differs from the
build's), the larger part of that first replay. On a replay the actions' keys are computed again
(prepare: 2.5–5 ms per action on commons-collections, 15 of its 30 ms). `-O jsonl` still sends
every replayed case through jkd's event path (90 of the 116 ms job).

## Branch `stepcost`: what a plugin step costs, and where Quarkus's build wall went (2026-12-01, worker S57)

Tickets JK-WH33T (scoreboard 62: imported lint's build peaks) and JK-ZEN4B / JK-6AB2S (scoreboard 61:
Quarkus's build wall and peak). Machine: the quiet box (7 CPUs by cgroup, about 20 GiB, i7-12700H; it
shares its host with the second quiet box, where another worker ran, so the one-minute load is
host-wide: 1.9-4.6 on every row), Temurin 25.0.5 for jk's JVMs and the tools, 17.0.21 and
21.0.12.1 for Maven 3.9.11; `TestRealProjects` with `JK_E2E_SCOREBOARD_TRACE=1` (new: each sample's
CPU) and `JK_E2E_SCOREBOARD_UNTIL=build` (new: every system stops after its build) for the four
Commons rows; fresh private homes, one run per cell, main `cda85f77` ("before") and this branch
("after") alternated project by project, twice. **Every run met Maven Central's rate limit** on this
machine's address ("registry rate-limited this machine", a 28-minute cooldown; jkd fails over to
Google's mirror), as the scoreboard's own run on the second quiet box did: the lock's walls (the "plan"
phase) moved 6-154 s between runs of the same tree; the member's wall (the steps after it) did not.

**What was alive at the peak, before** (pair 1, `b2`; MiB):

| project | jk build peak | alive at the peak | Maven | alive at Maven's |
|---|---|---|---|---|
| commons-io | 1,452 | host 368, PMD 309, SpotBugs 281, Checkstyle 268, three `PluginMain` 166, jkd 42 | 823-941 | Maven's JVM |
| commons-lang | 1,627 | host 337, Checkstyle 413, SpotBugs 374, javadoc 334, two `PluginMain` 112 | 1,538-1,711 | Maven 1,092-1,151, javadoc 445-559 |
| commons-text | 1,143 | host 273, Checkstyle 377, SpotBugs 326, two `PluginMain` 110 | 688-735 | Maven's JVM |
| commons-collections | 1,031 | host 376, Checkstyle 539, `PluginMain` 57 | 802-834 | Maven's JVM |
| quarkus-getting-started | 665 | host 279, `QuarkusAugmentMain` 273, `PluginMain` 57 | 472-544 | Maven's JVM |

The three lint steps start together after the jar and run 4-9 s; their tools burn 48 s of CPU in
that time on commons-io (SpotBugs 24.8, Checkstyle 12.4, PMD 12.1: JIT and GC threads as much as
the analysis), five of the seven cores. Each tool ran under a `PluginMain -Xmx512m` that only waited
(0.2-0.6 s of CPU in its life). The old jk ran the same shape: a `PluginMain` per lint tool and the
tool under it, PMD at 836-881 MiB on JDK 17 (its as-imported build fails at Checkstyle, 1,983-2,005
MiB at its peak).

**Tool JVM flags, each tool alone** (the quiet box, the tools' own command lines replayed from a
kept build, two rounds; wall s / peak MiB / CPU s):

| | G1 + `GCTimeRatio=4` (main) | serial + free ratios (now) | serial + C1 | serial + `-Xmn16m` |
|---|---|---|---|---|
| commons-io Checkstyle | 4.1-4.5 / 409-467 / 11-12.5 | 3.4-4.6 / 280-299 / 9-11.6 | 5.1-5.7 / 225 / 5.7-6.4 | 3.7-3.8 / 314-320 |
| commons-io PMD | 2.1-2.5 / 312-340 / 10-11.4 | 1.9-2.3 / 235-247 / 8.7-11 | 1.6-1.8 / 190 / 4.8-5.7 | 2.0 / 237-238 |
| commons-io SpotBugs | 6.8-8.1 / 422-460 / 23-28 | 6.4-8.8 / 394-431 / 20-28 | 6.6-10.5 / 299-306 / 8-13 | 6.7-6.8 / 441-448 |
| commons-lang Checkstyle | 6.7-8.2 / 475-481 / 18-20 | 6.2-8.1 / 442-454 / 15-19 | 11.3-11.6 / 387-389 / 12-12.5 | 6.5 / 577 |
| commons-lang SpotBugs | 10.6-11.5 / 501-676 / 37-40 | 8.8-10.6 / 510-535 / 27-33 | 12.3-12.4 / 458-459 / 14-15 | 9.0 / 514 |

**Quarkus's augmentation** (a source edit, then `jk build`, four runs each): JVM defaults 2.63-2.69 s,
280-292 MiB, 9.8-10.4 s CPU; C1 alone 2.12-2.19 s, 244-248 MiB; serial + C1 2.12-2.19 s, 201-210
MiB, 3.8-4.3 s. An idle JVM is 40-44 MiB whatever its flags.

**Where Quarkus's 34-38 s went, before** (`b1`, `b3`): the lock's resolve 6.0-9.3 s; the deployment
closure 17.7-18.0 s (a `PluginMain` and `QuarkusLockClosureMain`, 7.3 s of CPU: waiting on the
network); the test closure 5.2-5.7 s; the lock's rest 1 s; compile 1.6 s, augmentation 2.8 s (a
`PluginMain` and `QuarkusAugmentMain`), jar 0.2 s. Of the deployment closure's 518 files, 450 were in
the store's mirrors before it was asked (290 POMs, 160 jars): the seed hands the resolver only the
pinned files, never a parent or BOM. The old jk spent the same: closures 13.1 and 4.8 s, its
import 8.3-8.5 s before (it resolves there). Maven resolves the same closure inside its build, from
the repository its own resolve just filled.

**After** (pair 1 `b2`→`a1`, pair 2 `b3`→`a2`, the reference and the old jk in pair 2; wall s / peak
MiB; the member's wall in brackets, the steps after the lock):

| project | jk before | jk after | Maven `package` | old jk build as imported |
|---|---|---|---|---|
| commons-io | 20.8 (13.1) / 1,452; 27.1 (13.5) / 1,381 | 20.6 (12.9) / 1,008; 22.0 (13.4) / 1,018 | 35.6 / 941 (50.1 / 823) | 19.3† / 1,983 |
| commons-lang | 22.2 (16.4) / 1,627; 28.5 (17.1) / 1,709 | 23.0 (16.6) / 1,369; 24.5 (16.9) / 1,350 | 50.4 / 1,711 (58.6 / 1,538) | 19.1† / 1,182 |
| commons-text | 18.0 (7.5) / 1,143; 16.5 (8.1) / 1,153 | 14.0 (7.4) / 764; 15.6 (7.7) / 797 | 34.8 / 688 (32.6 / 735) | 16.6† / 1,505 |
| commons-collections | 15.1 (9.3) / 1,031; 16.1 (9.5) / 977 | 15.6 (9.6) / 673; 15.7 (10.0) / 687 | 37.3 / 802 (38.5 / 834) | 13.8† / 1,170 |
| quarkus-getting-started build | 28.9 / 665; 35.8 / 691 | 15.4 / 640 (no C1 yet); 20.4 / 525 | 22.6 / 472 (17.6 / 544) | 27.1 / 1,394 (+ import 8.3) |
| quarkus-getting-started test | 5.4 / 687; 5.4 / 650 | 5.2 / 691; 4.9 / 651 | 6.7 / 662 | 6.1 / 999 |

† the old jk's build as imported fails at Checkstyle ("failed before writing its report"): less
work, and still a higher peak on three of four. Quarkus after: the closures 3.2-3.5 s and 0.7-1.3
s (were 17.7-18.0 and 5.2-5.7), the augmentation 2.2 s.

**Alive at the peak after:** commons-io host 282-289, PMD 240-244, SpotBugs 230-235, Checkstyle
195-199, jkd 42; commons-text host 230-267, SpotBugs 259-263, Checkstyle 217; Quarkus's build host
261, `QuarkusAugmentMain` 209, jkd 42; no `PluginMain` anywhere.

**Still losing:**
- commons-io's build peak, 1,008-1,018 against Maven's 823-941 MiB, and commons-text's, 764-797
  against 688-735: three (two) tool JVMs at once beside the host, where Maven's `package` runs no
  lint at all (JK-42FVY). One tool at a time would cost 5-6 s of commons-io's 21 s.
- Quarkus's build peak, 525 against 472 MiB: the host (261) beside the augmentation (209). The
  host's floor is not its heap: 64 MiB of heap committed, 48 of metaspace and 20 of code of its
  240-290 MiB at rest.
- Quarkus's build wall where the lock's resolve met the rate limit longer (a2: 11.0 s before the
  closures, 20.4 s against Maven's 22.6; a1, 4.5 s: 15.4 against 17.6). The closures and the build
  steps are 6.7-7.5 s of it.
- commons-collections' member wall, 9.6-10.0 against 9.3-9.5 s (one Checkstyle step: +0.3-0.5 s,
  not explained by its CPU, 11.3-11.5 against 10.3-10.8 s).

**After the rebase onto main `6ee3d005`** (the workstation, 24 threads, 30 GiB, other workers
beside; `TestRealProjects/commons-io` with `JK_E2E_SCOREBOARD_UNTIL=build`, one run each,
alternated): the build as imported in the pack host 18.9 s, 1,520 MiB (load 6.3) and 15.6 s, 1,378
MiB (5.2); with `JK_PACK_PLUGINS_IN_HOST=0` 22.8 s, 1,685 MiB (5.5) and 15.4 s, 1,594 MiB (4.5).
The peak holds four JVMs against seven (the three plugin workers gone): 165-215 MiB less, walls
level. Both arms carry the branch's serial-collector tool flags, so this is the in-host share
alone; on this machine the tools' heaps are larger than on the quiet box (its 1,008-1,018). The
self-host build after the rebase: cold 37.2 s, tree peak 2,151 MiB (load 10.0; main's last 36.3 s,
2,017), no-op 0.215 s, body edit 0.48 s, ABI edit 10.0 s; alternated with main `6ee3d005` on the
same machine (load 4.5-7.2), cold tree peaks 2,530, 1,921, 1,876, 1,970 MiB on the branch against
2,046, 2,031, 2,074, 2,079 on main (walls 36.2-37.3 s and no-ops 0.194-0.215 s on both): the same
middle, a wider spread on the branch, not explained (it runs no plugin step or test there). The pack host at rest after one Checkstyle
build and after ten (an edit each, each run in the host): 216 and 220 MiB.

## Branch `testwall`: guava's and assertj's test walls (2026-12-01, tickets JK-0ZGFY, JK-9S1PZ, JK-6X2VP)

`TestRealProjects/<row>$` (fresh private homes, `JK_E2E_SCOREBOARD_TRACE=1`; the jk arm with
`JK_E2E_SCOREBOARD_AFTER_TEST=0`, new: the graph question and guard left out) on the second quiet box
(7 CPUs by cgroup, about 20 GiB; a container on a 20-CPU host whose other container,
The quiet box, ran another worker's scoreboard at the same time: the loads below are the host's),
one project at a time under that machine's heavy lock, 2026-12-01 12:10–14:07 UTC; Temurin
17.0.21 / 21.0.12.1 / 25.0.5, Maven 3.9.11. Before is main `6ee3d005`'s pack, after this branch's,
alternated. Single runs unless said.

**guava's test step, before** (582.9 s, load 4.4; board2's 588.8 s): plan at 0–4 s; guava-testlib's
one JVM 4.0–175.8 s (1.8 GiB); guava-tests' test compile in the host 0–36 s (Error Prone; `jk build
-S` compiles no tests); guava-tests' one JVM 36.0–533.0 s (497 s, 2.0 GiB), alone on 7 cores from
176 s on; then 50 s after it: jkd reading, journaling and sending its 864,000 cases (44 s at half a
core: the jkd profile shows `collectReports` waiting on the client, which prints every case under
`-O jsonl`; the job holds its emitter while a stream is behind), then 4 s settling the journal and
4 s storing the reports. Peak 3,570 MiB (both JVMs and the host). **Maven** (board2's trace, same
box): guava-testlib's fork 4.5–90.0 s, guava-tests' 91.8–473.5 s (382 s), one after the other, on
the JDK 21 its toolchain downloads; 474 s, 4,526 MiB.

Where guava-tests' JVM goes, against Surefire's 382 s:
- *The tests' JDK.* jk runs them on 17, its reading of Surefire's `jdkToolchain`
  (`${java.specification.version}` as the import's JDK); Maven on 21 (the JDK it runs on).
  `JK_E2E_SCOREBOARD_TEST_JDK=21` (new): guava-tests' JVM 461 s, guava-testlib's 155 s, the step
  548.6 s (load 1.0): 36 s of the JVM is the JDK.
- *The runner.* JFR on that JVM (one run, `settings=profile`): 18% of its samples in discovery
  (a third the suites' own `suite()`, which Surefire runs too; two thirds the Platform's and the
  Vintage engine's descriptors and plans), 7% in jk's listener, the rest the tests, the collector
  and the JIT.
- *The listing a split needs.* With guava-tests split (below), its list of classes took a JVM of
  its own 66 s: the Vintage engine discovering every class, every `suite()` run once more.

**assertj's test step, before** (board2's trace; the same shape in this run's 53.9 s): the 13
members' compiles and small suites in the first 20 s; assertj-core's test compile 2.7–33.4 s, then
its one test JVM 33.8–54.3 s (the share of 7 cores over 13 suites is one); everything else ended
by 27.2 s. Maven: assertj-core's fork 15.2–36.0 s (its test compile was in the build cell), 60.0 s.
assertj-core's test compile measured apart (the same home, warm, `jk test --force -m …`, two
rounds): alone 17.9 / 14.1 s, beside assertj-core-kotlin's Kotlin compile 16.7 / 14.5 s, beside
assertj-core-tests' compile 18.4 / 20.4 s, beside both 17.8 s; in the full run 30.7–34.3 s.

**Changes**, each with its test (`docs/design/leases.md` section 14):

| change | test (fails on main) |
|---|---|
| jkd reads every action's `jk:jsonl` file reports while it runs; a run again after its worker died leaves out the containers it already reported | `TestWorkerFileReportIsReadWhileItRuns`, `TestWorkerRunAgainLeavesOutWhatItReported` (`internal/pack`) |
| the test action's live report: a class that passed or skipped every case goes there as it ends (read back from the spool by offset), left out of the results file | `CaseSpoolTest` (2 new) |
| a cold split counts the Java sources under every test root and `[java.test] extra-src` | `TestSourcesTest` |
| a split's JUnit 3/4 classes are the root's own class files that say JUnit 3 or 4, loaded once, not discovered | `VintageNamesTest`, `TestJavaVintageSplitRunsWhatOneJvmRuns` (a JUnit 3/4/Jupiter fixture with a `suite()` built from an `@Ignore`d tester: the split reports exactly what one JVM reports) |
| a split suite's JVMs past its first start once the other suites' test JVMs end | `TestJvmGateTest` |
| classes kept together run in one JVM beside the others; apart only if they still race | `SplitRerunTest` (3 new), `TestJavaSplitRaceRunsApart`, `TestJavaSplitRaceSaidAndCounted` (both changed) |

**Before and after** (test step: wall, tree peak, cases passed/failed/skipped, one-minute load at
the start; the reference tools in the same window, same box):

| row | jk main (before) | jk this branch | own tool | Java-only jk 0.60.0 |
|---|---|---|---|---|
| guava | 582.9 s, 3,570 MiB, 1723780/0/519 (4.4) | **405.0 s, 4,490 MiB**, 1723780/0/519 (5.8) | Maven 472.7 s, 4,616 MiB, 1723780/0/519 (2.5) | red (board2) |
| guava, before the gate (this branch at `eba6d73a`) | | 368.6 s, 6,127 MiB, 1723780/0/519 (3.9) | | |
| guava, tests on JDK 21 (`JK_E2E_SCOREBOARD_TEST_JDK=21`) | 548.6 s, 3,540 MiB, 1723780/0/519 (1.0) | | | |
| assertj, first run | 53.9 s, 2,586 MiB, 20504/0/45 (2.3) | 54.8 s, 2,388 MiB, 20504/0/45 (2.1) | Maven 58.8 s, 2,291 MiB, 20498/0/46 (0.9) | 49.9 s†, 2,168 MiB, 17668/54/8 (1.5) |
| assertj, again (`--rerun`) | 27.6 s, 2,342 MiB (1.9) | 29.2 s, 2,381 MiB (2.6) | | 34.8 s†, 2,018 MiB (4.4) |
| commons-collections (reused JVMs, Jupiter) | 61.9 s, 1,491 MiB, 17949/0/82 (3.7) | 59.8 s, 1,752 MiB, 17949/0/82 (3.0) | board2: 119.1 s, 1,750 MiB | board2: 59.0 s, 2,265 MiB |
| commons-lang (its own `-Xmx1G` JVMs) | 94.7 s†, 2,187 MiB, 85478/9/15 (3.0) | 93.3 s†, 2,159 MiB, 85478/9/15 (3.4) | board2: 167.2 s†, 2,343 MiB | board2: 92.0 s†, 2,467 MiB |

† red: commons-lang's nine time-zone cases Maven fails too on this box's JDK 17; the Java-only
jk's assertj fails 54 (board2's row). Counts are the scoreboard's on every row. commons-collections'
peak is 261 MiB over main's in this single pair (two test JVMs and the host at it; the row has
measured 1,450–1,890 MiB across runs on main: `testmem`, board2); not attributed.

**guava's timeline after** (405.0 s): guava-testlib's JVM 4.2–195.8 s (191.5 s); guava-tests' test
compile 0–37 s as before; its list of classes under a second; its first JVM 37.5–386.5 s, its second
196.3–394.0 s, started as guava-testlib's ended ("1 of its 2 test JVMs started once the other test
suites' JVMs had ended"); the step ends 11 s after the last JVM (the remaining results, the journal,
the reports into the cache). At the peak: the two guava-tests JVMs and the host (1,397 MiB, against
901 on main: not attributed; the live report adds per running class a list of its rows), jkd 170 MiB.
Against Maven: 67.7 s sooner, 126 MiB under; against main 177.9 s sooner and 920 MiB over (two
test JVMs where main ran one for most of the step).

**Before the gate** (this branch at `eba6d73a`, 368.6 s): guava-testlib's JVM 4.0–229.5 s, guava-tests'
two JVMs 36.8–347.5 and 36.8–359.2 s (the listing no longer a JVM of its own: under a second), the
step ending 9.3 s after its last JVM; but three test JVMs of guava's `-Xmx1536M` at once, 6,127 MiB
(Maven 4,616), and guava-testlib's JVM 54 s slower beside them on 7 cores. An earlier, uncommitted state of
this branch (the live report holding each running class's lines in memory) ran the host
out of heap on guava-testlib's 100,000-case classes at 173 s: the step started over (497 s, 5,515
MiB, and 1,032 extra skipped cases from the listing's `*Tester` classes): the lines are now read
back from the spool by offset and the list is the root's own classes.

**What still loses.** guava's peak over main's (920 MiB: a second guava-tests JVM, the host 0.5 GiB
more); assertj's wall is unchanged; guava-tests' JVM time against Surefire's (the JDK, 36 s; the
Platform's and the Vintage engine's discovery and jk's listener, the rest); the test compile in
the test cell (scoreboard ticket 65). Tickets: scoreboard 65–70.

**Verification** (this machine, the workstation, under the heavy lock, tip `bb630484`, loads
4–18; the last Java change after it, the cold count's Java sources only, re-verified at `b0aecf48`:
assemble, guard, its unit tests, the split pack and e2e tests): assemble, guard (no digest to
record beyond `KeyContract` SUITE `539ef194667a`, recorded from the build's own message),
`scripts/ci/checks.sh`, `go test ./e2e ./packs/... ./internal/...`, the batteries
(`TestJavaQuarkus`, `TestJavaPluginSpringBoot`, `TestJavaHibernate`, `TestJavaJavaFX`) and the
split-race tests all pass. **Self-host** (`TestSelfHostJavaTree`, load 10.9): cold 36.9 s (main's
last 36.3), no-op 0.202 s (0.198), body edit 0.44 s (0.47), ABI edit 10.4 s (10.5); tree peak
2,006 MiB. **The pack's own suite** (`scripts/ci/java-pack-tests.sh`, JUnit 5, 17,627 tests, 0
failed): 114 s, engine peak 7,729 MiB here; on the second quiet box main's tree 279 s, this branch's 97 s
with 43 of 48 modules served from the first run's cache (not a comparison: no cold pair was run).

# Third-party plugin: jk-examples' plugins/jk-plugin, the Go jk against the Java-only jk 0.60.0 (2026-12-01)

Branch `pluginspi`. One run each on the same machine. Each tool used its own fresh private home,
on the network (Central for `jk-plugin-sdk` 0.60.0), and the JDK came from a seed. The Go jk's
copy of the scenario was rewritten by `jk-manifest-rewrite`. The Java-only jk's copy pins its own
jar (`hello-plugin-0.1.0-SNAPSHOT.jar`, sha256 `fd9a3e62…`; the Go jk's is `hello-plugin-0.1.0.jar`,
`8799b029…`). Peak means the summed RSS of every process whose environment names the home, sampled
every 50 ms: jkd, the pack host and workers for the Go jk, the engine for the Java-only jk.

| step | Go jk: wall; peak | Java-only jk 0.60.0: wall; peak | load (Go / old) |
|---|---|---|---|
| hello-plugin `jk build`, first in the home | 4.39 s; 321 MiB | 5.37 s; 820 MiB | 7.1 / 1.2 |
| consumer, untrusted (refused; no plugin JVM) | 0.93 s (host start); 517 MiB | 1.70 s; 234 MiB | 7.1 / 3.0 |
| consumer after `jk trust plugin`: lock, describe, step, compile, jar | **0.43 s; 534 MiB** | 1.57 s; 831 MiB | 7.1 / 3.0 |
| consumer no-op | 0.045 s | 0.044 s | 7.1 / 3.0 |
| consumer, up to date, daemon or engine started cold | 0.73 s; 271 MiB | 1.07 s; 209 MiB | 6.8 / 2.7 |

The Java-only jk's consumer peak includes the engine that had just built hello-plugin in the same
home. Both refuse an untrusted plugin with the command to run. After a revoke, the Java-only jk
served a cached build: only a clean build refused. The Go jk refuses the next build whether or not
it is cached, because the trust file is a read of the plan. Also run: the jar the Java-only jk
built, on the Go jk with its 0.60.0 SDK floor, builds and prints `Hello from a jk plugin`. One
noisy run each: the Go jk ran at load 7–14 while other workers ran.

## Branch `batteries3`: Grails and IntelliJ Platform plugins carried (2026-12-01, worker S54)

The workstation (24 cores, 30 GiB), one run each, other workers beside (load per row). Fresh private
homes with empty stores, the jk-examples scenarios as on branch `go-jk-pins`, JAVA_HOME Temurin
25.0.4 for both. Wall is the command's; peak is the summed resident memory of every process of that
home, sampled every 250 ms. jk 0.60.0 was run twice: on the scenario's committed lock (its `jk
build` resolves nothing and downloads what the lock names) and from no lock (`jk lock`, then `jk
build`), which is the Go jk's path (it cannot read 0.60.0's lock). Every `jk build` runs the tests.

| scenario | system | cold lock + build | cold build peak | tests | no-op build | `jk test` after |
|---|---|---|---|---|---|---|
| 02-services/grails-app | Go jk (load 3) | 13.0 + 7.3 s | 994 MiB | 5/0/0 | 2.5 s (tests re-run once) | <0.1 s |
| | jk 0.60.0, no lock (load 1.6) | 16.5 + 9.6 s | 1,295 MiB | 5/0/0 | 0.1 s | 0.2 s |
| | jk 0.60.0, committed lock (load 9–11) | 14.6 s | 1,690 MiB | 5/0/0 | 0.2 s | 0.2 s |
| 05-recipes/plugins/intellij-plugin | Go jk (load 0.2–1.9) | 143.6 + 7.5 s | 1,189 MiB | 3/0/0 | 3.2 s (tests re-run) | 3.0 s |
| | jk 0.60.0, no lock (load 0.3–1) | 146.7 + 9.7 s | 1,574 MiB | 3/0/0 | 0.1 s | 0.2 s |
| | jk 0.60.0, committed lock (load 8–16) | 50.1 s | 1,822 MiB | 3/0/0 | 0.1 s | 0.2 s |

- **Memory: met.** Both build peaks are below jk 0.60.0's (994 against 1,295 and 1,690 MiB; 1,189
  against 1,574 and 1,822 MiB). Alive at the Go jk's Grails peak: the test JVM (422 MiB), a compile
  worker (302), the pack host (196), jkd (47). At IntelliJ's: the test JVM, which is the headless
  IDE (841 MiB), the pack host (278), jkd (44). jk 0.60.0's IntelliJ peak held its IDE test JVM
  (854–1,056 MiB), its javac worker (381–402) and its engine (287–308); its Grails peak with the
  committed lock two test JVMs at once (580 and 547 MiB).
- **Wall: met on the cold path,** against jk 0.60.0 doing the same work (no lock): 20.3 against
  26.1 s, 151.1 against 156.4 s. Against 0.60.0 on its committed lock (no resolution) the Go jk's
  lock-then-build is slower (20.3 against 14.6 s; 151.1 against 50.1 s), as for every scenario
  since jkd cannot read that lock. The IntelliJ lock is the distribution (about 1 GiB) and the
  platform modules' closure from JetBrains' repository; a first Go lock earlier the same day took
  191.6 s at load 2 (the network's share, not shown apart).
- **Losses.** Grails: the second `jk build` re-runs its 5 tests once (2.5 s against 0.1 s), as
  every suite that lists the environment's names does on its first rerun (branch `batteries2`'s
  note); `jk test` after is cached. **IntelliJ: the IDE's tests are never cached** (3.2 s every
  `jk build`, 3.0 s every `jk test`, against 0.1–0.2 s): they start `/sbin/ldconfig` (JNA's library
  lookup) and read the whole environment, which the pack treats as uncacheable; jk 0.60.0 cached
  them keyed on the whole environment.
- At rest, 30 s after the last command: jkd (44–47 MiB), the pack host (195–238 MiB) and, after
  Grails, one compile worker (190 MiB), each idling out; no plugin fork, no test JVM.
- Through the binaries: Grails' jar has the same `BOOT-INF/classes` entries and the same 148
  libraries as jk 0.60.0's, `Grails-Version: 8.0.0` in its manifest; `jk run` serves `/` (the GSP
  guestbook page) after 7 s on both, the Go jk passing `-Dgrails.project.target.dir=target` as
  0.60.0 does. IntelliJ's zip holds `sort-lines/lib/sort-lines-1.0.0.jar` (its `plugin.xml`
  stamped `<version>1.0.0</version>`) and `jspecify-1.0.1.jar`, as 0.60.0's (named
  `-SNAPSHOT` there); the scenario's `unzip -l … | grep` check passes. `jk guard` passes on both.
- On main (`e84f4831`) both scenarios fail `jk lock` and `jk build` with exit 6, "not built: the
  [grails] battery (jk's grails plugin) is not supported by the Java pack yet" and "not built: the
  [intellij] battery (an IntelliJ platform plugin built against the platform SDK) is not supported
  by the Java pack yet".
- **Self-host** (`TestSelfHostJavaTree`, one run in the verification at tip `e01ed956`, load 8.9):
  cold 38.0 s, tree peak 2,041 MiB (the host 1,969 MiB at the peak), warm no-op 0.39 s (394 ms,
  148 actions, from the plan cache), body edit 0.46 s, ABI edit 10.3 s. The tree builds two more
  members (`plugins/grails`, 1 class; `plugins/intellij`, 5 classes; plain Java against the plugin
  SDK), six more planned actions than 142. Against the last quiet A/B on main (cold 36.8 s,
  2,036–2,309 MiB, no-op 392–394 ms with 142 actions) the peak is inside that range and the no-op
  level; the cold wall is 1.2 s more at load 8.9, one noisy run, no quiet A/B: not shown either way.
- **After the rebase onto main `0d45899f`** (tip `5f2ac387`, one run each in the verification):
  `TestJavaGrails` now has the first `jk test` after `jk build` and the build after it replay the
  tests (the two-level test key, branch `testkeys`), so the Grails row's "tests re-run once" is
  gone; `TestJavaIntellij` still runs the IDE's tests on every build and says "test results not
  cached: its tests start programs, which take the whole environment". Self-host at load 8.3–9.7:
  cold 36.9 s, tree peak 2,222 MiB, warm no-op 0.137 s and settled no-op 0.085 s (148 actions from
  the plan cache), body edit 0.42 s, ABI edit 10.46 s. Against main's last quiet figures (cold
  36.7–36.9 s, peak about 2,070–2,135 MiB, no-op 0.13 s, settled 0.084 s, body 0.42–0.45 s, ABI
  10.2–10.6 s, 142 actions) every wall is level; the peak is 87–152 MiB over, one run at load 9.7
  with two more members: not shown either way without a quiet A/B.

## Branch `gorows`: the Go rows against the go command, cold and second run (JK-GHKWG, 2026-12-01)

The second quiet box (7 CPUs by cgroup, about 20 GiB, i7-12700H), idle at the start (load 0.04), one
project at a time under the box's heavy lock, the scoreboard's harness (`TestRealProjects`, the
reference arm and the trace on, `JK_E2E_SCOREBOARD_SECOND=1`), single runs, jk then `go` per
project; the one-minute load at each step was 0.8–9.3, the higher ones the steps' own compiles.

**The harness.** The comparison was the same work but for one thing: the jk arm ran with
`GOWORK=off` (the e2e default), so sentry-go's 18 `go.work` modules were each built on their own
module graph where `go test ./...` used the workspace; the jk arm now finds the project's `go.work`
as `go` does. Otherwise equal: both arms cold (fresh module cache through the proxy, fresh build
cache), `go test -json ./...` after a build on both sides, the go command's default vet in the test
step, no `-count`, `./...` on both, `-p` the go command's own (7) on both. "Build" is `go build
./...` against `GOBIN=<out> go install ./...`: the same compiles and the same link, the install
also writes the executable (0.5–0.9 s on helm, measured alone). New opt-in second-run steps on both
arms: `build2` (nothing changed), `test2` and `test3` (again), `edit-test` (an unexported function
appended to one source file: cobra `command.go`, go-sqlite3 `sqlite3.go`, sentry-go `client.go`,
caddy `caddyconfig/httpcaddyfile/options.go`, helm `pkg/action/install.go`).

**Timelines before (main `57475f43`, traces `<work>/logs/<project>/{jk,ref}-<step>.trace`).**

- helm build, jk 45.1 s / go 43.8 s: jk's client starts jkd (0.2 s); the plan's `go list -deps` runs
  0.2–4.0 s (3.6 s of it the module downloads `go build` does in its own first 4.0 s); `go install`
  4.2–44.8 s through the cache program, compiles 4.8–42.8 s, the link 39.0–44.5 s. `go build`:
  compiles 4.0–40.0 s, link 40.3–43.5 s. Peak jk 1,682 MiB at 41.0 s (six compiles 864 MiB, the
  link 667, go 73, jkd 54, jk 12, the cache program 9) against 1,264 (the link 977, `ld` 203,
  go 77): with the cache program the compiles the link does not wait for (go-redis) ran into the
  link's window.
- helm test, 43.7 / 42.3 s: plan 0.3 s (`go list -deps -test`: the build's listing had no test
  variants), then one `go test -json ./...` 0.8–43.5 s, the same shape as `go test` (compiles to
  26 s, 197 vets, 33 links to 28.8 s, test binaries 12–43.5 s); peaks 4,099 / 3,825 MiB at 21–22 s,
  five links 3.57 / 3.38 GiB beside jkd 95 MiB. Second run: `jk test` 1.63 s against 0.76 (the plan
  ran `go list` again, 0.4 s: helm's tests write into their tree; `go test` under the cache program
  1.18 s).
- cobra build 4.08 / 3.70 s: jkd 0.2 s, `go list` 0.2 s, `go build` 0.5–4.0 s against 0.2–3.5;
  peaks 378 / 249 MiB (four compiles and jkd 31, jk 12, the cache program 7, against six compiles
  of 222). Test 2.87 / 2.63 s, peaks 379 / 405 MiB. Second run: `jk test` 0.15 s against 0.06.

Where jk's wall went beyond the go command's: jkd's start (0.2 s, first command only), `go list`
before the go command's own load of the same module (0.2–0.3 s on helm), the cache program (A/B
alone: helm's cold build +0.3–0.5 s, the test step +0.9–1.2 s, a replay +0.2 s;
`internal/gopack/BENCH.md`), and on second runs `go list` again plus a whole `go test`.

**Fixes** (each with a test that fails on the old code):

- the go command keeps its own cache by default; the cache program is `JK_GO_CACHEPROG=1`
  (`TestCacheOfferMakesGOCACHEPROG`, "not opted in"). helm's build peak 1,682 → 1,291–1,307 MiB
  (go 1,248–1,266): the link at the end again, as `go install` and `go build` do alone;
- `go list -json=<the fields the pack reads>` (`TestListFieldsReadAsAll`): helm 324 → 250 ms;
- the go list answer holds through a body edit and a suite's scratch files (`TestListCache`);
- a passed test step replays without go while the tree (by content), the job's environment and
  the flags are what they were (`TestTestStepReplays`, `TestTinyBuild`, `TestTinyTest`); helm's
  suite writes into its tree, so its second run goes through go's cache and its third replays.

**Before / after** (wall s and tree peak MiB; jk / go; before = main, after = the branch, two runs
for the after column where they differ; † a failing step: the projects' own failures, as `go test`
shows them):

| | cold build | cold test | no-op build | test again | test a third time | body edit, then test |
|---|---|---|---|---|---|---|
| cobra before | 4.08 / 3.70 (378 / 249) | 2.87 / 2.63 (379 / 405) | 0.05 / 0.03 | 0.15 / 0.06 | — | 1.06 / 0.85 |
| cobra after | 3.75, 3.92 / 3.63, 3.75 (319–346 / 294–327) | 2.77, 2.76 / 2.68, 2.69 (457–475 / 368–437) | **0.01** / 0.03 | **0.02** / 0.06 | **0.02** / 0.06 | 0.85, 0.91 / 0.85, 0.90 |
| go-sqlite3 before | 28.31 / 27.73 (509 / 457) | 28.31 / 28.57 (515 / 458) | 0.06 / 0.04 | 0.15 / 0.06 | — | 26.96 / 27.24 |
| go-sqlite3 after | 27.96, 28.81 / 28.05, 28.61 (501 / 457) | 28.49, 29.14 / 28.85, 29.36 (515 / 460–473) | **0.01** / 0.04 | **0.01** / 0.06 | **0.01** / 0.06 | 27.18, 27.81 / 27.50, 27.76 |
| sentry-go before | 8.10 / 7.98 (469 / 438) | 4.29† / 4.08† (458 / 756) | 0.01 / 0.05 | 1.59† / 1.55† | — | 2.47† / 2.30† |
| sentry-go after | 8.21, 8.04 / 7.85, 8.16 (456–461 / 411–429) | 4.19†, 4.24† / 4.13†, 4.17† (464–595 / 634–670) | **0.01** / 0.05 | 1.56†, 1.57† / 1.55† | 1.57† / 1.55† | 2.33†, 2.32† / 2.32†, 2.33† |
| caddy before | 34.28 / 32.85 (866 / 814) | 15.34† / 14.41† (2,940 / 3,039) | 0.01 / 1.44 | 26.87† / 16.70† | — | 10.31† / 9.77† |
| caddy after | 33.75, 37.56 / 33.21, 34.82 (847 / 816–913) | 15.15†, 15.00† / 14.58†, 14.72† (2,410–2,744 / 2,310–2,567) | **0.01** / 1.47 | 15.74†, 16.77† / 6.65†, 7.68† | 6.67† / 16.65† | 9.79†, 9.01† / 10.10†, 9.80† |
| helm before | 45.05 / 43.84 (1,682 / 1,264) | 43.74 / 42.33 (4,099 / 3,825) | 0.36 / 3.70 | 1.63 / 0.76 | — | 23.90 / 23.15 |
| helm after | 45.63, 45.60 / 44.55, 46.35 (1,291–1,307 / 1,248–1,266) | 43.46, 43.51 / 43.22, 42.72† (4,232–4,246 / 3,956–3,993) | **0.01** / 3.74 | 1.23, 1.12 / 1.12, 14.49 | **0.08** / 0.75 | 23.37, 23.36 / 23.22, 23.18 |

Counts as on the scoreboard (jk / go): cobra 402/0/0 (424), go-sqlite3 77/0/1 (80/0/1), sentry-go
561/2/1 (618/3/1), caddy 605/59/0 (642–643/59–60/0), helm 1364/0/13 (1508/0/13; one reference run
1507/1/13, a helm test that failed once).

Reading: the no-op build starts nothing and wins everywhere (helm 0.01 against `go build`'s 3.7 s,
which links helm again every time; caddy 0.01 against 1.5); a test step over an unchanged tree
replays without go (cobra and go-sqlite3 0.01–0.02 against 0.06, helm's third run 0.08 against
0.75). The cold runs are within noise of the go command's except helm's build (+1.1 s in one run,
−0.75 s in the other: jkd's start, `go list` before the go command loads the module
again, the install writing the executable) and caddy's build (+0.5 and +2.7 s at load 1.9 against
5.1). Losses left: a failing suite never replays (sentry-go, caddy: by design, as `go test`'s
cache); helm's second test run, whose suite rewrote its tree, is go's replay plus ~0.1 s; a body
edit then test ties (the go command reruns what it must; jk runs one `go test ./...`); jkd's own
60–100 MiB is in every jk peak (cobra's test 457–475 against 368–437 MiB); caddy's test walls are
its failing integration tests' timeouts (6.7 to 16.8 s for the same step on the same tree).

**The replay made sound (same branch, fix 58).** The replay above could answer a pass the go
command would run again: a shell variable a test read (`COLUMNS`, `SSH_AUTH_SOCK`: left out of
the key), a file read through a symbolic link in the tree whose destination changed, and
`GOFLAGS=-count=1` (go never caches; jk replayed). The brief's premise, that go checks files a
test reads outside the tree, was wrong. go's test cache checks only the variables a test read
and the files it opened or stat-ed under the package's module root (`computeTestInputsID`).
Probed: a test reading `/var/tmp/.../f` is answered `(cached)` by `go test` after `f` changed.

Now a run is kept only when go's own cache answered every package of it (`test/collect` says
`uncacheable` otherwise), under a key holding more than go's check reads: every variable but
`PWD`, every entry of the member's module root by stat and content, a link by what it leads to.
So the second unchanged run is go's `(cached)` and the third replays without go. Tests:
`TestGoTestReplayAgreesWithGo` (fails on the code above for `COLUMNS`, the link and `GOFLAGS`;
holds jk to go's answer for a file outside the module), `TestNotAnsweredByGo`, `TestTreeItem`,
`TestTestFlagsCacheable`, `TestCollectUncacheableIsNotStored`.

The tree key costs, on helm's 1,821 entries, 44 ms on first sight and 17–19 ms after (stat
each entry and memo the content by stamp; files in the racy window are read again), at load 16.

Second-run cells after it, on the workstation (24 CPUs) at loads 8–16 beside other workers, two passes
(`JK_E2E_SCOREBOARD_REF=1 JK_E2E_SCOREBOARD_SECOND=1`, private caches); jk / go, wall s:

| | no-op build | test again | test a third time | body edit, then test |
|---|---|---|---|---|
| cobra, branch before fix 58 (the second quiet box) | 0.01 / 0.03 | **0.02** / 0.06 | 0.02 / 0.06 | 0.85, 0.91 / 0.85, 0.90 |
| cobra, after | 0.006, 0.016 / 0.040, 0.033 | 0.074, 0.081 / 0.071, 0.059 | **0.014, 0.016** / 0.064, 0.064 | 0.91, 0.99 / 0.87, 0.77 |
| helm, branch before fix 58 (the second quiet box) | 0.01 / 3.74 | 1.23, 1.12 / 1.12, 14.49 | **0.08** / 0.75 | 23.37, 23.36 / 23.22, 23.18 |
| helm, after | 0.054, 0.013 / 3.26, 3.68 | 3.27, 1.58 / 0.66, 0.76 | **0.120, 0.075** / 0.67, 0.73 | 24.08, 23.28 / 22.98, 23.09 |

Reading: cobra's second run is now go's own replay, a tie (it was jk's 0.02). Its third
replays without go, as before. helm's third still replays: its suite writes into its tree only
when its tests run, and the second run ran none. Loss, unread: helm's second run took 1.6–3.3 s
against go's 0.66–0.76. jk's plan took 44 ms of it; the rest is the go command answering 39
packages `(cached)` inside the step, at load 12–16 (the branch's own run had it at 1.1–1.2
against 1.1).

## Branch `examples2`: jk-examples at its upstream main, Android refused (2026-12-01, worker S68)

The earlier count ("40 of 49", section 10 of `docs/parity-audit.md`) was taken on a stale local
checkout of jk-examples (`8e647d8`, pins at jk 0.51.1). Upstream main is `907caf8`: pins at jk
0.53.0, a root `jk.toml` grouping the examples, 175 files different. Every scenario was run again
on it through `TestJavaDayOneExamples`, now **one subtest per scenario, each from a clean private
home** (its own jkd, stores copied from the machine's, Central allowed), the two `setup.sh`
scenarios set up by the harness. One run each. The old Java-only jk 0.60.0 ran each scenario's
`check` list as written, in a copy of the scenario, from a fresh private home (a reflinked copy of
one seeded with the machine's `~/.m2`, its JDKs and the library registry `jk` keeps in its store;
without that registry seven scenarios stop at "unknown library", the private home's artifact).
"Pass" counts as section 8 of `docs/parity-audit.md` does (a program that asks for its arguments
or a database `jk dev` starts, two-frontends' plain `jk run` asking which program, javafx's
`DISPLAY`). Before: Go jk on main `0d45899f`, jk-examples `907caf8`, this machine (loads 2–17,
the run moved off the heavy lock part-way and resumed). After: this branch (main `60767476` with
`batteries3`'s Grails and IntelliJ, plus the Android refusal), jk-examples branch `go-jk-0-70`
(`907caf8` + 2 commits), on the second quiet box (loads 0.5–1, network-bound) and the three Docker
scenarios on this machine (the second quiet box has no Docker).

| | Go jk before | Go jk after | jk 0.60.0 (bar) |
|---|---|---|---|
| pass every check | **41 of 49** | **44 of 49** | 42 of 47 (netty, nowinandroid not run) |
| refused as documented | — | 2 (hello-compose, nowinandroid) | — |
| fail | 8 | 3 | 5 |

| scenario | Go jk before | Go jk after | jk 0.60.0 |
|---|---|---|---|
| 02-services/grails-app | not built: `[grails]` battery | pass (lock, build, 5 cases, serves, guard) | pass |
| 05-recipes/plugins/intellij-plugin | not built: `[intellij]` battery | pass (build 2m15s, 3 cases, guard, the plugin zip) | the zip check fails: jk 0.60.0 names it `sort-lines-1.0.0-SNAPSHOT.zip` |
| 05-recipes/supply-chain | `jk deny`: `dataflow-errorprone` GPL-2.0-with-classpath-exception | pass (jk-examples' allow list) | `jk deny` the same; pass with the allow list |
| 04-clients/hello-compose | exit 6, "the [android] battery … is not supported by the Java pack yet" (no member named) | **refused as documented**: "hello-compose: not built: Android is not built by this release of JumpKick (its [android] table): build it with Gradle and the Android Gradle Plugin meanwhile; …" | fails at the Android SDK licence (documented: the root leaves it out) |
| 04-clients/nowinandroid | the same, 27 times; `run.sh`: `jk android` exit 64 | **refused as documented**: each Android member named; `run.sh`'s `jk android licenses` says "jk android: not run: Android is not built by this release …" | not run (weekly, needs the SDK) |
| 05-recipes/packaging/variants | `run.sh`: no `target/variants-cli-1.0.0-SNAPSHOT-all.jar` | the same | pass |
| 05-recipes/plugins/jk-plugin | consumer: `../hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar` is not a readable file | the same | pass |
| 05-recipes/migrate/from-maven | `jk mvn -q verify`: Maven 3.9.16 from Central, HTTP 429 | the same (three tries, two machines; passed in section 10's rerun) | pass |
| 05-recipes/packaging/assembly, profiles-vs-variants | pass | pass | their checks fail: jk 0.60.0 writes `…-SNAPSHOT-all.jar` |
| ports/netty | its check (`run.sh`) passes; the harness's extra `jk test` fails `NioUdtByteRendezvousChannelTest.basicEcho` (byte counts, both runs) | the same | not run |
| the other 38 | pass | pass | pass |

**What jk 0.52 and later name a build.** Three of the five failures on either side are one
difference: jk 0.52+ builds every module as `<version>-SNAPSHOT` except under `jk release` and
`jk publish` (`SnapshotQualifier`, in `packs/java/jvm/shared/core`, and `ReleaseSession`), so its
jars are `…-1.0.0-SNAPSHOT.jar`; the Go jk's Java pack names them with the declared version.
jk-examples spells both (variants and jk-plugin the snapshot names, assembly, profiles-vs-variants
and intellij-plugin the plain ones). A ticket, not fixed here.

**The plugin's jar.** The Go jk builds hello-plugin (SDK 0.53.0) byte-for-byte the same in three
fresh homes on two machines: `hello-plugin-0.1.0.jar`, sha256
`f408b2e79fd8596b2955d015c5e53b9db946f2d5de161c27ecc361bdcaccbe29`. jk 0.60.0's jar (the
`-SNAPSHOT` name) hashes to the scenario's committed pin `d4868d0c…`, which jk 0.53.0 wrote: the
consumer passes under jk 0.60.0 as committed, and the pin was not moved.

**A repeat `jk test -g` (JK-A61NN).** On hotel-reservations, after the first `jk test -g` (37
cases, 21 s), the same command again took 14.5 s: core's and service's integration suites replay
(cached), rest's (`backend/rest`, 13.8 s) and the guard step (0.26 s) run again. Quarkus's repeat
`-g` replays (11 s → 0.2 s), as do `jk test -s e2e` (35.4 s → 0.2 s) and test/migrations'
integration suite (6.1 s → 0.1 s). So the two-level test key fixed it but for one suite.

## Branch `mirrors`: Maven Central's rate limit, requests per host (2026-12-01, worker S69)

Ticket JK-X8A1F. Machine the quiet box shared with other workers (one-minute load 12-29 during
the runs: host-wide, single runs, read the walls as rough). `TestRealProjects/commons-text` with
`JK_E2E_SCOREBOARD_UNTIL=build`, fresh private homes; "before" is this branch's jkd (it counts
requests per host) with main's Java pack (`0d45899f`), "after" this branch's pack, both with jkd's
per-host cap at 8 (raised to 32 after these runs). Counts are the build job's `network`; `jk
import`'s own requests are not in it.

**Central answered 429 to the first request it got in every run** (during `jk import`, before
the build job): the address is limited all the time now. That opened the pack's 4-hour
mirror window in each fresh home, so both runs sent the build's requests to the mirror:

| run | repo.maven.apache.org | Google's mirror | dl.google.com | jumpkick.build | plan (lock) wall | slot waits (sum) | lock |
|---|---|---|---|---|---|---|---|
| before | 0 (cooling) | 1,015 | 118 | 119 | 13.3 s | 14.3 s | 30 rows, `central+https://repo.maven.apache.org/maven2/` |
| after | 0 (cooling) | 1,013 | 120 | 119 | 11.6 s | 29.9 s | byte-identical to before (bar `generated-by`) |
| after, `settings.xml` mirror of central at Google's URL | 0 | 1,452 | 111 | 112 | 29.7 s | 72.6 s | identical: no mirror URL in it |
| after, jkd's cap at 32 (the tip, load 4.7) | 0 (cooling) | 1,007 | 115 | 121 | 12.6 s | 0 | identical |

The tip's one refusal (jkd's log now names the file) was a version list,
`org/mockito/mockito-inline/maven-metadata.xml`, during `jk import`: version lists are the
requests that still go to Central first by design.

What the fix changes is the case the window hid: outside it, main's pack asked Central for the
`.sha1` of every unpinned file a cold lock downloads (about half of the ~1,000 mirror requests
above: one Central request per POM and jar), which is what tripped the limit on a cold lock by
itself; this branch asks the mirror for them and Central only for what the mirror lacks
(`CentralVouchesTest`). Not measured live: Central refused before the window could stay shut.

- A `settings.xml` mirror of central takes every request, version lists included (no 429, Central
  never asked), and asks both `.sha256` and `.sha1` beside each file (more requests than the
  built-in route, which asks the `.sha1` alone); the lock still records Central.
- jkd's cap of 8 requests at once per host cost 15-73 s of summed slot waits on the mirror; it is
  32 now (the pack's own caps, 6 for Central and 20 for the mirror, stay).
- Left: about 120 requests each to `dl.google.com` and `jumpkick.build` per cold lock of a project
  that uses neither (a ticket).

Maven 3.9.11's reference build (`-s` private settings, mirror of central at Google's URL): pass,
72.3 s, 980 MiB, no 429, on an address where Central refused every request.

## Branch `exactness`: Groovy graph cells after the final-field rule; in-host plugin hardening (2026-12-01, worker S71, JK-6HKDA, JK-P02ZZ)

The workstation (24 threads, 30 GiB, other workers beside; loads 5-17), one run per cell,
`TestRealProjects` from fresh private homes.

| project | question | before (branch `graph3`) | after |
|---|---|---|---|
| spock-example | `Publisher.send` | exact, complete: 3 bound | **not complete: 3 calls are dynamic Groovy (resolved at run time), listed as inferred** (exact tier, 1 ask, 0.09 s) |
| assertj | `Assertions.assertThat` | exact, complete: 8,408 bound | exact, complete: 8,408 bound (1 ask, 2.1 s) |

spock-example's three calls are on `def pub = new Publisher()`-shaped fields of its specs: a
property that is not `final` can be written by any code holding the spec, through the setter or by
name, so the call is a lead, not a binding (the Java-only jk also says not complete there).
assertj's Groovy calls are on locals and literals, which stay bound. With
`JK_E2E_SCOREBOARD_TEST=0` neither cell compares: no test step runs, so the Groovy and Kotlin test
sources are never compiled and both answers stay mixed and not complete for that reason (assertj
8,396 bound, 11 files with no facts; spock-example 0 sites); the cells above are with the test
step, as the scoreboard runs.

In-host plugins (`TestJavaLintCancel`, two runs): Checkstyle gone 144 and 74 ms after Ctrl-C; the
next build (its Checkstyle included) 0.31 and 0.27 s, in the same pack host. Self-host build
(same machine, loads 13.5 and 5.8): cold 36.7 / 37.2 s, no-op 0.140 / 0.139 s, settled 0.081 /
0.084 s, body edit 0.46 / 0.43 s, ABI edit 10.5 / 10.1 s (main's quiet figures: 36.7-36.9, 0.13,
0.084, 0.42-0.45, 10.2-10.6). What the plugin step's pre-tool collection buys alone was not
measured.

## Branch `migrate`: `jk migrate` over jk-examples (2026-12-01, worker S80, JK-M3M58)

Every scenario of jk-examples at its upstream main (`77ddd1c`, pins at jk 0.53.0), each copied
into a fresh git repository with a fresh private home (empty stores, Maven Central allowed, one
scenario at a time, outside the heavy lock; this machine, loads 5 to 35), then `jk migrate` and
`jk build` with this branch's jk (`4f907546`, the run before the docs commits). The versions are compared mechanically: every `[[artifact]]`,
`[[plugin]]` and `[[tool]]` row of the old lock against the union of the members' rows in the new
one, by name and version set ("moved": a version the old lock did not have; "narrowed": a version
no member reaches any more left out, the member's own version kept; "not carried": a row no member's
new lock has). The script and every log were under `/var/tmp/s80/corpus` (removed).

| scenario | migration | old lock's versions against the new lock | `jk build` |
|---|---|---|---|
| 01-start/groovy-cli | migrated cleanly | 38 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 5s |
| 01-start/java-cli | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 3s |
| 01-start/java-library | migrated cleanly | 35 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 01-start/java-scala-mixed | migrated cleanly | 12 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 10s |
| 01-start/java-workspace | migrated cleanly | 35 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0 | pass 6s |
| 01-start/kotlin-cli | with notes: 1 pin(s) not carried | 16 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0 | pass 9s |
| 01-start/kotlin-library | migrated cleanly | 12 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 6s |
| 02-services/grails-app | with notes: 1 pin(s) not carried | 183 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0 | pass 8s |
| 02-services/ktor-petshop | migrated cleanly | 130 rows: moved 0, digest 0, narrowed 1, not carried 0, added 0; guards monorepo@0.53.0 -> monorepo@0.70.0 | pass 25s |
| 02-services/micronaut-http | with notes: 1 version(s) moved, 1 pin(s) not carried | 79 rows: moved 1, digest 0, narrowed 0, not carried 1, added 0 | pass 10s |
| 02-services/netty-echo | migrated cleanly | 85 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 8s |
| 02-services/quarkus-rest | with notes: 1 pin(s) not carried | 365 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards quarkus@0.53.0 -> quarkus@0.70.0 | pass 10s, 2 warning(s) |
| 02-services/spring-boot-jpa-enhanced | with notes: 2 pin(s) not carried | 113 rows: moved 0, digest 0, narrowed 0, not carried 2, added 0; guards spring@0.53.0 -> spring@0.70.0 | pass 10s |
| 02-services/spring-boot-kitchen-sink | with notes: 2 version(s) moved, 1 pin(s) not carried | 101 rows: moved 2, digest 0, narrowed 0, not carried 1, added 0; guards spring@0.53.0 -> spring@0.70.0 | pass 4s |
| 02-services/spring-boot-petshop | migrated cleanly | 116 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards monorepo@0.53.0,spring@0.53.0 -> monorepo@0.70.0,spring@0.70.0 | pass 7s |
| 03-fullstack/angular | with notes: 10 pin(s) not carried, no pack keeps the old rows (a front end): an empty lock | 10 rows: moved 0, digest 0, narrowed 0, not carried 10, added 0 | pass 7s |
| 03-fullstack/next-standalone | with notes: 10 pin(s) not carried, no pack keeps the old rows (a front end): an empty lock | 10 rows: moved 0, digest 0, narrowed 0, not carried 10, added 0 | pass 12s, 1 warning(s) |
| 03-fullstack/spring-boot-spa | migrated cleanly | 101 rows: moved 0, digest 0, narrowed 9, not carried 0, added 0; guards monorepo@0.53.0,spring@0.53.0 -> monorepo@0.70.0,spring@0.70.0 | pass 9s |
| 03-fullstack/sveltekit-node | with notes: 10 pin(s) not carried, no pack keeps the old rows (a front end): an empty lock | 10 rows: moved 0, digest 0, narrowed 0, not carried 10, added 0 | pass 5s |
| 03-fullstack/two-frontends | migrated cleanly | 96 rows: moved 0, digest 0, narrowed 9, not carried 0, added 0; guards monorepo@0.53.0,spring@0.53.0 -> monorepo@0.70.0,spring@0.70.0 | pass 15s, 1 warning(s) |
| 03-fullstack/vite-react | migrated cleanly | 96 rows: moved 0, digest 0, narrowed 9, not carried 0, added 0; guards monorepo@0.53.0,spring@0.53.0 -> monorepo@0.70.0,spring@0.70.0 | pass 10s |
| 03-fullstack/vite-sidecar | migrated cleanly | 35 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 6s |
| 04-clients/hello-compose | refused (Android): manifests rewritten, old lock kept | — | exit 2: the old lock stops it, as the refusal says |
| 04-clients/javafx-desktop | with notes: no old lock: locked afresh | no old lock | pass 4s |
| 04-clients/nowinandroid | not run | an upstream checkout its `setup.sh` makes and imports with this jk: no Java-jk project in the repository |
| 05-recipes/build-logic/line-count | migrated cleanly | 35 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 05-recipes/codegen/antlr | with notes: 1 pin(s) not carried | 43 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 5s |
| 05-recipes/codegen/avro | with notes: 1 pin(s) not carried | 59 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 05-recipes/codegen/graphql | with notes: 1 pin(s) not carried | 71 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 05-recipes/codegen/jaxb | with notes: 1 pin(s) not carried | 57 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 3s |
| 05-recipes/codegen/jooq | with notes: 1 pin(s) not carried | 48 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 5s |
| 05-recipes/codegen/openapi | with notes: 2 pin(s) not carried | 105 rows: moved 0, digest 0, narrowed 0, not carried 2, added 0; guards spring@0.53.0 -> spring@0.70.0 | pass 6s |
| 05-recipes/codegen/protobuf | with notes: 1 pin(s) not carried | 16 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 8s |
| 05-recipes/lint/all-tools | with notes: 1 pin(s) not carried | 102 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 12s |
| 05-recipes/lint/checkstyle | with notes: 1 pin(s) not carried | 125 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 05-recipes/migrate/from-gradle | migrated cleanly | 18 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0 | pass 2s |
| 05-recipes/migrate/from-maven | migrated cleanly | 17 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0 | pass 2s |
| 05-recipes/packaging/assembly | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 2s |
| 05-recipes/packaging/native-cli | migrated cleanly | 37 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 3s |
| 05-recipes/packaging/profiles-vs-variants | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 2s |
| 05-recipes/packaging/shrink | with notes: 1 pin(s) not carried | 38 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 5s |
| 05-recipes/packaging/variants | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 8s |
| 05-recipes/plugins/intellij-plugin | with notes: 1 pin(s) not carried | 304 rows: moved 0, digest 0, narrowed 0, not carried 1, added 0; guards library@0.53.0 -> library@0.70.0 | pass 41s, 1 warning(s) |
| 05-recipes/plugins/jk-plugin (consumer) | migrated; its build needs hello-plugin's jar and `jk trust plugin` first (the examples' root says so) | 38 rows: moved 0, digest 0, narrowed 0, not carried 3 (jk-host, jk-plugin-sdk, path:hello), added 0; guards library@0.53.0 -> library@0.70.0 | exit 1: plugin hello's jar path is missing |
| 05-recipes/plugins/jk-plugin (hello-plugin) | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 2s |
| 05-recipes/supply-chain | migrated cleanly | 39 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 4s |
| 05-recipes/test/migrations | migrated cleanly | 63 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 5s |
| 05-recipes/test/testng | migrated cleanly | 36 rows: moved 0, digest 0, narrowed 0, not carried 0, added 0; guards library@0.53.0 -> library@0.70.0 | pass 3s |
| 06-production/hotel-reservations | migrated cleanly | 190 rows: moved 0, digest 0, narrowed 1, not carried 0, added 0; guards monorepo@0.53.0,spring@0.53.0 -> monorepo@0.70.0,spring@0.70.0 | pass 19s |
| ports/netty | not run | an upstream checkout its `setup.sh` makes and imports with this jk: no Java-jk project in the repository |

**Counts.** 49 scenarios, 48 Java-jk projects (jk-plugin holds two; nowinandroid and netty hold
none: their `setup.sh` checks out an upstream project and imports it with this jk). `jk migrate`
exits 0 for 46 projects and `jk build` passes for 46; hello-compose is **refused** as documented
(Android, the owner's decision 7: its manifest is rewritten, its old lock kept and every build
stops on the refusal) and jk-plugin's consumer migrates but builds only after hello-plugin's jar
is built and trusted, as the examples' root `jk.toml` says (its pin names jk 0.52's `-SNAPSHOT`
jar, the known naming difference). No build printed a format warning (an old manifest, an old lock,
`JK_LEGACY_LOCK`, `Core:lock`); the warnings counted are the ones a fresh lock gives too
(quarkus-rest: brotli4j's Linux native not in the lock, also with `jk lock` from nothing; a front
end's files changing during its build; intellij-plugin's compile without incremental analysis).

**Versions that moved: 4, in 3 scenarios**, each named by the migration's own report per member
(the mechanical union compare sees ktor's as "narrowed", since the old lock had both versions):
ktor-petshop's `domain` kotlin-stdlib 2.3.21 → 2.4.21 (the workspace declares `kotlin = "2.4.21"`;
jk 0.53.0's workspace-wide solve had left `domain` on the 2.3.21 a dependency asked for, `app`
alone on 2.4.21); micronaut-http jakarta.inject-api 2.0.1.MR → 2.0.1 (micronaut-inject's
dependency read differently); spring-boot-kitchen-sink istack-commons-runtime 4.2.0 → 4.1.2 and
hibernate-models 1.3.1 → 1.1.2 (cause not established). Not carried: the `[[plugin]]` pins of the
build plugins jk 0.60 shipped (`cc.jumpkick:jk-*`, the pack ships its own), a Kotlin compiler
plugin (kotlin-cli: fetched by version, unpinned by digest: a ticket), jk-plugin's `path:hello`
until its jar exists, and the front ends' 10 JUnit rows (no Java member: an empty lock). The
starter guard packs move from 0.53.0 to 0.70.0 by design.

**Before this branch** (the second run, on `f5c4a01d`, and the first): spring-boot-petshop's
service failed to resolve (`spring-context` "managed" by the root's Spring Boot BOM, which a jkd
workspace's members were not solved under), caffeine moved in petshop's domain for the same reason,
the three front ends kept their old lock (no pack answered a section), quarkus-rest's closure was
the Mac's that wrote the old lock. All fixed here.

**What migrating jk-examples would change** (not pushed; JK-Y282H decides): 156 files, +6564
−3742 lines: 70 manifests, 39 `jk-guards.toml` (the starter pin), 46 locks rewritten in this jk's
format (most of the line count), and one new manifest (spring-boot-spa's front end split off as a
member of its own).

**The home.** A Java-jk home made by jk 0.60.0 building java-library: this jk's first daemon
renamed `cache/actions` to `cache/actions.jk-0.60`, read the store (an offline build after the
migration found every jar but jspecify 1.0.1, whose POM alone the old jk had fetched), and `jk
--offline migrate` there failed at the solve and kept the old lock; the next `jk migrate` online
translated it, 35 of 35 rows kept.

Self-host on this branch's gate (tip `1db36dc2`, load 7 to 10): cold 37.6 s, no-op 0.140 s, settled 0.088 s, body edit 0.39 s, ABI edit 10.0 s, against main's quiet 36.7–37.3, 0.13–0.14, 0.085, 0.41–0.45, 10.1–10.6: the detection costs nothing a no-op shows.

## Branch `gofix2`: read sets on the remote tier, and the submitter's stream (2026-12-01, worker S78, JK-E9FP5, JK-0KWRS)

The workstation (24 threads, 30 GiB, other workers beside), e2e harness homes (private, the Java
pack of main `5bb124dd`), `javaapp` plus a suite reading a variable and a data file (10 cases),
`jk test` client walls after `jk build`, one run each, under the heavy lock (load 5.3).

| home | 1st `jk test` | 2nd | replays 3-6 |
|---|---|---|---|
| no remote cache | 40 ms | 20 ms | 8.1-9.1 ms |
| remote cache configured (in-process service), local replay | 38 ms | 19 ms | 7.3-8.6 ms |
| remote, empty cache: first `jk test` from the service (daemon start, plan, compiles and the test result fetched) | 1.22 s | 39 ms | 8.3-9.5 ms |

main's figure for the fixture replay is 0.009-0.010 s (branch `fastpaths`): level. With no remote
tier the read-set path costs nothing new (`Cache.HasRemote`, `EnvSeal` return before any lock or
call). With one, a local replay asks nothing of the service once the daemon has asked for the
planned key (a remote miss is remembered for the daemon's life, as before). A machine that misses
locally gets the planned key's read-set slots in the planned key's own lookup (eight more keys in
that request, no extra round trip) and asks once more for the candidate keys, at most eight, in
one request; the empty home's whole first `jk test` made 7 record lookups (every step of the job)
and 1 key-seed request (once per daemon per hour). commons-collections was not measured (not
cheap: its checkout and stores).

JK-0KWRS, `TestConcurrentEmittersLoseNoCase` under `-race`, `GOMAXPROCS=2`, ten copies at once
beside twelve CPU burners (load 34-43), five rounds each, three batches: before the fix 1 and 3
failures in 150 runs ("9996", "9916", "9918", "9999 of 10000"); a probe printed one drop per
passed case let go with no stream attached, and the counts matched the missing cases exactly (84,
82, 1), with no stall of a stream; after it 0 in 150.

Gate on the tip (`scripts/ci/gate.sh assemble guard checks suites selfhost`, one run, all rc 0):
self-host cold 38.3 s (load 9.9), no-op 0.134 s, settled 0.085 s, body edit 0.43 s, ABI edit
10.4 s (main's quiet figures: 36.7-37.3, 0.13-0.14, 0.085, 0.41-0.45, 10.1-10.6; the cold build
is a loaded single run, not a measured loss or gain).

## Branch `snapnames`: output names as jk 0.52+, a snapshot unless the build is a release (2026-12-01, worker S79, JK-316MQ)

**What jk 0.60.0 does** (read in `~/src/oss/jk-java`: `SnapshotQualifier`, `ReleaseSession`,
`docs/user/release.md`, `packaging.md`, `publish.md`; each point below run with the pinned jk 0.60.0
on a two-member fixture, lib and app on lib with a fat jar and a filtered `${project.version}`, from
a private home). Every build but a release qualifies each module's version at the manifest read
(`WorkspaceResolve.applyWorkspace`), so everything named from it follows: the jar, the sources and
javadoc jars, the fat jar, the POM (its own version and its sibling edges: `1.2.3-SNAPSHOT` twice),
the filtered resource (`v=1.2.3-SNAPSHOT`), the plugin zip (intellij-plugin:
`sort-lines-1.0.0-SNAPSHOT.zip` holding `sort-lines/lib/sort-lines-1.0.0-SNAPSHOT.jar`), a
packager's jar and an image's default tag (both from the qualified model, read, not run). A release
is decided per request from the verb and the tree: in git, a clean checkout (untracked files count)
whose HEAD carries the `[release] tag` (`v1.2.3`: plain names, the snapshot ones left beside them);
`jk release`'s own request; outside git, `jk release` and `jk publish`. A dirty tree at the tag is a
snapshot. `jk publish` off the tag refuses before building (`HEAD carries no tag v1.2.3, so this is
a snapshot; publish from a clean checkout of v1.2.3`; dirty: `HEAD is v1.2.3 but the tree differs
from it, so this build is a snapshot; commit or stash, then publish`). A declared `0.1.0-SNAPSHOT`
stays as written. The lock records the declared version (`[[module]] version = "1.2.3"`). The two
kinds never share outputs: the release build wrote new jars (app's differed by the filtered
resource), the snapshot ones stayed.

**The Go jk before:** the jar, POM, fat jar, war and plugin zip carried the declared version while
the filtered resource already said `1.2.3-SNAPSHOT` (the carried `ResourceFilter`), and a jk
workspace's POM said `-SNAPSHOT` (`SidecarPomTest`) beside a plain-named jar.

**After:** as jk 0.60.0, through the carried qualifier. jkd decides the kind
(`internal/releasetree`, the tag read from the refs, `git status` only at the tag); the pack binds it
per request (`Rpc.scoped`) and names through `Member.version()`. On the fixture with the Go jk:
`lib-1.2.3-SNAPSHOT.jar`, `app-1.2.3-SNAPSHOT{,-all}.jar`, POM `1.2.3-SNAPSHOT` ×2; at a clean
`v1.2.3` "Release 1.2.3 (tag v1.2.3)" and plain names; a change at the tag a snapshot with jk's note;
`jk publish --dry-run` off the tag refused with jk's words, outside git plain names; `jk run`
printed `hello 1.2.3-SNAPSHOT`. `TestJavaSnapshotNames` holds these, and the cache: with `target/`
deleted, each kind restored its own names and bytes. That needed a core fix: **an action's key did
not cover its outputs' paths**, so a plan that renamed an output got a "cache hit" that laid nothing
down under the new name (`TestOutputPathsAreKeyed` fails on main: run 3 `cache-hit`, the declared
output missing). Every key changes once.

**The plugin's jar.** The only byte difference between the Go jk's hello-plugin jar and jk
0.60.0's was `Main-Class: cc.jumpkick.plugin.process.PluginMain`, which jk's packaging writes into
a plugin module's jar (`PluginModule.mainClass`). With it, the Go jk builds
`hello-plugin-0.1.0-SNAPSHOT.jar` as `d4868d0c70790d6a7634f06c74e8aefa08d8b7c40c508586b5fca2611518c8c4`
in two fresh private homes, jk 0.60.0's digest and jk-examples' committed pin (before:
`f408b2e7…`, under either name). The sources jar was already identical (`7059557f…`). The scenario
keeps its pin.

**jk-examples** (branch `go-jk-snapshot-names`, one commit on upstream `77ddd1c`, pushed to its main as `22a9034`: assembly's check
and README, profiles-vs-variants' `run.sh` and README, intellij-plugin's check and README; their
`jk.toml` comments still name the plain jars, since editing them moves the lock's manifests digest
and jk 0.60.0 relocks; intellij-plugin's lock is relocked by jk 0.60.0 anyway, its plugin rows carrying the jk version). Each scenario from a clean private home: the Go jk through
`TestJavaDayOneExamples` (network on, this machine), jk 0.60.0 by `oldscen.sh` (its check list as
written in a copy, a fresh home with the library registry), one at a time. "Before" is the
`examples2` table above.

| scenario | Go jk before | Go jk after | jk 0.60.0 before | jk 0.60.0 after |
|---|---|---|---|---|
| packaging/assembly | pass | pass | fail (plain name) | **pass** |
| packaging/profiles-vs-variants | pass | pass | fail (plain name) | **pass** |
| plugins/intellij-plugin | pass | pass | fail (plain zip name) | **pass** |
| packaging/variants | fail (`-SNAPSHOT-all.jar` absent) | **pass** | pass | pass |
| plugins/jk-plugin | fail (`-SNAPSHOT.jar` absent) | **pass** (same pin) | pass | pass |
| migrate/from-maven | fail (Central 429 for Maven) | **pass** (`jk mvn -q verify`) | pass | not run |
| 02-services/netty-echo (regression) | pass | pass | pass | pass |
| codegen/avro (regression) | pass | pass | pass | pass |

Not a full rerun; with the `examples2` table for the other scenarios that projects to the Go jk 47
of 49 (Android ×2 refused as documented) and jk 0.60.0 45 of 47, 46 with supply-chain's allow list
(upstream since `35efd7e`), hello-compose stopping at the Android SDK licence as documented.

**`jk mvn`.** The Maven distribution (`org/apache/maven/apache-maven/<v>/…-bin.zip`, a Central
file) now comes through jk's Central failover (`ToolDownloads`): Google's mirror first, Central for
what it lacks, its `.sha512` as every Central file's after branch `mirrors` (from the mirror,
`CentralMirror.vouches`; from Central under `JK_CENTRAL_MIRROR=bytes` until Central refuses), the
archive checked by the installer whichever host served it (`ToolDownloadsTest`). Gradle's
distribution is not a Central file (services.gradle.org) and keeps its own address. from-maven's
`jk mvn -q verify` passed from a clean home; Maven's own plugin downloads in that run go to Central
as Maven configures them (not changed; no 429 met this time). Which host served the archive in that
run is not logged.

**Verification.** `gate.sh assemble guard` clean outside the lock (no `KeyContract` record asked
for; the guard's formatting committed). One run under the heavy lock on `f1f30712` (loads 7-22):
assemble 0, guard 0, checks 0, **suites 1** (two misses of mine: `TestJavaAotCache` expected
`aot-cache/cli-0.1.0.jar`, the `javaplugin` fixture pinned the plain jar path), selfhost 0,
packtests 0 (122 s). Fixed (`aac5f6f4`), the suites stage again with selfhost: suites 0 (282 s),
selfhost 0. Self-host figures, the first run at load 10.8 (cold 41.4 s, no-op 0.174 s, settled
0.089 s, body edit 0.39 s, ABI edit 11.2 s) and the second at loads 8.7-10 (cold 37.2 s, no-op
0.143 s, settled 0.086 s, body edit 0.44 s, ABI edit 10.3 s), against main's quiet 36.7-37.3,
0.13-0.14, 0.085, 0.41-0.45, 10.1-10.6: within main's but for the no-op's 3 ms over, at a load
main's figures were not taken at. Outside the lock, `JK_E2E_NETWORK=1`: TestJavaLint,
TestJavaLintCancel, TestJavaGrails, TestJavaJavaFX, TestJavaHibernate, TestJavaThirdPartyPlugin,
TestJavaPluginSpringBoot, TestJavaQuarkus all pass.

## Branch `hostmem`: the pack host at rest and the spread of the self-host cold peak (2026-12-01, worker S64; JK-R89G5, JK-DD7FJ)

Machine: the 24-thread workstation (30 GiB, Fedora, shared with other workers; one heavy run at a
time under the shared lock), Temurin 25.0.4.1 for jk's JVMs. Every self-host run waited for a
1-minute load under 3 (at most 3–5 minutes; the start loads are 2.7–3.0 unless said). Before is
main `57475f43` plus the diagnostic switch (`7fdc0b34`: the host's launch is main's); after is
this branch. The host is read with `JK_PACK_HOST_JVM_ARGS` (Native Memory Tracking costs it
3–10 MiB, so NMT runs are reported apart from the timed ones) through `TestJavaHostMemory` and
`TestSelfHostJavaTree` with `JK_E2E_HOSTMEM_OUT`; the scripts are this section's.

**The host at rest, NMT committed (MiB) and resident set** (45 s after the build for the small
states, 10 s after the build for the self-host cold one; before → after):

| state | resident | heap committed / used | GC | metaspace + class | code | malloc | CDS (file) |
|---|---|---|---|---|---|---|---|
| a small build (`javaapp`) | 199–203 → 158–162 (the final tip: 158, at load 18) | 64 / 16 → 24 / 15 | 52 → 22 | 42 → 42 | 17 → 16 | 34 → 34 | 14 |
| ten lint builds (an edit each) | 205–210 → 157 | 64 / 13 → 20 / 13 | 52 → 22 | 44 | 20 | 36 | 14 |
| self-host cold build | 892–927 → 495 | 486 / 331 → 106 / 66 | 66 → 27 | 91–95 → 81 | 98–107 → 97 | 79–86 → 75 | 14 |
| self-host, kept 40 s after an ABI edit | 565–580 → 435 (one run, load 4.9) | 190–196 → 90 | | | | | |

The small floor's parts before: the heap's 64 MiB was `-Xms64m` (13–16 MiB used); 32 of the GC's
52 MiB were G1's concurrent mark stack (`MarkStackSize` 4M entries); after: a 16 MiB floor under the
64 MiB start and a 4 MiB first mark stack. After a self-host cold build the heap held 331 MiB
live before: every compile of the build (1,011 compilation units, 376,000 `JCIdent`s, 280,000 graph
references), reached through Error Prone's `VisitorState` caches in static fields of the checks
(NullAway's `SynchronousCallbackHandler.STREAM_TYPE_SUPPLIER` on the path a heap-dump walk from
the roots printed) holding a javac type of their compile in a `SoftReference`, which HotSpot keeps
a second per free MiB of the maximum heap (3.8 GiB here) since its last read. Live after the next
build's trim: 64–74 MiB. After (`-XX:SoftRefLRUPolicyMSPerMB=1`): 66 MiB live 10 s after the cold
build, the trees gone from the histogram.

**At the cold peak** (NMT snapshot taken when the host's resident set last rose by 64 MiB; one run
each, NMT on): before, resident 1,954 MiB: heap 1,168 committed (418 used at that instant),
metaspace 227, code 102, arena chunks 89 and compiler arenas 70 (C2 compiling javac), GC 75,
malloc 252, 89 threads (stacks 8 MiB reserved, 7.6 committed in all). After, resident 1,910: heap
1,112 committed, metaspace 242, code 102, arenas 138, GC 46, malloc 230. Metaspace is the
processor loaders' (a loader per concurrent Error Prone compile, as the Java-only jk's compiler).

**The ten-run spread, before** (`7fdc0b34`'s launch, GC log on; cold wall s / tree peak MiB):
36.3/1,935, 35.9/2,182, 36.0/1,976, 38.3/2,035, 36.4/2,011, 37.8/1,993, 36.1/2,001, 37.6/2,402,
37.1/2,357, 36.7/2,062: peak 1,935/2,023/2,402 (min/median/max). The host's G1 heap at its largest
in the same runs: 1,316–1,824 MiB, the largest heaps in the two highest peaks (1,768 → 2,402,
1,824 → 2,357); its live part never above 550 MiB. The heap grows when G1's pause-time share
crosses a threshold scaled down to 1 % while the heap is small against its 3.8 GiB maximum; with
24 compiles allocating together, whether it crosses depends on where the young collections fall.
Every run's build ended with jkd's trim (a full collection 0.1 s after the job) and G1 gave the
regions back within 1–3 s: the warm no-op 0.1 s later read 1,265–1,906 MiB in the host, the
settled no-op 3 s later 772–1,028.

**Flags alone, alternated** (five pairs, before vs `-XX:GCTimeRatio=4 -XX:MinHeapSize=16m
-XX:MarkStackSize=512K` by the switch): peak 2,024–2,235 (median 2,148) → 1,653–1,908 (1,729);
cold 36.0–38.2 (36.7) → 36.2–37.5 (37.0) s; ABI edit 10.09–10.51 → 9.85–10.12 s; body edit
0.40–0.46 → 0.39–0.43 s. **Three arms, five rounds** (before, `GCTimeRatio=4`, `=7`, the branch's
loaders and detach in both): peak median 2,205 / 1,670 / 1,888, cold median 36.97 / 37.35 /
37.36 s, ABI 10.12 / 10.14 / 10.18 s: 7 keeps most of the peak and none of the wall, so 4.

**After, the final tip** (`3aa6c425`, alternated with before and with the tip less the soft
reference flag; cold wall s / tree peak MiB):

| arm | runs (cold s / tree peak MiB) | peak min/median/max | cold median | warm no-op host | settled no-op host | body edit | ABI edit | body edit after idle-out |
|---|---|---|---|---|---|---|---|---|
| after | 37.1/1,587, 37.2/1,775, 36.7/1,609, 37.3/1,937, 36.9/1,860, 37.1/1,686, 37.3/1,755, 36.7/1,513 | 1,513/1,721/1,937 | 37.10 | 1,131–1,232 | 432–643 (median 462) | 0.39–0.45 (0.42) | 9.90–10.81 (10.07) | 1.34–1.37 |
| before, alternated | 35.9/2,246, 36.7/2,160, 36.4/2,023, 38.0/2,454 | 2,023/2,203/2,454 | 36.56 | 1,284–1,931 | 835–1,068 | 0.36–0.44 | 10.02–10.69 (10.39) | 1.32–1.42 |
| after less `SoftRefLRUPolicyMSPerMB=1` | 37.2/1,625, 36.3/1,630, 36.9/1,538 | 1,538/1,625/1,630 | 36.86 | 1,241–1,303 | 834–1,032 | 0.40–0.41 | 10.01–10.39 | 1.33–1.35 |

Eight after runs, not ten: the last rounds were dropped when the shared lock was handed back per
round (the coordinator's request; their waits had held it). Over every before run of the day
(24, four sessions): peak 1,935/2,136/2,454, cold 35.9/36.70/38.3 s, ABI 9.96/10.25/10.69 s, body
0.36/0.42/0.48 s, after the idle-out 1.30/1.33/1.44 s. **The cold wall is 0.4 s slower** (median
37.10 against 36.70 over all, 36.56 alternated; every after-flag arm of the day, 21 runs: 37.1):
more young collections (311–377 against 220–266 in a cold build), each stopping 24 compiling
threads; `GCTimeRatio=7` cost the same (37.36). The ABI edit, body edit and the start after the
idle-out are level.

**Kept host, 40 s idle after the ABI edit** (`JK_E2E_SELFHOST_KEEP_HOST=1
JK_E2E_SELFHOST_SETTLED=1`, the host past its 25 s settle; no NMT): before (three runs at load
2.2–2.8) 565–580 MiB resident with 190–196 MiB of heap committed, the body edit on that host
0.34–0.38 s; the branch without the soft-reference flag (three runs) 526–546 MiB, 184–186; the
final tip (one run, load 4.9 at its start) 435 MiB, 90 MiB of heap, the body edit 0.38 s (its ABI
edit took 12.1 s at that load; the alternated base round was dropped with the per-round lock).

**Real projects, build only** (`TestRealProjects`, `JK_E2E_SCOREBOARD_UNTIL=build`, fresh
private homes, single runs, 12:36–12:40 local at load 3.3–7.0; before = `7fdc0b34`, after = `35cbe5de`
(before the soft-reference flag); Maven 3.9.11 `package` in the after run's home, its wall
including its own downloads from Central; no rate-limit cooldown was seen in these runs):

| project | jk before: wall, peak (host at the peak) | jk after | Maven |
|---|---|---|---|
| commons-io | 24.4 s, 1,420 MiB (host 272; SpotBugs 397, PMD 386, Checkstyle 306) | 17.4 s, 1,498 (host 358; PMD 398, SpotBugs 384, Checkstyle 298) | 52.4 s, 1,537 |
| commons-text | 20.4 s, 1,178 (host 348; SpotBugs 429, Checkstyle 343) | 14.0 s, 1,099 (host 276; SpotBugs 428, Checkstyle 336) | 38.0 s, 1,042 |
| quarkus-getting-started | 20.2 s, 687 (host 333, augmentation 294) | 19.2 s, 671 (host 302, augmentation 310) | 22.3 s, 697 |

On this 24-thread box the three lint tools run together and commons-io's peak is at Maven's;
commons-text still loses by 57 MiB (Checkstyle and SpotBugs together beside the host), Quarkus
wins by 26. The host at these peaks is busy (its compiles' live state), not at its floor; the
walls of single runs in fresh homes vary with downloads and are not a claim.

**Rebased onto main `5bb124dd`: can the cold wall be kept?** (2026-12-01, worker S82; same
workstation, Temurin 25.0.4.1). `TestSelfHostJavaTree` alternated per round under one hold of the
shared lock (released between rounds), the order rotated, each run started at a 1-minute load
below 5 (or after 3 minutes; start loads 3.3–4.9), each in a systemd scope of its own whose
`cpu.stat` gives the cold build's user+system CPU (jkd, the host and every child; 0.1 s samples).
Arms: (A) main; (B) the rebased branch; (C) B with `-XX:GCTimeRatio=12` (G1's default, by the
branch's own switch `JK_PACK_HOST_JVM_ARGS`, which comes after the pack's flags and wins); (D) B
with `-XX:ParallelGCThreads=16` (shorter young pauses for the more frequent collections). Six
rounds; medians (min–max); peaks in MiB, walls in s, CPU in CPU-s:

| arm | cold | cold tree peak | host peak | cold CPU | no-op | settled no-op (host MiB) | body edit | ABI edit |
|---|---|---|---|---|---|---|---|---|
| A main | 37.74 (37.34–38.40) | 2,238 (2,001–2,311) | 2,173 | 252.9 (247–260) | 0.145 | 0.088 (849) | 0.433 | 10.72 |
| B branch | 39.26 (37.94–43.07) | 1,705 (1,572–1,948) | 1,632 | 259.9 (257–284) | 0.107 | 0.086 (480) | 0.427 | 10.68 |
| C B, `GCTimeRatio=12` | 38.00 (37.77–42.30) | 2,131 (2,012–2,211) | 2,062 | 256.8 (250–269) | 0.105 | 0.086 (490) | 0.446 | 10.55 |
| D B, 16 GC threads | 38.29 (37.40–41.44) | 1,712 (1,662–1,914) | 1,643 | 266.9 (260–279) | 0.104 | 0.086 (478) | 0.432 | 10.44 |

Paired against A in the same round (median, min–max): B cold +1.70 s (−0.46…+5.37), peak −492
(−720…−53), CPU +7.9 (−1.8…+27.0); C cold +0.44 (−0.63…+4.77), peak −89 (−213…+11), CPU +2.8;
D cold +0.56 (−0.95…+3.91), peak −455 (−617…−339), CPU +14.2. Rounds 4 and 5 ran into other
workers' load (B, C and D 39.5–43.1 s while A ran 37.5–37.7); in rounds 0–3 alone the cold medians
are A 37.95, B 38.49, C 37.93, D 37.60 s, CPU A 252.9, B 259.9, C 254.8, D 264.6. Four more A/D-like
pairs with `ParallelGCThreads=18` (G1's own count on 24 threads) were too noisy to read: one A run
took 46.3 s at the same start load, the 18-thread runs 36.8–48.2 s and 249–287 CPU-s.

Read: `GCTimeRatio=4` buys 450–490 MiB of cold peak for about 0.5 s of quiet cold wall (1.7 s
paired over all six rounds) and 3 % more CPU (more young collections). G1's own ratio keeps the
host at rest (the settled no-op's host 849 → 490 MiB, 10 s after the build likewise) and 90 MiB of
the peak at main's wall and CPU. More GC threads keep both peak and quiet wall but cost 5–6 % more
CPU and are a fixed count (16 would oversubscribe a 4- or 8-core runner). Taken: C, the branch
without `GCTimeRatio=4`.

## Branch `devloop`: `jk dev` with `[dev.sidecars]` (2026-12-01, worker S83, JK-YZ6TD)

Main `c2bdfea4`; this machine (Fedora, 30 GiB, loads 4 to 39 with other workers beside it, said
per figure). jk-examples at upstream main `77ddd1c`. Every run: a fresh copy of the scenario in a
fresh git repository, a fresh private home (empty stores, Maven Central and npm reached), the Go
jk's run `jk migrate` then `jk build`, jk 0.60.0's (from `packs/java/build-home.sh`'s download) `jk
build`, then jk 0.60.0's own `scripts/example-dev-smoke.sh` with `JK_BIN` set (`jk dev -O jsonl`
until `dev-ready`, every front door fetched, the scenario's `dev-checks` through the first, Ctrl-C,
exit 130, every `app-started`/`sidecar-started` pid gone). One run each, outside the heavy lock,
one at a time. Containers: one private Podman root under the scratch directory (graph, run root,
file locks, netavark state, volumes; the session's runtime directory for systemd's scopes only),
removed at the end.

| scenario | Go jk before (main) | Go jk after | jk 0.60.0 |
|---|---|---|---|
| 02-services/grails-app | fail: `unrecognized command 'dev'` (exit 64), as every row | **pass** (front door: the port the app logs, 8080) | fail: no `dev-ready` within 180 s (no probe, no front door) |
| 02-services/spring-boot-jpa-enhanced | fail | fail: `/` answers 404 (the smoke fetches the front door's `/`; the app has no root page) | fail: no `dev-ready` |
| 03-fullstack/angular | fail | fail at once: "jk dev cannot start: nothing to run" (a front end alone; the old jk ran `ng serve`) | pass (`ng serve`, :4200) |
| 03-fullstack/next-standalone | fail | fail: `jk build` fails, Next.js refuses its pinned version (`SecurityFatalError`) | fail: `jk dev` ends (the same refusal in its dev server) |
| 03-fullstack/spring-boot-spa | fail | **pass** (:8080 serves the bundle and `/api/hello`) | pass (Vite :5173) |
| 03-fullstack/sveltekit-node | fail | **pass** (:3000, the built node server, not Vite) | pass (Vite :5173) |
| 03-fullstack/two-frontends | fail | fail: Next.js refuses (storefront), as above | fail: the same refusal in its storefront sidecar |
| 03-fullstack/vite-react | fail | **pass** (:8080) | pass (Vite :5173) |
| 03-fullstack/vite-sidecar | fail | **pass** (:8080, its `[dev] ready` URL) | pass (Vite :5173) |
| 06-production/hotel-reservations | fail | fail: PostgreSQL pulled, initialised and ready, the app held for it (`run-before`), then the app exits: `ClassNotFoundException: org.postgresql.Driver` (the Java pack leaves `service`'s runtime dependency out of `rest`'s lock section and Boot jar). **Pass** with `postgresql` declared in `rest` | pass (`ng serve` :4200, `/api/hotels`) |
| **pass** | **0 of 10** | **5 of 10** (6 with hotel's one-line workaround) | **6 of 10** |

Where the Go jk passes and the old one used Vite or `ng serve`, the front door is the JVM serving
the built bundle (no hot reload): the session says so per front-end member. Two of the Go rows
needed fixes found on the way, each now in the branch: a log line's timestamp was taken for the
app's port (`19:14:29` → 14) and a JDBC URL made PostgreSQL's 5432 the front door (only a line that
says the program serves names its port; MCP's `run start` shares the heuristic and the fixes).

**Edit to serving the new response** (a body edit, the file written to the URL answering
differently, polled every 20 ms; three edits alternating, the second undoing the first: all cache
hits, which before branch `devloop`'s last fix kept the edited program running):

| | Go jk | jk 0.60.0 |
|---|---|---|
| vite-sidecar (`demo/Api.java`'s reply), load 22 / 15 | 0.35, 0.38, 0.35 s | 1.39, 0.43, 0.37 s |
| hotel (`CatalogController.hotels()` reversed), load 7 / 18 | 5.10, 3.63, 4.25 s | 2.77, 1.76, 1.72 s |

**A loss on hotel.** The Go jk's restart is the run build (compile 1.1 s and the Boot jar 0.34 s on
the first edit; cache hits on the undo) plus stopping the old JVM (0.35 s) and a cold start of the
packaged app (Spring says 2.4 to 2.7 s). jk 0.60.0 ran the app from its classes directory with
Spring Boot DevTools (the project has it), an in-process restart: one app pid for the whole session.
On vite-sidecar, a plain JVM server, the Go jk is level or faster.

**At rest** (20 s after ready; resident set of every process of the session's tree, the
container itself outside it under conmon for both):

| | Go jk | jk 0.60.0 |
|---|---|---|
| vite-sidecar | 236 MiB, 4 processes: client 14, jkd 37, Java pack host 126, app 64 | 440 MiB, 5: client 46, engine 153, app 63, Vite (npm 72 + node 117) |
| hotel | 794 MiB, 9: client 14, jkd 47, pack host 143, app 467, `podman compose` chain 138 | 1,739 MiB, 12: client 48, engine 140, app 342, `podman compose` chain 139, `ng serve` 939 + 94 + npm 72 |

Without the Node dev servers the Go jk does not run: vite-sidecar 236 against 255 MiB, hotel 794
against 656 MiB, the difference being the app (467 against 342 MiB: `java -jar` of the Boot jar
against the classes-directory launch on GraalVM 25 the old jk picked). jk's own share is 16 MiB
more (jkd + pack host + client 200 MiB against engine + client 184 MiB on hotel). No extra JVM for the
session: the pack host is the one every build uses.

**Stop.** Asserted by pid in e2e (`TestDev`: Ctrl-C, exit 130; `TestDevStopsWithoutItsClient`:
the client killed with SIGKILL, and `jk daemon stop`), each with a sidecar that starts a child of
its own; the smoke script asserts it on every scenario that got as far as `dev-ready`; hotel's
container stopped 0.1 s after the session's end (the stopped container and its volume stay, as
`docker compose up` and Ctrl-C leave them; the next session's `--force-recreate` replaces it). By
hand: with jkd killed by SIGKILL the app and the sidecar die (death signal to direct children), a
sidecar's own child does not, and the next jkd does not reap it (follow-up).

Fixture figures (the e2e's Go program and a shell sidecar, load 5): first `dev-ready` 6.1 s from
an empty cache, edit to `dev-ready` 1.0 s before the URL probe went brisk (50 ms for the first 2 s),
then within the 0.35 s above.

The gate, once, under the heavy lock on tip `88f4ca5d` (19:58–20:10, loads 10 to 19):
`scripts/ci/gate.sh assemble guard checks suites selfhost` all rc 0 (assemble 57 s, guard 61 s
with no `KeyContract` record and the tree left clean, checks 200 s, suites 283 s, self-host 76 s);
no Java changed, so no packtests. Self-host at load 10–11: cold 38.3 s, no-op 0.145 s, settled
0.096 s, body edit 0.52 s, ABI edit 13.8 s, against main's quiet 36.7–37.3, 0.13–0.14, 0.085,
0.41–0.45, 10.1–10.6: every figure over main's range, at a load main's were not taken at, and not
re-measured quiet. The build path the self-host takes touches none of this branch's code but the
daemon's `transient` test, one type switch per event.

## Branch `pins`: repository logins for plugin steps, what a migration keeps, compilers in the lock (2026-12-01, worker S84, JK-G7SZB, JK-5JBTY)

**Version moves.** Cause, for all three: `LoweredPins` (since jk 0.54.0) read a root whose version a
platform BOM supplies (`=platform-managed`, a Spring Boot or Micronaut starter) as an exact pin
below every release, and released every old-lock row only such roots reached before the relock
read the old lock as preferences. Under it the POM's own version wins: jaxb-core 4.0.9 asks
istack-commons-runtime 4.1.2 (its parent's jaxb-bom), hibernate-core 7.4.13.Final asks
hibernate-models 1.1.2 (its POM, its Gradle metadata and hibernate-platform agree), micronaut-inject
asks jakarta.inject-api 2.0.1; the old lock's 4.2.0, 1.3.1 and 2.0.1.MR are jk 0.20's resolution kept by
every relock up to 0.53.0. jk 0.60.0's own `jk lock` over the old lock moves the same two in
kitchen-sink (checked). Not POM against Gradle metadata, not BOM order, not a relocation, not version
ordering. Fix: a platform-managed root is no lower pin (`LockKeepsNewestPinTest`, which fails before
for the three platform cases).

**`jk migrate`, six scenarios, each from a clean private home** (the old lock's `[[artifact]]` and
`[[plugin]]` rows against the union of the new lock's member rows, `cmp.py` by name and version set):

| scenario | migration says | versions |
|---|---|---|
| 02-services/spring-boot-kitchen-sink | 98 rows kept, 0 moved (was 2 moved) | 98 of 98 equal |
| 02-services/micronaut-http | 72 kept, 0 moved (was 1) | 72 of 72 equal |
| 02-services/ktor-petshop | domain: 1 moved, `kotlin-stdlib 2.3.21 -> 2.4.21 (the manifest asks for this version)` | 129 of 130 equal; the stdlib is the declared Kotlin's (a choice, documented) |
| 01-start/kotlin-cli | 15 kept; the compiler plugin's pin carried (was "not carried") | 16 of 16 equal, `[[plugin]]` included |
| 02-services/quarkus-rest | 285 kept | 285 of 285 equal |
| 01-start/java-library | 35 kept | 35 of 35 equal |

Plugin rows that differ in every scenario are by design: the starter guard packs move to the
section's guards rows at 0.70.0, and `cc.jumpkick:jk-*` (jk 0.60's own build plugins) are not carried.

**Fresh locks, jk 0.60.0 against this jk** (no old lock; jk 0.60.0's `jk lock` and this jk's
`jk migrate`, each from an empty private home, artifact rows):

| project | shape | rows | differences |
|---|---|---|---|
| spring-boot-kitchen-sink | Spring Boot 4.1.2, JPA, AOT | 98 / 98 | none |
| micronaut-http | Micronaut 5 | 72 / 72 | none |
| quarkus-rest | Quarkus 3.40 | 285 / 285 | none |
| java-library | plain library | 35 / 35 | none |
| ktor-petshop | Kotlin workspace, two members | 130 / 130 | 2: kotlin-stdlib (old: 2.3.21 shared, 2.4.21 in app's partition; new: 2.4.21 in both members) and org.jetbrains:annotations (new adds 13.0 in domain) |

Both ktor differences are the per-member solve: jk 0.60.0 solved the workspace at once and
partitioned it, so domain shared what app's dependencies pulled (stdlib 2.3.21 from Ktor, annotations
23.0.0 from coroutines); this jk solves each member against its own graph and the Kotlin it compiles
with, so domain has stdlib 2.4.21 and the annotations 13.0 that stdlib's POM names. Both are
defensible; neither is the Go jk being wrong about a dependency.

**Compilers and compiler plugins** (lock rows, verified where):

| artifact | pinned | verified |
|---|---|---|
| Kotlin compiler plugin jars (`[[java.kotlin-plugins]]`, a carried plugin's all-open/no-arg) | `[[plugin]]` row, sha256 (as jk 0.60.0; carried by `jk migrate`) | fetched only with the row's digest (`RepoGroup.tryFetchArtifact(c, sha)`, `DownloadLeg.verifyPin`); no row: refused, naming `jk lock` |
| Kotlin build-tools closure (kotlin-build-tools-impl and its jars) | `[[tool]]` closure row + a row per jar | each jar's digest held to the rows before the compile is planned (`CompilerPins.check`); none: a warning |
| Groovy compiler closure | the same | the same |
| Scala compiler and bridge closure | the same | the same |
| kotlin-stdlib, groovy, scala-library on the compile classpath | `[[artifact]]` rows (runtime inject) | as every package file |
| plugin step tools (protoc, ANTLR, …), lock closures (Quarkus) | `[[tool]]` rows (unchanged) | on fetch (unchanged) |
| KSP's closure | not pinned | not verified (follow-up) |

**Logins.** Tests: `TestLoginGranter`, `TestValidateLogins`,
`TestLoginsReachTheWorkerThatAskedAndNothingElse` (Go, toy pack over the real worker contract),
`RepositoryLoginsTest` and `StepLoginsTest` (Java, a fake repository requiring Basic and Bearer),
`TestJavaThirdPartyPluginLogins` (e2e, offline), `TestJavaQuarkusRepositoryLogin` (e2e, network).

**Gate** (this machine, other workers' runs beside it). The one full run under the heavy lock, tip
`a8df6c1b` (load 5 to 20): assemble 0, guard 0, checks 0, suites 1 (`TestJavaSaysWhatItDoesNotBuild`
kotlin and groovy sources: the offline seed holds no compiler POMs, and pinning a compiler's closure
at lock time failed the resolve; fixed in `bd92609b`, a closure that cannot be resolved is left
unpinned and said at the compile; the test passes alone after it), selfhost 0, packtests 4
(`HttpPutFileReleaseTest.a_failed_upload_leaves_the_file_closed`, client-io, untouched here). Those two
stages rerun once under the lock on `bd92609b` (load 12 to 19): suites 0, packtests 0. Self-host on
`a8df6c1b`: cold 37.07 s (load 10.2), no-op 0.142 s, settled 0.084 s (load 9.4), body edit 0.40 s,
ABI edit 11.21 s (load 11.7), against main's quiet 36.7–37.3, 0.13–0.14, 0.085, 0.41–0.45,
10.1–10.6: the ABI edit 0.6 s over, at more than twice the quiet load, one run, not repeated.

**A sibling's runtime dependencies** (the coordinator's addition). Cause: `WorkspaceMerge` carried
only a sibling member's main and export externals into the member that depends on it, so a
sibling's `runtime` ones never joined the consumer's solve: hotel-reservations' rest lacked
service's `org.postgresql:postgresql` in its lock section, its run class path and its Boot jar
(`ClassNotFoundException: org.postgresql.Driver`). Now by scope, as Maven folds them: main and export
into main, runtime (and everything of a sibling reached through a runtime edge) into runtime, all of
them into test for a member only its tests reach; provided, optional, test and dev stay the
sibling's. The Gradle import's `api` (export), `implementation` (main), `runtimeOnly` (runtime) and
`compileOnly` (provided) follow. `WorkspaceMergeTest.a_siblings_dependencies_reach_the_member_by_scope`
and e2e `TestJavaSiblingRuntimeDependency` (app's lock section pins lib's runtime dependency at
runtime scope, `jk run` loads its class, a direct compile use is refused) fail before. hotel,
migrated from a clean home: 181 of 181 rows kept, rest's section pins postgresql 42.7.14 at
`runtime`, and its Boot jar holds `BOOT-INF/lib/postgresql-42.7.14.jar` (`jk build -m backend/rest`,
22.7 s; the application not started: it needs its PostgreSQL).

**Network e2e** (outside the lock, `JK_E2E_NETWORK=1`, on `a8df6c1b` plus the logins test fixes):
TestJavaQuarkus, PluginSpringBoot, Hibernate, JavaFX, Lint, LintCancel, ThirdPartyPlugin,
ThirdPartyPluginLogins, Grails and Migrate pass. TestJavaQuarkusRepositoryLogin failed twice on
Central's 429 passed through by the test's mirror, then found a real gap (the lock-closure path
missed a host login of jkd's store; fixed in `01722cb5`), then passed its build behind the
authenticated mirror: 2452 of jkd's requests and 270 of Quarkus's resolver's carried the login; one
resolver request was challenged (401) before it sent the login, as Maven's resolver does.

## Branch `platforms`: Windows and macOS after a week of change (2026-12-01, worker S88, JK-F7EZ4)

`TestSelfHostJavaTree` (43 members, 148 actions) on the Windows test host (i7-12700H, 20 threads,
Windows 11 Pro 26300, Microsoft JDK 25.0.4) while a WSL guest on it ran other work (CPU 40–85 %
when sampled; the walls are not quiet figures), against this host the same evening (24 threads,
load 0.1–3.4) and the Mac test host (M4, 10 cores):

| | Linux | macOS | Windows, main | Windows, this branch |
|---|---|---|---|---|
| cold build | 36.5 s | 38.2 s | 151–170 s | 123 s |
| warm no-op | 0.10 s | 0.11 s | 1.22–1.55 s | 0.66 s |
| its plan, from the plan cache | 25 ms | 19 ms | 349–540 ms | 82 ms |
| body edit | 0.42 s | 0.52 s | 2.49–3.16 s | 1.43 s |
| ABI edit (48 compiles) | 10.5 s | 10.8 s | 43.7–51.3 s | 36.6 s |

Where the Windows no-op went (`JK_PHASES`, the same run's Linux trace beside it): the plan 349 ms
against 25 ms, the 148 actions' checks 3.9 s summed against 0.24 s (prepare 1.0 s, cache lookups
0.4 s, restore checks 0.44 s, build reports 0.56 s), all file metadata and small reads. A stamp
cost 30–97 µs a file there (`os.Stat`, then an open, two queries and a close for the change time
and the file index) against 1–2 µs on Linux, the same in a Defender-excluded and a scanned
directory; `GetFileInformationByName` (Windows 11 24H2 and later) gives the same fields in 5 µs.
With it (this branch) the plan is 82 ms and the checks' prepare 0.75 s; what remains is lookups
(0.3 s) and reports (0.5–0.7 s) reading files, not stamping them. The cold build and the ABI edit
are compile time in the pack's host, 4× Linux's on a host whose WSL guest was busy: not measured
quiet, so not attributed.

## Branch `hostjdk`: a first run with no JDK (2026-12-01, worker hostjdk, JK-36XDN)

A machine with no JDK 25 could not use the Java pack: the host needs one, and the catalog that
`jk toolchain install jdk 25` reads is the host's. jkd now downloads the host's JDK itself, with no
JVM, from the list the pack pins (`packs/java/host-jdk.json`: Eclipse Temurin 25.0.5.1 from
Adoptium's GitHub releases, one build per platform, sha256 and size checked against Adoptium's API
by `TestHostJDKTable`), verifies it, and installs it into `<home>/toolchains/jdk/temurin-25.0.5.1`,
the identity and tree an explicit `jk toolchain install jdk 25` makes. Each run below: a private
`JK_HOME` and HOME (USERPROFILE, APPDATA, LOCALAPPDATA on Windows), no `JAVA_HOME`, no JDK on
`PATH`, discovery on (Linux: this host's `/usr/lib/jvm` holds only a JRE, which is no JDK; the Mac
has nothing in `/Library/Java/JavaVirtualMachines` and no Homebrew JDK; Windows' Microsoft JDK is on
no path the pack looks at once `PATH` is cut), the branch's binaries and assembled pack. "Download"
is jkd's own figure for fetch, verify and unpack (its log's `host toolchain installed`).

| | archive | download, verify, unpack | first `jk build` | second |
|---|---|---|---|---|
| Linux amd64 (this host, load 3–5), javaapp | 134 MiB tar.gz | 6.3 s (4.9–7.3 s over four homes; 27 s once) | 9.2 s | 0.03 s |
| macOS arm64 (the Mac test host, load 10–22 from other work), a one-class project | 130 MiB tar.gz | 16.9 s | 21.5 s | 0.12 s |
| Windows amd64 (the Windows test host, CPU 46 %), a one-class project | 134 MiB zip | 9.3 s | 13.8 s | 0.13 s |

The first build's line (non-interactive; a terminal draws the download as a live row under the
build tree): `JumpKick Java runs on JDK 25 and none is installed: downloading JDK temurin-25.0.5.1
for linux-amd64-gnu (134 MiB) from Eclipse Adoptium, github.com into <home>/toolchains, once
(toolchain-download=false refuses)`, then `JDK temurin-25.0.5.1 is installed in … (134 MiB in
6.3s)`. The unpacked JDK is 304 MB on Linux.

Refusals (Linux, private homes): `--offline`, `JK_TOOLCHAIN_DOWNLOAD=0` and `[config]
toolchain-download = false` in the project's `jk.toml` stop in 0.03 s with `not downloaded: … Run
\`jk toolchain install jdk 25\` to install it (verified by digest), or install one yourself and set
JAVA_HOME or JDK_HOME`; a mirror on an unroutable address (`JK_PACK_HOST_JDK_URL`) stops after 10 s
(one connect timeout) with nothing but the store's lock file left. `jk toolchain install jdk 25` in an
empty home installs it in 8.2 s; `jk toolchain install jdk =21` installs the host's 25 first, says
so, then Temurin 21.0.13.1 from the pack's catalog (18 s for both). Maven Central answered 429 to
this network during every run; the builds passed all the same.

Not measured: Linux arm64 and macOS amd64 (pinned and checked against Adoptium, not run); Windows
arm64 has no pinned build (Temurin ships none): jk says so and to install a JDK (the gate test's
"no platform build" case).

## Branch `platp1`: one workspace per directory, Windows ACLs, the toolchain rebind (2026-12-01, worker platp1; JK-JM8HX, JK-SXAGQ, JK-7K5F2)

**A workspace reached through a link.** jkd kept a workspace entry (pack host, plan cache, graph) per
spelling of its root. macOS's temporary directory is under the `/var` link, so `TestJavaRefactor`
built through one spelling and asked through the other: 4 of 9 cases "no exact facts for its
content" on the Mac test host. Linux passed only because its cases happened to build first under
the agent's spelling: a build through a link and a rename by the real path fail the same way here
(`TestJavaRefactorThroughALink` fails on Linux without the fix, 2.3 s; the daemon log showed
"refactor: no graph yet" and `reports: 0` under the second spelling). The pipeline now opens a
directory by its real path. Mac, with the fix: `TestJavaRefactor` 9/9, `TestJavaRefactorThroughALink`
and `TestGoRefactor` pass. The whole e2e suite on the Mac (private home, network, the owner's JDK 25
by `JAVA_HOME`), base against branch: the same 11 tests fail on both (tool runs, toolchain verbs,
IDE, import, export, a shell hook, a repository login: not this branch's, not investigated),
`TestJavaRefactor` fails only on base, `TestTwoMemberWorkspace` failed only on the branch until its
expectation took the real root (`project/info` names the real path now). Unit suites on the Mac:
`TestNoticesUpToDate`, `TestListFieldsReadAsAll` and a jkd version-skew case fail on base and branch
alike (a vendored tree, no module cache there).

**commons-text's 4 GraalJS tests.** The import reads the POM as JDK 17 and folds in its
`java-11-21` profile (GraalJS 22.3.5); the tests ask for 17 softly, and on a host with only JDK 25
they run on 25 (jk says so: "no JDK 17; they run on …-25, the nearest installed above it"). Maven
3.9.11 on Temurin 25 here: its own profile (`java-22-up`, GraalJS 25.0.1) passes the two classes;
with `-P '!java-22-up,java-11-21'` it fails the same 4 ("No script engine named JavaScript"). Linux
passes because a JDK 17 is installed (`TestRealProjects/commons-text` with `[java.test] jdk = 25`
asked: 1832/0/6 on temurin-17, the setting found no line to replace). Windows: on 25, 1828/4/6;
after `jk toolchain install jdk '>=17 <18'`, on temurin-17, exit 0. Mac: after the same install the
tests stayed on 25 until jkd restarted: the binder remembered the 25 binding while its home existed.
Fixed here (an install drops its kind's memos); Mac with the fix: on 25, 4 failed; installed 17;
next run on temurin-17, 0 failed. Left: the import's fold against the tests' soft JDK (proposed).

**Windows ACLs.** Build-tagged tests on the Windows test host (elevated ssh session, temp under a
directory inheriting `Authenticated Users: Modify` from `C:\`): `osfile` (Everyone: Modify named,
Read is no write, deny and inherit-only entries, `MkdirPrivate` under a broad parent), `trust`
(both lists and their directory), `creds` (BUILTIN\Users: Read refused), `transport`, and `cmd/jk`'s
trust and doctor tests pass. The real `jk.exe`: `jk trust add` under a home outside the profile made
`state` owner-only (`<user>:(F)`, `(OI)(CI)(IO)(F)`, nothing inherited); after `icacls … /grant
*S-1-1-0:(M)` on the list, `jk trust list` refused it naming Everyone (S-1-1-0) and the `icacls`
fix. Before the branch the creds and trust unit tests wrote their files under such a directory and
passed: what they wrote was readable (creds) or writable (trust) by others.

**Gate** (`scripts/ci/gate.sh assemble guard checks suites selfhost`, tip `ff521766`, load 0.1 at
start, 4.6–21 during): all passed: assemble 55 s, guard 71 s, checks 199 s, suites 300 s (e2e 298 s,
packs/java 256 s), self-host 71 s: cold 37.0 s (load 9.0), no-op 0.102 s, settled no-op 0.087 s
(plan 17 ms), body edit 0.41 s, ABI edit 10.5 s (load 9.7): within the last entries' 36.7–37.3 /
0.10–0.14 / 0.41–0.45 / 10.1–10.6 s at a higher load. The real-path resolution per request (one
`EvalSymlinks`) is not visible in the no-op.

## Branch `heapnotes`: a test JVM's heap learned, the width of a fresh-JVM-per-class suite (2026-12-02, worker S86, JK-RM596)

`TestRealProjects/<row>$` on the second quiet box (7 CPUs by cgroup quota on a 20-CPU host shared with
another container, P- and E-cores; about 20 GiB; Temurin 17.0.21 / 21.0.12.1 / 25.0.5, Maven
3.9.11), fresh private homes, `JK_E2E_SCOREBOARD_TRACE=1`, `JK_E2E_SCOREBOARD_AFTER_TEST=0`,
`JK_E2E_SCOREBOARD_RETEST=1` (the same tests again with `--rerun` on the same home: where a learned
heap shows). Before is main `7339b4c1` with its pack, after this branch (`478fc324`) with its pack;
each round under that box's heavy lock, the six rows one after another. CPU is the sum over every
process of the step from the trace (a process ending between two 250 ms samples loses its last
quarter second). `JK_E2E_SCOREBOARD_JK_TEST_ENV` (new) adds variables to the test steps (here a GC
log through `JAVA_TOOL_OPTIONS`); jkd's `memory.json` and log are kept beside the logs.

**Timelines on main** (one run each, GC logs of every test JVM):

- *commons-collections* (reused JVMs, one heavy class). First run: a listing JVM (1.2 s, 253 MiB)
  and two pull JVMs at `-Xms64m -Xmx2048m` for 45 and 51 s: the heavy one 1,051 MiB resident, its
  heap at most 822 MiB before a collection, 524 MiB after one, 842 MiB committed (139 collections);
  the other 321 MiB resident for a heap that held at most 110 MiB and kept 15 MiB live, 168 MiB
  committed. Two at once: the cold split. The lease: 4.5 GiB ceiling, 1.0 GiB reserved; resident
  peak 1,444 MiB. Tree peak 1,667 MiB (heavy JVM 1,034, the other 314, host 230, jkd 70), 57.9 s,
  165 s of CPU. Second run: the walls split four (each JVM 2.0 s after the listing): the heavy one
  763 MiB resident (524 MiB live, 621 committed), three light ones 279–293 MiB (8–11 MiB live,
  158–190 committed); 9.0 GiB ceiling, 3.1 GiB reserved, 1.8 GiB resident; tree 1,927 MiB, 35.8 s,
  214 s of CPU. A light JVM is half heap, half the JVM's own (metaspace, code, threads, GC).
- *commons-io* (`classes-per-jvm = 1`, the suite's own `-Xmx25M`). 248 classes, 249 JVMs, 152 s of
  class walls (the slowest 35 s, the ten slowest 102 s). First run three at once (`TestJvms.perClass`:
  half the cores), each 100–150 MiB resident for 26 MiB of heap; tree 683 MiB (host 219, three JVMs
  345, jkd 54), 169 s, 801 s of CPU (4.7 cores busy: the JVMs' starts). Second run five at once
  (the walls split over the half-core floor): 1,019 MiB, 172.8 s, 1,102 s of CPU: two more JVMs,
  300 MiB and 300 s of CPU more, for no wall.
- *The Java-only jk 0.60.0* on commons-collections: first run a listing JVM at `-Xmx256m`, two pull
  JVMs at `-Xms64m -Xmx2048m -XX:SoftMaxHeapSize=551m` (1,092 and 447 MiB), the engine 380 and its
  daemon 293: 2,221 MiB, 56.8 s; second run four JVMs at `-Xmx1344m` (its learned heap: 1.3 times the
  suite's heaviest peak, one figure for all four): 1,069 + 562 + 387 + 348 MiB, 2,878 MiB, 42.3 s. On
  commons-io it fails to compile the tests (`newFileSystem` is ambiguous), as on board2.

**What changed** (`docs/design/leases.md` section 16): each test JVM says the most its heap held
before a collection; jkd remembers it per test action under the tests' JDK line and JVM flags and
hands it back, grown with the suite's sources; the next run's `-Xmx` is 1.3 times it (256 MiB to a
quarter of RAM), a climb's rung kept; a suite's own `-Xmx` untouched. A fresh-JVM-per-class suite
runs as many at once as its work pays for (two for commons-io, on 7 cores as on 24). Learned heaps
seen in `memory.json` after the first run: commons-collections 676 MiB → `-Xmx896m` (582 after its
second), jackson-core 737 → `-Xmx960m`, assertj-core-tests 1,047 → `-Xmx1408m`, assertj's small
suites 39–84 MiB → 256 MiB.

**Before and after**, test step, three alternated pairs (A: before then after; B: after then
before; C: after then before). Each cell: tree peak MiB / wall s / CPU s; first run, then the second
on the same home. † a round where the box's neighbour took the cores (CPU time inflated 1.5–2.5×
for the same work, E-cores): its walls say nothing. The reference tools once, same box, the same
hour: Maven (its fork and Maven itself) and the Java-only jk 0.60.0 (first run only; its
commons-collections second run from the timeline above).

| row | run | before A / B / C | after A / B / C | Maven | Java-only jk |
|---|---|---|---|---|---|
| commons-io (`-Xmx25M`, a JVM per class) | first | 762 / 173.3 / 834; 694 / 220.3 / 1,013†; 684 / 269.3 / 1,473† | **617** / 189.0 / 729; **573** / 189.1 / 722; **605** / 226.8 / 909† | 579 / 316.6 / 652 | red (test compile) |
| | second | 977 / 175.8 / 1,129; 822 / 192.2 / 1,218; 1,169 / 180.2 / 1,287 | **580** / 179.1 / 781; 595 / 302.5 / 1,350†; **611** / 180.5 / 796 | | |
| commons-collections | first | 1,688 / 60.7 / 183; 1,770 / 66.2 / 199; 1,546 / 63.9 / 190 | 1,555 / 62.8 / 188; 1,653 / 149.7 / 467†; 1,527 / 66.2 / 196 | 1,650 / 124.6 / 153 | 2,238 / 59.2 / 183 |
| | second | 2,061 / 36.4 / 219; 1,961 / 41.4 / 244; 1,900 / 38.9 / 226 | **1,800** / 38.7 / 227; 2,138 / 65.0 / 371†; **1,832** / 38.5 / 237 | | 2,878 / 42.3 |
| commons-lang (its own `-Xmx1G`) | first | 2,134 / 92.0 / 202; 2,443 / 167.5 / 495†; 2,257 / 94.0 / 236 | 2,141 / 93.3 / 215; 2,143 / 93.4 / 217; 2,206 / 93.4 / 228 | 2,102 / 175.4 / 190 | 2,598 / 107.8 / 275 |
| | second | 1,909 / 81.9 / 196; 3,206 / 91.1 / 603†; 2,072 / 82.0 / 216 | 1,894 / 82.0 / 208; 1,921 / 82.5 / 210; 2,068 / 82.1 / 212 | | |
| gson | first | 1,057 / 15.8 / 104; 1,168 / 16.2 / 108; 1,163 / 16.1 / 109 | 968 / 15.7 / 105; 1,123 / 21.5 / 161†; 1,090 / 16.8 / 112 | 534 / 9.7 / 28 (stops at test-jpms) | red (board2) |
| | second | 730 / 5.1 / 106; 784 / 5.6 / 109; 717 / 5.2 / 110 | 735 / 5.4 / 108; 733 / 7.2 / 164†; 839 / 5.3 / 113 | | |
| jackson-core | first | 1,563 / 19.0 / 83; 1,549 / 30.4 / 116; 1,538 / 20.0 / 88 | 1,607 / 19.4 / 85; 1,590 / 23.5 / 114; 1,750 / 20.0 / 90 | 2,253 / 30.1 / 62 | red (board2) |
| | second | 2,429 / 13.3 / 115; 2,043 / 16.9 / 139; 2,397 / 13.8 / 118 | **2,006** / 14.1 / 118; **1,861** / 17.4 / 156; **2,009** / 13.8 / 123 | | |
| assertj | first | 2,342 / 58.3 / 308; 2,298 / 71.4 / 403†; 2,487 / 58.3 / 312 | 2,391 / 57.7 / 306; 2,620 / 105.7 / 556†; 2,355 / 76.3 / 398† | 2,039 / 62.0 / 157 | 2,350 / 51.9 / 308 (54 failed) |
| | second | 2,349 / 29.2 / 316; 2,443 / 38.0 / 431†; 2,481 / 29.5 / 321 | **2,304** / 29.9 / 318; **2,289** / 55.0 / 583†; **2,296** / 32.7 / 377 | | |

Counts were the same on every run of a row (commons-io 6274/0/26, commons-collections 17949/0/82,
commons-lang 85478/9/15, gson 4631/2/19, jackson-core 1472/0/2, assertj 20504/0/45); commons-lang's
nine time-zone cases and gson's two JPMS cases fail as on main.

**guava** (its suites set their own `-Xmx1536M`: no heap is learned; not a JVM-per-class suite),
first runs, three alternated pairs (after, before; before, after; after, before): before 424.8 s /
4,069 MiB / 1,515 s of CPU, 460.4 / 4,057 / 1,681, 415.2 / 4,344 / 1,483; after 418.5 / 4,440 /
1,510, 425.3 / 4,441 / 1,541, 417.2 / 3,972 / 1,492; Maven 485.7 s / 4,651 MiB / 793 s; counts
1723780/0/519 on every run. Walls level (testwall's last: 405 s). The peak follows the host's own
maximum, 1,127–1,413 MiB on both trees (G1's growth of the host's heap, section 15): 4,069–4,344
before, 3,972–4,441 after, not attributable either way.

**jk's own suite through jkd** (`TestRuntimeHostsJkd`, `JK_RTB_UNTIL=tests`, the same box; first
run cold, second with `JK_RTB_TEACH=1`: a cold build and the suite first, unmeasured, then the
measured run starting from what jkd remembered; the teaching run now teaches when the suite is red,
as it is in this harness: 10 of 2,656 cases fail on both trees). Whole test suite, wall / tree peak
/ test JVMs' peak sum (largest) / CPU:

| | before | after |
|---|---|---|
| first run | 98.6 s / 2,495 MiB / 860 (698) MiB / 646 s | 97.2 s / 2,413 MiB / 821 (673) MiB / 639 s |
| second run | 96.0 s / 2,422 MiB / 783 (640) MiB / 631 s | 97.3 s / **2,268** MiB / **665 (353)** MiB / 637 s |

The pinned Java jk's run of the same suite (`scripts/ci/java-pack-tests.sh`, the gate's packtests
stage on the workstation, 17,600-odd tests): 117 s, engine peak 6,823 MiB (not this branch's
code: the pinned engine runs it).

**The width of commons-io, both axes** (quiet runs only; one JVM per class, 248–249 JVMs):

| at once | tree peak | wall | CPU | where |
|---|---|---|---|---|
| 1 | — | 315 s | — | branch `testrun`'s row (one JVM at a time) |
| **2 (this branch, cold and recorded)** | 573–617 MiB | 179–189 s | 722–781 s | rounds A–C |
| 3 (main, cold: half the cores) | 683–762 MiB | 169–173 s | 801–834 s | timeline, round A |
| 5 (main, recorded: the walls split) | 977–1,019 MiB | 173–176 s | 1,102–1,129 s | timeline, round A |
| Maven (one fork at a time) | 579 MiB | 317 s | 652 s | same hour |

The JVMs' starts are CPU (4.7 cores busy at three): past two, each JVM buys little wall and costs
100–150 MiB and CPU. On the 24-core workstation main ran twelve (2.2–2.4 GiB, JK-EGXNS); the rule
gives two there as well (`TestJvmsTest.theWidthOfAJvmPerClassSuiteFollowsItsWorkAndItsJvmsMemory`;
not measured on that box). Suites whose JVMs run many classes keep their walls split:
commons-collections' second run still splits four ways (38.5–38.9 s against Maven's 124.6 s).

**What still loses** (test step against Maven's, quiet rounds): gson 968–1,123 against 534 MiB (the
host compiling the tests, three test JVMs; Maven's run stops at test-jpms); assertj 2,289–2,391
against 2,039 MiB (assertj-core-tests' one JVM at 1.25 GiB for 1.05 GiB at its fullest, as large as
Maven's fork; the host 0.5–0.7 GiB beside it); commons-collections' second run 1,800–1,832 against
1,650 MiB (four JVMs where Maven runs one; 38.5 against 124.6 s); commons-lang 2,141–2,206 against
2,102 MiB (the suite's own `-Xmx1G` JVMs; 93 against 175 s); commons-io's wall against main's
first run, 16 s (2 JVMs for 3). jackson-core's first run (no note yet) 1,590–1,750 against main's
1,538–1,563 MiB, over in all three pairs (40–210 MiB) and not attributed: on a first run the only
change inside its test JVMs is the collector listener (`HeapWatch`); a loss until shown otherwise.

**Verification** (the workstation, 24 threads, shared; tip `478fc324`): `scripts/ci/gate.sh
assemble guard checks suites selfhost packtests` under the heavy lock, every stage rc 0 (load
8–17): self-host cold 38.3 s, tree 2,054 MiB, no-op 0.106 s, body edit 0.39 s, ABI edit 11.4 s (load
9.6); packtests 117 s, engine peak 6,823 MiB. `KeyContract` SUITE recorded `a05a8eee45c0` from
the guard's own message. Outside the lock: `TestJava(Quarkus|PluginSpringBoot|Hibernate|JavaFX|
Lint|ThirdPartyPlugin|Grails|SplitRace)` pass (9 tests); `go test ./packs/java/...` on
The second quiet box pass (the split, race, ladder, lease and heap tests among them).

## Branch `jdkrange`: a folded `<jdk>` profile holds the tests to its range; the trust list from jkd (2026-12-02, worker jdkrange; JK-Z0707, JK-Q69V6)

**commons-text 1.15.0 with only JDK 25 visible** (private home, `JK_TOOLCHAIN_DISCOVER=off`,
`JAVA_HOME` the system's OpenJDK 25, network on). `jk import` reports "tests held to JDK 17 to 21
… profile java-11-21 (jdk [11,22)) was folded in as on JDK 17 …" and writes `[java.test] jdk = {
version = "17", through = "21", required = true }`. `jk test`: jkd downloaded Temurin
21.0.13.1 for the tests' role and ran them there: 1832 passed, 0 failed, 6 skipped, 36 s wall
(load 2.4, the pack host's own Temurin 25 downloaded in the same run). The first try failed: the
pack's "nothing in the range" error made the plan fail before jkd's staged download, so a plan
error now carries its actions and jkd plans again with the role fetched; `toolchain-download =
false` (`JK_TOOLCHAIN_DOWNLOAD=0`) now refuses a staged role's download too (it governed the host
bootstrap only), and the refusal names the range and `jk toolchain install jdk '>=17 <22'`.

**Cached Maven projects re-imported** (20 under the owner's agent-loop scratch, copies in a private
home): the first cut held 7 to JDK 17–20 (commons-cli, -codec, -csv and -text through
commons-parent 105's Checkstyle `[17,20]`, 7 gson modules through Error Prone's `[,21)`,
mapstruct-record through a `17` profile), none of which change what the tests run on. A profile
now bounds the range only when it folds in a dependency, a test runner's settings or a property a
dependency's version names: then only commons-text gains a requirement (17–21). The scoreboard's
own clones are not cached here; its other projects were not re-imported.

**Trust list.** `TestJavaThirdPartyPlugin` gained a step: the list made writable by others refuses
the next plan naming the file and principal, made private again it builds. Linux: passes. Windows
test host (elevated ssh, private `USERPROFILE`, Go 1.27.3 unpacked in scratch): passes; the refusal
read "… The trust list trusts nothing: …\state\trusted-plugins.toml grants Everyone (S-1-1-0)
access; jk trusts nothing from … icacls … /inheritance:r /grant:r …"; `internal/trust`,
`internal/osfile` and `TestTrustPluginsIsJkdsCheckedRead` pass there too.

**Gate** (`scripts/ci/gate.sh assemble guard checks suites selfhost packtests`, tip `5a1fdad7`,
load 0.4 at start, 10–22 during): all passed: assemble 5 s, guard 24 s, checks 203 s, suites
290 s, self-host 73 s, packtests 108 s. Self-host: cold 38.4 s (load 10.2), no-op 0.100 s, settled
0.086 s (plan 26 ms), body edit 0.51 s, ABI edit 10.2 s (load 9.0): cold and body edit above the
last entries' 36.7–37.3 / 0.41–0.45 s at a load of 10 (other workers); nothing on the build path
changed but the plan-error retry, which a green plan never takes.

## Branch `mace2e`: the full e2e suite on macOS (2026-12-02, worker mace2e, JK-EW7EM)

The Mac test host (M4, 10 cores, 16 GiB, macOS 27.2), the tree built there with its Go 1.27.4 and
the Java pack assembled there (50 s, a private build home); every run under a private `HOME`, a
clean `PATH`, `TMPDIR=/var/tmp/mace2e/t` (under the `/var` link, as macOS's own temporary
directory is), and a Temurin 25.0.5.1 unpacked in the scratch directory and named only by
`JAVA_HOME` (nothing in `/Library/Java`). `go test -count=1 ./e2e` as the gate's suites stage runs
it (load 2–14 from the suite itself):

| | passed | failed | skipped | wall |
|---|---|---|---|---|
| main (`fea82849`), offline | 49 | 0 | 157 | 126 s |
| main, `JK_E2E_NETWORK=1` | 157 | 6 | 43 | 682 s |
| main, network, a 50-character `TMPDIR` (macOS's own length) | 157 | 6 | 43 | 655 s |
| this branch, network (`c4bc1742`; again at `acee95a9`) | 163 | 0 | 43 | 633 s; 564 s |
| this branch, offline with the build home's seed (`packs/java/test-seed.sh`) | 140 | 5 | 61 | 277 s (with packs/java) |

The six on main: `TestJavaToolchainVerbs` and `TestZeroConfigGoModuleNoHarnessWords` (`jk jdk` and
`jk toolchain` listed no JDK: the toolchains calls discovered with jkd's minimal environment, never
the client's `JAVA_HOME`), `TestJavaFreshFactsOnAsk` (the graph's fresh compile, a job with no
client environment, found no JDK and downloaded one into the test's store: 294 MB, 5.0–6.4 s, no
log line, so every question's 2 s budget ran out; after: 151 ms and no download),
`TestJavaIdeAfterTheHostIdledOut` (the same download inside `jk ide`'s sync outlasted the 1.5 s idle
bound between reading the members and asking for the model: "member lib was not read"; fixed
twice, each verified alone on the Mac with the other reverted), `TestJavaIde` (the preview names the
real `/private/var` path) and `TestShellHook` (the hook's shell has no `JAVA_HOME`; Linux passed only
because `/usr/lib/jvm` holds JDKs). On Linux the e2e children find a JDK in `/usr/lib/jvm` and
the stores are seeded from the account's, so none of the first three showed there.

Not reproduced: the earlier run's "tool runs, import, export, Quarkus login" passed in all three
network runs here. That run used the owner's JDK; this network's Maven Central answered 429 for
minutes at a time during these runs too (the rate-limit warnings in the daemon logs), and
`TestJavaQuarkusRepositoryLogin` proxies about 2,800 requests in one `jk build` (602–656 s against
the harness's 10-minute bound per jk run), `TestJavaToolRun` and `TestJavaExport` took 150–340 s:
a slower network fails them by timeout.

The seeded offline run's five failures are the Groovy tests (`TestJavaGraphGroovy*`,
`TestJavaGroovyAndScalaMixed`, `TestJavaOtherLanguagesNeverFalseGreen`): the seed holds the Java
and Kotlin fixtures' packages, not Groovy 6.0.0, and they fail rather than skip offline (on Linux
the account's `~/.m2` has it). `go test ./packs/java/...`: 25 passed, 37 skipped in 2 s unseeded
(every test that needs the fixtures' packages skips with a private `HOME`; that is why the earlier
runs took seconds), 57 passed, 0 failed, 5 skipped seeded (after the heap tests' arrays became
random bytes: macOS compresses zeroed pages, and the remembered peak of a test JVM holding 500 MiB
of zeros was 78 MiB). `go test ./...` without e2e and packs/java: 75 packages pass; left
`TestNoticesUpToDate` (the host's Go is 1.27.4, the notices name 1.27.3).

What never runs on macOS: the tests that read `/proc` or `jcmd` (`TestJavaClientJavaHome`,
`TestJavaImportClientJavaHome`, `TestJavaLintCancel`, `TestSuspendStopsProcesses`,
`TestJavaPluginForksTakeThePrivateHome`, `TestJavaHostGivesHeapBack`,
`TestJavaHostClosesIdleProcessorLoaders`) and the Linux-only ones (`TestJavaHostMemory`,
`TestJavaTestsRunInJksLocale`, `TestJavaIdeMatchesOldModel`); on this host also those needing
Node, gpg, PowerShell or a Gradle distribution, and the opt-in benches and self-host tests.

**Gate** (`scripts/ci/gate.sh assemble guard checks suites selfhost`, tip `acee95a9`, load 14–23 at
start): assemble 6 s, guard 61 s, suites 298 s, self-host 73 s passed; checks failed once on
`TestDevStopsWithoutItsClient` (a dev session's processes outlived it, load 23; the branch touches
no dev code; it passed 3 of 3 alone under `-race -short`) and passed on a rerun (178 s). Self-host:
cold 37.8 s (load 8.3), no-op 0.117 s, settled no-op 0.086 s (plan 17 ms), body edit 0.39 s, ABI
edit 10.7 s (load 7.1): within the last entries' 36.7–37.3 / 0.10–0.14 / 0.41–0.45 / 10.1–10.6 s
but for the cold build and ABI edit, 0.5 s and 0.1 s above at a load of 7–8.

## Branch `exrerun`: the pre-tag re-check on main `23314cbb` (2026-12-02, worker exrerun, JK-C6CFR)

jk, jkd and the Java pack built from `23314cbb` (pack assembled in a private build home seeded as
`scripts/ci/gate.sh` says). Scenarios through `TestJavaDayOneExamples`, one subtest per scenario
from a clean private home (stores copied from the machine's, Maven Central allowed), one run each:
the Docker-free ones of (a) on the first quiet box (loads 1–5, host-wide), the three Docker ones
and all of (b) on the workstation under the heavy lock (loads 2–14). Counted as section 8 of
`docs/parity-audit.md` counts (a program that asks for its arguments, a database `jk dev` would
start, two-frontends' "pick one with -m", javafx's `DISPLAY`).

**(a) jk-examples upstream `main` (`22a9034`, pins at jk 0.53.0), as a user has it:** every
workspace `jk migrate`d (the documented path: old manifests and locks stop every verb naming it),
then lock, build, test, run and the scenario's checks. The two `setup.sh` scenarios (netty,
nowinandroid) make a git checkout their overlay changes; `jk migrate` refuses its uncommitted
changes and names `--allow-dirty`, which the harness now passes for such a checkout (the first run,
without it, failed netty at the refusal; run by hand as a user would, setup, `jk migrate
--allow-dirty`, `./run.sh`: 40 members built in 17.3 s).

**(b) the held branch `go-0.70.0`** (`ff5c57c`, already on `22a9034`: the rebase is a no-op), each
workspace's committed Go-format lock as it is; jk-plugin with the plugin SDK 0.70.0 that
`scripts/release/rehearse.sh` staged (served from a `file://` directory through
`JK_OFFICIAL_REPO_URL`, which the harness now passes to a test's daemon), the SDK the release will
publish but built from this tree as a snapshot.

| | previous (`examples2` + `snapnames`, projected) | (a) upstream main | (b) held `go-0.70.0` |
|---|---|---|---|
| pass every check | 47 of 49 | **47 of 49** | 44 of 49 |
| refused as documented | 2 (hello-compose, nowinandroid) | 2 (the same) | 2 (the same) |
| fail | 0 | 0 | 3 |

(a) differs from the previous count in nothing: the projection holds on a full run. netty: its
check (`./run.sh`) passes; the harness's extra build-with-tests fails UDT's `basicEcho` byte count
as before. hotel-reservations' repeat `jk test -g` still reruns `backend/rest`'s integration suite
(10.1 s, then 11.0 s) and `backend/contract`'s guard (0.17 s); quarkus-rest, test/migrations and
`jk test -s e2e` replay (JK-A61NN).

(b)'s three failures are the held branch's, all from locks an earlier Go jk wrote before branches
`pins` and `migrate`'s fixes, which this jk reads as up to date (the lock's `[inputs]` digest
covers the manifests, not what the pack computes from them):

| scenario | (b) failure | cause | remedy, tried here |
|---|---|---|---|
| 01-start/kotlin-cli | `serialization-cli: not built: … kotlin-serialization-compiler-plugin-embeddable:2.4.21 is not pinned by digest in jk-lock.toml: run jk lock` | the lock predates compiler-plugin pins; `jk lock` (and `jk lock -F`) say "up to date" and pin nothing | the `[inputs]` line removed, `jk lock` relocks conservatively: rows added, no version moved; builds |
| 06-production/hotel-reservations | `jk test -g`: `ClassNotFoundException: org.postgresql.Driver` in `backend/rest`'s integration suite | the held lock has no `postgresql` runtime row for `backend/rest` (a fresh migration, (a), has it) | the same relock adds it |
| 05-recipes/plugins/jk-plugin | hello-plugin: `cannot find symbol class ProtocolWriter` in `cc.jumpkick.plugin.protocol` | the branch moved the SDK pin to 0.70.0 without the source change: `ProtocolWriter` is `cc.jumpkick.plugin.ProtocolWriter` since jk 0.60 (`docs/parity-audit.md` section 10); the consumer's pin `d4868d0c…` is the jar built against 0.53.0 | the import changed, the jar rebuilt and the consumer's pin moved to its digest (after the SDK is served) |

The held branch also leaves netty's and nowinandroid's `overlay/` in the old format (their
checkouts migrate with `--allow-dirty`, as above). Not rewritten here: the branch is the owner's
to push after the release; its remedy is a re-run of `jk migrate` from upstream `main` with the
released jk plus the plugin's import change.

**The scoreboard on the tip** (`TestRealProjects`, Go jk only, traced, the first quiet box,
2026-12-02 06:51–07:21 UTC, loads 3–6 with another worker's measurements on the same host; one run
each; the reference columns are the committed table's, same kind of box): 17 of 18 build, guard
green on all 17, graph answers as the table's. **mockito is refused at `jk import`**: "Android is
not built by this release of JumpKick (the Android Gradle Plugin in build.gradle.kts,
gradle/libs.versions.toml, mockito-integration-tests/android-te…)" (`8ac1a5a8`, after the table's
`60b6e0ed`): its root declares AGP `apply false` and `settings.gradle.kts` includes the Android
test project only when `ANDROID_HOME` or `local.properties` is present, so Gradle never evaluates
Android on such a machine; the static scan refuses the whole build anyway (narrowed on branch
`androidnarrow`, below: mockito imports and tests again).

| project | build -S | test (passed/failed/skipped), wall, tree peak | guard | the table's (`60b6e0ed`) test wall / peak; reference |
|---|---|---|---|---|
| commons-lang | 29.4 s | 85478/9/15 (Maven's 9 too), 94.6 s, 2,310 MiB | pass | 95.1 s / 2.2 GiB; Maven 167.2 s / 2.3 GiB |
| commons-text | 18.6 s | 1832/0/6, 22.3 s, 2,403 MiB | pass | 16.8 s / 2.3 GiB; Maven 27.8 s / 3.0 GiB |
| commons-io | 25.1 s | 6274/0/26, 204.1 s, 594 MiB | pass | 168.2 s / 0.7 GiB; Maven 297.9 s / 0.6 GiB |
| commons-collections | 18.2 s | 17949/0/82, 62.2 s, 1,568 MiB | pass | 58.0 s / 1.5 GiB; Maven 119.1 s / 1.7 GiB |
| gson | 13.4 s | 4631/2/19 (JPMS `ModuleTest`, as the table), 15.6 s, 1,104 MiB | pass | 14.8 s / 1.0 GiB; Maven 9.1 s / 0.5 GiB |
| jackson-core | 5.9 s | 1472/0/2, 22.6 s, 1,587 MiB | pass | 18.3 s / 1.6 GiB; Maven 29.2 s / 2.2 GiB |
| assertj | 28.6 s | 20504/0/45, 62.2 s, 2,558 MiB | pass | 54.3 s / 2.3 GiB; Maven 60.0 s / 3.2 GiB |
| guava | 50.1 s | 1723780/0/519, 439.7 s, 4,296 MiB | pass (0.8 s) | 588.8 s / 3.6 GiB; Maven 474.2 s / 4.4 GiB |
| spring-petclinic | 18.8 s | 77/0/3, 10.7 s, 790 MiB | pass | 10.3 s / 0.8 GiB; Maven 16.5 s / 0.9 GiB |
| quarkus-getting-started | 21.5 s | 2/0/0, 5.1 s, 642 MiB | pass | 5.3 s / 0.6 GiB |
| mockito | **refused at import** | — | — | 46.5 s / 1.3 GiB; Gradle 72.9 s / 5.0 GiB |
| hoplite | 29.8 s | 263/4/0 (Gradle's 4 too), 18.6 s, 2,117 MiB | pass (0.9 s) | 17.3 s / 2.1 GiB; Gradle 22.1 s / 3.1 GiB |
| spock-example | 3.9 s | 40/0/0, 3.4 s, 495 MiB | pass | 2.4 s / 0.6 GiB |
| cobra, go-sqlite3, sentry-go, caddy, helm | 5.8, 41.0, 11.5, 47.7, 52.1 s | 402/0/0; 78/0/0; 561/2/1; 605/59/0; 1364/0/13 (red where `go test` is) | pass | as the table (go-sqlite3 was 77/0/1) |

**Release checks without the key:** `scripts/release/rehearse.sh` (no jk-java checkout, so no
`hosting.sh` step) printed `REHEARSAL PASSED`; `TestOneVersion`, `jk-dist notices -check`, `go mod
tidy` (no change), `TestHostJDKTable` with the network (the pin is Adoptium's newest 25,
25.0.5.1+2), `TestJavaFirstRunNoJDK` pass; both installers name one key. The one daily CI run
(`c2bdfea4`, 2026-12-01) failed: on Linux every e2e test refused its own child environment
(`XDG_CONFIG_HOME` under the runner's temporary directory, which lies under its home): fixed in the
harness here and reproduced both ways with a home above the temporary directory; Windows `checks`
failed in `fstamp`, `osfile`, `journal`, `gopack`, `mcp/tools`, `pack` and three e2e tests (short
8.3 temp paths, mode bits), not re-run on this commit; the pack's own suite failed `jk-io` once.

**Gate** (`scripts/ci/gate.sh assemble guard checks suites selfhost`, tip `e346524e`, the
workstation, load 4–16): all passed (assemble 5 s, guard 61 s, checks 193 s, suites 303 s,
self-host 71 s). Self-host at load 9.6: cold 37.0 s (tree peak 1,998 MiB), no-op 0.105 s (tree
peak 1,420 MiB), settled no-op 0.086 s (721 MiB), body edit 0.42 s, ABI edit 10.5 s (load 7.8):
within the last entries' ranges.

## Branch `androidnarrow`: the Android import refusal decided by what Gradle applies (2026-12-02, worker androidnarrow, JK-MSNER)

Before: `jk import` refused a Gradle build when any script or `gradle/*.versions.toml` mentioned
the Android Gradle Plugin (`8ac1a5a8`), so mockito (AGP `apply false` in the root, a catalog entry,
the Android test project included only with an SDK) was refused whole. Now (`GradleAndroid`,
`server/toolchain`): before Gradle runs, only a project the settings include at top level whose
`plugins {}` applies an Android plugin without `apply false`, or a top-level `apply plugin:`, is
refused, naming it and running no Gradle; then the projects Gradle's own model applies an Android
plugin to (convention plugins included); a build Gradle cannot evaluate that declares the plugin
is refused rather than scanned. The refusal stays whole-build and names the Android projects.

Measured on the workstation, 2026-12-02 07:41–07:49 UTC, under the heavy lock, one run each,
`TestRealProjects` with fresh private homes, the tip's binaries and pack against the same tree
with the import's refusal switched off (main `dbdcc2d3`, one line): the before mockito had.

| project | import (tip / without the refusal) | manifests | build -S | test, wall, tree peak (load) | usages | guard |
|---|---|---|---|---|---|---|
| mockito | pass, 77 items, 52 not mapped, 82.2 s / pass, the same, 87.2 s | 23, identical | pass, 9.8 s | 2213/0/74 on Temurin 17, 30.4 s, 1.9 GiB (5.1) | exact, 1667 sites, 1578 verified, complete | pass |
| hoplite | pass, 7 items / the same | 25, identical | pass, 16.2 s / 24.5 s | not run | | |
| spock-example | pass, 5 items, 2 not mapped / the same | 1, identical | pass, 3.5 s / 3.6 s | not run | | |

mockito's committed row (`60b6e0ed`, the second quiet box): 2213/0/74, 46.5 s, 1.3 GiB; the
wall and peak here are another machine's at load 5 and are not compared.

The Android scenarios, unchanged by this branch (a member's `[android]` table), with the tip:
hello-compose after `jk migrate --allow-dirty`: "hello-compose: not built: Android is not built by
this release of JumpKick (its [android] table): build it with Gradle and the Android Gradle Plugin
meanwhile; …"; nowinandroid after `setup.sh` and `jk migrate --allow-dirty`: `jk android licenses`
"jk android: not run: Android is not built by this release of JumpKick (the Android SDK, its
licences and devices come with Android support): …", `jk build` "nia-app: not built: Android is
not built by this release of JumpKick (its [android] table): …". `jk import` of upstream Now in
Android itself (no overlay): Gradle fails before its model ("Configuration Cache cannot be disabled
when Isolated Projects is enabled"), and the import is refused: "Android is not built by this
release of JumpKick (Gradle could not evaluate the build (…) and it declares the Android Gradle
Plugin in build.gradle.kts, gradle/libs.versions.toml), so nothing was imported or written: …".
Not exercised end to end: a refusal from a model in which Gradle applied AGP (needs AGP from
Google's repository and a build the model query evaluates; `GradleAndroidTest` covers it with a
recorded model).

## Branch `cired`: the daily CI run's failures, read and fixed (2026-12-02, worker cired, JK-Z41VH)

Both full runs read job by job: the scheduled one on `c2bdfea4` and the one started by hand on
main `dbdcc2d3` (run 46832632853). On `dbdcc2d3` the Linux checks, guard and e2e jobs passed;
everything else failed or proved nothing. The Windows test host reproduced the runners' short
TEMP: a directory given the 8.3 name `RUNNER~1` (`fsutil file setshortname`; the volume makes no
new short names) and `TEMP`/`TMP` set through it, with a private `USERPROFILE`, `JK_HOME` and Go
caches.

| job | test | cause | fix | verified |
|---|---|---|---|---|
| e2e (macos) | the whole suite | `e2e.sh`'s empty `tags` array is unbound to macOS's bash 3.2; the EXIT trap's status 0 made the step pass in 35–43 s having run nothing (both runs) | `${tags[@]+"${tags[@]}"}` | the bash 3.2 behaviour on the macOS test host; the suite there: `./e2e` ok in 139 s, `./packs/java/...` ok |
| checks (windows) | `TestRetentionKeepsTheNewestAndDropsNoopsFirst` | product: the background sync of a settled record held it open without sharing delete; pruning that run failed | the sync handle from `osfile`; records and summaries read through `cas.ReadFile` | Windows host: 20 of 20 failed before, 0 of 20 after; `TestSyncHandleLetsTheFileGo` fails with the old open |
| checks, e2e (windows) | `TestZeroConfigGoModule` | product: a working directory in short names; the daemon names the workspace by its real path, `jk code outline calc/calc.go` found nothing | the client's working directory and `-C` through `osfile.LongPath`; graphapi judges an absolute file by its real path too | Windows host with the short TEMP: failed before, passed after; `TestLongPath`, `TestRelThroughAnotherSpelling` |
| checks, e2e (windows) | `TestManyTestCases`, `TestSameSizeEditWithRestoredMtime`, `TestTestSelectionAndProfile`, `TestMCPHousekeepingTools`, `TestAgentChannelBoundaries`, `TestJournalVerbsAgainstDaemon` | test: `t.TempDir` was removed before the test's daemon stopped; Windows refuses to delete what a live daemon or pack holds | `newEnv` makes the test's temp directory first, so its removal runs after the daemon's stop | Windows host: `TestManyTestCases` failed before, the four passed after; the whole e2e suite with the short TEMP: ok in 138 s |
| checks (windows, c2bdfea4) | `TestDigestMemoIsBounded` | test: a data race on the memo's bound with an earlier test's settle pass | the bound is atomic | `-race -count=3` here |
| checks (macos, windows) | the e2e package | runner: under `-race -short` it outran go test's ten minutes on both | the platforms job sets `JK_CHECKS_SKIP_E2E=1`; the e2e job runs it on each | needs the run |
| slow, java pack (ubuntu) | `TestManyTestCases` (`-O jsonl` leg) | test: growth read from whichever base the idle heap return left (46, 54 MiB on loaded runners against 25.2) | both legs from a returned heap; `-O jsonl` may grow 16 MiB and 16 B a case past the plain run | here: 18.1 against 18.9, 19.0 against 19.9 MiB at a load of 29; with the old bound and a returned heap it failed here too (30.6 MiB) |
| slow (ubuntu) | `TestRepository` | runner: the cold build of this module past the harness's ten minutes on 4 vCPUs | 30 minutes for this test | here: cold 3m56s, warm 4.7 s (load 15–20) |
| java pack (ubuntu) | five Groovy tests (`TestJavaGroovyAndScalaMixed/langgroovymix`, `TestJavaOtherLanguagesNeverFalseGreen/Groovy`, `TestJavaGraphGroovyExact`, `…DynamicCalls`, `…CrossMemberWrite`) | runner: Groovy 6.0.0 was in no seeded store, the job is offline | `test-seed.sh` seeds it (marker `.test-seeded-3`) | the seed here (below); the tests need the run |
| java pack (ubuntu) | `TestJavaFreshFactsKotlin` | test: the Kotlin compile outlasted three asks of 2 s; the next answer read the step's facts without saying "jkd compiled" | an earlier "jkd is compiling" counts | needs the run |
| java pack's own suite | `RepoGroupSilentTest` (both runs) | test: setup-java writes `~/.m2/settings.xml` with `${env.GITHUB_TOKEN}`; the session's two warnings broke "said once" | it counts the repository's notices only | packtests here (gate) |

Not run in either: the network, battery and self-host jobs (they need the java job).

**Seed:** `test-seed.sh` into a fresh build home put `groovy-6.0.0.jar` in its store; with only
that home's stores (`JK_HOME`, `JK_STORE_DIR`, `JK_M2_LOCAL` as the java job sets them) the five
Groovy tests and `TestJavaFreshFactsKotlin` pass offline (Scala skips or is refused as before).
`RepoGroupSilentTest` passes here, where `~/.m2/settings.xml` names no variable; the runner's file
is not reproduced.

**Gate** (`scripts/ci/gate.sh assemble guard checks suites selfhost packtests`, tip `ba64b3d2`
plus these notes, a fresh build home, the workstation, load 5–17): all passed (assemble 52 s,
guard 61 s, checks 202 s, suites 302 s, self-host 71 s, packtests 133 s: 17,760 tests in 48
modules). Self-host at load 7–9: cold 36.8 s (tree peak 2,380 MiB), no-op 0.100 s (1,706 MiB),
settled no-op 0.099 s (723 MiB), body edit 0.41 s, ABI edit 10.5 s: within the last entries'
ranges, the cold tree peak above `e346524e`'s 1,998 MiB (one run, fresh build home).

## Branch `series`: the scoreboard as a session series (2026-12-02, worker series, JK-1MQH5)

`TestSessionSeries` (new, `e2e/session_test.go`; edits as data in `e2e/session_edits_test.go`;
`scripts/session-series.sh` runs it on a box, detached, and fetches the results). Per scoreboard
project, two arms: the Go jk (with the Java pack) and the project's own tool. The own tool is
Maven 3.9.11; the Gradle wrapper with daemon, build cache and configuration cache (mockito without
it, because its build fails with it); or go 1.27.3. Each arm runs seven steps on one copy, after a
warm-up in another copy with its daemons then stopped and its build cache emptied: cold build,
build with nothing changed, a body edit then build, a public-signature edit then build, test, test
with nothing changed, another body edit then test. Each step records its wall, its CPU over the
process tree (daemons and what they reaped included), its peak RSS, its counts and what ran. Maven
and Gradle reach Maven Central through Google's mirror (a private settings file and an init
script); jk asks the mirror first by default.

The second quiet box, 2026-12-02 06:33–09:52 UTC, one round, arms alternated, each under the box's
heavy lock. Arms started at a one-minute load of 1.1–1.5, except commons-io jk (3.6), commons-lang
Maven (2.8) and commons-text (2.2 / 4.8), which ran beside a busy neighbour container. Main
`23314cbb` plus the harness, except mockito (both arms on `b4324b91`, the JK-MSNER import fix) and
guava's jk arm (rerun after its test selection was corrected). guava's tests are bounded to the
627 cases of `com.google.common.base`'s `*Test` classes in both arms. Session wall, jk / own tool
(ratio), from `docs/scoreboard.md` "Session series", losses first:

| project | jk / own tool | ratio |
|---|---|---|
| cobra | 7.9 / 7.5 s | 0.95× |
| sentry-go | 15.5† / 15.3† s | 0.99× |
| go-sqlite3 | 134.9 / 134.5 s | 1.00× |
| helm | 117.0 / 117.4 s | 1.00× |
| hoplite | 59.9† / 60.9† s | 1.02× |
| caddy | 72.9† / 81.0† s | 1.11× |
| quarkus-getting-started | 27.3 / 36.3 s | 1.33× |
| commons-lang | 462.0† / 708.9† s | 1.53× |
| commons-io | 610.0 / 981.1 s | 1.61× |
| spock-example | 7.1 / 12.0 s | 1.68× |
| spring-petclinic | 41.4 / 73.6 s | 1.78× |
| mockito | 86.9 / 183.0 s | 2.11× |
| commons-text | 75.0 / 158.1 s | 2.11× |
| assertj | 114.7 / 274.2 s | 2.39× |
| jackson-core | 36.4 / 111.9 s | 3.07× |
| guava | 106.7 / 350.6† s | 3.29× |
| commons-collections | 120.4 / 532.0 s | 4.42× |
| gson | 34.8† / 156.1† s | 4.49× |

† marks a failed step: the projects' own failing tests in both arms, and Maven's `test` on guava
after an edit (guava-testlib's module compile). Every step where jk is slower or larger is listed
in `docs/scoreboard.md`. In short: the Go rows tie, with jkd's 35–150 MiB on every peak and jkd
still running go compiles after the last step (sentry-go, go-sqlite3); commons-io's CPU and
cold build carry the imported lint; on gson and guava, test steps compile the tests that `build -S`
skipped; jk's test JVM peaks are higher on four Maven rows; and jk keeps 260–710 MiB at rest where
Maven keeps nothing (the Gradle daemons keep 0.5–2.6 GiB). The proof round (commons-text, gson,
spock-example, cobra, on `c776be0e`) agreed within 10 % except commons-text's Maven arm (128 s
there, 158 s here at a start load of 4.8); it is kept as proof only.
Results: `/var/tmp/series-results/final` (workstation).


## Branch `goafter`: nothing compiles after a Go verb returns (2026-12-02, worker goafter, JK-6NK8C)

**Cause.** The session series saw go compiles under jkd after a Go project's last step. They were
the code graph's refresh after a passing build (`internal/front/anchors.go`: once the workspace is
quiet, `graphsvc.Background` indexes and starts the exact pass), which ran after the verb had
returned. The Go pack's pass type-checks every module in the member's tree, each with
`go list -export -deps -test` (`gograph.Member`, eight modules at once); sentry-go holds 17 nested
modules (`echo/`, `fiber/`, `gin/`, …) that `jk build` and `jk test` never compile, so the pass
compiled their whole dependency trees from cold. No cancelled step was left running: go/packages
already kills a cancelled go command's process group. go-sqlite3's `cc1` is the same pass (cgo).

**Fix** (`094db0bb`, `49d62754`). A pass no question asked for sends `graph/extract`
`background`: the Go pack reads the member's own module and a nested module whose last answer
still holds, and leaves the rest, partial (`gograph.Member.ExtractBuilt`). The member is then
deferred (tier mixed, its pass "waits for a question", persisted in the table) and the next
question runs the rest. `daemon/status` lists the exact passes running or queued
(`BackgroundWork`; `jk status`: "Background ... unasked: yields to builds").

**Numbers.** The workstation (24 cores), a fresh private home per run, the series' Go steps without
the edits (cold `jk build -S`, again, `jk test --continue`, again), go build cache emptied after a
`go list -deps -test` warm-up. CPU is jkd's tree (its own and its reaped children's) from the last
step's return until 30 s later; "toolchain" is go, compile, cgo, asm, link, vet or a C compiler
under jkd, polled every 0.1 s.

| project, load | arm | step walls (cold, again, test, again) | toolchain processes after return (most at once; last seen) | jkd CPU after return |
|---|---|---|---|---|
| sentry-go, 9–11 | main | 4.06, 0.01, 2.78†, 1.63† s | — | 85.0 s |
| sentry-go, 9–11 | goafter | 4.07, 0.01, 2.74†, 1.63† s | — | 2.4 s |
| sentry-go, 9–11 | main | 4.04, 0.01, 2.75†, 1.63† s | — | 91.2 s |
| sentry-go, 9–11 | goafter | 4.06, 0.01, 2.77†, 1.63† s | — | 2.3 s |
| sentry-go, 4–7 | main | 4.05, 0.01, 2.75†, 1.63† s | 43; 5.4 s | 90.8 s |
| sentry-go, 4–7 | goafter | 4.12, 0.01, 2.93†, 1.69† s | 1; 0.6 s | 2.8 s |
| sentry-go, 3–4 | main | — | 41; 4.5 s | 84.5 s |
| sentry-go, 3–4 | goafter | — | 0; — | 2.3 s |
| cobra, 8–12 (two rounds) | main | 2.53–2.57, 0.01, 1.72, 0.07–0.08 s | — | 1.6–1.7 s |
| cobra, 8–12 (two rounds) | goafter | 2.52–2.54, 0.01, 1.68–1.70, 0.07 s | — | 1.7 s |
| cobra, 2–3 | main / goafter | 2.52 / —, 0.01, 1.70, 0.07 s | 1; 0.1 s / 1; 0.1 s | 1.7 / 1.7 s |

— not recorded (the first rounds' idle probe was wrong; their CPU is right). † sentry-go's own failing tests (exit 4), as in the series. Step walls are unchanged (the work was
never in them). On this box the trailing work ended 4.5–5.4 s after the return; the series' 7-CPU
box still had 20 processes at 5 s. cobra has no nested module: its pass (0.2 s, 1.7 s of CPU) is
the member's own and remains, now listed by `jk status` while it runs.

**Loss: the first question pays.** The rest of the pass now runs when a question comes. On
sentry-go, after the steps and a daemon restart, the first `jk code status --refresh` answered
exact in 4.48 s (main: 0.03 s, the pass having run in the background). A question waits at most
`AnswerWait` and otherwise answers mixed, saying the pass runs.

**Tests.** `TestGoNothingCompilesAfterTheVerbReturns` (e2e, Linux: a member and a nested module
importing a 4,000-function package; fails on main: a compile of that package 0.36 s after
`jk test` returned; passes in 13 s with the question at the end exact),
`TestBackgroundPassLeavesTheColdRestToAQuestion` (typed and wire, and across a restart),
`TestWorkListsThePasses`, `TestExtractBuiltLeavesNestedModules`, `TestStatus`.

## Branch `cired2`: the follow-up CI run's failures (2026-12-02, worker cired2, JK-Z41VH)

The run started by hand on main `3d56f7e8` with `selfhost=true` (run 46845184128), read job by
job. Passing: the Linux and macOS checks, the guard, the pack's own suite, e2e on macOS. Local
reproductions on the workstation: `taskset -c 0-3`, with 6 to 20 spinning processes pinned to the
same four CPUs where a failure looked load-shaped.

| job | test | cause | fix | verified |
|---|---|---|---|---|
| e2e (ubuntu), slow, java pack | `TestManyTestCases` (`-O jsonl` leg; `cases_test.go:172`; the `mcp_test.go:195` line beside it is `TestMCPOverStdio`'s expected compile error, a passing test) | test: the bound allowed 16 MiB + 16 B a case over the plain run; the runners measured 24.3, 27.3 and 34.9 MiB over | jkd logs `heldPeakBytes` with each finished job; the test holds the leg to the cap itself (8 MiB and one event) and its resident growth to plain + 40 MiB + 16 B a case (holding every case unsent would be about 70 MiB resident for 200,000); the million-case bound 48 → 56 B a case | four CPUs, 20 spinners: 22.4 MiB over the plain run (failed the old bound) with the job holding 8,389,251 bytes at most, its emitter waiting 208 times, never giving up on the client; with the change: passed, held 8.0 MiB, 17.1 MiB over. The million-case bound failed once here at 68 B a case (6 spinners); live heap per case is about 21 B (the journal's 16-byte entry, its sort order, two bitsets: a heap profile at the peak, 19 MB in `journal.(*entries).add` for a million cases) |
| slow | `TestRepository` | not a timeout: the build it makes of this repository exited 4 after 9m29s because the nested e2e suite's `TestManyTestCases` failed the old `-O jsonl` bound (35 MiB over, beside the outer suite) | the case test's resident bounds are off inside that nested run (`JK_E2E_NESTED`); the outer suite holds them; the held-cap check stays | the nested case test is the same code as above; `TestRepository` itself needs the run |
| java pack | `TestJavaHungTestIsNamed` | test: a 3 s `idle-timeout` (taken as written, not load-stretched) cut the test JVM while it was still loading JUnit's launcher (0.7 s of CPU in 3.8 s), before `spinsForever` started | 20 s | here: passes (22.5 s) |
| java pack | `TestJavaFreshFactsKotlin` | **unexplained**: the fresh-facts compile of the fixture's Kotlin outlasted ten asks (30 s); the rename's build after it took 23.7 s. Here 0.59 s idle, 3.66 s on four CPUs with 20 spinners | the asks go on for two minutes; a compile over 10 s logs the end of jkd's log | here: passes; why CI's compile is ten times the loaded workstation's needs the next run's log |
| java pack | `waveb_test.go:559/565`, `FAIL build javagraph` | expected output of passing tests (`TestMCPMergedToolsOnJava`, `TestJavaFreshFactsOnAsk`) | none | the log |
| checks (windows) | `TestAnswerAfterABuildWaitsForThePass` | test: the question's own first index outlasted the 300 ms after which the fake pass lands, so the pass landed before the question waited (no "waited" note; exact where not wanted) | the tree is indexed before the question | not reproduced here (old and new pass under `-race` on one CPU with 8 spinners); needs the run |
| e2e (windows) | the performance gate (every test passed) | `go.tiny.first-build.wall` 50.6 s against 30 s (44 s in the run before; Linux 9 s, macOS 13 s, the loaded java job 39 s). Each test has a cold build cache: that build compiles the standard library | `TestTinyBuild` measures go build and go test from a cold cache of their own (`go.tiny.first-build.go-alone.wall`); perfgate's new `against`/`ratio` lets the budget be 1.5 times that | here jk took 1.0–1.4 times go alone (2.8 s against 2.6; 7.8 against 5.7 at load 17; 14.7 against 14.7 on four busy CPUs); Windows' go alone is unmeasured until the run |
| batteries, network, self-host | skipped | `needs: java` with the default success condition, and the pack uploaded only after the java job's tests: one failed e2e test hid all three, the self-host gate among them | the pack is uploaded right after assembly, the job sets `outputs.pack`, the three run on `!cancelled() && needs.java.outputs.pack == 'ready'` | `actionlint` clean; needs the run |

Unproven until a CI run: every row's CI side; the Windows graphsvc fix and the Windows
go-alone figure especially, and the cause of the slow Kotlin compile in the java job.

## Branch `rerun`: a red suite run again runs its failing classes; `-S <package>` (2026-12-02, worker rerun; JK-FKN1S, JK-H2GB6)

**Cause (JK-FKN1S).** The session series' commons-lang `test-again` reported 170,333 cases for a
suite of about 85,000 and took 155.8 s against the first run's 92.7 s. The second run's events show
it: all 317 classes ran (every case, timestamps over the whole run), then the ledger replayed the
316 that had passed. jkd sent the settled classes and the worker said it left them out, but the
suite is split (a pull queue over several test JVMs), and once the settled classes were taken off
the queue only the failing one was left: one JVM was enough, so the run fell back to a one-shot JVM,
which scans the whole test tree with the unnarrowed runner arguments. Fixed in `PH/CaseRun.java`: a
queue that left classes out stays a pull queue, even over one JVM. The fix exposed a second loss: a
narrowed run rewrote the suite's class walls to its one class and its split to one JVM, so the next
full run (a ledger gone, an edit) ran in one JVM: 166–167 s against 82. A run that left classes out
now keeps their walls and leaves the split as it was. `packs/java/rerunred_test.go`
(`TestJavaRedSuiteRunAgain`: one JVM, split per class, split down to one class, declared suites with
a heap): the "split down to one class" row failed before each fix (19 cases run and 17 replayed;
then the walls of six classes forgotten) and passes after.

**commons-lang** at `rel/commons-lang-3.21.0`, imported with this branch's jk, one class added that
fails on purpose (here the project's own tests pass, on JDK 25 as no 17 is installed; on the
series' box nine time-zone cases failed): 95,955 cases, private homes, the workstation (20 cores,
other workers' runs beside), `jk -O jsonl test --continue`. Tree peak sampled every 0.5 s over the
processes of the private home.

| run | main `3d56f7e8` | this branch |
|---|---|---|
| first (red) | 82.4 s, 95,955 cases run, peak 1,781 MiB (load 22) | 81.3 s, 95,955 run, peak 3,485 MiB (load 5; split 3 JVMs) |
| again (red, nothing changed) | 162.3 s, 95,955 run + 95,954 replayed = 191,909, peak 1,879 MiB (load 9) | 3.4 s, 1 run + 95,954 replayed = 95,955, peak 109 MiB (load 7) |
| a full run after that (ledger removed) | not measured on main | 81.1 s, split still 3, peak 3,593 MiB (load 7) |
| first, with the first fix alone (walls rewritten) | | 166.1 s, 167.3 s (split 1) |

The peaks are not comparable between the columns: main's first run planned from walls an earlier
green run had left, this branch's from walls its own warm-up learned (three JVMs); one run each.
Exit 4 everywhere (the failing class).

**JK-H2GB6.** `jk test -S com.google.common.base` matched nothing: a dotted name was a fully
qualified class only, as in the Java-only jk (`JUnitClassFilter` is the same there), while the
help names a package. A dotted name without a wildcard now selects the class of that name or the
top-level classes directly in the package of that name (`classRegex(...)(?:\.[^.$]+)?`), not its
subpackages' (`com.acme.*` takes those, as before), at plan time (`TestPick.mayMatch` through
`SuiteFilter.selects`) and in the runner's filter and method arguments alike.
`JUnitClassFilterTest.a_package_selects_its_own_top_level_classes`, `TestJavaSelection` ("a
package"; "a package no test class is in" is still the plan's `no-tests-matched`). Not run on guava.

**Verified** on the tip before this note (rebased on main `95f7a529`; load 2–14, other workers
beside): `jk guard` over `packs/java/jvm` clean (KeyContract's SUITE recorded as the guard printed
it), `go test ./packs/java/...` passed (228 s), `scripts/ci/java-pack-tests.sh` passed (17,775 tests
in 48 modules, 95 skipped, 136 s), `go test ./e2e` passed (296 s), `scripts/ci/checks.sh` with
`JK_CHECKS_SKIP_E2E=1` passed (167 s; an earlier run on the pre-rebase tip failed once on a data race
in `internal/graphsvc` `TestIdleUnload`, which passed five times alone). Assemble and the pack suite
left `git status` empty. Self-host not run: the build path is untouched.

## Branch `cired3`: the third CI run's failures (2026-12-02, worker cired3, JK-Z41VH)

Run 46868603249 on main `95f7a529` (`selfhost=true`), read job by job from the full logs and the
pack suite's uploaded results. Passing there: checks on three OSes, the guard, e2e on Linux and
macOS, the java job. Reproduced on the workstation with `taskset -c 0-3` and ten spinning
processes on the same CPUs, and on the Windows test host (Windows 11, 20 cores) with the e2e
suite's process pinned to four.

| job | test | cause | fix | verified |
|---|---|---|---|---|
| slow, network (ubuntu) | `TestRepository` (22 and 41 nested tests "failed") | test: the nested `jk build` ran go test at its default ten minutes a package; beside the outer suite on 4 vCPUs the nested e2e package (542 s alone in the e2e job) and graphsvc's whole-tree tests timed out, and go reports every test still running as failed. In the network job also `syntactic.TestGoBrokenLargeFile` (4.2 s against a 2 s bound) and `TestAnswersEqualOnTree` ("edits made no overlay") under that load | the nested build runs the repository's tests as `checks.sh` does, `GOFLAGS=-short -timeout=25m` (go test takes both from GOFLAGS): the whole-tree and timing-bound tests skip there, as in the checks jobs that pass | four CPUs here: `TestRepository` passed, cold 3m54s, warm 2.7 s |
| e2e (windows) | performance gate, `go.tiny.first-build.wall` | **unexplained**: jk 65.8 s against go alone 16.1 s on the runner (the gate's limit was max(30, 1.5 × 16.1) = 30 s, as meant); inside the job (the MCP test's build of the same fixture reported 57.3 s of its own; Linux 14.2). Not reproduced: on the Windows host, four CPUs, the whole e2e suite beside it, jk 14.8 s against go 14.2 (suite 304 s against the runner's 1,145 s); alone 9.0 against 8.8; with TEMP through an 8.3 name 8.4 against 8.3 | go alone is now `go install ./...` then `go test ./...` (`go build ./...` linked neither main package; jk's build links both), and the first build logs its job, plan and step durations, so the next run says which step holds the 50 s | Windows host: the new log reads `plan 2 actions in 319 ms; go:build 4084 ms; …`, go alone `go install 4.3 s; go test 4.0 s`. The gate stays red on that runner until the cause is found |
| java pack's own suite | `HttpPutFileReleaseTest` | product: the HTTP client cancels a failed request's body on a thread of its own, possibly after the send has failed to the caller; until then the file was open | `FileBody.endPasses`: `Http.put` ends every pass still open (and waits for each to close its file) before it returns or throws | `FileBodyTest.ending_the_passes_closes_a_file_its_subscriber_abandoned`; the suite (below). The race itself not reproduced here |
| java pack's own suite | `ClasspathAfterSyncTest` (container: `AddPingProbeTest` read `/home/runner/.m2/settings.xml`) | test harness: `SessionBoundary` captures a class's globals before `HermeticReads.beforeAll` names the sandbox's settings file, so it captured the property unset and cleared it when the class ended; a read in the gap before the next class (a thread the probe left) went to the runner's real file, which setup-java writes. Here there is no such file, so nothing is read | `MavenSettingsGlobal.restore` puts the sandbox's file (`HermeticReads.sandboxSettings`) back for an unset capture | `MavenSettingsBoundaryTest.an_unset_capture_puts_back_the_sandbox_file`; the engine suite with a `user.home` holding a settings.xml passed with and without the fix (the gap read not reproduced) |
| batteries | `TestJavaPluginForksTakeThePrivateHome` | test: the /proc watcher marked a pid seen at its first look; a JVM's child caught between fork and exec is still the parent's java with the parent's arguments, so the tool it became (ANTLR's, or the plugin fork) was never looked at. The `thirdparty_test.go:150` line is `TestJavaThirdPartyPlugin`'s expected refusal (a trust list others may write); it passed | the watcher keys a process by pid and command line | four loaded CPUs: the old watcher failed 4 of 8 (each way round: only `PluginMain`, only `AntlrMain`), the new one passed 8 of 8 |
| network | `TestJavaRunnerOutOfTheTestsView`, `TestJavaVintageClassByClass`, `TestJavaVintageSplitRunsWhatOneJvmRuns` (packs/java), and `TestRepository` (above) | test: the pack's own tests resolve offline unless `JK_PACK_JAVA_NETWORK=1`, but seeded through `javatest.Seed`, which goes on when `JK_E2E_NETWORK=1` (the job sets it for the e2e suite beside them): junit 4.13.2 "cannot be downloaded". In the java job they skip | `javatest.SeedLocal` for the pack's own tests: it skips on a missing package unless `JK_PACK_JAVA_NETWORK=1` | `TestSeed` (its `local/` cases) |
| self-host | `selfhost.cold.wall` 112.3 s (48), `abi-edit` 25.3 s (14), `body-edit-after-idle` 3.13 s (3.0) | design: workstation budgets (24 cores) applied to a 4-vCPU runner | the job first runs `TestSelfHostJavaOnly`: the Java-only jk 0.60.0 the build home pins, the same tree, cold build, the same ABI edit, then a body edit with its engine started again (its own compiler idle-out is 15 minutes); `perf-budgets.toml` holds the three jkd walls to those (`against`) by the ratio each workstation budget allows over that test's workstation figure: cold 48/38.0 → 1.25, ABI 14/9.3 → 1.5, after idle 3.0/3.9 → 0.75 (the old figure pays its engine's start, which favours jkd). The workstation gate keeps the absolute budgets | the test here (load 5): cold 38.0 s, ABI 9.3 s, restart body edit 3.9 s. Both tests on four CPUs (`taskset -c 0-3`, load 4–7), Java-only against jkd: cold 49.8 against 43.3 s, ABI edit 10.8 against 11.0 s, body edit after the restart or idle-out 4.5 against 1.3 s; perfgate over those passed (limits 62.2, 16.3, 3.4 s), ABI a LOSS to the static reference. `actionlint` clean; the CI side needs the run |

`TestJavaFreshFactsKotlin` passed in the java job this time: the fresh facts came at the fourth ask,
10.1 s after the step (30 s and more in the run before); jkd's log was not printed (the compile
stayed near the 10 s threshold). Still unexplained against 0.6 s here.

**Verified** on `2458515f` plus this note (the workstation, other workers beside, load 4–27):
`scripts/ci/checks.sh` (`JK_CHECKS_SKIP_E2E=1`) exit 0; `go test -timeout 40m ./e2e ./packs/java/...`
exit 0 (e2e 302 s, packs/java 313 s) with the pack assembled from this tip; `jk guard` over
`packs/java/jvm` exit 0 (no KeyContract change asked); `scripts/ci/java-pack-tests.sh` exit 0
(17,762 tests in 48 modules); `TestRepository` (`-tags slow`, four CPUs) passed;
`TestJavaPluginForksTakeThePrivateHome` 8 of 8 under load; `go test ./e2e/perfgate`. Assemble, the
guard and the suites left `git status` empty.

## Branch `cired4`: the fourth CI run's failures (2026-12-02, worker cired4, JK-Z41VH)

Run 46888663303 on main `77aeefd8` (`selfhost=true`): eleven jobs green, two red, read from the
full logs. Reproduced on the Windows test host (Windows 11, 20 cores) with Go 1.27.3 and a MinGW
gcc unpacked into a scratch directory, and on the workstation with `taskset -c 0-3` and 16
spinning processes on the same CPUs.

| job | test | cause | fix | verified |
|---|---|---|---|---|
| e2e (windows) | performance gate, `go.tiny.first-build.wall` 54.4 s (go alone 18.7 s): `plan 2 actions in 40648 ms` | product: setup-go puts Go under `C:\hostedtoolcache\windows\go\1.27.3\x64`, a junction to the D: drive; toolchain discovery resolved the go on PATH with `filepath.EvalSymlinks`, which fails on any path through a junction ("The system cannot find the path specified"), so it was skipped, nothing installed satisfied the fixture's `go 1.25`, and the plan downloaded and installed Go 1.25.14 into the test's store (every test's first Go build in that job did). The test host had no junction, hence 14.8 s there | discovery resolves through `osfile.RealPath` (junctions via `GetFinalPathNameByHandle`), on PATH, in directory globs and in `Inspect`; the first build of `TestTinyBuild` fails on an `installing toolchain:go` note and logs its notes and the plan's parts from a phase trace (`bind`, `go.env`, `go.list`, new `internal/phases` marks) | `TestDiscoverThroughAJunction` (Windows only): before, on PATH found nothing; after, passes, the whole package passes there. Test host, the fixture's first build with go behind a junction: before plan 59,899 ms, wall 66.0 s, note `installing toolchain:go:1.25.14-windows-amd64`; after plan 476 ms (bind 1.6 ms, go env 261 ms, go list 211 ms), wall 5.6 s, bound to the 1.27.3 on PATH. Without the junction: plan 747 ms with gcc on PATH, 413 ms without. Workstation (no junctions): plan 149 ms before, 157 and 137 ms after |
| network | `TestRepository` | test: the nested build's `syntactic.TestGoBrokenLargeFile` took 2.70 s against its 2 s bound (4.2 s in run 46868603249); 0.15 s here | the broken file is held to max(2 s, 4 × the same file whole), extracted just before it | here 117 ms against 95 ms whole; four CPUs with 16 spinners 223–290 ms against 164–194 ms, six of six (the runner's 2.7 s not reproduced) |
| network | `TestRepository`, `TestCodeGraphOnRepository` | workflow: the network job (`e2e.sh --slow`) ran both again beside the whole network suite on four vCPUs, load about 20: the nested build took 23 m and the first graph answer 21.1 s against its 20 s budget; the slow job ran both in the same run and passed (12 m, 9.4 s) | the network job skips both (it keeps `--slow` for `TestReleaseShipsJavaPack`, which needs the pack) | `actionlint` clean; the CI side needs the run |
| network | packs/java `TestJavaSaysWhatItDoesNotBuild/build_logic` | **unexplained**: the plan failed "java: resolving app: null", an exception without a message from the member's resolve; the java job passed the same case beside the same runner settings file | the diagnostic names a message-less exception by its class and the frame that threw it, and the host logs its trace (`J.why`) | not reproduced: passes with and without `JK_E2E_NETWORK=1`, and 6 of 6 on four CPUs with 16 spinners |

The fixed discovery also takes the download out of every other first Go build in the Windows e2e
job (the suite took 1,042 s there against 494 s on Linux); the gate's next figure is the run's.
`go env -json` with an empty build cache probes the C compiler six times (gcc on the runners' PATH
makes cgo default on): 261 ms of the 476 ms plan on the test host, unmeasured on the runner.

**Verified** on `6af4b89a` (the workstation, other workers beside, load 4–13): `jk guard` over
`packs/java/jvm` clean (no KeyContract change asked); the pack assembled from the tip;
`scripts/ci/java-pack-tests.sh` exit 0 (17,762 tests in 48 modules); `go test -timeout 40m ./e2e
./packs/java/...` exit 0 (e2e 314 s, packs/java 310 s); `scripts/ci/checks.sh`
(`JK_CHECKS_SKIP_E2E=1`) exit 0; `TestSelfHostJavaTree` passed: cold 37.5 s, tree peak 2,042 MiB,
jkd peak 81 MiB, ABI edit 9.9 s, body edit after idle 1.3 s (load 6–9). The guard, assemble and the
suites left `git status` empty. The pinned Java jk's assemble failed once right after the guard
stopped its engine ("malformed request: RejectedExecutionException") and passed when run again.

## Branch `cired5`: the fifth CI run's Windows e2e failure (2026-12-02, worker cired5, JK-Z41VH)

Run 46906451141 on main `4052b17e`: twelve jobs green (the first Go build on Windows 10.8 s, was
54 s). Red: e2e (windows-latest), one test, `TestMCPHousekeepingTools` (245 s, the suite beside it
on four vCPUs): `run start` answered `STARTED: . is running (pid 4408) and named no port` with no
line of the app's output under it.

| job | test | cause | fix | verified |
|---|---|---|---|---|
| e2e (windows) | `TestMCPHousekeepingTools` | product: MCP's `run start` judged an app that named no port started once it had been alive 3 s, counted from its start and whatever `timeout_s` asked; the app had printed nothing yet (its `listening on` line came later on the loaded runner), so a 120 s wait ended at 3 s. The same rule says STARTED at 3 s to a server still logging its start-up before its port line. `jk dev`'s readiness counted quiet from the start too | `devloop.StartedWithoutPort`, shared by both: 3 s of quiet after the last line, before the first line five times that (15 s); `run start` cuts the silent wait at its deadline. The e2e test logs `run start`'s first line (how long the app took) | `TestSilentStartIsNotQuiet` (devloop: the app's port line after twice the quiet time) fails on the old rule, passes; `TestStartedWithoutPort`, `TestStartedWithoutPortWaitsOutASilentStart`. Windows test host (20 cores), Go 1.27.3 behind a `mklink /J` junction as on the runners: the test passes before and after, READY in 160 ms idle; with 60 spinning processes before 87.5 s, after 63.5 s, READY in 410 ms. **Not reproduced** there: the runner's late first line is inferred from the empty output. The job's re-run (attempt 2) passed unchanged, the test 348 s |

The junction (round 4's change) is not the cause: main's binaries pass on the test host with Go
behind one, idle and loaded.

## Branch `cired6`: the sixth CI run's java pack failure (2026-12-02, worker cired6, JK-Z41VH)

Run 46921433787 on main `4b3df2d1`: twelve jobs green. Red: java pack (ubuntu), one test,
`TestJavaSplitRaceRunsApart`: the first build passed both race classes and said nothing
(`no java:test-run-apart diagnostic; diagnostics []`).

| job | test | cause | fix | verified |
|---|---|---|---|---|
| java pack | `TestJavaSplitRaceRunsApart` (and e2e `TestJavaSplitRaceSaidAndCounted`, same fixture) | test: the split happened (4 vCPUs, width 1: two cold JVMs, leased 2.3 GiB = two of 1.1 GiB, no `java:test-jvms` narrowing note), but the fixture's race classes collided only if the two JVMs ran them within their fixed 3 s sleep. The queue is the discovery order, the 80 fillers first: a trace of every class here shows the first JVM pulling all 80 and `RaceOneTest` in 78 ms, the second JVM's first class (`RaceTwoTest`) 0.55 s later, idle or with 16 spinners on four CPUs. A second JVM that starts more than about 3.5 s late (the runner) finds the first JVM has run both in turn: no race, nothing to report. The product is right: nothing failed | each race class, after its write, waits (bounded, 15 s) for the other's marker file before it reads: a wait holds its JVM, so a late JVM still pulls the other class, and the two collide whenever they run in different JVMs; alone or one after the other in a JVM the wait runs out and the class passes. Markers are consumed when seen and removed when the wait ran out, so each run starts with none. The test takes longer: about 140 s under load where it took 70 s (six waits run out) | the second JVM held back 6 s (a fixture hook, not committed): old fixture fails exactly as on the runner (`RaceOneTest` and `RaceTwoTest` in one JVM, 3.5 s apart, no diagnostic), new fixture passes; held back 20 s (beyond the bound) the new one fails too, so the bound is what it buys. `TestJavaSplitRaceRunsApart` 10 of 10 on four CPUs with 16 spinners (load 17, 138–143 s each) and 10 of 10 unloaded (99 s each); `TestJavaSplitRaceSaidAndCounted` 2 of 2 unloaded (64 s) and 3 of 3 loaded (83 s). The old fixture passed 5 of 5 under the same load here: the runner's late second JVM is inferred from the reproduction, not seen on the runner. The job's re-run (attempt 2) passed unchanged |

The cost is the bound paid where a class runs alone: a weaker bound saves time and lets a later
JVM miss the race again. No product change: the race report is right whenever a race happens.

## Branch `pretag`: the pre-tag checklist on main `28694998` (2026-12-02, worker pretag, JK-C6CFR)

`docs/design/release.md`, "Pre-tag checklist", item by item on main `28694998` (the harness change
below and doc corrections only on top). Without the release key and without CI.

| item | command | result |
|---|---|---|
| one version | `go test ./packs/java -run TestOneVersion` | exit 0; `jk.toml` 0.70.0 |
| notices | `go run ./internal/release/cmd/jk-dist notices -check` | exit 0 |
| modules | `go mod tidy` in a copy of the tree | `go.mod`, `go.sum` unchanged |
| licences | `packs/java/assemble.sh` (runs `jk-pack-notices`) | exit 0, 96 jars |
| one key | `hosting.sh`'s check: `install.ps1`'s `$BuiltinKeys` is `install.sh`'s `BUILTIN_KEYS` | exit 0; that it is the `release` environment's key needs the owner |
| host JDK | `JK_E2E_NETWORK=1 go test ./packs/java -run TestHostJDKTable -count=1` | exit 0; Adoptium's latest 25 is 25.0.5.1+2, the pin |
| first run, no JDK | `JK_E2E_NETWORK=1 go test ./e2e -run TestJavaFirstRunNoJDK` | exit 0; first build 9 s with the download |
| rehearsal | `scripts/release/rehearse.sh /var/tmp/<scratch>` (throwaway key, local site, stub gh) | `REHEARSAL PASSED`, exit 0, 40 OKs; build.sh 62 s; platform archives 25.2–28.8 MB, pack archive 107.5 MB |
| examples | below | 47 of 49, 2 refused as documented |
| scoreboard | the session series, below | every row on one tip |

**jk-examples on the tip.** A fresh clone of upstream `main` (`22a9034`, unchanged since branch
`exrerun`); netty's and nowinandroid's `setup.sh` run first with a private HOME and no jk on PATH;
then `JK_E2E_EXAMPLES=<clone> JK_E2E_NETWORK=1 go test ./e2e -run 'TestJavaDayOneExamples$'` with
jk, jkd and the pack built from the tip, all 49 on the workstation under the heavy lock (1,660 s,
load 0.2 → 8). Counted as `exrerun` counts: **47 of 49 pass every check, 2 refused as documented**
(hello-compose, nowinandroid: "Android is not built by this release of JumpKick"), no change. The
non-check columns fail as before: a program that asks for arguments, two-frontends' pick-one,
javafx's display, quarkus-rest's and hotel-reservations' database, jk-plugin's consumer before the
check's `jk trust`, netty's UDT byte count in the harness's extra build (its `./run.sh` passes).
The held branch `go-0.70.0` was not re-run: it waits for the release and is regenerated after it
(JK-5JZT6).

**The session series on the tip** (`scripts/session-series.sh start` on the second quiet box,
2026-12-02 18:03–20:48 UTC, main `28694998` plus `d0af4764`: guava's jk arm back on the bare
package, `-S com.google.common.base`, JK-SGHKE; every arm started at a load of 0.6–1.5). Session
wall, jk / own tool (ratio), and the earlier run's ratio (`series`, `23314cbb`):

| project | jk / own tool | ratio | was |
|---|---|---|---|
| cobra | 8.1 / 7.9 s | 0.97× | 0.95× |
| sentry-go | 16.0† / 15.7† s | 0.98× | 0.99× |
| go-sqlite3 | 137.6 / 137.8 s | 1.00× | 1.00× |
| helm | 117.8 / 118.3 s | 1.00× | 1.00× |
| caddy | 73.0† / 73.3† s | 1.01× | 1.11× |
| hoplite | 54.5† / 62.4† s | 1.15× | 1.02× |
| quarkus-getting-started | 25.7 / 36.7 s | 1.43× | 1.33× |
| commons-io | 588.1 / 959.2 s | 1.63× | 1.61× |
| spock-example | 6.9 / 12.3 s | 1.77× | 1.68× |
| spring-petclinic | 42.6 / 76.4 s | 1.79× | 1.78× |
| commons-text | 63.8 / 130.8 s | 2.05× | 2.11× |
| mockito | 88.1 / 186.4 s | 2.12× | 2.11× |
| assertj | 116.9 / 277.0 s | 2.37× | 2.39× |
| commons-lang | 227.3† / 600.1† s | 2.64× | 1.53× |
| jackson-core | 36.8 / 114.0 s | 3.10× | 3.07× |
| guava | 110.9 / 360.2† s | 3.25× | 3.29× |
| commons-collections | 121.8 / 425.8 s | 3.50× | 4.42× |
| gson | 35.0† / 159.9† s | 4.57× | 4.49× |

The three rows the day's fixes target: **commons-lang** jk 462.0 → 227.3 s, `test-again` 155.8 →
3.5 s and `body-edit-test` 163.8 → 87.9 s (branch `rerun`); **sentry-go** at rest 1,124 → 45 MiB,
no go process left after the last step (branch `goafter`), step walls unchanged; but
**go-sqlite3** still has a `cc1` (331 MiB) and a `go` alive 5 s after its last step: its own
module's pass (cgo) still runs after the verb, which the fix leaves by design (loss, ticket to
file); **guava** with the bare package runs the same 627 cases in both arms (jk 106.7 → 110.9 s).
Other moves over 10 %: commons-collections Maven 532.0 → 425.8 s at a similar load (unexplained;
its ratio 4.42× → 3.50×), commons-text both arms and commons-lang Maven 15–17 % faster at lower
loads, hoplite jk 59.9 → 54.5 s (`test` 23.2 → 17.4 s), caddy's go arm 81.0 → 73.3 s (its failing
tests' timeouts). jk losses on a step: the Go rows' resident jkd on every step, sentry-go's `test`
peak 766 against go's 371 MiB (529 in the earlier run), helm's `test-again` 1.25 against 0.81 s
and 649 against 111 MiB (a link in jk's step; 1.14 s and 216 MiB in the earlier run; not
investigated), and the losses the earlier run listed (commons-io's lint CPU, quarkus's cold
augmentation, guava's and gson's test compile in `test`, hoplite's test steps, test JVM peaks):
`docs/scoreboard.md`, "Session series". Results: `/var/tmp/series-results/tip-d0af4764`
(workstation); the earlier run's stay in `/var/tmp/series-results/final`.

**Host-name scrub** (`git grep` for the fleet's host names, the owner's account and home paths,
over the whole tree): no host name and no home path with an account in it. The owner's name
stands where it is public by design (`NOTICE`, the Authenticode signer CN in two workflows and
`docs/design/release.md`); `packs/java/jvm/jk.toml:28` names the developer id (the owner's
question, open); 46 mentions of the workstation's checkout layout (`~/src/oss/jk-java` and the
like, no account name) in 22 files, most in `docs/design/cutover.md`.

## Branch `interrupt`: a resolve failed with another solve's interrupt (2026-12-02, worker interrupt, JK-JN5SS item 1)

CI's network job, twice on 4-vCPU runners: `TestJavaGraphGroovyExact`'s first build failed with
`resolving gfacts: java.lang.InterruptedException at java.base/java.util.concurrent.CompletableFuture.reportGet(CompletableFuture.java:430)`
(run 46982358949, attempt 1), and earlier `TestJavaSaysWhatItDoesNotBuild/build_logic` with
`resolving app: null` (the same exception before `6af4b89a` named its class).

| what | finding |
|---|---|
| who interrupts | `PrefetchPool.quiesce`: a PubGrub solve's end interrupts its read-ahead workers. A worker walking a POM owns that POM's process-wide walk (`EffectivePomBuilder.IN_FLIGHT`); a second solve asking for the same POM (a lock's main and test graphs run at once; other requests share the host) waits on that walk. The owner, interrupted in its HTTP send (`HttpClientImpl.send` → `CompletableFuture.reportGet:430`), completed the walk with its `InterruptedException`, and `awaitShared` rethrew it on the waiter, whose thread nobody interrupted. A `$/cancel` of another request reaches the same path |
| proof | `QuiesceSharedWalkTest` (resolver): a source's read-ahead held at a parent POM's fetch, a second source joins the walk, the first quiesces. On the unchanged `EffectivePomBuilder` it fails with exactly CI's text, `java.lang.InterruptedException @ CompletableFuture.reportGet(CompletableFuture.java:430)`, every run (3 of 3); after, it passes in every run (3, the gate's pack suite among them). `EffectivePomInterruptedOwnerTest` (io): the owner interrupted directly, the same before (1 of 1 fail) and after (pass) |
| fix (`b169d7ec`, `4019223c`) | a waiter whose owner's walk ended in an interrupt (`SingleFlight.interrupted`, as `MavenRepo`'s and the metadata cache's flights already did) walks the POM itself; a BOM expansion that ended so is built in-line; a KMP lookup's waiter looks again itself when the winner's answer is not definite (it took a plain-Maven guess silently); a `deps/resolve` jkd cancelled ends as cancelled, not as a member's error |
| the 853 s | not a hang: `javaEnvWith` takes a JVM slot (`jvmSlots`, 3) after `t.Parallel`, and Go counts that wait in the test's time; every Java test in that job reports 837–946 s |

Gate on `4019223c` (`scripts/ci/gate.sh`, build home `/var/tmp/orch/buildhome`): guard rc 0;
packtests rc 0 (63 s, load 16); `go test ./e2e ./packs/java/...` rc 0 (371 s, load 5–12);
`checks.sh` with `JK_CHECKS_SKIP_E2E=1` rc 0; `TestSelfHostJavaTree` passed at load 3.6: cold 37.2 s,
tree peak 2,253 MiB (last 37.5 s, 2,042 MiB; earlier runs 1,998–2,380 MiB; one run), no-op
0.106 s, ABI edit 10.4 s. Not done: the network e2e under load, before and after (the race needs a
POM fetched over the network while another solve waits; the seeded stores here hold them).

## Branch `oldgo`: a Go module with an old `go` line and no newer Go (2026-12-02, worker oldgo, ticket go-old-toolchain-json)

With no Go on the machine, a module whose `go.mod` says `go 1.23` made jk 0.70.0 download Go
1.23.12 and fail: `go:build exited with code 2: … flag provided but not defined: -json`. Every test
and scoreboard run had a newer Go on `PATH`, so nothing showed it.

**Decision** (reversible; `docs/user/workbench.md`, "Which Go builds a module"): the `go` line is a
minimum, raised to the harness's floor, Go 1.24 (`gopack.Floor`). An installed Go at or above both
builds (the oldest such); otherwise a download of a current release: the line's newest patch while
the Go project still supports that line (one of the two newest), else the newest stable. A Go that
satisfies the line but is older than 1.24 is passed over; offline, or for an exact `[go] version`
below 1.24, jk refuses before running anything and says what it needs. Running old toolchains
without `-json` was not taken: nothing a supported Go lacks needs it. Keys: every action names the
toolchain it ran with (`toolchain:go:<version>-<os>-<arch>`); build and vet are soft (any Go takes
their hits, go's own cache keys the compiler), links, tests and installed binaries exact.

**Floors of what the Go harness relies on** (the floor is the highest row):

| what | oldest Go | where |
|---|---|---|
| `go build -json`, `go install -json` | 1.24 | the build step (`plan.go` `buildAction`) |
| `go test -json` build-output / build-fail events | 1.24 (the `-json` flag itself 1.10) | `testjson` reads build failures from them |
| `GOCACHEPROG` without `GOEXPERIMENT=cacheprog` | 1.24 (1.21–1.23 behind the experiment) | `JK_GO_CACHEPROG=1`, the graph pass's exact cache line |
| `go list -json=<fields>` | 1.19 | `golist.ListArgs` |
| `GOTOOLCHAIN=local`, the `toolchain` line | 1.21 (older ignore the variable) | every go run |
| `GOTELEMETRY` | 1.23 (older ignore it) | passed through, keyed |
| `go list -export -deps -test`, `go vet -json`, `go env -json` | 1.12 or older | graph pass, vet step, plan |
| `-cover` reporting packages without tests | 1.22 behaviour change | only through user test flags; not a floor |

**Before and after** (Linux, `PATH` without any Go, no `GOROOT`, private `HOME`, `JK_HOME` and
module cache; binaries built from `main` at `b3554b71` and from this branch):

| module | main (0.70.0 behaviour) | `oldgo` |
|---|---|---|
| `go 1.23`, `jk build` | installs 1.23.12, exit 1, `flag provided but not defined: -json` | installs 1.27.4, exit 0 |
| `go 1.21`, `jk build` | installs 1.21.13, exit 1, the same | installs 1.27.4, exit 0 |
| `go 1.21`, `jk test` | — | installs 1.27.4, exit 0 |
| `go 1.21`, a fake Go 1.22.5 as the only Go, `--offline build` | (run online) binds and runs it: the fake's `go env -json` fails | exit 1 before anything runs: "passed over: go 1.22.5 at …, older than Go 1.24 … install Go 1.24 or newer, or let jk download one (not --offline)" |
| the same, online | — | passes it over, installs 1.27.4, exit 0 |
| `go 1.21`, `[go] version = "=1.23.4"` | installs and fails on `-json` | exit 1 before anything runs: "Go 1.23.4 is asked for exactly, but the Go harness needs Go 1.24 or newer …" |
| 0.70.0 workaround `[go] version = "1.24"`, `go 1.23` | installs 1.24.x, exit 0 | — |

Windows 11 test host (no Go installed; private `USERPROFILE`, `APPDATA`, `LOCALAPPDATA`, `GOCACHE`,
`JK_HOME`, all removed after): main, `go 1.23`: installs 1.23.12-windows-amd64, build exit 1 on
`-json` (`jk test` alone passed: `go test -json` is old); `oldgo`, `go 1.23` and `go 1.21`: installs
1.27.4-windows-amd64, build and test exit 0. `scripts/remote-check.sh --stages build,e2e --run
'TestGoTooOldLocalGoRefused|TestGoOldGoLineDownloadsCurrentGo|TestTinyBuild'` there: ok (the network
test skips without `JK_E2E_NETWORK`).

Tests: `TestSelect` (current release for an old or unsupported line, installs below the floor
passed over), `TestSelectBelowFloor`, `TestPlanBelowFloor` (a bound Go 1.23 gets a diagnostic, go
never runs), e2e `TestGoTooOldLocalGoRefused` (offline, no network), `TestGoOldGoLineDownloadsCurrentGo`
(`JK_E2E_NETWORK=1`: `go 1.21` and `go 1.23` build and test, one download of 1.27.4).

## Branch `lockloop`: `jk lock` called a lock missing a pin up to date (2026-12-02, worker lockloop, JK-XQ25N)

**Cause.** jkd chooses each harness's resolve mode from the lock's `[inputs]` digest, which covers
the manifests only. With the manifests unchanged, `jk lock` resolved **frozen** like a build: the Java
harness parsed the lock and rendered it back, running none of the pinners a lock-mode resolve runs
(`CompilerPins`, `ThirdPartyPlugins`, `ToolPins`, `LockClosures`, `GuardPins`, the `[native]` pin), so a
deleted row stayed deleted and jkd said "up to date". `-F` (force) only redoes actions, and a lock job
runs none; its resolve was answered from the plan cache (12 ms). The build, also frozen, demanded the
row ("not pinned by digest … run `jk lock`, which pins it"): a loop. Both verbs already derive what
must be pinned from the same pack code (`Langs.kotlinPluginUses`, `CompilerPins.compilers`, the guard
and tool pinners); only the lock verb never ran it. **Fix** (shared layer, `internal/pipeline`): a lock
job turns every frozen mode into lock mode (`relock`), which keeps every version and digest the lock
holds and adds what is missing; `jk lock -F` also sets `NoCache` on the plan request. A build still
reads the lock frozen, and the command its messages name now fixes the lock.

**Each pinned kind**, its row deleted from a complete lock (written first by this branch's `jk lock`),
then `jk lock` and `jk lock -F` run, then `jk build -S`. Linux, private `HOME`, `JK_HOME`, store and
Maven repository, online; binaries from `main` at `109109f7` (0.70.0 behaviour) and from this branch,
the same assembled Java pack. "Restored": the lock is byte-identical to the complete one afterwards.

| kind (fixture) | row deleted | main: restored / build after | `lockloop`: restored / build after |
|---|---|---|---|
| Kotlin compiler plugin (kotlin-cli) | `[[plugin]]` kotlin-serialization-compiler-plugin-embeddable | no / exit 1 "not pinned by digest … run `jk lock`" | yes / 0 |
| Kotlin compiler closure (kotlin-cli) | `[[tool]]` kotlin-build-tools-impl `closure` | no / 0 (a warning) | yes / 0 |
| one jar of that closure (kotlin-cli) | `[[tool]]` kotlin-compiler-embeddable | no / exit 1 "is not a jar jk-lock.toml pins … run `jk lock`" | yes / 0 |
| Groovy compiler closure (groovy-cli) | `[[tool]]` groovy `closure` | no / 0 (a warning) | yes / 0 |
| Scala compiler closure (java-scala-mixed) | `[[tool]]` scala3-compiler_3 `closure` | no / 0 (a warning) | yes / 0 |
| dependency, transitive (kotlin-cli) | `[[artifact]]` kotlinx-serialization-core-jvm | no / exit 1, a compile error (`Unresolved reference 'serializer'`) | yes / 0 |
| test launcher row (kotlin-cli) | `[[artifact]]` junit-platform-launcher | no / 0 | yes / 0 |
| annotation processor (java-cli) | `[[artifact]]` nullaway (`processor`) | no / exit 1 (Error Prone fails in javac) | yes / 0 |
| guard pack (java-cli) | `[[pack.java.guards]]` cc.jumpkick.guards:library | no / 0 | yes / 0 |
| plugin step tool (e2e `javaproto`) | `[[tool]]` protoc | no / exit 1 "no [[tool]] row for … protoc … run jk lock" | yes / 0 |
| third-party jk plugin (jk-plugin/consumer) | `[[plugin]]` path:hello | no / 1 (the plugin's trust gate, first) | yes / 1 (the same trust gate) |
| plugin SDK (jk-plugin/consumer) | `[[artifact]]` jk-plugin-sdk (`plugin`) | no / 1 (trust gate) | yes / 1 (trust gate) |
| Quarkus deployment closure (quarkus-rest) | `[[tool]]` `resolved-by = "quarkus/deployment"` | no / exit 1 "action quarkus-rest:java:plugin:quarkus-augment is not planned" | yes / 0 |
| `[native]` metadata pin (native-cli) | `[native]` | no / 0 (`jk build` makes no image) | pinned again, at the current release 1.1.20 (the deleted row's 1.1.19 is not known any more) / 0 |

`jk lock -F` exited 0 in every row on both binaries. On this branch the kotlin-cli copy of the
reported loop (`jk-examples` `go-0.70.0`, its released lock less the plugin row): `jk lock` "wrote
jk-lock.toml", identical to the released lock, then "up to date"; `jk build` exit 0 (main: "up to date"
twice, build exit 1).

**Cost.** `jk lock` over a complete lock now runs a lock-mode resolve when the plan cache has no
answer: kotlin-cli 1.1 s the first time on a fresh daemon, 31 ms the next (from the plan cache); on
main the same was 461 ms and 12 ms (load about 2). Offline, a lock-mode resolve needs the version
lists the store keeps: over a store seeded with the Maven repository alone (no resolve ever run
online) `jk lock` now fails resolving `junit-platform-launcher` where main said "up to date"; over a
store that resolved once it passes offline.

Tests: e2e `TestJavaLockRestoresMissingPins` (fixture `langkotlinplugin`; fails on main: "jk lock called
a lock missing the row up to date"), `internal/pipeline` `TestLockState` (`relock`).

## Branch `impfix`: settings-file import, the Android migrate loop, and Gradle under a private home (2026-12-02, worker impfix, JK-ZRZPW, JK-YSST3, JK-BQD9D)

Three 0.70.0 bugs from the jk-examples regeneration; no timing claim (none of the three is on a
measured path).

**JK-ZRZPW, `jk import settings.gradle.kts`.** jkd matches the file against the patterns the packs
give the role `import`, and the Java pack gave `pom.xml` and `build.gradle*` only, though its
importer (and the Java-only jk's `ImportCommand`) took a build root's settings file. The pack now
also gives `settings.gradle*` (`PackHostMain.descriptor`; an import file has no digest, so locks and
keys are unchanged). `TestJavaImportGradleBuild` imports from `settings.gradle.kts` with a real
Gradle served on loopback; `TestJavaRefusesAndroid` refuses both spellings alike; `ToolProgramsTest`.
jk-examples' `05-recipes/migrate/from-gradle` (copied out of the read-only clone, private `HOME`, no
`GRADLE_USER_HOME` set): `jk build` 0, `jk gradle -q build --no-scan` 0, `reimport-check.sh
settings.gradle.kts` 0 ("re-import matches every committed jk.toml"); main refused the import.

**JK-YSST3, the loop.** hello-compose at jk-examples 22a9034 reproduced on main: `jk migrate` exit 1
("run `jk lock` … the old lock is kept"), `jk build` exit 2 ("run `jk migrate`"), `jk lock` exit 1
(the refusal). The conversion keeps the old lock unless some member resolved; with the only member
refused nothing resolved, so the old lock stayed and stopped every other verb. **Decision**:
converting an old lock where every member is refused replaces it with this jk's (empty of their
pins, as a partial conversion already drops a refused member's), rather than making every verb plan
first to find the refusal: the workspace then is in this jk's format, every verb reaches the pack's
own refusal with no extra resolve, and the old lock is in version control (`jk migrate` refuses a
dirty tree). A refusal is told from a failure by a neutral rule: an error whose code's kind is
`unsupported` (`protocol.IsRefusal`; the Java pack's `java:unsupported`), naming a member's
manifest; offline or a conflict still keeps the old lock (`TestEveryMemberRefused`).
`TestJavaMigrateAndroidProject` fails on main (the lock kept, "run `jk lock`") and passes here:
migrate gives the refusal and "migrated with notes", build and lock give the refusal, a second
migrate has nothing to do.

**JK-BQD9D, `jk gradle` under a private `HOME`.** A JVM takes `user.home` from the password database,
so Gradle's user home was the account's `~/.gradle` whatever `HOME` said (`jk import` was right: the
pack host sets its `user.home` from `HOME`). `tool/resolve`'s answer gains `envDefault`, variables
the client sets only where the caller left them unset, `${NAME}` expanded from the caller's
environment and dropped when that is unset: Gradle `GRADLE_USER_HOME=${HOME}/.gradle`, Maven
`MAVEN_OPTS=-Duser.home=${HOME}` (the same hole: `jk mvn` read and wrote the account's `~/.m2`). A
source dependency's Gradle or Maven build (`SourceProjectBuilder`) takes the pack host's home the
same way. With an ordinary `HOME` the values are the tools' defaults; on Windows without `HOME`
nothing is set. Not covered: a caller's own `MAVEN_OPTS` is kept as written (Maven then takes the
account's home unless it names `user.home`). `TestJavaToolProgramsFollowCallersHome` (fake Gradle
and Maven distributions served on loopback whose launchers record their environment and write
nothing else) fails on main (`GRADLE_USER_HOME=<unset>`, `MAVEN_OPTS=<unset>`) and passes here;
`TestWithEnvDefaults`, `SourceProjectBuilderTest`. The from-gradle run above, with no
`GRADLE_USER_HOME` set, left nothing newer than a marker under `~/.gradle` and `~/.m2`; Gradle's
caches and daemon went to the private home.

## Branch `ci701`: the two CI failures on 27b8e266 (2026-12-02, worker ci701)

**`TestJavaToolProgramsFollowCallersHome` on the Linux runner (java pack, network-gated).** The e2e
guard refuses a child environment whose `GRADLE_USER_HOME` (and the like) names the real home once
the test's user directory is taken out. On a runner the scratch root is `$RUNNER_TEMP`, inside the
runner's home, and the test's second case passes a `t.TempDir()` of its own as the caller's
`GRADLE_USER_HOME`: a sibling of the user directory, so the guard called it the real home. The guard
now also takes out the suite's scratch roots (`TMPDIR`, and `GOTMPDIR`, where `t.TempDir` goes when
set) when they lie strictly inside the real home; `~/.gradle` itself is still refused. Reproduced
locally with `TMPDIR` and `GOTMPDIR` under the home: the same refusal at toolhome_test.go:87 on main,
a pass here; `TestUserHomeCheckUnderTheRealHome` gains the case (fails on main's guard). A
developer's `GOTMPDIR` outside the home hid it locally.

**`TestRacyDigestIsSettled` on macOS (checks).** A test flake, not a product defect: the product
settles racy digests as designed. The test waited for "a pass has run since and none is armed". An
earlier test's pass, armed before the test's files were queued, can take them while still racy and
queue them again; its count then satisfied the wait the moment the next pass cleared `armed`, before
that pass had hashed `kept.jar`. The settle state now counts passes part way through their batch
(`running`) and the test waits for none. A reproduction (a stale pass armed 44 ms in, the wait polled
tightly) failed 53/100 on Linux and 51/100 on an arm64 Mac with the old wait, 0/100 with the new one;
the real test alone passed 200/200 on the Mac before and after, with and without `-race` (the stale
pass comes from earlier tests in the package run).

## Branch `listcache`: `TestListCache` on Windows, and the stale plan behind it (2026-12-03, worker listcache)

**The flake was a test masking a product defect.** The Go harness's `go list` cache (in the
engine, `internal/gopack/listcache.go`) stamped go.mod, go.sum, every listed file and every package
directory with its ancestors. The step "a Go file in it" wrote the first Go file into
`lib/out/deep`, a directory with no Go file, then bumped `lib`'s time: only that bump made the
cache list again. On Windows two bumps in one clock tick set the same time and the step failed
(main's test binary: 4 of 50 runs on the Windows test host). Without the bump the step fails on
Linux every time. In real use the first Go file in an existing Go-less directory (one or two levels
below a package, at the module root, a test file only) moves that directory alone, so a running
engine kept the old answer until it restarted.

What it cost a user on 0.70.0 (built from main, private homes, a small module): `jk test -S
example.com/m/lib/out/deep` of the new package answered "No tests to run", exit 0; `jk build` did
not install a new `main` package in `tools/cmd` (it appeared after `jk daemon stop`); `jk run` plans
from the same list. A plain `jk test` and `jk build` did run the new package's failing test and its
compile error: their test step is `go test ./...`, keyed by the whole tree, so go found the package
itself. Seen by the cache before and after: a new directory with a Go file below a package (the
package directory moves), a test file added to a package, the last Go file removed. No file
watcher feeds this cache (`fswatch` serves `jk watch` and `jk dev` only); a restarted engine lists
afresh.

**Fix.** The cache stamps every directory `./...` walks (not testdata, vendor, dot or underscore
directories), Go-less ones too, and a nested module's root. A moved Go-less directory is checked by
its listing (scratch files change nothing); a new Go-less directory under a moved one is stamped
without a `go list`, one removed is dropped. A stamp that was racy when taken (written within the
file system's timestamp step, `fstamp.RacyNow`, or after `go list` started) does not vouch: the
directory's listing, the Go file's head, go.mod's content or an embedded directory's names are
checked again. Windows needed this: the first fix still missed two cases there (a directory
restamped in the same tick it changed).

Tests: `TestListCacheSeesPackagesComeAndGo` (14 cases, no artificial times; 9 fail on main's
cache), `TestListCacheChecksRacyStamps`, `TestListCache` without the masking bump and with strictly
increasing bumps; e2e `TestGoPackageInGoLessDirectoryIsPlanned` (fails on main: "No tests to
run", no binary; passes here). Linux: `-count=20` and `-race -count=20` of `TestListCache*` pass,
the `./internal/gopack/...` suites pass. Windows test host (test binary cross-compiled, Go 1.27.3
in a scratch directory, since removed): `TestListCache*` 50/50, the whole package passes.

Cost on helm v3.19.0 (no-op `jk build -S`, 30 runs, twice, load 1.4–11): the cached `go.list`
phase 679/691 → 716/724 µs median (+35 µs, about 5%: the extra stats of Go-less directories), the
plan 2.31/2.31 → 2.44/2.42 ms, the wall 9 → 9 ms median. A real `go list` (engine restarted, 7 runs,
twice) 223/227 → 226/221 ms: the walk after it is lost in the noise.

## Branch `provided-kotlin`: a plugin's provided jars reach kotlinc, groovyc and KSP (2026-12-03, worker w-provided, JK-CAYY1)

Before, on main `bdab735d` with the pack assembled from it, the new e2e
`TestJavaProvidedJarsReachEveryCompiler` (a fake IntelliJ platform in a private file repository,
offline) failed for the reason the ticket gives: the Kotlin and the mixed member stopped at
`K.kt:3:21 Unresolved reference 'intellij'`, the Groovy one at `unable to resolve class
com.intellij.fake.Thing`; javac alone saw the provided jar. After: all four members pass. With the
fix's worker half but not its key half (`Langs.classpathOf` taking `classpath` inputs only), the
step after the platform moves `Thing` leaves `compile-kotlin` and `compile-groovy` `cached`: the
test fails there, so it holds the key. Gate on `171b9279` (build home `/var/tmp/w-provided/buildhome`):
assemble rc 0, guard rc 0 (no KeyContract change asked), `checks.sh` rc 0 (369 s, load 5–9),
`go test ./e2e ./packs/java/...` rc 0 (374 s, load 8–38), `TestSelfHostJavaTree` passed at load
3.9: cold 36.6 s, tree peak 2,005 MiB, jkd 80 MiB, no-op 0.108 s, body edit 0.43 s, ABI edit
10.2 s (last 37.2 s, 2,253 MiB, ABI 10.4 s; one run). `jk test -m server/pack-host` in the build
home: 2,053 of 2,054 passed; `UnixSocketPathsTest#the_short_root_leaves_room_for_a_real_engine_socket_name`
(jk-host, untouched) failed on this build home's temp root length.

## Branch `test-replay`: the guard lane and suites that start a program replay (2026-12-03, worker w-replay, JK-A61NN, JK-8BWDB)

**Repeat `jk test -g` and `jk guard` on jk-examples' 06-production/hotel-reservations** (a copy,
its own git repository, private homes, this workstation; the Java-only jk 0.60.0's figures are
S23's, `docs/parity-audit.md` section 10). Main's pack (d3ccd4a2's) and this branch's in two homes,
each after its own first `jk test -g`, the repeats interleaved, load 7.2–8.9:

| repeat | main | this branch | Java-only jk 0.60.0 |
|---|---|---|---|
| `jk test -g` | 0.66, 0.43, 0.31, 0.28, 0.27 s | 0.50, 0.08, 0.09, 0.08, 0.09 s | 0.27 s |
| `jk guard` | 2.23, 0.44, 0.29, 0.29, 0.30, 0.28 s | 0.33, 0.13, 0.13, 0.13, 0.13, 0.13 s | 0.27 s |

At load 2 (this branch alone, five runs) `jk test -g` replays in 0.063–0.081 s. On main every
suite already replayed (the integration suites too, since `testkeys`); what ran was the guard
worker, 145–190 ms, its lane verdicts keyed on a stat of all 43,026 files under the root
(`frontend/node_modules`'s 42,778 among them). Now no step runs: every one is `cached`, the guard's
summary said again from its report. The first of each series is the first after another verb
(the plan cache, and `jk guard`'s format pass).

On the final pack (both tickets), five more repeats from the same shell while `checks.sh` ran
(load 19.6): 0.14, 0.18, 0.16, 0.18 s after the first, every step `cached`. The first repeat
after the gate's own first run ran three listing suites again (14.4 s): the gate's environment
held a variable (`GOTMPDIR`) the shell's did not, and Spring's suites list the names, so that is
the key working, not a miss.

**Suites that start a program** (JK-8BWDB): `TestJavaProgramStartingSuiteKeysTheProgram` replays
a suite that runs a script by its path and `sh` by name, and runs it again when the script's file
changes or a variable is set; `TestJavaEnumeratingSuiteKeysEveryVariable` replays a suite that reads
every variable and reruns it when any value, name or absence moves; `TestJavaUnknowableProgramStaysUncached`
keeps a suite that runs `bin/tool` (relative) uncached, one note a run. IntelliJ's own suite (the
ticket's 3.2 s against 0.1 s) was not run: `TestJavaIntellij` needs the 1 GiB distribution.

**Gate.** `scripts/ci/checks.sh` rc 0; `go test ./e2e ./packs/java/...` ok (e2e 329 s, packs/java
374 s); `TestSelfHostJavaTree` passed three times, one run each at its load: cold 40.2 s, no-op
0.112 s, body edit 0.428 s, ABI edit 10.6 s, after idle 1.42 s, tree peak 2,100 MiB (load 6.7);
cold 43.4 s, ABI 11.3 s (load 18.8); on the final commits cold 37.1 s, no-op 0.112 s, body edit
0.434 s, ABI edit 10.3 s, after idle 1.36 s (load 19). The last recorded: 37.2 s, no-op 0.106 s,
ABI 10.4 s (load 3.6); the third run is level with it. The pinned jk's guard over
`packs/java/jvm` is clean, and two builds of the tree leave `git status` empty (their one failing
test, `UnixSocketPathsTest#the_short_root_leaves_room_for_a_real_engine_socket_name`, is in
`shared/host`, which this branch does not touch: the build home's temp root is too long for its
socket budget).

## Branch `sql-static`: SQL migrations in order, gaps kept, keys as symbols (worker w-sql, 2026-12-03)

Linux amd64, 24 cores, other workers beside this one. "main" is 0dd377ac; "branch" is this branch's
third commit (keys, indexes and enums as symbols, on top of the order and the gaps). The schema
is synthetic, made by a short script that is not kept: 300 tables over 81 Flyway migrations. One
migration creates 30 enums of 6 values. Sixty create 5 tables each, and each table has 7 or 8
columns, a primary key, a unique key, a foreign key to an earlier table and an index. Twenty
more rename, add, retype and index columns and add enum values. It has a `go.mod` so that the
directory is a workspace. Each run starts with a fresh private home and runs
`jk code status --refresh`. `/proc/<jkd>/status` is read 10 s and 140 s after the index (the
parser idles out after 2 minutes). Three interleaved pairs were run.

| | main | branch |
|---|---|---|
| graph nodes / edges | 2,927 / 4,565 | 4,427 / 6,065 (+51 % / +33 %) |
| snapshot / linker facts / frozen linker | 661 / 64 / 476 KB | 971 / 152 / 662 KB |
| refresh wall (load 3–44) | 1.50, 4.31, 1.80 s | 1.62, 1.89, 1.49 s |
| RssAnon at 10 s | 74.4, 72.3, 73.4 MB | 74.1, 74.9, 74.2 MB |
| RssAnon at 140 s | 18.3, 18.5, 19.5 MB | 18.9, 18.8, 18.8 MB |
| VmHWM | 151–158 MB | 158–163 MB |

The added nodes are 1,200 keys and indexes and 230 enums and values. The graph costs about one
node and one edge per key, index or enum value. The heap after the index is within noise. The
peak is 0–5 % higher, and three runs are not enough to separate that from noise. The order
and gaps add two string ids to each linker file state and two strings to each fragment entry:
about 40 bytes a file. They are not measured separately on a large tree.

## Branch `build-step`: the first build after `jk import` against the Java-only jk (2026-12-03, worker w-builds, JK-T5W0C, JK-1EZZN)

The scoreboard's own harness (`TestRealProjects`, `JK_E2E_SCOREBOARD_UNTIL=build`, one system per
run, the Go jk and the Java-only jk 0.60.0 alternating, three pairs per project) on the second quiet
box (7 CPUs, about 20 GiB), each run started below a one-minute load of 3; loads below
are the steps' own. **Cold**: a fresh home each, nothing seeded (both sides download everything;
Central's 429 sent jk's version lists to Google's mirror on both). **Warm**
(`JK_E2E_SCOREBOARD_WARM=1`, new): both sides first import and build in another copy, untimed, then
stop their daemon or engine and drop their action records, so the timed steps start with every
dependency in the store and nothing running. Main is `b49764b9` (plus the harness's knobs only);
"fix" is this branch's first commit (`a121f763`); "memo" its second (`6e7a4b68`). Walls in s, build
peak in MiB; every run green (`success` read before any wall).

| project | run | Go jk import / build (peak) | Java-only jk import / build (peak) | loads |
|---|---|---|---|---|
| assertj | cold, main | 3.9, 3.5, 2.9 / 29.2, 22.6, 21.3 (644–762) | 65.2, 87.4, 27.0 / 13.6, 13.9, 14.8 (1,325–1,364) | 0.8–2.4 |
| assertj | cold, fix | 3.6, 3.1, 3.0 / 22.6, 19.4, 19.1 (643–811) | 32.0, 30.3, 54.8 / 14.3, 14.9, 14.3 (1,374–1,452) | 1.1–2.7 |
| assertj | warm, fix | 1.6, 1.6, 1.7 / **11.9, 12.0, 11.8** (670–792) | 4.5, 4.3, 4.5 / 12.8, 13.1, 12.9 (1,150–1,158) | 1.7–3.2 |
| assertj | warm, memo | 1.7, 1.6, 1.7 / **12.0, 12.4, 11.7** (635–827) | 4.2, 4.3, 4.3 / 12.4, 12.6, 12.8 (1,133–1,204) | 1.6–3.1 |
| spring-petclinic | cold, main | 3.7, 3.5, 3.3 / 18.8, 17.7, 16.0 (392–456) | 18.9, 13.2, 12.1 / 29.8, 17.8, 22.6 (1,143–1,199) | 1.2–2.6 |
| spring-petclinic | cold, fix | 3.1, 3.5, 4.0 / 16.3, 12.7, 19.3 (448–475) | 18.5, 10.2, 12.7 / 25.7, 23.2, 25.3 (1,149–1,228) | 1.2–1.9 |
| spring-petclinic | warm, fix | 1.6, 1.4, 1.5 / **3.4, 3.2, 3.4** (433–455) | 2.5, 2.5, 2.5 / 5.7, 5.7, 6.0 (1,110–1,137) | 1.3–2.8 |
| spring-petclinic | warm, memo | 1.4, 1.4, 1.5 / **3.0, 3.0, 3.4** (416–468) | 2.5, 2.5, 3.8 / 5.6, 5.7, 5.6 (1,141–1,190) | 1.2–2.2 |
| spock-example | cold, main | 2.2, 2.2, 2.2 / 3.9, 4.0, 6.1 (217–230) | 18.0, 17.7, 20.3 / 2.6, 2.8, 2.4 (251–264) | 2.2–3.7 |
| spock-example | cold, fix | 1.9, 1.8, 1.7 / 3.6, 2.8, 3.1 (194–220) | 20.1, 17.9, 19.2 / 2.7, 2.3, 2.1 (231–244) | 1.6–1.9 |
| spock-example | cold, memo | 1.6, 1.7, 1.6 / 3.0, 2.9, 3.1 (186–206) | 16.8, 15.8, 16.9 / 2.1, 1.9, 2.1 (244–267) | 1.8–2.9 |
| spock-example | warm, fix | 1.3, 1.2, 1.3 / 2.2, 2.2, 2.4 (179–189) | 8.2, 8.4, 8.9 / 0.5, 0.6, 0.6 (216–224) | 1.7–3.3 |
| spock-example | warm, memo | 1.4, 1.2, 1.3 / 1.1, 0.7, 1.0 (189–211) | 8.4, 8.5, 8.8 / 0.6, 0.6, 0.6 (224–226) | 1.1–2.1 |

**Where the time goes** (the job's `-O jsonl` events and `network` section; jkd's log; one traced
run per project on the workstation with every fetch/get and package download logged, a temporary
patch not kept):

| phase | assertj: Java-only / Go (main) | spring-petclinic | spock-example |
|---|---|---|---|
| engine or jkd, pack host start | in the old import (27–87 s wall, its own events spanning 0.6 s: the graph's POMs are fetched there, since its build downloads only jars) / jkd 0.02 s, host 0.25 s at import, **restarted at the first build** (0.3 s and a cold JVM) | same | same |
| resolve the graph | old: in its import, then 0.4 s "lock ready" in the build / **Go: the build's plan, 9.6–17.4 s cold** (2,245 requests, 63 + 61 version lists to jumpkick.build and Google's Maven) | old in import / Go plan 12.6–15.5 s (2,479 requests) | old: Gradle evaluated it in the import (13 s) / Go plan 3.3–5.3 s: the POM import declares Sonatype's snapshot repository, which Maven's order puts ahead of Central, so every coordinate waits for its 404s (79–104 requests) |
| fetch jars | old sync 2.4 s, 18.9 MB / Go: the resolve fetches each jar to record its sha256, then jkd **downloaded the same jars again** | petclinic: 160 jars, 94 MiB, 3.2 s downloaded twice | 13 jars |
| compile and package | assertj-core 9.9–10.8 s / 7.2 s | — | — |
| warm build (stores full) | 12.8–13.1 / 11.8–12.0 s: plan 1.0–1.2 s | 5.7–6.0 / 3.2–3.4 s | 0.5–0.6 / 2.2–2.4 s: plan 2.2 s, 104 requests to Sonatype (misses lived only in the pack host's process) |

**What changed.** (1) `internal/pipeline/project.go` `managerForImport`: an import that writes the
jk.toml of the directory it reads runs on a pack manager planning under `<root>/target`, the tree
the workspace has afterwards, so the first build keeps the import's pack host;
`settleOutputRoot` puts a failed import's workspace back (test `TestImportRunsOnTheBuildsManager`;
e2e `TestJavaImportCompilerExcludes` now fails when the build restarts the import's host).
(2) `internal/pipeline/packfetch.go`: a fetch/get body is kept in the CAS by its sha256, so the
package fetch of a jar the resolve read is a CAS hit (`TestFetchedBodyServesPackage`): petclinic's
build after its plan 3.3–4.1 → 2.0 s. (3) `JkdFetch` keeps a repository's not-found on disk
beside the version-list cache (a release file's for a day, a version list's for an hour, never a
snapshot's or a loopback repository's; `--force` asks past them): spock-example's warm build 2.2–2.4
→ 0.7–1.1 s (`JkdFetchTest.aMissIsNotAskedAgainEvenByAnotherHostProcess`).

**The split (JK-T5W0C's question).** The Go jk's import stays as it is: it reads the build's own
files and their parents and BOMs and resolves nothing, and the first build resolves. The fresh-home
`build -S` cells compare that resolve with a build whose import already did it; the table compares
import and build together (Go jk wins all three by 2–4×) and, for the build alone, the warm rows.
Moving the resolve into the import would move its seconds, not save them.

**Losses, stated.** Fresh home, `build -S` alone: assertj 19.1–22.6 against 14.3–14.9 s and
spock-example 2.8–3.6 against 1.9–2.7 s (the resolve the old import did; spock's snapshot
repository asked first and waited out per coordinate, ticket below). Warm, spock-example 0.7–1.1 against 0.5–0.6 s: the plan's own 0.7–1.1 s
(jkd, the pack host's member read and resolve over warm stores; the Java-only jk's engine answers
from its lock in 0.06 s). Memory: every Go build peak here is below the Java-only jk's
(assertj 635–827 against 1,133–1,452 MiB, petclinic 392–475 against 1,110–1,228 MiB).

**Gate** (the workstation, other workers beside). `scripts/ci/checks.sh` rc 0 (424 s); `go test
./e2e ./packs/java/...` rc 0 on the first commit (e2e 362 s, packs/java 379 s, load 8–16); after
the second commit and an assemble, e2e ok (355 s) and packs/java failed once in `TestContract`
("request jkd 19 (worker/trim) never answered" at the pack host's shutdown, load 17; nothing on
that path changed here), then passed four times alone (`-count=3`, then once more, 2.4 s); `TestSelfHostJavaTree` passed at load 8.2: cold 40.3 s, tree
peak 1,992 MiB, jkd 80 MiB, no-op 0.107 s, body edit 0.444 s, ABI edit 10.5 s, after idle 1.36 s
(last recorded 36.6–37.2 s at load 3.6–3.9, 40.2 s at load 6.7; one run, at twice the load). The
pinned jk's guard over `packs/java/jvm` is clean (no KeyContract change asked) and two builds leave
`git status` empty; `JkdFetchTest` 4 of 4 in the build home (`scripts/ci/java-pack-tests.sh -m
server/pack-host -S JkdFetchTest`).

**Not done, as tickets.** (1) A cold resolve waits out a repository that lost to an earlier one's
answer: on spock-example each coordinate's Central answer (about 10 ms) is followed by Sonatype's
404s (about 100 ms) before the next request starts, though `RepoLegs.settle` interrupts the losing
leg (a fetch/get through jkd); whether the interrupt reaches `JkdFetch`'s RPC wait is unread.
(2) A warm build's plan over full stores costs 0.7–1.1 s on spock-example (member read and resolve
on a fresh pack host) against the old engine's 0.06 s lock check. (3) For every coordinate whose
versions are listed, jk asks jumpkick.build's and Google's repositories too (assertj: 63 + 61
version lists for groups neither serves). (4) An optional background resolve after `jk import`,
while the user reads its report, would hide the first build's resolve in practice; not measured.
(5) mockito's import (136.8 against 121.8 s, its own Gradle with `--no-scan`) and its build peak
(1,406 against 1,293 MiB; the board run on `60b6e0ed` recorded 1.4 → 0.4 GiB) were not
re-measured here.

## Branch `test-heap`: what holds a test step's peak over Maven's; check steps one at a time beside the tests (2026-12-03, worker w-heap; JK-47RXW, JK-EGXNS)

The session series (`TestSessionSeries`, `docs/scoreboard.md`) on the workstation (24 threads, 30 GiB,
shared with two other workers; Temurin 17/21/25, Maven 3.9.11), one project at a time under the
heavy lock, each arm waiting for a one-minute load under 3 (`JK_E2E_SESSION_IDLE_LOAD=3`); the
harness now writes every step's process tree (`JK_E2E_SCOREBOARD_TRACE=1`: pid, parent, resident
set and command line every 250 ms) and takes variables for the jk arm (`JK_E2E_SESSION_JK_ENV`),
and the pack host's heap and native memory were read with `jcmd GC.heap_info` and
`VM.native_memory` (NMT through `JK_PACK_HOST_JVM_ARGS`) twice a second beside it. Peak is the
tree's, as the series reads it; wall is the command's. `success` (exit and counts) was read first:
commons-io green in both arms (6274 passed); gson red in both as before (jk its 2 JPMS cases,
Maven's run stopping at test-jpms); petclinic green under Maven (77), 79/2 under jk (below).

**Before, main `b49764b9`** (one round, both arms; test step wall s / tree peak MiB, the step's
start load in brackets):

| project | step | jk | Maven |
|---|---|---|---|
| commons-io | test | 125.4 / 825 (8.9) | 227.5 / 920 (4.3) |
| | test-again | 123.7 / 764 (6.1) | 227.9 / 833 (3.0) |
| | body-edit-test | 127.0 / **1,878** (7.8) | 232.0 / 1,438 (4.0) |
| gson | test | 8.7 / **1,448** (4.0) | 6.4 / 855 (6.0) |
| | test-again | 0.8 / 935 (4.4) | 6.4 / 832 (6.2) |
| | body-edit-test | 3.4 / 1,067 (4.4) | 17.5 / 1,320 (6.1) |
| spring-petclinic | test | 23.4 / 1,113 (2.6) | 11.3 / 1,124 (2.9) |
| | test-again | 2.7 / 633 (2.4) | 11.3 / 1,134 (3.3) |
| | body-edit-test | 22.9 / 1,181 (2.5) | 12.2 / 1,259 (3.8) |

The same two rows on a 7-CPU, 20 GiB cgroup (`systemd-run --user --scope -p MemoryMax=20G taskset
-c 0-6`, the quiet box's shape; jkd and the JVMs read the cgroup's memory): gson jk 8.7 / 961, 0.8 /
628, 3.8 / 853 against Maven 5.8 / 533, 5.7 / 582, 16.6 / 1,107; petclinic jk 25.7 / 848, 2.3 / 565,
22.6 / 1,038 against 11.0 / 887, 10.8 / 989, 11.7 / 1,114. Maven's surefire fork names no heap, so
its ceiling is a quarter of RAM and its peak follows the machine (gson 533 there, 855 here).
guava was not run (its suites set `-Xmx1536M`: no learned heap; branch `heapnotes` has it level).
The Java-only jk 0.60.0 fails to compile commons-io's and gson's tests (branch `heapnotes`, board2);
its petclinic test peak is 1.6 GiB on the scoreboard's table (`docs/scoreboard.md`).

**Attribution** (the trace at each peak; `docs/design/leases.md` section 17):

- *commons-io `body-edit-test`*: the edit reruns the imported lint, which `jk test` plans (the build
  with tests), and its three tools ran at once beside the test JVMs: at 3 s SpotBugs 400 (604 at
  most), PMD 391, Checkstyle 298, the host 416, two test JVMs 297 (the suite's own `-Xmx25M`, one
  class per JVM), jkd 59. Without lint (`test`, `test-again`) the step is under Maven's. Maven's
  peak is its own JVM (593-1,093 MiB, the end's JaCoCo report) and one 25 MiB fork (326).
- *gson `test`*: the host compiles the six members' tests (the session's `jk build -S` compiles
  none; Maven's `package` compiled them), beside the first suites' JVMs. The host at its peak:
  1,019 MiB resident, heap 536 committed (180-450 used), metaspace and class space 142, code 88,
  GC 34, compiler arenas 20-60, symbols 11, threads 11, about 100 not tracked by NMT. The test JVMs
  130-190 MiB each at the learned 256 MiB heap (34-67 MiB used). Maven: its JVM 363 and one fork 492.
- *petclinic*: not over Maven's on either shape. Its one Spring test JVM at 256 MiB of heap (123 MiB
  at its fullest) is 620-760 MiB resident, as Maven's fork; the host 270-400. The wall is not
  memory: jk's test JVM finds this box's container runtime and runs `PostgresIntegrationTests`
  (2 failures, 12 s), which the harness's Maven run does not count.
- *The learned heap*: gson's and petclinic's test JVMs start at the 256 MiB floor on every run (130 %
  of 34-67 and of 123 MiB); commons-io and guava set their own. No row's excess is the 130 % rule,
  and the remembered demand did not climb between the three test steps.

**Tried, not kept.** The host at `-XX:GCTimeRatio=4` (`JK_PACK_HOST_JVM_ARGS`), gson, three
alternated pairs (start loads 2.3-2.9): `test` 1,292 / 1,368 / 1,326 → 1,231 / 1,234 / 1,216 MiB,
`body-edit-test` 1,131-1,223 → 1,147-1,176, cold build 702-833 → 664-702, walls equal (8.7-8.9 s);
branch `hostmem` measured 0.5-1.7 s of cold wall on jk's tree for it, so it stays out. The serial
collector for test JVMs (`JAVA_TOOL_OPTIONS=-XX:+UseSerialGC`, two runs against one): 10-30 MiB less
per small JVM, gson's `test` peak unchanged (1,324-1,326).

**Changed: check steps one at a time where the verb runs the tests.** `protocol.Cost.Locks` (the
scheduler's named mutexes, not keyed); the Java pack's check steps take `java:check-beside-tests`
in a verb that runs the member's tests. A/B, jk arm only, main `b49764b9` (base) against this branch
(new), alternated (base first in pairs 1 and 3), each arm's start load in brackets; body-edit-test
wall s / peak MiB, and the session's other test steps' peaks:

commons-io, three pairs (6274/0/26 on every run):

| pair | arm (start load) | body-edit-test | its load | test / test-again peaks | CPU of body-edit-test |
|---|---|---|---|---|---|
| 1 | base (2.3) | 127.4 s / 1,885 | 9.1 | 786 / 771 | 916 s |
| 1 | new (2.9) | 127.7 s / **1,323** | 6.9 | 766 / 782 | 905 s |
| 2 | new (2.9) | 126.8 s / **1,308** | 7.6 | 806 / 799 | 910 s |
| 2 | base (2.9) | 126.7 s / 1,886 | 7.1 | 761 / 750 | 904 s |
| 3 | base (2.8) | 125.9 s / 1,947 | 7.2 | 815 / 765 | 913 s |
| 3 | new (2.9) | 126.7 s / **1,298** | 7.4 | 783 / 769 | 914 s |

Maven's `body-edit-test` the same day: 232.0 s / 1,438. The peak falls 562-649 MiB, under Maven's;
the wall is 0.1-0.8 s longer in the three pairs (0.4 s on average, 0.3 %, inside the spread of the
base runs, 125.9-127.4 s): Checkstyle, PMD and SpotBugs now end about 11 s into a 127 s step instead
of 7 s, and the host settles between them (265-321 MiB at each tool's start, 416 before). The
other steps, which run no lint, are level (cold build 10.4-10.6 against 10.5-10.8 s).

spring-petclinic (one check step, Checkstyle: nothing to serialise; the control), three pairs:
base `body-edit-test` 26.7 / 1,269, 27.6 / 1,356, 31.6 / 1,311; new 31.1 / 1,415, 24.0 / 1,364,
23.6 / 1,183 (start loads 2.5-3.0). The same steps start at the same times in both (checkstyle
0.18-0.55 s, beside the test JVMs); the peak is the test JVMs and the host, within the spread. Its
walls swing 23-33 s with the container runtime's attempts, on both trees.

**Verification** (the workstation, shared; each stage under the heavy lock): the pack assembled;
the pinned jk's guard over `packs/java/jvm` clean (54 checks), two builds of it leave `git status`
empty but for the formatter's line breaks in the new test, committed; `KeyContract` SUITE
re-recorded `06f9ecde93af` from the guard's own message; `scripts/ci/checks.sh` rc 0; `go test
./e2e ./packs/java/...` ok (e2e 368 s, packs/java 381 s); `TestSelfHostJavaTree` passed at load 7.9:
cold 37.6 s, tree peak 2,081 MiB, no-op 0.107 s, body edit 0.397 s, ABI edit 10.4 s, after idle
1.35 s (the last recorded: cold 37.1-37.2 s, no-op 0.106-0.112 s, body edit 0.434 s, ABI 10.3-10.4 s,
after idle 1.36 s). `TestJavaLintBesideTests` fails on main's pack (the two tools' windows overlap)
and passes on this branch's; `TestJavaLint` passes; `CheckBesideTestsTest` (pack-host) passes.

## The plugin SDK's POM and the pack's conditional dependencies (branch `template-bugs`, JK-SKECW, JK-HFEDQ, 2026-12-03)

`TestJavaNewEveryTemplate` with `JK_E2E_NETWORK=1`, the two templates that were expected failures:
`java/plugin` pass (2 tests, 4.9 s; guard 2.8 s; tree unchanged; 8.3 s), `kotlin/quarkus/hello`
pass (1 test, 26.8 s; guard 3.8 s; tree unchanged; 31.7 s), load 4.7. Before (same test, same
network, load 3): both failed their `jk test` as the table held them. `TestJavaThirdPartyPlugin`
with the 0.70.1 SDK POM staged as published fails at the plugin's own test with
`NoClassDefFoundError: cc/jumpkick/host/Log`; with the staging of this branch it passes (7.6 s).
`TestJavaQuarkusConditionalDependencies` 20.1 s (network). **Gate** (tip `c9f4f858`): two
assembles leave `git status` empty; the pinned jk's guard over `packs/java/jvm` clean;
`scripts/ci/checks.sh` rc 0 (load 4.8 → 3.7); `go test ./e2e ./packs/java/...` ok (e2e 390 s,
packs/java 384 s, load 3.7 → 12.9); `TestSelfHostJavaTree` passed at load 6.6: cold 37.5 s, no-op
0.108 s, body edit 0.426 s, ABI edit 10.5 s, tree peak 2,096 MiB, level with the last recorded
(37.2 s, 0.106 s, 10.4 s at load 3.6); one run, so a difference under a few percent is noise.

## Branch `resolve-costs`: what the first build's resolve and plan still cost (2026-12-03, worker w-resolve, JK-6GA6J)

The scoreboard's harness (`TestRealProjects`, `JK_E2E_SCOREBOARD_UNTIL=build`, one system per run,
the Go jk and the Java-only jk 0.60.0 alternating, three rounds) on the second quiet box (7 CPUs, 20 GiB;
its neighbour box shares the host, so start loads are 1.7–2.8, each run started below 3). Main is
`012bd2c9`, "after" is this branch's first three commits. Build wall s (`success` read first;
every run green), the step's load in brackets; requests are the job's `network` section:

| project | Go jk main | Java-only jk (same rounds) | Go jk after | Java-only jk (same rounds) | requests main / after |
|---|---|---|---|---|---|
| spock-example, warm | 0.85, 0.81, 0.75 (0.1–2.6) | 0.51, 0.56, 0.63 | **0.32, 0.33, 0.34** (2.1–2.7) | 0.58, 0.60, 0.58 | 47–61 / 1–3 |
| spock-example, cold | 2.76, 2.95, 2.81 (0.9–2.6) | 3.23, 1.75, 1.75 | 2.07, 2.99, 2.41 (1.9–2.4) | 4.68, 2.47, 2.11 | 262–267 / 213–214 |
| assertj, cold | 23.0, 27.3, 20.5 (0.9–2.4) | 14.4, 14.3, 14.9 | 19.9, 22.9, 23.5 (2.0–2.3) | 14.6, 15.1, 14.7 | 2,209–2,243 / 2,083–2,125 |

The lock each build wrote (`jk-lock.toml`) is byte-identical before and after in all nine pairs
(spock warm and cold, assertj), and spring-petclinic's cold lock main against after (below).

**Where the time went** (`JK_PHASES`, which now marks each planning call and each `fetch/get`):

- *Warm spock-example, 0.65–0.73 s of plan* was not the plan cache (a timed build is the first in
  its daemon and its copy has no lock yet; nothing to hit) but `deps/resolve` (588–730 ms) asking
  the network over full stores: 32–36 requests to Sonatype's snapshot repository, which the POM
  declares ahead of Central. (a) Each jar: `RepoGroup.tryFetchFrom`'s local probe walked repository
  order and asked every repository ahead of the first copy on disk, so the snapshot repository was
  asked for every jar Central's copy held, though cold the POM's holder is asked first and settles
  it (17 requests). (b) Each `.pom.sha1`/`.sha256` and `.jar.sha1`/`.sha256`: `DownloadLeg.stream`
  starts the checksum reads beside the body; the body's not-found cancelled them before their own
  404 arrived, so `JkdFetch` never kept their miss and every resolve asked them again (30), and
  jkd finished each request nobody waited for (`Rpc.call` sent no `$/cancel`).
- *Cold spock-example*: the same three requests per coordinate at the snapshot repository (79–82
  of 262–267), six at a time (the host's permits), and after the resolve the bind asked
  JetBrains' JDK feed (`toolchain/catalog`, 0.43–0.73 s) before planning actions.
- *assertj*: `RepoGroup.availableVersions` read every catalog at once when a version was wanted,
  the bound specialists' (jumpkick.build, Google's Maven) too, then skipped their answers: 64 + 64
  version lists for groups neither serves; and the same JDK feed after the resolve (0.52 s).

**Changed.** (1) The POM holder's copy on this machine settles the artifact, as its network
answer does cold (`RepoGroup.tryFetchFrom`). (2) The specialists' catalogs are a second wave,
started only when the eligible repositories left a wanted version unlisted
(`availableVersions`): 64 + 64 → 0 version lists on assertj (3 + 3 POM requests remain, for
`io.micrometer:docs:1.4.1`, which Central lacks). (3) A repository that has missed more bodies
than it served has its checksums read after the body (`DownloadLeg`); a checksum beside a file
whose miss is kept is not asked (`JkdFetch`); an interrupted call sends `$/cancel` (`Rpc`):
Sonatype's requests 79–82 → 45 cold, 32–36 → 0–1 warm. (4) A job starts the pack's toolchain
catalog beside its plan when the copy on disk is stale, and the bind waits for that ask
(`binder.warmCatalogs`, `toolchain.Service.WarmPackCatalog`): bind 0.43–0.73 s → under 1 ms.
Tests: `RepoGroupOrderTest` (an earlier repository that answers 400 ms late but has the file
still wins, POM and jar; the warm jar is asked of no repository ahead of its holder; a specialist
is asked only for a version the eligible catalogs lack), `DownloadLegSidecarsTest`,
`JkdFetchTest.aChecksumBesideAFileTheRepositoryHasNotGotIsNotAsked`, `RpcCancelTest`,
`TestWarmPackCatalogIsTheBindsAnswer`; `RepoGroupOrderTest`'s last two and `DownloadLegSidecarsTest` fail with their fix taken out.

**Losses, stated.** assertj's fresh-home build alone still loses, 19.9–23.5 against 14.6–15.1 s:
its resolve is 8.6 s of 2,083 requests (the Java-only jk resolved in its import, 28–70 s), and its
last 3 s are tool resolves one after another (TestNG's engine, the Groovy and Kotlin compilers:
`kotlin-compiler-embeddable`'s jar alone 1.2 s, then six Kotlin jars fetched one at a time).
spock-example cold is level (2.07–2.99 against 2.11–4.68): its resolve still waits for the
snapshot repository's 404 on each of 37 POMs and 6 version lists, which Maven's order requires
when nothing is remembered (the misses are kept for the next resolve).

**spring-petclinic, cold** (the lock check's project; Go jk only, main and after alternated):
its lock is byte-identical in all 17 runs, and its requests fall 2,584–2,594 → 2,324 (129 + 135
version lists to Google's Maven and jk's shelf → 1 + 3). Its resolve, though, is not settled: in
the first eight pairs after was slower in every one (10.2–22.2 against 8.7–16.3 s, medians 13.6
against 9.7), in the last six level (9.3–12.7 against 9.5–10.8). Three variants of this branch,
each with one change taken out (the version-list waves, the holder's copy, the checksum commit;
the catalog warm too, two runs), were no faster than the branch, and the average request's
latency at Google's mirror swung 30–57 ms between runs, which moves the resolve more than any of
them. Stated then as unexplained, not as level.

Measured again to settle it (same box, eight strictly alternated pairs, main `012bd2c9` first, fresh
home, each started below load 3, `success` read on all 16): level. Resolve 9.4–15.6 s on main
(median 10.5) against 9.6–12.9 s after (median 10.55); build medians 13.55 against 13.05 s; after
faster in three pairs, slower in five by 0.1–2.9 s, inside main's own spread. Both sides send the
same 2,319 requests to Google's mirror (none to Central) at the same latency (median 23–33 ms on
main, 21–34 ms after); after sends about 260 fewer version-list requests (124–138 each to Google's
Maven and jk's shelf → 1 and 3). What moves a run is how many requests are in flight at once
(means 6.1–9.4 on main, 6.6–9.4 after). The first eight pairs' gap did not come back and has no
cause found; mirror latency drifting between runs is consistent with it and is not proven.

**Background resolve after `jk import` (item 5): not built.** A plan cache hit for the first build
needs a lock: `deps/resolve` without one is "an answer that moved the lock" and is never kept, so a
background resolve would either write `jk-lock.toml` the user did not ask for, or only warm the
pack host's process memos and the stores (the warm row above: 0.3 s). The second is safe if it is
a job of its own in jkd's list (visible, bounded by a time cap, read-only: `ResolveOnly`, no lock
written), cancelled by the next job on the workspace or a manifest change, and never started by a
non-interactive import (CI); JK-6NK8C is the precedent for work outliving its verb.

**Gate.** `scripts/ci/checks.sh` on the workstation (shared): rc 1 once (`TestWatchBuild`: the
first build's "Build successful" not yet printed when "watching:" was, start load 3.4; passes three
times alone), then rc 0 (343 s, start load 4.3). On the second quiet box: `go test ./e2e ./packs/java/...`
e2e ok (938 s), packs/java failed once in `TestJavaHungTestIsNamed` (no `java:test-hung` within its
20 s idle timeout, load rising to 6.4 during the suites) and passed twice alone (23.3 s each);
the pinned jk's guard over `packs/java/jvm` clean (54 checks, no `KeyContract` change asked), and
after the formatter's line breaks (committed) a second build left nothing to do; JUnit:
`RepoGroupOrderTest`, `DownloadLegSidecarsTest` and the `RepoGroup*` suites of `server/io`,
`JkdFetchTest`, `RpcCancelTest` (`scripts/ci/java-pack-tests.sh`). `TestSelfHostJavaTree` on
the second quiet box, main then this branch (start loads 1.4 and 2.4): cold 57.5 / 57.9 s, no-op 0.127 /
0.131 s, settled no-op 0.113 / 0.110 s, body edit 0.594 / 0.574 s, ABI edit 15.1 / 14.8 s, after
idle 1.94 / 1.98 s (a 7-CPU box: not comparable with the workstation's 37.6 s above).

## Branch `lint-guard`: lint runs under `jk guard`, not `jk build` or `jk test` (2026-12-03, worker w-lint; JK-42FVY)

The owner's decision (roadmap decision 10): `[java.lint]` runs under `jk guard` and `jk test -g`;
`run-on = "build"` puts it back in every verb that builds the jar, under the same step keys
(`PH/LintVerb.java`). An indication, not a comparison: one session series run of commons-io's jk
arm on this branch (the workstation, shared, start load 2.6; each step's load below), against the
last recorded figures with lint in `build` and `test`. No base arm was run beside it.

| step | before: wall / CPU / peak (source, load) | this branch: wall / CPU / peak (load) |
|---|---|---|
| cold-build | 26.0 s / 120 s / 966 MiB (series `final`, tip `15e85495`, 13.2) | 4.5 s / 28 s / 516 MiB (5.6) |
| body-edit-build | 14.4 s / 80 s / 931 MiB (`final`, 15.1) | 0.5 s / 3 s / 530 MiB (5.9) |
| body-edit-test | 126.7-127.7 s / 905-914 s / 1,298-1,323 MiB (branch `test-heap`'s new arm, three runs, 6.9-7.6) | 125.7 s / 847 s / 817 MiB (8.7) |

The builds no longer run Checkstyle, PMD and SpotBugs (4 actions against 7); `body-edit-test`'s
wall is unchanged (the tools ran beside the suite, off its critical path), its peak falls about
490 MiB and its CPU about 60 s. Maven's `body-edit-test` the same day as `test-heap`'s: 232.0 s /
1,438 MiB; Maven's cold `package` in `final`: 14.0 s. 6274/0/26 as before.

**Verification** (each stage under the heavy lock): the pack assembled; the pinned jk's guard over
`packs/java/jvm` clean (54 checks), a second leaves `git status` empty (the formatter's line break
in `LintVerbTest`, committed); `KeyContract` unchanged; pack-host and toolchain unit tests (50, the
classes touched) pass; `scripts/ci/checks.sh` rc 0; `go test ./e2e ./packs/java/...`: e2e ok (419
s), packs/java failed only `TestJavaSaysWhatItDoesNotBuild/lint` offline (the lock pins
Checkstyle whatever the verb; made network-only, then the package passed offline, and its three
lint cases with `JK_PACK_JAVA_NETWORK=1`); the lint e2e tests with `JK_E2E_NETWORK=1` pass.
`TestSelfHostJavaTree` (its tree has no lint) at load 3.8: cold 37.0 s, no-op 0.111 s, body edit
0.407 s, ABI edit 10.3 s, after idle 1.35 s (the last recorded: 37.6, 0.107, 0.397, 10.4, 1.35);
tree peak 2,630 MiB against 2,081 recorded (2,353 in a run at load 8.3 before it): not attributed,
the plan of a tree without `[java.lint]` is unchanged by this branch, and not re-measured.

## What jk lock hands its solver (branch `solver-settings`, JK-XX1KM, 2026-12-03)

The pack host's lock (`Resolutions`) built its `LockOrchestrator` with the project directory, the
JDK level, the carried floors, the siblings and (since `template-bugs`) the plugins' conditional
dependencies; the Java jk's `LockPipeline` also passed the `[resolve]` policies, the compiler
versions, and in a workspace the root's repositories and `[resolve]`, and `jk update` floated from
the lock it replaced. Each confirmed with a fixture locked by jk 0.60.0 and by this tree's pack
(before, then after the fix; fixture repositories on disk and on loopback; Kotlin, Scala and Groovy
from Central through the mirror):

| fixture | jk 0.60.0 | pack before | pack after |
|---|---|---|---|
| `[resolve] platform = "floor"`, BOM y 1.0, a needs y 2.0 | y 2.0 | y 1.0 | y 2.0 |
| `[resolve] unmapped = "strict"`, b→u 1.0, c→u 2.0 | refused (conflict on u) | u 2.0 | refused |
| `[resolve] pom-repositories = "ignore"`, p's POM names the repository of s | refused (s in no declared repository) | s locked from the POM's repository | refused |
| workspace root `[java.repositories]`, member needs w only there | w 1.0 | refused (w in no repository) | w 1.0 |
| workspace root `[java.resolve] platform = "floor"` | y 2.0 | y 1.0 | y 2.0 |
| `kotlin = "2.4.21"`, Spring Boot 3.5.0 BOM, kotlin-reflect | kotlin-reflect 2.4.21, `kotlin = "2.4.21"` | kotlin-reflect 1.9.25 (the BOM's), no `kotlin` | as jk 0.60.0 |
| `kotlin = "2.3.21"` (below the floor 2.4.10) | stdlib 2.4.10, `kotlin = "2.4.10"` | stdlib 2.3.21, no `kotlin` | as jk 0.60.0 |
| `kotlin = "2.4"` | stdlib 2.4.10, `kotlin = "2.4.10"` | refused (no kotlin-stdlib 2.4) | as jk 0.60.0 |
| `jk update` after dropping c (b→u 1.0; the lock held u 2.0) | u 2.0 | u 1.0 | u 2.0 |

`scala = "^3.8.0"` and `groovy = "^5.0.0"` lock alike on both after (12 and 11 rows; `scala =
"3.10.1"` recorded). Fresh locks of ten jk-examples scenarios (jk-examples `f038f47` for jk 0.60.0,
its JumpKick 0.70.0 manifests for this tree; empty private homes, artifact rows by name and
version, the lock's `kotlin` and `scala` fields):

| scenario | rows | differences |
|---|---|---|
| kotlin-cli, kotlin-library, codegen/protobuf, lint/all-tools | 15, 12, 14, 12 | none; `kotlin = "2.4.21"` now on both (the pack's had none) |
| java-scala-mixed | 12 | none; `scala = "3.10.0"` on both (the pack's had none) |
| groovy-cli, grails-app | 38, 181 | none |
| quarkus-rest, spring-boot-kitchen-sink | 285, 98 | none |
| ktor-petshop | 131 / 131 | the two rows of the per-member solve recorded above (kotlin-stdlib 2.3.21 shared in jk 0.60.0's; annotations 13.0 in domain), nothing else |

**What a 0.70.0/0.70.1 user sees.** On kotlin-cli's lock as `jk migrate` (0.70.0) wrote it, this
tree's `jk lock` adds one line per member section, `kotlin = "2.4.21"`, and moves nothing; `jk
build` over the unchanged manifest leaves the lock as it is (the lock is read, not solved). So the
rows change at the next `jk lock` or the next build after a `jk.toml` edit: the `kotlin`/`scala`
field always (where the language is declared); the Kotlin family a platform manages moves to the
compiler's (kotlin-reflect 1.9.25 → 2.4.21 under Spring Boot 3.5); a below-floor or two-part
`kotlin` moves the stdlib to the floor (2.4.10); a member declaring `[java.resolve]` gets its
policy's versions (or the conflict it asks for); a workspace member gains the root's repositories
and `[java.resolve]`. The policy and workspace rows follow from the solve's constraints and were
not run over an old lock.

**Gate** (tip `37df17e4` plus the guard's fix to a test literal; the workstation, shared, each stage
under the heavy lock): two assembles leave only the docs changed; the pinned jk's guard over
`packs/java/jvm` clean (54 checks) after the test's loopback literal became a placeholder;
`ResolutionsTest` 9 of 9; `scripts/ci/checks.sh` rc 0 (load 4.4); `go test ./e2e ./packs/java/...`
ok (e2e 431 s, packs/java 403 s, load 5.6 → 12.1); `TestJavaLockSolverSettings` 5.2 s;
`TestSelfHostJavaTree` passed at load 5.5: cold 37.0 s, no-op 0.111 s, body edit 0.389 s, ABI edit
10.3 s, level with the last recorded; tree peak 2,329 MiB against 2,081-2,096 MiB in the last two
(one run; the self-host tree is a jk workspace read from its own lock, which this branch does not
touch, so not attributed, but recorded as a loss until a second run says otherwise).

## Branch `sched-chain`: the critical chain keeps headroom (2026-12-04, worker w-sched, JK-V11NE)

`TestRealProjects/assertj$` (`JK_E2E_SCOREBOARD_AFTER_TEST=0`, `_TRACE=1`; a fresh private home per
run: import, `build -S`, then the timed `jk test`) on the second quiet box (7 CPUs,
about 20 GiB, a container on a mini PC, nothing else running; each run under its heavy lock and
started below a one-minute load of 1.5), Temurin 17.0.21 / 25.0.5. *Warm*: `JK_E2E_SCOREBOARD_WARM=1`
(stores filled by an untimed import and build in another copy); *cold*: nothing seeded. Main is
`012bd2c9` with its own pack; *new* is this branch (Go and the Java pack). `success` and the counts
were read first: 20504/0/45 on every run below. Test step wall s / tree peak MiB.

| pair | main, warm | new, warm | main, cold | new, cold |
|---|---|---|---|---|
| 1 | 51.5 / 2,410 (0.3) | 46.1 / 2,405 (1.4) | 52.6 / 2,674 (1.4) | 46.3 / 2,368 (1.4) |
| 2 | 52.0 / 2,768 (1.4) | 46.8 / 2,382 (1.4) | 59.3 / 2,420 (1.5) | 46.6 / 2,390 (1.4) |
| 3 | 52.4 / 2,365 (1.4) | 47.9 / 2,440 (1.5) | 54.7 / 2,629 (1.4) | 46.9 / 2,513 (1.4) |

Warm 52.0 → 46.9 s on average (−5.0 s, −10 %), cold 55.5 → 46.6 s (−8.9 s; main's cold runs spread
52.6–59.3). Peaks level (2,365–2,768 against 2,368–2,513). Maven's 58.8 s and the Java-only jk's 49.9†
s were measured on this box on 2026-12-01 (branch `testwall`): the test step is now under both.

**Where the wall was** (the job's `-O jsonl` steps and the process trace, main, warm): the chain is
assertj-core's test compile (ready at 0.6–1.1 s, it ran 30.2–31.0 s) then its one test JVM (20.2–20.5
s); every other step had ended by 27 s. Alone, the compile takes 18.5–19.1 s (`exp-c6` below: every
step off the chain held while it ran) and the JVM 20.2 s, so an ideal schedule ends at about 1 + 18.5 +
20.2 = **39.7 s** (the bound); the CPU summed over the step (230 CPU-s, 33 s of 7 cores) is under it.
Beside the compile, 0–20 s: 6.6–7.0 cores busy (the host's other compiles, assertj-core-tests' 7 s; the
Kotlin compiler's worker, 1.5–1.9 cores for 9 s; a dozen suites' JVMs, 2.8–3.9 cores), every step
charged one slot or two however many cores its JVM keeps busy; 25–55 s, 1.4–3.4 cores (the one test
JVM). The order did not matter (the compile was
admitted at 0.6–1.1 s); the share did.

**What changed.** (1) `internal/sched/chain.go`: a job may carry a price model (the pipeline passes
the steps' remembered walls of runs that did the work, `runOrder` in `internal/pipeline/journal.go`);
ready steps are admitted longest remaining chain first by it, a step never run priced at its weight
times its kind's rate; a model that knows nothing orders as the weights do. (2) `internal/sched/scheduler.go`
`leadOver`/`fitsBeside`: while a step whose remaining chain is at least twice a waiting step's runs
(or is ready, in its cache check, once its predecessor ended), the steps of its job far off its chain
may use all but `Config.Headroom` slots, when by the estimates their work still fits beside the chain;
one slot is always left to them, and a job whose chains count nodes (no history, no weights) keeps
none. jkd keeps half its slots (`internal/pipeline/pipeline.go`). (3) The Java pack declares
`cost.weight` (milliseconds from the member's own sources, `PH/Weights`): a first build knows its
chain. After, warm: the compile 24.2–25.2 s, the JVM 21.3–22.0 s; 7 s of the bound is left, most of it
the compile beside the Kotlin worker and the host's other compile (both one slot, both more than one
core).

**Tried** (the same box; a temporary knob naming the chain, not kept): every step off the chain held
while the compile ran: the compile 18.5–19.1 s but the JVM 27.1–29.6 s with everything after it, 48.8–49.5
s; three slots kept for the compile and the test alone: 47.5–49.0 s; the handoff before the fix in (2)
(the test waited 0.7–1.7 s for slots its compile's headroom had just given away): 47.6–48.6 s. Headroom
of 4 and 5 of 7 slots on this branch: 46.2–47.4 and 48.4–50.0 s (the compile 18.6–19.5 s at 5, the
JVM slower beside what waited): half the slots is kept.

**With history** (the session series' jk arm, `TestSessionSeries/assertj$`, two alternated pairs,
the box; start loads its own steps': 2.1–5.2): `test` 53.7, 52.6 → 47.0, 48.1 s; `body-edit-test`
(remembered walls order it) 27.8, 27.7 → 26.5, 26.3 s; `cold-build` 13.6, 12.7 → 13.3, 13.3 s; the
other steps equal; peaks within 2,257–2,560 MiB on both.

**Where assertj-core's test JVM goes** (JK-V11NE's second half; the workstation, its 7-CPU cgroup,
`-m assertj-core` alone): one JVM, 14.0 s (2.3 cores), runs the 3,496 classes in one launcher call.
Split (the plan's cold split when the member is alone): a listing JVM 2.0 s, two pull JVMs 12.5 s
(25 JVM-s: about 3 ms a class more than the one JVM's, the launcher's discovery and run per class and
the round trip, and each JVM's own warm-up), then the two converter classes run apart, 3.3 s: 18.9 s.
Batching classes per `RUN` could take the 3 ms but not the listing JVM and the apart run; with both,
two JVMs land near the one JVM's 14 s. Not built: a ticket (below). In the full build the plan's share
gives this suite one JVM anyway (7 cores over 13 suites).

**No loss elsewhere?** The box, warm, alternated (test step wall / peak; both arms red alike on gson's
two JPMS cases, 4631/2): gson 14.5, 15.0 → 13.2, 13.0 s (988–1,079 → 995–997 MiB), build 7.2–7.4 →
7.4–7.6 s; commons-text 15.5, 17.5 → 15.5, 17.3 s (2,248–2,620 → 2,112–2,419 MiB), 1832/0. The
workstation's 7-CPU cgroup (24 threads shared with two other workers; start loads 3.0–3.9), assertj
warm, two pairs: 33.3, 32.8 → 31.1, 31.4 s (2,407–2,844 → 2,192–2,298 MiB); the compile there is
12.7 s alone and 18.3 s in main's build, 15.9–16.2 s in this branch's. **Self-host**
(`TestSelfHostJavaTree`, the workstation, loads 4.4–5.9; main with its own pack, two runs, against
this branch, three): cold 37.0, 38.9 → 36.2, 38.7, 36.8 s; **tree peak 1,973, 2,132 → 2,215, 2,452,
2,113 MiB, a loss of about 200 MiB on average** (not recurring in seven pairs after the rebase:
the last subsection; the reading then: the order now starts the largest compiles first, so more of
them overlap in the host; the last recorded 1,992–2,081); no-op 0.111,
0.114 → 0.109, 0.110, 0.105 s; body edit 0.40, 0.49 → 0.43, 0.40, 0.46 s; ABI edit 10.4, 14.0 →
10.3, 10.7, 10.7 s; after idle 1.37, 1.38 → 1.34, 1.37, 1.36 s.

**Verification** (the workstation, each stage under the heavy lock): the pack assembled; the pinned
jk's guard over `packs/java/jvm` clean (54 checks, no `KeyContract` digest asked), a build after it
leaves `git status` empty; `scripts/ci/checks.sh` rc 0 (a first run failed `internal/tui`
`TestLiveHoldAndPeek` at load 12, which passes 20 of 20 alone on this branch and on main, and the
whole script passed again); `go test ./e2e ./packs/java/...` ok; `TestJavaActionsWeighTheirSources`
and `internal/sched` (`-race`) pass.

### Rebased on 5e21c5f9: the self-host peak again, and assertj (2026-12-04, JK-V11NE)

**Self-host cold build**, `TestSelfHostJavaTree` (the workstation, 24 slots; main `5e21c5f9` with its
own pack against this branch rebased onto it with its pack; seven pairs alternated main-first and
branch-first, six of them back to back under one hold of the heavy lock; every run passed, `success`
read before its numbers; `JK_E2E_HOSTMEM_OUT` kept each cold build's resident series and, new here,
its `-O jsonl` events, so each sample is set against the steps running then). Cold wall s / tree peak
MiB (one-minute load at the run's start):

| pair | main | branch |
|---|---|---|
| 1 | 36.3 / 2,145 (14.5) | 37.2 / 1,946 (7.7) |
| 2 | 38.0 / 2,028 (10.3) | 39.7 / 2,051 (27.3) |
| 3 | 35.7 / 2,089 (6.9) | 36.4 / 2,030 (5.8) |
| 4 | 36.1 / 2,168 (4.1) | 36.6 / 2,170 (4.4) |
| 5 | 36.1 / 2,070 (4.0) | 36.8 / 2,012 (3.1) |
| 6 | 55.0† / 2,131 (3.8) | 36.5 / 2,265 (3.3) |
| 7 | 36.6 / 2,008 (11.6) | 37.1 / 2,002 (7.0) |

† one stalled run (its plan 3.1 s, the rest of its steps late alike), left out of the wall median.

Tree peak median 2,089 → 2,030 MiB (2,008–2,168 against 1,946–2,265; pair differences −199 to
+134, median −6): **level, not the ~200 MiB rise** the two-against-three runs above recorded. At the
peak the tree is the host (1,865–2,192 MiB of it) and jkd (65–81); no fork is alive. Where: the host
peaks at 9.3–11.8 s in ten of the fourteen runs (five of each arm; the other four at 17–29 s), as `shared/core`'s compile (5.2 s, the chain) starts right after the
first burst of plugin compiles; the burst is where the scheduling differs: **at most 17 compiles in
the host at once on main, 12–13 on the branch** (the chain keeps half the 24 slots while the plugins'
estimated work fits beside it), so the branch's host takes the same garbage over a little longer and
grows no more. The rise was not a mechanism; nothing changed for it.

Loss: **cold wall 36.3 → 36.8 s median** (+0.4 to +1.7 s in six of seven pairs, pair 6 the other
way). From the events (medians of the six pairs): the chain's steps start as early (`shared/core` 8.0
→ 7.9 s) and the same work runs beside them, but `shared/client-io`, `server/toolchain` and
`server/engine`'s compiles take 0.1–0.2 s more each, so `server/engine` starts 21.3 → 21.6 s and the
job ends ~0.5 s later. Why those compiles run slower is not shown (the host's JIT warmed by fewer
compiles at once is a guess, untested).

**assertj `jk test`**, `TestRealProjects/assertj$` (`JK_E2E_SCOREBOARD_WARM=1`, `_AFTER_TEST=0`; the
workstation in a 7-CPU, 20 GiB scope: `systemd-run --user --scope -p MemoryMax=20G taskset -c
17-23`; five pairs alternated, back to back under one hold of the heavy lock; 20504/0/45 on every
run). Test step wall s / tree peak MiB (load): main 34.2 / 2,638 (5.8), 35.0 / 2,651 (3.5), 33.8 /
2,400 (3.2), 34.3 / 2,551 (3.2), 34.1 / 2,459 (3.1); branch 33.7 / 2,378 (4.3), 31.1 / 2,413 (5.0),
31.7 / 2,689 (3.6), 32.8 / 2,478 (3.1), 32.5 / 2,820 (3.2). **34.2 → 32.5 s median** (−0.5 to −3.9 s,
every pair), peaks level (2,551 → 2,478 median, ranges overlapping); build 9.0 → 9.2 s, 877 → 780
MiB. The 52 → 47 s of the quiet box was not re-measured (the box was not used).

## Branch `tool-resolve`: compiler closures no longer wait for their member's turn (2026-12-04, worker w-toolres, JK-XJXJ6)

The scoreboard's harness (`TestRealProjects/assertj`, `JK_E2E_SCOREBOARD_UNTIL=build`, Go jk only,
fresh private home and empty stores each run, `JK_PHASES` on) on the workstation (24 CPUs, shared
with other workers; each run started below a one-minute load of 4, inside the heavy lock, its load
beside it). Main is `cfb20786`. Build wall s (`success` read on every run), `deps/resolve` s from the
phase trace, build peak MiB. Every lock (`jk-lock.toml`) of the 27 cold runs this branch made, main's
and every variant's, is byte-identical to main's first.

**Where the wall went (main, before any change).** Two cold builds: 25.6 s (Central answered 429
six times) and 21.6 s; `deps/resolve` 17.6 and 13.6 s of it. The ticket's reading holds and is
sharper. jstack samples of the pack host (one a second) show one thread: about 8 s in
`LockOrchestrator.lock` (the members' graphs, one member after another in `Resolutions.resolve`),
then 4.4 s or more in `CompilerPins.resolve`, which fetched each compiler jar in turn
(`tryFetchArtifact` in a loop). The trace's last 6.5 s (base 1) were tool work in sequence: the
TestNG engine's closure (0.5 s), Groovy 4.0.24 (0.5 s), Groovy 5.0.4 (0.55 s), the Kotlin stdlib
(0.3 s), then Kotlin's build-tools closure, its jars one at a time, of which
`kotlin-compiler-embeddable` alone (about 60 MB) took 3.5–4.3 s. That jar could only start when the
Kotlin member's turn came, at about 10–11 s.

**First try: no gain.** Each closure's jars at once (`CompilerPins.resolve` through
`ArtifactFanOut`), a member's compilers at once, `ToolPins`' closures and digests at once, and
each member's tool pinning run beside the next members' solves (four at once, answers taken in
member order). Four alternated pairs (ABBA), main against this: build 22.6 / 24.5, 20.7 / 20.4,
20.7 / 21.8, 20.7 / 21.2 s; resolve 14.8 / 16.6, 13.1 / 12.6, 12.7 / 13.8, 12.9 / 13.4 s: level,
inside the noise. The trace said why: the Kotlin jars now came down together, but the critical
path is the one large compiler jar, which concurrency does not shorten, and it still started at
its member's turn.

**What changed.** A Kotlin or Scala compiler's version is known before its member's graph is
solved (the lock's tool versions, which the solve is stamped with), so a `lock` or `update` resolve
(not frozen, offline or adopting) starts those closures as the request starts: one walker thread,
one closure at a time, each resolved once by whoever asks first, the member's `CompilerPins`
taking the walker's answer (`CompilerWarm`). Kept from the first try: a closure's jars at once and
a member's compilers at once (`CompilerPins`), and `ToolPins`' closures, digests and URL files at
once, all taken in the order asked. Dropped: running members' tool pinning beside the next
solves, which an ablation (two ABBA pairs, the early start with and without it: 19.1, 19.5 against
20.3, 18.7 s) showed added nothing. Groovy's compiler stays at its member's turn: its version is
the solved graph's `org.apache.groovy:groovy` (floored to 5.0.4 here), not known before.

| pairs (ABBA) | main build | after build | main resolve | after resolve | main peak | after peak |
|---|---|---|---|---|---|---|
| with the early start, plus the members' stages (4) | 21.0, 21.4, 20.8, 21.7 | 19.5, 19.3, 19.1, 20.3 | 13.3, 13.6, 13.5, 14.0 | 11.7, 11.4, 11.4, 11.7 | 856, 792, 1003, 841 | 828, 776, 834, 829 |
| final, the early start without the stages (2) | 22.2, 20.4 | 18.8, 19.6 | 14.5, 12.6 | 11.3, 11.9 | 799, 765 | 746, 918 |

Start loads 1.2–3.9. After was faster in all six pairs: build 0.8–3.4 s less (medians 21.2 against
19.4 s), resolve 0.7–3.3 s less. Peaks are inside the spread both sides show (735–1003 MiB on
main and after alike), so no memory change is claimed. In the after trace
`kotlin-compiler-embeddable` comes down at 2.7–6.9 s, under the members' solves; the resolve's
last second is now the Groovy member's graph and its compiler (Groovy 5.0.4, 0.5 s).

**The gap that is left** is not tool closures: the members' graphs are solved one after another
(about 2.5 to 11 s of the resolve), and the Java-only jk resolved its graph in its import, not its
build. The Java-only jk was not run here (14.3–15.1 s on the quiet box, JK-6GA6J), so the gap on
this machine is not measured. Ticket filed for the serial member solves.

**Tests.** `CompilerPinsTest.a_compilers_closure_jars_are_fetched_at_once`: a repository over
local HTTP answers no jar until all three of the closure's are asked for together; it fails on
main's loop (the closure goes unpinned) and passes after; the rows are checked against the solve's
own order and each jar's digest. `CompilerWarmTest`: the member takes the walker's closure and
does not resolve it again; another member's or compiler's closure is its own; a closure the
stopped walker left is resolved by its member; `OFF` resolves every ask.

**Not done.** `ToolPins`' concurrency has no project in these runs that pins several step-tool
closures (assertj pins none), so its gain is unmeasured; its rows and first-failure order are
kept, with one difference: a floating tool version that fails to resolve in a later module is now
met before an earlier module's closure failure. The background resolve after `jk import`
(JK-XJXJ6's item 4) is out of scope, as written in `resolve-costs` above: a jkd job of its own,
visible, time-capped, read-only (`ResolveOnly`, no lock written, so it warms the pack host's memos
and the stores, not the plan cache), cancelled by the next job or a manifest change, never started
by a non-interactive import. mockito's import and build peak were not re-measured.

## Branch `member-solves`: where a cold resolve's member solves go; members solved together (2026-12-04, JK-NTYMY)

The harness and machine of `tool-resolve` above: `TestRealProjects/<project>`,
`JK_E2E_SCOREBOARD_UNTIL=build`, the Go jk alone, a fresh private home and empty stores each run,
`JK_PHASES` on, on the workstation (24 CPUs, shared with other workers), each run started below a
one-minute load of 4 inside the heavy lock. Both arms are main `591c9baa` plus the trace below
(`40279e09`); the after arm adds the change. Resolve is jkd's `deps/resolve` call from the trace.

**The trace.** `JK_PHASES` now also gets the pack host's lines (`PhaseTrace`, off unless the variable
is set): `pack/resolve-member` and, inside it, `pack/resolve-tools`, `pack/resolve-solve` and
`pack/resolve-compilers` for each member; `http` for a request the pack host sends itself and
`http/host-wait` for one that waited for its host's permit (`HostRateLimiter`). jkd's `fetch.get`
line (every repository request the pack hands jkd) now says the body's `bytes`.

**Where main's seconds go (assertj, three cold runs, one with JFR).** One run without 429s, members
in order: assertj-bom 1.83 s, assertj-parent 1.11, assertj-core 4.68, assertj-guava 0.37, the JUnit 4
integration test 0.13, the Spring Boot one 2.96, the TestNG one 0.27, the Groovy one 1.09 (its
Groovy compiler half of it), the other five 0.06 or less: 12.5 s, the whole `deps/resolve` (12.54 s).
- **Requests.** 2,204 in the resolve: 787 POMs, 1,062 `.sha1`, 77 `maven-metadata.xml`, 133 Gradle
  `.module` files, 142 jars, all to Google's Central mirror (the JFR run sent 37 to Central, 5 answered
  429). Asked more than once: 10 URLs (30 in the 429 run). The process's POM and metadata memos
  already serve each one once per resolve to every member: fetching them "once and sharing" is
  what happens now.
- **At once.** The Spring Boot member's 1,337 requests went in 2.96 s at 17.6 in flight on average
  against the mirror's 20 permits (1,237 waits for one). assertj-core averaged 10, with a stretch of
  about 2.3 s at 3–4 in flight: the solver trying jaxb-core 4.0.2, 4.0.3, … 4.0.9 in turn, each
  candidate's POM a chain of five fetches (jaxb-parent, jaxb-bom-ext, jaxb-bom, the ee4j project) at
  about 50 ms each (JFR: the solving thread parked in `EffectivePomBuilder.parentOf` under
  `PubGrubSolver.decide`), then about 2.3 s of jars fetched to record their digests.
- **CPU.** Under 1 s of JFR execution samples, all threads, over the 17 s resolve of the JFR run:
  the solver computes little; the resolve waits on the network.
- **Bytes.** 172 MB per cold resolve, 166 MB of it jars (kotlin-compiler-embeddable 60.4 MB,
  hibernate-core 12.0, byte-buddy 9.0 and 8.5, groovy 8.1 and 7.6). This machine's link to the
  mirror: one download 15.7 MB/s, four at once 16.6 MB/s together. The resolve ran at 13.5 MB/s
  over its span: on this link it cannot be shorter than about 10.8 s, however its work is ordered.

**What changed.** A member's solve reads the other members' manifests (their coordinates, their
pins as carried floors), never their solved locks, so the host now solves up to four members at
once, as the Java-only jk's workspace lock solved its members (`MemberSolves`, the same class:
platform threads no more than the slots, heap admission by declared dependencies, started in
member order). Each member's answer is taken on the request thread in member order as soon as it
and every one before it are in, so diagnostics, lock sections, the package list and progress come
out as the one-at-a-time loop said them. `jk update` stays one at a time (each member's solve clears
the process's POM memos first, `MavenMetadataCache.withForceRevalidate`); a member's plugin fork for
its lock closures (Quarkus) runs one at a time. Per-host limits unchanged.

| pair (ABBA) | main build | after build | main resolve | after resolve | main peak | after peak | start loads |
|---|---|---|---|---|---|---|---|
| 1 | 20.50 | 18.99 | 12.74 | 11.26 | 809 | 833 | 0.8 / 1.5 |
| 2 | 20.87 | 19.18 | 13.16 | 11.39 | 825 | 857 | 1.3 / 1.4 |
| 3 | 19.86 | 19.23 | 11.98 | 11.60 | 875 | 845 | 1.6 / 2.2 |
| 4 | 19.07 | 19.14 | 11.55 | 11.27 | 793 | 837 | 2.2 / 2.6 |
| 5 | 18.65 | 18.33 | 11.04 | 10.60 | 932 | 826 | 2.0 / 2.9 |

Seconds and MiB, assertj. Resolve faster in all five pairs (0.28–1.77 s; medians 11.98 → 11.27 s),
build faster in four (medians 19.86 → 19.14 s; pair 4 0.07 s slower). A gain, but a small one: main's
own spread (11.0–13.2 s) is wider than it, and an unpaired after run at load 3.9 read 12.72 s. The
reason is the bytes: after the change the mirror's 20 permits are full for nearly the whole resolve
and the link carries 15.3 MB/s against main's 13.5 (pair 1), so the resolve sits on the 10.8 s floor above.
Peaks inside the spread both arms show; no memory change claimed. All 13 assertj locks (both
arms, every run) byte-identical.

Two more projects, alternated pairs, locks byte-identical within each (4 of 4):

| project | main build | after build | main resolve | after resolve |
|---|---|---|---|---|
| commons-lang (one member: nothing to overlap; 132 MB at 14.8 MB/s) | 16.73, 14.88 | 14.31, 14.94 | 10.87, 8.88 | 8.35, 8.93 |
| gson (five members) | 13.30, 11.99 | 12.28, 10.72 | 8.44, 7.16 | 7.43, 5.87 |

commons-lang: no regression (and no change to expect). gson: about 1 s less in both pairs.

**Tests.** `MemberSolvesTest`: each answer is taken in order as soon as it and those before it are
in (the first while a later solve still waits on it), and a taker that throws cancels the solves
still running. `ResolutionsTest.a_resolves_diagnostics_sections_and_progress_follow_member_order`:
a missing member, members the frozen lock does not cover and solved members say their
diagnostics, sections and progress in member order. `LockOrchestratorParallelMembersTest` (the
same lock from one slot and four) unchanged.

**What is left, and why.** The bytes, not the order of work: a cold assertj build fetches 172 MB,
and the Java-only jk fetched them in `jk import`, not in its build (14.3–15.1 s on the quiet box;
not re-run here). Ways the product could hide them, filed as tickets: start a member's compile when
its own classpath is in, not after the whole resolve (assertj-core needs none of the Kotlin
compiler's 60 MB); the background resolve after `jk import` written up under `resolve-costs` (JK-R6WBR). On a
faster link the solver's walk over a package's candidates (each candidate's parent and BOM chain
fetched only when the solver reaches it: jaxb-core's eight above) becomes the critical path:
filed too (JK-EQM0P). Not measured: spring-petclinic (one member), mockito (its import runs its own Gradle,
137 s, and its scoreboard build is mockito-core alone).

## Branch `early-compile`: what a cold assertj build's first compile waits for (2026-12-04, JK-R6WBR)

The harness and machine of `member-solves` above (`TestRealProjects/assertj`,
`JK_E2E_SCOREBOARD_UNTIL=build`, the Go jk alone, a fresh private home each run, `JK_PHASES` on,
the workstation inside the heavy lock). Main `f9c86e01` plus two opt-in trace lines this branch
keeps: jkd's `plan.inputs` (each planned action's member, kind, upstream actions and the base names
of its package files) and `action.run` (each action's run, check excluded). For one run, a
measurement-only patch (not committed) also marked each scope graph a member's solve finishes
(`ScopeSolves`: main, test, processor) and its materialize phase.

| run (start load) | build | `deps/resolve` ends | assertj-core: main graph solved | its answer (test graph) | its compile starts, wall | peak |
|---|---|---|---|---|---|---|
| 1 (0.5) | 18.09 | 10.52 | — | 10.51 | 10.66, 7.10 | 810 |
| 2 (1.7) | 19.21 | 10.79 | — | 10.78 | 10.91, 7.93 | 824 |
| 3 (1.9) | 18.88 | 11.28 | 0.33 | 11.23 | 11.42, 7.10 | 793 |
| 4 (2.2) | 22.06 | 14.73 | 0.34 | 14.68 | 14.86, 6.84 | 824 |

Seconds from the build job's start; peak MiB. All four locks byte-identical.

**What the build compiles.** `build -S` plans 50 actions; three take package files: assertj-core's
compile (7 jars, 9.9 MB), assertj-guava's (12.1 MB, after assertj-core's compile) and the Kotlin
member's main compile (1.9 MB). None needs the Kotlin compiler (its member has no main Kotlin), and
the other 47 are POMs, jars and empty compiles. The critical chain is assertj-core's compile
(6.8–7.9 s), which starts 0.13–0.15 s after the resolve answers: the rest of the build.

**When its own inputs are in.** assertj-core's member answer is the resolve's last, every run: its
solve's test graph (hibernate-core 12 MB, Spring, the jaxb candidate walk) shares the link with the
Kotlin compiler's 60 MB and the Spring Boot member's 50 MB, and ends with them. Taken a member at a
time (the ticket's first option: hand jkd a member's packages when its answer is taken), the
simulation from the trace (each action started when its own files, its member's answer and its
upstream actions were in, durations as measured) gives 17.93 against 18.08 s and 19.08 against
19.20 s: **about 0.15 s on the table**. Ordering downloads by need wins nothing alone either: the
build still waits for the whole answer.

At the scope graph it is different. assertj-core's main graph, exactly its compile classpath (7
modules: byte-buddy, hamcrest and the JUnit API jars), is decided at 0.33–0.34 s, and `ScopeSolves`
never re-decides it (later graphs are seeded with it, `putIfAbsent`). Six of the seven jars are in by
2.1–2.4 s; hamcrest-3.0 (126 KB) comes in the member's last download wave at 9.7–10.5 s. A compile
started on the main graph at about 1.5–2.5 s (its jars first) would end at about 9–10.5 s, under the
resolve; the build would then be the resolve plus about 0.7 s (assertj-guava's compile, jars):
**about 6.5–7 s on the table** (18–22 → 11–15.5 s), not measured, an estimate from these traces.

**Not built: the change it takes is larger than the brief allows** (a protocol and plan-shape change
of over a thousand lines), so the design went to the ticket (JK-R6WBR) and nothing of it is here. In
short: the pack host announces a member's compile inputs (a `pack/event` under the resolve's
token) once its main graph is decided and those jars are digested first (only when the member
declares no processors, whose graph follows the test graph); jkd plans that member's compile
actions early (`plan/actions` for one member, never through the plan cache) and runs them on the
job's scheduler and context with their events withheld, filling the action cache under the same
keys; the real plan's check of the same key waits for that run and hits, reported as run in this
job. A resolve failure cancels the early runs and fails as today; frozen, offline, adopting and
update resolves never run early; plan-cache keys and action keys do not change (an early action
whose key differs from the final plan's is a miss, never a wrong hit).

## Branch `format-check`: the first `jk format --check` and its findings against the Java-only jk (2026-12-05, JK-Z6882)

The workstation (24 cores, 30 GiB), other workers running beside it; every timed run under the
heavy lock, the 1-minute load beside each. `TestRuntimeHostsOldJk` / `TestRuntimeHostsJkd` with
`JK_RTB_UNTIL=format JK_RTB_SKIP_TESTS=1` (cold build, no-op, body edit, ABI edit, then `format
--check` twice) on `packs/java/jvm` (6,592 formattable files), `JK_PHASES` on, main `e4f622f6`.
The old jk's arm failed at setup on main (the tree since the cutover has no native-image switch and
no `clients/intellij` to edit out); it now logs an edit with nothing to change.

**Findings: the same.** On every run both systems report the same files, by kind:

| kind | Java-only jk | jkd | which is right |
|---|---|---|---|
| a file the formatter would change (`Hashing.java`: the bench's own ABI-edit method) | `! unformatted: <file>` | error `java:format`, "not formatted (jk format rewrites it)" | both |
| a file the formatter fails on (`MiniJsonTest.java`, a raw U+2028 in a string literal: javac takes it, google-java-format's lexer does not) | `error <file>: …unclosed string literal` | error `java:format`, the same message | both (the tree's file, JK-RBJN7) |
| summary | `1 error` (it counts only failures once one fails) | `checked 6592 files: 1 not formatted, 6590 clean, 1 failed`, 2 errors | jkd's count |

Both exit 1. A run that copied this branch's two unformatted Java edits listed them too, on both
sides. Wave D's "39 diagnostics against 1 error" was the pre-cutover tree's 37 unformatted fixture
files plus the error under the old jk's summary, which hides drift once a file fails.

**Where jkd's first run went** (step events and `JK_PHASES`): one 14.0 s worker step, of which
100 serial requests to Maven Central took 6.6 s (94 `.sha1` reads, one jar). The bench seeded the
formatters' jars into the Maven repository only, which jk treats as copies it never verified: each is
adopted after reading the checksum Central publishes, one at a time. The next run, 2 minutes later,
sent the same 100 requests in 0.9 s and took 8.6 s. The old jk's arm had the tools in its own store
from earlier use.

| main, bench as it was | Java-only jk | jkd |
|---|---|---|
| first `format --check` | 9.7 s, 110 CPU-s, 3,538 MiB (load 5.7) | 14.2 s (load 4.9), 8.6 s (load 6.1); 93–95 CPU-s, 2,190 MiB |
| again | 0.2 s | 0.4, 0.3 s |

**The bench, made fair.** jkd's arm now stores the tools as the old jk's store holds them: one
`format --check` over the `langmixed` fixture (Java and Kotlin, the tree's styles: the same jars)
in the same home, then the daemon stopped, so the measured sequence still starts cold
(`JK_RTB_FORMAT_TOOLS=m2` keeps the old seeding). Three alternated pairs, main's pack:

| pair (load) | Java-only jk: first; CPU; peak | jkd main: first; CPU; peak | again, old / jkd |
|---|---|---|---|
| 1 (4.8 / 7.0) | 9.4 s; 112 s; 4,566 MiB | 8.3 s; 94 s; 2,239 MiB | 0.22 / 0.3 s |
| 2 (6.1 / 5.6) | 8.9 s; 112 s; 3,666 MiB | 8.2 s; 94 s; 2,246 MiB | 0.21 / 0.3 s |
| 3 (7.5 / 5.7) | 9.0 s; 108 s; 4,004 MiB | 8.7 s; 102 s; 1,890 MiB | 0.25 / 0.3 s |

jkd's first run wins by 0.3–1.1 s, about 10 CPU-s and half the peak (one pack host where the old jk
runs a formatter JVM beside its engine and compiler). Its second run loses 0.05–0.1 s: it hashes
every file to find it settled, where the old engine stats them against an mtime/size index
(JK-GMNBG).

**Still fetching at run time: fixed.** jkd's measured first run still read 34 `.sha1` files: every
tool jar the warm-up had just confirmed. `MavenRepo` keeps the checksum that confirmed a copy in that
copy's memo, but an unvouched copy (from the Maven repository) got its memo only after the checksum
was offered to it, so it was dropped and the next process asked Central again (only the process
after that was free). The memo is now written first (`MavenRepo.confirmedOnce`;
`MavenRepoM2LookupTest.a_confirmed_m2_copy_keeps_its_checksum_for_the_next_process`, which fails
without it: 1 of 19). Every resolve that adopts a jar from `~/.m2` (tools, compilers, a lock solve)
gains it in its second process on the same store: after a host's idle-out or a daemon restart. Alternated
pairs, jkd only (main's pack against this branch's):

| pair (load) | main: first; requests in the step | branch: first; requests in the step |
|---|---|---|
| 1 (2.9 / 4.4) | 8.4 s (step 8.13 s); 34 (0.36 s) | 7.6 s (step 7.37 s); 0 |
| 2 (5.6 / 7.8) | 8.2 s (7.97 s); 34 (0.33 s) | 7.8 s (7.60 s); 0 |
| 3 (9.1 / 9.6) | 8.6 s (8.36 s); 34 (0.34 s) | 7.4 s (7.18 s); 0 |

0.4–1.2 s less in every pair; the requests themselves were 0.33–0.36 s, and confirming a jar also
hashes it, so the rest is not attributed and may be partly noise. Again: 0.3–0.4 s on both.

**The two systems on this branch** (the gate's batch, the Java edits formatted, two alternated
pairs; jkd's measured runs sent no request):

| pair (load) | Java-only jk: first; CPU; peak; again | jkd `format-check`: first; CPU; peak; again |
|---|---|---|
| 1 (5.8 / 6.9) | 8.7 s; 110 s; 4,560 MiB; 0.22 s | 7.6 s; 94 s; 2,264 MiB; 0.3 s |
| 2 (5.7 / 6.4) | 8.7 s; 112 s; 4,348 MiB; 0.22 s | 7.6 s; 92 s; 2,124 MiB; 0.3 s |

**The first `format --check` wins by 1.1 s**, 18 CPU-s and about 2.2 GiB of peak, with the same
findings; the second still loses about 0.1 s (JK-GMNBG). Not covered: a home whose tools are in
neither store (both systems download them on a first run; jkd's confirmations of `~/.m2` copies are
serial, JK-RTDDQ), and Windows and macOS.

The gate on this branch: `scripts/ci/checks.sh` passes; `go test -timeout 40m ./e2e ./packs/java/...`
passes (e2e 407 s, packs/java 412 s, load 4–26); `jk guard` over `packs/java/jvm` clean, and two
builds leave the tree as it was. `TestSelfHostJavaTree`, two runs under the lock: cold 36.9 / 37.3
s, tree peak 2,111 / 2,055 MiB, jkd 82 / 72 MiB; no-op 0.112 / 0.116 s; body edit 0.56 / 0.45 s; ABI
edit 11.3 / 10.5 s; after the host's idle-out 0.09 / 0.11 s and 1.33 / 1.61 s (load 9.0 and 9–14,
against the last recorded 37.0, 0.111, 0.39–0.41, 10.3, 1.35 s at 3.8–5.5: level within this
machine's spread; a self-host build's jars are lock-pinned, which the fix does not touch).

## Branch `wide-rename`: the wide rename on main was a refusal; fixed, and where its time goes (2026-12-05, JK-9A06T)

Workstation (24 CPUs, 30 GiB, other workers running beside; every run under the heavy lock), the
1-minute load beside each. `TestJavaRenameOldJk` (`JK_E2E_RENAMEBENCH=old`) and
`TestJavaRenameOnTree` (`JK_E2E_RENAMEBENCH=1`) on jk's tree (`packs/java/jvm`): cold `build -S`,
then the MCP `rename` of `Hashing.sha256Hex(Path)` → `sha256HexOf` with `check=false`, then the
private `Hashing.fileHex(MessageDigest, Path)` → `digestFileHex`, then `build -S`. Alternated:
old, main, branch twice; then branch, old.

**Main refused the wide rename** ("1 file that may use Hashing.sha256Hex(Path) has no exact facts
for its content (server/guard/src/guard/java/.../HouseRules.java)") after 33.6–35.5 s, in all three
runs, and the bench still passed: it logged `error true` and timed the refusal. Since 277ba5b8
(2026-11-29) the graph service lists a file outside every source root of its member (a guard
source) as no build compiles it and no longer as uncompiled, and the refactorings' `builtMembers`
looked only at the uncompiled list, so such a file that spells the name counted as a compiled file
that lost its facts. It now also asks `Graph.NoBuild`: the file is matched by name, as a candidate
(`HouseRules` calls the `String` overload, so here it is not even that). Shared by rename, delete,
move and pull-up; `TestBuiltMembersLeavesOutFilesNoBuildCompiles` fails without it. The bench now
fails on a refused rename. `TestJavaRenameOldJk` failed at its setup on the cut tree (no native
image or IntelliJ plugin to switch off); it logs that now, as `TestRuntimeHostsOldJk` does.

| run (load) | Java-only jk | jkd main | jkd `wide-rename` |
|---|---|---|---|
| 1 (7.1 / 8.2 / 11.1) | 38.5 s, 265 CPU-s, 6,085 MiB; `build -S` after fails | refused after 33.8 s | 51.2 s, 415 CPU-s, 3,046 MiB, proven; `build -S` after passes |
| 2 (5.9 / 8.3 / 10.2) | 38.0 s, 301 CPU-s, 6,887 MiB; fails | refused after 33.6 s | 48.2 s, 385 CPU-s, 3,250 MiB, proven; passes |
| 3 (6.6 / — / 14.3) | 33.6 s, 251 CPU-s, 6,164 MiB; fails | — | 49.6 s, 421 CPU-s, 3,416 MiB, proven; passes |
| private `fileHex` | 20.9–21.5 s, 4.3–5.0 GiB, 2 files (it also edits `jk-guards.toml`) | 1.3–2.1 s | 1.3–1.5 s, 1 file, proven |

The edits: 161 files, 355 lines on jkd (1 declaration, 364 uses, now including `EngineTestSupport`'s
fixture); 162 files, 359 lines on the old jk, whose tree then fails to compile.

**Where jkd's 48–51 s go** (jkd's log and `JK_PHASES`, four runs including one under JFR):

| step | wall |
|---|---|
| build-first: the tests of the 16 members whose test sources spell the names | 26.8–31.0 s |
| the graph's refresh after it (40 reports, 3,090 lines: apply 1.2 s, link 3.5 s; no file changed) | 5.0–5.2 s |
| plan and edits | 0.1–0.2 s |
| check build of the 21-member scope (incremental) and its refresh, the proof | 14.0–15.1 s + 0.8 s |

Up to its edits jkd takes 32–36 s, at or under the old jk's 34–38 s (which also compiles the
tests to bind them, and stops there). The build-first's critical path is planning (2.0 s), five
fixture compiles in dependency order (host, core, client-io, io, engine: 7.5 s), then
`server/engine:compile-test`, 1,236 files, 20.4–21.3 s alone. JFR of that thread: attribution 41 %,
Error Prone 19 %, Lombok 14 %, the facts listener 8 %, the rest under 7 %: javac's own work, which the
old jk does too. **The remaining 10–16 s is the check build the old jk never runs** (it leaves the
tree uncompilable) and the 5 s refresh: not fixed here. The refresh is the graph service's (JK-7AGYB,
not touched: another branch was changing it); the comparison is filed as JK-0JB87. The 35 s target
is not met. Memory: jkd's tree peak 3.0–3.4 GiB against 6.1–6.9 GiB.

## Branch `test-exact`: the background test compile starts during the first index (2026-12-05, JK-5DT3Z)

The ticket's loss (2026-11-29): after `jk build -S` the test sources become exact about 55 s after
the first graph question on jk's tree, while the Java-only jk's first answer (36.9 s) is exact with
them. Measured again first on `main` (e4f622f6), the workstation (24 CPUs, 30 GiB), other workers'
non-heavy jobs beside it (1-minute load 6–10), every run under the heavy and self-host locks.

**Before, on `main`** (`TestJavaTestsExactCost`, `JK_E2E_TESTSEXACT_ALONE=1`, three runs, load
6.2–7.3): cold `build -S` passed in each (tree peak 1,993–2,305 MiB); first question 8.5 / 8.7 /
8.7 s; the answer exact and complete 48 / 49 / 49 s after it (the old 9 s refresh gap after the
compile is gone: exact ~1 s after the last build). **The Java-only jk** (`TestGraphCreation`,
`JK_E2E_GRAPHCREATE_ONLY=old`, its harness's tree edit fixed: `clients/cli` holds no
`enabled = "always"` and `clients/intellij` left the workspace, so nothing to undo; one run, load
5.9–6.6): cold `build -S` 86.3 s, which compiles the tests; first question 35.9 s, its answer
covering them (431 uses in tests); tree peak 6,605 MiB. So the loss stands as the ticket frames it
(48 s against 36 s, from the build's end), and is the other way round from a cold start: jkd's
build and exact graph 36–39 + 48 s against the old jk's 86 + 36 s. The old jk pays inside its
build what jkd pays after the question.

**Where the 48 s goes** (jkd's log and `JK_PHASES`, run 1; seconds from the question):

| | wall |
|---|---|
| first index (the answer): reports 1.3, link 3.9 | 0 → 8.3 |
| idle wait, then the build of the question's 16 members (plan 0.6) | 9.5 → 41.5 |
| idle wait, then the build of the rest (48 members, 4.4 s) | 42.5 → 47 |
| the graph reads the last reports | → 48 |

The 16-member build compiles their prerequisites' tests too (`-m` selects the dependency
closure): 62.7 s of javac actions (`server/engine`'s tests alone 19.4 s: 207k lines, 1.6× its
main sources' cost per line) over the two actions the background compile runs at once, so its
wall is its work over two (31.4 s); ordering wins nothing (the scheduler already runs the longest
chain first, both actions stay busy to the end). The rest is 6.9 s of actions. **The question's
members first cannot make its answer exact sooner**: its coverage counts every file of the
language without exact facts that could hold a use (`graph/query.scopedCoverage`), so the answer
stayed "mixed" until the last of the other 32 members' 18 files compiled (logged at each change,
`TestJavaTestsExactCost` now prints them). That is sound (a Java or Kotlin file can call a method
without spelling its name: try-with-resources' `close`, for-each's `iterator`, Kotlin's property and
operator calls). So the lever was the start: the compile waited out the 8.3 s first index and a
1 s idle wait before it, and split its work in two builds with a second wait between them.

**The change** (`internal/graphsvc`, `internal/front/testcompile.go`): a question's first index
calls back (`graphsvc.WithUncompiled`) once it has read the fact reports, before it parses or
links, with the built members whose code files no report covers and that are under a source root
(`earlyUncompiled`), and the background compile starts then, beside the index, in one build. The
view the index makes adopts it (its files, and members only the view knows, such as members no
build planned, built after it) or, naming no file, cancels it. The first answer's note is the
same "jkd started compiling …" line. Tests: `TestFirstIndexNamesUncompiledEarly`,
`TestTestsCompileDuringTheFirstIndex`, `TestTestsCompileEarlyDropped` (both fail without the
callback wired).

**Alternated pairs** (base = `main` e4f622f6 in a second worktree with the same harness and the
same assembled pack; new = this branch; 1-minute load 6.6–10.3; "exact" from jkd's log: the first
index's start to the refresh holding the last build's reports, since the bench's loop stopped at
the end of the compile's note, a moment before that, in four runs; the loop now waits for exact):

| pair | everything exact: base / new | first answer: base / new | first index (link): base / new | tree peak (4 Hz): base / new |
|---|---|---|---|---|
| 3 | 50.2 / 39.5 s | 8.7 / 10.9 s | 8.42 (3.90) / 10.55 (5.13) s | 2,491 / 2,630 MiB |
| 4 | 49.0 / 39.9 s | 8.7 / 11.2 s | 8.35 (3.86) / 10.88 (5.26) s | 2,346 / 2,349 MiB |
| 5 | 48.6 / 39.7 s | 8.7 / 11.0 s | 8.39 (3.89) / 10.61 (5.17) s | 2,654 / 2,470 MiB |
| 6 | 48.3 / 39.7 s | 8.8 / 10.9 s | 8.51 (3.93) / 10.61 (5.19) s | 2,526 / 2,350 MiB |

Pairs 1–2 are not in it: their new arm was the branch's first version, which read the start from
the reports the plans declare, and under `-S` the Java pack plans no test compile, so declares no
report for it: it never started early (pair 1: exact 48.4 s, first answer 8.9 s, level with base;
pair 2 did not build). Base in them: 48.6 and 47.6 s, first answer 8.7 and 8.8 s.

- **Everything exact: 48.3–50.2 → 39.5–39.9 s after the question**, 8.6–10.3 s sooner in every
  pair; met: the ticket's 45 s.
- **A loss: the first answer 8.7–8.8 → 10.9–11.2 s** (+2.2 s, every pair). The compile takes CPU
  from the index beside it: the link 3.9 → 5.2 s, applying the reports 1.3 → 1.7 s. Not separated:
  how much is jkd's own share of the build (its plan, 1.1 s, and input hashing) against the pack
  host's javac and GC: JK-NCKGF.
- **Tree peak level**: 2,346–2,906 MiB base against 2,349–2,630 new; the peak is javac's in the
  host mid-compile (27 s into it), not where index and compile overlap (0.9–1.6 GiB then). Not met
  in either: the tree at or under a cold build's peak (1,875–2,481 MiB in these runs).
- **Not met: the question's members exact within 10 s.** Its answer is exact with the last file
  (above), and the largest member's test compile alone is 19 s: JK-HZ4AQ (whether an answer may
  grade narrower). The question-first build, still used after a later refresh, compiles its
  members' prerequisites' tests through `-m`'s closure: JK-D7NNS.

### The first answer's 2.2 s: the pack host's JIT beside the index (2026-12-05, JK-NCKGF)

Traced on the same workstation (Ryzen 9 7900X: 12 cores, 24 logical CPUs, 30 GiB; other workers'
non-heavy jobs beside it), every run under the heavy and self-host locks, `TestJavaTestsExactCost`
with `JK_E2E_TESTSEXACT_ALONE=1`, `JKD_CPU_PROFILE`, `JK_PHASES` and a 10 Hz per-thread CPU sampler
(`/proc/<pid>/task/*/stat`) over every process of the run. Base is `origin/main` (805f85da) with
this branch's bench harness; every arm ran the same assembled pack and tree. "Exact" is from jkd's
log: the first index's start to the end of the refresh that read the reports written after the last
build finished.

**The cause: CPU sharing on 12 cores, two thirds of it the pack host's JIT compiler threads.** In the
branch's first index (10.30 s; main's 8.29 in the pair) the pack host's JVM used 52.5 CPU-s, 5.1
cores: **32.8 its C1/C2 compiler threads**, 14.7 the two javac actions, 4.7 GC; in main's index it
used 0.3. The index's own CPU (jkd 20.9, was 15.5 CPU-s; its parse helper 24.1, was 22.8) rose for
the same work while its wall rose 1.24×, and every phase slowed alike (stream 3.1 → 3.6 s, reports
1.29 → 1.71, link 3.81 → 4.99): its threads ran on cores shared (SMT, caches) with the JVM's. Ruled
out with numbers:
- **one JVM shared by index and compile**: the index is Go only (jkd, and its parse helper
  process); it makes no pack-host call (the JVM did 0.3 CPU-s in main's index).
- **jkd's planning on the index's path**: the early build's jkd-side frames (pack, pipeline) took
  about 0.5 CPU-s of the index's 10 s profile, on other goroutines; the index waits on no lock of
  the build's. Planning alone beside the index (below, "held") cost it 0.06–0.31 s.
- **reports or files read twice**: the first index read 48 reports, 3,332 lines, once in both arms;
  report decoding 5.5 against 4.7 CPU-s and CAS writes (open + rename) 1.24 against 1.18 in
  comparable profile windows, i.e. the same work.
- **disk**: as above, the index's syscalls are the same; the tree and stores are in page cache.
- **control**: five busy-loop processes beside main's index (no JVM) took it 8.4 → 9.6 s, the first
  answer to 9.9 s; one javac action beside the index instead of two, 9.5 s and 9.8 s (the JIT does
  not shrink with the actions).

The JIT is not the early compile's alone: in the whole test compile the JVM averaged 5.0 cores
(178 CPU-s in 35.7 s: 89.8 JIT, 61.6 javac, 13 GC), and in the cold `build -S` 145.8 of its
248 CPU-s were C1/C2 threads (the pack's worker JVMs set no `CICompilerCount`).

**The alternatives measured** (first answer, the first index, exact; seconds):

| arm | runs | first answer | first index | exact |
|---|---|---|---|---|
| main | 16 | 8.4–8.8 | 8.22–8.56 | 46.5–48.9 |
| early, 2 actions beside the index (the branch before) | 2 (+4 pairs above) | 10.7–10.8 (10.9–11.2) | 10.30–10.38 | 39.5–41.6 |
| early, 1 action beside it | 1 | 9.8 | 9.54 | (62.2: one action throughout) |
| planned beside the index, actions held until it answered | 7 | 8.7–8.9 | 8.35–8.59 | 44.3–47.2 |
| submitted when the view returned | 6 | 8.7–8.8 | 8.33–8.45 | 44.2–47.1 |
| **submitted when the question's request ended (kept)** | 4 | 8.6–9.0 | 8.32–8.77 | 44.9–46.5 |

Held (job suspended at once, resumed when the view returned) took the JVM to 0.6 cores during the
index, but the plan beside it still cost the index 0.15 s on average (8.50 against main's 8.35); submitted
when the view returned, the plan overlapped the answer's query (0.35–0.40 s after the index in every
run, main 0.14–0.36). The compile's wall from its start is the same held (35.7 s) as beside the index
(36.5 s), so the 3–7 s of exact time the compile beside the index gained over the kept arm is what it
overlapped with the index, at 1.2–2.2 s of first answer. **A compile on a separate host was not measured**: a fresh
JVM would pay its whole JIT warm-up (the cold build's 4 cores of C1/C2) beside the index.

**The change kept** (`internal/front/testcompile.go`, `graph.go`): the first index still asks for
the compile once it has read the reports (one build, every member the view names, no idle wait),
but its build is submitted only when the question's request ends (`releaseAfter`: the rpc runtime
cancels the request's context once the handler has its result; at most 2 s), for that workspace
only. Tests: `TestTestsCompileEarlyWaitsForTheAnswer`, `TestTestsCompileEarlyReleasedByTheView`
(each fails without the change), `TestTestsCompileDuringTheFirstIndex` (one build of the members the
view names).

**Alternated pairs, main against the kept change** (load 5.3–13.3; every run's cold build and
question passed):

| pair | first answer: main / new | first index: main / new | exact: main / new | tree peak: main / new |
|---|---|---|---|---|
| g1 | 8.7 / 8.7 s | 8.43 / 8.39 s | 48.2 / 44.9 s | 2,280 / 2,315 MiB |
| g2 | 8.7 / 9.0 s | 8.56 / 8.77 s | 48.1 / 45.9 s | 2,519 / 2,532 MiB |
| g3 | 8.6 / 8.6 s | 8.31 / 8.32 s | 47.8 / 46.5 s | 2,385 / 2,965 MiB |
| g4 | 8.5 / 8.6 s | 8.34 / 8.34 s | 47.2 / 45.1 s | 3,024 / 2,734 MiB |

- **The first answer is level with main** (8.6–8.7 against 8.5–8.7 in three pairs; in g2 the index
  itself was 0.21 s slower with nothing of the build beside it, a noisy run); the time from the
  index's end to the answer, 0.23–0.31 s, is main's (0.14–0.29).
- **Everything exact 44.9–46.5 s, was 47.2–48.2: 1.3–3.3 s sooner, not the 8–10 s** the compile
  beside the index gave. The ticket's 45 s is met in two pairs of four.
- Tree peak: 2,315–2,965 against 2,280–3,024 MiB, level (javac's mid-compile peak in both).
- Not met: test sources exact "about 40 s" with the first answer kept. That needs the compile beside
  the index at less CPU: the pack host's JIT (half of every compile's CPU in a warm host) is the
  lever, a ticket of its own.

## Branch `early-build`: a member's main compiles run while the resolve downloads (2026-12-05, JK-R6WBR)

The design of `early-compile` above, built (`docs/design/early.md`): the Java pack fetches and
checksums a member's main rows when its main graph is decided and sends `pack/event` `early`; jkd
plans that member's compile actions alone and runs them on the job's scheduler while the resolve goes
on, and the schedule takes each over under its own action key. Both arms are this branch's binary
and pack; the before arm is `JK_EARLY=0` (jkd asks for nothing early: main's path).

**Harness.** `TestRealProjects/<project>`, `JK_E2E_SCOREBOARD_UNTIL=build`, the Go jk alone, a fresh
private home and empty stores each run, `JK_PHASES` on, the workstation (24 CPUs, shared), each run
inside the heavy lock started below a one-minute load of 4 (except where the table says), pairs
alternated (off-on, on-off, ...) three minutes apart. **Central answered 429** on the first cold run
(6 refusals; its 34 requests are the ones the pack sends Central besides Google's mirror) and again
on the first run after a 30-minute pause (4 refusals, the before arm), so every measured run below
sent Central nothing: `JK_E2E_SCOREBOARD_M2_SETTINGS` gave the Go jk a `settings.xml` whose mirror of
`central` is Google's copy (`maven-central.storage-download.googleapis.com`), the same in both arms,
0 rate-limited requests in every run. Those resolves are slower than the mixed ones above (assertj's
16–20 s against 11–15 s: about 3,050 requests against 2,070), so compare these walls with each other,
not with the sections above.

**assertj**, seconds from the build job's start (assertj-core's compile is the build's longest action):

| pair (order) | off: build / resolve ends / core compile starts+runs | on: build / resolve ends / core compile starts+runs | peak MiB off → on | start loads |
|---|---|---|---|---|
| 1 (off, on) | 25.96 / 16.14 / 16.27+7.19 | 17.89 / 17.72 / 1.43+7.35 | 831 → 774 | 0.29, 2.23 |
| 2 (on, off) | 23.63 / 15.88 / 16.01+7.23 | 16.31 / 16.05 / 1.86+7.52 | 953 → 1,207 | 0.34, 0.43 |
| 3 (off, on) | 27.00 / 19.21 / 19.38+7.28 | 16.68 / 16.41 / 1.36+7.40 | 919 → 852 | 0.15, 0.11 |
| 4 (on, off) | 28.12 / 20.51 / 20.64+7.15 | 16.47 / 16.21 / 1.26+7.52 | 816 → 1,022 | 0.13, 0.20 |

**Build 23.63–28.12 → 16.31–17.89 s (medians 26.48 → 16.58 s), faster in all four pairs**; with
early runs the build ends 0.17–0.27 s after the resolve answers (off: 7.6–9.8 s after). assertj-core's
compile starts at 1.26–1.86 s, its jars fetched and verified first, runs 7.35–7.52 s (off 7.15–7.28 s:
it shares the link and cores with the resolve) and is taken over with the 12 other members' early
compiles (13 of 13 in every run, reported `succeeded` with their own walls, none `cached`). All eight
locks byte-identical (sha256 `0a26a62e0587…`, the smoke run's and the mirror check's too).

**Memory: a loss.** The tree's peak is the one `jk-java` JVM (the pack host, which also compiles) in
every run; with early runs the compile's heap overlaps the resolve's: peak median 875 → 937 MiB, two
pairs higher (+254, +206), two lower (−57, −67), the highest 1,207 MiB against 953. The early runs
hold the job's memory leases as any compile does; the JVM's own heap growth is what rose.

**hoplite** (Kotlin; `jkBuild` `-m hoplite-core,hoplite-yaml,hoplite-json,hoplite-toml`): its
`hoplite-core` Kotlin compile and javac run early, eight actions taken over.

| pair (order) | off: build / resolve ends | on: build / resolve ends / hoplite-core Kotlin compile starts+runs | peak MiB off → on | start loads |
|---|---|---|---|---|
| 1 (off, on) | 33.04 / 23.61 | 16.83 / 13.36 / 7.23+8.45 | 1,245 → 1,192 | 2.15, 2.17 |
| 2 (on, off) | 32.12 / 22.51 | 18.11 / 18.04 / 5.69+8.30 | 1,201 → 1,190 | 1.40, 3.54 |

Build 32.1–33.0 → 16.8–18.1 s, but part of that is the resolve, which the early path does not change
and which ran 4.5–10 s faster in the two early runs (the mirror's speed; the early arm sends the same
requests). What early runs own is the tail after the resolve: **9.4–9.6 s off, 0.07–3.5 s on** (pair 1's
Kotlin compile, which waits for the Kotlin compiler's 60 MB, ended 3.5 s after the resolve). Locks
identical (`07ba11d57bfa…`); peak level.

**gson** (five members; every one declares Error Prone as a processor, so none runs early: the cost
of the path when it finds nothing to do):

| pair (order) | off: build / resolve ends / after it | on: build / resolve ends / after it | peak MiB off → on | start loads |
|---|---|---|---|---|
| 1 (off, on) | 20.14 / 15.22 / 4.92 | 16.56 / 11.73 / 4.83 | 763 → 784 | 3.72, 5.44 |
| 2 (on, off) | 19.89 / 15.02 / 4.87 | 26.35 / 21.17 / 5.18 | 661 → 770 | 1.22, 3.31 |

The builds differ by their resolves (the mirror); the time after the resolve is level (4.87–4.92
against 4.83–5.18 s). Locks identical (`a76c0efcc2e1…`).

**Four CPUs: no gain shown, possibly a loss.** assertj under `taskset -c 0-3` (the JVMs see 4
processors; those cores are shared with the other workers' processes, so these runs are noisier than
the rest), the same harness:

| pair (order) | off: build / resolve ends | on: build / resolve ends / core compile starts+runs | peak MiB off → on | start loads |
|---|---|---|---|---|
| 1 (off, on) | 49.68 / 41.52 | 49.02 / 48.82 / 12.85+7.88 | 723 → 631 | 3.31, 3.13 |
| 2 (on, off) | 28.19 / 19.94 | 32.56 / 32.37 / 3.63+7.34 | 709 → 687 | 3.83, 3.48 |

On four CPUs the resolve itself is CPU-bound (19.9–48.8 s against 16–20.5 s on 24), and an early
compile takes its cores: with early runs the build still ends 0.2 s after the resolve, but the
resolve ends later, and the pairs read −0.7 s and +4.4 s. The spread of the resolve alone (19.9 to
41.5 s off) is wider than either difference, so two pairs settle nothing; a quiet four-core machine
is the measurement to make (filed). Locks identical.

**Warm and no-op: unchanged.** Every warm build resolves frozen, so jkd asks for nothing early (its
only cost there is one `Early` value per job and a map lookup per action, `has`). The self-host tree
is a jk workspace read from its own lock (frozen too), `TestSelfHostJavaTree`, one run each arm
(off at load 3.5, on at 3.7): cold 37.05 → 36.28 s (tree peak 1,929 → 2,103 MiB, inside the 1,946–2,265
of the seven pairs above), warm no-op 0.108 → 0.103 s, settled no-op 0.089 → 0.090 s, body edit 0.461
→ 0.407 s, ABI edit 10.38 → 10.57 s, after idle 1.35 → 1.39 s (no-op 0.092 both): level, and no worse
than the last recorded.

**Verification** (the workstation, each stage under the heavy lock): the pack assembled; the pinned
jk's guard over `packs/java/jvm` clean (54 checks; `EarlyResolutions` carries its scoped value, an
allow entry of G132 says why); `LockMainDecidedTest`, `ResolutionsTest`, `PlannerTest` pass;
`scripts/ci/checks.sh` rc 0 (no pwsh that starts: `install.ps1`, untouched, not parsed);
`go test ./e2e ./packs/java/...` ok (402 s, 408 s); two `jk build`s of the tree (OK, then up to date) leave `git status` clean (a private build home whose path is 7 characters longer fails `UnixSocketPathsTest`'s 102-character socket budget: an environment limit, the home moved); `internal/pack` early tests also under `-race`
and `-count=3`; `TestSelfHostJavaTree` passed in both arms.

### `early-build`, second round: against origin/main, few CPUs, the review's fixes (2026-12-05, JK-R6WBR)

**Harness.** As above (`TestRealProjects/assertj`, `JK_E2E_SCOREBOARD_UNTIL=build`, the Go jk alone,
a fresh private home and empty stores each run, Google's Central mirror for **both** arms through
`JK_E2E_SCOREBOARD_M2_SETTINGS`, `JK_PHASES` on), each arm's prebuilt e2e binary and its own
assembled pack, the workstation (Ryzen 9 7900X, 12 cores / 24 CPUs), every run under the heavy lock,
every run checked `ok`, exit 0. Loads are the 1-minute average at the build's start.

**Against origin/main** (`2696ad4a`, no early runs at all; not the off switch), all 24 CPUs:

| pair (order) | origin/main: build s / peak MiB / load | branch: build s / peak MiB / load / early compiles taken over |
|---|---|---|
| 1 (main, branch) | 24.00 / 790 / 8.75 | 14.86 / 897 / 4.83 / 13 of 13 |
| 2 (branch, main) | 24.27 / 1,025 / 1.89 | 17.52 / 862 / 2.38 / 13 of 13 |
| 3 (main, branch) | 21.99 / 994 / 0.97 | 14.52 / 893 / 1.12 / 13 of 13 |

**Build 21.99–24.27 → 14.52–17.52 s (medians 24.00 → 14.86 s), faster in all three pairs.**

**Few CPUs.** The branch alone, `JK_EARLY=0` against early runs on, under `taskset` on distinct
physical cores of the second CCD (8–11, 6–11, 4–11, 10–11, 11), so jkd and every JVM see that many
CPUs; loads 0.82–3.10:

| CPUs | pair 1 (off → on) s | pair 2 (on ← off) s | gain s | peak MiB off → on | loads |
|---|---|---|---|---|---|
| 1 | 46.70 → 35.44 | 33.46 ← 45.49 | 11.3, 12.0 | 632, 626 → 568, 659 | 1.33–2.04 |
| 2 | 30.05 → 22.24 | 17.89 ← 30.66 | 7.8, 12.8 | 632, 663 → 691, 716 | 2.29–3.10 |
| 4 | 26.65 → 15.02 | 18.55 ← 24.97 | 11.6, 6.4 | 653, 772 → 646, 752 | 1.24–1.64 |
| 6 | 24.28 → 16.24 | 19.41 ← 25.66 | 8.0, 6.3 | 962, 662 → 628, 704 | 1.02–1.50 |
| 8 | 25.34 → 15.40 | 16.76 ← 30.81 | 9.9, 14.0 | 827, 751 → 933, 905 | 0.82–1.45 |

Early runs gain at every count, one CPU included: assertj's resolve waits on the link, and the
early compile uses the CPU it leaves idle. The first round's four-CPU pairs (−0.7 and +4.4 s) were
taken at loads of 3–4 on shared cores; they did not reproduce. So **nothing holds early runs back
by CPU count** (`pipeline.runsEarly`); a machine whose resolve is itself CPU-bound (a fast link and
a slow CPU, the Windows mini PC) is not measured (JK-NAKRG).

**Pack-host peak.** The tree's peak is the one `java` process (the pack host) in every run, so the
peak column is the host's. At 24 CPUs against origin/main: 790–1,025 MiB (median 994) without early
runs, 862–897 (median 893) with them. Under `taskset`: off median 663 MiB, on median 698, the on
run higher in 6 of the 10 pairs; the first round read 875 → 937. The spread between runs of one
arm is up to 300 MiB, so the rise is not resolved, but the few-CPU measurements point the same
way: **counted as a loss of about 35–60 MiB of pack-host peak with early runs on few CPUs**
(JK-781AK); not removed this round.

**The review's fixes, each with a test that fails without it** (`internal/pack/early_test.go`
unless named): a panic binding, planning, starting or running a member early drops that member's
early run, logged, no process ended, no lock held, no waiter left
(`TestAPanicOnAnEarlyGoroutineDropsThatMembersEarlyRun`, `TestABinderThatAlwaysPanicsFailsThePlan`);
a run that saw its input move is never taken over (`TestAnEarlyRunThatSawItsInputMoveIsNotTakenOver`);
reads beyond the key are valued again by `readsWith` at take-over
(`TestAnEarlyRunWhoseReadsMovedIsNotTakenOver`; the Java pack's compiles report none, only test and
guard runs do); the early runs' workers are trimmed when the job is done with them or the plan
fails (`TestEarlyRunsWorkersAreTrimmedWhenTheJobIsDone`); a verb no early kind names asks nothing
(`TestNoEarlyResolutionsForAVerbNoEarlyKindNames`); the join names what it waits for
(`TestUnfinishedNamesWhatTheJoinWaitsFor`). Against the real Java pack, hermetic
(`e2e.TestJavaEarlyCompiles`, 4.6 s): two members' compiles taken over with equal keys, an edit
between compiled again, `--offline` / `jk lock` / `format` / `audit` ask nothing, declared
processors, variants and jk's intellij plugin keep a member out, and a resolve failing after an
early compile reports what `JK_EARLY=0` reports; under `JK_EARLY=0` its four early cases fail.

The gate on this round's tip: `scripts/ci/checks.sh` passes; `go test -count=1 -timeout 40m ./e2e
./packs/java/...` passes (e2e 387 s, packs/java 406 s, load 10–14); `jk guard` over `packs/java/jvm`
clean (it laid `Planner.COMPILE_VERBS` out one verb a line, committed), and two builds (1 min 45 s,
then up to date) leave `git status` empty, from a build home at a short path (`UnixSocketPathsTest`'s
102-character budget fails under a longer one, and a symlinked one fails the provenance tests that
compare real paths: environment, not code). `TestSelfHostJavaTree` at load 9.8: cold 35.9 s (tree
peak 2,259 MiB), no-op 0.117 s, settled 0.100 s, body edit 0.437 s, ABI edit 10.89 s, after idle
1.40 s, against the last recorded 36.3–37.3, 0.103–0.116, 0.40–0.56, 10.3–11.3, 1.33–1.61 s: level.

## Branch `jit-cpu`: the pack host's JIT compiled Error Prone again in every compile (2026-12-05, JK-PG2VW)

The ticket's finding (2026-11-29, branch `test-exact`): the pack host's C1/C2 compiler threads are
about half of every compile's CPU, even in a warm host, and the worker JVMs set no
`CICompilerCount`. Measured first on `main` (c9f59711), the workstation (Ryzen 9 7900X: 12 cores, 24
logical CPUs, 30 GiB, Temurin 25.0.4.1), other workers' non-heavy jobs beside it (1-minute load
3.8–13.5), every run under the heavy lock; the runtime-host sampler now also sums the CPU of each
JVM's threads by name (`C1/C2 CompilerThre` as JIT, `GC Thread`/`G1 *`/`VM Thread` as GC+VM).

**Before, on `main`** (`TestRuntimeHostsJkd`, `JK_RTB_UNTIL=tests`; `TestJavaTestsExactCost`,
`JK_E2E_TESTSEXACT_ALONE=1`): cold build 35.9 s, 246 CPU-s of which **147.4 JIT**; warm ABI edit
10.4 s, 54 CPU-s, **28.0 JIT**; the background test compile after the first question 184 host
CPU-s, **92.4 JIT**, exact 48.6 s after it, first answer 8.7 s. The loss stands as the ticket says.

**Where it went** (a JFR recording of the host over the same sequence, `jdk.Compilation` at 0 ms
and `jdk.ClassLoadingStatistics`): 181,099 compilations of 29,726 methods; in the warm ABI edit
25,212 of its 27,384 compilations were of methods compiled before (NullAway's `AccessPath.equals`
400 times, Guava's collections ~270 times each), and the host **loaded 251,000 classes and unloaded
240,000** in one life. The methods were the processor path's (Error Prone, NullAway, their Guava and
checker dataflow, Lombok), loaded by `URLClassLoader`s. The pack already pools processor loaders
(`ProcessorLoaders`, one per compile in flight, four idle per path), but javac builds its own
loader for the processor path in every task (JDK 25 `JavacProcessingEnvironment.initProcessorLoader`,
whether or not the processors were installed with `setProcessors`), loads its `-Xplugin` plugins
through it, Error Prone among them and NullAway through Error Prone, and closes it when the task
ends: those classes were new in every compile, and the JIT compiled them again each time. HotSpot
starts 12 compiler threads on 24 CPUs (4 on 8 to 12).

**The change** (`plugins/java-compiler`, the compile layer every in-process javac goes through, the
pack host's and the Java-only engine's workers alike):
- `SharedProcessorPath`: the file manager javac is handed answers `getClassLoader(ANNOTATION_PROCESSOR_PATH)`
  with a view of the pooled loader (a loader that defines nothing, so javac's close at the end of
  the task does not close the pooled one), when javac's `-processorpath` is the pooled path (not
  when the module's options name their own processor path, a processor module path, or
  `-XDaccessInternalAPI`). Each task still makes its own plugin instance.
  `ZincJavaCompilerPluginTest.a_plugin_class_outlives_its_compile_on_the_same_processor_path` (a
  plugin compiled in the test, counting its inits in a static field: `[1, 1]` without the change,
  `[1, 2]` with it).
- The build-end trim (`ZincJavaCompiler.trimResident`, nothing in flight) closes each path's idle
  loaders but the latest (`ProcessorLoaders.retireIdleButLatest`): they now hold Error Prone too;
  the 25 s settle still closes the last. `ZincProcessorLoaderCacheTest.a_trim_keeps_the_latest_idle_loader_of_a_path_and_closes_the_others`
  (fails without it).
- `-XX:CICompilerCount=4` on the host (`pack.json`, `PackHostMain.javacArgv`), as jk's engine ran;
  pinned in `PackWorkerMainTest` and `TestJavaHostGivesHeapBack` (`jcmd VM.flags`).

**The JIT settings measured** on top of the loader change (`JK_PACK_HOST_JVM_ARGS`, the same
assembled pack, two rounds alternated, load 4.5–8.0; cold / ABI edit wall, their CPU-s and JIT
CPU-s; exact after the first question):

| arm | cold build | ABI edit | exact |
|---|---|---|---|
| HotSpot's 12 threads | 32.2 / 32.8 s; 199 / 203 (JIT 115 / 119) | 8.5 / 7.9 s; 54 / 42 (JIT 31 / 21) | 39.0 / 40.4 s |
| `CICompilerCount=6` | 31.1 / 30.6 s; 161 / 160 (JIT 81 / 82) | 8.4 / 8.2 s; 45 / 44 (JIT 23 / 23) | 38.4 / 38.2 s |
| **`CICompilerCount=4`** | 31.6 / 31.5 s; 150 / 150 (JIT 72 / 69) | 7.4 / 7.7 s; 33 / 31 (JIT 14 / 9) | 37.1 / 38.5 s |

Not measured: tiered settings (`TieredStopAtLevel`, thresholds), and a CDS/AOT cache of the host's
classes (it would cover the host's own classes, not the processor path's, which are loaded per
loader; the cold host's warm-up is a first build's, once per host life).

**Alternated pairs, `main` against the branch** (base = `main`'s pack, final = this branch's, the
same harness and tree; load 5.2–13.3; every cold build, edit and question passed; the whole test
suite fails the same 14 members in both arms on `main` today, JK-AZ9ZS, so its row times a failing
suite):

| pair | cold build | warm no-op | body edit | ABI edit | test suite (failing) |
|---|---|---|---|---|---|
| r1 | 36.6 → 31.6 s; 245 → 153 CPU-s | 0.1 / 0.1 s | 0.4 → 0.2 s | 10.5 → 8.2 s; 50 → 33 | 39.8 → 36.3 s; 553 → 467 |
| r2 | 36.1 → 31.1 s; 245 → 148 | 0.1 / 0.1 s | 0.4 → 0.3 s | 10.5 → 8.3 s; 48 → 34 | 40.2 → 35.4 s; 556 → 448 |
| r3 | 35.6 → 31.1 s; 240 → 146 | 0.1 / 0.1 s | 0.4 → 0.2 s | 10.5 → 8.5 s; 49 → 34 | 38.7 → 37.4 s; 548 → 446 |

JIT CPU-s in those rows: cold 143–147 → 69–70, ABI edit 23–25 → 12–13, test suite 277–288 →
206–219. Tree peaks (4 Hz): cold 2,047 / 2,117 / 2,050 → 1,954 / 2,109 / 1,941 MiB; ABI edit 1,434 /
1,431 / 1,585 → 1,390 / 1,353 / 1,554; test suite 4,208 / 4,103 / 4,233 → 3,928 / 4,137 / 3,748.

| pair | first answer | everything exact | host CPU-s (JIT) in the test compile | tree peak |
|---|---|---|---|---|
| r1 | 8.7 → 8.9 s | 46.6 → 38.6 s | 197 (100) → 106 (33) | 2,523 → 2,236 MiB |
| r2 | 8.7 → 8.7 s | 49.0 → 38.6 s | 192 (99) → 110 (39) | 3,164 → 2,560 MiB |
| r3 | 8.6 → 8.6 s | 45.9 → 38.7 s | 183 (92) → 109 (39) | 2,807 → 2,282 MiB |

- **Cold build 35.6–36.6 → 31.1–31.6 s** and 38 % less CPU; ABI edit 10.5 → 8.2–8.5 s; body edit
  0.4 → 0.2–0.3 s; no-op level. Outside the noise in every pair.
- **Test sources exact 45.9–49.0 → 38.6–38.7 s after the first question**, with the first answer
  level (8.6–8.9 against 8.6–8.7; the 8.9 a slower index, nothing beside it): JK-5DT3Z's 45 s met in
  every pair, and its "about 40 s" reached without overlapping the index.
- Memory: every peak above level or lower. The warm no-op's tree sample, taken the second the cold
  build ends, was higher in two pairs (1,298 / 1,505 / 1,662 → 1,716 / 1,513 / 1,884 MiB). Probed at
  rest instead (`JK_RTB_REST=1`: the tree's RSS and the host's `jcmd VM.metaspace` 2 s, 35 s and
  65 s after the cold build; three pairs alternated, load 1–3), the host held less at every point:
  616 / 619 / 624 → 543 / 503 / 585 MiB at +2 s, 420 / 404 / 417 → 374 / 394 / 403 at +35 s, 417 /
  402 / 414 → 364 / 378 / 395 at +65 s. Metaspace committed is higher until the 25 s settle closes
  the last idle loader (77–83 → 126–148 MB at +2 s) and level after it (66–67 → 66–68 MB). Which
  of the two samples is the truth for the no-op row is not settled; the probe's is the closer look.

**The background test compile beside the first index, re-measured** (JK-5DT3Z's arm that was not
kept: a scratch build of `main` whose early compile is submitted during the index, not committed;
`TestJavaTestsExactCost`, base and final packs alternated, load 4.6–8.4):

| pair | first answer | exact |
|---|---|---|
| r1 | 11.1 → 10.4 s | 38.6 → 32.9 s |
| r2 | 11.1 → 10.5 s | 40.8 → 31.2 s |

(and with the loader change and 4 threads, three earlier pairs: 10.9 / 12.0 / 10.9 → 10.9 / 11.0 /
10.5 s, exact 31.2–33.1 s.) **Not free**: beside the index the first answer is still 10.4–11.0 s
against the kept arm's 8.6–8.9, 1.5–2.4 s slower; what is left is the two javac actions and their
GC on the cores the index uses (the ticket's control: one javac action beside the index cost it
1.2 s). The kept design stays: compiled after the answer, exact at 38.6–38.7 s.

**On 6 CPUs** (`taskset -c 0-5` over the whole test, where HotSpot starts 3 compiler threads and
the change sets 4; two pairs alternated, load 0.9–5.2):

| pair | cold build | warm no-op | body edit | ABI edit |
|---|---|---|---|---|
| t1 | 34.9 → 32.7 s; 146 → 135 CPU-s (JIT 63.5 → 65.2) | 0.1 / 0.1 s | 0.4 → 0.2 s | 9.6 → 8.3 s; 31 → 28 |
| t2 | 34.5 → 31.8 s; 142 → 132 (JIT 63.4 → 65.4) | 0.1 / 0.1 s | 0.4 → 0.2 s | 9.9 → 7.8 s; 33 → 24 |

Faster in every row, but the JIT's CPU is level there: three threads could not keep up before
(much of the plugins' code ran interpreted or at C1), and the fourth spends what the loader change
saves. Tree peaks: cold 1,215 / 1,328 → 1,335 / 1,303 MiB (t1 +120 MiB, t2 −25), ABI edit 1,067 /
1,109 → 1,296 / 1,274: **higher in both pairs**, by 165–230 MiB. On a small machine the host keeps
the latest loader's Error Prone and its compiled code between edits; whether that is the loader or
the heap's timing is not separated (one sample per row).

**Two scoreboard projects** (warm stores, `jk build` and `jk test`, base and final alternated, two
pairs, load 4–6):

| project | build | build peak | test | test peak |
|---|---|---|---|---|
| commons-text | 2.3 / 2.4 → 2.1 / 2.1 s | 427 / 426 → 380 / 374 MiB | 13.3 / 12.2 → 12.6 / 12.7 s (1,832 pass) | 3,304 / 2,840 → 2,808 / 3,274 MiB |
| assertj | 8.1 / 8.2 → 7.8 / 7.9 s | 940 / 800 → 768 / 739 MiB | 34.8 / 35.2 → 34.3 / 35.4 s (20,504 pass) | 3,709 / 3,041 → 3,984 / 3,117 MiB |

Builds faster and smaller; tests within the noise, commons-text's test peak mixed. assertj's test peak is higher in both pairs
(+275 and +76 MiB), within its spread between runs but counted here as a possible loss. The
Java-only jk was not re-measured: its workers go through the same compile layer and get the loader
change, not the thread count.


## Branch `graph-mem`: what holds jkd's bytes with a graph, and mapped pages held to a budget (2026-12-05, JK-GAK9C)

**Harness.** jk's Java tree (`packs/java/jvm`), `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`
(the cold build, the first graph question, the 130 s idle window in which the background test
compile and its 3,000-line refresh run, the edits) and `TestJavaTestsExactCost` with
`JK_E2E_TESTSEXACT_ALONE=1` (the first question, then one every 2 s until the answer is exact: the
background test compile's reports arriving), each arm its own worktree and assembled pack, run
back to back under the heavy lock on the workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB), every run
checked `PASS`. Beside the tests' own 4 Hz tree sampler, jkd's process alone (the parse helper, a
child `jkd`, apart) at 5 Hz from `/proc/<pid>/status` (RSS / anon / file pages) and at 2 Hz from
`/proc/<pid>/smaps` by mapping; heap profiles at each new high (`JKD_HEAP_PEAKS`); for the cause, a
temporary build logging anon and each graph file's resident pages at every step of a refresh,
write, warm-up and freeze (not kept). The Java-only jk has no graph service: no other arm.

**Main reproduces the loss** (`addfdaf0`, loads 1–11): jkd's own peak 275–291 MiB around the first
question and 380–410 MiB while the tests turn exact (the ticket's 251–275 were the test sampler's
first-question figure; that sampler gives 240–284 here). By mapping, at the tests-exact peaks:
anon 190–234 MiB, the mapped snapshot 66–128, the frozen linker 35–47, the delta 6–17, the binary
24. The parse helper (its own process) 474–528 MiB.

**Where the bytes were.**
- *Mapped pages no pass let go*: a refresh that applied 70–1,500 report lines faulted in 33–47 MiB
  of the frozen linker (its string lookups while facts are put) and its link 72–115 MiB of the
  snapshot (the overlay looks up the base's edges of every file changed since the base: thousands
  of test files), and they stayed until the 15 s quiet drop; every question was 2 s apart.
- *Heap headroom*: report refreshes run at the default GOGC: applying one report of 384 lines grew
  anon 60–70 MiB (heap objects +25–40 MiB over a ~80 MiB live set: the reports' JSON decoding,
  `Linker.Put`). In 20 s of that phase jkd allocated 5.3 GB: 1.4 GB in three synchronous base
  rebuilds (`compactOnDisk`, the 4.2–4.8 s refreshes), 1.1 GB decoding report lines, 0.45 GB
  building overlays.
- *The first index's end*: ~120 MiB live (the linker's string table 44 MB, its id index 11,
  fragments decoded in flight 14–30: 96 at once on 24 CPUs) and up to ~200 MiB of heap objects
  while the base is built on disk and the linker frozen: anon 178–239 MiB for 1–2 s, 410 once.

**The change**: a trimmer in `internal/graph` holds the file-backed resident set within 24 MiB
(`graph.MappedBudget`) of what it is with every graph mapping let go; graphsvc nudges it (a
question, a refresh, a write, a warm-up), it checks every 10 ms for 2 s after, backs off to 1 s,
stops when nothing is mapped; Linux only (`/proc/self/statm`). A sequential read faults 200 MiB of
cached pages in about 1 ms, so the trimmer bounds what lingers, not a burst: single samples of
100–129 MiB of snapshot pages remain (a new base's warm-up, run twice: JK-E9CMA).

| pair | `TestSelfHostJavaTree` jkd peak, 5 Hz: RSS (anon, file) | first answer | `TestJavaTestsExactCost` jkd peak, 5 Hz | refreshes' wall (8 unless said) | exact after |
|---|---|---|---|---|---|
| 1 main / branch (loads 7.3, 4.7) | 275 (185, 90) / 268 (190, 78) | 8.72 / 8.60 s | 389 (234, 154) / **308** (199, 108) | 19.9 / 19.9 (9) s | 50 / 49 s |
| 2 (3.9, 7.2) | 288 (194, 94) / 275 (155, 119) | 8.61 / 8.56 s | 383 (194, 189) / **335** (223, 112) | 19.5 / 19.4 s | 46 / 47 s |
| 3 (5.8, 4.6) | 282 (161, 120) / 268 (242, 26) | 8.58 / 8.63 s | 410 (221, 189) / **344** (223, 121) | 17.5 (10) / 19.2 s | 49 / 46 s |

**The tests-exact phase −45 to −81 MiB in all three pairs** (mapped pages at the peak 154–189 →
108–121); the first question's and idle window's peak −7 to −14 MiB (anon-bound, within the
spread of a single pair). Level: the first answer, the time to exact, each refresh's report apply
and link (overlay links 0.60–1.18 against 0.67–1.31 s, base rebuilds 3.62–5.02 against
3.88–4.45 s), the edits (body 1.32–1.43 / 1.34–1.38 s, ABI 12.7–13.3 / 12.7–13.2 s, jkd 158–200 /
135–161 MiB). **The target is not met**: jkd stays over 200 MiB at the first index's end (anon
178–242) and through the tests-exact phase (anon 199–223 plus bursts).

**Tried, not kept.**
- Report refreshes at the exact pass's GOGC (25), with the trimmer, three pairs, then each half
  alone, two runs each: GOGC alone cut that phase's anon peak 209–217 → 160–165 MiB but the apply
  took 25–40 % longer (442 lines 0.21 → 0.26–0.30 s) and the refreshes 20.5–20.6 s against
  18.8–19.9; the trimmer alone left them at 19.4–20.5 (the base's spread). A slower refresh row
  for memory is the owner's call: JK-B5FPE.
- A 150 MiB soft memory limit over the index and report work (`IndexMemoryLimit`): first answer
  8.8 → 14.0–14.6 s, peak still 248 MiB (the live set is above it).

Left: the linker's live set at the first index's end (JK-0ZJM5); base rebuilds on the answer's
path while reports arrive (JK-DX2AP); a base warmed twice (JK-E9CMA); a byte budget across
workspaces (this ticket's third item, not started); macOS and Windows (the trimmer does not run
there; the passes' own drops remain).

## Branch `linker-live`: what kept jkd's heap high at a first index's end (2026-12-05, JK-0ZJM5)

**Harness.** As `graph-mem`'s: jk's Java tree, `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`
and `TestJavaTestsExactCost` with `JK_E2E_TESTSEXACT_ALONE=1`, main (`e3983f4d`) and the branch each
in its own worktree with the same assembled pack (no Java touched), run back to back under the
heavy lock on the workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB), nine alternated pairs (the middle
pair of each three branch first), every run checked `PASS`. jkd's own process (the parse helper, a
child `jkd`, apart) at 5 Hz from `/proc/<pid>/status`; the first question's window is 12 s before
jkd's `graph: indexed` to 8 s after; the tests-exact figures are the whole run. For the cause, heap
profiles at each new high (`JKD_HEAP_PEAKS`) and a temporary build logging anon, the live heap, the
heap goal, free and released heap, GC cycles, GC and assist CPU and bytes allocated at each step of
the refresh, the base build, the write, the freeze, the warm-up and each memory return (not kept;
switched between main's and the branch's behaviour by an environment variable for an A/B on one
binary). No other arm: the Java-only jk has no graph service.

**Main reproduces the loss** (loads 0.7–8.9 at the runs' starts): jkd's own peak 263–289 MiB around the first question,
anon 226–243 and over 200 MiB for 4.4–5.4 s; while the tests turn exact 306–350 MiB, anon 227–247,
over 200 MiB for 25.6–28.0 s. The first answer 8.56–8.66 s (8.91 and 9.49 once each, a slow link and
a slow report read).

**Where the bytes were.**
- *After the freeze* (anon 237–241 MiB for ~2 s, the highest): a freeze writes the linker's tables
  and maps them, so its heap tables are garbage (live 115 → 56 MB), but nothing collected until the
  debounced free 2 s later. The index's and the write's GOGC 25 had ended, so the goal stood at
  2 × 115 = 232 MB, and what ran next (the answer, the background test compile the index held back)
  grew the heap to it; the timer's `FreeOSMemory` then took anon 241 → 108.
- *Through the reports and the link* (anon 171–195 for ~5 s): a live set of 105–124 MB at GOGC 25.
  The linker's string table 44 MB (465,694 strings; of the 31 MB of string bytes 17.8 are 226,330
  local symbols, `local <n> <path>`, 8.2 Java symbols: JK-QDA3Y), its indices 11–15 MB, and 13.6 MB of
  cached fragments' string tables nothing used: `Fragment.UnmarshalBinary` decodes all of a
  fragment's strings into one string, and the linker's entry per file kept its digest, kind and
  order, views of it, so each whole table lived as long as the linker.
- *The allocation rate*: the index allocates 5.6 GB, 2.9 GB of it in the reports' 1.3 s, at GOGC 25:
  150–180 collections there (JK-4ZCXW). Checking symbols was 0.58 GB of it: `Fragment.Validate` and
  `UnmarshalJSON` parsed every symbol into a `Symbol` they dropped (13 allocations a Java symbol).

**The changes.** (1) A freeze collects at once, on another goroutine (`TestFreezeCollectsAtOnce`).
(2) A linker with a loader copies the strings it keeps from a fragment (`TestLinkerKeepsNoFragmentTable`).
(3) Checking a symbol allocates nothing, a package field or escaped name without a literal space or
backtick is a substring for `ParseSymbol` too, and `Validate` checks each symbol of a fragment once
in a pooled set it clears (`TestCheckSymbol`, `TestValidateAllocatesNothing`; over the tree's 6,655
syntactic fragments, 3.0 M symbol fields: 118 → 74 ms, 89 MB → 0).

(2) alone cost speed: 13–22 MB less live at GOGC 25 is a smaller heap goal, and the same 5.6 GB ran
through 266–270 collections instead of 225–227 (GC CPU 3.9–4.0 → 4.4–4.7 s, assists 0.18–0.23 →
0.30–0.33 s, the A/B on one binary): the first answer 0.22–0.31 s slower in pairs 1–3. (3) took
that back; its first form (pairs 4–6, `cebac831`) checked every repeat of a symbol without the set
(235 ms on the linker's goroutine) and left the fragment stream 0.07–0.12 s slower.

| pair (tip) | loads main / branch | first answer | `TestSelfHostJavaTree` jkd peak, 5 Hz: RSS (anon, file) | max anon | over 200 MiB | index: reports / link | `TestJavaTestsExactCost` jkd peak | max anon | over 200 MiB | first question, exact after |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 (fd8b1f9a) | 4.69, 1.00 | 8.61 / 8.85 s | 264 (237, 26) / 267 (162, 104) | 237 / **162** | 4.4 / 0.4 s | 1.27/3.85 / 1.44/3.92 s | 312 (197, 114) / 292 (178, 113) | 247 / **186** | 26.6 / 10.6 s | 8.5/8.7 s, 40/38 s |
| 2 | 1.10, 3.95 | 8.59 / 8.81 s | 284 (183, 101) / 228 (146, 81) | 237 / **168** | 5.0 / 0.4 s | 1.28/3.83 / 1.33/3.94 s | 318 (206, 111) / 278 (168, 109) | 227 / **190** | 25.6 / 11.4 s | 8.6/8.6 s, 39/39 s |
| 3 | 4.55, 0.72 | 8.56 / 8.87 s | 263 (171, 91) / 224 (143, 80) | 226 / **167** | 4.4 / 0.4 s | 1.29/3.83 / 1.32/4.07 s | 306 (195, 111) / 271 (166, 105) | 235 / **187** | 25.6 / 14.2 s | 8.6/8.7 s, 39/39 s |
| 4 (cebac831) | 1.64, 0.84 | 9.49 / 8.66 s | 289 (181, 107) / 271 (163, 107) | 243 / **163** | 5.2 / 0.6 s | 1.72/3.93 / 1.27/3.86 s | 313 (201, 111) / 296 (207, 88) | 237 / **207** | 27.8 / 11.6 s | 8.6/8.7 s, 39/38 s |
| 5 | 0.90, 4.22 | 8.62 / 8.66 s | 265 (238, 27) / 264 (162, 101) | 238 / **162** | 4.8 / 0.4 s | 1.28/3.89 / 1.25/3.84 s | 320 (204, 115) / 289 (178, 110) | 245 / **200** | 26.0 / 16.8 s | 8.6/8.6 s, 38/39 s |
| 6 | 4.46, 0.87 | 8.60 / 8.73 s | 283 (179, 103) / 262 (160, 101) | 234 / **160** | 5.2 / 0.6 s | 1.30/3.84 / 1.27/3.84 s | 322 (223, 99) / 298 (175, 123) | 241 / **190** | 27.6 / 19.0 s | 8.6/8.7 s, 40/39 s |
| 7 (930749f7) | 8.85, 1.06 | 8.66 / 8.48 s | 277 (190, 87) / 231 (162, 69) | 237 / **164** | 5.0 / 0.2 s | 1.27/3.91 / 1.17/3.81 s | 322 (234, 87) / 271 (167, 104) | 237 / **195** | 26.4 / 14.4 s | 8.6/8.4 s, 41/39 s |
| 8 | 1.27, 4.84 | 8.91 / 8.50 s | 288 (182, 106) / 233 (148, 85) | 235 / **170** | 5.4 / 0.6 s | 1.33/4.10 / 1.17/3.85 s | 307 (186, 121) / 300 (189, 111) | 239 / **190** | 28.0 / 13.0 s | 8.6/8.4 s, 39/38 s |
| 9 | 4.83, 0.66 | 8.64 / 8.77 s | 286 (183, 102) / 266 (163, 103) | 234 / **171** | 4.6 / 0.6 s | 1.30/3.86 / 1.15/4.19 s | 350 (236, 113) / 305 (189, 115) | 236 / **189** | 25.6 / 12.6 s | 8.6/8.4 s, 39/39 s |

(Peaks: RSS (anon, file) MiB; index: jkd's `applyReports` / `link` walls. Pairs 1–3 are changes 1–2,
pairs 4–6 add 3 without the pooled set, pairs 7–9 are the branch's tip.)

**On the tip (pairs 7–9)**: the first question's window, max anon 234–237 → **164–171 MiB** and over
200 MiB 4.6–5.4 → **0.2–0.6 s** in all three; jkd's peak 277–288 → 231–266, the rest single samples
of 69–103 MiB of file pages while the new base is warmed (twice: JK-E9CMA). While the tests turn
exact, max anon 236–239 → **189–195**, over 200 MiB 25.6–28.0 → 12.6–14.4 s, peak 307–350 → 271–305.
Level: the first answer 8.64/8.66/8.91 against 8.48/8.50/8.77 s (two pairs faster, one 0.13 s
slower with the branch's slowest link of six, 4.19 s: within the noise), the reports' application
1.27–1.33 → 1.15–1.17 s in all three, the tests-exact first question 8.6 → 8.4 s and exact after
39–41 / 38–39 s. Over all nine pairs: the 3,153-line refresh 5.28–5.49 / 5.27–5.58 s (medians 5.38 /
5.41), the edits' refreshes 0.27–0.35 s both, the body edit 1.28–1.60 / 1.28–1.33 s, the ABI edit
10.96–15.29 / 10.71–11.89 s. The parse helper (its own process, no change runs in it) peaked at
466–487 / 479–515 MiB in pairs 1–3, inside `graph-mem`'s 474–528.

**The target is not met**: jkd's own RSS is still over 200 MiB for 0.2–0.6 s at the index's end
(anon at most 171, plus the warm-up's file pages) and for 12.6–14.4 s while the tests turn exact (anon
up to 189–195 plus file pages: report refreshes at the default GOGC, the owner's call in JK-B5FPE;
synchronous base rebuilds, JK-DX2AP). Left: local symbols in the string table (JK-QDA3Y), the
reports' allocation rate (JK-4ZCXW), the double warm-up (JK-E9CMA). Not tried: a soft memory limit
(rejected on `graph-mem`), GOGC (JK-B5FPE).

## Branch `warm-once`: a new base was warmed twice, and scanned a third time by the first question (2026-12-05, JK-E9CMA)

**Harness.** As `linker-live`'s: jk's Java tree, `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`,
main (`ff1dedda`) and the branch each in its own worktree with the same assembled pack (no Java
touched), back to back under the heavy lock on the workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB),
every run checked `PASS`, loads 0.6–1.8 at the runs' starts. jkd's own process (the parse helper
apart) at 5 Hz from `/proc/<pid>/status`; the first question's window is 12 s before `graph: indexed`
to 8 s after, the rebuild window the same around the idle window's 3,154-line refresh. For the cause,
a temporary build (not kept) logging each warm-up, scan, write, mapping, `AdoptBase` and freeze, and
an in-process 1 ms `/proc/self/statm` sampler labelled with the phases running (the on-disk build's
segments and union merge, the warm-up scan, the snapshot's write and mapping, the freeze, the
answer). No other arm: the Java-only jk has no graph service.

**Main reproduces the loss** (runs main1–5): around the first question jkd peaks at 225–286 MiB (anon
146–165 at the peak, max anon 162–172), over 200 MiB for 0.4–0.8 s; at the idle window's base rebuild
217–261 MiB with 91–128 MiB of file pages. The first answer 8.38–8.56 s.

**Why a base was warmed more than once**, from the 1 ms probe:
- At the first index's end the graph `refresh` installs is already the mapped base the linker built
  on disk (`compactOnDisk`), and `warmLater` scans it (`query.Warm`: every code file's edges and the
  strings they name, 6,792 files, 160–200 ms).
- The first question (`code usages`) asks for the same index 0.13 s later, while that scan runs:
  `Graph.Memo` let two first callers both compute, so it scanned the file a second time beside it
  (117–139 MiB of file pages while both ran).
- `adoptSnapshot` then maps the snapshot just written and makes it stand in for the graph
  (`mapped.StandIn(g)`), whose memo started empty: a third scan, 75–96 MiB of file pages for 0.2 s.
  The idle window's rebuild did the first and the third (two scans).

Each scan holds 75–96 MiB of mapped pages for its whole run (it lets them go every 512 files; 512
files' edges and their targets' strings are 50–70 MiB of the base). The largest spike is not a warm-up
but the union merge of the base's segments, before `graph: indexed`: 98–105 MiB at the index's end,
119–123 at the rebuild (JK-FRQKY).

**The change**: a mapped file standing in for a graph shares its memo (`Graph.StandIn`, same
contents), `Memo` computes a key once and a second caller waits for it, and the memoised code-file
index copies its paths so it pins none of the built graph's strings. Now each graph's contents is
scanned once; the stand-in's warm-up is a 40–90 µs memo hit and the first question waits for the
running scan. Tests: `TestOneWarmPerContents` (graphsvc: a first index, a one-file delta and a merged
wide change warm 1/2/3 times; main 2/3/5), `TestStandInSharesMemo`.

| 1 ms probe (main / branch; loads 0.4–0.9) | index end: scans, ms over 80 MiB of file pages | rebuild: scans, ms over 80 MiB |
|---|---|---|
| probe2 / probeb1 | 3, 570 / **1, 240** | 2, 510 / **1, 340** |
| probe3 / probeb3 | 3, 550 / **1, 260** | 2, 570 / **1, 320** |

| pair (ABBA) | loads main / branch | first answer | first question jkd peak, 5 Hz: RSS (anon, file) | max anon | over 200 MiB | rebuild window peak (file) | 3,154-line refresh wall / link | body / ABI edit |
|---|---|---|---|---|---|---|---|---|
| 1 | 0.89 / 0.68 | 8.56 / 8.26 s | 225 (146, 79) / 235 (151, 85) | 165 / 166 | 0.4 / 0.6 s | 255 (121) / **208 (87)** | 5.58/3.79 / 5.34/3.70 s | 1.30/11.82 / 1.40/10.91 s |
| 2 | 0.77 / 1.08 | 8.39 / 8.56 s | 267 (165, 102) / 224 (148, 76) | 165 / 168 | 0.4 / 0.4 s | 217 (91) / **194 (67)** | 5.25/3.64 / 5.25/3.62 s | 1.32/10.65 / 1.36/11.10 s |
| 3 | 0.80 / 1.08 | 8.38 / 8.37 s | 286 (148, 138) / 271 (163, 108) | 166 / 164 | 0.8 / 0.2 s | 261 (128) / **197 (69)** | 5.27/3.62 / 5.18/3.59 s | 1.49/10.75 / 1.29/10.93 s |

(Pairs: main3/branch1, main4/branch2, main5/branch3, run in the order main3, branch1, branch2, main4,
main5, branch3. Two more main runs, main1–2, at loads 0.7–0.9: first question 232–238, rebuild 255–258
with 121–124 of file pages.)

**The rebuild window, where only the scans changed, is lower in all three pairs** (217–261 → 194–208
MiB, file pages 91–128 → 67–87; 255–258 in the other two main runs). **The first question's 5 Hz peak is
within the sampler's noise** (225–286 / 224–271): at 5 Hz one sample lands in a 0.1–0.2 s spike or not,
and the union merge's spike, unchanged, sets it as often as a scan did; the 1 ms probe is the evidence
there (550–570 → 240–260 ms over 80 MiB). Level: the first answer (8.38–8.56 / 8.26–8.56 s), max anon
(162–172 / 164–168), the index's report apply and link (1.13–1.17/3.80–3.93 / 1.14–1.33/3.81–3.92 s),
the 3,154-line refresh (5.25–5.58 / 5.18–5.34 s), the edits' refreshes (0.27–0.34 s both), the body
and ABI edits.

**Tried, not kept**: a shared pacer in `internal/graph/resident.go` (`TrimResident` every 16 files of
the scan, every 1,024 items and every buffer written of the union merge and the delta merge). A unit
test held a lone scan within the budget (11.2 MiB at once with drops every 512 files, under 1 MiB
paced), but in jkd it did not bound either pass. Other readers fault the same mappings at the same
moments, so the scan's level stayed at 44–78 MiB. The union's spike stayed at 103–120: the stretch
that spikes calls neither tick nor write. And the scan took twice as long (168 → 346–404 ms), which
the first answer now waits on. Ticketed instead: the union merge's pages (JK-FRQKY), and writing the
code-file index with the base so no warm-up scans the mapping (JK-SB5S6).

**The target is not met**: jkd is still over 200 MiB at the first index's end for 0.2–0.6 s, anon
148–165 plus the union merge's 98–105 MiB of file pages and one scan's 75–96. Left: JK-FRQKY, JK-SB5S6,
and the rest of JK-GAK9C (JK-QDA3Y, JK-4ZCXW, JK-B5FPE, JK-DX2AP).


## Branch `jit-peaks`: the three possible memory losses of `jit-cpu` settled; tiered and AOT settings for the pack host (2026-12-05, JK-DC12K)

`jit-cpu` (above) left three samples higher on too few pairs: the 6-CPU ABI edit's tree peak
(+165–230 MiB), assertj's test peak (+76/+275 MiB), and the warm no-op's tree sample right after the
cold build. Measured again on `main` (de7afd87), the workstation (Ryzen 9 7900X, 24 logical CPUs,
30 GiB, Temurin 25.0.4.1), each run under the heavy lock with other workers' light jobs beside it
(1-minute loads in each table). **Before** is `main` with `jit-cpu`'s two pack commits (483283f7,
78014a2a) reverted: per-task plugin loading, no `CICompilerCount`. **After** is `main`'s pack. Both
packs are assembled from the same tree and run under the same harness and Go binaries
(`JK_E2E_PACKS`). The third arm is the installed Java-only jk (`TestRuntimeHostsOldJk`; the
scoreboard's pinned 0.60.0 for assertj). Arms ran in alternating order (before, after, old, then
reversed). Every run passed; every cold build, edit and suite exited 0.

**jk's tree, 24 CPUs** (`TestRuntimeHostsJkd`/`OldJk`, `JK_RTB_UNTIL=abi`, load 2.4–6.0):

| pair | cold build (CPU-s, JIT) | cold peak | warm no-op sample | ABI edit | ABI peak |
|---|---|---|---|---|---|
| r1 | 36.1 → 30.4 s (240 → 145, 143 → 69) | 2,087 → 1,881 MiB | 1,410 → 1,217 | 10.6 → 8.6 s | 1,243 → 1,276 |
| r2 | 37.2 → 30.5 s (262 → 150, 157 → 70) | 2,115 → 2,042 | 1,290 → 1,213 | 10.1 → 8.1 s | 1,393 → 1,659 |
| r3 | 37.2 → 30.6 s (254 → 146, 154 → 69) | 2,311 → 2,235 | 2,302 → 1,965 | 10.4 → 8.7 s | 1,558 → 1,417 |
| r4 | 36.5 → 30.9 s (247 → 151, 146 → 70) | 1,713 → 1,894 | 1,352 → 1,319 | 10.6 → 8.3 s | 1,466 → 1,446 |
| r5 | 35.8 → 31.4 s (235 → 150, 136 → 70) | 1,947 → 1,930 | 1,321 → 1,350 | 10.3 → 8.5 s | 1,379 → 1,379 |
| Java-only jk | 77.0–103.5 s (260–301) | 2,677–3,509 | 1,983–3,466 | 8.8–9.6 s | 2,652–3,375 |

**The warm no-op's sample is noise**: lower in four pairs, +29 in one (medians 1,352 → 1,319 MiB),
1,213–2,302 in both arms. It is the host as the cold build leaves it, before its trim and the 25 s
settle. The ABI peak at 24 CPUs is also mixed (higher in 2, lower in 2, level in 1).

**jk's tree, 6 CPUs** (`taskset -c 0-5` over the whole test, load 2.3–6.1; and three more pairs
with Native Memory Tracking on the host, load 4.6–7.4):

| pair | cold build | cold peak | warm no-op sample | ABI edit | ABI peak |
|---|---|---|---|---|---|
| r1 | 34.0 → 32.4 s | 1,220 → 1,264 MiB | 1,010 → 1,059 | 9.7 → 8.2 s | 1,120 → 1,237 |
| r2 | 34.2 → 31.8 s | 1,238 → 1,226 | 1,074 → 903 | 9.6 → 7.6 s | 1,148 → 1,270 |
| r3 | 34.9 → 34.6 s | 1,175 → 1,291 | 1,081 → 903 | 9.8 → 7.4 s | 1,078 → 1,222 |
| r4 | 34.7 → 31.8 s | 1,195 → 1,272 | 1,029 → 1,126 | 9.8 → 8.0 s | 1,095 → 1,258 |
| r5 | 34.1 → 32.1 s | 1,256 → 1,285 | 989 → 1,108 | 9.7 → 8.4 s | 1,237 → 1,112 |
| NMT 1–3 | 34.1–35.4 → 31.8–33.0 s | | | 9.9–10.1 → 7.8–8.0 s | 1,119 / 1,206 / 1,205 → 1,262 / 1,305 / 1,155 |
| Java-only jk | 82.7–123.0 s | 2,428–2,748 | 1,569–2,615 | 9.0–9.5 s | 2,104–2,607 |

**The 6-CPU ABI peak is a real loss, smaller than first read**: higher in 6 of 8 pairs, medians
1,134 → 1,247 MiB (+113), with the edit 1.3–2.4 s faster in every pair. The warm no-op sample is
noise here too. The cold peak is higher in 4 of 5 pairs (+29 to +116, one −12).

**Where it goes.** The host's NMT at the ABI edit's peak, before → after: committed heap
566 / 719 / 729 → 811 / 806 / 676 MiB, metaspace 103 / 61 / 103 → 126 / 122 / 122, code cache
88 / 82 / 97 → 114 / 94 / 105. A full GC 1.5 s after the cold build (`GC.class_histogram`, two
pairs, 6 CPUs, load 1–2) leaves a live heap of 50 / 66 → 67 / 62 MB, but metaspace holds
10,337 → 15,397 classes (56 → 87 MB used). The difference is three `URLClassLoader`s of
1,803–1,857 classes each, one per processor path of the tree. These are the pooled loaders that
`retireIdleButLatest` keeps at a build's end (Error Prone, NullAway and their Guava and dataflow,
`SharedProcessorPath`); the before arm keeps none (its pooled loaders hold 7 classes, javac loads the
plugins per task). They are what makes the next edit start with compiled plugin code. They are bounded
(one per path, `PROCESSOR_LOADER_CAP` paths) and go at the 25 s settle: at +35 s and +65 s after
the cold build the host's metaspace is 52 MB used in both arms. Host RSS there is
330 / 378 → 380 / 371 MiB (6 CPUs), and 437–466 MiB at 24 CPUs (tier table below). So the
loss is the held loaders' ~31 MB of class metadata and ~10–25 MB of their compiled code, plus G1's
sizing during the edit (committed heap −53 to +245 MiB at the peak; the live set is level), for an
edit that follows the last within 25 s. Not changed: dropping the loaders gives back the edit's
1.3–2.4 s, and every JVM peak stays below the Java-only jk's (JK-2C3G1).

**assertj** (`TestRealProjects/assertj`, `JK_E2E_SCOREBOARD_WARM=1`, `AFTER_TEST=0`, Google's
Central mirror through `JK_E2E_SCOREBOARD_M2_SETTINGS`, 24 CPUs, load 3.1–7.1 at the steps;
20,504 passed, 45 skipped, 0 failed in every jkd run):

| pair | build | build peak | test | test peak |
|---|---|---|---|---|
| r1 | 8.2 → 8.0 s | 923 → 711 MiB | 35.9 → 35.3 s | 3,399 → 2,830 MiB |
| r2 | 8.3 → 8.0 s | 1,023 → 995 | 35.2 → 35.1 s | 3,021 → 3,254 |
| r3 | 8.2 → 8.0 s | 861 → 746 | 35.4 → 34.7 s | 3,649 → 2,959 |
| r4 | 8.1 → 8.1 s | 838 → 738 | 34.9 → 36.1 s | 3,259 → 2,853 |
| Java-only jk 0.60.0 | 9.0 / 9.0 s | 1,463 / 1,804 | 29.9 / 29.9 s (17,655 / 17,644 passed, 67 / 78 failed) | 3,797 / 3,049 |

**assertj's test peak is noise**: lower in three pairs, +233 in one; 3,021–3,649 → 2,830–3,254
MiB. Builds are smaller in all four pairs. The Java-only jk's test row is not like for like: it
fails 67–78 cases and runs about 2,850 fewer.

**Tiered compilation and an AOT cache for the host** (`JK_PACK_HOST_JVM_ARGS` over `main`'s pack,
24 CPUs, `JK_RTB_REST=1`, four rounds of four arms in alternating order, load 0.9–2.3; "rest" is the
tree 65 s after the cold build):

| arm | cold build (CPU-s, JIT) | ABI edit | ABI peak | rest |
|---|---|---|---|---|
| `main` (tiered, 4 threads) | 30.1–31.0 s (144–155, 68–73) | 8.5–8.9 s | 1,187–1,626 MiB | 437 / 450 / 457 / 466 MiB |
| `-XX:TieredStopAtLevel=1` (C1 only) | 41.5–42.5 s (102–104, 9–11) | 11.3–11.8 s | 738–953 | 332–355 |
| `-XX:-TieredCompilation` (C2 only) | 35.8–36.5 s (146–149, 58–60) | 9.8–10.9 s | 1,152–1,258 | 359–376 |
| `-XX:AOTCache` (149 MB, one `-XX:AOTCacheOutput` run of the same sequence) | 28.4–29.0 s (127–139, 55–59) | 8.6–8.7 s | 1,273–1,331 | 455 / 471 / 478 / 487 |

C1 only and C2 only lose 5–12 s of cold build and 1–3 s of edit for 80–120 MiB at rest: not
kept. The AOT cache (it maps; `-Xlog:aot` shows its regions used) wins 1.2–2.6 s of cold build and
7–28 CPU-s, with the edit level. It costs +5 to +34 MiB at rest in every round, it needs a training run
(that run's cold build was 33.3 s), and the cache is tied to one JDK build and the jars' mtimes.
The pack has no lifecycle for that. Not kept here; ticketed: JK-NASZV.

Not measured: the self-host test suite and the first question's exact phase (both rows `jit-cpu`
measured on more pairs); 6 CPUs for the tier and AOT arms; macOS and Windows.

## Branch `seg-merge`: a base's segments were merged holding 100-130 MiB of their pages (2026-12-05, JK-FRQKY)

**Harness.** As `warm-once`'s: jk's Java tree, `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`,
main (`de7afd87`) and the branch each in its own worktree with the same assembled pack (no Java
touched), back to back under the heavy lock on the workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB),
every run checked `PASS`, loads 0.5–2.6 at the runs' starts. jkd's own process at 5 Hz from
`/proc/<pid>/status`, the windows as `warm-once`'s; and, in both arms, the same temporary in-process
1 ms `/proc/self/statm` sampler (not kept) labelled with the union merge's passes (`writeUnion`:
the node and string merges, then the write's string offsets and bytes, nodes, edges, in-edge and
file-edge lists, names), the segments' build and the warm-up scan. No other arm: the Java-only jk has
no graph service.

**Main reproduces the loss** (main1–8): the merge at the first index's end holds 103–111 MiB of file
pages (26 before it), over 80 MiB for 90–190 ms; at the idle window's rebuild 120–128 (27–46 before
it), 110–260 ms over 80.

**Where the pages were**, from the 1 ms probe: the write's in-edge and file-edge lists (`perNode`)
take file pages from 36 to 97 MiB within one 10 ms bucket and hold 103–128 for 80–380 ms. For each
node they read the site (file, span) of each of its edges in every segment, and a node's edges
come from files anywhere in the tree: the reads were scattered over every segment's edge records
(1.6 M edges) while the pass wrote four bytes an edge, so the drop every 8 MiB written did not
fire. The names pass read each node's fold string in name order, scattered too (58–105 MiB), and
the string offsets pass read every segment's strings while writing four bytes a string (to 70–72).

**Pacing alone does not bound a scattered read.** A pacer that lets the pages go when over the budget
(`TrimResident` every 200 µs) held the in-edge pass at 20–29 MiB in a unit test with a 4 MiB budget
and took it from ~60 to 640 ms: after each drop every read faulted a 64 KiB block back in. The
earlier attempt on `warm-once` (a pacer every 1,024 items) did not bound it either.

**The change.** (1) Every snapshot's per-node edge lists are in site order already, and a segment's
local indices map to global ones in the same order. Segments cut from the files in path order hold
edges of ascending, disjoint ranges of file nodes. When they do (the edge merge, which reads every
edge in order, checks it), a node's list is its segments' lists one after another, mapped through
the edge map: the pass reads each segment's index arrays in order and no edge record at all.
Otherwise it reads the sites and sorts as before (`TestUnionOrderedAndNot`: both ways, byte for byte
the heap build's snapshot). (2) The names pass reads the folds in node order into a per-segment
array. (3) A shared pacer in `internal/graph/resident.go` (`budgetPacer`) replaces the merge's count
of 128k items: each pass's items, every 200 µs, `TrimResident`; where the resident set is not readable
(not Linux), the old count. Its per-item call is inlined, and `/proc/self/statm` is opened once and
read with `pread` (1.1–1.7 µs against 6.4 µs open/read/close; the trimmer reads it too).
`TestUnionHoldsSegmentsWithinBudget`: a base of 400k edges whose types are used from every file, built
on disk with a 4 MiB budget, holds at most 8.8–8.9 MiB over its base (main 17.8–18.1, limit 12).

The first round (b1–b4 against main1–5, before the inlined call and `pread`) bounded the merge
the same way, but its edge merge took 250–490 ms against 160–270 ms. In a unit test the pacer
cost that pass 9 % (median 59.4 against 54.0 ms); with the call inlined and `pread`, 46.5 against
47.2 ms. Two branch runs of that round, b2 and b3, were disturbed throughout: first answer 9.45 s,
body edit 3.76 and 2.03 s, rebuild refresh 12.9 and 10.2 s.

| pair (ABBA, tip) | loads main / branch | first answer | index `link` | union at the index's end, 1 ms: max (before) MiB, ms over 80, wall | union at the rebuild | first question jkd peak, 5 Hz: RSS (anon, file) | over 200 MiB | rebuild window peak (file) | 3,154-line refresh wall / link | body / ABI edit |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 main6 / b5 | 1.26 / 1.34 | 8.58 / 8.51 s | 3.99 / 3.89 s | 104 (26), 100, 690 ms / **50 (26), 0**, 620 ms | 120 (27), 160 / **61 (41), 0** | 254 (152, 102) / 215 (164, 50) | 0.6 / 0.4 s | 231 (103) / 182 (74) | 5.84/4.07 / 5.55/3.79 s | 1.42/10.97 / 1.39/11.11 s |
| 2 main7 / b6 | 1.46 / 1.63 | 9.38 / 8.52 s | 4.85 / 3.91 s | 111 (26), 190, 1,510 ms / **50 (26), 0**, 640 ms | 126 (41), 160 / **59 (40), 0** | 256 (155, 100) / 233 (145, 88) | 1.0 / 0.4 s | 228 (109) / 199 (87) | 5.55/3.83 / 6.15/4.32 s | 1.35/11.05 / 2.00/10.98 s |
| 3 main8 / b7 | 1.09 / 0.74 | 8.84 / 8.33 s | 4.22 / 3.78 s | 111 (27), 180, 900 ms / **50 (26), 0**, 510 ms | 122 (45), 180 / **51 (45), 0** | 268 (163, 104) / 196 (170, 26) | 0.6 / 0.0 s | 245 (119) / 203 (96) | 5.47/3.79 / 5.65/4.01 s | 1.35/10.80 / 1.33/11.29 s |

(Run in the order main6, b5, b6, main7, main8, b7. The first round's runs, main1–5 and b1–4: main
103–110 MiB at the index's end and 120–128 at the rebuild, the branch 50–51 and 51–62, 0 ms over 80.)

**The merge holds its segments within the budget in all seven branch runs**: at most 50–51 MiB at the
index's end (24–25 over its base, the budget 24) and 51–62 at the rebuild (6–35 over), never over
80 MiB; main 103–111 and 120–128, 90–260 ms over 80. The rebuild window's 5 Hz peak is lower in all
three pairs (228–245 → 182–203 MiB), and the first question's peak in all three too (254–268 →
196–233), though at 5 Hz one sample lands in a 0.1–0.2 s spike or not. Level: the first answer
(8.58–9.38 / 8.33–8.52 s: main7's 9.38 had a 1.5 s merge, a disturbed run), the index's `link`
(3.99–4.85 / 3.78–3.91 s), max anon (163–166 / 164–170), the merge's wall (690–1,510 / 510–640 ms
at the index's end; 760–950 / 750–1,080 ms at the rebuild, within noise), the 3,154-line refresh
(5.47–5.84 / 5.55–6.15 s, within noise), the edits' refreshes (0.26–0.35 / 0.27–0.48 s), the body
and ABI edits.

**The warm-up scan is unchanged** (JK-SB5S6, not touched): at the index's end it holds 108–139 MiB
for 180–250 ms on main and 106–139 for 180–220 ms on the branch (1 ms probe, all runs), now the
largest file-page spike near a new base.

**The target is not met**: jkd's first-question peak is 196–233 MiB (anon 164–170 plus the warm-up
scan's pages). Left: JK-SB5S6, and the rest of JK-GAK9C (JK-QDA3Y, JK-4ZCXW, JK-B5FPE, JK-DX2AP).

## Branch `sched-validate`: the scheduler's chain order and headroom, validated on today's main (2026-12-05, JK-6BDWT, JK-V11NE)

Should the two scheduler commits merged 2026-12-04 (`ffc3668c`, ready steps admitted longest
remaining chain first by their remembered walls; `9065afcc`, a step whose chain is far longer keeps
half the slots from the rest) ship in 0.71.0? Main has changed since JK-V11NE measured them (early
compiles during the resolve, the pooled plugin loader with four JIT threads). Arms: **on** = main
`645dc0f5` as it is; **off** = branch `sched-off`, the same commit with `git revert 9065afcc
ffc3668c`. Both reverts applied cleanly, and `internal/sched` and `internal/pipeline` pass under
`-race` in the off arm. Each arm is its own worktree with its own assembled pack; the 96 jars hash
alike, since the reverted commits are Go only. The commits after `645dc0f5` on main touch the graph's
segment merge only, nothing on the build or test path.

Method: the workstation (Ryzen 9 7900X, 24 threads, 30 GiB). Five pairs per row, alternated (odd
pairs on first, even pairs off first), back to back under two holds of the heavy lock. Each run
waited for a one-minute load under 3; start loads were 2.1–5.1, and the runs' own steps account for
most of that. All 40 runs passed, and `success` and the counts were read before any wall. assertj
and commons-text ran in a 7-CPU, 20 GiB scope (`systemd-run --user --scope -p MemoryMax=20G
taskset -c 17-23`, as in the last `sched-chain` subsection). assertj is `TestRealProjects/assertj$`
with `_AFTER_TEST=0` and `_TRACE=1`, and it went 20504/0/45 on every run. *Warm* is
`JK_E2E_SCOREBOARD_WARM=1`; *cold* has nothing seeded. commons-text is
`TestSessionSeries/commons-text$`, jk arm only, with its build history, 1832/0. The self-host build
is `TestSelfHostJavaTree` on all 24 slots, with `JK_E2E_HOSTMEM_OUT` keeping each cold build's
events. Every assertj home of both arms drew about one HTTP 429 from repo.maven.apache.org on a
`maven-metadata.xml` request during the import or build, while the jars came from the Google
mirror. That touches the import and build rows (the cold build is network-bound anyway), not the
test step. Each row lists off median (range) → on median (range), the per-pair difference on − off,
and the call.

| row | off | on | on − off per pair | call |
|---|---|---|---|---|
| assertj `jk test`, warm (s) | 34.99 (33.18–35.95) | **32.64** (31.87–32.99) | −0.54 −2.96 −3.80 −2.26 −2.77 | **win**, every pair |
| assertj `jk test`, cold store (s) | 33.99 (33.43–36.40) | **32.06** (31.72–33.98) | −2.42 −3.49 −1.90 −1.75 −1.37 | **win**, every pair |
| assertj `jk test` peak, warm (MiB) | 2,654 (2,405–2,822) | 2,463 (2,405–2,796) | −26 −231 −116 0 +10 | noise |
| assertj `jk build -S`, warm (s) | 8.69 (7.89–8.93) | 8.38 (7.93–8.67) | −0.36 +0.53 +0.50 −0.52 −1.00 | noise |
| assertj `jk build -S`, cold (s) | 20.68 (17.46–24.71) | 21.54 (18.57–22.67) | −0.89 +4.07 +3.74 −5.22 −2.75 | noise (network-bound) |
| self-host cold build (s) | 31.64 (31.26–32.03) | 31.41 (30.68–32.76) | +1.15 −1.12 −0.50 −0.32 +0.15 | noise |
| self-host cold tree peak (MiB) | 1,978 (1,861–2,247) | 1,904 (1,835–2,531) | −343 +553 +43 +92 −198 | noise |
| self-host ABI edit (s) | 8.36 (8.19–8.40) | 8.05 (7.69–8.45) | +0.23 −0.39 −0.13 −0.20 −0.71 | noise (leans on) |
| self-host ABI edit peak (MiB) | 1,361 (1,350–1,747) | 1,443 (1,245–1,634) | −116 +4 +93 −190 +121 | noise |
| self-host body edit (s) | 0.232 (0.210–0.250) | 0.214 (0.204–0.238) | −0.00 −0.02 −0.05 +0.03 −0.01 | noise |
| self-host no-op (s) | 0.108 (0.101–0.118) | 0.114 (0.101–0.116) | −0.02 +0.01 0 +0.01 +0.01 | noise |
| self-host body edit after idle (s) | 1.33 (1.30–1.33) | 1.31 (1.31–1.32) | −0.00 −0.02 −0.02 +0.01 −0.01 | noise |
| commons-text `test` (s) | 13.05 (12.32–13.39) | 12.37 (11.51–13.53) | −0.69 +0.14 +1.12 −1.27 −0.76 | noise |
| commons-text cold build (s) | 2.64 (2.61–2.91) | 2.70 (2.58–2.84) | +0.08 +0.06 +0.23 −0.08 −0.33 | noise |
| commons-text no-op build (s) | 0.056 (0.048–0.096) | 0.052 (0.046–0.074) | −0.05 +0.03 0 −0.00 −0.02 | noise |
| commons-text one-file body edit, build (s) | 0.404 (0.397–0.531) | 0.393 (0.331–0.490) | −0.04 −0.20 +0.09 +0.01 −0.04 | noise |
| commons-text signature edit, build (s) | 0.427 (0.395–0.590) | 0.342 (0.311–0.592) | −0.25 −0.08 +0.13 −0.01 −0.06 | noise |
| commons-text body edit, test (s) | 7.28 (6.97–7.61) | 7.21 (6.91–7.31) | +0.22 +0.03 −0.18 −0.13 −0.30 | noise |

**Where the assertj win comes from** (each run's `jk test` events, medians of five warm runs, off →
on). assertj-core's test compile, the chain, is admitted at 1.00 → 0.53 s. Off, the weights admit
assertj-core-kotlin's Kotlin test compile first (at 0.51 s); on, that compile waits until 1.95 s.
The chain's compile runs 18.93 → 17.15 s: on, 68–78 admissions per run wait "kept for
assertj-core:java:compile-test's chain", where off has none. As a side effect, the off-chain compiles
run shorter once admitted (assertj-core-tests 8.25 → 4.98 s, Kotlin 8.23 → 5.12 s). The test JVM
starts at 19.92 → 17.68 s and runs as long (14.80 → 14.63 s); the job ends 34.98 → 32.63 s. Cold
runs show the same: the compile 18.27 → 16.72 s and the JVM's start 19.13 → 17.23 s. Both rules
show in the trace (the earlier admission is the order, the shorter compile is the headroom). Neither
was measured alone, since neither showed a loss.

**JK-6BDWT's half second does not recur.** The 2026-12-04 pairs had the self-host cold build 36.3 →
36.8 s, with `shared/client-io`, `server/toolchain` and `server/engine` compiling 0.1–0.2 s slower.
From the cold builds' events now (medians, off → on): the headroom still acts (at most 17 → 12–13
compiles at once; about 160 admissions per run wait "kept for shared/host:java:compile's chain",
where off has none). The chain's compiles take as long: `shared/core` 4.76 → 4.74 s, `client-io`
2.50 → 2.60 s (ranges 1.95–2.77 and 1.97–2.72), `toolchain` 1.55 → 1.51 s, `engine` 11.42 → 11.32 s.
`server/engine` starts at 17.59 → 17.34 s, and the job ends at 31.62 → 31.38 s. No step is slower
beyond its spread, so there is no loss left to attribute. Its cause on 2026-12-04 is not shown; the
build has been about 5 s shorter on both arms since then.

**Call: keep both.** The two rules make assertj's `jk test` 2.4 s faster warm (−7 %) and 1.9 s
faster cold, in every pair. Every other row, the self-host cold wall and peak included, is level.
Branch `sched-off` and the arms' worktrees were removed.

## Branch `aimd`: builds beside outside memory load, and a lease budget cut under pressure (2026-12-06, JK-6SH00, JK-WP3BG, JK-1TG12)

**The rig**, `TestContention` (`e2e/contention_bench_test.go`): real jobs (jk's Java tree cold
`build -S`; assertj 3.27.6 `test --continue` cold, 20,504 cases; both at once in one daemon) while a
holder keeps N GiB of incompressible memory, the whole test binary inside one memory-limited scope
so the squeeze is the scope's and the machine's other work is never touched; every run from the
same taught journal; alternated arms that differ only in a `JK_*` switch. One command (the binary
from `go test -c -tags bench ./e2e`):

    systemd-run --user --scope -p MemoryMax=12G -p MemorySwapMax=0 -p OOMPolicy=continue \
      env JK_E2E_CONTEND=jk,assertj,two JK_E2E_CONTEND_HOLDS=0,8g,9g JK_E2E_CONTEND_PAIRS=3 \
          'JK_E2E_CONTEND_ARMS=off=JK_X=0;on=JK_X=1' JK_E2E_CONTEND_WORK=<clone dir> JK_E2E_NETWORK=1 \
          JK_E2E_RTBENCH_OUT=<dir> ./e2e.test -test.run 'TestContention$' -test.v

(`OOMPolicy=continue`, or systemd stops the scope, test and all, at the first OOM kill.) Figures
per run go to `runs.jsonl` and `summary.txt`: success, wall, jkd tree and scope peaks, OOM kills,
memory retries, memory holds, give-ups, PSI stall time and highest `avg10`.

**Main's baseline** (24 cores, 30 GiB, other workers beside, load 4–18; medians of 3):

| scope | job | quiet | 8 GiB held | 9 GiB held | what hurt |
|---|---|---|---|---|---|
| 12 GiB, no swap | jk's tree | 30.7 s | 31.5 | 33.3 | nothing |
| | assertj | 40.7 | 42.1 | 38.6 | 1 OOM kill in 3 runs, no failure |
| | both | 44.1 | 48.7 (one run 67.0) | 50.7 (one run 78.1) | 1 run in 3: pack host rerun (2 and 4 memory retries) |
| 10 GiB, 3 GiB zram | jk's tree | 31.7 | 32.6 | 36.5 | nothing |
| | assertj | 41.0 | 43.6 | 41.9 | nothing |
| | both | 46.1 | 48.5 | 60.4 (+31%) | every run: 4–5 memory retries, OOM kills |

A 6 GiB load in the 12 GiB scope cost nothing. The failure under load is the pack host: quiet,
`jk-java` starts at its remembered 4.0 GiB; with 9 GiB held, `offerFor` sizes it to free memory,
1.0 GiB, and it dies of `Java heap space` on the first large compile and is rerun at 2.0 GiB.
PSI hardly sees it: `some avg10` 0 at an OOM kill without swap, 1–8% (once 14%) with swap, against
jkd's 10% warning. Noise: medians of three of the same code differed by up to 14.8%.

**The loop** (JK-1TG12, `JK_LEASE_PRESSURE`: new grants from a budget cut ×0.75 on a warning, ×0.5
on critical, once per 10 s, floor 25% and the largest held lease, +5% per 5 s normal) **was
measured and dropped**: at jkd's levels it never cut (0 cuts in 51 runs); cutting at PSI 1% / 5%
fired 2–4 times per loaded run and moved both jobs at 9 GiB 56.2 → 51.9 s and assertj 44.0 → 40.8 s
(−7.6%, −7.2%; 5 pairs; the bar is 15%), retries one run in five → none in five (chance a third of
the time), memory holds 10 → 22. Full table and reasons: `docs/design/leases.md` section 20.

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

## Branch `tests-exact`: a base built on disk builds its segments four at a time (2026-12-06, JK-5DT3Z)

The ticket's loss, measured again on `main` (`0f3a517b`) first: the workstation (Ryzen 9 7900X, 12
cores / 24 logical CPUs, 30 GiB), other workers' non-heavy jobs beside it, every run under the heavy
and self-host locks, each run's cold build and question checked passing before it was timed.

**Main, three runs** (`TestJavaTestsExactCost`, `JK_E2E_TESTSEXACT_ALONE=1`, load 5.0–6.8): first
answer 9.3 / 8.2 / 8.3 s; everything exact 39.9 / 39.1 / 41.5 s after the first question (the ticket's
45 s is met since `jit-cpu`); tree peak 2,277 / 2,560 / 2,452 MiB against those runs' cold builds'
2,070 / 2,165 / 1,955. **The Java-only jk** (`TestGraphCreation`, `JK_E2E_GRAPHCREATE_ONLY=old`, one
run, load 6.0–6.7): cold `build -S` 94.3 s (it compiles the tests), first question 36.4 s, its answer
covering them (432 uses in tests); tree peak 7,115 MiB. So from the build's end the loss stands at
about 40 s against 36 s; from a cold start jkd is ahead (31–32 + 40 s against 94 + 36 s). The wide
rename (`TestJavaRenameOnTree`): 42.4 s, proven (the tree builds after it); the Java-only jk's
(`TestJavaRenameOldJk`) 37.4 s, and its tree then fails to compile (`EngineTestSupport.java`: no
`sha256Hex(Path)`), as on 2026-12-05.

**Where the 40 s goes** (jkd's log and a CPU profile, `JKD_CPU_PROFILE`): the first index 8.1–9.1 s
(link 3.7–4.5); the background compile's build 25–26 s (two javac actions); then the refresh that
reads its last reports, 4.2–4.5 s (link 3.4–3.6). While the build runs, each question's refresh
alternates between an overlay (1.0–1.5 s) and **a whole base rebuilt on disk** (`compactOnDisk`,
4.2–4.7 s): the test reports turn about 3,000 of the tree's 6,845 files exact, so the files changed
since the base pass an eighth of it (`diskRatio`) every few reports, and the last refresh after the
build is one too. The rename's refresh after its build-first (4.6–4.9 s, JK-7AGYB) is the same
rebuild, and the first index's link is the same code over nothing. In the profile `compactOnDisk`
was 6.1 of the 8.6 CPU-s two such refreshes linked: 4.8 building the segments, one after another on
one core (`gbuild.finish`'s edge sorts 2.9), 1.2 the k-way union merge.

**The change** (`internal/graph`): `segment` over nothing reads the linker and changes nothing of it
except its fact reader's decode cache, so `segment`, `nodeNow` and `winner` now take the reader, and
`compactOnDisk` builds up to four segments at once (`defaultDiskWorkers`, at most `GOMAXPROCS`), each
through a reader of its own, kept in path order. Each is written and loaded one at a time: loading
reads every page of a segment (its checksum), and four loaded at once held 12.1 MiB of mapped pages
in `TestUnionHoldsSegmentsWithinBudget` against its 4 + 8 MiB. The batch stays 128 K edges: split
four ways it was slower (synthetic 10,000 files: 1 worker 3.0–4.5 s, 2 workers 2.5–3.0, 4 workers
2.0–2.5, 4 at a quarter batch 2.8–3.7; `BenchmarkCompactOnDisk`, loads 10–15). Tests:
`TestDiskBuildSegmentsAtOnce` (two segments must be under way together; fails with one worker),
`TestDiskBuildMatchesHeap` (the same bytes as the heap build with 1–3 workers, also under `-race`).

**Alternated pairs, `TestJavaTestsExactCost`** (base = `main` `0f3a517b` in a second worktree; both
arms the same assembled pack and tree; load 3.9–6.4; every run passed):

| pair | first answer | first index (link) | everything exact | base-rebuild refreshes | jkd peak (+ parse helper) | tree peak (its cold build's) |
|---|---|---|---|---|---|---|
| 1 | 8.2 → 6.7 s | 8.1 (3.7) → 6.6 (2.3) s | 37.5 → 34.2 s | 4.2–4.5 → 2.6–2.8 s | 589 → 595 MiB | 2,226 (1,928) → 2,169 (1,954) MiB |
| 2 | 8.2 → 6.8 s | 8.0 (3.7) → 6.6 (2.3) s | 37.6 → 33.6 s | 4.2–4.6 → 2.5–2.6 s | 572 → 560 MiB | 2,258 (1,925) → 2,667 (1,896) MiB |
| 3 | 8.3 → 6.8 s | 8.1 (3.7) → 6.6 (2.3) s | 37.8 → 34.6 s | 4.2–4.5 → 2.5–2.8 s | 615 → 554 MiB | 2,414 (1,878) → 2,236 (1,946) MiB |
| 4 | 8.4 → 6.8 s | 8.3 (3.9) → 6.7 (2.3) s | 37.7 → 34.7 s | 4.2–4.5 → 2.4–2.6 s | 572 → 616 MiB | 2,717 (1,831) → 2,476 (2,113) MiB |

- **The first answer 8.2–8.4 → 6.7–6.8 s and everything exact 37.5–37.8 → 33.6–34.7 s** in every
  pair, the spreads apart; the refresh after the build's end 4.2–4.5 → 2.6–2.8 s.
- jkd's peak (with its parse helper, during the first index) level: 572–615 → 554–616 MiB.
- **Not met: the tree's peak no higher than a cold build's** (2,169–2,717 against 1,831–2,113 MiB,
  both arms alike). Two causes, neither this change's: the host compiling the tests peaks at
  1,929–2,499 MiB against 1,758–2,040 in its own cold build (javac's heap on `server/engine`'s tests),
  and jkd holds the graph (150–250 MiB at that moment; its 554–616 MiB peak is during the first index,
  with the parse helper), which a cold `build -S` does not. The bar compares with a build that
  compiles no tests and holds no graph: JK-SFS3G.
- Not met: a question's members exact within 10 s (JK-HZ4AQ: its answer is exact with the last file).

**The wide rename, alternated pairs** (`TestJavaRenameOnTree`, load 4.9–7.0; every rename proven,
the tree built after it):

| pair | rename | first index beside its build-first (link) | refresh after the build-first (link) |
|---|---|---|---|
| 1 | 41.6 → 41.0 s | 12.6 (5.2) → 10.7 (3.2) s | 4.7 (3.4) → 2.9 (1.6) s |
| 2 | 39.2 → 38.6 s | 12.8 (5.3) → 10.3 (3.1) s | 4.6 (3.3) → 3.0 (1.6) s |
| 3 | 42.3 → 39.8 s | 12.4 (5.1) → 10.2 (3.1) s | 4.7 (3.4) → 3.0 (1.6) s |

The refresh on the rename's path is 1.6–1.8 s shorter in every pair, but **the rename's wall gain
(0.6–2.5 s) is within its runs' spread (38.6–42.3 s): not shown**. Its first index runs beside the
build-first (24 s), off the path. Against the Java-only jk's 37.4 s the rest is the build-first of
the tests in scope and the check build the old jk does not run (JK-9A06T).

**The test compile beside the first index, re-measured with this change** (the user's question since
`jit-cpu`; a scratch build of this branch whose early compile is submitted during the index, not
committed; three alternated pairs against this branch, load 4.9–7.0, every run passed):

| pair | first answer: beside / kept | everything exact: beside / kept | tree peak: beside / kept |
|---|---|---|---|
| 1 | 8.2 / 6.9 s | 28.4 / 34.2 s | 2,680 / 2,367 MiB |
| 2 | 8.1 / 6.8 s | 28.5 / 34.6 s | 2,216 / 2,147 MiB |
| 3 | 8.0 / 6.9 s | 28.1 / 34.2 s | 2,826 / 2,253 MiB |

Still a trade: beside the index the first answer is 1.2–1.3 s slower (its link 2.3 → 2.8 s, the
javac actions beside it) for everything exact about 6 s sooner, and the tree's peak was higher in two
pairs of three (the host 2,547 / 2,562 MiB). Its first answer is `main`'s (8.2–8.4 s), so either arm
beats `main` on both rows; which one to keep is the owner's call (JK-0XHQG). The kept arm stays.

## Branch `host-squeeze`: a host launched under what it is remembered to need (2026-12-06, JK-91EC0)

**Main first** (`TestContention`, both jobs, `systemd-run --user --scope -p MemoryMax=10G
-p MemorySwapMax=3G -p OOMPolicy=continue`, one arm, three rounds; 24 cores, 30 GiB, other workers
beside, load 3–15): quiet 49.5 / 48.3 / 44.8 s, 9 GiB held 89.5 / 58.7 / 56.1 s; the 89.5 s run
had 3 memory retries and an OOM kill. jkd's log: `jk-java (pack java): 1.0 GiB ceiling, 512 MiB
reserved (remembered)`, then `ran out of memory at 1.0 GiB running assertj-core:java:compile-test;
ran it again at 2.0 GiB`. The loss stood.

**Why the host was small and its need unknown.** The rig now keeps the journal's `memory.json`
after teaching and after each run, and each arm's teaching log. One `jk-java` serves both
workspaces' compiles (the `java/tools` pool's worker names no workspace), but only the workspace
that launched it remembered what it held: jk's book 1.6 GiB, assertj's book a 195–255 MiB planning
host. assertj's job starts first in the rig, so the shared host was launched from a book that
said 512 MiB, and from free memory at 1.0 GiB. Now a host or worker is never launched under its
remembered need because others hold free memory, and a shared one is remembered by every
workspace it served (`docs/design/leases.md` section 21).

**A/B** (`JK_E2E_CONTEND_ARMS='off=JK_AB_NEED=0;on=JK_AB_NEED=1'`, a measurement-only switch
in a copy, not on the branch; each arm taught on its own journal; five alternated pairs):

| both jobs | arm | walls (s) | median | memory retries | OOM kills | failed |
|---|---|---|---|---|---|---|
| 9 GiB held | main | 653.6, 60.5, 49.4, 66.8, 51.9 | 60.5 | 10 in 3 runs | 5 | 1 (a 10-min lease wait, JK-XCSYW) |
| | on | 51.7, 49.8, 71.5, 49.8, 50.0 | 50.0 | 8 in 1 run | 7 | 0 |
| quiet | main | 50.2, 50.4, 51.1, 50.5, 50.1 | 50.4 | 0 | 0 | 0 |
| | on | 50.3, 50.0, 50.3, 50.9, 50.7 | 50.3 | 0 | 0 | 0 |

Squeezed pairs 13:50–14:12, quiet 15:24–15:45 (load 2–17, other workers beside; every run under
the heavy lock). Quiet, the jkd tree's peak median was 4829 MiB against main's 4484 (ranges
4792–5230 and 4383–5084): not explained (same 4.0 GiB ceilings, one host serving the pool in both).

Retries in one run of five instead of three; the median 17% lower but within this machine's
noise (medians of three of one binary differed by 14.8%). Not gone: the remembered peak is one
job's, and the shared host serving two builds at once under 9 GiB held still died once at its
remembered 1.8 GiB; the kernel's OOM kill at 3.7 GiB then read as a memory death and doubled it to
7.3 GiB (JK-NMPPS). A first quiet session was lost to Maven Central's HTTP 429 during teaching.

## compat-purge2: jk's tree locked by this jk (2026-12-06)

The self-host copy no longer keeps the Java-only jk's `jk-lock.toml` and is no longer read in the
Java pack's jk-workspace mode: `TestSelfHostJavaTree` removes that lock and runs this jk's `jk lock`
on the copy in its private home (`e2e/jktree_test.go`) before the timed steps, so every member now
reads its rows from jkd's lock and every jar gets its `java:pom` action (197 actions planned). The
`jk lock` is timed apart and is not in the cold figure.

Method: the workstation (Ryzen 9 7900X, 24 threads, 30 GiB), two runs back to back under the heavy
lock at head `fb8a91a4`, `JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test ./e2e -count=1 -run
'TestSelfHostJavaTree$'`; load beside each step 3.5–5.3 (other workers queued, none running).

| step | run 1 | run 2 | last recorded (medians of 5, above) |
|---|---|---|---|
| `jk lock` of the copy (s) | 13.04 | 10.92 | — (the copy carried the Java jk's lock) |
| cold build (s) | 29.92 | 29.94 | 31.41–31.64 |
| cold tree peak (MiB) | 2,003 | 1,946 | 1,904–1,978 |
| warm no-op (s) | 0.125 | 0.123 | — |
| settled no-op (s) | 0.105 | 0.104 | 0.108–0.114 |
| body edit (s) | 0.241 | 0.216 | 0.214–0.232 |
| ABI edit, 48 compiles (s) | 7.49 | 7.58 | 8.05–8.36 |
| ABI edit peak (MiB) | 1,596 | 1,765 | 1,361–1,443 |
| body edit after the host idled out (s) | 1.31 | 1.45 | — |

No wall moved the wrong way past the noise; the cold build and the ABI edit are about 1.5 s and
0.6 s faster, which this run does not attribute (the host no longer reads the Java jk's lock or
computes the jar's vendored classes, but two runs prove nothing). The ABI edit's peak is higher on
both runs (+150 to +400 MiB against the medians), within the 1,245–1,747 range those runs spanned.

## Branch `warm-index`: every new graph's warm-up scanned the mapped base's edges (2026-12-06, JK-SB5S6)

**Harness.** As `seg-merge`'s: jk's Java tree, `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_GRAPH=1`,
each arm's prebuilt `jk`/`jkd` through `JK_E2E_BIN` with the same assembled pack and the same tree
(no Java touched), one run at a time under the heavy lock on the workstation (Ryzen 9 7900X, 24
CPUs, 30 GiB; other workers' light jobs beside it, loads in the table), every run checked `PASS`.
jkd's own process at 5 Hz from `/proc/<pid>/status`, windows as `warm-once`'s; and in both arms the
same temporary in-process 1 ms `/proc/self/statm` sampler (not kept) labelled with the code-file
scan, the segments' build, the union merge, the warm-up, `adoptSnapshot` and the answer, with each
scan's wall. No other arm: the Java-only jk has no graph service. Main is `0f3a517b` (runs main1–5)
and, for one more pair after the rebase, `2c15c9b5` (main6, with a base's segments built four at a
time since branch `tests-exact`; the pack assembled again from the rebased tree).

**Main reproduces the loss** (main1–5): at the first index's end the one warm-up scan (`query.Warm`,
`codeFilesOf`: every code file's edges and the ids they name) holds 139–140 MiB of file pages and
the process 283–291 MiB, over 80 MiB of file pages for 170–180 ms, its wall 170–175 ms; at the idle
window's rebuild 100–119 MiB for 230–240 ms (scan 222–234 ms). And not only after a new base: every
graph the service warms has a memo of its own, so each edit's refresh (an overlay over the mapped
base, then its delta mapped) scanned the whole base again, seven scans of 204–368 ms over the body
and ABI edits, holding up to 99–123 MiB.

**The change.** A graph's file summaries (`graph.FileSummaries`: per file node, the schemes and
packages ([`PackageOf`]) of the symbols it declares and refers to) are derived when a graph is built
in the heap (each segment of a base built on disk, each overlay, a compaction) and written with the
snapshot (layout 5: a small name table and per file node its entries); the union of a base's
segments and the delta merge carry them over (a file's edges are all in one segment, a changed
file's in the overlay). `query`'s code-file index reads them: the file nodes and some words a file,
in order. `summarize` costs 1.5–4.7 ms a segment of 131k edges (about 35 ms per base, in the
segments' build); the scan it replaces now takes 1–4 ms. Tests: `TestCodeFilesReadNoEdgesOfAMappedBase`
(a mapped base of 3,000 files, 450k edges: the index held 29.3 MiB of its pages on main, 3.2 now,
limit 8), `TestFileSummariesFollowEdges` and every `sameGraph` comparison (heap, disk, overlay,
delta, merged, spilled: the summaries are what the edges name).

| pair (run in the order b1, main3, diag1, main4, diag2, b2, b3, main5) | loads main / branch | first answer | index end, 1 ms: max file (process), ms over 80 MiB file, scan wall | first question 5 Hz: RSS (anon, file) | rebuild, 1 ms: max file, ms over 80, scan | rebuild window 5 Hz | 3,154-line refresh wall / link | edits: scans, max file | body / ABI edit |
|---|---|---|---|---|---|---|---|---|---|
| main3 / b1 | 3.1 / 8.1 | 8.37 / 8.29 s | 139 (288), 170, 171 ms / **106 (256), 20, 1 ms** | 201 (150, 50) / 198 (161, 36) | 119, 230, 224 ms / **70, 0, 1 ms** | 180 / 178 | 5.21/3.53 / 5.23/3.56 s | 230–258 ms, 101 / **2–4 ms, 82** | 1.33/11.18 / 1.30/11.01 s |
| main4 / b2 | 15.5 / 3.4 | 8.44 / 9.06 s | 139 (290), 180, 170 ms / **106 (251), 20, 1 ms** | 244 (162, 81) / 192 (165, 26) | 110, 230, 231 ms / **70, 0, 2 ms** | 179 / 176 | 5.62/3.56 / 5.26/3.57 s | 237–368 ms, 104 / **2–4 ms, 74** | 1.45/11.79 / 1.33/10.48 s |
| main5 / b3 | 4.5 / 4.7 | 8.28 / 8.33 s | 140 (291), 170, 170 ms / **106 (254), 20, 1 ms** | 243 (157, 85) / 210 (159, 50) | 114, 230, 224 ms / **70, 0, 2 ms** | 209 / 177 | 5.17/3.54 / 5.31/3.64 s | 226–252 ms, 107 / **2–4 ms, 71** | 1.33/11.07 / 1.36/11.02 s |

(main1–2 at loads 15.5–16.0 at their starts: 139–140 MiB, 170–180 ms over 80, first question
243–244 MiB at 5 Hz. Two diagnostic branch runs with finer labels, at loads 1.0 and 3.8: first
answer 8.29 / 8.48 s, 106 MiB, first question 201 / 204 MiB.)

**No scan holds the mapped base any more**, at the index's end, the rebuild or an edit: the index's
end holds at most 106 MiB of file pages for 20 ms against 139–140 for 170–180 ms, the rebuild 68–70
against 100–119 for 230–240 ms, the edits 68–82 against 99–123. jkd's own maximum at 1 ms around the
first question is 250–256 MiB against 283–291. The first question's 5 Hz peak is 192–210 against
201–244 (at 5 Hz one sample lands in a 20 ms spike or not). Level: the first answer (8.28–8.44 /
8.29–8.33 s; b2's 9.06 s with a 4.47 s link against 3.76–3.86 in the other four branch runs, a
disturbed run), max anon (163–173 / 160–165), the 3,154-line refresh (5.17–5.62 / 5.23–5.31 s), the
edits' refreshes (0.28–0.47 / 0.26–0.34 s), the body and ABI edits.

**On the rebased tip** (one pair, b4 then main6, loads 9.2 / 3.5): first answer 6.80 / 7.08 s; the
index's end 106 MiB of file pages (253 process), 20 ms over 80, scan 2 ms / 139 (286), 170 ms, 171
ms; the rebuild 70 MiB, 0 ms / 97, 240 ms (two scans of 205–236 ms); the edits' scans 2–4 ms / 187–204
ms (max file 103 / 116). The first question's 5 Hz peak is 232 / 244 MiB, now set by anon (205 / 218
MiB at the peak): the tip's segments built four at a time hold more heap at the index's end, in
both arms. The edits' refreshes take 1.47–1.56 s in both arms on the tip (0.26–0.47 before the
rebase), and on the branch each shows an unlabelled 10–20 ms burst of 94–103 MiB of file pages
(not attributed; on main the scans cover those moments).

**What is left at the index's end is the first question's own read**, not a warm-up: with
`query.Usages` labelled, the 106 MiB bucket is the answer to `code usages Hashing` reading its
targets' incoming edges and their sites scattered over the mapped base (about 80 MiB of pages in
20 ms), let go by the trimmer 10–20 ms later. Under it, jkd sits at 168–196 MiB (anon 145–170).

**The target is still missed** (JK-GAK9C, 200 MiB at every instant): by 50–56 MiB for 20 ms at the
first question (the answer's read above, JK-8M03Y), on the tip also by the index's anon (205–218
MiB at the first question with segments built four at a time), and in the tests-exact phase, which
this harness does not run (271–305 MiB, JK-QDA3Y, JK-4ZCXW, JK-B5FPE).

## jk new and jk import without the rewriter (2026-12-06)

Branch `rewriter` (JK-KX7BZ): `jk new`'s templates and `jk import` write the manifest format
directly; the pack host no longer runs `bin/jk-manifest-rewrite` over every `jk.toml` it wrote.

Method: the workstation (Ryzen 9 7900X), each arm assembled in its own worktree (`origin/main` at
`8f3114d2` before, this branch after) with the same private build home, then a throwaway e2e test
run twice: seven `jk new -t java/app`, seven `jk new -t java/spring-boot/webapp` and seven `jk import` of a two-dependency `pom.xml`, each in a fresh directory against
the one warm jkd and pack host of the test's private home. First run, then the median of the six
after it; two runs per arm, under the heavy lock. Load 3.0–3.6 before, 3.3–4.0 after.

| (ms) | before, run 1 / 2 | after, run 1 / 2 | change |
|---|---|---|---|
| `jk new -t java/app`, median | 718 / 713 | 681 / 681 | −35 (−5%) |
| `jk new -t java/app`, first | 736 / 729 | 704 / 699 | −31 |
| `jk new -t java/spring-boot/webapp`, median | 432 / 431 | 409 / 406 | −24 (−6%) |
| `jk import` (pom), median | 525 / 523 | 519 / 518 | −5 (within noise) |

The new runs lose the rewriter's process start; an import of one module wrote one manifest, and
the rewriter's run over it was a few milliseconds.

## Self-host: the host's peak after branch `rewriter` is the draw, not the branch (2026-12-06, JK-M80JZ)

Three merge gates read the pack host's cold peak as 1803 and 1747 MiB before branch `rewriter`
(`afa918fb`, `3bd0081c`) and 2254 MiB on it (`c05632cb`), the warm no-op's 1259 and 1170 before
and 1747 on it. Measured again, it is the spread of one run, not the branch.

Method: the workstation (Ryzen 9 7900X, 24 threads, 30 GiB), `TestSelfHostJavaTree` under the
heavy and self-host locks, each run passing. A 2×2, alternated in three rounds: jk, jkd and the
assembled Java pack at `c05632cb` or `3bd0081c` ("product"), building the Java tree of
`c05632cb` or `3bd0081c` (`JK_E2E_SELFHOST=<worktree>/packs/java/jvm`). A watcher read every
host's command line: each started at `-XX:MaxRAM=5440 MiB` (1 GiB + 23 × 192 MiB, the full
size; 22–23 GiB free at each start), so the hosts were sized alike. Load 3.0–8.2 at the cold
build's end.

Cold build, host's peak RSS (MiB), rounds 1 / 2 / 3, and mean:

| product \ tree | tree at `c05632cb` | tree at `3bd0081c` |
|---|---|---|
| `c05632cb` | 2101 / 1977 / 2203 (2094) | 1820 / 2037 / 1882 (1913) |
| `3bd0081c` | 2459 / 1889 / 2405 (2251) | 2302 / 1804 / 2085 (2064) |

The pairs the ticket compares (each commit on its own tree): 2094 against 2064 MiB, +30, with
`3bd0081c` itself drawing 2302 and the range of all twelve 1804–2459. The product at `c05632cb`
is lower than at `3bd0081c` on either tree (2003 against 2157 over six runs each). The tree
built may add something (`c05632cb`'s 2172 against `3bd0081c`'s 1988 over six each; its main
sources are +189 lines in `server/toolchain` and `server/pack-host`), but that is inside one
run's spread and unproven. Lease peaks follow the host's RSS (1728–2432 MiB; the ledger charges
what is resident). Cold walls 29.1–32.5 s, level.

Warm no-op, the host right after (MiB): `c05632cb` on its tree 1309 / 1360 / 1445,
`3bd0081c` on its own 1319 / 1372 / 1228; cross arms 1297–1964. It is the cold build's heap not
yet given back: 3 s later (settled no-op) every run is at 566–652.

What the manifests say: the copy's 50 manifests as `e2e/jktree` writes them at `c05632cb` are
byte-identical to what `jk-manifest-rewrite` wrote at `3bd0081c`; the trees' own non-source files
differ only in `jk-guards.toml`. The 36 template manifests `jk new` writes (placeholders filled
alike) parse to the same tables as the old templates put through the old rewriter, except the
plugin template's description and the webapp's `web/` member, now `pack = "node"` with
`[node] version`; no heap, fork, worker or memory key changed.

So the 2254 was a high draw and 1747–1803 low ones. The host's cold peak is the G1 heap it
commits under a 3.8 GiB ceiling while the cold build's compiles overlap, and one run of it is
no gate: compare medians of three or more.

## Branch `ws-root`: jk-examples' group root (JK-6YBFA)

`jk build` at jk-examples' root (`c6bf5d9`, `[workspaces]`, 46 members by default, the two the root
excludes named and skipped) with this branch's jk, each run from an empty `JK_HOME` and store, the
Maven repository seeded from a copy of the workstation's (no package fetch counted), the pack
assembled from this tree; workstation, 24 CPUs, load 1.5–3.3. Peak is the summed RSS of jkd and
every process under it, sampled every 0.5 s. One job per member, one after another.

| run | wall | peak |
|---|---|---|
| first build, home 1 | 216.9 s | 4.03 GiB |
| up to date, home 1 | 34.0 s | 2.20 GiB |
| first build, home 2 | 186.2 s | 3.53 GiB |
| up to date, home 2 | 26.9 s | 1.21 GiB |

Every run exits 0. The up-to-date run is the members' own no-op checks summed (0.6–0.85 s each
for the Java scenarios through the pack host); the root's selection and the client's loop add no
measurable time. `jk test` at the root, after the build: 28.9 s; `jk guard`: 41.1 s;
`jk explain`: 0.06 s; `jk format --check`: 20.2 s, failing on the two `05-recipes/migrate`
scenarios, whose imported sources are left as Maven had them (the same inside each). There is no
baseline: before this branch the root refused every verb.

## Branch `ws-root`: `jk code query` ranks by words again (JK-82FY2)

jk-examples' `bench/agent-graph` (ten plain-language questions over
`06-production/hotel-reservations`, private home, after `jk build -S`): main named the answer
file in 5 of 10 (find 15,507, hold 16,904 tokens); this branch in 10 of 10, find 15,503, hold
17,417, the same in two runs; the ratchet, recorded with jk 0.20.0, is 15,526 / 16,663. Find is
within it; hold is 754 over, all in the bench's second step (`jk code read <Type> --view
structure`, 1,914 tokens against 0.20.0's 1,137: every read ends with the file's sha line and the
answer's tier, and `Reservation` also names the front end's interface).

What it costs, on this repository as a Go workspace (8,139 files, syntactic graph, private home,
load 2–3, two rounds of three questions, main then branch):

| | first question on a graph | later questions |
|---|---|---|
| main | 0.20 s | 87–126 ms |
| branch | 0.96 s | 132–193 ms |

The first question builds the search index (once per graph contents, `Graph.Memo`): 0.56 s of it,
0.29 s the annotations' edges, the rest reading the graph's nodes; a later question scores every
declaration and walks three hops (2,291 symbols for "how does the scheduler give slots to jobs").
A first build of the index took 2.2 s before the degrees were sampled. A graph refresh after an edit
makes new contents, so the next question pays the build again: a loss, not met.

## Release 0.71.1: a Go build of this repository with nothing changed on Windows (2026-12-07)

`jk build` at this repository's root as a Go workspace (9,245 files unpacked from `git archive` of
the release branch, so no `.git`), on the Windows test host (i7-12700H, 20 threads, Windows 11 Pro
26300), a private `JK_HOME`, the Go jkd fetched itself (1.27.4), while another worker's e2e suite
ran on the same host (CPU 2–55 % when sampled; not quiet figures, one run each):

| run | what changed | wall | outcome |
|---|---|---|---|
| 1 | cold | 13 min 25 s | `TestSignMatchesOpenSSH` hung to go test's 10 min, `TestSelfUpdate` failed (both the OpenSSH Client's `ssh-keygen` on a piped stdin; fixed before the tag) |
| 4 | `install.ps1` and `internal/release/release_test.go` replaced by the fix | 9 min 47 s | `TestSumFileRemembersByStamp` failed ("a file written just now was remembered") |
| 5 | nothing | 5 min 59 s | green |
| 6 | nothing, after a green build | 8 min 3 s | green; the e2e, graphsvc, graph and pack packages' tests ran again (7 min 14 s the slowest container) |

A second build with nothing changed runs the tests again for minutes on Windows instead of
answering from the cache: a loss, not met, not diagnosed here.

## A second build with nothing changed (JK-3X7S9, 2026-12-07)

`jk build` at this repository's root, three times with nothing changed between them and a
`git status` (which rewrites the index, and so moves `.git`'s modification time) before the third,
in each machine's own checkout of `main` at `e62a193b`, with `jk`, `jkd` and `jk-gocacheprog`
built from that checkout and a fresh private `JK_HOME` and `HOME` (`USERPROFILE`, `LOCALAPPDATA`,
`APPDATA` on Windows), so the first build is cold for jk and for go's own caches. Before is the
second build of the same root at fleet-reds (`374f39b3`/`999ece5e`, 0.71.0's Go pack) and in the
release run above. One run per machine; load is the 1-minute average after the first build (CPU %
on Windows).

| system | before: second build | first | second | third (after `git status`) | load |
|---|---|---|---|---|---|
| a Windows mini PC | 322 s; 5 min 59 s, 8 min 3 s (release run, under load); 347 s (the fix's own before run) | 565.0 s, green | 0.74 s, 2 steps cached | 0.76 s, 2 steps cached | 2–21 % |
| a Windows desktop | 153 s | 622.4 s, 1 test failed | 114.5 s, test step ran (green) | 0.62 s, 2 steps cached | 3–38 % |
| a Mac | 52 s; 51.8 s, 54.2 s (the fix's own before runs) | 222.4 s, green | 0.18 s, 2 steps cached | 0.16 s, 2 steps cached | 13 |
| WSL on the mini PC | 69 s | 295.9 s, green | 0.22 s, 2 steps cached | 0.19 s, 2 steps cached | 30 |
| WSL on the desktop | 59 s | 344.4 s, green | 0.16 s, 2 steps cached | 0.14 s, 2 steps cached | 10 |

"2 steps cached" is the job's `go:build` and `go:test` both `cached` and the outcome `up to date`:
the test step replays its 82 packages' results without go. Every later build after a green one is
under a second on every system, the `git status` before the third changes nothing, and each
checkout's `git status` is empty after the three builds. On the Windows desktop the first build
failed in `internal/daemon` (`TestDrainLetsJobsFinishAndFreesTheHome`: "daemon/status: rpc:
connection closed: peer closed", then the test's `jkd.lock` still held at cleanup); a failed step is
not kept, so the second build went back through go, which ran `internal/daemon` and `cmd/jk` again
(7.6 and 6.8 s) and answered the other packages from its own cache; the whole step took 114 s. The
third build, the first after a green one, is the replay.

## Branch `gap-sched`: a group root's members at once (2026-12-07, JK-S1VF5)

`jk build` at jk-examples' root (`5232da3`, 46 default workspaces), origin/main (`e76ddc18`, one
job per member, one after another) against this branch (every member's job submitted at once to
jkd's one scheduler, under its memory leases and CPU slots; nothing in the client bounds them).
Each arm from an empty `JK_HOME` and store, the user home seeded with a primed Maven repository,
npm cache and toolchains (no package fetch counted), the pack assembled from this tree, then two
builds with nothing changed against the same daemon; arms alternated fix, main, fix, main, fix;
workstation, 24 CPUs, 30 GiB, jkd's lease budget 27.4 GiB, other workers' runs beside it. Peak is
the summed RSS of jkd and every process under it, sampled every 0.5 s. Every run of both arms
exits 6 on one member, `04-clients/javafx-desktop`, whose `jk-guards.toml` pins the starter guard
pack at 0.71.0, which this tree (0.71.1) refuses; the other 45 build.

| run | main | this branch |
|---|---|---|
| first build | 210.1 s, 174.4 s (load 16, 6) | 79.2 s, 56.7 s, 85.4 s (load 22, 37, 17) |
| up to date, the first after it | 35.2 s, 35.0 s | 7.7 s, 7.4 s, 7.0 s |
| up to date, again | 2.7 s, 2.5 s | 0.2 s, 0.2 s |
| peak, first build | 3.33 GiB, 3.70 GiB | 7.55 GiB, 7.43 GiB, 7.49 GiB |
| peak, first up to date | 2.42 GiB, 2.42 GiB | 6.63 GiB, 7.11 GiB, 6.78 GiB |

The first build is 2.5–3.1 times faster and the run with nothing changed 12 times; the peak is
twice main's, a quarter of the lease budget: up to 45 pack hosts (1.4 GiB reserved each, about 150
MiB resident) and the members' compiles and tests run together, the hosts overbooked past the
budget while their resident sets leave room ("the host has room"). The load is the machine's 24
CPUs taken.

What the first build with nothing changed spends, from jkd's log (`JK_PLAN_CACHE_DEBUG=1`): main's
35 s is not the serial order but the members' planning answers kept by the first build no longer
holding, so 45 of 46 members ask their pack host again (0.6–0.85 s each, a host started for each:
pack java keeps two idle hosts). Three causes, all of a first build in a fresh home: the test step
writes its suite reads (`cache/projects/m-*/suite-reads/test-inputs-*.split`), which the plan reads
(34 members); the pack's library registry (`store/libs.global.toml`) appeared during the first build
after most members had read it absent (16); and package copies in the Maven repository moved under
other members' resolves (28 resolves). At once these cost 7 s (45 hosts starting together); the
build after that reuses every answer and starts no host. Besides them, `next build` wrote
`next-env.d.ts` into the two Next.js members, which the node pack counted as a source, so their
builds ran again (4 s each on main; 13 s at once): the node pack now leaves the file out.

Output: each member's job writes into a buffer of its own and is printed whole, in the listed
order, once it and every member before it are done; on a live terminal one line says how many are
done and which member the printing waits for. Checked in all three modes on this run: plain (the
runs above), `-O jsonl` (46 `group-member` rows, each followed by its own job's rows only, 46
distinct jobs, one `group-finish`) and interactive (a pseudo-terminal, 100×30: every member's block
in order, colours kept, one total line).

## Branch `pre0711-go`: `jk code query` back to its speed before the word search (2026-12-07, JK-N5N4N)

`jk code query` on this repository as a Go workspace (`git archive` of main, 8,191 graph files,
427,384 nodes, the Go pack's exact pass settled), through the real binaries: each arm its own
private home and graph, `jkd` restarted per round, `--no-fresh`, six questions (the first after
the restart, five later), then an edit appended to `internal/sched/stage.go` and put back, and RSS
3 s after the later questions. Five rounds, arms interleaved, under the shared heavy lock, load
3.2–8.9; round 1 builds main's and the branch's `search-*.bin`, so the table is rounds 2–5. *pre*
is 0f585979, main before the word search; *main* is origin/main (e62a193b), with d2141444's search
built per graph contents; *branch* is this one.

| | first after a restart | later (5 questions) | first after an edit | jkd at rest: RSS (anon) | peak RSS |
|---|---|---|---|---|---|
| pre | 622–906 ms | 83–97 ms (one 113, one 146) | 114–185 ms | 118–129 (92–95) MiB | 587–620 MiB |
| main | 2,805–3,173 ms | 1,105–1,265, then 150–280 ms | 1,609–1,799 ms | 210–227 (181–189) MiB | 728–789 MiB |
| branch | 645–712 ms | 84–103 ms (one round 112–220) | 120–371 ms | 148–158 (116–122) MiB | 606–658 MiB |

Median of the later questions: pre 87.5 ms, branch 93 ms. The second question after an edit took
1.1 s in some rounds of every arm (the refresh's exact pass) and is left out. The ticket's 0.20 s
first question was 0.71.0 on the syntactic graph alone (section "Branch `ws-root`"); with the
exact pass pre's first question is 0.62–0.91 s, and the branch's is within it.

Two steps. The first (e5317982) keeps the word index with the graph: one string arena (25.7 MiB
here) written beside the snapshot and read back at a restart, laid over per edit, scored through
bigram masks. That left a question at 2–3× pre's in process (`queryText` on the mapped snapshot
and delta: 30–37 ms against 4–7 ms), because in jkd the graph is a snapshot with a delta laid
over it and every question took the overlay's path: the three-hop walk read every edge and node
through `Outgoing`, `Incoming` and `Node`, each a binary search and a copy of every string, an
overlaid degree read its edges one by one, and scoring 123k declarations and sorting 2.7k–20k
matches ran on one goroutine. The second walks the indices (`graph.Walk`: places, the overlay's
base and segment merged in place, each node read once without its doc, the reads spread over
goroutines) and scores on every core: `queryText` 9–11 ms against pre's 4–5 ms (load 3–6), the
answers byte for byte the same (12 questions at three budgets, plain and overlaid). The rest of a
later question, about 75 ms of CPU in every arm, is the freshness walk of the tree
(`graphsvc.walk`, a stat per file) that even `--no-fresh` makes.

jkd at rest holds 25–30 MiB more than pre, the index. jk-examples' `bench/agent-graph` names the
answer in 10 of 10 on main and on the branch, 16,610 / 19,854 tokens on both.

## Branch `replan`: the build after a fresh home's first (2026-12-07, JK-54H8P)

`jk build` at jk-examples' root (`5232da3`, 46 default workspaces) and in one workspace
(`06-production/hotel-reservations`, 5 members), origin/main (`7f87a5f4`) against this branch,
each arm with its own binaries and the Java pack assembled from its own tree. Every run from an
empty `JK_HOME` and store, the user home seeded with a primed Maven repository, npm cache and
toolchains, then two builds with nothing changed against the same daemon; root arms alternated
main, fix, main, fix (then fix, main with a 10 s pause before a third build with nothing
changed), the workspace's main, fix, main, fix; workstation, 24 CPUs, 30 GiB, other workers' runs
beside it (load 6–25). Peak is the summed RSS of jkd and every process under it. In the copy
only, `04-clients/javafx-desktop/jk-guards.toml` pins the starter guard pack at 0.71.1 instead of
0.71.0 (both trees are 0.71.1 and refuse another pin), so every run of both arms exits 0. A first
root build from a home with no primed toolchain catalog stalled on main (below), so the seed was
primed with one workspace built first.

| group root | main | this branch |
|---|---|---|
| first build | 150.7, 145.3, 145.9 s | 137.7, 133.8, 167.4 s |
| up to date, the first after it | 7.4, 7.3, 9.1 s | 3.6, 3.3, 3.7 s |
| up to date, again | 0.2, 0.6, 1.0 s | 1.1, 1.0, 1.1 s |
| again after 10 s | 0.8 s | 0.8 s |
| peak, first build | 7.43, 7.04, 7.49 GiB | 7.36, 8.01, 7.67 GiB |
| peak, first up to date | 7.11, 6.80, 5.18 GiB | 5.32, 3.04, 3.26 GiB |

| `06-production/hotel-reservations` | main | this branch |
|---|---|---|
| first build | 14.3, 13.9 s | 13.7, 13.9 s |
| up to date, the first after it | 0.2, 0.3 s | 0.1, 0.1 s |
| up to date, again | 0.1, 0.1 s | 0.1, 0.1 s |
| peak, first up to date | 698, 648 MiB | 573, 556 MiB |

What main's first build with nothing changed asked the Java pack's hosts again, from jkd's log
(`JK_PLAN_CACHE_DEBUG=1`, which now also says where a re-asked answer differs from the dropped
one): 26 `member/read` (the library registry `store/libs.global.toml` appeared during the first
build; all 26 answers the same), 26 `deps/resolve` (a package copy in the Maven repository moved:
the store hard-links the copies, so their ctime and link count change, never their bytes; all 26
the same) and 32 `plan/actions` (a suite-reads file appeared: 26 `.split`, 6 `test-inputs-*`; 18
answers the same, 13 differing only in the worker spec's token of the record, which no key used,
1 in a test's memory, the split the run measured). In the first build 29 answers were not kept
because the registry was written while they were asked.

This branch's first build with nothing changed asks again for 4 workspaces, each for a real change
of its own: `04-clients/javafx-desktop`'s lock (absent from jk-examples, written by the first
build), two suites whose measured split doubles their test JVMs (`cost.childBytes` 2.4 → 4.8
GiB) and one suite's first `.reach` (the commands it started). Their pack hosts were shed for
memory after the first build, so each starts one (1.0–1.3 s) before its plan: those 4 are the
3.3–3.7 s. The build after that asks nothing in either arm; its 0.2–1.1 s is the machine (10 s
later both arms take 0.8 s, no file hashed, every action check uniformly slower). The target, the
root under 2 s, is missed by the hosts' start; one workspace alone is met (0.1 s).

The first root build from an empty home with no toolchain catalog primed stalled on main for over
3 minutes with 33 idle hosts: `toolchain.(*Service).loadPackCatalog` holds the per-kind catalog
lock while it waits for its host to start, 42 other workspaces' catalog warm-ups wait on that lock,
and jkd keeps asking idle hosts to exit for memory (leases of about 33.5 GiB charged against a 27.4
GiB budget). Filed as JK-ZTP8N.

## Pre-tag 0.71.1: the scoreboard and jk-examples on the tip (2026-12-08)

**The session series** (`scripts/session-series.sh start`, the scoreboard's documented way, on
the second quiet box as the committed run: 7 CPUs by cgroup, about 20 GiB; main `b93b0eb6`
unchanged; 2026-12-08 08:30–11:12 UTC, one round, one arm at a time under the box's heavy lock,
every arm starting at a one-minute load of 0.9–1.5, steps at 0.6–8.0). Against the committed run
(`28694998` plus `d0af4764`, 2026-12-02: section "Branch `pretag`: the pre-tag checklist on main
`28694998`" above and
`docs/scoreboard.md`, "Session series"). One run per cell; the committed text called moves under
10 % noise and saw unexplained moves of up to 20 % between two runs, so a move is reported here
when it is over 10 %, and the four jk arms with a memory move were run a second time (the second
figure). Session wall, jk / own tool, with the committed ratio:

| project | jk / own tool | ratio | was |
|---|---|---|---|
| cobra | 7.8 / 7.6 s | 0.97× | 0.97× |
| sentry-go | 15.9† / 15.6† s | 0.98× | 0.98× |
| helm | 117.6 / 118.8 s | 1.01× | 1.00× |
| go-sqlite3 | 133.7 / 136.5 s | 1.02× | 1.00× |
| caddy | 72.9† / 82.7† s | 1.13× | 1.01× |
| hoplite | 54.3† / 62.9† s | 1.16× | 1.15× |
| quarkus-getting-started | 26.4 / 36.6 s | 1.38× | 1.43× |
| commons-io | 548.6 / 957.0 s | 1.74× | 1.63× |
| mockito | 81.7, 80.0 / 184.6 s | 2.26× | 2.12× |
| spock-example | 5.2 / 12.0 s | 2.33× | 1.77× |
| commons-text | 46.5, 46.3 / 129.9 s | 2.79× | 2.05× |
| spring-petclinic | 26.3 / 75.4 s | 2.87× | 1.79× |
| assertj | 90.6 / 275.6 s | 3.04× | 2.37× |
| commons-lang | 196.7† / 609.7† s | 3.10× | 2.64× |
| jackson-core | 36.1 / 113.9 s | 3.16× | 3.10× |
| guava | 102.7, 100.4 / 361.1† s | 3.52× | 3.25× |
| commons-collections | 101.1 / 429.1 s | 4.24× | 3.50× |
| gson | 31.1†, 31.1† / 160.1† s | 5.14× | 4.57× |

Every own-tool arm is within 3 % of its committed wall but caddy's go (73.3 → 82.7 s: its
`test-again` 6.6 → 16.6 s, its own failing tests' timeouts, as in the run before the committed
one). No jk session is slower.

**Losses beyond the spread** (jk; both runs where there are two; JK-97DAQ):
- **guava's pack host at rest** 310 → 912, 872 MiB, and its session peak 1,696 → 2,091, 2,173 MiB
  (`body-edit-test`, against Maven's 1,089); `test-again` 412 → 1,010, 978 MiB with no JVM but
  the host running, `test` 1,006 → 1,454, 1,407 MiB (Maven 910). The extra is the lone host JVM.
- **gson's pack host at rest** 320 → 481, 479 MiB.
- **commons-text's test steps' peaks**: `test-again` 2,420 → 2,754, 2,657 MiB and `body-edit-test`
  2,316 → 2,516, 2,782 MiB (session peak 2.36 → 2.69, 2.72 GiB; Maven 3.2 GiB).
- **hoplite's `test-again`** 5.2 → 9.4 s (one run; Gradle 4.2 s), while its `test` 17.4 → 14.8 s
  and `body-edit-test` 14.3 → 11.8 s.
- **caddy's jk peak against go's** 3.36 / 3.31 → 3.60 / 2.85 GiB: jk's `body-edit-test` 3,438 →
  3,684 MiB, go's 3,392 → 2,920 MiB (one run each).
- Within the spread on the second run: mockito's peak (1,597 → 1,835, then 1,625 MiB).

**Wins beyond the spread**: spring-petclinic 42.6 → 26.3 s (CPU 221 → 115 s, peak 1.51 → 1.09
GiB), commons-text 63.8 → 46.5 s (its cold build 8.8 → 3.9 s, peak 761 → 341 MiB: lint runs under
`jk guard` since branch `lint-guard`), spock-example 6.9 → 5.2 s, assertj 116.9 → 90.6 s,
commons-collections 121.8 → 101.1 s, commons-lang 227.3 → 196.7 s (cold build 17.6 → 9.5 s, CPU
680 → 401 s), gson 35.0 → 31.1 s (peak 1.25 → 1.06 GiB), commons-io's peak 1.21 → 0.68 GiB (its
lint, as commons-text's) and sentry-go's 0.75 → 0.64 GiB. The step losses the committed run
listed stand: jkd resident beside every Go step, quarkus's cold build 11.5 against 4.6 s, guava's
and gson's test compile in `test` (`cold-build + test` is a win in both), the pack host at rest
where Maven leaves nothing. Results: `/var/tmp/series-results/tip-b93b0eb6` on the workstation
(`rerun-jk/` the second runs; not in the repository).

**jk-examples on the tip** (`jk build` at the root of branch `release-0.71.1` of jk-examples:
its pins at 0.71.1 and its locks rewritten by this tip's `jk lock`; `javafx-desktop`'s lock
committed). A copy from `git archive`, each run from an empty `JK_HOME` and a private `HOME`
holding copies of the workstation's Maven repository and npm cache, jk, jkd and the pack built
from the tip, the plugin SDK 0.71.1 laid out from the pack's jars and served as the official
repository (`JK_OFFICIAL_REPO_URL`: 0.71.1 is not on jumpkick.build until the release), three
builds against one daemon; workstation, 24 CPUs, 30 GiB, other workers beside it, load at the
first build's start 16 and 26 (19–32 during). Peak is the summed RSS of every process whose
environment names the run's `JK_HOME`, every 0.5 s.

| | run 2 | run 3 |
|---|---|---|
| first build | 85.7 s, 6.88 GiB, 46 of 46 | 84.6 s, 6.92 GiB, 46 of 46 |
| second, nothing changed | 3.7 s, 3.47 GiB | 3.5 s, 4.94 GiB |
| third, nothing changed | 1.0 s, 2.53 GiB | 0.3 s, 4.83 GiB |

Run 1, without the SDK served, built 45 of 46 (86.0 s, 6.46 GiB; then 4.0 and 1.2 s): hello-plugin
cannot resolve `cc.jumpkick:jk-plugin-sdk:0.71.1` from jumpkick.build before the release. In the
first build only two workspaces wrote a lock, the two whose committed locks wait for the release
(hello-plugin, quarkus-rest); `javafx-desktop` wrote none. The second build is the 3.3–3.7 s of
the known gap (JK-XHNTM).

## Branch `host-rest`: the Java pack host held its last compile at rest (2026-12-08, JK-97DAQ)

The pre-tag session series (above) read the pack host at rest 2–3 times the committed run's
(guava 310 → 872–912 MiB, gson 320 → 479–481) and guava's `test-again` 412 → 978–1,010 MiB.

**Method.** The workstation (24 threads, 30 GiB, Temurin 25.0.4.1, other workers beside it),
`TestSessionSeries/<project>` with `JK_E2E_SESSION_ARMS=jk`, one run at a time under the heavy
lock, each from its own empty home, every arm starting at a one-minute load of 1.0–1.6. At rest is
the series' own figure: the host's RSS 5 s after the last step. Diagnostics went through
`JK_E2E_SESSION_JK_ENV` (`JK_PACK_HOST_JVM_ARGS`: a GC log, JFR with `path-to-gc-roots`, NMT).

**Where it went.** The host's flags are the same at `d0af4764` (the committed run) and on main but
for `-XX:CICompilerCount=4`; its size did not move. After the session's last trim the host's
full collection left 370–378 MiB live (javac trees, symbols, lists, `References$Ref`), where the
heap is 52–76 MiB committed after the fix. JFR's old-object samples at the host's exit: 78 of 111
held by `com.google.errorprone.dataflow.DataFlow.cfgCache` (a static Caffeine cache whose key holds
the compile's `JavacProcessingEnvironment`, so its `Symtab`, trees and log), its class defined by
the pooled processor loader that `ProcessorLoaders` keeps idle; with that cache emptied, 75 of 107
through `NullnessQualifierInference`'s `inferenceCache` the same way. The loader holds Error Prone's
classes since `jit-cpu` (`483283f7`, javac's plugins through the pooled loader, in 0.71.0): before,
javac's per-task loader took them away with each compile. guava and gson both compile with
`-Xplugin:ErrorProne` and its dataflow checks; jk's own tree runs NullAway alone, which is why
`jit-peaks` saw its live heap level. `d0af4764` here: guava at rest 389 / 340 MiB, `v0.71.0` 895:
the move is between them, and the heap path names the commit.

**The fix.** A compile that releases its pooled loader empties the static caches of the classes
the loader defined (`PluginCaches`: every static field whose type has a public `invalidateAll()`).
The loader and its compiled code stay warm. Main `7d76ba3e` against the branch (MiB; walls in s):

| guava | at rest | session peak | `test-again` peak | body edit | ABI edit | `body-edit-test` | session wall |
|---|---|---|---|---|---|---|---|
| main | 884 / 874 | 2,358 / 2,265 | 979 / 990 | 4.7 / 4.8 | 7.5 / 7.4 | 4.8 / 4.7 | 66.1 / 65.3 |
| branch | 440 / 398 | 1,793 / 2,065 | 865 / 809 | 4.8 / 4.9 | 7.4 / 8.2 | 4.8 / 4.9 | 63.8 / 66.1 |
| `d0af4764` | 389 / 340 | 1,788 / 1,745 | 549 / 546 | 5.4 / 5.4 | 9.7 / 9.8 | 6.0 / 5.4 | 72.6 / 69.5 |

| gson | at rest | session peak | `test-again` peak | session wall |
|---|---|---|---|---|
| main | 515 / 501 | 1,693 / 1,486 | 1,200 / 958 | 18.4 / 18.5 |
| branch | 436 / 437 | 1,460 / 1,491 | 936 / 957 | 18.9 / 19.3 |
| `d0af4764` | 399 / 390 | 1,312 / 1,293 | 833 / 909 | 21.5 / 21.8 |

(The branch's first guava run had NMT on. gson's `ModuleTest` fails in every arm, as in the series.)

**What is left, and the options not taken.** At rest the branch is 15 % above `d0af4764` here for
guava (mean 419 against 365) and 10 % for gson: the warm loader's classes and compiled code (code
cache 88 MiB at rest), and what its plugin classes keep of a compile outside the caches: the live
heap after a build is 62–64 MiB against 22 with the loaders closed, and through the test run after
guava's test compile 235–237 MiB against 26, given back at the run's end. That is `test-again`'s
remaining 260–320 MiB over `d0af4764`: the heap of the test step not yet uncommitted when the next
command starts. Two ways to close it were measured, both costing the edits `jit-cpu` won:
- Every trim closes every idle loader (the next compile loads its plugins afresh, once): guava at
  rest 333 / 340 / 348 MiB, `test-again` 447 / 517 / 472, but body edit 5.2 / 6.0 / 5.2 s, ABI edit
  9.1 / 9.7 / 9.3 s, `body-edit-test` 5.1 / 5.1 / 5.2 s.
- The fix, and the settle before a test run's JVMs closes every idle loader: guava `test-again`
  512 / 458, at rest 447 / 365, `body-edit-test` 5.3 / 5.2 s (+0.4); gson at rest 480 / 456.
Neither is taken: each is a wall loss on the edit loop for memory the host gives back within 25 s
(the idle settle closes the loaders).

**Self-host** (`TestSelfHostJavaTree`, one run on the branch, load 4.4): cold 29.4 s, tree peak
2,052 MiB, warm no-op 0.117 s, settled no-op host 640 MiB, body edit 0.255 s, ABI edit 7.87 s
(peak 1,383 MiB), body edit after the idle-out 1.34 s: inside the ranges above (cold 29.1–32.8 s,
tree peak 1,835–2,531, ABI 7.69–8.45 s, settled host 566–652), the body edits 5–10 ms over theirs.

## Branch `shared-host`: what a group root's pack hosts cost, and two workspaces against the Java-only jk (2026-12-08, JK-XHNTM, JK-1Y0XD, JK-71W0D, JK-XX4JD)

`jk build` three times at jk-examples' root (branch `release-0.71.1`, 46 workspaces, a copy from
`git archive`) with jk and jkd of `f03b0e5e` and the pack assembled from it, one daemon; each run
from an empty `JK_HOME`, a private `HOME` with a Maven repository primed for every package the
examples fetch, the npm cache of a first run, the plugin SDK 0.71.1 served as the official
repository; then 60 s at rest. Peak is the summed RSS of every process whose environment names the
run's `JK_HOME`, every 0.5 s; host starts and why from jkd's log with a two-line probe (a start's
calling frames). Workstation, 24 CPUs, 30 GiB, other workers beside it; load (1 min) beside each
run. Every build exits 0, 46 of 46.

| | as shipped (3 runs) | no `AGENTS.md` in the copy (2) | `JK_PACK_IDLE_HOSTS=0` (2) |
|---|---|---|---|
| first build | 58.9, 56.8, 58.8 s (load 9, 8, 1) | 103.5, 88.0 s (Central 429s) | 63.9, 71.9 s (load 4, 27) |
| peak, first build | 7.27, 7.14, 6.92 GiB | 7.76, 6.43 GiB | 9.38, 10.02 GiB |
| Java host JVMs started, first build | 162, 160, 169 | 130, 139 | 84, 83 |
| second build, nothing changed | 4.1, 3.8, 3.7 s | 1.3, 1.6 s | 1.2, 1.2 s |
| host starts in it / peak | 33, 33, 34 / 5.33, 5.28, 4.46 GiB | 4, 5 / 2.18, 2.11 GiB | 3, 3 / 5.85, 5.22 GiB |
| third build | 0.3, 0.3 s | 0.1, 0.1 s | 0.1, 0.1 s |
| at rest after it | 20–21 hosts, 2.8 GiB, then 2 | 5–7 hosts, 0.8–1.4 GiB | 42–43 hosts, 4.7–5.1 GiB |

Where the first build's 160–176 host starts come from (five first builds): `test/collect` after a
member's tests 85–95, planning 41–47, the `AGENTS.md` refresh after every build job (`front`'s
`agents.refresh` → `ProjectInfo` → `member/read` on the host, outside the plan cache) 30–31, the
toolchain catalog 4–10. They follow retirements: 130–143 by the idle bound (two idle hosts of a
pack kept across workspaces) and 26–31 asked by the lease ledger. Up to 27–30 hosts live at once,
3.2–4.4 GiB together at the first build's peak; one of them serves every workspace's compiles
(the `tools` pool's identity names no workspace) and peaks at 0.9–1.3 GiB with 73–84 CPU-s, the
others are 100–150 MiB each and took 400–490 CPU-s together (2.4–2.5 CPU-s per start). In the
second build 29–30 of the 33–34 starts are the `AGENTS.md` refresh; the other 4 are the real
re-plans (JK-XHNTM: `javafx-desktop`'s and two other written locks, test splits, a `.reach`).

**JK-71W0D** (one run, no JDK on `PATH`, the host JDK served from a local server that logs every
request): 43 `host toolchain download` lines and 43 `installed` lines, one HTTP request. The
bytes are fetched once; the other 42 wait on the store's install lock (2.8–3.3 s) and find it, but
jkd logs and tells each job "downloading" before taking the lock.

**JK-XX4JD** (first build only, alternated, the child-lease change `f862a631` reverted in one arm):
before 6.78, 6.75 GiB; after 6.85, 6.97 GiB (load 1–33 at the starts, 36–51 at the peaks: not the
low load asked). No 1 GiB rise; the 0.1–0.2 GiB between them is inside either arm's spread.

**Two workspaces at once against the Java-only jk** (`TestJVMTree`, new case `two`: jk's tree
copied twice into one home, both cold builds started together, a minute at rest, both tests of
three members together, a minute at rest; the old arm 0.60.0 in a fresh copy of a build home, as
the other cases). JVMs' RSS summed, MiB:

| | Java-only jk, run 1 / 2 | jkd, run 1 / 2 |
|---|---|---|
| cold build, both: wall | 47.3 / 47.7 s | 36.8 / 36.0 s |
| cold build, both: JVMs' peak | 5,244 / 4,647 (engine + one compiler) | 2,628 / 2,526 (two `jk-java`, one compiling both) |
| a minute after | 989 / 978 | 614 / 605 |
| tests, both: wall | 27.7 / 27.6 s | 13.3 / 12.3 s |
| tests, both: JVMs' peak | 5,826 / 4,924 | 3,556 / 3,651 |
| a minute after | 1,096 / 1,106 | 546 / 556 |

Load 1.3–5.6 at the starts. jkd is under the Java-only jk at every figure; the budgets
`jvmtree.two.*` (the old arm's lower run, 10 % tolerance) gate it from now on.

## Branch `shared-host`: the `AGENTS.md` refresh and project/info start no pack host (2026-12-08, JK-XHNTM, JK-71W0D)

The refresh of `AGENTS.md` after every build job takes the members' packs from the workspace
(`Pipeline.MemberPacks`), no longer `ProjectInfo`'s `member/read` on the pack's host; and
`ProjectInfo` reads a member through the plan cache (`Manager.ReadMember`, the plan's own validity
rule), so it starts a host only when nothing is cached or an input moved. `jk build` three times at
jk-examples' root (branch `release-0.71.1` from `git archive`, 46 workspaces), one daemon per run,
jk and jkd of `f03b0e5e` against this branch, both with the start probe of the section above, the
pack assembled from this tree; each run from an empty `JK_HOME` holding only a package store,
toolchains and npm cache copied from one earlier first build of this branch (so no first build
fetched: unlike the section above, whose Maven repository was primed instead), a private `HOME`,
the plugin SDK 0.71.1 as the official repository; arms alternated before, after, before, after.
Peak: summed RSS of every process whose environment names the run's `JK_HOME`, every 0.5 s, until
5 s after the build. Workstation, 24 CPUs, 30 GiB, other workers' runs beside it (load 1 min at
each build's start). Every build exits 0, 46 of 46.

| | `f03b0e5e` (2 runs) | this branch (2 runs) |
|---|---|---|
| first build | 59.7, 61.7 s (load 14, 28) | 52.2, 54.9 s (load 28, 43) |
| peak, first build | 5.08, 4.88 GiB | 5.64, 4.55 GiB |
| host starts, first build (of them the refresh) | 190 (32), 178 (32) | 142 (0), 150 (0) |
| second build, nothing changed | 4.5, 4.5 s (load 32, 39) | **1.7, 1.7 s** (load 39, 41) |
| peak / host starts, second build | 1.69, 4.27 GiB / 35 (30), 35 (29) | 1.96, 1.94 GiB / 5, 6 (0) |
| third build | 1.0, 0.9 s, 32 host starts (all the refresh's, after the job) | 0.3, 0.1 s, 0 host starts |

The second build's 5–6 starts left are real re-plans (`member/read` with a moved input:
spring-boot-petshop, spring-boot-jpa-enhanced, quarkus-rest, javafx-desktop's written lock,
hello-plugin, intellij-plugin), JK-XHNTM's residue. The first build's peak is within either arm's
spread at this load. `test/collect` still restarts a retired host 90–105 times per first build:
the cached-read rule cannot cover it, since a first build's reports are new and the answer is the
host's parse of them (the plan cache keys collect answers by the reports' content, and those hit
on every later replay); that needs another mechanism (ticket below in the report).

**JK-71W0D**: the "host toolchain download" line and the job's "downloading" note are said only by
the caller that holds the store's install lock and fetches (`toolchain.InstallOptions.Fetching`);
the others wait on the lock and say nothing (`TestHostToolchainBootstrapConcurrent`: eight callers,
one request, one log line each of download and installed, one job told, seven quiet). Not re-run at
the root with no JDK on `PATH`.

## Branch `planning-host`: one pack host per identity for the whole daemon (2026-12-08, JK-FWEA7)

A pack host process is the daemon's, one per pack, pack directory, toolchain home and launch
(`pack.HostSet`); every workspace's manager reaches it through its own handle, and every request
about a workspace names its root (`pack/3`). The Java host keeps each workspace's state under that
root (`Workspaces`) and its settle drops all but the four most recently used. Arms: jk, jkd and the
pack of `origin/main` (`08e69ae8`, from `git archive`; its pack tree is the one `f03b0e5e`
assembled) against this branch's, the pack assembled from it. The workstation (Ryzen 9 7900X, 24
threads, 30 GiB), everything under the heavy lock.

**jk-examples' root, three builds** (`main` from `git archive`, 46 workspaces, one daemon per run,
each from an empty `JK_HOME` holding only a package store and toolchains, and a private `HOME` with
an npm cache, copied from one earlier first build of `origin/main`; then 60 s at rest, 90 s for the
branch so its settle runs). Every process of the home's tree sampled every 0.5 s; host starts are
the distinct pack host processes (`PackHostMain`) seen; load at each build's start beside it:

| | `origin/main` (3 runs) | branch (5 runs) |
|---|---|---|
| first build: wall | 51.9, 51.6, 54.5 s (load 9.8, 7.8, 3.1) | 51.5, 42.7, 43.9, 45.5, 43.4 s (load 1.7–4.1) |
| first build: tree peak | 6.13, 5.77, 6.27 GiB | 5.21, 5.60, 6.19, 4.63, 5.76 GiB |
| first build: host starts, most alive at once | 143, 140, 142; 30, 29, 34 | 1; 1 |
| second build: wall, peak, host starts | 1.51, 1.58, 1.60 s; 2.00–2.08 GiB; 4 | 0.19–0.26 s; 1.37–1.41 GiB; 0 |
| third build: wall | 0.14 s | 0.13 s |
| 60 s at rest: tree, hosts | 975–998 MiB; 2 hosts, 192–205 MiB | 1,233–1,242 MiB; 1 host, 444–461 MiB |

The second build no longer starts the four hosts the plan cache could not spare, and the first
build's peak is lower by about 0.5 GiB (the spread of either arm is about 0.6 GiB). **Loss: at
rest.** `origin/main` ends with the two last workspaces' planning hosts (10 MiB of Java heap each,
about 100 MiB resident each), the host that compiled having been retired by the idle bound; the
branch keeps its one host, which planned and compiled for every workspace, warm: 444–461 MiB
resident, of it 176–188 MiB of committed heap (118–125 MiB used). After a full collection
(`jcmd GC.run`) its live heap is 119 MiB keeping four workspaces' state and 128 MiB keeping all 43
(`JK_PACK_JAVA_KEEP_WORKSPACES=1000`): about 0.2 MiB a workspace; most of the live heap is byte
arrays and zip index nodes of the jars it compiled against, shared by every workspace, and most of
the resident set is outside the heap (code cache, metaspace, threads). Keeping 1, 4 or all left the
resident set at 446, 444–461 and 451 MiB: the eviction bounds what a workspace's state can grow to
(a large workspace's resolutions and plans are more than these examples'), not this figure. Four
is kept so going back and forth between a few workspaces finds them read; the settle dropped 39 of
43 at each run (jkd's log). A `jk test` at the root after the builds (served from the cache, 0.41 s)
ran on the same host: one host process for the daemon's life over three builds and a test of 46
workspaces.

**TestJVMTree, case `two`** (jk's tree copied twice into one home, both cold builds at once, a
minute at rest, both tests of three members at once, a minute at rest; JVMs' RSS summed, MiB;
alternated before, after, before, after; load 3.5–4.5 at the starts):

| | `origin/main`, run 1 / 2 | branch, run 1 / 2 |
|---|---|---|
| cold build, both: wall | 35.7 / 35.9 s | 36.5 / 35.9 s |
| cold build, both: JVMs' peak | 2,923 / 2,834 (two `jk-java`) | 2,653 / 2,479 (one) |
| a minute after | 618 / 650 | 507 / 496 |
| tests, both: wall | 12.3 / 12.2 s | 12.4 / 12.2 s |
| tests, both: JVMs' peak | 3,590 / 3,772 | 3,962 / 3,550 |
| a minute after | 552 / 545 | 444 / 426 |

Inside every `jvmtree.two.*` budget. The tests' peak is within the arms' spread (one branch run
above both of `origin/main`'s, one below). Both arms' tests exit 4: three cases of server/guard's
`AnnotateEvaluatorTest` fail on this machine on either arm.

**Self-host** (`TestSelfHostJavaTree`, alternated; the branch's first run before the handle kept
its running host, its second after):

| | `origin/main`, run 1 / 2 | branch, run 1 / 2 |
|---|---|---|
| cold: wall, tree peak | 30.2 s, 1,938 / 29.4 s, 1,984 | 30.2 s, 2,216 / 29.9 s, 2,024 |
| warm no-op | 0.123 / 0.129 s | 0.124 / 0.123 s |
| settled no-op: host | 625 / 677 | 671 / 648 |
| body edit | 0.215 / 0.251 s | 0.242 / 0.251 s |
| ABI edit: wall, tree peak | 7.73 s, 1,334 / 7.41 s, 1,527 | 8.00 s, 1,684 / 7.83 s, 1,520 |
| body edit after the idle-out | 1.344 / 1.350 s | 1.348 / 1.352 s |
| load | 4.0 / 3.6 | 5.4 / 3.1 |

Inside the ranges above (cold 29.1–32.8 s, tree peak 1,835–2,531, ABI 7.69–8.45 s) but the
settled host, whose 566–652 both arms leave today (677 on `origin/main`, 671 on the branch): one
workspace sees no change but noise.

**Scoreboard session series, the jk arm** (`TestSessionSeries/(gson|guava)`, `JK_E2E_SESSION_ARMS=jk`,
each arm started at a load under 3, alternated; total wall, peak and at rest of the jk arm, MiB):

| | `origin/main`, run 1 / 2 | branch, run 1 / 2 |
|---|---|---|
| gson: total wall | 19.0 / 18.9 s | 18.9 / 18.9 s |
| gson: peak, at rest | 1,424, 476 / 1,421, 482 | 1,487, 482 / 1,472, 473 |
| guava: total wall | 66.3 / 66.0 s | 64.5 / 65.6 s |
| guava: peak, at rest | 2,067, 475 / 2,114, 475 | 1,860, 517 / 2,294, 475 |

No step's wall moved by more than 0.1 s but guava's first test (21.6 / 21.5 s against 20.3 / 21.2).
One branch run of guava rested 42 MiB higher (the host 451 MiB against 405–407); the other rested
as `origin/main`'s: not taken as a loss on one run of two, not ruled out either.

## Branch `loader-pressure`: idle plugin loaders close when memory is wanted (2026-12-08, JK-97DAQ)

The rule: an idle pooled processor loader (Error Prone's and NullAway's classes, their compiled
code, what they keep of their last compile) is memory the Java host gives back when memory is
wanted, and only then. jkd says so with `worker/trim` and `memoryWanted` (the existing trim, one
neutral field): before an execution starts processes the budget is short for (their lease waited
for memory, was clamped or granted past the budget, or the ledger's charge would pass the budget
were they to reach their ceiling), to a busy host the ledger asks to yield for a waiting lease, and
to every live worker under memory pressure (the PSI reading the reap loop already takes; each at
most every 30 s). The host then closes every idle loader beside any running compile, drops what the
idle trim drops when nothing runs, and collects; the collection stands for the test run's settle.
Arms: jk, jkd and the pack of `origin/main` (`c572e423`) against this branch's, each pack assembled
from its tree. `TestSessionSeries/<project>`, `JK_E2E_SESSION_ARMS=jk`, one run at a time under the
heavy lock, each from an empty home, every arm starting at a one-minute load of 1.4–1.5; the
workstation (24 threads, 30 GiB, other workers beside it). Walls in s, memory in MiB; at rest is the
pack host's RSS 5 s after the last step.

**Roomy** (the default budget, 27 GiB here): no `memoryWanted` trim in any branch run (jkd's log),
so the loaders stay warm and nothing is meant to move.

| | guava `origin/main` (3) | guava branch (3) | gson `origin/main` (2) | gson branch (2) |
|---|---|---|---|---|
| host at rest | 405 / 392 / 417 | 413 / 379 / 462 | 424 / 431 | 437 / 437 |
| body edit | 4.8 / 4.8 / 4.7 | 4.8 / 4.8 / 4.8 | 0.4 / 0.4 | 0.4 / 0.4 |
| ABI edit | 7.9 / 7.8 / 7.6 | 7.7 / 7.7 / 8.2 | 1.6 / 1.6 | 1.5 / 1.5 |
| `test` | 20.8 / 21.4 / 21.1 | 23.7 / 21.8 / 20.3 | 7.9 / 8.3 | 7.9 / 7.7 |
| `test-again` peak | 808 / 795 / 804 | 521 / 783 / 851 | 925 / 949 | 931 / 1,197 |
| `body-edit-test` | 4.9 / 4.9 / 4.8 | 5.7 / 4.9 / 4.8 | 3.0 / 3.2 | 3.0 / 3.0 |
| session wall | 65.8 / 65.8 / 65.2 | 68.1 / 66.3 / 64.8 | 18.9 / 19.5 | 18.9 / 18.8 |

Cold builds 25.8–26.9 s (guava) and 5.2–5.3 s (gson) in both arms. The branch's first guava run
(`test` 23.7, `body-edit-test` 5.7) is outside `origin/main`'s three; its two others are inside, and
no code differs between the arms on a roomy budget but a ledger read in jkd. gson's host rested
6–13 MiB higher in both branch runs: inside guava's spread of 83 MiB, not ruled out.

**Tight** (`JK_MEMORY_BUDGET=4g`): guava's `test` step leases its test JVMs 3.4 GiB, 1.0 reserved,
the ledger charging 2.0 GiB with that reservation; at 4 GiB they would pass the budget at their ceiling, so jkd asks
first (twice a session: the warm-up's test and the session's; the host closed 2 idle loaders each
time). `body-edit-test`'s JVMs (1.7 GiB, 625–737 MiB reserved) fit, and nothing is asked there.

| guava at 4 GiB | `origin/main`, run 1 / 2 | branch, run 1 / 2 |
|---|---|---|
| `test`: wall, peak | 21.3, 1,050 / 20.3, 1,179 | 21.4, 1,061 / 22.1, 1,117 |
| `test-again` peak | 478 / 558 | **440 / 447** |
| host at rest | 375 / 440 | **346 / 356** |
| `body-edit-test`: wall, peak | 4.8, 1,813 / 4.9, 1,852 | **5.1, 1,780 / 5.2, 1,820** |
| session wall | 65.9 / 64.4 | 66.2 / 66.4 |

What a tight budget buys is small here: `test-again` 40–110 MiB lower, at rest 20–95 MiB, because
at 4 GiB the test JVMs are sized smaller in both arms and `origin/main`'s `test-again` is already
under its roomy 800. **Loss: `body-edit-test` +0.3 s** (its compile loads Error Prone again), and
`test` +0.0–1.8 s (one run inside `origin/main`'s, one 0.8 s above both).

**commons-text** (`origin/main`, two runs, one more with the process trace): the host at rest 222 /
224 MiB against `d0af4764`'s committed 237; `test` 2,577 / 2,860, `test-again` 2,672 / 2,912,
`body-edit-test` 3,009 / 3,122 against 2,245, 2,420, 2,316. The trace puts the host at 244–280 MiB
at each of those peaks (at most 465 MiB during `test`'s compile) and the rest in 3–6 test JVMs: the
committed run was on a 7-CPU cgroup, this machine runs more suites at once. No host loss remains on
commons-text; its test peaks were not compared on one machine. The branch's two runs: at rest 237 /
238, the steps within `origin/main`'s.

**Self-host** (`TestSelfHostJavaTree`, one run on the branch, load 3.3–4.3, its roomy budget; jkd's
log is not kept, so whether pressure asked for a trim is not known): cold 29.1 s, tree peak 2,318 MiB, warm no-op 0.120 s, settled no-op host
562 MiB, body edit 0.224 s, ABI edit 7.14 s (peak 1,598 MiB), body edit after the idle-out 1.387 s:
inside the ranges above (cold 29.1–32.8 s, tree peak 1,835–2,531, ABI 7.69–8.45 s, settled host
566–652) or under them, but the body edit after the idle-out, 35–43 ms over the last section's
1.344–1.352 s on one run.

## Branch `scoreboard3`: the wide rename, jkd's memory with a graph and test sources exact, re-measured on `c5a9e5d6` (2026-12-08, JK-9A06T, JK-GAK9C, JK-5DT3Z)

The workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB), every run under the heavy and self-host locks
with another branch's gate between runs, the pack assembled at `c5a9e5d6`, the 1-minute load beside
each run; every run checked: each rename proven and `build -S` after it passing, each test run
`PASS`. jkd's own process (the parse helper apart) sampled at 5 Hz from `/proc/<pid>/status`.

**The Java-only arm moved.** `~/.jk` is now the Go jk (0.71.1), so `TestJavaRenameOldJk` could no
longer copy an installed Java jk (it failed at its setup: no `~/.jk/lib`). It now runs the released
Java-only jk the pack's own build pins (0.60.0) from a private copy of a build home, as `TestJVMTree`'s
old arm does (`JK_JVMTREE_OLD=<packs/java/build-home.sh dir>`). Earlier rows compared with whatever
Java jk was installed then (37.4 s on 2026-12-06).

**The wide rename on `main`** (`TestJavaRenameOnTree`, `JK_E2E_RENAMEBENCH=1`): 39.6 / 41.8 / 46.3 s
(load 4.8 / 6.0 / 5.2). The Java-only jk 0.60.0 (`JK_E2E_RENAMEBENCH=old`): 42.8 / 37.1 s (load 4.9 /
7.2), and its tree then fails to compile (`EngineTestSupport.java:63: no suitable method found for
sha256Hex(java.nio.file.Path)`), as before. The row is level within the spread; the ticket's 35 s is
not met.

**Where the 39–46 s go** (jkd's log, and a run with `JK_E2E_RENAME_PHASES`, which hands jkd
`JK_PHASES`): the build-first 24.0–27.8 s, the refresh after it 3.0–3.4 s (apply 1.2, link 1.7–1.9),
plan and edits 0.3 s, the check build 10.3–15.0 s, its refresh 0.8 s. In the build-first, planning
takes 1.2 s, then a chain of fixture compiles (host, core, client-io, resolver, engine) until
`server/engine:java:compile-test` starts at 4.8 s and runs 19.2 s, the last 11 s alone. Beside it ran
the tests of members no wanted member reads (`shared/core`'s 8.1 s and others: the `-m` closure
compiled every dependency's tests, JK-D7NNS). The check build is incremental: plan 0.7 s, the main
chain recompiled for the renamed method (host, core, client-io, io, then `server/engine` 3.2 s), then
engine's tests 2.9 s.

**The change**: `BuildRequest.MembersOnly` keeps of the plan the named members' actions and those
they consume (`pack.PlanRequest.Want`, a reachability prune over the action graph, no language in
it); the refactor engine's builds of a member scope set it (`TestKeepConsumed`, and
`TestRenameBuildsWhileIndexing` checks the build-first asks for it). Engine's test compile then starts at
3.9 s and takes 18.9 s.

| pair (load base / branch) | rename | build-first | refresh after it | check build |
|---|---|---|---|---|
| 1 (4.8 / 6.0) | 38.9 → 40.0 s | 24.3 → 23.9 s | 3.0 → 3.3 s | 10.3 → 11.2 s |
| 2 (5.9 / 7.8) | 46.1 → 39.4 s | 26.6 → 23.8 s | 3.2 → 2.9 s | 15.0 → 11.3 s |
| 3 (6.7 / 6.7) | 39.8 → 38.3 s | 24.1 → 23.0 s | 3.0 → 2.9 s | 11.4 → 10.9 s |

The build-first is 0.4–2.8 s shorter in every pair (all six `main` runs of the session: 24.0–27.8 s;
the branch's four: 22.8–23.9 s); the rename's wall moves within its spread. **The 35 s target is not
met**: 23 s of build-first (19 s of it javac on 1,236 test files, attribution, Error Prone, Lombok and
the facts listener) plus an 11 s check build leave no room under 35 s without a faster javac on
`server/engine`'s tests. What is left that is not javac: the 3 s refresh (JK-7AGYB; applying the
reports that land during the build-first's last 11 s would take about 0.7 s off it, not tried).

**jkd's memory with a graph** (JK-GAK9C, `main`):

| run | jkd's peak: RSS (anon, file) | over 200 MiB |
|---|---|---|
| `TestSelfHostJavaTree`, `JK_E2E_SELFHOST_GRAPH=1`, 2 runs | 262 (232, 30) / 253 (187, 65) MiB: the first index's end 246–262, the background compile's refresh 253–254 | 2.4 / 2.7 s of 265 s |
| `TestJavaTestsExactCost`, `ALONE`, 2 runs + 3 in pairs | 330–343 MiB (anon 270–293) | 11.4–13.6 s |
| `TestJavaRenameOnTree`, 3 runs | 298–310 MiB | 8.8–10.0 s |
| idle | no graph 82–99 MiB between builds; graph loaded, linker dropped 119–122; after the idle unload 97–104 | |

At the tests-exact peak (`JKD_HEAP_PEAKS`; the heap 233 MiB, 137 MB of it live at the last
collection): a base rebuilt in four segments at once 41 MB (`gbuild.edge` 31), a refresh's
syntactic parse of two files 29 MB (tree-sitter's node arenas; one parse of a 12 KB Java file
allocates 26–34 MB), the reports' facts put 18 MB, the linker's replace 15 MB. With the default
GOGC the heap runs to about twice the live set, so under 200 MiB of RSS needs a live set near 80 MB
through every refresh, or a lower GC goal there, which the owner declined on 2026-12-05 (JK-B5FPE:
-50 MiB for +8 % refresh walls). **Tried, not kept**: sizing a segment's edges and endpoint set from
its files' counts up front cut `BenchmarkCompactOnDisk`'s allocations 16 % (1.39 → 1.17 GB) at the
same wall, but raised the tests-exact peak in three alternated pairs (331–340 → 346–355 MiB): four
segments then hold their full arrays at once. The target is not met; the byte budget across
workspaces (the ticket's third item) is not started: `MaxLoaded` still counts graphs.

**Test sources exact** (JK-5DT3Z, `TestJavaTestsExactCost`, `ALONE`, 2 runs on `main`, then 3
alternated pairs): first answer 6.7–6.8 s, everything exact 33.6–36.7 s after it (45 s met), level
between the arms. The tree's peak while the tests turn exact 2,137–2,791 MiB against those runs'
cold `build -S` at 1,880–2,560 (JK-SFS3G). For the 10 s item (JK-HZ4AQ): the question `usages
Hashing.sha256Hex(Path)` touches `server/engine`, whose test compile alone is 18.9–19.2 s on this
machine, so no grading of the answer's coverage brings its members to exact within 10 s.

## Branch `ci-graph`: what Java graph facts cost a compile, re-measured (2026-12-08, JK-XVXM4)

The compile's `jk:graph` report against none (`JK_GRAPH_FACTS=0` in jkd's environment writes every
report empty; a measurement aid, unkeyed), on tip `2bbdc786`, as alternated runs from fresh homes,
every run under the heavy lock (and the self-host lock for jk's tree), success checked (exit 0 and
the steps' `ok`). The workstation (24 threads, 30 GiB) had other workers beside it: the one-minute
load is beside every row. The compile now runs in the pack host (`PackHostMain`), so its peak is the
"javac" figure of 2026-11-28.

**jk's own tree** (`TestJavaFactsCost`, `JK_E2E_FACTSBENCH_MODES=on,off,on,off` then
`off,on,off,on`; `build -S`, 49 reports, 97 MiB with facts). The ABI edit follows a graph question
(the test asks one), so with facts jkd also refreshes the graph from the reports during it.

| run | facts | cold wall | cold tree CPU | cold pack host CPU, peak | load | ABI edit wall | ABI pack host CPU | ABI jkd CPU | load |
|---|---|---|---|---|---|---|---|---|---|
| 1 | on | 30.6 s | 149 s | 145 s, 2,363 MiB | 1.5 | 9.5 s | 57 s | 14 s | 4.2 |
| 2 | off | 28.8 s | 139 s | 135 s, 1,889 MiB | 4.6 | 8.9 s | 57 s | 3 s | 6.1 |
| 3 | on | 30.4 s | 149 s | 146 s, 1,885 MiB | 4.8 | 8.9 s | 48 s | 13 s | 7.0 |
| 4 | off | 42.8 s | 168 s | 164 s, 1,971 MiB | 7.0 | 9.1 s | 46 s | 3 s | 11.6 |
| 5 | off | 30.8 s | 134 s | 130 s, 2,048 MiB | 5.6 | 7.4 s | 41 s | 3 s | 5.2 |
| 6 | on | 29.5 s | 138 s | 135 s, 2,600 MiB | 6.4 | 10.8 s | 78 s | 13 s | 5.7 |
| 7 | off | 27.7 s | 136 s | 133 s, 1,792 MiB | 5.9 | 7.2 s | 39 s | 3 s | 5.6 |
| 8 | on | 28.9 s | 137 s | 133 s, 2,146 MiB | 5.0 | 8.1 s | 39 s | 13 s | 5.0 |

**guava** (`TestSessionSeries/guava`, jk arm, `JK_E2E_SESSION_JK_ENV=JK_GRAPH_FACTS=0` for off;
cold build after a warm-up, so no download; the tree's peak is the pack host and a javadoc worker):

| run | facts | cold wall | cold tree CPU | cold tree peak | load | signature edit wall | CPU | load |
|---|---|---|---|---|---|---|---|---|
| 1 | on | 26.7 s | 122 s | 1,380 MiB | 4.1 | 8.00 s | 47 s | 4.0 |
| 2 | off | 25.4 s | 116 s | 1,484 MiB | 2.4 | 7.37 s | 45 s | 3.4 |
| 3 | on | 27.9 s | 121 s | 1,473 MiB | 3.6 | 9.02 s | 47 s | 5.0 |
| 4 | off | 25.6 s | 116 s | 1,417 MiB | 2.8 | 7.64 s | 48 s | 3.5 |

**Reading.** Facts cost a cold build 1–7 % wall and about 5 % CPU today. On jk's tree the median
cold build is 30.0 s with facts and 29.8 s without (28.8 s with run 4, at load 7, left out), and the
pack host's CPU is 140 s against 133 s (+5 %). guava takes 27.3 s against 25.5 s (+7 %) and 121.5 s
of CPU against 116 (+5 %); its runs with facts also had the higher loads. Memory: the pack host's
cold peak on jk's tree averages 2,249 MiB against 1,925 (+320 MiB), but the ranges overlap
(1,885–2,600 against 1,792–2,048) and guava's tree peak does not move. So a few hundred MiB is the
upper end, below the +450 MiB of 2026-11-28. An edit looks dearer: jk's ABI edit takes 9.3 s
against 8.2 s (+14 %), but with facts jkd also refreshes the graph from the reports during it
(13–14 s of jkd CPU against 3), because a question had been asked. guava's signature edit, with no
graph, takes 8.5 s against 7.5 s at the higher loads, and its CPU does not move (47 s against
46.5). Against 2026-11-28 (+6–11 % cold wall, +8 % CPU) the cost is the same or a little lower,
and the memory cost is within this machine's noise. No setting was built: the ticket decides one
on these figures. With this branch, CI no longer pays for the after-build refresh on a workspace
nobody asked about.

## Branch `restate`: jkd's memory with a graph held to the owner's bar of 2026-12-08; the question's members first, checked (JK-GAK9C, JK-HZ4AQ, JK-5DT3Z)

The workstation (24 CPUs, 30 GiB), the pack assembled at `c84aff4f`, every run under the heavy and
self-host locks with other workers' jobs beside it, the 1-minute load beside each.

**The bar.** The owner replaced "jkd under 200 MiB at every instant" with: idle with a graph loaded
under 150 MiB; a burst above 200 MiB lasts under 15 s and stays under 350 MiB; within 20 MiB of the
no-graph level once unloaded (met before, unchanged). The graph benches now sample jkd's own process
at 5 Hz themselves (`e2e/graphburst_test.go`, test harness only) and record `<bench>.jkd-peak`,
`<bench>.jkd-over-200` (seconds above 200 MiB in the bench's window) and `<bench>.jkd-idle`;
`e2e/perf-budgets.toml` holds them and the bench fails over a max (`graphMemGate`).

| bench (runs) | peak | over 200 MiB | idle with the graph loaded |
|---|---|---|---|
| `TestJavaTestsExactCost`, `ALONE` (te1, te2, te4; load 4.0-6.5) | 340 / 326 / 327 MiB | 11.6 / 11.6 / 12.0 s (longest stretch 2.6-2.8 s) | 145 / 146 MiB 20-30 s after the last question; 176 MiB over 20-110 s (te4) |
| the same, at load 14-21 (te3, not evidence) | 377 MiB | 16.2 s | 184 MiB over 20-110 s |
| `TestJavaRenameOnTree` (rn1, rn2, rn3; load 5-8) | 305 / 309 / 317 MiB | 8.0 / 7.6 / 8.0 s | 157 MiB 20-30 s after the rename; 214 / 218 over 20-110 s (rn3: anon 119 → 187, file 30-31) |
| `TestSelfHostJavaTree`, `JK_E2E_SELFHOST_GRAPH=1` (sh1, sh2; whole run from the first question) | 256 / 258 MiB | 2.4 / 2.4 s | 105 / 104 MiB after the last build's refresh |

The walls were level with `scoreboard3`'s: first answer 6.8-7.2 s, everything exact 36-37 s after
it; the rename 42.8 / 39.7 s; self-host cold 30.1 s.

**Met:** the bursts (peak and duration) in every quiet run. **Not met: idle.** With no job and no
question, jkd's anonymous memory grows about 1 MiB a second for 50 s after the last question and
stays there: te4 at 20 s 129 MiB (anon 99, file 29), 40 s 149, 60 s 169, 70-110 s 176 (anon 146,
file flat at 29). After the rename the same climb ends at 214-218. `scoreboard3`'s 119-122 MiB was the
self-host run's state after a build's background refresh (the graph loaded, its cold linker
dropped), which reads 104-105 here; the window before the 2-minute idle unload, the linker held, had
not been measured. Its cause is not found (to file).

**Budgets set:** peak 350 MiB and over-200 15 s for tests-exact (the bar; readings 326-340, 11.6-12.0);
rename 350 MiB and 12 s (305-317, 7.6-8.0); self-host with a graph 300 MiB and 5 s (256-258, 2.4);
idle 150 MiB for all three (the bar): the tests-exact and rename benches fail on it today. In graph
mode the self-host run's no-op, body and ABI `jkd-peak` read 139-159 MiB against their 110 MiB
budgets, which are set for the run without a graph (the perf job's).

**The question's members first (JK-HZ4AQ): not true for a first question.** `ensureFor` sets the
run's first members from the question only when it starts a run; a question whose refresh is a
first index (jk's tree) starts the run from inside the index (`early`), and the view adopts it
without asking which members the question touches, so one build of every member follows. A probe
test of the early path (members m, touched, and n): first build `[m n]`, want `[m]`; the later path
(graph indexed, then the question) builds `[m]` first. On jk's tree jkd's log shows one build of 48
members and no "of the question's members" line. Not changed here (no scheduler change was in scope).

### Both closed on the same branch (2026-12-09)

**The question's members first, on a first question too (JK-HZ4AQ).** The view that adopts the
compile its first index started now sets the touched members as a run of its own does, and `run`
reads them under the lock once released (`TestTestsCompileEarlyQuestionMembersFirst`: first build
`[m]` then `[m n]`, on the first-index path and on the indexed one; it fails without the change).
On jk's tree jkd's log now shows "background test compile of the question's members, members 16"
then the build of all 48.

**jkd's idle growth: the lease sampler's garbage.** Heap profiles and `MemStats` (`JKD_PPROF`, at
15, 25, 45, 75 and 105 s after the last question, on a private daemon): the live heap after each
collection stays near 90 MB, but TotalAlloc rose 1.6-1.8 MB/s with no job and no question, and
HeapReleased fell 166 → 93 MB as that garbage faulted back, page by page, the heap the idle pass had
returned 10 s after the last job (`returnFreed`), up to the next collection's goal (NextGC 170 MB);
two collections in 90 s. The allocations over that window, past pprof's own: `proc.Leases.Sample` →
`LiveRSS.TreeRSS` → `statFields` (`os.ReadFile`, `strings.Fields`): every two seconds, for every
held lease (the pack host keeps one for its 10 minutes), every process's stat on the host read with
fresh strings, 8,300 allocations a call on this machine. The graph's mapped-pages trimmer was not it
(file-backed pages flat at 29-30 MiB throughout). `TreeRSS` now reads `/proc` into reused memory
(`getdents64` and `openat` on a reused buffer): 1 allocation a call
(`TestTreeRSSReadsTheTreeWithoutGarbage`, also against a plain reading of every stat).

Alternated rotations (`TestJavaTestsExactCost`, ALONE; base `cbf8c947`, fix1 `83875808` the order,
fix2 `a7b49025` both; two rotations at load 4.8-8.5, the others at load 15-34 from other workers'
runs, listed apart):

| run (load) | first answer | everything exact | jkd peak | over 200 MiB | idle 20-110 s |
|---|---|---|---|---|---|
| base 1 / 2 / 4 (5.5 / 5.7 / 4.0) | 6.9 / 6.8 / 6.8 s | 37 / 34 / 36 s | 391 / 346 / 354 MiB | 12.4 / 12.0 / 11.4 s | 190 / 186 / 194 MiB |
| fix1 1 / 2 (6.4 / 5.2) | 7.2 / 6.8 s | 37 / 37 s | 313 / 359 MiB | 10.2 / 12.0 s | 193 / 199 MiB |
| fix2 1 / 2 (4.8 / 8.5) | 6.8 / 6.9 s | 37 / 36 s | 327 / 324 MiB | 12.2 / 10.8 s | **125 / 126 MiB, flat** |
| loaded: base 3 (17), fix1 3 (34), fix2 3 / 4 (15 / 15) | 8.2; 14.4; 7.5 / 8.1 s | 42; 60; 44 / 46 s | 349; 356; 357 / 362 | 12.4; 23.2; 15.8 / 12.4 | 180; 202; 122 / 125 |

The first answer and everything-exact are level; the idle level falls from 180-202 to 122-126 MiB
and stays flat (anon 92-96, file 30). The wide rename (`TestJavaRenameOnTree`, two pairs, load 2-12):
base peak 291 / 285 MiB, 6.0 / 6.0 s over 200, idle 211 / 211; fix2 287 / 277 MiB, 7.8 / 6.6 s,
idle **138 / 145, flat**; walls 53.3 (load 9) / 39.1 against 39.4 / ~39 s. The self-host run with a
graph on fix2 (two runs): peak 260 / 262 MiB, 2.4 / 2.8 s over 200, idle after the last build 113.

**Still at risk: the peak.** Over all thirteen tests-exact runs the peak reads 313-391 MiB on both
sides of the change, six of them over 350 (three at load 4-6); the bar holds in the median, not in
every run. Its causes are as `scoreboard3` found them (a base rebuilt in four segments, a refresh's
parse, the reports' facts at the default GC goal). So `graph.tests-exact.jkd-peak` in
`e2e/perf-budgets.toml` is a tripwire at 400 MiB, not the bar: the owner's bar is 350 MiB, missed in
about half the runs before and after this branch, and JK-GAK9C stays open on it. Every other budget
stays at the bar.

The graph-mode self-host steps now record `selfhost.graph.<step>` with budgets of their own
(`e2e/perf-budgets.toml`); the no-graph `selfhost.*` entries are the perf job's alone.

## Branch `lazy-facts`: graph facts apart from the compile, once on disk; graphs only for graph-active workspaces (2026-12-09, JK-DCG89, JK-8W9X2)

`TestLazyFactsMeasure` (`e2e/lazyfacts_measure_test.go`, `JK_E2E_LAZYMEASURE=<dir>
JK_E2E_NETWORK=1 JK_E2E_SELFHOST=1`), the same file on both arms: base is the spike `687eb099` on
`91caa52b`, new is the branch tip `9f9f02fe`; alternated base, new, new, base from fresh homes, each
under the heavy and self-host locks, success checked (`"status":"succeeded"`). Per project: a cold
`jk build -S`, the bytes under the home and under `target/` after it, the first graph question (`jk
code usages`: `Hashing.sha256Hex` on jk's tree, `ImmutableList.of` on guava), the graph service's
fragment blobs, an ABI edit's build (a public method added to `Hashing.java` / `Strings.java`) and
the question after it. Workstation: 24 threads, 30 GiB, other workers beside it; the one-minute
load in brackets.

| project | arm | cold build | first question | ABI edit build | question after | target/ after the build | fact bytes under target/ | home cache |
|---|---|---|---|---|---|---|---|---|
| jk | base | 30.3 s (2.8) | 6.8 s (3.6) | 8.2 s (3.5) | 0.6 s | 434.0 MiB | 194.6 MiB (reports 97.3, state copies 97.3) | 551.4 MiB |
| jk | new | 29.8 s (4.5) | 6.8 s (4.7) | 8.6 s (4.7) | 0.6 s | 239.4 MiB | 0 | 551.4 MiB |
| jk | new | 29.2 s (4.5) | 6.8 s (5.7) | 8.2 s (5.7) | 0.6 s | 239.4 MiB | 0 | 551.4 MiB |
| jk | base | 31.9 s (4.6) | 8.2 s (6.8) | 9.2 s (6.8) | 0.6 s | 434.0 MiB | 194.6 MiB | 551.4 MiB |
| guava | base | 26.0 s (3.7) | 6.1 s (4.6) | 8.7 s (4.4) | 0.3 s | 89.8 MiB | 47.8 MiB (23.9 + 23.9) | 84.2 MiB |
| guava | new | 26.7 s (4.2) | 6.2 s (3.9) | 7.9 s (3.8) | 0.3 s | 42.1 MiB | 0 | 84.2 MiB |
| guava | new | 26.2 s (5.4) | 6.1 s (4.8) | 7.6 s (4.5) | 0.3 s | 42.1 MiB | 0 | 84.2 MiB |
| guava | base | 32.4 s (6.9) | 6.1 s (16.0) | 9.6 s (16.2) | 0.3 s | 89.8 MiB | 47.8 MiB | 84.2 MiB |

- **Facts exist once.** On jk's tree the facts were three copies (97.3 MiB in the compile's cache
  record, the report under `target/`, the state copy `graph-facts.jsonl` under `target/`: 292 MiB);
  now one, the report's own cache record (97.3 MiB, the home cache's size is unchanged because the
  bytes moved from the compile's record to their own). No fact byte under any `target/` after a
  build, the ABI edit's incremental build, or a test compile (asserted: `noFactsUnder` in
  `e2e/javagraph_test.go`).
- **Nothing slower.** Cold build, first question (cold index in both arms: neither tree is under
  the old 2,000-file bound for an unasked first index, and the new arm has none at all), the ABI
  edit and the question after it are within the run-to-run spread.
- **The graph's second copy.** A graph-active workspace still keeps the graph service's own
  per-file fragment blobs in the shared CAS (marked under `<home>/graph/owned`), converted from the
  report: jk's tree 6,851 blobs, 71.5 MiB beside the 97.3 MiB facts record; guava 3,249 blobs, 37.0
  MiB beside 23.9. `<home>/graph` itself (tables, snapshot, frozen linker) is 246.5 MiB on jk's tree
  in both arms; guava 76.6 (base) and 93.4–94.2 MiB (new), not explained yet. Only a graph-active
  workspace has either, and both go 14 days after its last use.

**Tests exact** (`TestJavaTestsExactCost`, `JK_E2E_TESTSEXACT=1`, jk's tree, alternated the same
way): the first question, then the background test compile until the answer is exact.

| arm | first question | exact after | daemon tree CPU | tree peak | load |
|---|---|---|---|---|---|
| base | 6.7 s | 36.9 s | 178 s | 2,383 MiB | 3.8 |
| new | 6.8 s | 39.7 s | 225 s | 2,467 MiB | 6.9 |
| new | 6.8 s | 36.9 s | 190 s | 2,388 MiB | 6.5 |
| base | 6.7 s | 36.5 s | 176 s | 2,347 MiB | 5.0 |

Re-run after the rebase onto `134340d3` (base `5c83148e`, new `a672a348`) as alternated pairs at
equal load: each run starts once the one-minute load is under 3 (2.6–3.0 at every start; the load
during the run in brackets).

| pair | base exact after | base tree CPU | new exact after | new tree CPU |
|---|---|---|---|---|
| 1 | 35.2 s (4.7) | 176 s | 36.6 s (4.3) | 177 s |
| 2 | 36.8 s (4.0) | 185 s | 36.6 s (4.6) | 182 s |
| 3 | 34.4 s (4.2) | 168 s | 35.1 s (5.1) | 178 s |
| 4 | 34.0 s (4.7) | 166 s | 36.1 s (4.6) | 181 s |

The first answer is 6.7–6.8 s in every run. The 39.7 s reading was load: at equal load the new arm
takes 36.1 s on average against 35.1 (+1.0 s, 3 %) and 180 s of tree CPU against 174, the ranges
overlapping (34.0–36.8 against 35.1–36.6). A small cost, not noise-proof either way; the
likely place is the graph reading each test compile's report from the cache record instead of a
file under `target/`.

## Branch `gate-selfhost`: self-host correctness in the merge gate, its timings once per batch (2026-12-09, gate plan item 12)

`TestSelfHostJavaTree` has two modes. By default (`JK_E2E_SELFHOST=1`, the gate's `selfhost`
stage, now a lane beside the others) it runs the correctness legs and records no metric: the
translator's rewrite, the lock, the cold build `-S` with its outputs and no tests' JDK, the warm
no-op from the plan cache, the body edit compiling `shared/host` alone, the ABI edit compiling at
least 40 members. With `JK_E2E_SELFHOST_PERF=1` (`scripts/ci/selfhost-perf.sh`, and CI's self-host
job) it also runs the settled no-op (3 s later), the forced 15 s host idle-out, the no-op and body
edit after it, and records every step's wall and peaks for `e2e/perfgate`. The plan cache after an
idle-out stays proven per merge by `TestJavaPlanCacheAfterIdleOut` in the suites.

The stage alone, `scripts/ci/gate.sh selfhost` on the workstation, one run each, back to back
under the heavy lock: before (origin/main's test and gate) 74 s at load 6.3; after 51 s at load
5.3; the mutated run below 45 s. Inside the merge gate it now runs beside the suites, off the
critical path.

The performance run on `64a8c6a7` (`selfhost-perf.sh origin/main~6`, load 5.7 at its start, 68 s;
every budget ok against the real budgets file): cold 30.45 s and 2,207 MiB tree peak, no-op
0.13 s, body edit 0.22 s, body edit after the idle-out 1.37 s, ABI edit 8.18 s and 1,453 MiB.

Proofs. The interface token of an action input made constant (`internal/pack/exec.go`, `token =
"interface:"`): the gate's stage fails, "an ABI edit in shared/host recompiled 1 members, want most
of the tree". `selfhost.noop.wall`'s max lowered to 0.01 s in a copy of the budgets
(`JK_PERF_BUDGETS`): the batch run fails "over budget by 1172.3%" and ends "FAILED over
275a1141..64a8c6a7, 8 commits: the regression is among these commits".

## Branch `tk-ci-scripts`: the gate's batch tier, and the self-host floor after the Java cut (2026-12-09, JK-H988W, JK-XS6Z7, JK-84K1E)

**The floor.** After the Java tree's cut to 46 modules, `TestSelfHostJavaTree` on the 24-thread
workstation (branch `gate-java-10c`'s measurement): cold 23.0–23.5 s, ABI edit 6.2–6.9 s (29.5 s
and 7.4 s before the cut). No budget in `e2e/perf-budgets.toml` was moved: `selfhost.cold.wall`
stays 48 s and `selfhost.abi-edit.wall` 14 s, about twice the floor.

**`selfhost-perf.sh`'s three paths**, a scratch `JK_SELFHOST_PERF_DIR`, under the heavy and
self-host locks, the workstation shared with other agents:
- the first run, no recorded tip (`gate.sh --tier batch perf` on `860e293a`, load 25 at its start,
  70 s): "covers 860e293a (no earlier run recorded)", every budget ok, `last-tip` written
  (cold 30.5 s at load 23, ABI edit 9.25 s);
- a failing run on the next commit with `selfhost.noop.wall`'s max at 0.01 s in a copy of the
  budgets (`JK_PERF_BUDGETS`): "FAILED over 860e293a..8cbeac7a, 1 commits", `last-tip` unchanged;
- the same commit with the real budgets (load 5.6, 62 s): passed over the same range, `last-tip`
  moved to `8cbeac7a`. Cold 25.2 s and 1,919 MiB tree peak, no-op 0.12 s, body edit 0.21 s, body
  edit after the idle-out 1.52 s, ABI edit 6.9 s and 1,306 MiB.

`perfgate -measured` printed those 9 rows and "43 other budgets were not measured by this run".

**The unit packages without `-short`** (`scripts/ci/units.sh`, the daily `units` job), on the
workstation under the heavy lock: 82 packages pass in 78 s at load 15–30 (`internal/graphsvc` 75 s,
`internal/graph` 36 s). `TestAnswersEqualOnTree` (35 s) and `TestSyntacticRecallOnRepository` (22 s;
methods recall 90.8 %, precision 76.1 %; functions 99.0 % / 97.8 %) pass.

**The quarantine file.** A flaky class in a scratch copy of the tree (failing every other attempt):
after its second pass on a re-run, the pinned jk wrote `packs/java/jvm/.jk/test/quarantine.toml`
while `packtests` itself was green (jk test rc 0). With main's scripts the gate failed "the gate
changed the working tree: ?? packs/java/jvm/.jk/test/"; now `java-pack-tests.sh` prints "the pinned
jk quarantined flaky classes …: cc.jumpkick.host.QuarantineProbeTest; removed …" and the gate
passes; a planted file is removed before the run, named the same way.

## Branch `tk-gradle`: an unmodified Gradle build, jk against plain Gradle (2026-12-09, JK-WDCSX)

The project is `e2e/testdata/gradlebuild` (`core` and `app`, 3 JUnit 5 tests) with the Gradle 9.7.1
wrapper from `packs/gradle/test-seed.sh`'s seed, offline, JDK temurin-25.0.4.1, on the workstation.
Each arm has its own copy of the project; `HOME`, `user.home`, `GRADLE_USER_HOME` (the seed's
`modules-2` and a wrapper distribution laid as a link to the installed Gradle) and the jk home are
private directories under `/var/tmp`, and `PATH` holds only the bench's `jk` and `/usr/bin:/bin`.
Five alternated pairs (jk, Gradle, jk, Gradle …), each run's exit status and its success line
(`Build successful`, `BUILD SUCCESSFUL`) checked before its time was kept, under `flock
/var/tmp/jkd-heavy.lock`; `uptime` before: load 0.68, during 1.7–2.4. Plain Gradle is
`./gradlew --offline --console=plain build`, jk is `jk build --offline --no-ansi`.

- **Cold:** no `build/` or `.gradle/`, a new jk home (jkd stopped and its home deleted), and Gradle's
  daemon stopped (`./gradlew --stop`) before each arm.
- **No-op:** the next run, nothing changed. Gradle's daemon is warm in both arms.
- **Comment edit:** a comment appended to `core/src/main/java/com/acme/core/Greeter.java`.
- **Code edit:** a method added to the same class (its class file changes).

| | cold | no-op | comment edit | code edit |
|---|---|---|---|---|
| Gradle | 3.76, 3.64, 3.68, 3.63, 3.61 s | 0.44, 0.40, 0.40, 0.40, 0.40 s | 0.41, 0.40, 0.41, 0.40, 0.40 s | 0.98, 0.98, 0.99, 0.99, 0.98 s |
| jk | 3.77, 3.65, 3.66, 3.64, 3.66 s | 0.01 s each | 1.00, 1.01, 1.01, 1.01, 1.02 s | 0.99, 1.00, 1.00, 1.01, 1.00 s |

**Reading.** jk wins the no-op (0.01 against 0.40 s: Gradle configures the build and checks every
task even when its daemon is warm). Cold and the code edit are even within 0.05 s: jkd's start,
the tree's digest and the reports' storing are hidden by Gradle's own time. **The comment edit is a
loss of 0.6 s**, every pair: Gradle recompiles `core`, finds the class file unchanged and keeps both
test tasks up to date, while under jk the test reports (store `files`) were cleared before the run,
so Gradle runs both projects' tests again (1.0 s, the same as a code edit). Keeping the reports by
digest wins it back but would read a report a failed compile left behind as the run's; JK-QRDJS.

## Branch `tk-ts-build`: a TypeScript package, jk against npm's own commands (2026-12-10, JK-WJTE3)

The project is a TypeScript package of 8 sources and 8 Vitest files (one test each), built by its
own `tsc -p tsconfig.json` into `lib/` and tested by `vitest run`, with the lock of
`packs/node/test-seed.sh`'s seed (TypeScript 7.0.2, Vitest 5.1.2), on Node 24.15.0 and npm 11.13.0,
offline (`npm_config_offline=true`, each arm a private copy of the seed's npm cache), on the
workstation, binaries of the branch's base `16672451` plus the branch's work tree. Each arm has its
own copy of the project; `HOME`, `XDG_*`, `TMPDIR`, the npm cache and the jk home are private
directories under `/var/tmp`, and `PATH` holds only the bench's `jk`, Node's directory and
`/usr/bin:/bin`. Five alternated pairs (jk, npm, jk, npm …), each run's exit status checked and jk's
`Tests passed` line before its time was kept, under `flock /var/tmp/jkd-heavy.lock`; `uptime`
before: load 1.73, during 1.5–2.3. npm's arm is what a person runs: `npm ci && npm run build &&
npm test` cold, `npm run build && npm test` after it; jk's is `jk test --no-ansi` (install, build,
tests).

- **Cold:** no `node_modules`, no `lib/`, a new jk home (jkd stopped and its home deleted).
- **No-op:** the next run, nothing changed.
- **Edit:** a comment appended to `src/m3.ts`, twice (two rows each pair).

| | cold | no-op | edit | second edit |
|---|---|---|---|---|
| npm | 1.07, 1.08, 1.08, 1.10, 1.08 s | 0.54, 0.54, 0.54, 0.54, 0.55 s | 0.59, 0.58, 0.56, 0.56, 0.58 s | 0.58, 0.57, 0.58, 0.58, 0.58 s |
| jk | 1.20, 1.17, 1.17, 1.19, 1.19 s | 0.02 s each | 0.63, 0.62, 0.63, 0.62, 0.63 s | 0.62, 0.62, 0.62, 0.63, 0.62 s |

**Reading.** jk wins the no-op (0.02 against 0.54 s: npm runs `tsc` and Vitest again). **Cold is a
loss of 0.1 s** (jkd's start, the tree's digest, storing `lib/` and the report) and **the edit a
loss of 0.05 s**: jk runs `vitest related src/m3.ts` (1 of 8 files), and Vitest's walk of the
module graph for it takes 0.36 s against 0.31 s for this fixture's eight one-line files run whole
(measured apart, three runs each: `npm test` with jk's reporters 0.31 s, the related run 0.36–0.37
s). The selection pays where tests cost more than the walk: on nest it ran 53 of 364 files in
5.6 s against 22–23 s (`docs/design/typescript.md` section 5).

Re-measured after the tests were made to follow the build as a declared edge (the same day, same
recipe, load 7.9–9.3 falling from other work): cold jk 1.18–1.21 s against npm 1.08–1.10 s, no-op
0.02 against 0.54–0.56 s, edit 0.63–0.65 s against 0.58–0.60 s (one npm outlier, 0.70 s). Unchanged
within the noise: the member's directory lock already ran the two one after the other, and the build
was first in most runs; the edge only fixes that order.

## Branch `tk-perf-budget`: the small builds' walls measured alone (2026-12-10, JK-RJZX4)

**Cause.** `go.tiny.first-build.wall` (max 30 s, or 1.5 × `go.tiny.first-build.go-alone.wall`)
was taken by `TestTinyBuild` inside the parallel suite. On CI's four-CPU runners (the network and
java jobs, every test passing) jk's first build ran first, then three short builds (about 6 s),
then go alone, each window getting the share of the CPUs the tests beside it left:

| run, job | jk | go alone | limit | load at each | verdict |
|---|---|---|---|---|---|
| 48452584166, network | 36.7 s | 24.3 s | 36.48 s | 31.6 / 29.1 | red by 0.6% |
| 48467905100, network, no relevant change | 52.2 s | 50.2 s | 75.4 s | 28.3 / 30.1 | ok |
| 48506277481, java pack | 62.8 s | 40.2 s | 60.37 s | 32.0 / 28.8 | red by 4.0% |

The test had waited 7.6, 2.4 and 11.2 minutes for its slot, so it ran in the thick of the suite.
The same suite measured `go.tiny.second-build.wall` and `java.single-module.first-build.wall`
(30.3 s at load 29 against 60). No other budget with a wall is measured in a CI job's parallel
suite: `rename.wide.wall`, `jvmtree.*.wall` and `selfhost.graph.*` are opt-in benches, and the
self-host walls run alone in `scripts/ci/selfhost-perf.sh`.

**Fix.** The three are measured by `e2e/walls_test.go` (`TestWallGoTiny`: the first build, go alone
right after it, the second build; `TestWallJavaSingleModule`), which runs only with
`JK_E2E_PERF=1`, and that runs every test of the package alone. `scripts/ci/e2e.sh` runs them as a
step of their own before the parallel suite; `TestTinyBuild` and `TestJavaSingleModule` keep the
behaviour, and `TestTinyBuild` no longer takes a cold Go cache of its own nor runs go alone (0.7 to
1.1 s here with the suite's cache warm, about 8 s before).

**Reproduction** on the workstation, everything under `taskset -c 0-3`, under the heavy lock;
beside: `go test ./e2e ./packs/java/...` in a loop (pack assembled, stores seeded), the measured
runs started 90 s into it and the four arms interleaved run by run. A run is red when jk is over
1.5 × go alone: the ratio is what decides on a runner where go alone takes over 20 s; here go alone
took 4 to 23 s, so the 30-s floor would hide it (`perfgate -scale 0.1` gives the same verdicts).
"Second pass" is the mutation: jk's `go:build` action first does the same `go install` into a
throwaway cache (a patch to `internal/gopack/plan.go`, not committed).

| arm | runs | red | jk / go alone |
|---|---|---|---|
| main's `TestTinyBuild`, beside the suite | 24 | 0 | 0.36-1.29 |
| main's `TestTinyBuild`, second pass, beside | 12 | 10 | 0.85-2.73 |
| `TestWallGoTiny` (back to back), beside | 12 | 1 | 0.79-1.50 |
| `TestWallGoTiny`, second pass, beside | 12 | 8 | 1.39-2.29 |
| `TestWallGoTiny`, alone | 12 | 0 | 0.86-1.08 |
| `TestWallGoTiny`, second pass, alone | 10 | 10 | 1.57-1.61 |
| main's `TestTinyBuild`, alone | 6 | 0 | 1.01-1.04 |

Beside the suite the measure flips both ways: a clean build red once in 12 even back to back, a
build doing a second pass green in a third of the runs. Alone it holds a clean build at 0.86-1.08
(jk 3.86-4.11 s, go alone 3.75-4.72 s, load 5-11 from other work) and fails every second pass.
Unproven until CI: ten runs of the jobs without a budget failure.

## Branch `tk-budget-policy`: the budgets as limits, set from a series (2026-12-10, JK-QPT8Q)

**The series.** Five alternated pairs on the 24-thread workstation, on `f3aee7e0`, each arm under
the heavy lock and started only at a 1-minute load under 2: `scripts/ci/selfhost-perf.sh` (jkd,
`TestSelfHostJavaTree` in its performance mode), then `TestSelfHostJavaOnly` (the Java-only jk
0.60.0 the build home pins, the same tree and steps). Figures per pair, p1 to p5 (load at the step):

| metric | p1 | p2 | p3 | p4 | p5 | worst |
|---|---|---|---|---|---|---|
| `selfhost.cold.wall` | 23.84 (5.0) | 24.22 (2.8) | 26.32 (6.1) | 24.69 (2.7) | 25.81 (3.3) | 26.32 s |
| Java-only cold | 35.25 | 32.92 | 35.10 | 32.57 | 32.08 | 35.25 s |
| `selfhost.cold.tree-peak` | 2,223 | 1,760 | 1,911 | 1,949 | 1,775 | 2,223 MiB |
| `selfhost.cold.jkd-peak` | 83 | 81 | 82 | 82 | 81 | 83 MiB |
| `selfhost.noop.wall` | 0.101 | 0.103 | 0.103 | 0.121 | 0.118 | 0.121 s |
| `selfhost.noop.jkd-peak` | 84 | 82 | 82 | 83 | 83 | 84 MiB |
| `selfhost.body-edit.wall` | 0.207 | 0.191 | 0.203 | 0.192 | 0.276 | 0.276 s |
| `selfhost.body-edit-after-idle.wall` | 1.311 | 1.341 | 1.482 | 2.735 (12.7) | 1.335 | 2.735 s |
| Java-only body edit, engine restarted | 4.01 | 3.88 | 3.94 | 4.07 | 3.83 | 4.07 s |
| `selfhost.abi-edit.wall` | 7.49 | 6.56 | 7.64 | 6.72 | 7.09 | 7.64 s |
| Java-only ABI edit | 7.83 | 7.88 | 8.31 | 7.87 | 7.59 | 8.31 s |
| `selfhost.abi-edit.tree-peak` | 1,633 | 1,517 | 1,177 | 1,301 | 1,685 | 1,685 MiB |

**The limits** (the owner's policy of 2026-12-10): the worst × 1.25, walls up to 0.1 s under 5 s and
0.5 s above, memory up to the next 50 MiB (the series' own proposal on the ticket rounded finer:
105 MiB, 0.15 s, 0.35 s, 9.6 s, 2,100 MiB).

| budget | old limit | series worst | new limit |
|---|---|---|---|
| `selfhost.cold.wall` | 48.0 s (ratio 1.25) | 26.32 s | 33.0 s (ratio 1.0) |
| `selfhost.cold.tree-peak` | 2,900 MiB | 2,223 MiB | 2,800 MiB |
| `selfhost.cold.jkd-peak` | 110 MiB | 83 MiB | 105 MiB |
| `selfhost.noop.wall` | 1.0 s | 0.121 s | 0.2 s |
| `selfhost.noop.jkd-peak` | 110 MiB | 84 MiB | 105 MiB |
| `selfhost.body-edit.wall` | 1.5 s | 0.276 s | 0.4 s |
| `selfhost.body-edit-after-idle.wall` | 3.0 s (ratio 0.75) | 1.482 s (pair 4 excluded) | 1.9 s (ratio 0.5) |
| `selfhost.abi-edit.wall` | 14.0 s (ratio 1.5) | 7.644 s | 10.0 s (ratio 1.0) |
| `selfhost.abi-edit.tree-peak` | 2,500 MiB | 1,685 MiB | 2,150 MiB |

The jkd peaks are not rounded up to 50 MiB (that would raise them from 110 to 150): 83 × 1.25 is
104, so 105 MiB. The body edit after the idle-out leaves out pair 4's 2.74 s: the run started quiet (load
1.77) but another agent's burst took the load to 12.7 during that step; the other four read
1.31-1.48 s. The ratios, judged only where a job measured the Java-only arm (CI's daily self-host
job): cold 1.0 (jkd's worst pair 0.82 of the Java-only jk), ABI edit 1.0 (worst pair 0.96: about
4% of room, and on four CPUs on 2026-12-02 jkd lost 11.0 s to 10.8 s, so this row may go red on a
hosted runner), after the idle-out 0.5 (worst pair 0.38). On the workstation the Java-only arm is
not measured and never fails the gate. The series ran no graph legs: the `selfhost.graph.*` limits stay as set on
2026-12-09. The `jvmtree.*` memory maxes are now the Java-only jk's recorded figure × 1.1 (what the
static `reference` and `tolerance` held), the same verdicts with the fields gone.

## Branch `tk-p2-java`: the offline guard test's 18 minutes were a queue (2026-12-10, JK-PK06R)

CI's network job reported `TestJavaGuardOfflineFormatFails` at 1,035 s and 1,101 s. Its own log
says where they went: `waited 16m52s` and `waited 17m34s for a slot`, then 23 s and 47 s of its
own (an online build of `langmixed`, the offline `format --check`, the offline guard); the guard's
refusal ("the formatters' jars are not in the store and this run is offline") took 473 ms there,
57 ms here (7.3 s for the whole test alone, `JK_E2E_NETWORK=1`, the tests' stores seeded by
`packs/java/test-seed.sh`). go test's figure for a parallel test adds its wait for a slot, and late
in a four-vCPU suite every test waits about as long: the product answers in under a second and the
test was never the job's long pole. By own wall (go test's figure less the logged wait) those are
`TestJavaNewEveryTemplate` (366 s, 661 s), `TestReleasePipeline` (517 s, 371 s), `TestSelfUpdate`
(508 s in the second run) and `TestNodeDownloaded` (80 s, 227 s); the template test also started
after waiting 715 s and 838 s, so it ends the job late. The harness now says each queued test's own
wall when it ends ("ran 3.62s after its slot (go test's figure adds the 6.84s it waited)", seen
with `JK_E2E_JAVA_PARALLEL=1`).

## Branch `tk-node-restore`: `node_modules` restored into another checkout (2026-12-10, JK-2ZB5B)

**The shape**, measured first (a scratch test, since deleted, through the action cache on btrfs,
three runs each; a restore into an empty place):

| | a generated tree: 30,000 files, 9,300 links | the seed's TypeScript tree: 1,129 files, 73 MB, 6 links |
|---|---|---|
| per-file CAS, staged copy and rename (`RestoreMapped`) | 1.31–1.39 s | 42–44 ms |
| per-file CAS, hard links | 0.93–0.96 s | 37 ms |
| one tar blob (store `packed`) | 1.26–1.27 s | 94–99 ms |
| per-file CAS, each file created where nothing is, directories made once (`RestoreNew`) | 0.80–0.93 s | 26–32 ms |
| the same, cloned | 0.76–0.77 s | 19–39 ms |

Storing cold: 1.29 s for the 30,000 files, 66 ms for the seed's tree; removing the 30,000: about
1 s. The tree is restored the fourth way (a clone at 1 MiB and over): as fast as hard links with
no byte shared with the cache (an edit through a hard link rewrites the stored blob,
`TestMarkedTreeNeverSharesBytes`); the files are shared between locks and between a workspace's
trees; the tar is slower to restore and 43% larger ("Big trees" above).

**Against npm.** The project of the `tk-ts-build` section (8 sources, 8 Vitest files, the seed's
lock: TypeScript 7.0.2, Vitest 5.1.2), Node 24.15.0, npm 11.13.0, offline, on the workstation
(btrfs), binaries of the base `36eb4050` (before) and the branch (after). Every run has a copy of
the project of its own and a private copy of the seed's npm cache; `HOME`, `XDG_*`, `TMPDIR` and
the jk homes under `/var/tmp`, `PATH` only Node's directory and `/usr/bin:/bin`. Five rounds, each:
npm, jk after, jk before (fresh checkout), then cold and no-op after, then before; each run's exit
status checked and the install step's status read from `-O jsonl` (every row as expected: fresh
after `cached`, fresh before `succeeded`, cold `succeeded`, no-op `cached`). Under `flock
/var/tmp/jkd-heavy.lock`, every run started at load under 2 (1.86–1.95; `uptime` before: 2.30
falling from other work).

- **npm, fresh copy:** `npm ci --no-audit --no-fund --prefer-offline` in a copy with no
  `node_modules`, its warm cache: the fair comparison.
- **jk, fresh checkout:** `jk build -O jsonl` (install, build, test) in a copy with no
  `node_modules` or `lib/`, under a jk home that built another copy of the same lock (jkd running).
- **Cold:** a new jk home, no `node_modules`; **no-op:** the next build.

| | round 1 | 2 | 3 | 4 | 5 |
|---|---|---|---|---|---|
| npm ci, fresh copy, warm cache | 0.416 s | 0.416 | 0.412 | 0.425 | 0.438 |
| jk build, fresh checkout, after | **0.058** | **0.053** | **0.052** | **0.051** | **0.052** |
| jk build, fresh checkout, before | 0.432 | 0.447 | 0.445 | 0.459 | 0.472 |
| jk build, cold, after | 1.299 | 1.285 | 1.375 | 1.305 | 1.251 |
| jk build, cold, before | 1.130 | 1.115 | 1.128 | 1.131 | 1.142 |
| jk build, no-op, after | 0.014 | 0.016 | 0.016 | 0.015 | 0.015 |
| jk build, no-op, before | 0.021 | 0.020 | 0.021 | 0.021 | 0.021 |

**Reading.** A fresh checkout's whole build (install restored, `lib/` restored, tests cached) is
0.05 s against npm's own warm `npm ci` at 0.42 s, eight times faster, where before jk ran `npm ci`
there (0.43–0.47 s). **The cold build loses 0.13–0.26 s** (1.25–1.38 s against 1.12–1.14 s): the
install now walks, hashes and stores the 1,129 files and their shape in the CAS (73 MB, once per
jk home; a second lock shares the unchanged files). The no-op is 6 ms faster: a current marker is
one file's digest. The cache holds the tree once (73 MB beside the 73 MB `node_modules`).

## Branch `tk-delegate-reports`: Gradle's test reports kept in place (2026-12-10, JK-QRDJS)

The project and homes are those of the `tk-gradle` section above (`e2e/testdata/gradlebuild`,
Gradle 9.7.1 wrapper, offline, JDK temurin-25.0.4.1, every home private under `/var/tmp`, `PATH`
`/usr/bin:/bin`), on the workstation. Three arms, each with its own copy of the project, one
Gradle daemon and user home shared: plain `./gradlew --offline --console=plain test`; `jk test
--offline` built from the branch's base `36eb4050`; and the branch. Each arm warmed by two runs,
then five alternated triples (Gradle, base, branch) per scenario, each run's exit status checked
before its time was kept, each triple started at a one-minute load under 2, under `flock
/var/tmp/jkd-heavy.lock` (`uptime` before: 1.82; during 1.84–1.99). Script:
`/var/tmp/orch/tk-delegate-reports/bench.sh` (not committed).

- **Comment edit:** a comment appended to `core/src/main/java/com/acme/core/Greeter.java`.
- **Body edit:** the greeting's body switched between `+` and `concat` (the class file changes).
- **No-op:** nothing changed.

| | comment edit | body edit | no-op |
|---|---|---|---|
| Gradle | 0.471, 0.381, 0.387, 0.376, 0.376 s | 0.965, 0.945, 0.930, 0.935, 0.940 s | 0.352, 0.355, 0.351, 0.354, 0.356 s |
| jk, base | 0.997, 0.937, 0.937, 0.950, 0.937 s | 0.964, 1.032, 0.951, 0.976, 0.954 s | 0.009–0.010 s |
| jk, branch | 0.402, 0.394, 0.398, 0.385, 0.386 s | 0.970, 0.948, 0.954, 0.955, 0.944 s | 0.010 s |

**Reading.** Where the 0.6 s went (one traced run of the base under `-v`): Gradle ran `:core:test`
and `:app:test` again, because jkd had cleared `build/test-results/test` (store `files`) before
the run; Gradle alone keeps both up to date after a comment edit. The pack's own work (key, plan,
the reports' parse and storing) was about 0.05 s of the run. With the reports kept in place the
comment edit is even with Gradle (0.39–0.40 against 0.38–0.47 s, within 0.02 s of Gradle's median),
the body edit and the no-op are unchanged. After a compile error the reports Gradle left are
removed and no test case is reported (`TestGradleBuild`).

## Branch `tk-tests-exact-bar`: the tree's peak while test sources turn exact, held to its own series (2026-12-10, JK-SFS3G, JK-5DT3Z)

The owner's decision of 2026-12-10: the daemon tree's peak while test sources turn exact (the
background test compile after a build) is no longer held to a cold `build -S`, which compiles no
tests and holds no graph. It is held to its own budget, `graph.tests-exact.tree-peak` in
`e2e/perf-budgets.toml`, which `TestJavaTestsExactCost` now records and fails over (as it does over
jkd's own rows), with a cold build that compiles the tests reported beside it as the like-for-like
reference.

No verb compiles the tests without running them (`build -S` compiles none, `build` and `test` run
them, `compile` plans no tests). The reference (`JK_E2E_TESTSEXACT_REF=1`, after the rest of the
run, in a fresh home and a fresh copy of the tree) is submitted over the socket as jkd's background
compile submits its own: `job/submit` of a build whose `skipKinds` are the test stage's kinds
(`java:test`, `java:coverage`). So it compiles main and test sources, runs no test, and asks no
graph question. It differs from the background compile in one way: it compiles at the build's
normal parallelism, not the background compile's two actions at once.

**The series** (`c5753a6f` with this branch's bench; the workstation, Ryzen 9 7900X, 24 logical
CPUs, 30 GiB; five runs one after another, each under the heavy and self-host locks, with
`JK_E2E_TESTSEXACT_ALONE=1`. Each cold build started at a 1-minute load under 2
(`JK_E2E_QUIET_LOAD=2`: 0.75-1.97). Every run passed, and its cold builds and question were checked
before their figures were used. The tree is sampled at 4 Hz, and the shares are the classes'
resident sizes at the sample where the tree peaked):

| run | (a) tests-exact tree peak (host, jkd at it) | (b) cold build compiling the tests (host, jkd) | (c) cold `build -S` (host, jkd) | everything exact | jkd peak, over 200 MiB, idle |
|---|---|---|---|---|---|
| 1 | 1,999 (1,819, 179) MiB | 2,303 (2,218, 85) MiB, 35.6 s | 1,907 (1,821, 86) MiB | 35 s | 284 MiB, 5.0 s, 111 MiB |
| 2 | 2,288 (2,086, 201) | 2,552 (2,469, 83), 34.7 s | 1,856 (1,774, 82) | 26 s | 289, 3.8, 103 |
| 3 | 2,381 (2,296, 84) | 2,589 (2,500, 88), 34.5 s | 2,381 (2,296, 84) | 26 s | 266, 2.4, 106 |
| 4 | 2,632 (2,418, 213) | 2,327 (2,239, 88), 34.0 s | 1,778 (1,697, 81) | 25 s | 275, 3.4, 105 |
| 5 | 1,971 (1,782, 188) | 2,592 (2,504, 87), 34.0 s | 1,697 (1,615, 81) | 26 s | 285, 3.2, 113 |
| min / median / max | **1,971 / 2,288 / 2,632** | 2,303 / 2,552 / 2,592 | 1,697 / 1,856 / 2,381 | 25 / 26 / 35 s | |

- **The like-for-like comparison.** The background test compile's tree peaks at 1,971-2,632 MiB
  (median 2,288) against 2,303-2,592 (median 2,552) for a cold build that compiles the same tests,
  graph or none. The host's share is the difference. While the tests turn exact the host peaks at
  1,782-2,418 MiB, against 2,218-2,504 in the cold test-compiling build. Two actions at once hold
  less heap than the build's full parallelism, and jkd's 84-213 MiB at that moment does not make
  up the gap. Only run 4 is above its own reference (2,632 against 2,327). One sample at 4 Hz
  decides a run's figure, and the same arm spreads by 600 MiB across the five runs, so the series
  shows no waste.
- **Against a cold `build -S`**, as the old bar compared: above it in four runs of five, by
  92-854 MiB. In run 3 the peak *is* the cold build's: the host's resident set after `build -S`
  (2,296 MiB) is still there when the window opens, and the test compile never went above it
  (jkd 84 MiB at the peak, before the graph).
- **The first answer** 4.2-4.5 s. Everything exact 25-26 s after the first question (35 s in run
  1). The jkd rows hold: peak 266-289 MiB against 400, over 200 MiB 2.4-5.0 s against 15, idle
  103-113 MiB against 150.
- **The budget**: `graph.tests-exact.tree-peak` max 3,290 MiB, the series' worst (2,632) × 1.25.
  The next 50 MiB, 3,300, would be above 1.25×, so it is rounded to 5 MiB. The series' worst is
  80% of it and its median 70%.
- **Not tried: one action for the largest member's tests.** The brief's follow-up was for waste,
  meaning a test-compile host peak well above the cold test-compiling build's for the same
  sources. The series shows the opposite (median 2,086 against 2,469 MiB), so it was left alone.

## Branch `tk-graph-budget`: graphs across workspaces under a memory budget (2026-12-10, JK-JGDS4)

The workstation (24 CPUs, 30 GiB: jkd's soft limit 1.9 GiB, so the default budget is 973 MiB),
each run under `flock /var/tmp/jkd-heavy.lock`, started at a 1-minute load under 2 (other
workers' jobs ran beside the runs; the load during each phase is in the logs, 4-9).

**The bench** (`TestBenchGraphWorkspaces`, `go test -tags bench ./e2e`, opt-in by
`JK_E2E_GRAPHWS=2,5,10`; arms with `JK_E2E_GRAPHWS_ARMS`: `count2` (the old policy:
`JK_GRAPH_MAX_LOADED=2`, `JK_GRAPH_MEMORY=off`), `budget` (the default), `budget:<v>`,
`count:<n>`). N copies of this repository (6,244 files each), one private jkd, jkd's RSS sampled
at 5 Hz. Phases: each workspace indexed in turn; 60 s of agents asking `jk -O jsonl code usages`
round-robin every 300 ms; 2 m 30 s quiet, past the TTL; then 300 Go files edited in every
workspace and all asked at once (a build across worktrees). Reloads and waits are counted from
jkd's log.

| N | arm | round-robin p50 / p95 / max | reloads | RSS peak / steady | after the TTL | burst: peak | all answered / settled |
|---|---|---|---|---|---|---|---|
| 2 | count 2 (main) | 81 / 105 / 406 ms | 0 | 403 / 293 MiB | 165 MiB | 951 MiB | 3.8 / 10.9 s |
| 2 | count 2 | 84 / 91 / 433 ms | 0 | 401 / 308 MiB | 170 MiB | 1,126 MiB | 1.8 / 10.0 s |
| 2 | budget 50% | 86 / 178 / 456 ms | 0 | 440 / 294 MiB | 170 MiB | 1,223 MiB | 1.8 / 11.0 s |
| 2 | budget 25% | 84 / 92 / 418 ms | 0 | 397 / 295 MiB | 166 MiB | 720 MiB (1 wait) | 1.9 / 14.1 s |
| 5 | count 2 (main) | 122 / 513 / 719 ms | 132 (every answer) | 443 / 284 MiB | 264 MiB | 1,946 MiB | 5.0 / 26.7 s |
| 5 | count 2 | 136 / 533 / 878 ms | 128 (every answer) | 480 / 290 MiB | 263 MiB | 2,439 MiB | 2.8 / 27.7 s |
| 5 | count 0 (per request) | 112 / 487 / 728 ms | 136 (every answer) | 497 / 444 MiB | 266 MiB | 1,355 MiB (4 waits) | 2.7 / 25.1 s |
| 5 | budget 50% | 83 / 209 / 521 ms | 0 | 750 / 555 MiB | 270 MiB | 1,319 MiB (5 waits) | 2.7 / 25.1 s |
| 5 | budget 25% | 82 / 204 / 464 ms | 0 | 707 / 548 MiB | 274 MiB | 866 MiB (8 waits) | 5.2 / 31.5 s |
| 10 | count 2 (main) | 139 / 708 / 784 ms | 113 (every answer) | 735 / 455 MiB | 436 MiB | 3,103 MiB | 25.4 / 61.3 s |
| 10 | count 2 | 125 / 605 / 638 ms | 120 (every answer) | 686 / 454 MiB | 435 MiB | 4,369 MiB | 5.7 / 62.7 s |
| 10 | count 0 (per request) | 118 / 522 / 625 ms | 125 (every answer) | 805 / 727 MiB | 442 MiB | 1,660 MiB (15 waits) | 7.5 / 45.2 s |
| 10 | budget 50% | 87 / 240 / 662 ms | 2 | 1,092 / 889 MiB | 457 MiB | 1,611 MiB (16 waits) | 6.5 / 44.2 s |
| 10 | budget 25% | 87 / 210 / 713 ms | 2 | 1,138 / 903 MiB | 466 MiB | 1,200 MiB (19 waits) | 11.1 / 65.9 s |

The count rows other than main's are the final code (`a00688d9`); count 0 runs under the default
budget, each graph unloaded when its answer returned ("unloads answered" in the log). A defect
the bench found on the way: the first cut cleared the walk's caches (sniff results, the no-build
files, report lines) on an unload, so every reload read the files again (N=5 count 2: 533 ms at
p50); kept, it answers as main did.

**The default share is half the daemon's limit.** The budget never bound the round-robin (ten
graphs tally 181 MiB), so answers stay at 83-87 ms p50 at every N with no reloads, where count 2
reloads every answer from N=5 (122-139 ms on main, more p95). The share decides the bursts. Half
holds the N=10 burst to 1.6 GiB against 3.1-4.6 GiB under count 2, under jkd's own 1.9 GiB limit,
and settles faster than count 2 (44 s against 61-63 s). A quarter saves another 400 MiB but
answers at 11 s against 6.5 s and settles at 66 s. On a 16 GiB machine (1 GiB limit) the default
behaves like the quarter here. Set `graph-memory` lower to trade wall time for peak.

**What the tally covers.** `TestTallyAgainstTheProcess` (opt-in, `JK_GRAPHSVC_TALLY=<a copy>
JK_GRAPHSVC_EXACT=1`; GC and FreeOSMemory before each reading) unloads a loaded workspace of this
repository three times and compares the tally with what the process freed. With a linker, the
tally reads 17 MiB and unloading freed 16-17 MiB (-1% to +5%). Without one, it reads 8-10 MiB
against 7-8 MiB freed (+39%/+44%, on 3 MiB of mapped pages). Under questions, jkd's RSS runs well
above the tallies (N=10: 889 MiB steady with 181 MiB tallied; 457 MiB once every graph left).
The rest is heap headroom between collections and per-workspace state outside the graph service
that an unload does not free (to file: the Go pack keeps each workspace's member state after its
graph leaves). The budget bounds what unloading can give back, not jkd's RSS.

**Single workspace, alternated with main** (main at `4a26bf1d` against the branch;
round 1 at `44928fb1`, rounds 2 and 3 at `f5b2e343`; each run at load under 2 to start):

| bench | main r1 / r2 / r3 | branch r1 / r2 / r3 | limit |
|---|---|---|---|
| tests-exact jkd peak | 216 / 227 / 224 MiB | 237 / 217 / 217 MiB | 400 |
| tests-exact over 200 MiB | 0.8 / 1.8 / 1.2 s | 1.4 / 1.0 / 1.2 s | 15 |
| tests-exact idle | 106 / 114 / 116 MiB | 109 / 110 / 112 MiB | 150 |
| tests-exact tree peak (pack host and jkd) | 1,779 / 2,142 / 2,116 MiB | 2,038 / 2,170 / 2,353 MiB | 3,290 |
| rename wall | 26.9 / 27.8 / 32.6 s | 26.7 / 28.0 / 31.1 s | |
| rename jkd peak | 252 / 261 / 252 MiB | 264 / 244 / 274 MiB | 350 |
| rename idle | 114 / 118 / 120 MiB | 114 / 116 / 131 MiB | 150 |
| self-host graph jkd peak | 221 / 222 / 220 MiB | 221 / 214 / 218 MiB | 300 |
| self-host graph idle | 101 / 106 / 105 MiB | 105 / 108 / 112 MiB | 150 |
| self-host body / ABI edit wall | 1.49, 9.59 / 1.32, 10.26 / 1.33, 9.47 s | 1.66, 10.35 / 1.32, 10.65 / 1.32, 9.31 s | |

Level within the runs' spread; every row inside its limit. The tests-exact tree peak (the
budget row added on main meanwhile, read from the same logs) runs 100-240 MiB higher on the
branch in each round; it is the pack host's heap, jkd's own peak level, and all six readings are
inside 3,290 MiB. Count 0 holds no graph between answers, yet jkd's steady RSS at N=10 is 727 MiB:
the same heap headroom and per-workspace state outside the graph service as above.

# Code-side anchors: TypeScript, JavaScript and Go routes (2026-12-11, branch `tk-ts-anchors`)

What the new anchor forms cost (`internal/graph/extract/syntactic`: `tsanchors.go`, `goroutes.go`),
"before" the branch's base (`5a089fa3`), "after" its code at `ee582791`, alternated, each run
started at a 1-minute load under 2 (0.1–2.0), on the workstation (Ryzen 9 7900X, 24 threads,
shared with other agents' idle sessions). Every run passed before its figures were read.

**Extraction in-process** (`BenchmarkExtractGo`, `BenchmarkExtractTS` with
`SYNTACTIC_TS_CORPUS=<ky@3541888>`, 10 iterations, three alternated pairs; both arms read the same
corpora):

| | before | after |
|---|---|---|
| this repository's Go (1,420 files), serial | 418.7–434.2 ms, 5,024,016 allocs | 416.2–433.4 ms, 5,025,437 allocs (+0.03 %) |
| the same, parallel | 78.9–80.5 ms | 80.0–82.2 ms |
| ky (98 `.ts` files), serial | 173.6–178.5 ms, 387,110 allocs, 54.6 MB | 177.9–184.4 ms, 400,040 allocs (+3.3 %), 54.8 MB (+0.4 %) |
| ky, parallel | 109.0–112.0 ms | 111.5–117.9 ms |

On ky the forms cost 0–6 % of the TypeScript walk; most of the added allocations are the anchors
themselves (ky's tests declare about 100 Express routes on their test servers). A first version
cost 34 % more allocations (field lookups and name copies on every call and member access) and
was cut before these runs.

**jkd through the real binaries** (`TestBenchGraphMemory`: `JK_E2E_GRAPHMEM=repo`, three pairs,
then `dir:` ky with `JK_E2E_GRAPHMEM_QUERY=Ky`, `JK_E2E_GRAPHMEM_EDIT=source/core/Ky.ts`, two pairs;
"jkd" is the daemon's own peak RSS in the phase):

| this repository (no TypeScript but the dashboard's few `.js`) | before | after |
|---|---|---|
| first question (index): wall | 7.38–8.10 s | 7.55–7.76 s |
| first question: jkd peak | 213–234 MiB | 224–231 MiB |
| settled, linker held: jkd | 92–95 MiB | 93–96 MiB |
| edit, then a question: wall | 0.74–0.97 s | 0.85–1.73 s (one 1.73) |
| the idle linker drop window: jkd peak | 502–530 MiB | 522–565 MiB |
| settled, linker dropped: jkd | 110–121 MiB | 111–122 MiB |
| edit with the linker thawed: wall / jkd | 1.02–1.05 s / 227–255 MiB | 0.99–1.01 s / 231–236 MiB |

| ky | before | after |
|---|---|---|
| first question (index): wall / jkd | 222–245 ms / 33–36 MiB | 219–223 ms / 33 MiB |
| settled, linker held: jkd | 61–68 MiB | 62–64 MiB |
| edit, then a question: wall | 21 ms | 21–28 ms |
| settled, linker dropped: jkd | 45 MiB | 45 MiB |

Every row's ranges overlap but the idle-drop window's jkd peak (a background relink with the
exact pass's facts), 27 MiB higher at the means (516 against 543), about the before runs' own 28 MiB spread; the one
1.73 s edit is a single run (its pair partner 0.85 s). Not measured: Windows and macOS; nest.

## Branch `tk-rename-pairs`: the wide rename, old against new, three alternated pairs (2026-12-10/11, JK-9A06T)

On `a3f31d91`, the pack assembled at that tip, the 24-thread workstation with other agents' work
beside it. Alternated: jkd, Java-only, jkd, Java-only, jkd, Java-only, each arm started only at a
1-minute load under 2 (the load at the rename's own start is in the table: the cold build just
before it raises it). jkd's arm (`TestJavaRenameOnTree`, `JK_E2E_RENAMEBENCH=1`) ran under the
heavy and self-host locks; the Java-only arm (`TestJavaRenameOldJk`, `JK_E2E_RENAMEBENCH=old`, the
Java-only jk 0.60.0 of a private copy of the build home, `JK_JVMTREE_OLD`) under the heavy lock,
taking the self-host lock itself around its builds and renames (an outer `flock` on the same file
would hold it out). One package of the tree's lock (`plexus-classworlds` 2.12.0) is not on this
machine, so jkd's arm ran with `JK_E2E_NETWORK=1` and fetched it during its unmeasured cold build.
Every jkd rename proven (`Checked by JumpKick: build #6 (of the 20 members …) passed`), 316 edits in
131 files, and `build -S` after both renames passing; every run `PASS`.

| pair | jkd rename (load) | tree peak | jkd peak / over 200 MiB / idle | Java-only rename (load) | its tree peak | its tree builds after |
|---|---|---|---|---|---|---|
| 1 | 29.1 s (3.4) | 2,815 MiB | 251 MiB / 2.0 s / 117 MiB | 34.0 s (3.7) | 6,249 MiB | yes (exit 0) |
| 2 | 30.1 s (5.1) | 2,726 MiB | 265 MiB / 2.4 s / 117 MiB | 23.1 s (4.6) | 6,039 MiB | yes (exit 0) |
| 3 | 30.2 s (4.2) | 2,316 MiB | 252 MiB / 2.2 s / 117 MiB | 23.6 s (4.1) | 5,404 MiB | yes (exit 0) |

**Where jkd's 29–30 s go** (jkd's log, `JK_E2E_RENAME_LOG`): the build-first of the 15 members'
tests 16.3 / 16.1 / 16.7 s, the refresh after it 2.1 / 2.7 / 2.5 s, plan and edits 0.1 s, the check
build of the 20-member scope 9.5 / 10.2 / 9.8 s, its refresh 0.7–0.8 s. The build-first is 7 s
shorter than `scoreboard3`'s 23–24 s of 2026-12-08; the check build 1 s shorter.

**The ticket's items.** Under 35 s on a just-built tree, proven by rebuild: met in all three runs
(worst 30.2 s). Old against new in one session: done, and the row has changed sides since 2026-12-08.
The Java-only jk took 23.1–34.0 s and **its tree now builds after its rename** in all three runs
(133 files, the comment and doc mentions with them; `build -S` after it 1.9–2.1 s), where every
earlier session found it uncompilable. jkd is 4.9 s faster in pair 1 and 6.6–7.0 s slower in pairs
2 and 3, at less than half the tree's peak (2.3–2.8 GiB against 5.4–6.2 GiB).

**The budget.** `rename.wide.wall` is 46 s; the series' worst is 30.165 s, 34% under it (the policy
tightens at 15% or more of room). Worst × 1.25 = 37.7 s, rounded up to the next 0.5 s: 38.0 s,
proposed on the ticket for the owner; `e2e/perf-budgets.toml` is not changed here. The memory rows
read inside their limits (peak 265 of 350 MiB, over 200 MiB 2.4 of 12 s, idle 117 of 150 MiB).

## Branch `tk-node-host`: the TypeScript host against tsc on ky (2026-12-11, JK-7NRBK)

`TestNodeTSHostBench` (`-tags bench`, opt-in by `JK_E2E_TSHOSTBENCH`), on the workstation under
`jkd-heavy.lock`, starting at a 1-minute load of 1.86 (the 5-minute was 16: another worker's run
had just ended), five rounds with the arms alternated in each, every build and check checked
passing before its figures were kept. The project: `sindresorhus/ky` @1feef4d (shallow clone of its
default branch, 2026-12-11), its own `tsconfig.json` (`source/`, 31 files; 236 in the program with
the libs and `@types/node`), TypeScript 5.9.3 from its devDependencies, Node 24.15.0 for every
arm. Prepared once, the only network: `npm install --ignore-scripts --package-lock=true` into a
private npm cache under `/var/tmp/orch/tk-node-host/bench` (ky keeps no lock; its `.npmrc` removed),
and `package.json`'s scripts replaced by `"typecheck": "tsc --noEmit"`; the bench copies it and
installs offline from that cache. An edit is a private statement appended to `source/core/Ky.ts`.

| arm | wall (min / median / max) | resident |
|---|---|---|
| jk cold (a new daemon, so a new host): `jk build` | 0.784 / 0.789 / 0.794 s | host peak 348–353 MiB |
| jk cold: the host's check | 0.578 / 0.584 / 0.591 s | |
| jk warm, after an edit (15): `jk build` | 0.124 / 0.130 / 0.224 s | |
| jk warm, after an edit: the host's check | **0.064 / 0.067 / 0.163 s** | after the run's trim 356–359 MiB |
| `tsc --noEmit` | 0.580 / 0.596 / 0.626 s | peak 317–320 MiB |
| `tsc --noEmit --incremental`, first | 0.597 / 0.602 / 0.612 s | |
| `tsc --noEmit --incremental`, after an edit | 0.608 / 0.611 / 0.625 s | peak 319–322 MiB |
| `tsc --noEmit --watch`, edit to its "Found" line (15) | 0.309 / 0.314 / 0.415 s | 371–373 MiB |

Reading:

- **Warm, the host checks an edit in 67 ms against `tsc --incremental`'s 611 ms**, and the whole
  `jk build` around it takes 0.13 s. `--incremental` with `--noEmit` saves only the checking of
  unaffected files: it still starts Node, loads the compiler, reads, parses and binds all 236 files,
  which on ky is the whole cost. `--watch` keeps all of that, as the host does; its 0.31 s is mostly
  its own 250 ms debounce of file events, so its check itself is near the host's.
- **Cold, the host is `tsc`** (0.58 against 0.60 s): the same compiler, one process start. The cold
  build's 0.79 s adds jkd's own start and the plan.
- **Resident: the host holds 358 MiB warm, `--watch` 372, a `tsc` process 319 at its peak.** The
  trim after a run (`gc`) does not lower it: V8 keeps the heap it committed and malloc its arenas.
  Measured apart on the same project: heap used 167 MiB checked, 29 MiB with the program dropped,
  resident 343 to 338 MiB. The host gives its memory back by retiring when jkd says memory is
  wanted, not by trimming.
- Not measured: nest (its check is `tsc -b` over project references, which the host does not take
  yet: a `tsc --build` script runs as a command), a project of more than a few hundred files, and
  TypeScript 7.0, whose `tsc` the host runs per check (no JavaScript API).

Proposed, not set (one series, one small project): a warm `jk build` of ky after a body edit under
0.3 s, and the host's resident size on ky under 450 MiB. Neither is in `e2e/perf-budgets.toml`: the
bench is opt-in and needs a prepared project, so the gate cannot hold it.

The lifecycle (`TestNodeTSHost*`, generated fixtures, no network) on the workstation: the heap-limit
test's 400 heavy modules die at the 256 MiB ceiling of a 512 MiB budget and pass at 512 MiB in
24–48 s; the rest take 2–10 s each.

## Branch `tk-mcp-read-anchors`: anchors in read (2026-12-11, JK-HDVQ9)

What `read` now adds, `query.AnchorsOn` after each view of a file's lines, costs per call. Two
arms, origin/main (base) and the branch, alternated three times under `jkd-heavy.lock`; the
machine was shared (1-minute load 23 and 33 when the runs started), so the latencies carry that
noise. Every run's answer was checked (no error, the anchor block present on the branch).

`BenchmarkReadAnchors` (`internal/mcp/tools`, `readText` alone, `-test.cpu=1`, 3,000 calls): a
400-line file, an env anchor on every fourth line (100) or none, read whole and as `#line=100,139`.

| Case | base µs | branch µs | base bytes | branch bytes |
|---|---|---|---|---|
| 100 anchors, whole file | 67–70 | 164–165 | 6,698 | 9,941 |
| 100 anchors, 40 lines (10 anchors) | 15–29 | 39 | 693 | 1,047 |
| no anchor, whole file | 59–86 | 59–63 | 6,698 | 6,698 |
| no anchor, 40 lines | 15.0–15.4 | 15.3–15.4 | 693 | 693 |

A file without anchors pays nothing measurable and gets not one byte; an anchor costs about 33
bytes (`  L102 env:NAME_102: big.env:102`) and 1 µs, plus a 24-byte heading per answer.

Through jkd (`lat.sh` in the branch's scratch: the routes fixture plus `api/config.go`, 209 lines
reading 100 variables that `web/.env` defines, and `api/plain.go`, 207 lines and none; MCP `read`
over HTTP with `fresh=false`, 200 calls per arm per round, medians of the three rounds):

| Call | base ms | branch ms | base bytes | branch bytes |
|---|---|---|---|---|
| `config.go`, content (cut at the default budget) | 0.70–0.79 | 1.07–1.21 | 7,044 | 7,045 |
| `config.go#line=50,89` (20 anchors) | 0.45–0.52 | 0.58–0.63 | 1,662 | 2,487 |
| `plain.go`, content | 0.57–0.69 | 0.66–0.75 | 5,846 | 5,846 |

The whole `config.go` answer is cut by the default 2,000-token budget, and the cut drops the anchor
block before any line, so the bytes stay the same; the block is still built, which accounts for the
~0.35 ms. The plain file's difference is within the run-to-run spread of either arm.
# Routes in Java servers, Go and Java clients, and mounts across files (2026-12-12, branch `tk-routes-more`)

What JK-SARKG (Java servers' routes), JK-ZZPR1 (Go and Java clients) and JK-K86NF (a prefix applied
in another file: `MountFact`, the mount table, graphsvc's relinking) cost together: "before" the
branch's base (`1f7c3e07`, `git archive`), "after" its code at `839781ad`, each built into its own
directory and run alternated from one worktree (`JK_E2E_BIN` for jkd; the benchmarks' test
binaries run from the same directory, so both arms read the same corpora). Every run waited for a
1-minute load under 2 (0.03–1.98 at their starts; the 5-minute load was up to 5.5 during this
repository's pairs) on the workstation (Ryzen 9 7900X, 24 threads, shared with other agents'
sessions), and every run passed before its figures were read.

**Extraction in-process** (`BenchmarkExtractGo`; `BenchmarkExtractJava` with
`SYNTACTIC_JAVA_CORPUS=packs/java/jvm`; `BenchmarkExtractTS` with `SYNTACTIC_TS_CORPUS=<ky>`; 10
iterations, three alternated pairs):

| | before | after |
|---|---|---|
| this repository's Go (1,432 files), serial | 410.6–412.0 ms, 5,076,07x allocs | 419.2–424.3 ms (+2.4 %), 5,085,81x allocs (+0.19 %) |
| the same, parallel | 79.9–83.6 ms | 80.9–81.2 ms |
| jk's Java tree (4,307 files), serial | 10.81–10.84 s, 5,923,667–5,924,209 allocs | 10.80–10.82 s, 5,924,850–5,924,983 allocs (+0.02 %) |
| the same, parallel | 2.72–2.73 s | 2.73–2.74 s |
| ky (98 `.ts` files), serial | 176.7–177.2 ms, 400,02x allocs | 178.8–180.2 ms (+1.3 %), 402,42x allocs (+0.6 %) |
| ky, parallel | 109.1–112.1 ms | 110.0–111.5 ms |

The Go walk pays for the router-variable keys a function keeps (`funcScopes` inspects each body
that a file importing a router declares for its returns) and the client calls' checks; the
serial rise held in all three pairs, the parallel figures overlap. The Java figures do not move:
the route and client forms run only on files importing a web framework or client.

**jkd through the real binaries** (`TestBenchGraphMemory`; "jkd" is the daemon's own peak RSS in
the phase):

| this repository (`JK_E2E_GRAPHMEM=repo`, three pairs) | before | after |
|---|---|---|
| first question (index): wall | 7.46–7.57 s | 7.57–7.61 s, one 9.41 s |
| first question: jkd peak | 218–242 MiB | 226–232 MiB |
| settled, linker held: jkd | 90–95 MiB | 94–102 MiB |
| edit, then a question: wall / jkd | 0.89–0.95 s / 90–98 MiB | 0.81–1.03 s / 99–128 MiB |
| the idle linker drop window: jkd peak | 516–590 MiB | 527–544 MiB |
| settled, linker dropped: jkd | 112–118 MiB | 109–111 MiB |
| edit with the linker thawed: wall / jkd | 1.05–1.21 s / 238–252 MiB | 1.00–1.02 s / 229–279 MiB |

| jk-java (the frozen Java-only jk, 4.3k Java files, the Java pack offline; two pairs) | before | after |
|---|---|---|
| first question (index): wall / jkd | 9.87–9.91 s / 216–253 MiB | 9.83–9.94 s / 262–264 MiB |
| settled, linker held: jkd | 192–193 MiB | 184–194 MiB |
| edit, then a question: wall | 324–335 ms | 332–337 ms |
| settled, linker dropped: jkd | 52–54 MiB | 50–51 MiB |
| edit with the linker thawed: wall / jkd | 794–831 ms / 338–361 MiB | 843–851 ms / 357–360 MiB |

| ky (`dir:`, query `Ky`, edit `source/core/Ky.ts`; two pairs) | before | after |
|---|---|---|
| first question (index): wall / jkd | 221–222 ms / 32 MiB | 219–227 ms / 33–37 MiB |
| settled, linker held: jkd | 52–60 MiB | 54–57 MiB |
| edit, then a question: wall | 21–22 ms | 21 ms |
| settled, linker dropped: jkd | 45–46 MiB | 46–48 MiB |

Read as rises: the one 9.41 s first index on this repository is a single run (the first after
arm, started while the 5-minute load was 3.2; its two later partners 7.57 and 7.61 s against
7.46 and 7.47); jk-java's first-index jkd peak is 29 MiB higher at the means (235 against 263),
inside the before arm's own 37 MiB spread but both after runs at its top; and jk-java's thawed
edit is 30 ms (4 %) slower at the means. Both are likely the route and client anchors of the Java
files that name a web framework or client, and those files being parsed beside any exact facts
(`Supersedes`); neither was profiled further. Nothing on
ky moved. Not measured: Windows and macOS; a TypeScript project with many mounts (none of the
local corpora has more than a handful).
## Branch `tk-ts-exact`: the TypeScript graph's exact tier against tsserver on ky and typeorm (2026-12-11, JK-QT4XD)

`TestNodeTSGraphBench` (`-tags bench`, opt-in by `JK_E2E_TSGRAPHBENCH`), on the workstation under
`jkd-heavy.lock`, each project's run started at a 1-minute load under 2 (1.82 for ky, 0.38 for
typeorm), three rounds with jk's arm and tsserver's alternated in each, every build, answer and
rename checked before its figures were kept; Node 24.15.0 for every process. A round: a new
daemon builds (the host's cold check), the first `jk code usages` is asked until every site is
bound with no pass pending (the first round with no graph on disk), a body edit (a statement
inserted in the renamed function's body) is built and asked again, the function is renamed and
renamed back (`jk code rename --no-check`, each proven by the host's check of the edited tree and
the graph after it), and jkd's own resident size is sampled at 5 Hz across the round and read
idle 20-40 s after it; then the project's own `tsserver.js` (`--disableAutomaticTypingAcquisition`)
opens the declaring file and answers `references` (its project's load included), again,
`rename`, and `references` after the same body edit (`reload`).

The projects. ky: as in "Branch `tk-node-host`" (31 sources, TypeScript 5.9.3), the function
`source/utils/merge.ts` `mergeHeaders` (4 references). typeorm: `typeorm/typeorm` @a68efba,
`packages/typeorm` taken out of its pnpm workspace as an npm package (3,294 TypeScript files of
`src`, `test` and the root, one tsconfig, no project references; 3,587 files in the program),
its dependencies with the root's `@types/node`, `@types/mocha`, `@tsconfig/node20`, `mocha`,
`ts-node` and TypeScript 6.0.3 (the Stryker packages left out), installed once with `npm install
--ignore-scripts --package-lock=true` into a private cache under `/var/tmp/orch/tk-ts-exact/bench`,
a project `.npmrc` of `ignore-scripts=true` (the database drivers' native builds are not needed
to type-check), and `"typecheck": "tsc --noEmit"` as its only script (`tsc --noEmit` alone: 5.9 s,
952 MiB, 0 errors); the method `src/util/OrmUtils.ts` `OrmUtils.mergeDeep` (59 references in 20
files).

| | ky | typeorm |
|---|---|---|
| jk: cold `jk build` (new daemon, cold check) | 0.805 / 0.811 / 0.824 s | 5.90 / 6.01 / 6.25 s |
| jk: first exact answer, no graph on disk | 0.545 s (n=1) | 12.14 s (n=1) |
| jk: first exact answer, new daemon, graph on disk | 0.396 / 0.401 s | 8.91 / 8.99 s |
| jk: warm `jk build` after a body edit | 0.190 / 0.196 / 0.200 s | 4.87 / 4.94 / 5.03 s |
| jk: exact answer after that build | 0.244 / 0.247 / 0.253 s | 2.29 / 2.29 / 2.30 s |
| jk: rename, proven (6: each way, three rounds) | 0.301 / 0.422 / 0.429 s | 3.43 / 7.66 / 7.72 s |
| jk: host resident after the facts / its peak | 378-380 / 398-400 MiB | 1,457-1,462 / 1,488-1,574 MiB |
| jkd: peak / over 200 MiB / idle with the graph | 81-104 MiB / 0 s / 61-67 MiB | 260-270 MiB / 3.4-4.4 s / 121-131 MiB |
| tsserver: first references (project load) | 0.646 / 0.649 / 0.662 s | 2.40 / 2.40 / 2.41 s |
| tsserver: references, warm / rename locations, warm | 2 ms / 2 ms | 5 ms / 4 ms |
| tsserver: references after the body edit | 14-15 ms | 42-43 ms |
| tsserver: resident | 329-333 MiB | 688-690 MiB |

Reading:

- **jkd holds the graph budgets with a TypeScript workspace loaded.** On typeorm its peak is
  260-270 MiB (the graph bar is 350), 3.4-4.4 s over 200 MiB (bar 15 s) and 121-131 MiB idle (bar
  150); on ky it never reaches 200 MiB. The metrics are recorded as `ts-graph.*`, which has no
  budget of its own: the figures are beside the Java graph's in `e2e/perf-budgets.toml`, not
  added to it.
- **What the time is.** On typeorm the host's log gives each part: the cold check 5.4-5.8 s, the
  first pass over 3,294 files 7.5-7.6 s, so the first exact answer (12.1 s) is the pass after the
  build's check; a new daemon on a graph on disk answers in 8.9-9.0 s (its new host reads the
  project again before the pass). After a body edit the pass reuses 3,057 of 3,294 files' facts
  and takes 2.4-2.5 s (the commit before reuse took 7.7 s to the same answer in one smoke round,
  not alternated); the warm check before it takes 4.1 s for 50 affected files, the bulk of the
  warm build's 4.9 s. On ky no part takes more than 0.6 s (the cold check).
- **tsserver answers one question; jk answers every question.** tsserver's warm references are
  milliseconds once its project is loaded (2.4 s on typeorm), with no edit made and nothing
  checked. jk's 0.25 s (ky) and 2.3 s (typeorm) after an edit is the whole project's facts, and
  its rename is written and proven by a check of the edited tree before it is reported: 0.3-0.4 s
  on ky, 3.4-7.7 s on typeorm (the longer is the rename that changes a signature many files
  depend on, which the check then reads again).
- **The host's memory is the price.** On typeorm the host holds 1.46 GiB after the facts (program,
  checker and the facts it reuses) against tsserver's 690 MiB (no full check); both sit outside
  jkd, the host under its lease (4 GiB ceiling, its estimate 512 MiB and 1 MiB per file).

Not measured: TypeScript 7 (no JavaScript API: JK-V94B6), nest and other project-reference
workspaces (JK-BEDVM), and the agent bench and scoreboard rows the epic names. Those need: for the
scoreboard, a TypeScript scenario in its harness with the prepared projects' offline caches; for
the agent bench, TypeScript tasks over a fixture with a rename and a find-usages question, armed
with and without the graph tools.
## Branch `tk-rename-loss`: the wide rename against the Java-only jk, investigated, five alternated rounds (2026-12-11, JK-9A06T)

A 20-thread, 22 GiB machine (WSL2), the pack assembled at each arm's tip, the Java-only jk 0.60.0 from
a private build home (`JK_JVMTREE_OLD`), every run under the heavy lock (jkd's also under the
self-host lock), each arm started at a 1-minute load under 2. Every run `PASS`, every jkd rename
proven (`Checked by JumpKick: build #6 …`), `build -S` after both renames passing on both trees.
New switches: `JK_E2E_RENAME_DIFF=<dir>` keeps each rename's edits (both benches),
`JK_E2E_RENAME_DETAILS=<dir>` every build's transcript (jkd's), `JK_E2E_RENAME_LOG` now also keeps
the Java-only engine's log and `JK_E2E_RENAME_PHASES=1` runs it at its debug level (its timing
probes). With `JK_PHASES` the Java pack host now traces each compile (setup, facts, Zinc, copy,
digest) and Zinc's own phases go to `<JK_PHASES>.zinc`.

**Why its renamed tree builds now.** The one call site it missed, `Hashing.sha256Hex(engineJar)` in
`clients/cli/src/fixtures/.../EngineTestSupport.java:63`, went with the Java CLI (589b61ba,
2026-12-09). On the tree before that commit (`JK_E2E_SELFHOST`) it still leaves the line unedited
and `build -S` after fails there. Its `build -S` compiles main, fixtures and guard sources, never
tests, so "builds after" never checked its test edits; its answer says "Not proven: the compile was
refused: no module matched `jk`" (it skips its own proof compile).

**The edits.** The 131 files both tools touch carry identical edits. It edits 5 lines more in 2 more
files, each naming an overload that was not renamed: two `instead` texts and the
`env-value-plain-digest` guard's `hit` sample in `jk-guards.toml`, `{@link
Hashing#sha256HexOf(byte[])}` in `plugins/publisher/.../Checksums.java` (a link to no method) and
`{@link #sha256Hex}` in `Hashing`'s class doc, retargeted. Its second rename rewrites the guard
pattern `Hashing#fileHex(**)`, which also covers the public `fileHex(String, Path)` it did not
rename. Ours leaves all of them: no wrong edit of ours was found.

| round | Java-only (load) | its tree peak | jkd base (load) | tree peak | jkd peak / over 200 MiB / idle | first build / refresh / check / refresh |
|---|---|---|---|---|---|---|
| 1 | 36.7 s (4.2) | 5,153 MiB | 43.3 s (4.8) | 2,203 MiB | 277 / 2.8 s / 121 MiB | 25.8 / 2.6 / 13.2 / 0.9 s |
| 2 | 36.8 s (4.7) | 5,431 MiB | 40.5 s (3.0) | 2,331 MiB | 255 / 3.0 s / 121 MiB | 23.7 / 2.5 / 12.6 / 0.9 s |
| 3 | 38.5 s (5.0) | 5,471 MiB | 41.4 s (2.6) | 2,444 MiB | 259 / 2.6 s / 114 MiB | 24.0 / 2.6 / 13.0 / 0.9 s |
| 4 | 37.0 s (6.3) | 5,223 MiB | 40.6 s (4.1) | 2,671 MiB | 256 / 2.6 s / 117 MiB | 23.5 / 2.5 / 12.7 / 1.0 s |
| 5 | 37.3 s (5.2) | 6,000 MiB | 40.5 s (3.3) | 2,337 MiB | 256 / 2.8 s / 123 MiB | 23.8 / 2.6 / 12.4 / 0.9 s |

Medians 37.0 s against 40.6 s: jkd loses by 3.6 s here (6.5 s on the workstation), at less than half
the tree's peak. Earlier single runs here: jkd 39.2-43.0 s and one 55.3 s; the Java-only jk 46.4 s on
the session's first run, 36.3-37.8 s after. That first-run cost did not come back in five rounds, and
it is not a cold page cache: evicting the build home and the Go cache (`posix_fadvise`) before a run
gave 36.7 s against 36.3 s warm.

**Where each one's time goes.** The Java-only jk (its engine's debug log, three runs): a test compile
of all 45 modules' tests 25.1-26.0 s, then its graph worker 11.1-12.0 s (plan and edits, 1.6-1.7 s
of it recording that worker's startup cache, every run), no proof. jkd: the first build of the 15
members whose tests spell the names 23.5-25.8 s (planning 1.7 s; a serial fixture chain, host ->
core -> client-io -> engine, to 6.7-8.1 s; then `server/engine:java:compile-test`, 710 files,
15.5-16.5 s alone), the refresh 2.5-2.6 s (apply 0.9, link 1.5), the check build 12.4-13.2 s
(planning 0.7 s; the main chain host -> jk-api -> core -> client-io -> io -> toolchain -> engine main,
83 of 508 files, to ~10 s; engine's tests, 80 of 710 files, 2.6 s), its refresh 0.9 s. Both compile
to the same critical path (engine's tests); the difference is the proof (check build and refreshes,
~17 s) against its 11-12 s of graph work without one.

**What a compile costs on those chains.** Inside the pack host, setup, facts, copying and the
interface digest take milliseconds; nearly all is in Zinc's compile, and a small one costs about a
second: jk-api 2 of 117 files 1.20 s, formatter 1 of 10 1.10 s, a 2-file fixture 1.3-1.4 s. A
profile of that wave (JFR on the pack host): Error Prone's `BuiltInCheckerSuppliers.<clinit>` (a
fresh processor loader: the pool keeps one idle loader per path after a build, and these compiles
run several at once), a new `ZipFileSystem` over `ct.sym` per `--release` compile (javac keeps it
per compile), jar opening, and Error Prone and NullAway on the file. The pack host's JIT threads
spend about 100 CPU-s in the rename.

**Tried, not kept** (five rounds beside the base above, the candidate both at once): applying the
first build's reports while it runs (a graph refresh every second once the first index has answered)
and keeping up to four idle processor loaders per path at a build's end. Refresh 2.5-2.6 -> 1.9-2.2 s,
check build 12.4-13.2 -> 11.3-12.5 s (jk-api 1.28 -> 0.37 s, client-io 2.51 -> 0.90 s where a warm
loader was there), first build unchanged (23.3-26.7 s); wall 38.7 / 42.7 / 39.5 / 41.8 / 40.1 s,
median 40.1 against 40.6, inside the spread; jkd above 200 MiB 3.4-5.6 s against 2.6-3.0, the tree's
peak 2,329-2,706 against 2,203-2,671 MiB. The link (1.5 s) relinks the whole overlay of new test files
each time, so applying earlier does not shorten it.

**The acceptance item is not met.** Without its proof jkd would be ahead (its first build and the
Java-only jk's test compile both take ~25 s here). With it, the floor is the first build's critical
path plus the check build's chain, and nothing on the rename's side removes either; the remaining
levers are the compiler's: fixtures compiled by `build -S` as the Java-only jk does (engine's test
compile would start at ~1.7 s, not 6.7-8.1 s: about 5-6 s here, 2.7 s on the workstation), and the
fixed second per small compile (warm loaders for concurrent compiles, a `ct.sym` kept across
compiles). Neither is the rename's to decide.

Seen beside it, not this ticket's: jkd's arm runs `jk publish --dry-run -S` as a ship step, and it
exits 2 with no output in about 4 ms in every run (the Java-only jk's passes), so that row of the
bench times nothing.

## Pre-tag 0.72.0: the scoreboard and jk-examples on the tip (2026-12-11)

**The session series** (`TestSessionSeries` as `scripts/session-series.sh start` runs it, run
locally: the tree of the tip with the pack assembled at 0.72.0, Maven 3.9.11, the box's JDKs; tip
`3a80d20a`, the arms recorded under `a59e9626`, whose product is the same: the two commits between
change only the release workflow and one line of `docs/design/release.md`). Not the committed
run's machine: the workstation (24 CPUs, 30 GiB), the series pinned to 7 CPUs (`taskset`) in a
20 GiB scope, 2026-12-11 23:04–02:09 UTC, one round, one arm at a time under the heavy lock,
every arm starting at a one-minute load of 1.1–1.5. Against the 0.71.1 run (section "Pre-tag
0.71.1" above, the second quiet box). The own tools are faster here by the machine alone (their
session walls 0.59–1.00 of what they were, most 0.65–0.80; no own tool changed) and their JVMs'
peaks are higher (Maven's on commons-text 3.2 → 5.9 GiB), so walls are compared through the
ratio to the own tool in the same run, and a peak is given with the own tool's beside it. A move
is reported over 10 % (and 30 MiB); the jk arms with a memory move, and the two whose import
failed, were run a second time (the second figure). Session wall, jk / own tool:

| project | jk / own tool | ratio | was |
|---|---|---|---|
| cobra | 6.1 / 5.6 s | 0.92× | 0.97× |
| sentry-go | 11.8† / 11.6† s | 0.98× | 0.98× |
| go-sqlite3 | 137.6 / 136.3 s | 0.99× | 1.02× |
| helm | 88.3, 88.2 / 90.4 s | 1.02× | 1.01× |
| caddy | 51.4†, 52.0† / 60.4† s | 1.17× | 1.13× |
| quarkus-getting-started | 17.5, 18.2 / 25.0 s | 1.42× | 1.38× |
| commons-io | 364.1, 362.5 / 687.1 s | 1.89× | 1.74× |
| hoplite | 32.3† / 61.9 s | 1.92× | 1.16× |
| spock-example | not run (import refused); 3.7 with the Gradle wrapper removed / 8.3 s | 2.24× | 2.33× |
| mockito | 50.6, 51.9 / 130.0 s | 2.57× | 2.26× |
| spring-petclinic | not run (import refused); 63.7† with the Gradle wrapper removed / 49.5 s | — | 2.87× |
| commons-lang | 181.5, 180.6 / 507.2 s | 2.79× | 3.10× |
| guava | 67.6, 64.7 / 212.5† s | 3.14× | 3.52× |
| assertj | 58.3 / 189.2 s | 3.24× | 3.04× |
| commons-text | 30.3, 30.7 / 104.5 s | 3.45× | 2.79× |
| jackson-core | 22.5 / 80.7 s | 3.59× | 3.16× |
| commons-collections | 79.8 / 413.2 s | 5.18× | 4.24× |
| gson | 18.9†, 18.9† / 103.3† s | 5.47× | 5.14× |

**Losses beyond the spread** (jk; both runs where there are two):
- **`jk import` refuses spring-petclinic and spock-example**, which 0.71.1 imported from their
  `pom.xml`: both directories hold Maven's and Gradle's build files and both wrappers, and the
  new rule for builds as they are ("with both wrappers or neither, jk refuses") stops workspace
  discovery before the import runs: `build files of several tools, each with its wrapper: ...;
  add a jk.toml with pack = "gradle" (or "maven") to choose the one that builds it`. `jk import
  pom.xml` is refused the same way; a stub `jk.toml` holding `pack = "maven"` and `jk import -e`
  imports. Fixed before the tag (`eae05d32`: `jk import pom.xml` imports there, and a bare `jk
  import` beside both wrappers names the two files to choose from), so the series' bare import of
  these two is still refused in 0.72.0 and must name its file. Both arms recorded "the warm-up's
  import failed" and ran nothing. The second run
  removed `gradlew` and `gradlew.bat` from jk's copy only: spock-example 3.7 s (5.2 before; peak
  528 against 545 MiB, at rest 353 against 324 MiB); spring-petclinic 63.7 s†: its
  `PostgresIntegrationTests` (two cases) fail in `test` and `body-edit-test` (29.1 and 28.2 s,
  10.5 before), because this box has a `docker` command (podman's) where the 0.71.1 box had none
  and the class's Docker assumption skipped it; Maven's run does not reach that class (77 cases in
  16 classes, as before). Its builds: cold 2.5 s against 3.7, but its peak 377 → 443 MiB (one
  run).
- **commons-text's test peaks**: session peak 2,754 → 4,344, 4,198 MiB (`body-edit-test` 2,516 →
  4,344, 4,157; `test-again` 2,754 → 3,759, 4,198; `test` 2,236 → 3,108, 2,995), the test JVMs
  (six at the peak, five before); Maven's 3,276 → 6,045 MiB on the same box.
- **quarkus-getting-started's peaks and memory at rest**: session peak 733 → 810, 808 MiB (Maven
  681 → 713); `cold-build` 488 → 587, 586; `build-again` 274 → 333, 334; `body-edit-build` 520 →
  607, 596; `test-again` 303 → 356, 351 MiB; at rest 268 → 297, then 272 MiB.
- **mockito's step peaks**: `cold-build` 460 → 519, 487; `build-again` 430 → 510, 474;
  `body-edit-build` 398 → 497, 505; `signature-edit-build` 480 → 535, 558; `test` 1,206 → 1,422,
  1,386; `test-again` 367 → 482, 487 MiB (Gradle's `cold-build` 2,450 → 2,734). The session peak
  is lower (1,835 → 1,779, 1,805).
- **commons-lang**: at rest 297 → 353, 334 MiB (the pack host 238 → 298, 278); `body-edit-build`
  peak 617 → 768, 753 and `signature-edit-build` 746 → 837, 780 MiB (Maven's builds' peaks up
  30–40 % too); `test` 92.2 → 86.9, 86.8 s and `body-edit-test` 83.0 → 81.8, 81.0 s where Maven's
  went 170.9 → 143.7 and 174.9 → 147.9 s, so the ratio falls 3.10× → 2.79×. Both arms' suites
  now pass where 9 cases failed on the other box.
- **commons-io at rest** 270 → 333, 316 MiB (the pack host 223 → 272).
- **gson's `cold-build` peak** 553 → 633, 659 MiB (Maven's 1,444 → 1,759); its
  `signature-edit-build` 678 → 988, then 749 MiB.
- **caddy's `body-edit-build` peak** 847 → 949, 970 MiB (go's 793 → 887).
- **guava's ratio** 3.52× → 3.14×, 3.28× (jk 102.7 → 67.6, 64.7 s; Maven 361.1 → 212.5 s, whose
  compile-bound builds gained most from the machine: cold build 82.9 → 48.9 s against jk's 41.4 →
  26.6 s).
- One run, not repeated: commons-collections' `test` peak 1,505 → 1,756 MiB, jackson-core's
  `body-edit-build` 338 → 376 MiB, cobra's `body-edit-test` 211 → 250 MiB, go-sqlite3's
  `test-again` 40 → 74 MiB.
- Not repeated on the second run: helm's `cold-build` peak 1,265 → 1,552, then 1,304 MiB;
  caddy's `test` 2,633 → 3,017, then 2,485 MiB; guava's `build-again` 771 → 901, then 637 MiB.

**Wins**: guava's pack host at rest, the 0.71.1 loss, 977 → 434, 490 MiB, its session peak 2,091
→ 1,841, 1,561 MiB (Maven 1,733); gson at rest 530 → 433, 483 MiB; go-sqlite3 at rest 397 → 44
MiB (no `cc1` left after the last step); caddy's jk peak now below go's (3.24 against 3.48 GiB;
was 3.60 against 2.85); the ratios of hoplite (1.16× → 1.92×: Gradle's `test` now passes on this
box, 16.4 → 21.7 s, while jk's still fails the same four classes, `NoSuchMethodError` on
`kotlin.time.Duration`), commons-collections 4.24× → 5.18×, commons-text 2.79× → 3.45×,
jackson-core 3.16× → 3.59×, mockito 2.26× → 2.57×, commons-io 1.74× → 1.89×. Unchanged within
the spread: cobra, sentry-go, go-sqlite3, helm (its `test-again` 1.4 against go's 1.0 s, 1.2
against 1.1 before), caddy's wall, quarkus's wall, assertj, gson's wall.

**The harness**: every jk subtest of `TestSessionSeries` is now marked failed, with "runs alone,
holding back every other test, while its subtests make envs: call parallel(t, pool) (or newEnv,
javaEnv) at its top" (`e2e/harness_test.go`'s guard, newer than the 0.71.1 run); the results are
recorded regardless, and the run exits 1. Results: `/var/tmp/series-results/tip-3a80d20a` on the
workstation (`rerun-jk/` the second runs; not in the repository).

**jk-examples on the tip** (`jk build` at the root of jk-examples' `main`, `880ba51`: its pins at
0.71.1). A copy from `git archive`, jk built from the tip, the pack assembled at 0.72.0, three
builds against one daemon then 60 s at rest; the workstation, the first build started at a load
under 2 (the load rises to 15–19 during it). Runs A and B from an empty `JK_HOME` and a private
`HOME` with copies of the workstation's Maven repository and npm cache; C and D with the store and
toolchains of the run before and an empty Maven repository. Peak is the summed RSS of every
process whose environment names the run's `JK_HOME`, every 0.5 s.

| | A (pins as on main) | B | C | D |
|---|---|---|---|---|
| first build | 57.8 s, 5.21 GiB, 45 of 46 | 51.9 s, 5.50 GiB, 46 of 46 | 40.9 s, 5.54 GiB, 46 of 46 | 39.5 s, 4.52 GiB, 46 of 46 |
| second, nothing changed | 0.31 s, 1.52 GiB | 0.51 s, 1.49 GiB | 0.26 s, 1.53 GiB | 0.26 s, 1.50 GiB |
| third, nothing changed | 0.25 s, 1.42 GiB | 0.22 s, 1.53 GiB | 0.23 s, 1.59 GiB | 0.22 s, 1.50 GiB |
| at rest after 60 s | 1.19 GiB, 3 processes | 1.20 GiB | 1.16 GiB | 1.08 GiB (the pack host 418 MiB) |

Every build started one pack host. In run A `04-clients/javafx-desktop` (no lock) fails: "rule
pack cc.jumpkick.guards:library:0.71.1: this jk (0.72.0) ships its starter packs at 0.72.0 only:
pin cc.jumpkick.guards:library:0.72.0 in [guards] extends, then run `jk lock`"; runs B–D move that
pin to 0.72.0, as the release's pass over jk-examples does. **The second build is not a no-op in
B, C and D**: javafx-desktop's first build writes its `jk-lock.toml`, and the second runs its
`loans:java:pom` again (8 ms; a new key), every other of the 304 steps cached; the third is a
no-op. Against 0.71.1 (85.7 and 84.6 s, 6.88 and 6.92 GiB; second 3.7 and 3.5 s; third 1.0 and
0.3 s, at loads of 16–26): the second build's known gap is gone, and the first build's peak is
lower (4.52–5.54 GiB). The 0.72.0 notes' jk-examples figures hold: one Java host, not 140; the
build after the first 0.26 s (0.51 s with the pom step), quoted as 0.2 s; the first build's peak
4.5–5.5 GiB, quoted as 4.6–6.2; the host at rest 418 MiB, quoted as about 450.

## Branch `tk-ts70-exact`: TypeScript 7.0's facts from its own API, against 6.0.3 and 7.1.1-rc (2026-12-12, JK-3XAH3)

The TypeScript host's exact pass (`worker/extract` over every tracked code file of the member, its
own `tsconfig.json`) on ky (1feef4d) and nest (f4ec6fd), each checkout with `typescript` replaced by
the compiler named, Node 24.15.0, the box; three alternated rounds under `flock
/var/tmp/jkd-heavy.lock`, load 1.8–3.0 (other agents' work), every run's answer checked (31 and 1,201
fragments); peak is the host's process tree (Node and, for 7.x, its native `tsc --api` child).

| | ky: cold, unchanged, body edit, revert, peak | nest: cold, unchanged, body edit, revert, peak |
|---|---|---|
| 6.0.3, JS API | 0.60–0.66 s, 11–19 ms, 106–112 ms, 104–110 ms, 393–406 MiB | 4.98–5.73 s, 0.81–0.86 s, 1.20–1.39 s, 1.07–1.25 s, 1.47–1.49 GiB |
| 7.0.2, `typescript/unstable/sync` | 0.26–0.29 s, 9–12 ms, 56–67 ms, 60–64 ms, 281–301 MiB | 4.08–4.11 s, 0.74–0.79 s, 0.98–1.01 s, 0.96–1.03 s, 1.56–1.66 GiB |
| 7.1.1-rc, `typescript/sync` | 0.30–0.32 s, 16–21 ms, 75–77 ms, 76–80 ms, 293–300 MiB | 4.32–5.01 s, 0.87–1.21 s, 1.12–1.85 s, 1.10–1.34 s, 1.54–1.59 GiB |

The facts compared in jk's fragments (one run each): 7.0.2 and 7.1.1-rc declare the same (1,145; 27,830)
and report the same errors (none; 21 in 9 files); they differ only in the default library's ids,
which carry the compiler's version (1,009 of ky's 3,807 references, 8,184 of nest's 72,762). 6.0.3
differs as well in 60 references and 3 declarations of nest's and reports 185 errors in 14 files.
Before this branch a 7.0 project had no exact pass at all (0.72.0: syntactic, with a warning).
Not measured: the end-to-end answer through jkd on these projects (the e2e tests hold it on the
seed's fixture), typeorm, macOS.

## Branch `tk-ts-first-answer`: the first exact TypeScript answer on typeorm, profiled and cut (2026-12-12, JK-58YSK)

`TestNodeTSGraphBench` as in "Branch `tk-ts-exact`" (the same typeorm and ky setups, Node 24.15.0),
on the workstation under `jkd-heavy.lock`, one round a run, every run started at a 1-minute load
under 2 (0.60-1.93), every build, answer and rename checked (`PASS`). Three arms, alternated with
the order rotated each round: base (ad690671, 0.72.0's tree), the five slices (8db74211) and the
tip (ef36e5b3, the five and answers by digest); tsserver ran in every round of every arm. Figures
are min / median / max of three.

**Losses first.**
- **ky's warm build after a body edit is slower:** 0.190 / 0.192 / 0.195 s on base, 0.245 / 0.245 /
  0.250 s on the tip (three rounds in one run each). The host's driver (below) puts it in the warm
  check, 129-143 ms against 159-197 ms: the check now starts from a program whose checker the
  pass also used (slice 1), and after the idle collection (slice 3) about 25 ms more. Each edit's
  build and answer together still take less: 0.44 s on base, 0.40 s on the tip. On typeorm the warm
  build reads 5.04-5.14 s on base and 5.10-5.18 s on the tip, inside the noise of one run each.
- **No target is met against tsserver itself:** its first references on typeorm take 2.40-2.47 s
  and 688-689 MiB, its warm answer 5 ms.

| typeorm | base (0.72.0) | five slices | tip |
|---|---|---|---|
| jk: first exact answer, no graph on disk | 12.18 / 12.19 / 12.27 s | 5.70 / 5.71 / 5.75 s | 5.76 / 5.77 / 5.78 s |
| jk: exact answer after a body edit's build | 2.29 / 2.29 / 2.29 s | 1.14 / 1.15 / 1.16 s | 0.786 / 0.787 / 0.795 s |
| jk: host resident after the facts | 1,467-1,508 MiB | 1,005-1,006 MiB | 1,003-1,005 MiB |
| jk: host resident at rest, 20-40 s after the round | 1,303-1,368 MiB | 623-627 MiB | 624-635 MiB |
| jk: host peak | 1,496-1,556 MiB | 1,331-1,344 MiB | 1,339-1,382 MiB |
| jk: cold `jk build` / warm after a body edit | 5.94-6.01 / 5.04-5.14 s | 5.93-6.04 / 5.06-5.15 s | 5.90-5.93 / 5.10-5.18 s |
| jk: rename, proven (each way) | 3.61-3.62 / 7.80-7.82 s | 2.70-2.72 / 5.94-6.01 s | 2.40-2.44 / 5.58-5.76 s |
| jkd: peak / over 200 MiB / idle | 268-279 MiB / 4-5 s / 132-134 MiB | 265-268 / 4 / 134-135 | 247-268 / 1-3 / 134-141 |
| tsserver: first references / resident | 2.42-2.47 s / 689 MiB | 2.41-2.44 s / 688-689 MiB | 2.40-2.44 s / 688-689 MiB |

| ky | base | tip |
|---|---|---|
| jk: first exact answer, no graph on disk / new daemon on it | 0.530 s / 0.390-0.397 s | 0.358 s / 0.220-0.226 s |
| jk: exact answer after a body edit's build | 0.244 / 0.251 / 0.252 s | 0.147 / 0.151 / 0.155 s |
| jk: host resident after the facts / at rest | 377-383 / 395-401 MiB | 234-241 / 241-246 MiB |
| jk: rename, proven (6) | 0.296 / 0.412 / 0.443 s | 0.309 / 0.362 / 0.380 s |
| tsserver: first references / resident | 0.633-0.648 s / 323-331 MiB | 0.635-0.649 s / 328-333 MiB |

**Where the 12.2 s went** (a driver speaking the worker contract to the host, `process.memoryUsage()`
by phase, and jkd's CPU profile): the build's check leaves a program; the first pass made a new
program from it, nothing changed, and that program's fresh checker resolved every type again, so
the host's pass took 7.6 s of which about 6 s was a second check. jkd's share was the syntactic
index on a new daemon (2.5 s, 1.5 s of it linking), the answer's transfer and decoding (0.5-0.7 s
decoding one fragment at a time) and its apply (1.15 s, 0.4 s of it storing 3,294 blobs one at a
time). At rest the host held the program and checker, the fragments as objects (90 MiB) and the
pages its peak took, which V8 keeps.

**The cuts, each kept on these figures:**
1. A pass, or a check, keeps the last program when nothing changed (the same source files, roots,
   options and references): the pass after the build reads the check's checker. The host's first
   pass: 7.6 s to 1.8 s. A file's errors now come from the builder and are read before its names
   are bound, which also removes 46 errors on JSDoc links (`{@link Long.compare}` naming an instance
   method) that tsc does not report and that marked two files' facts partial; the canonical
   fragments are otherwise identical (below).
2. Each fragment is kept as its JSON text and the answer written in pieces: the host's heap after
   the first pass 655 against 702 MiB, each pass 0.1-0.15 s shorter.
3. One last-resort collection 2 s after the host goes idle (V8 compacts and gives back the free
   pages): at rest 624-635 MiB against 1,303-1,368. Tried and dropped: a plain major collection
   (ky's warm check 10-15 ms shorter, but it gives nothing back: 331 against 228 MiB on ky,
   1.0-1.24 GiB against 0.79-0.82 on typeorm).
4. The walk tells a declaration by one switch on the node's kind.
5. jkd decodes an answer's fragments and stores their blobs on every core: take 0.52 s to 0.11-0.12 s.
6. A pass answers by digest the fragments jkd already holds (`ExtractParams.Held`,
   `ExtractResult.Same`): after a body edit 3,255-3,281 of 3,294 fragments go as a digest, not
   32 MiB of text; the exact answer after the build 1.15 s to 0.79 s.

**Where the time and memory go now.** The tip's first exact answer (5.8 s) is the syntactic index
on the new daemon (2.5 s: 1.5 s linking 3,315 files' fragments) and then the exact pass (3.2-3.3 s:
the host's walk 1.8 s, the reply's transfer and reading 0.35 s, decoding 0.11 s, apply 0.95-0.99 s,
most of it linking and storing). After a body edit (0.79 s) the host's pass is 0.62-0.63 s (the
237 files that name the edited one, walked again) and jkd's apply 0.07 s. The host at rest is its
program and checker (the 3,587 files' syntax trees and the types the check and the walk
resolved) and the fragments' texts (32 MiB). What is left above tsserver's 2.4 s is the index link
and the exact apply, both serial in jkd, and the walk over every file: tsserver answers one
question from its program; jk answers every question from the graph.

**Correctness.** The host driven alone, base against tip, the check then a pass, and a body edit's
check then a pass: the fragments of all 3,294 typeorm files compare equal once symbol indexes are
replaced by their texts and facts sorted (15 files differ in raw bytes, by the order the checker
met their symbols), the diagnostics 46 against 0 (the JSDoc-link errors above); ky's 31 files
equal. `jk code usages OrmUtils.mergeDeep` on a private home finds 58 sites, all bound, with each
binary (12.18 s against 5.83 s). The rounds' renames were proven by the host's check each time.

## Branch `tk-ts-shape-cutoff`: a TypeScript body edit reads the edited file alone (2026-12-12/13, JK-4A33C)

`TestNodeTSGraphBench` as in "Branch `tk-ts-first-answer`" (typeorm and ky, Node 24.15.0), on the
workstation under `jkd-heavy.lock`, one round a run, each run started once the 1-minute load was
under 2 (typeorm 0.45-1.80, ky 0.74-1.97; other agents' jobs ran between runs), every build, answer
and rename checked (`PASS`). Two arms alternated, the order rotated each round: base (1d1d04c8)
and the tip (1acf7c97). Figures are min / median / max of three.

**Losses first.**
- **ky's rename is slower:** 0.305-0.384 s on base, 0.378-0.443 s on the tip (each way, three
  rounds). The check after the rename computes the importers' declaration signatures in the
  program before and the new one (about 50 ms more, 195 against 142 ms), and the pass reads 16
  files where base read 4 (the importers a declaration file carries the change to, where base read
  only the files naming the renamed declaration, a rule that missed facts).
- **The host holds a little more:** typeorm 1,016-1,017 MiB after the facts against 1,004-1,009,
  650-655 at rest against 629-635; ky's peak 354-359 against 335-353 MiB (the driver: 385-398
  against 376-381).
- typeorm's first exact answer reads 5.79-5.98 s against 5.74-6.18 s: inside the noise.

| typeorm | base (1d1d04c8) | tip |
|---|---|---|
| jk: warm build after a body edit | 5.13 / 5.13 / 5.55 s | 0.486 / 0.489 / 0.492 s |
| jk: exact answer after a body edit's build | 0.777 / 0.790 / 0.838 s | 0.319 / 0.325 / 0.329 s |
| jk: first exact answer, no graph on disk | 5.74 / 5.78 / 6.18 s | 5.79 / 5.87 / 5.98 s |
| jk: rename, proven (the faster way; the slower, per round) | 2.40-2.60 s; 5.57-6.17 s | 2.10-2.13 s; 5.89-5.97 s |
| jk: host peak / after the facts / at rest | 1,339-1,392 / 1,004-1,009 / 629-635 MiB | 1,058-1,061 / 1,016-1,017 / 650-655 MiB |
| jk: cold `jk build` | 5.94 / 5.99 / 6.42 s | 5.85 / 5.89 / 6.01 s |
| jkd: peak / idle | 247-272 / 135-136 MiB | 248-268 / 135-136 MiB |

| ky | base | tip |
|---|---|---|
| jk: warm build after a body edit | 0.244 / 0.248 / 0.248 s | 0.135 / 0.139 / 0.139 s |
| jk: exact answer after a body edit's build | 0.149 / 0.152 / 0.159 s | 0.137 / 0.137 / 0.146 s |
| jk: first exact answer, no graph on disk | 0.361 / 0.366 / 0.380 s | 0.351 / 0.375 / 0.379 s |
| jk: rename, proven (both ways, three rounds) | 0.305-0.384 s | 0.378-0.443 s |
| jk: host peak / at rest | 335-353 / 241-245 MiB | 354-359 / 247-257 MiB |

ky's warm build after a body edit, 0.245 s after `tk-ts-first-answer`, lands at 0.139 s.

**The host alone** (a driver speaking the worker contract: a cold check and pass, a statement
inserted in a function body, the check and the pass again; three alternated rounds, load 0.5-0.9):

| | typeorm: warm check, pass, files read again, peak | ky: the same |
|---|---|---|
| base | 3,032 of 3,587 files, 4.70-4.78 s; 366-367 ms; 43; 1,431-1,447 MiB | 16 of 236, 155-167 ms; 18-19 ms; 4; 376-381 MiB |
| tip | 1 file, 170-175 ms; 106 ms; 1; 1,142-1,149 MiB | 1 file, 66-71 ms; 10 ms; 1; 385-398 MiB |

**Where the time went.** Two causes, one in each consumer of the builder program. The pass reused a
file's facts only while every file whose declarations it named was the same source file, so a body
edit read the edited file and every file naming it again (typeorm 43, ky 4). The check's builder
was made after a cold check with no last state, which stores each file's text hash as its
signature, so the first edit compared a real declaration signature with a hash, took it for a
change of shape and checked every importer's importers: 3,032 files, 4.7 s, for one statement. The
host now takes each changed file's declaration signature in the program before (seeding the
builder) and the facts pass compares it with the new one; a change of shape is followed through the
importers as far as their declaration files carry it.

**Why the bench said 237 and the spike 43.** `tk-ts-first-answer`'s logs
(`t2-typeorm-tip-1.log`) show the pass after the body edit's build reading 43 files (3,251 reused,
417 ms); the 237 (3,057 reused, 627 ms) is the pass after the rename, whose check line ("50 of
3,587") comes just before it. The reading in that branch's notes put the rename's pass under the
body edit.

**The proof** (`scripts/drive.cjs` and `cmpfrag.cjs` in the branch's scratch): on typeorm a body
edit, a method added to `OrmUtils` (a new export: 50 files checked, 51 read again, 0.42 s), a
return type changed (`T` to `T | undefined`: 11 errors), a new import of a missing module, the
module created, the module deleted; on ky a body edit, a type alias widened, a body edit with no
check before the pass. After each, the warm check and pass against a cold host's (trimmed, checked
and read afresh): every fragment canonically equal, every error the same (typeorm 3,294-3,295
files, ky 31).

## Branch `tk-ts-agent-bench`: an agent on TypeScript with jk, with tsserver, and with neither (2026-12-13, JK-0QB7C)

**Method.** `e2e/agentbench/ts/tsbench` (its own command beside `bench`: the earlier harness's
Claude Code driver gives each run a config directory with a copy of the login, which this bench may
not make, and its arms are Java- and Go-shaped). One Claude Code run per cell: `claude -p` 2.1.346,
`claude-opus-5-5`, effort medium (the earlier tiers' model and effort), the CLI's own login on the
main subscription, `--setting-sources project`, `--strict-mcp-config`, no session persistence, 80
turns, 25 minutes. Every arm has Read, Edit, Write, Glob, Grep and Bash, the same prompt and a
fresh copy of the same project (git baseline, `node_modules` installed offline). Host: the signing
host's WSL (Ubuntu 26.04, 8 CPUs, 12 GiB), one run at a time, load 0.5-2 at run starts; jk on a
private home there, `JK_FORGE_CLI=0`, the owner's jk off PATH. The arms' order rotates per run.

| arm | what the agent has beyond the base tools |
|---|---|
| plain | nothing: grep, read, edit, and the project's own commands in the shell (`npm run typecheck`, `go test`, `node --test`) |
| jk | jk built from main 21f963bc as `jk agents` wires Claude Code (CLAUDE.md, `.mcp.json` with `jk mcp`, `.claude/settings.json` with its hook); before the agent starts, `jk build` and `jk code status --refresh` (timed apart: typeorm 0.1-2.5 s build, 11-25 s graph; the shop 0.1-2.5 s and 0.3-1.1 s) |
| lsp | tsserver as Claude Code itself offers it: the official `typescript-lsp` plugin (its `lspServers` entry verbatim: typescript-language-server 6.1.0 running the project's own tsserver) and `gopls-lsp` (gopls 0.25.0), `--plugin-dir`, the LSP tool. Chosen over a bridge of our own because it is what an agent user gets: no rename and no code actions, diagnostics pushed after edits |

**Tasks** (`ts/tasks.toml`; each graded without a model, its grader failing the untouched project and
passing a reference solution made without a model: `tsbench selfcheck`, `TestTSAgentBenchSelfcheck`):

- `ts1-usages` (typeorm @a68efba, 3,294 files, TypeScript 6.0.3): which files call
  `RelationMetadata.getEntityValue`; `ColumnMetadata` has a same-name method (122 textual calls in 34
  files, 14 files right). Pass: the exact set (the project's language service's references).
- `ts1-rename`: `ColumnMetadata.getEntityValue` to `readEntityValue` (93 references in 27 files,
  `src` and `test`), the decoy kept; a `Pick<ColumnMetadata, "getEntityValue">` key in a unit test is
  a string tsserver's rename leaves. Pass: tsc clean, the new name's references per file equal the
  old's, the decoy's unchanged.
- `ts1-signature`: `DriverUtils.buildAlias(driver, options, ...alias)` to `(driver, alias[], options?)`,
  38 calls in 9 files, another class's `buildAlias` a decoy. Pass: tsc clean with a probe of the new
  form, every call's parts and options the same as before, the same aliases returned.
- `ts1-move` (jk has no tool for it): `src/util/DateUtils.ts` to `src/util/date/`, 30 importers. Pass:
  tsc clean, nothing at the old path, the references' count kept.
- `poly1-route` (`fixtures/shop`: a Go orders API, its Go CLI client and a TypeScript client, written
  as a small real service, not for jk's anchors): the orders endpoints move to `/api/v2/…`,
  `/api/health` stays. Pass: Go and TypeScript checks, the old paths 404, the TypeScript client and
  the CLI work against the running server.
- `poly1-env`: `SHOP_REQUEST_TIMEOUT_MS` to `SHOP_HTTP_TIMEOUT_MS` (Go config and CLI, TypeScript
  config, tests, `.env.example`, compose, README). Pass: no old name in the sources, the checks, the
  Go config, the CLI and the TypeScript config read the new name and not the old.
- `poly1-fix`: three planted faults (a TypeScript type error, a rounding fault a TypeScript test
  catches, a Go store that forgets the cancel time). Pass: type-check and tests green, no test
  changed, hidden tests green.

**Results**, series `t1`, three runs per cell, median [min–max]; tokens in = input + cache read +
cache write; tool s is the time inside tool calls (from the stream's arrival times); jk or LSP calls
counts jk's MCP tools (build included) and LSP operations. USD is Claude Code's list price (the
subscription was billed).

| task | arm | pass | turns | tokens in | tokens out | wall s | tool s: jk / LSP / Bash | jk or LSP calls | USD |
|---|---|---|---|---|---|---|---|---|---|
| ts1-usages | plain | 2/3 (F1 0.96) | 6 [5–8] | 67k [55k–90k] | 1476 | 19 [14–20] | – / – / 0.7 | 0 | 0.34 |
| | jk | 3/3 | 3 [3–3] | 32k [32k–32k] | 549 | 7 [7–8] | 0.2 / – / 0.5 | 1 | 0.15 |
| | lsp | 3/3 | 7 [6–7] | 74k [68k–89k] | 1626 | 20 [20–22] | – / 0.5 / 0.6 | 1 | 0.34 |
| ts1-rename | plain | 3/3 | 9 [7–11] | 96k [82k–140k] | 2598 | 50 [38–62] | – / – / 27.2 | 0 | 0.44 |
| | jk | 3/3 | 7 [7–11] | 97k [96k–176k] | 2287 | 43 [40–92] | 8.7 / – / 11.7 | 3 | 0.49 |
| | lsp | 3/3 | 8 [7–9] | 104k [83k–118k] | 2633 | 52 [37–52] | – / 0.5 / 26.0 | 1 | 0.46 |
| ts1-signature | plain | 3/3 | 8 [7–11] | 111k [88k–179k] | 2593 | 47 [36–66] | – / – / 20.2 | 0 | 0.60 |
| | jk | 3/3 | 7 [5–14] | 142k [90k–345k] | 2225 | 31 [27–62] | 0.2 / – / 8.9 | 1 | 0.82 |
| | lsp | 3/3 | 7 [7–11] | 90k [84k–186k] | 2275 | 39 [28–46] | – / 0 / 16.1 | 0 | 0.48 |
| ts1-move | plain | 3/3 | 5 [4–6] | 60k [48k–82k] | 720 | 16 [14–22] | – / – / 8.0 | 0 | 0.30 |
| | jk | 3/3 | 5 [4–5] | 60k [55k–83k] | 824 | 25 [16–29] | 0 / – / 15.6 | 0 | 0.35 |
| | lsp | 3/3 | 5 [4–5] | 50k [40k–65k] | 832 | 17 [16–17] | – / 0 / 8.2 | 0 | 0.21 |
| poly1-route | plain | 3/3 | 6 [6–7] | 70k [68k–85k] | 1028 | 13 [13–17] | – / – / 2.8 | 0 | 0.30 |
| | jk | 3/3 | 6 [6–7] | 75k [64k–92k] | 935 | 12 [12–13] | 0.6 / – / 0.6 | 2 | 0.29 |
| | lsp | 3/3 | 6 [6–7] | 77k [77k–92k] | 1015 | 15 [14–15] | – / 0 / 2.7 | 0 | 0.32 |
| poly1-env | plain | 3/3 | 4 [4–5] | 36k [36k–46k] | 761 | 10 [10–11] | – / – / 2.5 | 0 | 0.16 |
| | jk | 3/3 | 6 [6–6] | 67k [55k–67k] | 908 | 11 [11–15] | 1.0 / – / 0.6 | 3 | 0.20 |
| | lsp | 3/3 | 4 [4–4] | 40k [40k–40k] | 663 | 11 [9–11] | – / 0 / 2.8 | 0 | 0.16 |
| poly1-fix | plain | 3/3 | 6 [5–8] | 77k [54k–102k] | 1135 | 17 [14–19] | – / – / 5.8 | 0 | 0.37 |
| | jk | 3/3 | 13 [13–14] | 168k [162k–193k] | 1746 | 20 [19–21] | 1.5 / – / 0.9 | 6 | 0.49 |
| | lsp | 3/3 | 5 [5–7] | 65k [58k–100k] | 975 | 15 [14–17] | – / 0 / 4.8 | 0 | 0.36 |

Totals over the 21 runs of each arm: plain 20 of 21 passed, 1.67M tokens in, 528 s, 2.52 USD; jk
21 of 21, 2.18M, 521 s, 2.79 USD; lsp 21 of 21, 1.64M, 484 s, 2.34 USD. A smoke series before it
(`smoke`, `ts1-usages`, one run each) ran the jk arm on a graph that was not warm: the first
`usages` took 79 s and answered from syntax only ("ask again"), the second 14 s, 109 s in all
against plain's 22 s and lsp's 39 s; the series above warms the graph before the agent.

**Reading.**
- **Every arm passes nearly everything.** These tier-1 tasks do not separate the arms on success:
  62 of 63 runs passed; the one failure is plain's usages answer missing `ColumnMetadata.ts`
  (grep-filtered out). The differences are cost and time.
- **jk wins the find-usages question clearly**: 3 turns, 7 s, 32k tokens, 0.15 USD against 6-7
  turns, 19-20 s, 67-74k tokens and 0.34 USD for both others, and exact every time. That win
  needs a warm graph: cold, on this 8-CPU host, the first answer cost 93 s of tool time.
- **jk added nothing, or cost something, everywhere else.** Rename: level (43 s against 50 and 52,
  tokens level), because jk's `rename` failed in all three runs and the agent finished by hand
  (below). Signature change: faster (31 s against 47 and 39) but the most tokens and dollars (142k,
  0.82 USD; one run took 14 turns and 345k). Move: jk has no tool; the agent used none; level.
  Route: level (12-15 s, 6 turns each); jk's route anchors named none of the clients. Env rename:
  jk lost (6 turns and 67k tokens against 4 and 36-40k) on a refused `rename` and an incomplete
  `usages`, then the same grep and sed. Build-and-fix: jk lost (13 turns, 168k tokens, 20 s against
  5-6 turns, 65-77k, 15-17 s): its build verdict showed one member's failure at a time, so the agent
  built six times.
- **tsserver through Claude Code's LSP tool added nothing.** The agent called it once in 6 of 21
  runs (usages and rename on typeorm), and each first call came back before the server had loaded
  the project: "Found 1 reference" (of 32) and "8 references across 1 file" (of 93), silently
  partial. No agent asked again in this series; they grepped, or wrote their own script on the
  compiler API. The lsp arm is plain's within noise (cheapest on move and signature by tokens).
- **The ordinary agent already has a type checker.** In 16 of the 36 typeorm runs (all three arms)
  the agent wrote a Node script on the project's own `typescript` package (`findRenameLocations`,
  `getReferencesAtPosition`, a codemod over the AST) and ran it from the shell. That, not grep, is
  the bar jk's TypeScript tools meet on these tasks.

**Product gaps found** (not fixed here), ranked by what they would have changed in these runs:
1. **The TypeScript rename and usages miss calls inside the declaring method's own body**: the 6
   recursive calls `this.referencedColumn.getEntityValue(...)` in `ColumnMetadata.getEntityValue`
   (usages: 86 sites where tsserver has 92). The rename's proof then failed and kept nothing, in
   3 of 3 runs (7.5-10 s of tool time, then the agent's own edit). Fixed, jk's rename would have
   been one call on this task (the `Pick<…, "getEntityValue">` key it also leaves is tsserver's gap
   too; tsc names it).
2. **The build verdict stops at the first failing member or stage** (poly1-fix): Go test failures
   first, then the TypeScript type error, then the TypeScript test failures, one build each. Every
   member's failures in one verdict would have saved about 7 turns and 90k tokens a run.
3. **The first question on a workspace with no graph** waits for the index and answers from syntax:
   79 s, then 14 s for the exact answer, on typeorm here (the 24-thread bench host measured 5.8 s for the first exact
   answer, `tk-ts-first-answer`). A user's first session meets this.
4. **`rename` refuses an env anchor** ("no declaration in this workspace is env:…") and `usages`
   for it misses the TypeScript read through `env: NodeJS.ProcessEnv = process.env`, the README and
   the test strings: the agent paid two calls and then grepped (3 of 3 runs).
5. **Route anchors find no client in an ordinary client**: a TypeScript client joining
   `config.apiUrl + "/api"` in one file with `"/orders"` in another, and a Go client
   `base + "/api/orders/" + id`, are not linked to the Go routes (`usages route:*`: 0 uses each).
6. The fixed bytes of jk's MCP surface (instructions and six tool cards) were not separable from
   the noise at equal turns here (poly1-route: 75k against 70k and 77k).

**Not verified:** a bigger model-independent spread (three runs a cell; the totals' differences of
10-30% are inside one cell's spread for most tasks); other agents and models; TypeScript 7
projects; harder (tier 2) tasks where the arms might differ on success; the LSP arm with a pause
for the project to load, or a bridge with rename locations; this host's cold index time against
the 24-thread bench host's (not profiled).

**Commands** (base `/var/tmp/orch/tk-ts-agent-bench` on the bench host, the prepared typeorm and npm
caches of "Branch `tk-ts-exact`" under its `src/`):

```
e2e/agentbench/ts/tsbench setup                       # jk from the tree, the projects, the language servers
e2e/agentbench/ts/tsbench selfcheck                   # no model: each grader fails the baseline, passes a solution
e2e/agentbench/ts/tsbench run --series t1 --runs 3    # 63 runs, about 45 minutes, 7.65 USD list price
e2e/agentbench/ts/tsbench report --series t1 --findings
```

## Branch `tk-ts-agent-bench2`: the TypeScript agent bench again, jk before a day of fixes against jk after (2026-12-13, JK-0QB7C, JK-XQDV3)

**What changed between the two jks.** jk-old is main 21f963bc, the jk of series t1 above. jk-new is
main cf368b05. In between: a use inside its declaration's own body is a graph edge; rename covers
overloads and string-literal type keys; a build keeps going past a failure and names what did not
run; a red verdict ends with a NEXT line ("4 of 5 members passed; failed: … Rerun only the failed
tests: build(kind=test, tests=[…]); once they pass, run the same call again"); env anchors are read
through parameters, `Setenv` and strings, and `rename env:X` works; route requests through client
wrappers link to the server's routes.

**Method.** Series t1's harness, model and settings: `claude -p` 2.1.346, `claude-opus-5-5`,
effort medium, the main subscription's login, the same host (the bench host's WSL, 8 CPUs,
12 GiB), one run at a time, load 0.8-4.8 at run starts. The changes:
- **Two jk arms, one per commit** (`tsbench setup --jk jk-old=21f963bc --jk jk-new=cf368b05`). Each
  is built from `git archive` of its commit and runs on its own private home. Both homes were warmed
  once on each project before the series (a prepared copy built, indexed and dropped).
- **Each arm against plain, and jk-new against the jk before it.** The LSP arm ran only on the new
  task. In t1 it behaved like plain on all seven tasks.
- **What the agent did, per run:** builds and test runs (jk's build tool, `jk build|test`, and the
  projects' own `go test`, `tsc`, `npm test`, `node --test` in the shell); scoped runs (a test
  selection); whether a verdict offered the scoped rerun and whether the agent then made one; every
  jk call with the head of its answer (a rename succeeded when its answer is not an error); and, on
  the anchor tasks, the `usages`/`rename` calls on an `env:`/`route:` address and how many of the
  reference solution's files their answers named.

**New task `multi1-fix`** (`fixtures/relay`, a webhook-delivery monorepo of five members, written as
an ordinary one: `services/gateway` and `services/delivery` in Go, `packages/routing`,
`packages/format` and `apps/console` in TypeScript, each with its own checks). Two independent faults
are planted in `services/delivery`:
- a backoff exponent off by one, caught by one of five retry tests that sleep for real (about 2.5 s
  green, 8 s red in jk's job; the failed test alone takes 1.5 s);
- a signature tolerance that accepts future-dated signatures.

The prompt says only that CI is red. Pass: every member's checks green, no test changed, and hidden
tests of both functions green (`tsbench selfcheck` covers it).

The red member was first TypeScript. A probe before any agent ran showed jk-new's offer there
naming the whole member, `jk test -S @relay/delivery`. A node test's container has two levels
(package, file), so the rerun names the container whole: no cheaper than the member again. The red
member was moved to Go, where the offer names the two failed cases.

**Results**, series t2, runs 1-3 per cell (ts1-signature's jk cells 1-5: repeated because their
medians differed), median [min-max]. Tokens in = input + cache read + cache write; USD is the list
price (the subscription was billed). Builds counts jk's build calls plus the projects' own checks
in the shell.

| task | arm | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | USD |
|---|---|---|---|---|---|---|---|---|
| ts1-usages | plain | 3/3 | 5 [4–5] | 51k [44k–69k] | 14 [14–17] | – / 0.5 | 0 | 0.30 |
| | jk-old | 3/3 | 3 [3–4] | 32k [32k–46k] | 8 [6–27] | 0.2 / 0.6 | 0 | 0.17 |
| | jk-new | 3/3 | 3 [3–3] | 32k [32k–32k] | 8 [7–19] | 0.4 / 0.5 | 0 | 0.15 |
| ts1-rename | plain | 3/3 | 8 [6–8] | 87k [69k–89k] | 30 [25–37] | – / 9.9 | 1 [1–2] | 0.37 |
| | jk-old | 3/3 | 9 [7–9] | 134k [98k–171k] | 72 [41–86] | 8.8 / 29.3 | 2 [2–4] | 0.53 |
| | jk-new | 3/3 | 3 [3–3] | 33k [33k–33k] | 21 [19–27] | 15.0 / 0 | 0 | 0.16 |
| ts1-signature | plain | 3/3 | 9 [8–12] | 137k [103k–177k] | 59 [40–80] | – / 18.2 | 3 [3–4] | 0.64 |
| | jk-old | 5/5 | 8 [5–13] | 116k [78k–260k] | 34 [26–52] | 0.5 / 10.8 | 2 [1–2] | 1.03 |
| | jk-new | 5/5 | 9 [6–13] | 183k [123k–246k] | 47 [28–73] | 0.2 / 17.4 | 1 [1–3] | 1.39 |
| ts1-move | plain | 3/3 | 6 [5–7] | 74k [62k–75k] | 19 [17–32] | – / 9.0 | 1 [1–2] | 0.30 |
| | jk-old | 3/3 | 5 [5–5] | 59k [58k–79k] | 16 [16–25] | 0 / 7.8 | 1 | 0.28 |
| | jk-new | 3/3 | 5 [5–5] | 57k [56k–81k] | 18 [17–19] | 0 / 7.9 | 1 | 0.28 |
| poly1-route | plain | 3/3 | 6 [5–8] | 78k [57k–98k] | 16 [14–17] | – / 2.7 | 2 [1–2] | 0.36 |
| | jk-old | 3/3 | 8 [6–10] | 88k [76k–121k] | 15 [13–17] | 0.9 / 0.6 | 1 [1–3] | 0.30 |
| | jk-new | 3/3 | 7 [7–8] | 86k [84k–87k] | 13 [12–17] | 0.6 / 0.6 | 1 | 0.32 |
| poly1-env | plain | 3/3 | 4 [4–5] | 36k [35k–47k] | 12 [8–13] | – / 2.9 | 1 [1–2] | 0.16 |
| | jk-old | 3/3 | 6 [5–7] | 53k [53k–81k] | 10 [9–12] | 1.0 / 0.5 | 1 [1–2] | 0.20 |
| | jk-new | 3/3 | 6 [5–6] | 57k [45k–57k] | 8 [6–10] | 1.4 / 0 | 2 [1–2] | 0.18 |
| poly1-fix | plain | 3/3 | 5 [5–5] | 59k [56k–62k] | 13 [13–14] | – / 4.4 | 3 [2–3] | 0.36 |
| | jk-old | 3/3 | 11 [9–14] | 153k [130k–174k] | 18 [15–20] | 1.4 / 0.7 | 6 [3–8] | 0.45 |
| | jk-new | 3/3 | 6 [6–6] | 80k [68k–84k] | 13 [9–13] | 0.9 / 0.5 | 2 | 0.32 |
| multi1-fix | plain | 3/3 | 6 [5–6] | 66k [53k–67k] | 23 [22–26] | – / 11.5 | 2 | 0.30 |
| | jk-old | 3/3 | 8 [7–9] | 89k [76k–90k] | 21 [20–26] | 8.2 / 0.5 | 4 | 0.35 |
| | jk-new | 3/3 | 5 [5–5] | 61k [59k–61k] | 14 [13–19] | 8.5 / 0.5 | 2 | 0.27 |
| | lsp | 3/3 | 6 [5–6] | 70k [54k–75k] | 21 [20–28] | – / 11.9 | 2 [2–3] | 0.34 |

Totals over runs 1-3 (24 runs an arm, 8 tasks): plain 24 of 24 passed, 1.75M tokens in, 578 s,
2.78 USD; jk-old 24 of 24, 2.24M, 599 s, 2.84 USD; jk-new 24 of 24, 1.75M, 424 s, 2.45 USD. 79 runs
in all, 9.52 USD list price.

On t1's seven tasks the series reproduces t1: jk-old (the same commit as t1's jk) 1.98M tokens and
532 s against t1's 2.18M and 521 s; plain 1.56M and 506 s against 1.67M and 528 s. jk-new's 1.57M
and 378 s on the same 21 runs is plain's tokens in 25% less wall.

**What the agents did with the new lines and tools**

| task | arm | rerun offered / taken (runs) | jk rename ok / calls | anchor queries a run | reference files the anchor answers named |
|---|---|---|---|---|---|
| multi1-fix | jk-new | 3 / 0 | – | – | – |
| ts1-rename | jk-old | – | 0 / 3 | – | – |
| | jk-new | – | 3 / 6 | – | – |
| poly1-env | jk-old | – | 0 / 2 | 1 | 0 [0–4] of 9 |
| | jk-new | 3 / 0 | 6 / 6 | 2 | 9 of 9 |
| poly1-route | jk-old | – | – | 1 | 1 of 6 |
| | jk-new | – | – | 1-2 | 1 of 6 |

- **The NEXT line on multi1-fix** was offered in 3 of 3 runs and taken in none. Both failures were in
  the first verdict, with their messages (`waits [200ms 400ms 800ms], want [100ms 200ms 400ms]`,
  `Verify at 1699999000 (tolerance 300) = true, want false`). The agent fixed both and made "the
  same call again" once, green: 2 builds a run. Under jk-old the same first verdict, without the
  line, led to the same two fixes. Then the agent ran the build again, and then `kind=check` and
  `kind=vet`, in 3 of 3 runs (4 builds, 3 more turns). The line's "once they pass, run the same
  call again" is the likely reason the jk-new agents stopped at one green build. This is inferred:
  nothing else in the green verdicts or the tool cards differs. No agent in any arm ran a single
  test. The scoped rerun's saving (1.5 s against 8 s) was never needed, because one reading of
  the verdict fixed everything.
- **Keep-going on poly1-fix.** jk-new's first verdict named the type error and the Go and TypeScript
  test failures together: 2 builds in 3 of 3 runs, against jk-old's 3-8 builds one failure at a time
  (the Go tests, then `FAIL check shop-web · 1 error`, then the TypeScript tests).
- **Rename on ts1-rename** (the self-use edges). The first `rename` in each jk-new run rewrote every
  call, the six recursive ones included, and its proof failed on
  `test/unit/metadata/column-metadata.test.ts`. The three `} as Pick<ColumnMetadata,
  "getEntityValue">` keys were listed as "Matched by name only, not edited (3): c1 inferred … If the
  build needs them, rename again with also=…", so nothing was kept (7-8 s). The agent called
  again with `also: "all"`: 96 edits in 27 files, proven, kept (8-13 s). That is 3 turns in all, no
  shell. jk-old's rename failed on the six recursive calls in 3 of 3 runs, as in t1, and the agent
  finished in the shell (41-86 s). The string-literal type key change did not cover this
  `Pick<…, "…">` key: it stayed an inferred candidate.
- **Env rename on poly1-env.** jk-new's `rename env:SHOP_REQUEST_TIMEOUT_MS` succeeded in 3 of 3
  runs: 7 edits in 6 files. It listed 11 more as candidates: the README, two error messages, the Go
  test's table of variables (set through a loop), and the TypeScript test's environment objects. It
  kept a red tree ("The tests of the edited members failed (the rename is kept)", with a NEXT line).
  The agent applied `also: "all"` and was green: two calls, no grep for the rename itself (one
  `Grep` to check). jk-old refused it in the 2 runs that tried ("no declaration in this workspace is env:…"),
  and its agents grepped and edited, as in t1.
- **Routes on poly1-route.** Both jk arms' agents called `usages route:*` and nothing narrower. The
  listing's counts changed: `GET /api/orders` 3 uses against 1, `POST /api/orders/{}/cancel` 2
  against 0. But it names only the definitions' file, so the agents grepped for the clients in both
  arms. Asked directly (a probe, not an agent), jk-new's `usages route:GET /api/orders` names
  `OrdersApi.list() web/src/orders.ts:66` and `shopctl.run() server/cmd/shopctl/main.go:49`;
  jk-old names only a test.

**Reading, per task** (jk-new against jk-old, then against plain; "solid" means the ranges do not
overlap; three runs cannot resolve a difference of 10-30%):
- **ts1-rename: jk-new wins, solid.** Against jk-old: 3 turns and 33k tokens against 7-9 and
  98-171k, 21 s against 72 s (41-86). Against plain: turns and tokens solid (3 against 6-8,
  33k against 69-89k), wall 21 [19-27] against 30 [25-37] (overlapping).
- **poly1-fix: jk-new wins against jk-old, solid** (6 turns against 9-14, 80k against 130-174k).
  Against plain it is level on wall (13 s each) and still costs more tokens (68-84k against
  56-62k, solid). The verdict's fixed bytes and a read of the results are the difference.
- **multi1-fix: jk-new wins against jk-old, solid** (5 turns against 7-9, 59-61k against 76-90k).
  Against plain: faster (13-19 s against 22-26 s, solid), tokens level (59-61k against 53-67k).
  The LSP arm is plain's.
- **poly1-env: jk-new against jk-old is inside the spread** (8 s against 10, 57k against 53k).
  The rename now works but costs the same turns as the grep it replaced. Against plain: still
  more tokens (45-57k against 35-47k, nearly solid) and turns (5-6 against 4-5); wall slightly
  lower, inside the spread.
- **poly1-route: inside the spread everywhere** (13-16 s, 78-88k tokens).
- **ts1-usages: no change** (the same answer; 3 turns, 32k). The win against plain stands as in t1
  (32k against 44-69k).
- **ts1-move: no change** (no jk tool; all arms 5-6 turns).
- **ts1-signature: no attributable difference.** jk-new's median is worse (183k tokens, 47 s
  against jk-old's 116k and 34 s over five runs each), but the ranges overlap almost entirely
  (123-246k against 78-260k). jk's part was the same in both arms: one `usages`, the same 38
  sites in 8 files, the first 2,500 characters of the answer identical. The rest is the agent's
  own codemod in the shell, which varies run to run.

**Where jk-new measured worse than jk-old:** ts1-signature's medians, which are not attributable
(above). ts1-rename's jk tool time, 15 s against 8.8 s: two rename calls of 7-13 s each against
one failed call. The run's wall is still a third of jk-old's. poly1-env's tokens, 57k against 53k,
inside the spread. ts1-move's wall, 18 s against 16 s, inside the spread, with no jk tool called.
Nothing solid.

**Product gaps that remain**, ranked by what they would have changed in these runs:
1. **A rename keeps a red tree or fails its proof on uses it only lists.** On ts1-rename the
   `Pick<ColumnMetadata, "getEntityValue">` keys are inferred candidates, so the first call is
   rolled back (7-8 s, a turn) in 3 of 3 runs. On poly1-env the Go test's variable table and the
   TypeScript test's environment objects are candidates, so the first call keeps failing tests.
   Each cost one extra call and turn in every run. Fixed, both tasks would take one call.
2. **On a TypeScript member the scoped rerun is the whole member** (`jk test -S @relay/delivery`):
   no cheaper than running it again. It names cases only where the container has one level (Go,
   Java). Not met by an agent here, because the task's red member is Go.
3. **`usages route:*` gives counts, not sites.** No agent asked for a single route, so the
   client-wrapper links (which work: `web/src/orders.ts:66`, `server/cmd/shopctl/main.go:49`) were
   never seen. The agents grepped as in t1.
4. **Against plain, jk still costs tokens on the small shop tasks** (poly1-env 57k against 36k,
   poly1-fix 80k against 59k, poly1-route 86k against 78k): the MCP surface's fixed bytes and the
   extra turns.
5. A Go test failure's location drops the package directory (`at services/delivery/retry_test.go:44`
   for `services/delivery/internal/retry/retry_test.go`) in both jks. The agents opened the right
   file anyway.

**Not verified:** a difference of 10-30% (three runs a cell; only the cells called solid above
are outside their spread); whether agents take the scoped rerun when a fix needs more than one try
(every multi1 run fixed both faults from the first verdict); the LSP arm on the seven t1 tasks
(skipped, as planned); other models and agents; the first index's cost (the homes were warm).

**Commands** (base `/var/tmp/orch/tk-ts-agent-bench` on the bench host, series t1's base reused):

```
e2e/agentbench/ts/tsbench setup --jk jk-old=21f963bc --jk jk-new=cf368b05
e2e/agentbench/ts/tsbench selfcheck                     # 16 of 16 OK
e2e/agentbench/ts/tsbench run --series t2 --runs 3 --arm plain --arm jk-old --arm jk-new
e2e/agentbench/ts/tsbench run --series t2 --runs 3 --task multi1-fix --arm lsp
e2e/agentbench/ts/tsbench run --series t2 --first-run 4 --runs 2 --task ts1-signature --arm jk-old --arm jk-new
e2e/agentbench/ts/tsbench report --series t2 --findings
```

## Branch `tk-bench-t3`: the TypeScript agent bench a third time, and the earlier Java and Go tasks against plain tools (2026-12-13, JK-0QB7C, JK-XQDV3)

Two series on the same harness, host, model and settings as series t2 above: `claude -p` 2.1.346,
`claude-opus-5-5`, effort medium, the main subscription's login, the bench host's WSL (8 CPUs,
12 GiB), one run at a time, load 0.0-3.5 at run starts, three runs a cell, each jk on a private home
warmed once per project before the series (`tsbench warm`: a copy built, indexed, wired and
dropped). 114 agent runs, 10.01 USD list price (the subscription was billed). Every run passed its
check. "Solid" below means the ranges do not overlap; three runs cannot resolve 10-30%.

### Series t3: TypeScript and polyglot, jk-old (cf368b05) against jk-new (0b3a16a8) and plain

**What changed between the two jks** (cf368b05..0b3a16a8): a rename takes in one call the
name-only uses its proof or the tests need (a `Pick<T, "k">` key is an exact use; an env test table
read through a fallback); a kind's listing (`usages route:*`, `env:*`) names each anchor's use
sites with their holders; a red node member's rerun names the failed files and cases; rerun
commands are quoted. jk-old is t2's jk-new (its build and home reused, moved to the jk-old slot);
the 21f963bc build and home were deleted. Tasks: t2's, less ts1-signature and ts1-move (no jk tool
changed for them), ts1-usages kept as a control. 54 runs, 4.46 USD.

| task | arm | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | USD |
|---|---|---|---|---|---|---|---|---|
| ts1-rename | plain | 3/3 | 8 [6–8] | 91k [69k–98k] | 30 [28–52] | – / 10.5 | 1 [1–4] | 0.38 |
| | jk-old | 3/3 | 3 | 33k | 20 [19–22] | 15.2 / 0 | 0 | 0.22 |
| | jk-new | 3/3 | 2 [2–3] | 21k [21k–33k] | 14 [14–23] | 10.4 / 0 | 0 [0–1] | 0.13 |
| poly1-env | plain | 3/3 | 4 | 36k | 9 [9–10] | – / 2.4 | 1 | 0.16 |
| | jk-old | 3/3 | 5 [5–6] | 57k [45k–59k] | 9 [8–10] | 1.4 / 0.4 | 1 [1–2] | 0.19 |
| | jk-new | 3/3 | 2 [2–4] | 21k [21k–43k] | 8 [6–10] | 2.4 / 0 | 0 [0–1] | 0.13 |
| poly1-route | plain | 3/3 | 6 [6–7] | 73k [72k–89k] | 17 [13–18] | – / 2.7 | 1 | 0.33 |
| | jk-old | 3/3 | 6 | 62k [60k–67k] | 12 [12–13] | 0.6 / 0.5 | 1 | 0.25 |
| | jk-new | 3/3 | 8 [5–8] | 77k [59k–93k] | 13 [10–14] | 0.7 / 0.6 | 1 | 0.27 |
| poly1-fix | plain | 3/3 | 5 [5–7] | 66k [66k–92k] | 15 [13–15] | – / 4.8 | 3 [2–4] | 0.42 |
| | jk-old | 3/3 | 6 [5–6] | 71k [67k–82k] | 11 [10–13] | 1.0 / 0.5 | 2 | 0.32 |
| | jk-new | 3/3 | 6 [5–6] | 70k [67k–75k] | 10 [10–12] | 0.9 / 0.5 | 2 | 0.31 |
| multi1-fix | plain | 3/3 | 5 [5–6] | 54k [54k–62k] | 26 [22–26] | – / 11.3 | 2 | 0.29 |
| | jk-old | 3/3 | 5 [5–6] | 61k [60k–75k] | 15 [14–16] | 7.9 / 0.5 | 2 | 0.23 |
| | jk-new | 3/3 | 5 [5–7] | 61k [47k–75k] | 15 [14–15] | 7.5 / 0.5 | 2 [2–4] | 0.23 |
| ts1-usages | plain | 3/3 | 6 [5–7] | 60k [54k–74k] | 24 [16–25] | – / 4.5 | 0 | 0.31 |
| | jk-old | 3/3 | 3 | 32k | 6 [6–7] | 0.2 / 0.5 | 0 | 0.15 |
| | jk-new | 3/3 | 3 | 32k | 7 [6–7] | 0.2 / 0.5 | 0 | 0.15 |

Totals (18 runs an arm): plain 1.18M tokens in, 369 s, 104 turns, 1.89 USD; jk-old 0.96M, 222 s,
85 turns, 1.36 USD; jk-new 0.88M, 209 s, 79 turns, 1.21 USD. jk's preparation before the agent
(`jk build`, `jk code status --refresh`) is outside these: 148 s and 155 s over 18 runs.

**What the agents did**

| task | arm | jk rename ok / calls | anchor queries a run | reference files the anchor answers named | rerun offered / taken |
|---|---|---|---|---|---|
| ts1-rename | jk-old | 3 / 6 | – | – | – |
| | jk-new | 3 / 3 | – | – | – |
| poly1-env | jk-old | 6 / 6 | 2 | 9 of 9 | 3 / 0 |
| | jk-new | 3 / 3 | 1 | 9 of 9 | 0 / 0 |
| poly1-route | jk-old | – | 1 | 1 of 6 | – |
| | jk-new | – | 1 | 4 of 6 | – |
| multi1-fix | jk-old, jk-new | – | – | – | 3 / 0 each |

- **ts1-rename takes one call now: yes, 3 of 3.** jk-new's single `rename` made 96 edits in 27
  files, the three `Pick<ColumnMetadata, "getEntityValue">` keys included, proven and kept
  (9.6-10.6 s); two agents replied DONE on the next turn, one grepped for string keys and ran
  `npm run typecheck` first. jk-old's first call failed its proof on those keys in 3 of 3 runs
  and the agent called again with `also: "all"` (two calls, 15 s of jk time), as in t2.
- **poly1-env takes one call now: yes, 3 of 3.** "Renamed env:SHOP_REQUEST_TIMEOUT_MS …: 7 edits in
  6 files … Edited by name only (11), as without them the tests of server, web failed": the README,
  error messages and both test tables in the same call. Two agents stopped there (2 turns, 21k
  tokens); one grepped and built once more. jk-old listed the 11 as "Matched by name only, not
  edited" and every agent made a second call with `also: "all"`, then grepped and built.
- **poly1-route: the listing names the clients, and the agents still grep (3 of 3).** jk-new's
  `usages route:*` (the only anchor call any agent made) now lists each route's uses with holders:
  `OrdersApi.list() web/src/orders.ts:66 (inferred)`, `shopctl.run() server/cmd/shopctl/main.go:49
  (inferred)` and the tests: 4 of the reference solution's 6 files (not the README nor
  `web/test/orders.test.ts`, which hold the paths as text). Every jk-new agent then grepped for
  `/api/orders` across the tree, as the jk-old and plain agents did, and edited with sed. The
  longer listing bought nothing measurable: jk-new 8 [5–8] turns, 77k tokens against jk-old's 6 and
  62k (overlapping ranges).
- **multi1-fix and poly1-fix**: as in t2. The NEXT line was offered in 3 of 3 multi1 runs in both jk
  arms and taken in none: both faults were in the first verdict, fixed together, one green build.
  One jk-new run added `kind=vet` and `kind=check` after the green build (4 builds).
- **ts1-usages** (control): unchanged, 3 turns and 32k tokens in both jk arms, exact.

**Reading, per task.** jk-new against plain: ts1-rename solid on turns, tokens and wall (2-3 turns
against 6-8, 21-33k against 69-98k, 14-23 s against 28-52 s); ts1-usages solid as in t1 and t2;
poly1-fix and multi1-fix solid on wall only (10-12 s against 13-15, 14-15 against 22-26; tokens
overlap); poly1-env better medians (2 turns, 21k against 4 and 36k), ranges overlapping (one run
grepped and built); poly1-route inside the spread. jk-new against jk-old: poly1-env solid on turns
and tokens (2-4 and 21-43k against 5-6 and 45-59k); ts1-rename better medians (2 turns, 21k, 14 s
against 3, 33k, 20 s), ranges touching at 3 turns and 33k.

**Where jk-new measured worse than jk-old:** poly1-route (8 turns and 77k tokens against 6 and 62k,
ranges overlapping): the bigger listing and the same grep after it. Nothing solid.

### Series jg1: the earlier Java and Go tasks, plain tools against jk, on the TypeScript bench's terms

**The terms changed against "Agent bench, tier 1 (2026-11-29 …)"; the two tables do not compare.**
There the agent had file tools only (no shell), its "vanilla" arm was jk's build loop without graph
tools (not plain tools), the prompt opened "You are working in a JumpKick (jk) project", the model
ran through the second subscription's launcher, and the Java tasks were graded by `jk build -S`.
Here:
- the tasks run in `tsbench` (ported, not the earlier driver: it has the plain and jk arms with a
  shell, private homes, per-commit builds and a selfcheck): `e2e/agentbench/ts/javago.toml` and
  `javago.py`. Each prompt and answer is the earlier one, word for word; a question gets the earlier
  harness's answer-format paragraph, a change its "keep the existing tests passing", then tsbench's
  TAIL ("work only inside it, do not use git, reply DONE");
- **plain**: no jk anywhere (no MCP, no AGENTS.md, no hook; the project's `jk.toml` and
  `jk-lock.toml` removed), Read, Edit, Write, Glob, Grep and Bash, and the project's own tools in
  the shell: Go 1.27.2; for Java a JDK 25 (`JAVA_HOME`) and Maven 3.9.11 (`mvn`: offline, a private
  repository fetched once from Maven Central by `tsbench setup --javago`). commons-lang is
  upstream's Maven build at 155db038d; the smoke fixture has no build file in this arm (bare sources:
  `javac`);
- **jk**: jk at 0b3a16a8 with the Java pack built from the same commit (`packs/java/assemble.sh`),
  as `jk agents` wires Claude Code, over the same tree plus jk's files (commons-lang keeps its
  `pom.xml` beside the corpus's `jk.toml`, put in this jk's format by `jktree-form`); the same shell
  and tools as plain;
- grading: the earlier criteria with a tool-neutral runner: F1 >= 0.9 with the earlier keys for a
  question; hidden files compiled with the sources (`javac` over the main sources where the earlier
  harness ran `jk build -S`; `go test ./...` where it ran `jk test`) and the field rename's
  `smoke-check.sh`; both for edit-ask. `tsbench selfcheck`: every task fails untouched and passes a
  reference solution made without a model (gopls's rename for the Go renames).

60 runs, 5.55 USD. "mem" is the host's memory in use at its peak during the agent (MemTotal -
MemAvailable; jk's daemon, started for the preparation, is already in the level at the start).

| task | arm | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | USD |
|---|---|---|---|---|---|---|---|---|
| smoke-callers (Java, tier 0) | plain | 3/3 | 4 | 36k [35k–36k] | 6 | – / 0.5 | 0 | 0.14 |
| | jk | 3/3 | 3 | 31k | 4 [4–5] | 0.0 / 0.4 | 0 | 0.11 |
| smoke-rename (Java, tier 0) | plain | 3/3 | 5 [4–6] | 44k [35k–53k] | 12 [10–12] | – / 0.9 | 1 | 0.19 |
| | jk | 3/3 | 6 [6–7] | 67k [56k–68k] | 11 [8–11] | 0.4 / 0.5 | 2 [1–2] | 0.21 |
| go0-callers (Go, tier 0) | plain | 3/3 | 5 [4–5] | 46k [37k–48k] | 7 [7–8] | – / 0.5 | 0 | 0.18 |
| | jk | 3/3 | 3 | 30k | 4 [4–5] | 0.1 / 0.4 | 0 | 0.10 |
| go0-rename (Go, tier 0) | plain | 3/3 | 6 [5–7] | 57k [47k–66k] | 11 [11–14] | – / 0.8 | 1 [1–2] | 0.24 |
| | jk | 3/3 | 5 [4–5] | 51k [40k–51k] | 7 [6–7] | 0.4 / 0.5 | 0 | 0.14 |
| cl-impact-ispackage | plain | 3/3 | 12 | 193k [179k–206k] | 38 [30–39] | – / 0.7 | 0 | 0.76 |
| | jk | 3/3 | 4 | 76k | 11 [11–12] | 0.1 / 0.5 | 0 | 0.58 |
| j1-edit-ask-containsonce | plain | 3/3 | 10 [10–16] | 120k [105k–220k] | 253 [48–791] | – / 212.5 | 2 [1–3] | 0.67 |
| | jk | 3/3 | 9 [7–13] | 113k [77k–171k] | 116 [50–132] | 93.6 / 0.7 | 2 [1–3] | 0.52 |
| smoke-rename-field | plain | 3/3 | 4 | 34k | 10 [8–11] | – / 0.9 | 1 | 0.16 |
| | jk | 3/3 | 6 [5–7] | 66k [44k–69k] | 10 [9–11] | 0.6 / 0.5 | 2 [1–3] | 0.20 |
| go1-impact-pflag | plain | 3/3 | 6 | 62k [61k–68k] | 14 [14–17] | – / 0.5 | 0 | 0.30 |
| | jk | 3/3 | 6 [5–6] | 72k [71k–88k] | 14 [12–14] | 0.1 / 0.5 | 0 | 0.34 |
| go1-rename-total | plain | 3/3 | 5 [4–5] | 41k [35k–41k] | 8 | – / 0.8 | 1 [1–2] | 0.15 |
| | jk | 3/3 | 6 [5–6] | 63k [52k–63k] | 8 [7–9] | 0.7 / 0.5 | 1 | 0.16 |
| go1-edit-ask-bonus | plain | 3/3 | 3 | 30k | 9 [8–10] | – / 0.7 | 1 | 0.20 |
| | jk | 3/3 | 4 [4–5] | 36k [36k–47k] | 7 [7–10] | 0.4 / 0.5 | 1 | 0.22 |

Totals: tier 0 (12 runs an arm) plain 0.54M tokens in, 110 s, 59 turns, 0.75 USD; jk 0.52M, 75 s,
51 turns, 0.56 USD. Tier 1 (18 runs an arm) plain 1.53M, 1,325 s, 125 turns, 2.24 USD; jk 1.30M,
450 s, 106 turns, 2.01 USD. jk's preparation before the agent is outside these: 609 s over its 30
runs, 90-107 s of it per commons-lang run (`jk build` runs commons-lang's 95,955 tests; cached
after the first, not free). Without the one plain run that waited 12 minutes on its own watcher
(below), plain's tier-1 wall is 534 s.

Memory (host, peak during the agent): commons-lang edit-ask 3.8-4.9 GiB with jk (its full test run)
against 2.4-4.0 GiB with Maven; everything else under 2 GiB. No run came near the 12 GiB.

**What the agents did**
- **cl-impact-ispackage: jk wins, solid** (4 turns, 76k, 11-12 s against 12, 179-206k, 30-39 s;
  0.58 USD against 0.76). Every jk run made two
  `usages(transitive=true)` calls: the first is cut at its 2,000-token default ("TRUNCATED: showing
  33 of 143 lines … stopped at 8 hops"), the second raises `token_budget` and `max_hops` and is
  complete (137 callers in 14 files, 44 in main sources, 93 in tests). Plain agents traced the call
  chain by hand with grep and sed over 12 turns; all were exact.
- **go1-impact-pflag: jk loses on tokens, solid** (72k [71–88k] against 62k [61–68k]; turns and wall
  level). The one `usages(transitive=true)` came back truncated (74 of 187 lines; 162 of its 177
  callers are in tests) and "Not complete: lines marked (inferred) or (ambiguous)". No agent asked
  again; each grepped the chain as the plain agents did, with jk's answer on top.
- **The trap renames: jk loses on tokens, solid, on all three** (smoke-rename 56-68k against
  35-53k; smoke-rename-field 44-69k against 34k; go1-rename-total 52-63k against 35-41k; turns 1-2
  more, wall level). `rename` itself worked in 9 of 9 calls (field with getter and setter: "8 edits
  in 2 files … With it: getOwner() → getHolder"). What it left, every run: the Thymeleaf template's
  `${account.owner}` (neither edited nor listed); Go's `{{.Total}}` in a `text/template` (the kept
  rename's test run failed on it, so the agent saw it); doc comments (`{@code Ledger.post}`,
  `// Total is …`), which the agents then fixed too. Each run: rename, grep, sed, build again.
  The plain agents did one grep, one sed (or a rewrite of the small file) and a compile.
- **j1-edit-ask-containsonce: inside the spread on turns and tokens; jk's wall 116 s [50-132]
  against plain's 253 s [48-791].** Two jk runs called `build(suites=["StringUtilsContainsTest"])`,
  got "unknown test suite StringUtilsContainsTest; the members have integration, test", and then ran
  the whole build (95,955 tests, 86-93 s); the third ran `tests=[…]` (26 tests, 12 s). One jk run
  asked `usages` after its edit and got "8 unverified: matched by name only … 2 of 629 files have
  only syntactic facts" (the edited StringUtils), and grepped. Plain agents ran `mvn test` in the
  background; one then waited with `until ! pgrep -f "surefire|maven"`, which matches its own
  shell, for 12 minutes until it killed the loop (790 s, the series' longest run). That is the
  plain arm's own failure and counts as measured; without it plain's j1 is 48 and 253 s.
- **Tier 0**: jk wins the two caller questions, solid (3 turns, 30-31k, 4-5 s against 4-5,
  35-48k, 6-8 s); go0-rename solid on wall (6-7 s against 11-14), level on tokens; smoke-rename
  loses on tokens (above).
- **go1-edit-ask-bonus**: no jk tool but `build` was used (the answer from reading the 305-line
  module); jk 36k against plain's 30k, solid: MCP's fixed bytes. Wall level.

**Per task, jk against plain (solid only where ranges do not overlap)**: jk wins cl-impact-ispackage
(turns, tokens, wall), go0-callers and smoke-callers (turns, tokens, wall), go0-rename (wall).
Plain wins on tokens: smoke-rename, smoke-rename-field, go1-rename-total, go1-impact-pflag,
go1-edit-ask-bonus. Inside the spread: j1-edit-ask-containsonce (jk's median wall half of plain's).

### Product gaps, ranked by what they would have changed in these runs

1. **A rename in Java or Go leaves the names that text holds and does not list them** (templates:
   Thymeleaf `${account.owner}`, Go `text/template` `{{.Total}}`; doc comments `{@code Ledger.post}`).
   TypeScript and env renames now apply name-only uses the tests need; these three tasks lost 20-30k
   tokens and 1-2 turns a run to the grep, sed and second build that followed (9 of 9 runs).
2. **Transitive `usages` is cut at its 2,000-token default, and tests fill it** (cl: 93 of 137 in
   tests; pflag: 162 of 177). A second call on commons-lang (3 of 3), a fall-back to grep on pflag
   (3 of 3, where jk then cost more than plain). The question asked for main sources; a scope (or
   main sources first) within the default would answer both in one call.
3. **`build(suites=[<a class>])` fails and the agent runs everything**: "unknown test suite
   StringUtilsContainsTest" did not point at `tests=`; 2 of 3 j1 runs then ran 95,955 tests (86-93 s).
4. **`usages` right after an edit answers from syntax for the edited file** ("8 unverified … only
   syntactic facts"): the agent grepped to confirm (1 of 3 j1 runs).
5. **The route listing's client sites are seen and not trusted**: `(inferred)`, and the README and
   test files that hold the paths as text are not in it, so 3 of 3 agents grepped anyway; no saving
   on poly1-route.
6. **jk's fixed bytes on small fixtures** (go1-edit-ask-bonus 36k against 30k with no graph call).
7. **jk's preparation on commons-lang** (90-107 s a sandbox, its full test suite) is outside the
   agent's wall and real for a user's first build.

**Not verified:** differences of 10-30% (three runs a cell); other models and agents; the LSP arm
(not run); a jk arm without plain's JDK and Maven on PATH (no jk agent called `mvn` or `javac`; plain
agents compiled the smoke fixture with `javac` and ran `mvn` on commons-lang); the first
index on a cold home (homes were warm); the earlier 2026-11-29 numbers on these terms (not rerun:
its arms and driver were not); Windows and macOS.

**Commands** (base `/var/tmp/orch/tk-ts-agent-bench` on the bench host, t2's base reused):

```
packs/java/assemble.sh                                        # with JK_PACK_BUILD_HOME; packs/ copied to <base>/packs-jk-new
TSBENCH_JDK=<a JDK 25> TSBENCH_COMMONS_LANG=<the corpus's commons-lang> \
  e2e/agentbench/ts/tsbench setup --jk jk-new=0b3a16a8 --javago
e2e/agentbench/ts/tsbench selfcheck                           # 18 tasks, 36 of 36 OK
e2e/agentbench/ts/tsbench warm --arm jk-old --task poly1-env
e2e/agentbench/ts/tsbench warm --arm jk-new --task ts1-usages --task poly1-env --task multi1-fix \
  --task go0-callers --task go1-impact-pflag --task smoke-callers --task cl-impact-ispackage
e2e/agentbench/ts/tsbench run --series t3 --runs 3 --arm plain --arm jk-old --arm jk-new \
  --task ts1-rename --task poly1-env --task poly1-route --task poly1-fix --task multi1-fix --task ts1-usages
e2e/agentbench/ts/tsbench run --series jg1 --runs 3 --arm plain --arm jk-new --task smoke-callers \
  --task smoke-rename --task go0-callers --task go0-rename --task go1-impact-pflag --task go1-rename-total \
  --task go1-edit-ask-bonus --task cl-impact-ispackage --task j1-edit-ask-containsonce --task smoke-rename-field
e2e/agentbench/ts/tsbench report --series t3 --findings
```

## Branch `bench-merged`: series t4, TypeScript and polyglot again, jk at e81c2933 against 0b3a16a8 and plain (2026-12-14, JK-0QB7C)

On t3's harness, model and settings: `claude -p` 2.1.346, `claude-opus-5-5`, effort
medium, the main subscription's login, the bench host's WSL (8 CPUs, 12 GiB), one run at a time,
each jk on a private home warmed once per project before the series (`tsbench warm`), the turn cap
80 and the 25-minute cap of every task. The harness is `bench-merged`: t3's tsbench with the
Woodpecker tasks of `tk-bench-large` cherry-picked onto it (`tsbench selfcheck`: 25 tasks, 50 of 50
OK on the workstation; the seven Woodpecker tasks again on the bench host, 14 of 14 OK). USD is the
list price (the subscription was billed). "Solid" means the ranges do not overlap; three runs
cannot resolve 10-30%.

**jk-new is e81c2933, not the `signature` batch.** Local `main` had not moved past e81c2933 when
the series started (the next batch, with `signature`, `.vue` files and route-client links, waits on
a build-performance fix). So t4 measures the six commits 0b3a16a8..e81c2933 (MCP instructions point
at the AGENTS.md section, `diagnostics` off the default list, tighter cards; a green verdict names
the checks that ran; `target/` ignores itself; a test selection matching nothing fails), and its
ts1-signature rows are a control: no jk arm has a signature tool.

jk-old is t3's jk-new (its build, home and Java pack moved to the jk-old slot; the cf368b05 build
and home were deleted). jk-new reuses the Java pack built from 0b3a16a8 (`packs/java` did not change
between the two commits). 85 runs (ts1-signature's jk cells 5 runs), all passed, 8.42 USD.
"First request" is the context of the agent's first model call (input, cache read and cache write):
the system prompt, tool list, AGENTS.md and the task's prompt, before any tool ran.

| task | arm | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | first request | USD |
|---|---|---|---|---|---|---|---|---|---|
| ts1-signature | plain | 3/3 | 9 [9–10] | 129k [118k–158k] | 46 [34–70] | – / 16.9 | 2 [1–2] | 7,490 | 0.61 |
| | jk-old | 5/5 | 9 [6–10] | 140k [107k–208k] | 40 [30–168] | 0.3 / 15.0 | 2 [1–3] | 9,734 | 1.10 |
| | jk-new | 5/5 | 10 [8–12] | 204k [93k–249k] | 52 [43–70] | 7.2 / 23.0 | 2 [1–4] | 9,346 | 1.19 |
| poly1-env | plain | 3/3 | 4 [4–5] | 36k [36k–45k] | 11 [10–11] | – / 2.5 | 1 [1–2] | 7,367 | 0.16 |
| | jk-old | 3/3 | 3 [3–5] | 32k [32k–55k] | 7 [7–12] | 2.4 / 0.5 | 0 [0–2] | 9,609 | 0.14 |
| | jk-new | 3/3 | 3 [3–4] | 31k [31k–42k] | 9 [6–14] | 4.3 / 0.4 | 0 [0–1] | 9,222 | 0.13 |
| poly1-fix | plain | 3/3 | 6 [6–7] | 75k [75k–86k] | 17 [14–19] | – / 4.9 | 4 [3–5] | 7,323 | 0.37 |
| | jk-old | 3/3 | 6 [5–6] | 69k [68k–83k] | 11 [10–13] | 0.9 / 0.5 | 2 | 9,566 | 0.31 |
| | jk-new | 3/3 | 6 [5–6] | 68k [67k–75k] | 10 [10–12] | 0.9 / 0.5 | 2 | 9,179 | 0.30 |
| poly1-route | plain | 3/3 | 6 [6–7] | 73k [70k–97k] | 16 [13–17] | – / 2.5 | 1 | 7,439 | 0.34 |
| | jk-old | 3/3 | 6 [6–9] | 77k [68k–106k] | 14 [10–18] | 0.8 / 0.5 | 1 [1–2] | 9,681 | 0.30 |
| | jk-new | 3/3 | 6 [6–7] | 75k [72k–86k] | 13 [12–14] | 0.7 / 0.6 | 1 | 9,293 | 0.27 |
| ts1-rename | plain | 3/3 | 7 [7–8] | 77k [74k–86k] | 41 [30–44] | – / 17.2 | 2 [1–3] | 7,395 | 0.35 |
| | jk-old | 3/3 | 3 [2–3] | 33k [21k–33k] | 21 [17–28] | 12.7 / 1.0 | 0 | 9,640 | 0.14 |
| | jk-new | 3/3 | 3 [2–3] | 32k [20k–32k] | 16 [14–26] | 9.9 / 0.5 | 0 | 9,252 | 0.13 |
| ts1-usages | plain | 3/3 | 6 [4–7] | 55k [52k–68k] | 23 [12–26] | – / 7.1 | 0 | 7,440 | 0.29 |
| | jk-old | 3/3 | 3 | 32k | 8 [7–9] | 0.2 / 0.6 | 0 | 9,687 | 0.15 |
| | jk-new | 3/3 | 3 | 31k | 7 [7–8] | 0.4 / 0.5 | 0 | 9,299 | 0.14 |
| ts1-move | plain | 3/3 | 4 [3–5] | 51k [46k–68k] | 17 [15–17] | – / 7.8 | 1 | 7,348 | 0.34 |
| | jk-old | 3/3 | 5 | 58k [56k–58k] | 18 [17–22] | 0.0 / 8.8 | 1 | 9,590 | 0.22 |
| | jk-new | 3/3 | 5 [5–7] | 54k [53k–74k] | 25 [22–33] | 0.3 / 9.9 | 1 [1–2] | 9,203 | 0.23 |
| go1-edit-ask-bonus | plain | 3/3 | 4 | 40k [40k–41k] | 10 [10–11] | – / 0.8 | 1 | 7,508 | 0.21 |
| | jk-old | 3/3 | 5 | 48k [47k–48k] | 10 [10–11] | 0.4 / 0.5 | 1 | 9,763 | 0.24 |
| | jk-new | 3/3 | 5 | 45k [45k–46k] | 9 [9–11] | 0.6 / 0.5 | 1 | 9,375 | 0.21 |
| smoke-rename-field | plain | 3/3 | 4 [4–5] | 34k [34k–44k] | 10 [9–13] | – / 0.9 | 1 | 7,332 | 0.17 |
| | jk-old | 3/3 | 5 | 57k [56k–57k] | 10 [8–11] | 0.3 / 0.5 | 1 | 9,817 | 0.20 |
| | jk-new | 3/3 | 6 [5–7] | 65k [52k–77k] | 12 [9–12] | 0.4 / 0.5 | 1 [1–2] | 9,431 | 0.20 |

Totals over runs 1-3 (27 runs an arm): plain 1.81M tokens in, 567 s, 155 turns, 2.84 USD; jk-old
1.78M, 554 s, 137 turns, 2.41 USD; jk-new 1.78M, 486 s, 143 turns, 2.28 USD. The seven TypeScript
and polyglot tasks alone (21 runs an arm): plain 1.58M, 504 s, 130 turns, 2.47 USD; jk-old 1.47M,
494 s, 107 turns, 1.97 USD; jk-new 1.45M, 423 s, 110 turns, 1.86 USD. The two Java/Go tasks (6 an
arm): plain 0.23M, 63 s, 25 turns; jk-old 0.31M, 60 s, 30 turns; jk-new 0.33M, 63 s, 33 turns.
jk's preparation (`jk build`, `jk code status --refresh`) is outside these: 253 s (jk-old) and
276 s (jk-new) over 27 runs.

**The answers t4 was run for**

- **Fixed tokens a request: down 387, not 430-477.** The first request is 386-388 tokens smaller
  in jk-new than in jk-old on every one of the nine tasks (9,734 → 9,346 on ts1-signature, 9,609 →
  9,222 on poly1-env, 9,817 → 9,431 on smoke-rename-field), with a spread of 1-3 tokens inside a
  cell. jk-new's first request is still 1,855-2,100 tokens above plain's on the same task. The
  measured drop is below the predicted range; whether the rest is in bytes Claude Code loads later
  (a tool's full schema on first use) was not checked.
- **The redundant `build(kind=check)` after a green test run: gone on poly1-env, not everywhere.**
  On poly1-env no jk-new run built after a green test (jk-old: 1 of 3, `build()` then
  `build(kind=check)`); one jk-new run called `build(kind=check)` once after the rename, whose proof
  had already run the tests. The green verdict now names its checks ("OK test sandbox · type-check,
  15 tests"); on poly1-route no jk-new run followed it with a check (jk-old 1 of 3). On the Java
  fixture the verdict names none ("OK test sandbox · up to date · 44ms") and one jk-new run then
  called `build(kind=build)`.
- **ts1-signature (control, no signature tool on either jk):** every jk agent made one `usages`
  call (38 sites in 8 files, the same answer in both arms), then wrote its own codemod in the shell.
  One jk-new run asked `skill(topic="change signature")` and got "No skill topic". jk-new's median
  is the worst of the three (204k tokens against plain's 129k and jk-old's 140k), with ranges
  overlapping all round (93-249k, 118-158k, 107-208k), as in t2: the codemod's variance, not jk.
  jk-new's 7.2 s of jk time is its final `build(kind=check)`, which now runs the type-check
  (6.3-6.9 s; jk-old's said "10.8 s" once and "up to date" once).

**Per task, jk-new against plain (solid only where ranges do not overlap)**: ts1-rename solid on
turns, tokens and wall (2-3 turns, 20-32k, 14-26 s against 7-8, 74-86k, 30-44 s); ts1-usages solid
on turns and tokens (3 and 31k against 4-7 and 52-68k), wall better (7-8 s against 12-26); poly1-fix
solid on wall (10-12 s against 14-19); poly1-env better medians (3 turns, 31k, 9 s against 4, 36k,
11 s), overlapping; poly1-route level. Plain wins smoke-rename-field on tokens, solid (34-44k
against 52-77k: the rename leaves the Thymeleaf `${account.owner}`, as in jg1, and every jk agent
grepped and fixed it with sed), go1-edit-ask-bonus on tokens, solid (40-41k against 45-46k: no jk
tool but `build` was called; the fixed bytes), and ts1-move on wall, solid (15-17 s against 22-33,
below).

**Where jk-new measured worse than jk-old**
- **ts1-move, wall solid** (22-33 s against 17-22): every jk-new agent (3 of 3) opened with
  `rename(address="file:src/util/DateUtils.ts", to="src/util/date/DateUtils.ts")` and got "Nothing
  was edited: no declaration in this workspace is file:src/util/DateUtils.ts", then moved the file
  with `mv` and sed as jk-old's agents did from the start (no jk-old agent called rename). jk-new's
  AGENTS.md section adds "Rename: `rename` first, no `usages` before it", and the instructions say
  "Rename or move a method, field …, type or package"; a file move is not one of those, and
  `rename` has no file move for TypeScript. One wasted call and 5-10 s a run.
- smoke-rename-field: 65k [52k–77k] tokens against jk-old's 57k [56k–57k], overlapping; one run
  read jk.toml and the file list after its sed, one built twice.
- ts1-signature's medians (above), not attributable.

**Not verified:** differences of 10-30% (three runs a cell); where the other 40-90 of the predicted
430-477 fixed tokens went (only the first request was measured; a schema loaded on first use is
not in it); whether the AGENTS.md line, the instructions or the card made jk-new's agents call
`rename` for a file move (no arm without the line was run); `signature` (not on this commit); the
LSP arm; other models and agents; Windows and macOS.

**Commands** (base `/var/tmp/orch/tk-ts-agent-bench` on the bench host, t3's base reused):

```
e2e/agentbench/ts/tsbench setup --jk jk-new=e81c2933 --project typeorm
e2e/agentbench/ts/tsbench warm --arm jk-old --arm jk-new --task ts1-usages --task poly1-env \
  --task go1-edit-ask-bonus --task smoke-rename-field
e2e/agentbench/ts/tsbench run --series t4 --runs 3 --arm plain --arm jk-old --arm jk-new \
  --task ts1-signature --task poly1-env --task poly1-fix --task poly1-route --task ts1-rename \
  --task ts1-usages --task ts1-move --task go1-edit-ask-bonus --task smoke-rename-field
e2e/agentbench/ts/tsbench run --series t4 --runs 5 --arm jk-old --arm jk-new --task ts1-signature
```

## Branch `bench-merged`: series wp1, Woodpecker CI, plain tools against jk at e81c2933 (2026-12-14, JK-0QB7C)

The "before" measurement on a real polyglot project, for the fixes that followed e81c2933 (`.vue`
files, route clients, Go tags and route groups, signature, the usages budget). The seven tasks of
`e2e/agentbench/ts/woodpecker/README.md` (upstream Woodpecker commits re-enacted at their parents:
Go 136k lines, Vue and TypeScript 17k), on t4's harness, model, host and settings. Arms: plain (the
project's own commands in the shell: `go test -tags 'test sqlite'`, `pnpm`, `vue-tsc`, `vitest`)
and jk-new (e81c2933, as `jk agents` wires Claude Code). **The jk arm's baseline holds the
project's `jk.toml`** (the README's): the web UI as a member beside the Go module and `[go] tags =
["test", "sqlite"]`, without which the Go member's tests do not build; it is the one file a jk user
writes for this project. Turn cap 80, 25 minutes, as every task; no run came near either (most 33
turns, longest 532 s). The base was prepared on the workstation and copied to the bench host
(sources, pnpm store and caches, Go modules); the Go build cache was rebuilt there with the host's
Go 1.27.2 (every test binary of the seven parents compiled once, 7 minutes), and the selfcheck
passed there (14 of 14). jk's home was warmed once on one parent. 42 runs, all passed, 15.88 USD;
peak host memory 5.1 GiB.

| task | arm | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | first request | USD |
|---|---|---|---|---|---|---|---|---|---|
| wp-cron-enabled | plain | 3/3 | 10 [10–16] | 148k [138k–310k] | 79 [66–87] | – / 38.5 | 3 [3–6] | 7,428 | 0.78 |
| | jk-new | 3/3 | 8 [8–12] | 114k [92k–161k] | 90 [62–206] | 74.5 / 1.0 | 2 [1–2] | 9,287 | 0.42 |
| wp-cli-auth | plain | 3/3 | 12 [11–20] | 196k [160k–343k] | 206 [153–532] | – / 159.6 | 6 [5–11] | 7,599 | 1.02 |
| | jk-new | 3/3 | 12 [11–13] | 194k [156k–198k] | 161 [154–294] | 96.2 / 12.6 | 5 [4–6] | 9,458 | 0.75 |
| wp-admin-revoke | plain | 3/3 | 17 [15–18] | 420k [357k–445k] | 154 [125–223] | – / 65.8 | 5 | 7,666 | 1.57 |
| | jk-new | 3/3 | 16 [12–16] | 417k [281k–435k] | 124 [117–140] | 58.6 / 1.4 | 1 [1–2] | 9,526 | 1.38 |
| wp-forge-name | plain | 3/3 | 21 [19–24] | 540k [374k–689k] | 162 [109–168] | – / 104.7 | 4 [3–4] | 7,462 | 1.42 |
| | jk-new | 3/3 | 13 [8–17] | 286k [139k–403k] | 122 [102–146] | 73.7 / 1.2 | 2 | 9,318 | 0.92 |
| wp-logstore-ctx | plain | 3/3 | 28 [28–31] | 982k [903k–998k] | 188 [167–252] | – / 59.7 | 8 [7–8] | 7,484 | 2.39 |
| | jk-new | 3/3 | 23 [20–33] | 656k [625k–1146k] | 160 [152–188] | 54.3 / 7.5 | 5 [3–5] | 9,347 | 2.13 |
| wp-prerelease-env | plain | 3/3 | 13 [9–14] | 268k [165k–321k] | 92 [83–116] | – / 42.9 | 4 [2–5] | 7,490 | 1.04 |
| | jk-new | 3/3 | 9 [7–12] | 161k [144k–219k] | 76 [75–144] | 44.7 / 1.1 | 1 | 9,350 | 0.82 |
| wp-workflow-order | plain | 3/3 | 8 [7–9] | 100k [85k–118k] | 50 [47–62] | – / 15.9 | 1 [1–3] | 7,371 | 0.61 |
| | jk-new | 3/3 | 11 [10–12] | 159k [134k–187k] | 129 [126–184] | 90.3 / 1.3 | 3 [2–3] | 9,228 | 0.64 |

Totals (21 runs an arm): plain 8.06M tokens in, 3,122 s, 340 turns, 8.83 USD; jk-new 6.31M, 2,951 s,
283 turns, 7.06 USD. jk's preparation before the agent is outside these: 2,019 s over 21 runs
(26-185 s a run, median 86: `jk build` 1,568 s, which runs all of the project's tests, and `jk code
status --refresh` 451 s); in 4 of 21 runs that build failed (below) and the agent started on it.

**Per task (solid only where ranges do not overlap).** jk-new wins wp-forge-name on turns (8-17
against 19-24); every other jk-new median is at or below plain's on tokens and turns but inside
plain's range. Plain wins wp-workflow-order on turns, tokens and wall, solid (7-9 turns, 85-118k,
47-62 s against 10-12, 134-187k, 126-184 s). Across the seven tasks jk-new spends 22% fewer tokens
and 17% fewer turns at about the same wall.

**Where the jk arm's savings came from: the verdict, not the graph.** Search calls (Grep, Glob and
grep/rg/find in the shell) a run, plain against jk-new: cron 7-12 / 4-6, cli-auth 7-12 / 4-5,
admin-revoke 8-13 / 6-11, forge-name 13-18 / 4-10, logstore-ctx 18-22 / 15-18, prerelease-env 8-11
/ 5-9, workflow-order 5-7 / 4-6. Builds and test runs a run: plain 1-11 (`go test` per package,
`vue-tsc`, `vitest`, `go vet`, each a turn), jk-new 1-6 `build()` calls, each answering Go, the
type-check and both test suites at once. The graph answered 10 questions in 21 runs (below), none
of which removed a search.

### What the jk agents asked, what jk answered, where they fell back

- **wp-cron-enabled** (Go handler and `Crons.vue`): no graph question in 3 runs; Grep for `cron`,
  sed of the handler and the component, edits. 2 of 3 first builds failed on the `web/dist` race
  (3 m 02 s and 1 m 08 s), then passed on a second call (6-8 s).
- **wp-cli-auth** (Go CLI and `Auth.vue`): no graph question; Grep for `cli/auth|/token|localhost`,
  then reads. 2 of 3 first builds failed on the race (3 m 44 s, 1 m 27 s); one agent also ran
  `go test` and `go vet` of the package in the shell.
- **wp-admin-revoke** (Go permissions, API, `AdminUsers.vue`): 3 of 3 asked `usages(Admins.IsAdmin)`:
  "7 sites in 3 files (all verified)", complete for the Go code, but "Not complete: 120 files that
  could use it were not read at all: web/dist/assets/Actions-B7y24-zp.js (ignored by .gitignore) …",
  the Go exact pass's 25 problems ("build constraints exclude all Go files in …/e2e/scenarios") and
  the web member's 63 (`Cannot find module './AgentForm.vue'`). Every agent then grepped for
  `AdminEnv|admin_env|WOODPECKER_ADMIN` across Go, TypeScript, Vue and docs (6-11 searches): the
  answer did not cover the Vue component, the TypeScript type or the docs the task touches.
- **wp-forge-name** (API field end to end: Go model, migration, API, TS type, four Vue files): 3 of 3
  asked `usages("route:* ")` and got "[!] TRUNCATED: showing 67 of 185 lines (~2000-token budget)
  … 178 route anchors". The first 20 lines are routes of the GitLab, Forgejo and Bitbucket test
  fixtures; every route had 0 uses except `/healthz`; group paths were wrong (`DELETE
  /api/repos/cron/{}` for `/api/repos/{repo_id}/cron/{cron}`; `DELETE /agents/{}` without the org
  prefix). No agent asked again with a bigger budget or a narrower glob; each grepped for `forge`
  in `server/router/api.go`, `server/api` and `web/src` (4-10 searches) and read the Vue files.
- **wp-logstore-ctx** (23-file Go signature change, mockery mocks): no signature tool on this
  commit. One `usages(deleteStoredLogs)` in 3 runs ("2 sites in 2 files (all verified)" plus the
  same 120 ignored `web/dist` files as "not complete"). The work was grep (15-18 a run), sed and
  python over the callers and hand edits of the generated mocks, as in plain (18-22 searches).
  jk's one red build named the failing test (`TestDownloadStepLogs`, nil dereference) and offered
  the rerun.
- **wp-prerelease-env** (env rename with a deprecated alias): 2 of 3 asked
  `usages(env:CI_COMMIT_PRERELEASE)` (one also `env:CI_COMMIT_AUTHOR_AVATAR`): "No node matching …
  Closest names: SecretTarget.Env, Compiler.env". These are pipeline variables a Go map literal
  sets for the step (`"CI_COMMIT_PRERELEASE": …`), not read with `os.Getenv`, so no env anchor
  exists. Every agent grepped (5-9 searches) and edited with python.
- **wp-workflow-order** (web only: `PipelineStepList.vue`, a TS type): no graph question; grep and
  reads of the component. jk lost here, solid: every `build()` runs Go's 2,700-2,900 tests too
  (1 m 22 s to 2 m 20 s for the first), and 2 of 3 first builds failed on the race; plain ran one
  vitest file (one or two calls).

### Product gaps, ranked by what they cost in these runs

1. **jk's build races its own web build into the Go embed** (`web/web.go:27: embed dist/…: no such
   file or directory`, "4 of N failed"): `node:build` rewrites `web/dist` while `go:build` and
   `go:test` embed it ("web/dist/index.html changed while .:go:build ran" in the preparation log). In
   8 of 21 runs the first build after the agent's edit failed this way, 47 s to 3 m 44 s each (about
   15 minutes, half of jk's 30 minutes of build time in the series), then a second call and a turn;
   4 of 21 preparations too. No agent was misled (each called `build()` again), but it is the largest
   wall cost here.
2. **Every `build()` runs the whole workspace** (Go's 1,662-2,900 tests, vue-tsc, vitest): 35 s to
   1 m 53 s for the first green build where plain ran one package or one test file. It decides
   wp-workflow-order (a web-only change: 129 s against plain's 50 s) and keeps jk's wall level with
   plain's elsewhere despite fewer turns.
3. **The graph does not reach the Vue components** (106 `.vue` files, "no graph extractor reads its
   kind"): five of seven tasks edit them; no agent asked jk about one, and each grepped and read them
   (every task's search calls).
4. **Routes: truncated, test fixtures first, no client uses, wrong group paths** (wp-forge-name, 3 of
   3 runs; the listing was the only cross-language question asked and bought nothing).
5. **Completeness noise from ignored build output**: every `usages` answer said "Not complete: 120
   files … web/dist/assets/*.js (ignored by .gitignore)" and listed the Go exact pass's tag problems
   (4 of 4 symbol questions); agents searched after each.
6. **Pipeline environment variables are not env anchors** (`CI_COMMIT_PRERELEASE`: "No node
   matching", 3 calls in 2 runs, then grep).
7. **No signature tool** (wp-logstore-ctx: 20-33 turns of grep, sed and hand-edited mocks): on this
   commit only; `signature` came with the next batch.
8. **jk's fixed bytes**: 1,830-1,880 tokens more in the first request (9,228-9,526 against
   7,371-7,666), small beside 100k-1.1M tokens a run.

The three facts the brief listed as known are confirmed by these transcripts: `.vue` is not read
(106 files, in every answer's completeness line), no route has a client use (178 anchors, one use,
a Go health ping), and group route paths are wrong (`/api/repos/cron/{}`).

**Not verified:** differences of 10-30% (three runs a cell); a jk arm without `jk.toml` (the Go
member does not build without the tags); the cold first build and index (the home was warm; the
README's cold figures are the workstation's); other models; Windows and macOS. The jk arm's home
gained a Go module cache under its private `HOME` (`home-jk-new/go/pkg/mod`, 1.3 GB, read-only
files) during the series; which process wrote it was not traced.

**Commands** (base `/var/tmp/orch/tk-bench-large/base` on the bench host, copied from the
workstation without its Go cache):

```
e2e/agentbench/ts/tsbench selfcheck --task wp-cron-enabled --task wp-cli-auth --task wp-admin-revoke \
  --task wp-forge-name --task wp-logstore-ctx --task wp-prerelease-env --task wp-workflow-order
e2e/agentbench/ts/tsbench setup --jk jk-new=e81c2933 --project woodpecker
e2e/agentbench/ts/tsbench warm --arm jk-new --task wp-cron-enabled
e2e/agentbench/ts/tsbench run --series wp1 --runs 3 --arm plain --arm jk-new --task wp-cron-enabled \
  --task wp-cli-auth --task wp-admin-revoke --task wp-forge-name --task wp-logstore-ctx \
  --task wp-prerelease-env --task wp-workflow-order
```

## Branch `bench-merged`: series t5, the same tasks with jk at 383969fc, `signature` included (2026-12-14, JK-0QB7C)

Local `main` moved to 383969fc after t4 and wp1 (the integ7 and integ8 batches: `signature`; a first
question answered exact; large TypeScript answers; Vue single-file components read; Go tags and
route groups in the exact pass; route clients through wrappers and Sprintf constants; transitive
usages main sources first within 4,000 tokens; an unknown suite refused; rename follows templates
and comments; ignored files are no source). t5 runs that jk alone, as jk-new (a fresh build and
home, warmed as t4's, the Java pack rebuilt from 383969fc because `packs/java` changed), on t4's
nine tasks with t4's counts (3 runs, 5 on ts1-signature). Plain and jk-old (0b3a16a8) are not run
again: the comparison is against t4's rows of the same day, host and harness, three hours earlier
(load 1-3 at run starts in both). 29 runs, all passed, 2.43 USD.

| task | jk-new (383969fc) | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | first request | USD |
|---|---|---|---|---|---|---|---|---|---|
| ts1-signature | | 5/5 | 9 [8–11] | 148k [88k–169k] | 44 [30–80] | 12.8 / 9.9 | 2 [1–3] | 9,382 | 0.81 |
| poly1-env | | 3/3 | 3 [3–4] | 31k [31k–42k] | 9 [8–12] | 2.3 / 0.5 | 1 [0–1] | 9,258 | 0.14 |
| poly1-fix | | 3/3 | 6 | 80k [62k–83k] | 10 | 0.9 / 0.5 | 2 | 9,217 | 0.30 |
| poly1-route | | 3/3 | 6 | 74k [70k–74k] | 11 [11–14] | 0.5 / 0.5 | 1 | 9,330 | 0.25 |
| ts1-rename | | 3/3 | 3 [2–3] | 32k [20k–33k] | 23 [13–25] | 9.8 / 7.4 | 1 [0–1] | 9,288 | 0.15 |
| ts1-usages | | 3/3 | 3 | 31k | 7 [7–8] | 0.2 / 0.5 | 0 | 9,335 | 0.15 |
| ts1-move | | 3/3 | 5 | 54k [53k–55k] | 18 [18–33] | 0.2 / 8.2 | 1 | 9,240 | 0.21 |
| go1-edit-ask-bonus | | 3/3 | 5 [4–5] | 46k [35k–47k] | 10 [8–11] | 0.5 / 0.6 | 1 | 9,413 | 0.22 |
| smoke-rename-field | | 3/3 | 6 [5–8] | 64k [52k–87k] | 10 [10–14] | 0.4 / 0.5 | 1 [1–2] | 9,432 | 0.20 |

Totals over runs 1-3 (27 runs): 1.65M tokens in, 474 s, 140 turns, 2.13 USD (t4: plain 1.81M, 567 s,
155 turns, 2.84 USD; jk at 0b3a16a8 1.78M, 554 s, 137 turns, 2.41; jk at e81c2933 1.78M, 486 s,
143 turns, 2.28). The seven TypeScript and polyglot tasks: 1.32M, 410 s, 107 turns, 1.70 USD (t4
plain 1.58M, 504 s, 130 turns, 2.47 USD). Preparation outside: 288 s.

**`signature` on ts1-signature: found 5 of 5, did the change 2 of 5, cost no less than plain.** Every
agent reached it as `call(tool="signature", …)` on its first turn (one read its card first with
`skill(tool="signature")`). The declaration's first parameter is destructured, `{ maxAliasLength }:
Driver`, so it has no name; every agent called it `driver` and got "Nothing was edited: driver is a
new parameter; say what every call passes for it". Four then wrote `"driver: Driver <- driver"`,
which the tool took as a new parameter whose argument is the expression `driver`: "Nothing was
kept: after the edits the build failed … Cannot find name 'driver'" (81 errors). Run 3 renamed the
destructured parameter in the source by hand and the third call succeeded ("1 declaration and 38
calls in 9 files"); run 4 asked with `"0"`, got "the function has no parameter 0; it declares 1
`{ maxAliasLength }: Driver`, 2 …, 3 `...alias: string[]`", and succeeded with `"1"` on its third
call. Runs 1, 2 and 5 wrote their own codemod in the shell after two failed calls, as t4's agents
did after `usages`. The rest parameter's `alias: string[] <- [...alias]` worked where it was used.
Against plain (t4): 9 [8–11] turns, 148k [88k–169k] tokens, 44 [30–80] s against 9 [9–10], 129k
[118k–158k], 46 [34–70]: inside the spread; the two successful runs were among the cheapest of any arm
(88k and 96k tokens, 30 and 39 s, 8 turns).

**Fixed tokens:** the first request is 36 tokens larger than e81c2933's on every task (9,382 against
9,346 on ts1-signature; 9,258 against 9,222 on poly1-env): the line that advertises `signature`.
Against 0b3a16a8 the net drop is 351.

**The other tasks against t4's jk-new (e81c2933):** inside the spread on every task. ts1-move: 2 of
3 agents still opened with `rename(address="file:src/util/DateUtils.ts")` and got "no declaration
… is file:src/util/DateUtils.ts" (3 of 3 in t4). smoke-rename-field: `rename` now edits the
template too ("9 edits in 3 files", against 8 in 2), and every agent still grepped `owner`, then
renamed the constructor's parameter `owner` with sed (it is not part of the task; the template no
longer needed it): 64k [52k–87k] tokens against plain's 34k [34k–44k], plain still ahead, solid.
poly1-env: one run called `build(kind=check)` after the rename (as in t4).

**Gaps this series adds**, ranked by what they cost here:
1. **`signature` cannot name a destructured parameter, and its first refusal does not list the
   parameters** (5 of 5 runs failed their first call, 3 of 5 never succeeded, 2-3 wasted calls and a
   shell codemod after them). The second refusal ("has no parameter 0; it declares 1 …, 2 …, 3 …")
   is what made run 4 succeed; the first one could say the same. And `"name: T <- name"` for a
   parameter that exists under no name compiles a reference to an unbound `name`.
2. **A file move is asked of `rename`** (5 of 6 ts1-move runs across t4 and t5), which has none for
   TypeScript: one wasted call a run.
3. **The rename's own result is redone by hand** on the Java fixture (the constructor parameter,
   the grep after a complete rename): plain is cheaper there, as in jg1.

**Not verified:** plain and jk-old were not rerun beside 383969fc (their t4 rows stand in); the
Woodpecker "after" is the next section; differences of 10-30%.

**Commands** (base as t4's):

```
JK_PACK_BUILD_HOME=<private> packs/java/assemble.sh             # on the workstation; packs/ copied to <base>/packs-jk-new
e2e/agentbench/ts/tsbench setup --jk jk-new=383969fc --project typeorm
e2e/agentbench/ts/tsbench warm --arm jk-new --task ts1-usages --task poly1-env --task go1-edit-ask-bonus \
  --task smoke-rename-field
e2e/agentbench/ts/tsbench run --series t5 --runs 3 --arm jk-new --task ts1-signature --task poly1-env \
  --task poly1-fix --task poly1-route --task ts1-rename --task ts1-usages --task ts1-move \
  --task go1-edit-ask-bonus --task smoke-rename-field
e2e/agentbench/ts/tsbench run --series t5 --runs 5 --arm jk-new --task ts1-signature
```

## Branch `bench-merged`: series wp2, Woodpecker CI with jk at 383969fc, the "after" of wp1 (2026-12-14, JK-0QB7C)

wp1's tasks, harness and host with jk-new rebuilt from 383969fc (fresh home, warmed on one parent as
in wp1). **Two runs a task, not three**: the brief's cap of 170 agent runs was reached with these 14
(t4 85, wp1 42, t5 29, wp2 14); the third run of each task is left. Plain was not rerun: the
comparison is wp1's runs 1-2 of both arms (14 each), the same day and host. 14 runs, all passed,
4.73 USD.

| task | jk-new (383969fc) | pass | turns | tokens in | wall s | tool s: jk / Bash | builds and test runs | first request | USD |
|---|---|---|---|---|---|---|---|---|---|
| wp-cron-enabled | | 2/2 | 12 [10–13] | 176k [171k–181k] | 168 [96–240] | 143.5 / 1.1 | 2 | 9,325 | 0.37 |
| wp-cli-auth | | 2/2 | 12 [11–12] | 178k [166k–189k] | 243 [142–344] | 193.6 / 8.4 | 5 [4–6] | 9,494 | 0.45 |
| wp-admin-revoke | | 2/2 | 14 [11–18] | 289k [232k–346k] | 148 [127–168] | 83.0 / 1.8 | 2 | 9,562 | 0.75 |
| wp-forge-name | | 2/2 | 14 [9–20] | 316k [152k–480k] | 152 [98–205] | 114.6 / 1.6 | 2 [1–2] | 9,355 | 0.60 |
| wp-logstore-ctx | | 2/2 | 27 [23–31] | 820k [728k–911k] | 188 [165–212] | 67.5 / 9.1 | 4 [3–5] | 9,384 | 1.50 |
| wp-prerelease-env | | 2/2 | 9 [8–10] | 182k [179k–184k] | 148 [87–209] | 111.2 / 1.8 | 1 | 9,386 | 0.63 |
| wp-workflow-order | | 2/2 | 10 [8–11] | 131k [102k–160k] | 162 [143–182] | 130.3 / 1.5 | 3 [2–4] | 9,264 | 0.41 |

Totals, 14 runs an arm (wp1's runs 1-2 for the other two): plain 5.39M tokens in, 2,193 s, 227
turns, 5.78 USD; jk at e81c2933 3.61M, 2,100 s, 173 turns, 4.36 USD; jk at 383969fc 4.18M, 2,418 s,
195 turns, 4.73 USD. jk's time in its own tools: 1,395 s (e81c2933) and 1,688 s (383969fc);
preparation outside the wall: 1,259 s and 1,784 s. With two runs a cell every per-task difference
from wp1 is inside the spread; the totals say 383969fc is no better than e81c2933 here (16% more
tokens, 15% more wall) and still ahead of plain on tokens (22% fewer) and turns, behind on wall
(10% more).

**What the new jk did on this project**
- **Ignored build output is no longer "not complete"**: `usages(Admins.IsAdmin)` now ends "2 of
  835 files have only syntactic facts … web/web.go, web/web_external.go" instead of 120 `web/dist`
  assets; the answer's sites are the same 7 in 3 files. Both agents still grepped after it (12 and
  6 searches).
- **Vue files are read**: the completeness line no longer lists 106 `.vue` files ("79 files were
  not searched: 32 .svg, 8 .css …"). No agent asked jk about a Vue component in 14 runs; each read
  the components with sed and cat as before.
- **A route has its client**: one forge-name agent asked `usages("route:POST /api/forges")` and got
  "1 definition, 1 use (0 declared, 1 inferred)"; it then grepped and finished in 9 turns and 152k
  tokens (the other run asked nothing: 20 turns, 480k). No agent asked `route:*` this time.
- **`signature` on Go** (wp-logstore-ctx): one of two agents tried it (the other read its card and
  did not call it). Three calls, none kept: `service_log.Service.LogFind` (the import alias) "no
  declaration"; `"ctx: context.Context <- ctx"` (TypeScript's form) "is not one parameter's
  declaration"; `"ctx context.Context <- ctx"` edited and was rolled back: "syntax error: missing
  parameter name" in `server/store/store.go` (an interface whose methods have unnamed parameters,
  `LogFind(*model.Step)`) and "undefined: context" (no import added). The agent then did the
  change by hand (31 turns, 911k tokens, the series' largest).
- **The `web/dist` race is unchanged**: 6 of 14 first builds after an edit failed with "embed
  dist/…: no such file or directory" (1 m 01 s to 4 m 45 s; one first `build()` returned "TIMEOUT"
  and the agent waited on `build(jid=2)`), against 8 of 21 in wp1; 3 of 14 preparations too.
- `env:CI_COMMIT_PRERELEASE`: no agent asked this time (2 of 3 in wp1, unanswerable then).

**Gaps, ranked by what they cost in wp1 and wp2 together**
1. The `web/dist` race in jk's own build (14 of 35 jk runs, 47 s to 4 m 45 s each, a turn and a
   second build every time).
2. Every `build()` runs the whole workspace: Go's 1,662-2,900 tests for a web-only change
   (wp-workflow-order: jk 126-184 s in both series against plain's 47-62 s).
3. The agents rarely ask the graph and search anyway: 14 `usages` calls in 35 jk runs, every one
   followed by grep; on five of seven tasks no agent asked anything. Vue, route clients and
   ignored files are now covered and were asked about once (the forge route). Whether the answers
   would now replace the search is not measured by these runs.
4. `signature` on Go: interface methods with unnamed parameters, the import of a new parameter's
   type, and an address through an import alias (above); on TypeScript, a destructured parameter
   (t5).
5. Pipeline variables set as Go map keys are not env anchors (wp1).

**Not verified:** the third run of each wp2 cell (the cap); plain beside 383969fc on the same
hour; whether 383969fc's longer builds (jk tool time 1,688 s against 1,395 s, preparation 1,784 s
against 1,259 s over 14 runs) are the commit or the host (the coordinator traced a gate-host
slowdown to fstrim; this host was not checked); other models; Windows and macOS.

**Commands** (base as wp1's):

```
e2e/agentbench/ts/tsbench setup --jk jk-new=383969fc --project woodpecker
e2e/agentbench/ts/tsbench warm --arm jk-new --task wp-cron-enabled
e2e/agentbench/ts/tsbench run --series wp2 --runs 2 --arm jk-new --task wp-cron-enabled --task wp-cli-auth \
  --task wp-admin-revoke --task wp-forge-name --task wp-logstore-ctx --task wp-prerelease-env \
  --task wp-workflow-order
```
