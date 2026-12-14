# Real projects on the Go jk: the scoreboard

Ticket JK-C6CFR (the release gate for 0.70.0): commons-lang, the jk-examples scenarios (other
workers: `docs/parity-audit.md`) and "other projects" must build on the Go jk. This page is the
other projects, run from a fresh home each, against the project's own tool and the Java-only jk
0.60.0. Branch `scoreboard` (worker S9), 2026-11-29/30.

## How it runs

`e2e/scoreboard_test.go`, opt-in, one subtest per project (selectable by name), results as JSON:

```
JK_E2E_SCOREBOARD=<work dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v \
    -run 'TestRealProjects/(commons-text|cobra)$'      # or 'TestRealProjects$' for all
JK_E2E_SCOREBOARD_REF=1      # also the project's own tool (JK_E2E_MAVEN=<a Maven home>, else mvn on PATH)
JK_E2E_SCOREBOARD_OLD=1      # also the Java-only jk 0.60.0, from packs/java/build-home.sh's pinned release
JK_E2E_SCOREBOARD_JK=0       # leave the Go jk out
JK_E2E_JDKS=<dir>            # where the reference tools' JDKs are (default ~/.jdks)
JK_E2E_SCOREBOARD_UNTIL=build # every system stops after its build step
JK_E2E_SCOREBOARD_WARM=1     # both jks warm their stores first (import + build -S in another copy, untimed),
                             # then stop their daemon and drop their action records: no step measures a
                             # download the other side's does not
JK_E2E_SCOREBOARD_JK_IMPORT=<file>  # the build file the Go jk imports (default: the project's jkImport, else none)
JK_E2E_SCOREBOARD=<work dir> go test -tags bench ./e2e -run 'TestRealProjectsTable$' -v   # this page's table
```

**Comparing the build step with the Java-only jk.** From a fresh home, the Java-only jk's
`jk import` fetches the dependency graph's POMs (its build then downloads only jars; a Gradle
import runs Gradle, which resolves everything), so its `build -S` starts with the graph in its store; the Go jk's import
reads only the build's own files and their parents and BOMs, and its first build resolves. The
fresh-home `build -S` cells therefore compare a resolve against none: compare import and build
together, and the warm rows (`JK_E2E_SCOREBOARD_WARM=1`) for the build alone (`e2e/BENCH.md`,
"Branch `build-step`"). spock-example and spring-petclinic hold Maven's and Gradle's build files
and both wrappers, where a bare `jk import` is refused: the Go jk (scoreboard and session series)
is handed `pom.xml` (the project's `jkImport`), the Java-only jk spock-example's `settings.gradle`.

Each project is cloned once into `<work>/src/<name>` at its pinned tag or commit and copied fresh
(no `.git`, no build output) for every system. Per system, a fresh private home: empty jk store and
Maven repository, a private `HOME`, `user.home`, `GRADLE_USER_HOME`, Go module cache and build
cache, `JK_FORGE_CLI=0`; nothing seeded from this machine. Steps:

- **Go jk**: `jk import` (Maven, Gradle; a Go module needs none), `jk build -S`, `jk test --continue`,
  `jk code usages <symbol>` (asked again every 5 s for up to two minutes while the answer is
  neither exact nor complete), `jk guard`. Where the build refuses what the import wrote for a
  known cause (below), the refusal is recorded as **as imported** and the build is retried
  without it, so the rest of the row still says something.
- **Reference**: Maven `-DskipTests package` then `-fae test`; the Gradle wrapper `assemble` then
  `test --continue`; `go build ./...` then `go test -json ./...`.
- **Java-only jk 0.60.0**: `jk import <build file>`, `jk build -S`, `jk test -c` (its `[lint]`
  dropped and retried as the Go jk's, when it fails the build).

Wall is the command's. Peak is the largest sum, sampled every 250 ms, of the resident sets of every
process whose environment or command line names that run's private directories: the client, jkd,
the pack host and workers, test JVMs, Maven, the Gradle and Kotlin daemons, `go` and its test
binaries. Test counts are passed/failed/skipped: jk's `test-case` events (a Go test with subtests
is a container, not a case: cobra's 21 parents are the whole of its 403 against `go test`'s 424);
Maven's per-module Surefire summaries (its XML reports undercount: one file per nested class name,
which every subclass of an abstract test overwrites); Gradle's XML reports; `go test -json`'s
test events.

Machine: the quiet box (a podman box on a shared host: 7 CPUs by cgroup over 20 visible, about 20
GiB; i7-12700H, P- and E-cores), the reference JDKs Temurin 17.0.21 and 25.0.5. Other workers ran
on the same box; each step's one-minute load is in its JSON and stated where it was high. **Every
cell is one run**: a timing comparison of one run is no evidence; the walls say where to look.

## Session series (ticket JK-1MQH5)

The total cost of a working session per project, the Go jk against the project's own tool. Harness:
`e2e/session_test.go` (`TestSessionSeries`); the edits are data in `e2e/session_edits_test.go`.

```
JK_E2E_SESSION=<work dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestSessionSeries$'
JK_E2E_SESSION_ARMS=jk|ref     one arm only (by default both run, and which goes first alternates per project)
JK_E2E_SESSION_REDO=1          run again the arms already recorded for this tip (otherwise a run resumes)
JK_E2E_SESSION_TIP=<commit>    the tip the results are recorded for (default: git rev-parse HEAD)
JK_E2E_SESSION_LOCK=<file>     held (flock) for each arm, so one heavy run at a time on a shared box
JK_E2E_SESSION_IDLE_LOAD=<n>   each arm waits up to two minutes for the one-minute load to fall below n (default 1.5)
JK_E2E_SESSION=<work dir> go test -tags bench ./e2e -run 'TestSessionSeriesTable$' -v   # the tables, from the results
scripts/session-series.sh start <ssh-host> [--run <regex>] [--arms jk|ref] [--work <dir>] [--redo]
scripts/session-series.sh status|fetch|clean <ssh-host>
```

`scripts/session-series.sh start` sends the tree as it is on disk to a Linux box, assembles the
Java pack there, downloads Maven 3.9.11 and a Temurin 21 into its scratch (checksums checked),
and starts the series detached; `fetch` brings back the results and renders the tables. To re-run
on a new tip, use one command: `scripts/session-series.sh start <host>`. To re-run one project
beside the earlier results, add `--run <project> --work work-<earlier tip>`. Every arm records
the tip it ran on.

**Arms.** jk is the Go jk and jkd built from the tree, with its Java pack. The own tool is Maven;
or the Gradle wrapper with its daemon, `--build-cache` and `--configuration-cache` (the warm-up
tries the configuration cache and drops it when the build fails with it: mockito); or the go
command. `mvnd` is not installed and is not an arm. Every arm runs in a fresh private home.
Maven gets a private `settings.xml`, and Gradle an init script, that send Maven Central to
Google's mirror of it, so neither is throttled by Central's rate limit. jk needs nothing for
that: it asks the mirror first by default.

**The session**, in order, on one copy of the project. Each step records its wall time; its CPU,
summed over the process tree with the daemons and what they reaped; the tree's peak resident
memory, sampled every 250 ms; its exit; its test counts; and what it ran:

1. `cold-build`: dependencies already downloaded, no daemon running, no build cache;
2. `build-again`: nothing changed;
3. `body-edit-build`: a behaviour-neutral edit inside a method body that the tests reach (an
   equivalent comparison, or a local variable), then build;
4. `signature-edit-build`: a public method that delegates, with one more parameter, added to a
   class that others use (an API change, so a build that tracks APIs compiles the dependants
   again), then build;
5. `test`: the suite (guava: the 627 cases of `com.google.common.base`'s `*Test` classes in both
   arms: Surefire's `-Dtest=com/google/common/base/*Test.java`, jk's `-S com.google.common.base`);
6. `test-again`: nothing changed;
7. `body-edit-test`: another body edit, then test.

The build commands are the scoreboard's: `jk build -S`, Maven `-DskipTests package`, Gradle
`assemble` of the members jk builds, and `go build ./...`. The test commands are
`jk test --continue`, `mvn -fae test`, Gradle `test --continue` and `go test -json ./...`.

Before the session, outside it, each arm warms up in another copy from the same home: its own
build and test commands, so every dependency is downloaded; the Go rows run `go list -deps -test
./...`. Then the arm's daemons are stopped and its build cache is emptied: jk's action records,
Gradle's local build cache, the go build cache. jk's `jk import` of the session's copy is timed
apart and is not in the total: a project is imported once, not once per session. It took 0.8–2.0 s
for the Maven projects and 13.2 s for mockito and hoplite. Daemons stay up between steps. Five
seconds after the last step, what is still running is the arm's memory at rest.

A failed step stays in the total, marked †, and its arm's total is marked incomplete. The
projects' own failing tests do this in both arms: commons-lang (9 failures in both), gson (jk: 2
failed cases in its JPMS test; Maven: the JPMS test module's "Error occurred during initialization
of boot layer"), hoplite (4 in both), sentry-go and caddy (their own failures, as `go test` shows them). Maven also fails
guava's `body-edit-test` (below).

**The run.** The second quiet box (7 CPUs, about 20 GiB), 2026-12-02 18:03–20:48 UTC, one round,
one arm at a time under the box's heavy lock, alternating which arm goes first, on main `28694998`
plus the harness's one change (`d0af4764`: guava's jk arm selects `-S com.google.common.base`, the
bare package, again; JK-SGHKE): every row on one tip, mockito included. Every arm started at a
one-minute load of 0.6–1.5 and no step ran above a load of 8 (the neighbouring container was idle
when the run started). **One run per cell**: the totals say where jk stands, not a few-percent difference. Results
and logs: `/var/tmp/series-results/tip-d0af4764` on the workstation (not in the repository).

The earlier run (main `23314cbb`, mockito on `b4324b91`, 06:33–09:52 UTC the same day, four arms
started at loads of 2.2–4.8 beside a busy neighbour; results in `/var/tmp/series-results/final`)
differs in three rows by product changes and elsewhere by load. commons-lang's jk session 462.0
→ 227.3 s: `test-again` 155.8 → 3.5 s (a red suite run again runs its failing class, branch
`rerun`) and `body-edit-test` 163.8 → 87.9 s (the split kept after a narrowed run). sentry-go's jk
arm at rest 1,124 → 45 MiB: no go compile is left after the last step (branch `goafter`); its
step walls are unchanged. guava's jk arm with the bare package runs the same 627 cases, 106.7 →
110.9 s. Other moves over 10 %, with no product change on their path: at lower step loads (earlier
3–9, now 0.4–3.3), commons-text jk 75.0 → 63.8 s and Maven 158.1 → 130.8 s, commons-lang Maven
708.9 → 600.1 s, commons-io jk's builds (cold 26.0 → 15.4 s, loads 13 → 3); at similar loads,
unexplained, commons-collections Maven 532.0 → 425.8 s (its `test` 187.7 → 122.9 s, load 2.3 → 2.5)
and hoplite jk's `test` 23.2 → 17.4 s (load 3.8 → 3.7); caddy's go `test-again` 16.6 → 6.6 s
(its failing tests' timeouts).

### Totals (losses first)

| project | own tool | session wall: jk / own tool | ratio | CPU: jk / own tool | ratio | peak GiB: jk / own tool | at rest MiB: jk / own tool |
|---|---|---|---|---|---|---|---|
| cobra | go | 8.1 s / 7.9 s | 0.97× | 39 s / 38 s | 0.98× | 0.42 / 0.40 | 42 / 0 |
| sentry-go | go | 16.0 s† / 15.7 s† | 0.98× | 64 s / 63 s | 0.99× | 0.75 / 0.44 | 45 / 0 |
| go-sqlite3 | go | 137.6 s / 137.8 s | 1.00× | 176 s / 176 s | 1.00× | 0.51 / 0.45 | 398 / 0 |
| helm | go | 117.8 s / 118.3 s | 1.00× | 480 s / 471 s | 0.98× | 3.99 / 3.93 | 92 / 0 |
| caddy | go | 73.0 s† / 73.3 s† | 1.01× | 378 s / 368 s | 0.97× | 3.36 / 3.31 | 78 / 0 |
| hoplite | gradle | 54.5 s† / 62.4 s† | 1.15× | 295 s / 300 s | 1.02× | 1.82 / 3.58 | 705 / 1892 |
| quarkus-getting-started | maven | 25.7 s / 36.7 s | 1.43× | 72 s / 126 s | 1.76× | 0.70 / 0.70 | 272 / 0 |
| commons-io | maven | 588.1 s / 959.2 s | 1.63× | 2668 s / 2288 s | 0.86× | 1.21 / 0.87 | 267 / 0 |
| spock-example | gradle | 6.9 s / 12.3 s | 1.77× | 17 s / 32 s | 1.90× | 0.50 / 0.88 | 304 / 475 |
| spring-petclinic | maven | 42.6 s / 76.4 s | 1.79× | 221 s / 240 s | 1.08× | 1.51 / 1.02 | 324 / 0 |
| commons-text | maven | 63.8 s / 130.8 s | 2.05× | 330 s / 349 s | 1.06× | 2.36 / 3.27 | 280 / 0 |
| mockito | gradle | 88.1 s / 186.4 s | 2.12× | 436 s / 540 s | 1.24× | 1.56 / 3.42 | 298 / 2724 |
| assertj | maven | 116.9 s / 277.0 s | 2.37× | 469 s / 790 s | 1.68× | 2.29 / 3.58 | 687 / 0 |
| commons-lang | maven | 227.3 s† / 600.1 s† | 2.64× | 680 s / 799 s | 1.17× | 2.18 / 2.42 | 311 / 0 |
| jackson-core | maven | 36.8 s / 114.0 s | 3.10× | 170 s / 274 s | 1.61× | 1.83 / 2.19 | 263 / 0 |
| guava | maven | 110.9 s / 360.2 s† | 3.25× | 399 s / 1280 s | 3.21× | 1.66 / 1.67 | 378 / 0 |
| commons-collections | maven | 121.8 s / 425.8 s | 3.50× | 399 s / 631 s | 1.58× | 1.79 / 2.00 | 309 / 0 |
| gson | maven | 35.0 s† / 159.9 s† | 4.57× | 155 s / 529 s | 3.42× | 1.25 / 1.37 | 368 / 0 |

### Where jk loses (every step slower or larger than the own tool's)

- **Go rows: a tie, and jkd's memory on top.** cobra 8.1 against 7.9 s (0.97×), sentry-go 16.0
  against 15.7 s (0.98×), go-sqlite3 137.6 against 137.8 s, helm 117.8 against 118.3 s, caddy 73.0
  against 73.3 s. Each jk step's peak is 35–150 MiB above go's (jkd stays resident), and more on
  two steps: sentry-go's `test` 766 against 371 MiB (four links at once, against two in the earlier
  run's 529), helm's `test-again` 649 against 111 MiB and 1.25 against 0.81 s (a link in jk's
  step; go's answered all 39 packages from its cache; the earlier run's jk step was 216 MiB, 1.14
  s). **Nothing compiles after sentry-go's last step any more** (at rest jkd alone, 45 MiB, was
  1,124 MiB of go compiles). **go-sqlite3 still has a `cc1`** (331 MiB) and a `go` alive five
  seconds after its last step: the member's own module's graph pass (cgo), which the deferral of
  nested modules leaves running, as it leaves cobra's.
- **commons-io**: wall 1.63× faster, but CPU 2,668 against 2,288 s and peak 1.21 against 0.87
  GiB. In this run jk's build ran the imported Checkstyle, PMD and SpotBugs, which Maven's
  `package` does not (note 54): cold build 15.4 against 14.0 s, 74 against 43 s of CPU, peak 986
  against 759 MiB. Since branch `lint-guard` (the owner's decision, JK-42FVY) lint runs under `jk
  guard` and `jk test -g`, not `jk build` or `jk test`: the next run's build and test rows lose the
  lint cost; these were measured with it. The suite starts programs, so its results are never cached: `test-again` runs
  it whole (by design).
- **Builds that do more than the own tool's**: quarkus cold build 10.6 against 4.6 s (Quarkus's
  augmentation, cold); commons-text's cold build is a win, but peaks 761 against 642 MiB, measured
  with its imported lint in the build, which since branch `lint-guard` runs under `jk guard` only
  (note 54): the next run compares like with like.
- **Not comparable step by step: the `test` step of the Maven projects.** jk's `jk build -S`
  skips test compilation by design (owner decision, JK-15ZDQ), where Maven's `-DskipTests package`
  compiles the tests. jk's first `test` therefore carries the test compile that Maven paid in its
  build step, and the plain `test` row (marked ‡) is not a like-for-like comparison. The derived
  row `cold-build + test` (the two steps' wall and CPU summed, the larger peak, from the same
  recorded results) is: gson 22.6 against 40.0 s, CPU 96 against 133 s, peak 1,281 against 1,213
  MiB (the plain `test` rows were 14.3 against 8.6 s and 1,281 against 536 MiB); guava 77.6 against
  90.3 s, CPU 247 against 319 s, peak 1,253 against 1,625 MiB (`test` 33.8 against 7.0 s). In the
  same row quarkus-getting-started is a loss, 15.4 against 10.6 s (its cold build, above).
- **hoplite tests**: `test` 17.4 against 16.5 s, `test-again` 5.2 against 4.2 s (its tests start
  programs, so they are not cached), `body-edit-test` 14.3 against 10.7 s. Over the session jk
  wins (54.5 against 62.4 s, 1.15×), at 295 against 300 s of CPU and a lower peak (1.8 against
  3.6 GiB).
- **Peak memory above the own tool's** in Maven test steps: spring-petclinic `body-edit-test` 1.55
  against 1.05 GiB, commons-io 1.24 against 0.89, guava
  `body-edit-test` 1.70 against 1.06 (gson's `test` is in the note above). The test JVMs start from the learned heap. Read again on main
  `b49764b9` (branch `test-heap`, `e2e/BENCH.md`): none of the four is the learned heap (gson's and
  petclinic's JVMs start at its 256 MiB floor, commons-io and guava set their own); commons-io's was
  its three lint tools at once beside the test JVMs (`jk test` runs no lint since branch
  `lint-guard`; `jk test -g` runs them one at a time beside the tests),
  gson's is the host compiling the six members' tests (see the note above), petclinic's is no longer over on the workstation or on a 7-CPU, 20 GiB cgroup.
- **At rest, jk keeps jkd and a pack host** (260–705 MiB in all, with assertj and hoplite holding two
  JVMs) where Maven leaves nothing. The Gradle daemons keep more: mockito 2.7 GiB, hoplite 1.9,
  spock-example 0.5.
- **commons-lang's `test-again` (a failing suite run again)** is no longer a loss: 3.5 s (1 case run,
  the rest replayed) against Maven's 165.9 s; it was 155.8 s, the whole suite again, in the earlier
  run (fixed on branch `rerun`, JK-FKN1S).

### What the series shows

- **No-change builds**: 0.01–0.3 s on every jk row, against Maven's 4–59 s (guava 58.8 s, commons-
  lang 12.7 s) and Gradle's 0.5–1.6 s.
- **Edits**: jk compiles the edited member alone for a body edit, and its dependants for a
  signature edit. gson: 1 compile, then 7. guava: 1, then 2. Maven compiles the whole module both
  times (commons-lang 627 files each time). Gradle recompiles `:mockito-core:compileJava` with
  build-cache misses.
- **`test-again`** replays without starting a JVM: guava 0.35 s, mockito 0.2, gson 1.0 (only its
  two failing members run again), commons-lang 3.5 (its one failing class runs again), and Gradle's tasks are up to date. Suites whose results are
  never cached say why: commons-text "its tests reached www.apache.org"; commons-io, assertj,
  hoplite and spring-petclinic "its tests start programs".
- **Maven fails guava's inner loop**: after the body edit, `mvn test` stops in guava-testlib's
  Java 9 module compile ("module not found: com.google.common"), which `package` passes. That is
  Maven's own behaviour on this reactor, recorded as its failed step.
- spock-example has no main source: its edits are in the test source. `jk build -S` and Gradle's
  `assemble` correctly compile nothing for them, which the harness marks as suspect.

Harness caveats: CPU counts a process that ended during a step through whoever reaped it, so an
orphan that died unreaped is lost (not seen). Gradle's test counts come from its XML reports, so
an up-to-date `test-again` shows the earlier run's counts. Each step's figures cover its process
tree only. Work left running after a step (go-sqlite3's `cc1` above) is not in any step.

<details><summary>Every step of every project (rendered by TestSessionSeriesTable)</summary>

**commons-lang** (Maven, one module, 96k test cases); jk: jk d0af4764, start load 1.38, import 1.2 s, at rest: java 241 MiB ×1, jkd 69 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 1.49 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 17.57 / 86.5 / 1284 (1.7) | 25.43 / 71.7 / 1515 (0.4) | ran 7 (java:compile 1, java:jar 1, java:javadoc 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:pom 1, java:sources 1), cached 0 (0 restored), skipped 0 | compiled 627 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.10 / 0.4 / 260 (2.9) | 12.66 / 30.8 / 551 (1.3) | ran 0, cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 12.48 / 71.2 / 1191 (2.9) | 27.00 / 76.1 / 1491 (1.6) | ran 6 (java:compile 1, java:jar 1, java:javadoc 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 627 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 13.38 / 74.2 / 1374 (3.7) | 26.65 / 75.1 / 1457 (2.0) | ran 6 (java:compile 1, java:jar 1, java:javadoc 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 627 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 92.48 / 197.6 / 2233 (4.2)† test testCalendarTimezoneRespected(java.util.TimeZone) [115] sun.util.calendar.ZoneInfo[id="America/Edmonton",offset=... 85478/9/15 | 168.13 / 175.8 / 2231 (2.3)† org.apache.commons.lang3.time.FastDatePrinterTimeZonesTest.testCalendarTimezoneRespected(TimeZone)[115] -- Time elaps... 85475/9/17 | ran 2 (java:compile-test 1, java:test 1), cached 7 (0 restored), skipped 0, failed 1 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 110.04 / 284.1 / 2233† | 193.56 / 247.4 / 2231† | derived | derived |
| test-again | 3.47 / 9.6 / 564 (2.1)† test testCalendarTimezoneRespected(java.util.TimeZone) [115] sun.util.calendar.ZoneInfo[id="America/Edmonton",offset=... 85478/9/15 | 165.85 / 170.4 / 2339 (0.5)† org.apache.commons.lang3.time.FastDatePrinterTimeZonesTest.testCalendarTimezoneRespected(TimeZone)[115] -- Time elaps... 85475/9/17 | ran 1 (java:test 1), cached 8 (0 restored), skipped 0, failed 1 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 87.85 / 240.7 / 2043 (2.0)† test testCalendarTimezoneRespected(java.util.TimeZone) [115] sun.util.calendar.ZoneInfo[id="America/Edmonton",offset=... 85478/9/15 | 174.36 / 198.7 / 2478 (0.4)† org.apache.commons.lang3.time.FastDatePrinterTimeZonesTest.testCalendarTimezoneRespected(TimeZone)[115] -- Time elaps... 85475/9/17 | ran 7 (java:compile 1, java:jar 1, java:javadoc 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1, java:test 1), cached 2 (0 restored), skipped 0, failed 1 | compiled 627 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**commons-text** (Maven, one module); jk: jk d0af4764, start load 1.38, import 1.6 s, at rest: java 237 MiB ×1, jkd 42 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 0.62 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 8.83 / 38.9 / 761 (1.9) | 11.11 / 34.3 / 642 (1.4) | ran 6 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:pom 1, java:sources 1), cached 0 (0 restored), skipped 0 | compiled 214 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.09 / 0.3 / 286 (2.2) | 7.78 / 23.2 / 433 (1.6) | ran 0, cached 6 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 5.28 / 26.4 / 738 (2.2) | 11.73 / 36.6 / 649 (1.8) | ran 5 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 214 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 5.71 / 27.8 / 753 (2.5) | 11.58 / 36.8 / 856 (2.4) | ran 5 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 214 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 15.61 / 66.3 / 2245 (2.5) 1832/0/6 | 28.31 / 68.3 / 3087 (2.5) 1833/0/5 | ran 2 (java:compile-test 1, java:test 1), cached 6 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 24.44 / 105.2 / 2245 | 39.43 / 102.6 / 3087 | derived | derived |
| test-again | 11.26 / 71.4 / 2420 (3.1) 1832/0/6 | 28.44 / 68.9 / 3058 (2.4) 1833/0/5 | ran 1 (java:test 1), cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 16.99 / 98.7 / 2316 (3.3) 1832/0/6 | 31.89 / 80.6 / 3344 (2.3) 1833/0/5 | ran 6 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-spotbugs 1, java:sources 1, java:test 1), cached 2 (0 restored), skipped 0 | compiled 214 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**commons-io** (Maven, one module); jk: jk d0af4764, start load 1.39, import 1.3 s, at rest: java 220 MiB ×1, jkd 47 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 1.48 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 15.38 / 74.2 / 986 (3.4) | 14.01 / 43.3 / 759 (2.4) | ran 7 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-pmd 1, java:plugin:lint-spotbugs 1, java:pom 1, java:sources 1), cached 0 (0 restored), skipped 0 | compiled 571 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.10 / 0.4 / 265 (3.8) | 8.35 / 23.7 / 518 (2.6) | ran 0, cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 10.61 / 57.0 / 970 (3.8) | 13.97 / 43.0 / 733 (2.5) | ran 6 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-pmd 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 571 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 11.23 / 60.0 / 937 (5.1) | 14.04 / 43.5 / 771 (2.4) | ran 6 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-pmd 1, java:plugin:lint-spotbugs 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 571 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 188.46 / 788.7 / 602 (5.3) 6274/0/26 | 300.85 / 703.7 / 682 (2.2) 6274/0/26 | ran 2 (java:compile-test 1, java:test 1), cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 203.84 / 863.0 / 986 | 314.85 / 747.0 / 759 | derived | derived |
| test-again | 177.05 / 801.1 / 600 (3.7) 6274/0/26 | 301.86 / 707.3 / 710 (2.5) 6274/0/26 | ran 1 (java:test 1), cached 8 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 185.26 / 886.4 / 1238 (5.3) 6274/0/26 | 306.15 / 723.7 / 888 (2.7) 6274/0/26 | ran 7 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:plugin:lint-pmd 1, java:plugin:lint-spotbugs 1, java:sources 1, java:test 1), cached 2 (0 restored), skipped 0 | compiled 571 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**commons-collections** (Maven, one module); jk: jk d0af4764, start load 1.35, import 1.2 s, at rest: java 261 MiB ×1, jkd 48 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 1.47 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 11.37 / 34.9 / 624 (2.3) | 14.98 / 45.4 / 904 (1.5) | ran 5 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:pom 1, java:sources 1), cached 0 (0 restored), skipped 0 | compiled 677 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.11 / 0.4 / 269 (2.6) | 8.67 / 24.2 / 465 (1.7) | ran 0, cached 5 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 5.14 / 14.5 / 704 (2.6) | 15.37 / 46.7 / 925 (1.8) | ran 4 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 677 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 5.69 / 15.5 / 625 (2.6) | 15.59 / 47.8 / 785 (2.2) | ran 4 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:sources 1), cached 1 (0 restored), skipped 0 | compiled 677 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 56.89 / 146.9 / 1510 (2.6) 17949/0/82 | 122.89 / 150.4 / 1571 (2.5) 17949/0/75 | ran 2 (java:compile-test 1, java:test 1), cached 5 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 68.26 / 181.8 / 1510 | 137.87 / 195.8 / 1571 | derived | derived |
| test-again | 0.23 / 0.6 / 317 (2.4) 17949/0/82 | 122.23 / 149.9 / 1731 (1.2) 17949/0/75 | ran 0, cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 42.36 / 185.8 / 1830 (2.4) 17949/0/82 | 126.05 / 166.8 / 2051 (1.1) 17949/0/75 | ran 5 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:sources 1, java:test 1), cached 2 (0 restored), skipped 0 | compiled 677 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**gson** (Maven, multi-module (5)); jk: jk d0af4764, start load 1.46, import 0.8 s, at rest: java 320 MiB ×1, jkd 47 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 1.43 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 8.28 / 32.9 / 587 (2.6) | 31.43 / 104.1 / 1213 (2.0) | ran 29 (assemble 1, compile 7, jar 7, pom 7, source-templates 1, sources 6), cached 0 (0 restored), skipped 0 | compiled 259 files in 12 compiles, 0 with nothing to compile |
| build-again | 0.22 / 0.8 / 524 (2.6) | 19.25 / 70.1 / 1277 (2.2) | ran 2 (pom 2), cached 27 (0 restored), skipped 0 | compiled 53 files in 10 compiles, 2 with nothing to compile |
| body-edit-build | 1.12 / 3.8 / 429 (2.6) | 32.46 / 107.5 / 1342 (3.5) | ran 4 (assemble 1, compile 1, jar 1, sources 1), cached 25 (0 restored), skipped 0 | compiled 259 files in 12 compiles, 0 with nothing to compile |
| signature-edit-build | 3.73 / 13.7 / 543 (2.6) | 32.69 / 110.2 / 1407 (3.5) | ran 10 (assemble 1, compile 7, jar 1, sources 1), cached 19 (0 restored), skipped 0 | compiled 259 files in 12 compiles, 0 with nothing to compile |
| test ‡ | 14.29 / 63.5 / 1281 (2.6)† test com.google.gson.jpms_test.ModuleTest testGsonModule(com.google.gson.jpms_test.ModuleTest) failed: value of : get... 4631/2/19 | 8.62 / 29.2 / 536 (3.3)† Error occurred during initialization of boot layer 4621/0/19 | ran 13 (compile-test 6, plugin:protoc-test 1, test 6), cached 29 (0 restored), skipped 0, failed 2 | compiled 6 files in 1 compiles, 11 with nothing to compile |
| cold-build + test | 22.56 / 96.4 / 1281† | 40.04 / 133.2 / 1213† | derived | derived |
| test-again | 1.00 / 5.5 / 647 (3.1)† test com.google.gson.jpms_test.ModuleTest testGsonModule(com.google.gson.jpms_test.ModuleTest) failed: value of : get... 4631/2/19 | 8.56 / 28.9 / 526 (3.6)† Error occurred during initialization of boot layer 4621/0/19 | ran 2 (test 2), cached 40 (0 restored), skipped 0, failed 2 | compiled 6 files in 1 compiles, 11 with nothing to compile |
| body-edit-test | 6.36 / 34.5 / 835 (3.1)† test com.google.gson.jpms_test.ModuleTest testGsonModule(com.google.gson.jpms_test.ModuleTest) failed: value of : get... 4631/2/19 | 26.91 / 79.4 / 837 (3.3)† COMPILATION ERROR : 4621/0/19 | ran 12 (assemble 1, compile 1, compile-test 1, jar 1, plugin:protoc-test 1, sources 1, test 6), cached 30 (0 restored), skipped 0, failed 2 | compiled 259 files in 12 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**jackson-core** (Maven, one module, Java 8 target); jk: jk d0af4764, start load 1.42, import 1.8 s, at rest: java 221 MiB ×1, jkd 41 MiB ×1; maven: Maven 3.9.11 on temurin-17.0.21, start load 1.41 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 4.22 / 14.5 / 346 (2.0) | 6.46 / 21.5 / 646 (1.1) | ran 5 (java:compile 1, java:jar 1, java:pom 1, java:source-templates 1, java:sources 1), cached 0 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.05 / 0.2 / 363 (2.1) | 6.62 / 22.1 / 561 (1.2) | ran 0, cached 5 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| body-edit-build | 0.44 / 1.8 / 364 (2.1) | 6.66 / 22.3 / 678 (1.4) | ran 3 (java:compile 1, java:jar 1, java:sources 1), cached 2 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 0.66 / 2.3 / 323 (2.1) | 6.70 / 22.2 / 666 (1.8) | ran 3 (java:compile 1, java:jar 1, java:sources 1), cached 2 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 18.19 / 65.0 / 1608 (2.1) 1472/0/2 | 29.17 / 61.5 / 2189 (1.9) 1472/0/2 | ran 2 (java:compile-test 1, java:test 1), cached 5 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| cold-build + test | 22.41 / 79.5 / 1608 | 35.63 / 83.0 / 2189 | derived | derived |
| test-again | 0.06 / 0.2 / 275 (1.9) 1472/0/2 | 29.02 / 61.5 / 2174 (1.9) 1472/0/2 | ran 0, cached 7 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |
| body-edit-test | 13.17 / 86.2 / 1874 (1.9) 1472/0/2 | 29.39 / 62.9 / 2239 (1.8) 1472/0/2 | ran 4 (java:compile 1, java:jar 1, java:sources 1, java:test 1), cached 3 (0 restored), skipped 0 | compiled 369 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**assertj** (Maven, multi-module, large); jk: jk d0af4764, start load 1.40, import 1.7 s, at rest: java 599 MiB ×2, jkd 87 MiB ×1; maven: Maven 3.9.11 on temurin-21.0.13.1+2, start load 1.42 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 12.64 / 43.1 / 652 (4.3) | 25.81 / 70.6 / 1132 (2.3) | ran 50 (compile 13, jar 13, pom 13, sources 11), cached 0 (0 restored), skipped 0 | compiled 5152 files in 11 compiles, 0 with nothing to compile |
| build-again | 0.29 / 1.1 / 556 (3.7) | 22.70 / 68.4 / 1101 (2.5) | ran 0, cached 50 (0 restored), skipped 0 | compiled 4359 files in 9 compiles, 2 with nothing to compile |
| body-edit-build | 0.78 / 3.0 / 406 (3.7) | 26.23 / 72.0 / 1078 (2.9) | ran 3 (compile 1, jar 1, sources 1), cached 47 (0 restored), skipped 0 | compiled 5152 files in 11 compiles, 0 with nothing to compile |
| signature-edit-build | 0.86 / 3.3 / 468 (3.7) | 26.14 / 72.0 / 1041 (3.1) | ran 4 (compile 2, jar 1, sources 1), cached 46 (0 restored), skipped 0 | compiled 5152 files in 11 compiles, 0 with nothing to compile |
| test ‡ | 53.25 / 240.6 / 2347 (3.7) 20504/0/45 | 57.14 / 166.2 / 3668 (3.0) 20498/0/46 | ran 22 (compile-test 10, compile-test-groovy 1, compile-test-kotlin 1, test 10), cached 50 (0 restored), skipped 0 | compiled 4221 files in 2 compiles, 10 with nothing to compile |
| cold-build + test | 65.89 / 283.7 / 2347 | 82.95 / 236.9 / 3668 | derived | derived |
| test-again | 21.62 / 56.4 / 1206 (2.9) 20504/0/45 | 57.76 / 169.0 / 3525 (3.0) 20498/0/46 | ran 1 (test 1), cached 71 (0 restored), skipped 0 | compiled 4221 files in 2 compiles, 10 with nothing to compile |
| body-edit-test | 27.42 / 121.7 / 2245 (3.0) 20504/0/45 | 61.22 / 172.1 / 2550 (3.0) 20498/0/46 | ran 12 (compile 1, jar 1, sources 1, test 9), cached 60 (0 restored), skipped 0 | compiled 5152 files in 11 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**guava** (Maven, multi-module, large (without guava-gwt)); jk: jk d0af4764, start load 1.47 (tests bounded to com.google.common.base's *Test classes (Surefire -Dtest=com/google/common/base/*Test.java; jk test -S com.google.common.base, the package's own top-level classes)), import 1.4 s, at rest: java 310 MiB ×1, jkd 68 MiB ×1; maven: Maven 3.9.11 on temurin-21.0.13.1+2, start load 1.49 (tip d0af4764) (tests bounded to com.google.common.base's *Test classes (Surefire -Dtest=com/google/common/base/*Test.java; jk test -S com.google.common.base, the package's own top-level classes); Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 43.75 / 153.8 / 1253 (2.1) | 83.35 / 300.2 / 1625 (3.2) | ran 14 (compile 3, jar 3, javadoc 2, pom 3, sources 3), cached 0 (0 restored), skipped 0 | compiled 1899 files in 6 compiles, 0 with nothing to compile |
| build-again | 0.29 / 1.1 / 629 (3.0) | 58.79 / 210.4 / 1650 (4.0) | ran 0, cached 14 (0 restored), skipped 0 | compiled 1292 files in 4 compiles, 2 with nothing to compile |
| body-edit-build | 7.87 / 37.8 / 1275 (3.0) | 85.17 / 306.3 / 1618 (4.2) | ran 5 (compile 1, jar 1, javadoc 2, sources 1), cached 9 (0 restored), skipped 0 | compiled 1899 files in 6 compiles, 0 with nothing to compile |
| signature-edit-build | 15.25 / 62.4 / 958 (3.2) | 84.88 / 303.4 / 1708 (3.7) | ran 6 (compile 2, jar 1, javadoc 2, sources 1), cached 8 (0 restored), skipped 0 | compiled 1899 files in 6 compiles, 0 with nothing to compile |
| test ‡ | 33.84 / 92.7 / 1006 (3.1) 627/0/0 | 6.99 / 18.9 / 876 (4.9) 627/0/0 | ran 3 (compile-test 2, test 1), cached 14 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 6 with nothing to compile |
| cold-build + test | 77.59 / 246.5 / 1253 | 90.34 / 319.1 / 1625 | derived | derived |
| test-again | 0.35 / 1.0 / 412 (3.0) 627/0/0 | 6.98 / 18.7 / 844 (4.7) 627/0/0 | ran 0, cached 17 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 6 with nothing to compile |
| body-edit-test | 9.53 / 49.8 / 1696 (3.0) 627/0/0 | 34.01 / 121.6 / 1055 (4.6)† COMPILATION ERROR : | ran 6 (compile 1, jar 1, javadoc 2, sources 1, test 1), cached 11 (0 restored), skipped 0 | compiled 1206 files in 4 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**spring-petclinic** (Maven, Spring Boot application); jk: jk d0af4764, start load 1.47, import 1.9 s, at rest: java 237 MiB ×1, jkd 86 MiB ×1; maven: Maven 3.9.11 on temurin-25.0.5, start load 1.40 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 4.11 / 14.4 / 369 (1.4) | 6.53 / 21.5 / 513 (1.8) | ran 4 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:pom 1), cached 0 (0 restored), skipped 0 | compiled 50 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.13 / 0.5 / 288 (1.6) | 5.27 / 17.1 / 345 (1.8) | ran 1 (java:pom 1), cached 3 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 0.66 / 2.3 / 496 (1.6) | 6.52 / 21.2 / 497 (1.8) | ran 3 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1), cached 1 (0 restored), skipped 0 | compiled 50 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 0.81 / 3.1 / 507 (1.6) | 6.51 / 21.2 / 408 (2.0) | ran 3 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1), cached 1 (0 restored), skipped 0 | compiled 50 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 10.26 / 32.5 / 792 (1.6) 77/0/3 | 16.67 / 50.8 / 942 (2.1) 77/0/0 | ran 2 (java:compile-test 1, java:test 1), cached 4 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 14.37 / 46.9 / 792 | 23.20 / 72.4 / 942 | derived | derived |
| test-again | 10.83 / 64.7 / 1108 (1.9) 77/0/3 | 16.62 / 50.0 / 891 (2.4) 77/0/0 | ran 1 (java:test 1), cached 5 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 15.81 / 103.8 / 1551 (2.3) 77/0/3 | 18.31 / 57.7 / 1045 (2.7) 77/0/0 | ran 4 (java:compile 1, java:jar 1, java:plugin:lint-checkstyle 1, java:test 1), cached 2 (0 restored), skipped 0 | compiled 50 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**quarkus-getting-started** (Maven, Quarkus application); jk: jk d0af4764, start load 1.45, import 1.2 s, at rest: java 232 MiB ×1, jkd 40 MiB ×1; maven: Maven 3.9.11 on temurin-21.0.13.1+2, start load 1.46 (tip d0af4764) (Maven Central through Google's mirror (a private settings.xml))

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 10.56 / 21.8 / 480 (1.8) | 4.62 / 16.2 / 445 (1.5) | ran 4 (java:compile 1, java:jar 1, java:plugin:quarkus-augment 1, java:pom 1), cached 0 (0 restored), skipped 0 | compiled 4 files in 2 compiles, 0 with nothing to compile |
| build-again | 0.17 / 0.7 / 264 (1.7) | 4.19 / 14.9 / 386 (1.6) | ran 1 (java:pom 1), cached 3 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-build | 2.46 / 5.5 / 524 (1.7) | 4.70 / 16.3 / 407 (1.6) | ran 3 (java:compile 1, java:jar 1, java:plugin:quarkus-augment 1), cached 1 (0 restored), skipped 0 | compiled 4 files in 2 compiles, 0 with nothing to compile |
| signature-edit-build | 2.44 / 5.4 / 529 (1.7) | 4.73 / 16.6 / 414 (1.6) | ran 3 (java:compile 1, java:jar 1, java:plugin:quarkus-augment 1), cached 1 (0 restored), skipped 0 | compiled 4 files in 2 compiles, 0 with nothing to compile |
| test ‡ | 4.80 / 16.3 / 624 (1.7) 2/0/0 | 5.97 / 20.4 / 631 (1.7) 2/0/0 | ran 3 (java:compile-test 1, java:plugin:quarkus-test-model 1, java:test 1), cached 4 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| cold-build + test | 15.37 / 38.1 / 624 | 10.59 / 36.6 / 631 | derived | derived |
| test-again | 0.13 / 0.5 / 303 (1.9) 2/0/0 | 5.98 / 20.3 / 685 (1.7) 2/0/0 | ran 0, cached 7 (0 restored), skipped 0 | compiled 0 files in 0 compiles, 2 with nothing to compile |
| body-edit-test | 5.12 / 21.8 / 719 (1.9) 2/0/0 | 6.54 / 21.8 / 714 (1.8) 2/0/0 | ran 5 (java:compile 1, java:jar 1, java:plugin:quarkus-augment 1, java:plugin:quarkus-test-model 1, java:test 1), cached 2 (0 restored), skipped 0 | compiled 4 files in 2 compiles, 0 with nothing to compile |

‡ the own tool compiled the tests in its build step; compare `cold-build + test`.

**mockito** (Gradle Kotlin DSL, multi-project (Java, Kotlin and Groovy tests)); jk: jk d0af4764, start load 1.46, import 13.2 s, at rest: java 246 MiB ×1, jkd 52 MiB ×1; gradle: the Gradle wrapper on temurin-17.0.21, start load 1.46 (tip d0af4764) (Maven Central through Google's mirror (an init script); Gradle: daemon and build cache on; configuration cache off (the warm-up build failed with it)), at rest: java 2724 MiB ×3

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 9.94 / 32.5 / 455 (4.9) | 40.53 / 129.6 / 2702 (2.3) | ran 4 (compile 1, jar 1, pom 1, sources 1), cached 0 (0 restored), skipped 0 | 16 tasks: 16 executed; ran :buildSrc:extractPrecompiledScriptPluginPlugins :buildSrc:compilePluginsBlocks :buildSrc:generatePrecompiledScriptPluginAccessors :buildSrc:compileKotlin :mockito-core:compileJava |
| build-again | 0.12 / 0.5 / 448 (4.6) | 1.56 / 4.7 / 2447 (2.6) | ran 0, cached 4 (0 restored), skipped 0 | 16 tasks: 1 executed, 15 up-to-date |
| body-edit-build | 1.12 / 3.6 / 431 (4.6) | 6.78 / 18.9 / 2805 (2.6) | ran 3 (compile 1, jar 1, sources 1), cached 1 (0 restored), skipped 0 | 16 tasks: 5 executed, 11 up-to-date; ran :mockito-core:compileJava |
| signature-edit-build | 2.40 / 7.4 / 512 (4.6) | 6.88 / 17.5 / 2885 (2.6) | ran 3 (compile 1, jar 1, sources 1), cached 1 (0 restored), skipped 0 | 16 tasks: 6 executed, 10 up-to-date; ran :mockito-core:compileJava |
| test | 46.58 / 215.8 / 1279 (4.6) 2213/0/74 | 70.82 / 203.1 / 3501 (2.6) 2199/0/75 | ran 3 (compile-fixtures 1, compile-test 1, test 1), cached 4 (0 restored), skipped 0 | 18 tasks: 6 executed, 12 up-to-date; ran :mockito-core:compileTestFixturesJava :mockito-core:compileTestJava :mockito-core:test :mockito-core:test |
| cold-build + test | 56.52 / 248.3 / 1279 | 111.35 / 332.8 / 3501 | derived | derived |
| test-again | 0.21 / 0.8 / 405 (3.4) 2213/0/74 | 1.44 / 3.8 / 2800 (2.7) 2199/0/75 | ran 0, cached 7 (0 restored), skipped 0 | 18 tasks: 1 executed, 17 up-to-date |
| body-edit-test | 27.75 / 175.1 / 1597 (3.4) 2213/0/74 | 58.36 / 162.5 / 3485 (2.7) 2199/0/75 | ran 4 (compile 1, jar 1, sources 1, test 1), cached 3 (0 restored), skipped 0 | 18 tasks: 4 executed, 14 up-to-date; ran :mockito-core:compileJava :mockito-core:test :mockito-core:test |

**hoplite** (Gradle Kotlin DSL, multi-project, Kotlin); jk: jk d0af4764, start load 1.43, import 13.1 s, at rest: java 649 MiB ×2, jkd 55 MiB ×1; gradle: the Gradle wrapper on temurin-17.0.21, start load 1.38 (tip d0af4764) (Maven Central through Google's mirror (an init script); Gradle: daemon, build cache and configuration cache on), at rest: java 1892 MiB ×3

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 14.90 / 53.3 / 1014 (3.6) | 27.11 / 90.1 / 1605 (3.4) | ran 20 (compile 4, compile-kotlin 4, jar 4, pom 4, sources 4), cached 0 (0 restored), skipped 0 | 28 tasks: 28 executed; ran :buildSrc:compileKotlin :hoplite-core:compileKotlin :hoplite-toml:compileKotlin :hoplite-json:compileKotlin :hoplite-yaml:compileKotlin |
| build-again | 0.29 / 1.9 / 1040 (3.6) | 0.60 / 1.5 / 1579 (3.0) | ran 0, cached 20 (0 restored), skipped 0 | 24 tasks: 4 executed, 20 up-to-date |
| body-edit-build | 1.15 / 5.0 / 906 (3.6) | 1.81 / 6.6 / 1624 (3.0) | ran 10 (compile 4, compile-kotlin 4, jar 1, sources 1), cached 10 (0 restored), skipped 0 | 24 tasks: 10 executed, 14 up-to-date; ran :hoplite-core:compileKotlin :hoplite-yaml:compileKotlin :hoplite-toml:compileKotlin :hoplite-json:compileKotlin |
| signature-edit-build | 1.16 / 5.9 / 831 (3.6) | 1.53 / 5.6 / 1651 (3.0) | ran 10 (compile 4, compile-kotlin 4, jar 1, sources 1), cached 10 (0 restored), skipped 0 | 24 tasks: 10 executed, 14 up-to-date; ran :hoplite-core:compileKotlin :hoplite-json:compileKotlin :hoplite-yaml:compileKotlin :hoplite-toml:compileKotlin |
| test | 17.43 / 114.4 / 1868 (3.7)† test com.sksamuel.hoplite.resolver.validator.HostnameValidatorTest SpecInstantiationException failed: 263/4/0 | 16.50 / 107.7 / 2728 (3.0)† Execution failed for task ':hoplite-core:test'. 263/4/0 | ran 12 (compile-test 4, compile-test-kotlin 4, test 4), cached 20 (0 restored), skipped 0, failed 1 | 29 tasks: 17 executed, 12 up-to-date; ran :hoplite-toml:compileTestKotlin :hoplite-json:compileTestKotlin :hoplite-toml:test :hoplite-yaml:compileTestKotlin :hoplite-json:test :hoplite-toml:test :hoplite-core:compileTestKotlin :hoplite-json:test :hoplite-yaml:test :hoplite-core:test :hoplite-yaml:test |
| cold-build + test | 32.34 / 167.7 / 1868† | 43.61 / 197.7 / 2728† | derived | derived |
| test-again | 5.23 / 25.5 / 1385 (4.3)† test com.sksamuel.hoplite.resolver.validator.HostnameValidatorTest SpecInstantiationException failed: 263/4/0 | 4.15 / 19.3 / 2432 (2.9)† Execution failed for task ':hoplite-core:test'. 263/4/0 | ran 1 (test 1), cached 31 (0 restored), skipped 0, failed 1 | 25 tasks: 5 executed, 20 up-to-date; ran :hoplite-core:test |
| body-edit-test | 14.30 / 88.5 / 1639 (3.9)† test com.sksamuel.hoplite.resolver.validator.HostnameValidatorTest SpecInstantiationException failed: 263/4/0 | 10.74 / 68.9 / 3661 (3.0)† Execution failed for task ':hoplite-core:test'. 263/4/0 | ran 9 (compile 1, compile-kotlin 1, compile-test-kotlin 1, jar 1, sources 1, test 4), cached 23 (0 restored), skipped 0, failed 1 | 25 tasks: 10 executed, 15 up-to-date; ran :hoplite-core:compileKotlin :hoplite-core:test :hoplite-yaml:test :hoplite-core:test :hoplite-toml:test :hoplite-json:test :hoplite-yaml:test |

**spock-example** (Gradle Groovy DSL, Groovy (Spock)); jk: jk d0af4764, start load 1.42, import 1.6 s, at rest: java 267 MiB ×2, jkd 37 MiB ×1; gradle: the Gradle wrapper on temurin-17.0.21, start load 1.22 (tip d0af4764) (Maven Central through Google's mirror (an init script); Gradle: daemon, build cache and configuration cache on), at rest: java 475 MiB ×1

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 2.96 / 3.2 / 188 (1.3) | 4.32 / 10.7 / 545 (1.3) | ran 4 (java:compile 1, java:jar 1, java:pom 1, java:sources 1), cached 0 (0 restored), skipped 0 | 1 tasks: 1 executed **a cold build compiled nothing** |
| build-again | 0.03 / 0.1 / 184 (1.2) | 0.50 / 1.1 / 524 (1.4) | ran 0, cached 4 (0 restored), skipped 0 | 1 tasks: 1 up-to-date |
| body-edit-build | 0.01 / 0.0 / 185 (1.2) | 0.47 / 1.2 / 545 (1.4) | ran 0, cached 4 (0 restored), skipped 0 **the edit compiled nothing** | 1 tasks: 1 up-to-date **the edit compiled nothing** |
| signature-edit-build | 0.01 / 0.0 / 185 (1.2) | 0.47 / 1.0 / 541 (1.4) | ran 0, cached 4 (0 restored), skipped 0 **the edit compiled nothing** | 1 tasks: 1 up-to-date **the edit compiled nothing** |
| test | 2.47 / 8.7 / 503 (1.2) 40/0/0 | 3.23 / 9.3 / 898 (1.4) 40/0/0 | ran 3 (java:compile-test 1, java:compile-test-groovy 1, java:test 1), cached 4 (0 restored), skipped 0 | 3 tasks: 3 executed; ran :compileTestGroovy :test |
| cold-build + test | 5.43 / 11.9 / 503 | 7.54 / 20.0 / 898 | derived | derived |
| test-again | 0.04 / 0.1 / 325 (1.2) 40/0/0 | 0.49 / 1.1 / 560 (1.7) 40/0/0 | ran 0, cached 7 (0 restored), skipped 0 | 3 tasks: 3 up-to-date |
| body-edit-test | 1.42 / 4.8 / 516 (1.2) 40/0/0 | 2.80 / 7.9 / 906 (1.7) 40/0/0 | ran 3 (java:compile-test 1, java:compile-test-groovy 1, java:test 1), cached 4 (0 restored), skipped 0 | 3 tasks: 2 executed, 1 up-to-date; ran :compileTestGroovy :test |

**cobra** (Go, one module); jk: jk d0af4764, start load 1.32, at rest: jkd 42 MiB ×1; go: go 1.27.3, start load 1.47 (tip d0af4764)

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 3.89 / 17.9 / 346 (1.3) | 3.68 / 17.3 / 339 (1.5) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| build-again | 0.01 / 0.0 / 36 (1.7) | 0.03 / 0.1 / 2 (1.4) | ran 0, cached 1 (0 restored), skipped 0 |  |
| body-edit-build | 0.21 / 0.5 / 37 (1.7) | 0.20 / 0.5 / 2 (1.4) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| signature-edit-build | 0.21 / 0.5 / 37 (1.7) | 0.20 / 0.5 / 2 (1.4) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| test | 2.82 / 16.7 / 426 (1.7) 402/0/0 | 2.78 / 16.5 / 411 (1.4) 424/0/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 2 packages tested, 0 answered from go's cache |
| cold-build + test | 6.70 / 34.6 / 426 | 6.46 / 33.8 / 411 | derived | derived |
| test-again | 0.08 / 0.2 / 39 (1.6) 402/0/0 | 0.06 / 0.2 / 0 (1.4) 424/0/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 2 packages tested, 2 answered from go's cache |
| body-edit-test | 0.92 / 2.8 / 209 (1.6) 402/0/0 | 0.90 / 2.7 / 155 (1.4) 424/0/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 2 packages tested, 0 answered from go's cache |

**go-sqlite3** (Go, cgo); jk: jk d0af4764, start load 1.32, at rest: cc1 331 MiB ×1, gcc 3 MiB ×1, go 26 MiB ×1, jkd 37 MiB ×1; go: go 1.27.3, start load 1.00 (tip d0af4764)

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 28.90 / 40.7 / 503 (1.3) | 28.79 / 40.7 / 458 (1.0) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| build-again | 0.01 / 0.0 / 37 (1.3) | 0.04 / 0.1 / 1 (1.0) | ran 0, cached 1 (0 restored), skipped 0 |  |
| body-edit-build | 25.63 / 27.1 / 521 (1.3) | 25.74 / 27.2 / 458 (1.0) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| signature-edit-build | 25.66 / 27.4 / 505 (1.2) | 25.58 / 27.0 / 457 (1.0) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| test | 29.38 / 46.1 / 508 (1.1) 77/0/1 | 29.55 / 46.1 / 460 (1.0) 80/0/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 1 packages tested, 0 answered from go's cache |
| cold-build + test | 58.27 / 86.7 / 508 | 58.33 / 86.8 / 460 | derived | derived |
| test-again | 0.08 / 0.2 / 39 (1.0) 77/0/1 | 0.07 / 0.2 / 2 (0.9) 80/0/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 1 packages tested, 1 answered from go's cache |
| body-edit-test | 27.95 / 34.4 / 509 (1.0) 77/0/1 | 28.01 / 34.5 / 458 (0.9) 80/0/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 1 packages tested, 0 answered from go's cache |

**sentry-go** (Go, go.work of 18 modules); jk: jk d0af4764, start load 1.18, at rest: jkd 45 MiB ×1; go: go 1.27.3, start load 0.89 (tip d0af4764)

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 7.45 / 38.9 / 479 (1.1) | 7.26 / 38.5 / 455 (0.9) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| build-again | 0.01 / 0.0 / 37 (1.1) | 0.05 / 0.2 / 2 (1.4) | ran 0, cached 1 (0 restored), skipped 0 |  |
| body-edit-build | 0.29 / 0.7 / 195 (1.1) | 0.29 / 0.7 / 144 (1.4) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| signature-edit-build | 0.30 / 0.7 / 190 (1.1) | 0.28 / 0.7 / 31 (1.4) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| test | 4.09 / 18.4 / 766 (1.1)† test TestKeepAlive AsyncTransport failed: unexpected TCP connection reuse 561/2/1 | 3.98 / 17.9 / 371 (1.4)† {"Time":"2026-12-02T20:37:35.724843821Z","Action":"fail","Package":"github.com/getsentry/sentry-go","Elapsed":1.26900... 618/3/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 7 packages tested, 0 answered from go's cache |
| cold-build + test | 11.54 / 57.3 / 766† | 11.24 / 56.3 / 455† | derived | derived |
| test-again | 1.57 / 1.1 / 251 (1.0)† test TestKeepAlive AsyncTransport failed: unexpected TCP connection reuse 561/2/1 | 1.54 / 1.0 / 194 (1.3)† {"Time":"2026-12-02T20:37:37.283995621Z","Action":"fail","Package":"github.com/getsentry/sentry-go","Elapsed":1.26} 618/3/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 7 packages tested, 6 answered from go's cache |
| body-edit-test | 2.33 / 3.8 / 307 (1.0)† test TestKeepAlive AsyncTransport failed: unexpected TCP connection reuse 561/2/1 | 2.31 / 3.8 / 251 (1.3)† {"Time":"2026-12-02T20:37:39.598594403Z","Action":"fail","Package":"github.com/getsentry/sentry-go","Elapsed":1.26100... 618/3/1 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 7 packages tested, 5 answered from go's cache |

**caddy** (Go, one large module); jk: jk d0af4764, start load 0.98, at rest: jkd 78 MiB ×1; go: go 1.27.3, start load 1.48 (tip d0af4764)

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 28.82 / 178.3 / 979 (0.9) | 27.50 / 172.2 / 886 (1.5) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| build-again | 0.01 / 0.0 / 50 (0.6) | 1.43 / 2.5 / 831 (4.9) | ran 0, cached 1 (0 restored), skipped 0 |  |
| body-edit-build | 5.09 / 17.1 / 859 (0.6) | 4.86 / 16.8 / 906 (4.9) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| signature-edit-build | 5.03 / 17.1 / 942 (0.7) | 4.82 / 16.9 / 777 (4.6) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| test | 14.77 / 90.2 / 2857 (1.1)† test TestManageIdentity default_issuer_when_none_specified failed: 605/59/0 | 14.59 / 87.8 / 2648 (4.8)† {"Time":"2026-12-02T20:41:32.591435374Z","Action":"fail","Package":"github.com/caddyserver/caddy/v2/caddytest/integra... 642/60/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 22 packages tested, 0 answered from go's cache |
| cold-build + test | 43.58 / 268.6 / 2857† | 42.09 / 260.0 / 2648† | derived | derived |
| test-again | 6.74 / 7.1 / 1898 (3.9)† test TestManageIdentity default_issuer_when_none_specified failed: 605/59/0 | 6.63 / 5.4 / 1843 (6.5)† {"Time":"2026-12-02T20:41:39.258801374Z","Action":"fail","Package":"github.com/caddyserver/caddy/v2/caddytest/integra... 643/59/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 22 packages tested, 18 answered from go's cache |
| body-edit-test | 12.51 / 68.2 / 3438 (3.5)† test TestManageIdentity default_issuer_when_none_specified failed: 605/59/0 | 13.53 / 66.1 / 3392 (6.0)† {"Time":"2026-12-02T20:41:52.791499118Z","Action":"fail","Package":"github.com/caddyserver/caddy/v2/caddytest/integra... 643/59/0 | ran 1 (test 1), cached 0 (0 restored), skipped 0, failed 1 | 22 packages tested, 1 answered from go's cache |

**helm** (Go, Kubernetes client CLI); jk: jk d0af4764, start load 1.42, at rest: jkd 92 MiB ×1; go: go 1.27.3, start load 1.40 (tip d0af4764)

| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |
|---|---|---|---|---|
| cold-build | 40.48 / 251.0 / 1307 (1.4) | 39.44 / 246.8 / 1206 (1.3) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| build-again | 0.01 / 0.0 / 65 (1.1) | 3.75 / 5.0 / 1246 (5.5) | ran 0, cached 1 (0 restored), skipped 0 |  |
| body-edit-build | 4.72 / 6.8 / 1322 (1.1) | 4.46 / 6.7 / 1263 (5.5) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| signature-edit-build | 4.70 / 6.8 / 1321 (1.1) | 4.43 / 6.5 / 1266 (5.1) | ran 1 (build 1), cached 0 (0 restored), skipped 0 |  |
| test | 43.40 / 192.4 / 4081 (1.6) 1364/0/13 | 42.22 / 185.6 / 4026 (4.8) 1508/0/13 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 39 packages tested, 0 answered from go's cache |
| cold-build + test | 83.88 / 443.4 / 4081 | 81.66 / 432.4 / 4026 | derived | derived |
| test-again | 1.25 / 3.5 / 649 (3.4) 1364/0/13 | 0.81 / 2.0 / 111 (3.4) 1508/0/13 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 39 packages tested, 39 answered from go's cache |
| body-edit-test | 23.25 / 19.2 / 2530 (3.4) 1364/0/13 | 23.16 / 18.5 / 2410 (3.4) 1508/0/13 | ran 1 (test 1), cached 0 (0 restored), skipped 0 | 39 packages tested, 37 answered from go's cache |

</details>

## The table

One run of all eighteen on main `60b6e0ed` (jk, jkd and the Java pack as merged), every cell from
`TestRealProjects`'s results and rendered by `TestRealProjectsTable`, no cell by hand and none
carried from another branch (branch `board2`, worker S52). Machine the second quiet box (7 CPUs by
cgroup, about 20 GiB, i7-12700H), 2026-12-01 08:44 – 10:16 UTC, one project at a time under the
box's heavy lock, nothing else running there (idle at the start, load 0.05; loads 1–5 on the JVM
rows, 1–8 on the Go rows, the higher ones their own compiles); the reference JDKs Temurin 17.0.21,
21.0.12.1 and 25.0.5, Maven 3.9.11, the Gradle wrappers with `--no-scan`; traced
(`JK_E2E_SCOREBOARD_TRACE=1`). **Every cell is one run**: a single run on one machine at low load
says where to look, not that a few-percent difference is real. No harness change on this branch.

**Re-run on main `23314cbb`** (Go jk only, the first quiet box, 2026-12-02; `e2e/BENCH.md`, "Branch
`exrerun`"): 17 of 18 build and the rest of each row holds (test counts as below; guava's test
wall 439.7 s, under Maven's 474.2 s). mockito was refused at import there by the first form of the
Android refusal (`8ac1a5a8`), which read its root's `apply false` declaration of the Android Gradle
Plugin and the Android test project `settings.gradle.kts` includes only with an Android SDK.
**Since branch `androidnarrow`** (JK-MSNER; `e2e/BENCH.md`, "Branch `androidnarrow`") the refusal
is decided by what Gradle applies, and mockito imports, builds and tests as its row says: report
77 items, 52 not mapped; mockito-core 2213/0/74; the usages answer exact, 1667 sites, 1578
verified, complete; guard passes. Its 23 imported manifests are byte for byte those of the same
tree with the refusal switched off; hoplite's 25 and spock-example's one are unchanged. Test wall
30.4 s, peak 1.9 GiB, on the workstation at load 5 (one run; the row's 46.5 s / 1.3 GiB are the
second quiet box's).

Go jk cells: import, `build -S`, `test --continue` (passed/failed/skipped, then the reference's),
the usages answer, `jk guard`. Walls and peaks are the test step's: Go jk / reference / Java-only
jk, the one-minute load in brackets; † marks a failing step (it did a different amount of work).
Results: `<work>/results/<project>.json` (every step's exit, wall, peak, what held the peak,
counts, first error), with every step's log, events file and process trace under
`<work>/logs/<project>/`; this run's are kept off the repository (guava's 2.6 GB events file
compressed with zstd: the renderer reads an events file only for a failing test step).

| project | shape | import | build | test: passed/failed/skipped (reference) | graph answer | guard | test wall: jk / reference / Java-only jk (load) | test peak: jk / reference / Java-only jk |
|---|---|---|---|---|---|---|---|---|
| commons-lang | Maven, one module, 96k test cases | pass (report: 33 items, 22 not mapped) | pass | **fails**: test testCalendarTimezoneRespected(java.util.TimeZone) [115] sun.util.calendar.ZoneInfo[id="America/Edmonton",offset=... 85478/9/15 on temurin-17.0.21 (maven fails 85475/9/17) | exact: 12 sites, 12 verified, complete | pass (the project declares no guards) | 95.1 s† / 167.2 s† / 92.0 s† (4 / 2 / 2) | 2.2 GiB† / 2.3 GiB† / 2.4 GiB† |
| commons-text | Maven, one module | pass (report: 32 items, 20 not mapped) | pass | pass 1832/0/6 on temurin-17.0.21 (maven pass 1833/0/5) | exact: 96 sites, 96 verified, complete | pass (the project declares no guards) | 16.8 s / 27.8 s / 19.3 s (2 / 2 / 2) | 2.3 GiB / 3.0 GiB / 3.1 GiB |
| commons-io | Maven, one module | pass (report: 29 items, 20 not mapped) | pass | pass 6274/0/26 on temurin-17.0.21 (maven pass 6274/0/26) | exact: 57 sites, 57 verified, complete | pass (the project declares no guards) | 168.2 s / 297.9 s / 3.1 s† (4 / 3 / 2) | 0.7 GiB / 0.6 GiB / 0.9 GiB† |
| commons-collections | Maven, one module | pass (report: 28 items, 20 not mapped) | pass | pass 17949/0/82 on temurin-17.0.21 (maven pass 17949/0/75) | exact: 7 sites, 7 verified, complete | pass (the project declares no guards) | 58.0 s / 119.1 s / 59.0 s (2 / 2 / 1) | 1.5 GiB / 1.7 GiB / 2.2 GiB |
| gson | Maven, multi-module (5) | pass (report: 22 items, 11 not mapped) | pass | **fails**: test com.google.gson.jpms_test.ModuleTest testGsonModule(com.google.gson.jpms_test.ModuleTest) failed: value of : get... 4631/2/19 on temurin-17.0.21 (maven fails 4621/0/19) | exact: 720 sites, 720 verified, complete | pass (the project declares no guards) | 14.8 s† / 9.1 s† / — (2 / 3 / —) | 1.0 GiB† / 0.5 GiB† / — |
| jackson-core | Maven, one module, Java 8 target | pass (report: 31 items, 15 not mapped) | pass | pass 1472/0/2 on temurin-17.0.21 (maven pass 1472/0/2) | exact: 1429 sites, 1429 verified, complete | pass (the project declares no guards) | 18.3 s / 29.2 s / — (3 / 2 / —) | 1.6 GiB / 2.2 GiB / — |
| assertj | Maven, multi-module, large | pass (report: 34 items, 16 not mapped) | pass | pass 20504/0/45 on temurin-17.0.21, temurin-21.0.12.1, temurin-25.0.5 (maven pass 20498/0/46) | exact: 8696 sites, 8405 verified, **not complete** | pass (the project declares no guards) | 54.3 s / 60.0 s / 48.3 s† (2 / 1 / 3) | 2.3 GiB / 3.2 GiB / 2.6 GiB† |
| guava | Maven, multi-module, large (without guava-gwt) | pass (report: 24 items, 13 not mapped) | pass | pass 1723780/0/519 on temurin-17.0.21 (maven pass 1723780/0/519) | mixed: 610 sites, 601 verified, **not complete** | pass (the project declares no guards) | 588.8 s / 474.2 s / — (4 / 4 / —) | 3.6 GiB / 4.4 GiB / — |
| spring-petclinic | Maven, Spring Boot application | pass (report: 14 items, 9 not mapped) | pass | pass 77/0/3 on temurin-17.0.21 (maven pass 77/0/0) | exact: 23 sites, 23 verified, complete | pass (the project declares no guards) | 10.3 s / 16.5 s / 12.2 s (1 / 2 / 2) | 0.8 GiB / 0.9 GiB / 1.6 GiB |
| quarkus-getting-started | Maven, Quarkus application | pass (report: 6 items, 1 not mapped) | pass | pass 2/0/0 on temurin-21.0.12.1 (maven pass 2/0/0) | exact: 1 sites, 1 verified, complete | pass (the project declares no guards) | 5.3 s / 6.4 s / 5.9 s (2 / 2 / 2) | 0.6 GiB / 0.6 GiB / 1.0 GiB |
| mockito | Gradle Kotlin DSL, multi-project (Java, Kotlin and Groovy tests) | pass (report: 77 items, 52 not mapped) | pass | pass 2213/0/74 on temurin-17.0.21 (gradle pass 2199/0/75) | exact: 1667 sites, 1578 verified, complete (first answer mixed; 4 asks, 16 s) | pass (the project declares no guards) | 46.5 s / 72.9 s / 4.0 s† (3 / 2 / 3) | 1.3 GiB / 5.0 GiB / 1.0 GiB† |
| hoplite | Gradle Kotlin DSL, multi-project, Kotlin | pass (report: 7 items, 0 not mapped) | pass | **fails**: test com.sksamuel.hoplite.resolver.validator.HostnameValidatorTest SpecInstantiationException failed: 263/4/0 on temurin-17.0.21 (gradle fails 263/4/0) | exact: 26 sites, 26 verified, complete (first answer mixed; 12 asks, 55 s) | pass (the project declares no guards) | 17.3 s† / 22.1 s† / — (2 / 3 / —) | 2.1 GiB† / 3.1 GiB† / — |
| spock-example | Gradle Groovy DSL, Groovy (Spock) | pass (report: 5 items, 2 not mapped) | pass | pass 40/0/0 on temurin-17.0.21 (gradle pass 40/0/0) | exact: 3 sites, 0 verified, **not complete** | pass (the project declares no guards) | 2.4 s / 6.6 s / 4.6 s (1 / 1 / 1) | 0.6 GiB / 1.0 GiB / 1.2 GiB |
| cobra | Go, one module | — | pass | pass 402/0/0 (go pass 424/0/0) | exact: 14 sites, 14 verified, complete | pass (the project declares no guards) | 3.1 s / 2.9 s / — (2 / 2 / —) | 0.5 GiB / 0.4 GiB / — |
| go-sqlite3 | Go, cgo | — | pass | pass 77/0/1 (go pass 80/0/1) | exact: 24 sites, 4 verified, complete | pass (the project declares no guards) | 29.4 s / 29.2 s / — (1 / 2 / —) | 0.5 GiB / 0.5 GiB / — |
| sentry-go | Go, go.work of 18 modules | — | pass | **fails**: test TestKeepAlive AsyncTransport failed: unexpected TCP connection reuse 561/2/1 (go fails 618/3/1) | exact: 11 sites, 5 verified, complete | pass (the project declares no guards) | 4.4 s† / 4.2 s† / — (2 / 1 / —) | 0.8 GiB† / 0.6 GiB† / — |
| caddy | Go, one large module | — | pass | **fails**: test TestManageIdentity default_issuer_when_none_specified failed: 605/59/0 (go fails 642/60/0) | exact: 59 sites, 59 verified, complete | pass (the project declares no guards) | 16.0 s† / 14.6 s† / — (7 / 5 / —) | 2.5 GiB† / 2.4 GiB† / — |
| helm | Go, Kubernetes client CLI | — | pass | pass 1364/0/13 (go pass 1508/0/13) | exact: 3 sites, 3 verified, complete | pass (the project declares no guards) | 45.0 s / 42.9 s / — (8 / 3 / —) | 4.1 GiB / 3.9 GiB / — |

**What this run says** (the release's judgment, ticket JK-C6CFR):

- **Build:** 18 of 18, every one as imported: quarkus-getting-started builds (the `[quarkus]`
  battery, note 55), and commons-text and commons-io now build with their imported `[java.lint]`
  (fix 42), as commons-lang and commons-collections do.
- **Tests green:** commons-text, commons-io, commons-collections, jackson-core, assertj
  (20504/0/45 against Maven's 20498/0/46, now with its Groovy, Kotlin and OSGi members, fix 43),
  guava (1,723,780/0/519, Maven's counts exactly), spring-petclinic, quarkus-getting-started
  (2/0/0), mockito-core (2213/0/74 against Gradle's 2199/0/75), spock-example, cobra, go-sqlite3,
  helm: 13. **Fail as their own tool fails here:** commons-lang (the same 9 time-zone cases as
  Maven, this machine's JDK 17 data; 85478/9/15 against 85475/9/17), hoplite (263/4/0, Gradle's),
  sentry-go, caddy (59 against `go test`'s 60). **Red where the reference is red differently:**
  gson (4631/2/19: `ModuleTest.testGsonModule` asserting Maven's jar path and module version,
  ticket 44, and `EnumWithObfuscatedTest`, ProGuard, ticket 29; Maven's own `test` stops earlier
  here, its test-jpms fork not finding the module, 4621/0/19). No row is red where its own tool
  is green.
- **Guard:** green on all eighteen (guava's passes since fix 41).
- **Graph:** exact and complete on 14. Not complete: assertj (8,696 sites, the 291 Groovy calls
  matched by name, ticket 56), guava (mixed after 24 asks over two minutes: its two
  compiler-excluded guava-gwt files are read as "changed since its last build or did not compile",
  ticket 60), spock-example (3 sites, all inferred: Groovy, ticket 14). mockito and hoplite are now
  complete, after 4 asks (16 s) and 12 asks (55 s).
  Since branch `graph3` (the Go jk's rows re-run, the second quiet box): all three exact and complete
  (guava after 4 asks, 23 s; assertj 3.2 s; spock-example 0.02 s), mockito and hoplite still complete
  (5 asks 21.5 s, 12 asks 55 s); tickets 14, 56 and 60 fixed (`e2e/BENCH.md`, "Branch `graph3`"). The table above stays main's run: the next full run renders these rows, with the Java-only jk's verdict beside the graph cell.
- **Loses to the project's own tool on wall:** guava's test 588.8 against Maven's 474.2 s (1.24×,
  ticket 39); gson's test 14.8† against 9.1† s (both red; Maven's stops at the test-jpms fork);
  quarkus-getting-started's build 38.8 against 24.2 s (ticket 61); the Go rows by 0.2–2.1 s (test:
  cobra 3.1/2.9, go-sqlite3 29.4/29.2, sentry-go 4.4†/4.2†, caddy 16.0†/14.6†, helm 45.0/42.9;
  build: cobra 4.5/4.0, go-sqlite3 29.5/28.6, sentry-go 8.4/8.2, caddy 35.8/34.3, helm 47.1/45.2).
  Every other JVM row's build and test is faster than its tool's.
- **Over the project's own tool's peak** (test): commons-io 737 against 599 MiB (the pack host 258
  MiB beside three per-class test JVMs of 117–128 MiB; Maven's one 415 MiB JVM and its 25 MiB
  forks), gson 1,073† against 549† MiB, quarkus 648 against 631 MiB, and the Go rows (cobra 461
  against 364, go-sqlite3 517/479, sentry-go 795†/603†, caddy 2,539†/2,503†, helm 4,179/4,003
  MiB); (build) commons-io 1,451 against 844, commons-lang 1,825 against 1,491, commons-text 1,101
  against 765, commons-collections 980 against 909 MiB (each with its lint, which Maven's
  `package` does not run, and which since branch `lint-guard` `jk build` does not run either,
  note 54), quarkus 691 against 476 MiB (ticket 61), and the Go builds
  (helm 1,778 against 1,223, cobra 338/293, go-sqlite3 516/457, sentry-go 495/419, caddy 852/813
  MiB). The three largest, from the traces (what is alive at the sampled peak): **commons-io's
  build** (+607 MiB): the pack host 349 MiB, PMD 324, Checkstyle 277 and SpotBugs 276 MiB running
  at once, each under its own 55–57 MiB plugin JVM (`PluginMain -Xmx512m`), where Maven's peak is
  its one JVM before any lint; **helm's build** (+555 MiB): `go install`'s link 703 MiB beside a
  694 MiB `compile` and four small ones, where `go build ./...` peaks on its link alone (973 MiB
  with `ld`); **commons-lang's build** (+334 MiB over Maven, +554 over the Java-only jk's first
  attempt): Checkstyle 510, the pack host 410, SpotBugs 370 and javadoc 365 MiB at once (Maven:
  its JVM 1,038 and javadoc 452).
- **Loses to the Java-only jk** (where both did the step): commons-lang's test 95.1† against 92.0†
  s (3%, both red alike); assertj's test 54.3 against 48.3† s (the Java-only jk red, 17668/54/8,
  less work); mockito's import 104.4 against 101.3 s (3%); `build -S` walls where the Java-only
  jk's import had already resolved: assertj 22.1 against 14.2 s, spring-petclinic 22.5 against
  16.3, spock-example 3.9 against 2.0, quarkus 38.8 against 29.5 (import and build together the
  Go jk wins the first three: 26.8 against 58.5 s, 27.4 against 29.7, 6.3 against 18.6; quarkus
  40.2 against 41.3). Since branch `build-step` (`e2e/BENCH.md`): attributed per phase, the
  assertj and spring-petclinic cells are the dependency graph's resolve, which the Java-only jk
  does in its import; from warm stores the Go jk's build wins both (assertj 11.8–12.0 against
  12.8–13.1 s, petclinic 3.2–3.4 against 5.7–6.0 s, three pairs each); the first build no
  longer restarts the import's pack host nor downloads the jars its resolve fetched again;
  spock-example's loss is its POM's snapshot repository, asked ahead of Central for every
  coordinate (the Java-only jk imports its Gradle build, Central first): warm, its build 0.7–1.1
  against 0.5–0.6 s since that repository's not-found outlives the pack host (2.2–2.4 s before),
  and since branch `resolve-costs` 0.32–0.34 against 0.58–0.60 s (fresh home level: 2.1–3.0
  against 2.1–4.7 s; assertj's fresh-home build 19.9–23.5 against 14.6–15.1 s);
  the four Apache Commons builds against the Java-only jk's first attempt, which stopped in its
  lint (`checkstyle failed (exit 1) before writing its report`): commons-lang
  23.5 against 20.4 s and 1,825 against 1,271 MiB, commons-text 23.1 against 20.9 s,
  commons-io 21.7 against 21.5 s, commons-collections 18.5 against 16.1 s (different work: the Go
  jk's lint ran to the end and passed). It does not build or test commons-io (test compile), gson,
  jackson-core, guava (no JDK 24 in its feed), hoplite (kotlinc exit 70) or mockito (test compile).

**Against the previous clean run** (`96a567b8`, 2026-11-30, the same box, also one run each):
better: guava's tests 1,723,824/8/520 → 1,723,780/0/519 (Maven's), its test wall 744 → 589 s and
peak 5.0 → 3.6 GiB (now under Maven's 4.4), its guard red → green; mockito-core 1 failure → 0 and
its graph answer not complete → complete; commons-lang 10 failures → 9 (the daemon thread, ticket
52); quarkus not built → green; commons-text and commons-io build as imported with their lint;
hoplite's graph answer complete; test peaks commons-io 1.7 → 0.7 GiB, commons-collections 1.8 →
1.5 GiB (now under Maven's), jackson-core 2.2 → 1.6 GiB (now under Maven's), assertj 2.9 → 2.3
GiB; commons-text's test 18.5 → 16.8 s (now under the Java-only jk's); mockito's build peak 1.4 →
0.4 GiB. **Worse: assertj's test wall 44.8 → 54.3 s** (+21%; Maven 60.2 → 60.0 s): it now runs
13 members, not 10 (fix 43), and its events put assertj-core's test compile (30.7 s) and test
(20.5 s) on the critical path while assertj-core-kotlin's test compile (16.4 s) runs beside it; no
class ran apart (fix 47 did not fire). Its graph answer moved from mixed (7,802 sites) to exact
but still not complete (8,696 sites, 291 ambiguous Groovy calls). Within noise: the Go rows (cobra's
and sentry-go's test peaks 0.1 GiB higher), commons-lang, commons-collections, gson,
spring-petclinic, hoplite and spock-example walls.

Each row's cause as the earlier branches found it, in one line (the numbers are the tickets below; "fix n" the fixes; the run above supersedes their figures):

- **commons-lang**: builds after fixes 1 and 2 (as imported: `[lint]` refused, then the javadoc
  links); tests as Maven does here, the same 9 time-zone failures (this machine's JDK 17 data, not
  jk's); since branch `testjdk` on a JDK 17 jkd downloads (the old jk's 85,502 cases, none linked by
  hand: 26); loss: test wall (15); graph not complete: its `testbed9` test resources counted as sources
  (S1's ticket; the `freshhome` branch names source roots).
- **commons-text**: green, the counts Maven's but one case skipped; loss: test wall, the heap
  ladder (1).
- **commons-io**: green as imported (branch `resolvefix`, load 4): 6272/0/29 against Maven's
  6274/0/26 in 173 s against 393 s, the same peak (0.7 GiB); its jar now carries
  `Automatic-Module-Name` (fix 24). The two cases more skipped were ticket 26; since branch `testjdk`
  Maven's 6274/0/26 exactly, on the JDK 17 jkd downloads (fix 28).
- **commons-collections**: green, the same 17,949 cases as Maven (fix: the harness's count);
  loss: test wall against the Java-only jk (1).
- **gson**: builds as imported; guard passes (fixes 22, 23); the graph answer exact and complete;
  4625/7/20 against Maven's 4621/0/19, member by member: `extras` 40, `test-graal-native-image`
  20 and `proto` 21 (its test protos, fix 21) as Maven's; `gson` 4559 cases as Maven's, one failing
  (`EnumWithObfuscatedTest`, ProGuard over the test classes, ticket 29) and one more skipped;
  `test-jpms` 12 cases, 6 failing off the module path (tickets 28, 40: it needs gson's jar), where Maven's `mvn test` runs
  none (its fork cannot find the gson module before `package`); since branch `testjar` (fix 38) on the
  module path over gson's jar, 11/1/0, the one asserting Maven's jar path and a module version
  (ticket 44); and gson's member reports 469 guava-testlib testers skipped (ticket 45, as on main). The `*IT` classes no longer run in
  the default suite (fix 20).
- **jackson-core**: green (fix 7), the same 1472/0/2 as Maven, test wall 20.7 s against 29.6 s.
- **assertj**: builds and tests as imported since the multi-release jars (fixes 13–15); since
  branch `runnerview` (fixes 34, 35) green: 20511/0/95 against Maven's 20479/0/44 (Maven 3.9.11
  on this box: 55.8 s, 3.6 GiB at load 4). Six runs here: test wall 42.7–44.2 s, before 42.4–45.3 s
  (loads 0.7–3.2); **loss: the sampled peak, 2.9–3.0 GiB against 2.1–2.5 GiB before** (still
  below Maven's). It is one member's JVM: `assertj-core-tests` holds 2.1 GiB at its end where it
  had returned to 0.3 GiB, after `StandardRepresentation_array_format_Test` allocates 2 × 1 GiB;
  JFR samples the same 3.36 GB allocated on both packs, and alone that JVM's high-water is
  525 → 552 MB (assertj-core's 589 → 648 and 852 → 898 MB): when the heap is given back, not
  more work (ticket 42). Counts: every integration-test member has Maven's; assertj-core
  17346/0/80 against Maven's 17314/0/29: the 51 skips more are the 25 static nested `@Disabled`
  example classes the JUnit Platform Test Kit runs (`*IntegrationTest$TestInstancePer*Example`),
  which jk's root scan runs as classes of their own and reports skipped (59 cases; Surefire's run
  lists 8 of them); the 32 passed more are unread (ticket 32). Since branch `testjar` (fix 37) they
  are left out as Surefire and Gradle leave them: 20511/0/36 against Maven's 20479/0/44; the peak
  loss does not reproduce on the workstation (ticket 43).
- **guava** (without guava-gwt, which `mvn package` cannot build either): builds as imported,
  Error Prone in (fix 18, its processor path's own Guava) and compiled against the build JDK as
  Maven does (fix 19: `sun.misc.Unsafe`, the JDK 9 APIs, and guava-tests' `sun.security.jca`);
  since branch `runnerview` (fix 33) its test JVMs complete at the project's own `-Xmx1536M`:
  guava-testlib 859,128/0/1 (Maven 859,117 run) and, run alone (`-m guava-tests -X`),
  guava-tests 864,696/8/519 (Maven 865,182 run; Maven skips 519 over both members, jk 519 and 1): 7 of the 8 failures
  and the 41 cases more are classes guava's Surefire `<excludes>` leave out (`*PackageSanityTests*`,
  `*Tester`, `$<n>`), which the import does not carry (ticket 38); `WriteReplaceOverridesTest` was
  a published Guava on guava-tests' test class path (fixed, fix 40: 1,723,780/0/519 over both members). **The row still fails**: jkd holds every case of the run and was killed by this box's
  10 GiB memory cgroup at 7.5–10 GiB resident (ticket 37; guava-tests alone: jkd 6.7 GiB, its test
  JVM 2.0 GB), so guard and graph answer after it found no daemon; and the test wall is a loss:
  879 s for both members (jkd killed at the end) against Maven's 509 s, guava-tests alone 630 s
  (ticket 39). Guard before that: the lock does not cover guava-bom (frozen); guava-gwt's test-jar
  references (7).
- **spring-petclinic**: green as imported (fix 9: the Boot main found as the Java-only jk finds
  it) and faster than Maven (the 3 Testcontainers cases Maven was told to skip, skipped).
- **quarkus-getting-started**: the Quarkus battery (11), carried since branch `quarkus` (55): builds
  and tests 2/0/0 as Maven does, on the scoreboard machine's run of that branch.
- **mockito**: imports (Gradle evaluated, 116 s) and builds; 2,038 test failures from build logic
  (8) and a member's test classes (7). Since branch `testjdk` scored on mockito-core (the other
  modules read its test fixtures, which the pack now refuses in a jkd workspace: 7): its
  `copyMockMethodDispatcher` imports as `[java.resources] from-classes` (21) and its tests run,
  2213/1/74 against Gradle's 2199/0/75; the one failure asserts the dispatcher class is not on the
  classpath (Gradle's jar excludes it and mockito tests the jar; jk tests the classes, where it
  stays; ticket 41). Since branch `audit2` (a sibling's `fixtures = true` builds in a jkd workspace, JK-WY3W8),
  by hand from a seeded home on the workstation: every module imports and its 22 members build (19.9 s);
  `jk test --continue` 2,422/20/96 in 41.4 s, 2.6 GiB peak (load 10.7): mockito-errorprone's 14
  need Gradle's `--add-exports jdk.compiler/…` test `jvmArgs` (not imported), 4 of
  mockito-junit-jupiter's `StrictnessTest`, OsgiTest's initialization, and mockito-core's one. Since
  branch `testjar` (fixes 36, 37; 11 failures there on main's pack): mockito-junit-jupiter 42/0/5,
  Gradle's 47 run with 5 skipped; mockito-core's one is ticket 48, OsgiTest ticket 49.
- **hoplite**: builds as imported (fix 11: kotlinc's `-jvm-target 1.8`, the stdlib pins at 2.0.21
  with `-api-version 2.0`, the plugin's exception as a diagnostic); 241/26/0 against Gradle's
  263/4/0: 22 cases need `--add-opens java.base/java.util` (Gradle runs them on its
  `jvmToolchain(11)`, jk on 17 or later; the import says so), 4 more as Gradle's own (20). Since
  branch `testjdk`: Gradle's 263/4/0, on a JDK 17 jkd downloads with `java.base` opened (the level
  is 8) and kotest's `withEnvironment` writing jk's environment view (fix 30). hoplite-aws-kotlin does
  not resolve (23). Since branch `audit2`, by hand on the workstation: hoplite-aws-kotlin builds (a pin a
  member holds only through a sibling is a floor in its own solve, JK-3H99T), the whole workspace
  builds after a `-m` build (24 members; the lock a partial plan wrote is no longer read frozen,
  which was this row's guard failure), and the four scored modules pass 267/0/0 in 26.1 s, 4.4 GiB
  peak (load 13.9); why the 4 cases that fail Gradle and the last row here passed is unread.
- **spock-example**: green, Gradle's 40 cases since fix 17; the graph's Groovy answer inferred only (14).
- **cobra**, **go-sqlite3**, **helm**: green, the graph answer exact and complete on the first ask
  after `jk test` (branch `gofirst`); test walls 1.05–1.27× `go test`'s (cobra's 0.4 s on 1.5 s),
  helm's peak below `go test`'s. The Go rows were measured again on the workstation (24 CPUs, branches
  `gowall` and `gofirst`, below), not the quiet box; one run each.
- **sentry-go**: fails what `go test` fails here (`TestKeepAlive`, a connection-reuse check) after
  fix 4; the graph answer exact and complete since branch `gowall`.
- **caddy**: fails what `go test` fails here (59 against 60, the integration tests that need fixed
  ports and an ACME server); the test peak is the number of links that overlap (16 against 14).

## Fixed on this branch (each with its test)

Before is the first run of each row (Go jk at `main@e9ca266`'s code), after is this branch's last.

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 1 | `jk import` wrote `[java.lint]` for a POM's Checkstyle, SpotBugs or PMD (every commons-parent project), which the pack's manifest reading then refused: no imported commons project built. The import now leaves the table out where that reading refuses it, and says so in place of the importer's "became [lint]" row | commons-lang, -text, -io, -collections: as imported, build refused → builds | `PH/ImportedLint.java`, `PH/Projects.java` | `ImportedLintTest`, `TestJavaImportLeavesOutLint` (since branch `exrows` the pack runs `[java.lint]` and the import keeps it: `TestJavaImportKeepsLint`) |
| 2 | A strict javadoc (doclint on, bound to package) whose `{@link}`s resolve through the plugin's `<additionalDependencies>`, for which jk has no key, was imported strict: every build failed on those links (Maven's passes; the Java-only jk fails the same way). Now `javadoc = true` (lenient) and the report names the jars | commons-lang: build fails (`SerializationUtils.java:46: reference not found`) → builds, tests as Maven does | `server/toolchain` `SourceTreePlugins` | `PomPluginImportTest` |
| 3 | A parent POM's pins are imported as the root's `[workspace.java.dependencies]` and `name.workspace = true` in each member; in jkd's workspace the pack took such a reference only as a sibling ("names no Java member of this workspace"), and its resolve folded it with a root holding no catalog ("no workspace dependency or sibling named"). Both now take the catalog's pin, and a reference's own `name =` names its sibling, as jk's model reads it | gson, assertj: refused at the member read → resolve and reach compile (each then stops on a later cause); guava-gwt's `{ workspace = true, name = "guava-testlib" }` | `PH/Members.java`, `PH/Resolutions.java` | `MembersTest`, `TestJavaImportParentPins` |
| 4 | The Go pack took a subtest whose own name holds a slash (`t.Run("pingcap/errors")`) as a grandchild of a test that never ran, and, in a package another test failed, reported that made-up test as a failed case | sentry-go: 14 failed (12 phantom) → 2, the two `go test` fails | `internal/gopack/testjson` | `TestSlashInASubtestName` |
| 5 | jkd's scheduler, pipeline and pack leases took their slots from `runtime.NumCPU()`, every CPU the host shows (20 on this box), not the CPUs the process may use (`GOMAXPROCS`, the cgroup's quota: 7); `go test` itself sizes by the latter | caddy, helm: see the A/B below | `internal/sched`, `internal/pipeline`, `internal/pack/manager.go` | `TestDefaultSlotsAreTheCPUsThisProcessMayUse` |

**Fix 5, measured.** caddy and helm, the Go jk's `build -S` then `test --continue`, alternating jkd
without and with the change (`JK_E2E_BIN`, two rounds each, a fresh home each time), on
The quiet box beside another worker's runs (one-minute load in brackets). Peak: the sum of every
process the run started, and what held most of it at that instant.

| | test wall | test peak | at the peak | build wall |
|---|---|---|---|---|
| caddy, before | 85.1 s (17), 90.4 s (18) | 12.0, 11.3 GiB | 16–18 `link` 6.9–7.9 GiB, 94–99 `vet` 2.5 GiB, 20 `go` | 69.3 s, 78.6 s |
| caddy, after | 43.7 s (9), 49.2 s (10) | 5.0, 5.0 GiB | 7 `link` 3.6–3.7 GiB, 37–38 `vet` 0.7 GiB, 7 `go` | 71.7 s, 71.6 s |
| caddy, `go test ./...` | 33.0 s, 20.7 s | 3.0, 2.6 GiB | 6 `link` 2.5 GiB | 81.0 s, 37.8 s (`go build ./...`) |
| helm, before | 132.5 s (8), 114.6 s (18) | 13.1, 12.2 GiB | 11–12 `link` 7.6–7.9 GiB, 85–101 `vet` 2.6–3.2 GiB, 20 `go` | 109.3 s, 117.3 s |
| helm, after | 88.0 s (11), 75.4 s (14) | 6.9, 6.8 GiB | 7 `link` 5.8–5.9 GiB, 7 `go` | 114.9 s, 105.2 s |
| helm, `go test ./...` | 46.3 s, 43.6 s | 4.1, 3.9 GiB | | 48.8 s, 46.6 s (`go build ./...`) |

The same cases pass and fail before and after. Half the peak and 30–50% off the test wall; **still
a loss** against `go test` (caddy 1.3–2.4× its wall and 1.7–1.9× its peak, helm 1.6–2.0× and 1.7×),
and helm's `jk build -S` is twice `go build ./...`'s (ticket 12). The pack runs one `go test` per package; whether one invocation over the member's packages would share the links and vets as `go test ./...` does is unread.

Fixes 6 to 11 (branch `importfix`, worker S12, 2026-11-30, the Go jk only, the quiet box; gson's
row at load 15, S13's runs beside it):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 6 | A POM's level 8 to 16 is kept (was raised to 17), compiled with `--release`; below 8 raised to 8 | commons-io: test compile fails → builds | `server/toolchain` `PomImporter.javaLevel`, `ProfileMapping` | `MavenImportRoundTripTest`, `TestJavaImportKeepsJava8` |
| 7 | Maven source templates (templating-maven-plugin `filter-sources`, a replacer writing a `.java` before the compile) imported as `[java.resources] source-templates`, run as the keyed action `java:source-templates` | gson, jackson-core: cannot find symbol → build; jackson-core green | `SourceTemplatePlugins`, `PH/SourceTemplates.java`, `BuildBlock.SourceTemplate` | `SourceTemplateImportTest`, `TestJavaImportSourceTemplates` |
| 8 | jkd's pack never reads a `pom.xml` without a `jk.toml` as a shadowed module (`ManifestPaths.manifestsOnly`) | assertj: shadow `jk.toml not found` → resolves (then multi-release) | `shared/core` `ManifestPaths`, `PH/PackHostMain`, `PackWorkerMain` | `TestJavaImportNestedAggregator` |
| 9 | A Boot jar's main found by scanning the compiled classes when none is declared; errors name `[java.application]` | spring-petclinic: refused as imported → green | `PH/Plugins.java`, `PluginFork.java` | `TestJavaPluginSpringBoot`, `PluginForkTest` |
| 10 | `module-info.java` below 9 written `java = 9`; `maven.compiler.testRelease` as `[javac.test] release`; `-Xlint:-exports` where Maven's compile excluded the descriptor | gson: `-source 8` modules, then `-Werror` → builds | `PomImporter`, `PluginFacts.testLevel` | `PomLevelImportTest` |
| 11 | kotlinc `-jvm-target 1.8` for Java 8; a compiler plugin's exception a protocol diagnostic; Kotlin pins below 2.0 raised to 2.0.21 and kotlinc at the stdlib's `-api-version` | hoplite: kotlinc exit 70 with no diagnostic → builds, 241/26 | `KotlinCompiler`, `CompilerProtocol`, `ImportedKotlin`, `KotlinResolver`, `PH/Langs.java` | `CompileSpecTest`, `CompilerProtocolTest`, `ImportedKotlinTest` |

Fixes 12 to 17 (branch `testrun`, worker S13, 2026-11-30, measured by hand on the second quiet box):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 12 | commons-io's `TailerTest.testLongFile` hung 18+ minutes at `java = 8`: Surefire runs commons-io with `forkCount` 1, `reuseForks` false and `-Xmx25M`, a fresh 25 MiB JVM per class; the import kept the heap and lost the fresh JVM, so 260 classes (and the pack's recording) shared 25 MiB, the tailer thread died of `OutOfMemoryError` and the test waited on forever, printing nothing. Now `[java.test] classes-per-jvm` (`reuseForks = false` → 1), honoured by the pack's pull JVMs, half the cores at once; and a test JVM silent for `[test] idle-timeout` (default 10 min, 30 for a whole suite, as the old jk's launcher) has its threads dumped, its running tests failed by name with their stack, and is killed: the run fails | commons-io at `java = 8`: hung → 6272/0/29 in 156 s, three per-class JVMs at once (315 s one at a time; Maven 6274/0/26, 328 s) | `PH/CaseRun`, `PH/TestWatch`, `PH/TestJvms`, `TestJvm`, `mvn/TestPlugins` | `TestJavaHungTestIsNamed`, `TestJavaClassesPerJvm`, `TestWatchTest`, `PomTestPluginImportTest` |
| 13 | `[multi-release]` was "not built", a warning, exit 0. Each entry now compiles after the main classes, at its release raised to the module's, into `META-INF/versions/<N>/` of the classes (a `module-info.java` patches the main classes; a sibling's versioned descriptor is read as its jar would be); `Multi-Release: true`; the test JVM reads the versioned classes its JDK would; an entry may name its sources (`9 = { src = "src", include = ["module-info.java"] }`, from the execution's `<includes>`), and its execution's compiler arguments are no longer folded into `[javac] args` | guava, guava-testlib: not built → built, their jars laid out as Maven's | `PH/Versions`, `PH/MemberActions`, `ReleaseSources`, `mvn/MultiReleasePlugins`, `mvn/PluginFacts` | `TestJavaMultiReleaseJar`, `VersionsTest`, `ManifestMultiReleaseTest`, `PomMultiReleaseImportTest` |
| 14 | The javadoc of a member read its own classes and packages, not its siblings' classes: guava-testlib's failed on every guava type | guava-testlib javadoc | `PH/Shipping`, `PH/Planner` | `TestJavaMultiReleaseJar` (build), guava by hand |
| 15 | Tests that live only in `[test] extra-src` were never compiled or run (the plan looked at the layout's test root only), and the import never mapped a `<testSourceDirectory>` no jk layout has: guava-tests (`test/`) ran nothing, exit 0 | guava-tests: no tests → test compile | `PH/MemberActions`, `mvn/PomImporter` | `TestJavaTestsOnlyInExtraSrc`, `PomTestPluginImportTest` |
| 16 | The Vintage engine followed a `junit:junit` declared in a test scope only; guava-testlib declares it as a main dependency (its helpers are JUnit 4), and its test JVM exited 70 with no engine | guava-testlib: no engine → 98,200 passed | `resolver/TestEngines` | `TestEnginesTest` |
| 17 | A Spock data-driven feature (a JUnit Platform `CONTAINER_AND_TEST`) was counted as a case beside its iterations; jk's `ResultAggregator` counted `TEST` nodes only. Now one that passed with cases under it is their container | spock-example: 45 → 40 cases, Gradle's 40 | `PH/CaseRun` | `CaseRunTest`, `TestRealProjects/spock-example` on the second quiet box |

Fixes 18 to 27 (branch `resolvefix`, worker S16, 2026-11-30, the Go jk on the quiet box; rows
re-run there through `TestRealProjects` with Maven 3.9.11, the one-minute load in each row; worker
S17's hoplite runs shared the box, the heavy lock not serializing them, ticket 16):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 18 | One package source serves a member's main, test and processor solves, and served a workspace coordinate (the member's own included) from the workspace in all three: guava's Error Prone, which depends on Guava, got no Guava jar (ticket 24). The processor graph now substitutes nothing (no member's version as a preference either) and resolves the published artifact, Maven's `annotationProcessorPaths` apart from the reactor; its rows are the processor path's alone, the edge cache kept per mode | guava: Error Prone `NoClassDefFoundError: Streams` → loads | `resolver/MavenPackageSource`, `ScopeSolves`, `LockfileAssembler`, `PubGrubResolver` | `LockOrchestratorWorkspaceSubstitutionTest` (two cases) |
| 19 | A POM that writes `<source>`/`<target>` and no `<release>` compiles against the build JDK's whole API under Maven; jk compiled every level with `--release`, which hides `sun.misc.Unsafe`, `sun.security.jca` and the JDK 9+ APIs guava calls behind runtime checks from its Java 8 code (and guava-tests' `sun.security.jca`, ticket 2). Now `[javac] source-target = true` (imported for such a POM; a JDK-activated profile's `maven.compiler.release`, commons-parent's, keeps `--release`): `-source N -target N` for the main and test compiles and javadoc, each `[multi-release]` entry still at its own `--release` | guava: `cannot find symbol Unsafe` → builds | `JavacLevel`, `JavacConfig`, `ManifestBuild`, `JkBuildRenderer`, `PomImporter`, `PluginFacts`, `PH/MemberActions`, `PH/Versions`, `PH/Shipping`, `JavadocTool` | `JavacLevelTest`, `JkBuildParserJavacTest`, `MavenImportRoundTripTest` |
| 20 | `jk test` with no selection ran the default suite with every class: a declared suite's tag claims were left out, its class claims not, so the integration suite the import declares for Failsafe (`IT*`, `*IT`, `*ITCase`) ran with the unit tests (ticket 17) | gson: 14 `ShrinkingIT`/`OSGiManifestIT` failures → not run, as `mvn test` | `PH/TestPick.launches` | `TestJavaDefaultSuiteLeavesClaimedClasses` |
| 21 | protobuf-maven-plugin's `test-compile` (test protos) was not imported, and the pack's plugin bridge refused a step that contributes test sources (ticket 18). `[protobuf] test-src` (`src = []` for test protos alone) runs a `protoc-test` step whose Java, under `generated-test-sources/protobuf` as Maven's (a POM's `-XepExcludedPaths` still matches), only the test compile reads; not planned when no tests are | gson's `proto`: test compile fails → 21/0/0, Maven's | `plugins/protobuf`, `PH/Plugins`, `PH/MemberActions`, `mvn/ProtobufPlugin` | `ProtoCompilerPlanTest`, `PluginsTest`, `PomProtobufImportTest` |
| 22 | `jk guard` on gson: the format-first pass's "still formatting after 577 ms" is the formatter's slow-file notice, which the pack counted as an unformatted file (ticket 19); the old jk printed it as a progress line. A warning now | gson guard: fails → (then 23) | `PH/FormatEvents` | `FormatEventsTest` |
| 23 | Behind it: the import shortener rewrote gson's `java.util.UUID.fromString(s)` to `UUID.fromString(s)` where its field `TypeAdapter<UUID> UUID` obscures the type, and the compile after it failed. A name the file declares as a variable keeps its qualified references | gson guard: `cannot find symbol` → pass | `plugins/formatter` `FqcnShortener` | `FqcnShortenerTest` |
| 24 | The member's jar carried `Manifest-Version` alone: `[java.manifest]` reached only the fat jar (ticket 25). The thin jar takes the attributes (keyed), with `Multi-Release` as before | commons-io: `Automatic-Module-Name` lost → in the jar | `PH/PackageActions`, `PH/PackWorkerMain.jar` | `TestJavaJarManifest` |
| 25 | jkd kept the pack manager it made for a root with no `jk.toml`, whose output root is under the home's `out/`; after `jk import` wrote one, builds still went there (ticket 22). The entry gets a new manager when its output root moves; the old one is shut down after the job holding it | every imported project's first builds | `internal/pipeline` (`workspace`, `retireManager`), `pack.Manager.OutputRoot` | `TestOutputRootFollowsTheManifest`, `TestJavaImportSourceTemplates` (now `target/` only) |
| 26 | Gradle's `test { forkEvery = n }` was not imported (ticket 27): the model query exports it (a `long` before Gradle 9, a `Property<Long>` since) as `[java.test] classes-per-jvm = n` | — | `jk-import-model.init.gradle`, `GradleModel`, `GradleModuleSettings` | `GradleModelImporterTest`, `TestJavaImportGradleBuild` (Gradle 9.7.1) |
| 27 | A member planned alone (`jk build -m guava`) left its `name.workspace = true` references as `workspace:` packages: the catalog was folded only when a sibling was passed | `jk build -m guava`: resolve fails → resolves | `WorkspaceMerge.applyToModuleCarrying` | `WorkspaceMergeTest` |

Fixes 28 to 32 (branch `testjdk`, worker S17, 2026-11-30, the Go jk only, the second quiet box, load 2–10;
the rows' reference cells re-run there too):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 28 | A member's tests run on a JDK of their line (the tests' level, at least 17, or the `jdk` table's), a second toolchain request of role `test` that jkd binds from its own request and downloads when absent; the plan names the JDK (`java:test-jdk`), offline the member's serves with a warning | commons-lang 85,478/9/15 on 17 (was 95,930 on 25), commons-io 6274/0/26 (was 29 skipped), hoplite on 17 | `protocol` `ToolchainRequest.role`, `internal/pipeline` binder, `PH/TestJdk` | `TestBinderBindsRoles`, `TestTestsRunOnTheirOwnLine`, `TestJdkTest` |
| 29 | A JDK download strips the archive's top directory (no JDK had installed through jkd: "archive has no bin/java") | every row above | `PH/JdkCatalogs` | `JdkCatalogsTest` |
| 30 | Levels 8 to 15 run their tests with `java.base` opened; the test JVM's environment view has the JDK map's field `m`, which kotest's `withEnvironment` writes | hoplite 242/25 → 263/4 (Gradle's) | `PH/TestJdk`, `test-runner` `RecordingEnv` | `TestTestsRunOnTheirOwnLine`, `EnvEditsTest` |
| 31 | A Gradle `Copy` of main's own compiled files into a source set output dir is `[java.resources] from-classes`, laid down after javac; other writers of output dirs are named | mockito-core 404/1825/58 → 2213/1/74 | `GradleOutputDirs`, the model script, `PackWorkerMain.copyClassResources` | `GradleOutputDirsTest`, `ClassResourcesTest` |
| 32 | Kotlin pins below 2.0 move to what Gradle resolves, at least 2.0.21; `jk import` passes `--no-scan` (mockito's Develocity published a build scan on every import) | — | `ImportedKotlin.raisePins`, `GradleModelQuery` | `ImportedKotlinTest` |

Fixes 33 to 35 (branch `runnerview`, worker S20, 2026-11-30, the Go jk on the quiet box, every
row's reference as the table says; `main@7acc78c1`'s pack as "before", A/B on the same box):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 33 | The runner discovered a suite's whole test root in one request, and the Vintage engine builds every runner its discovery finds before a test runs (a JUnit 3 `suite()` builds every `TestCase` it holds): guava-testlib's plan held 1.1 million `VintageTestDescriptor`s, `Description`s and `TestIdentifier`s and 450 MB of their names (a class histogram at one minute), and the JVM ran out of its own `-Xmx1536M` after 96,393 cases (ticket 33). Surefire's JUnit 4 provider builds one class at a time. Now the Vintage engine's tests are discovered and run one top-level class (with its nested classes) at a time, its plan let go after it ran; the other engines' tests in one request as before, as Surefire's Platform provider sends them; a class is asked of Vintage only when it or a supertype says JUnit 3 or 4 in its bytes; the listing JVM lists the same way. The listener's start times are removed as each test ends (kept for the whole run before) | guava-testlib: out of heap after 96,393 → 859,128/0/1; guava-tests: out of heap after 99,012 → 864,696/8/519 (a test JVM peaks at 2.0 GB resident at the 1.5 GiB heap) | `test-runner` `ClassByClass`, `LauncherPath`, `TestClassShape.mayBeJUnit4` | `TestJavaVintageClassByClass` (eight JUnit 3 suites of 40 MiB each in a 96 MiB heap; fails on `main`), `ClassByClassTest`, `TestClassShapeTest` |
| 34 | AssertJ's soft assertions append "at <first frame>" skipping the JDK's, `org.junit.`'s, Surefire's and IDE runners' frames; below JUnit's frames the first was `cc.jumpkick.testrunner.LauncherPath.runOneShot` (49 assertj-core cases, ticket 30). Every launcher execute now runs on one thread named `main` (as Surefire's) whose stack below the Platform is the JDK's alone: the call is a `LambdaMetafactory` class bound straight to `Launcher.execute`, a hidden class whose frame no stack trace shows. While a plan executes the thread's context loader is the application's (Spring Data proxies a non-public repository interface in it; the runner's loader failed two assertj-core-spring-boot cases on the way) | assertj-core: 49 failures → 0 | `test-runner` `TestThread` | `TestThreadTest`, `TestJavaRunnerOutOfTheTestsView` |
| 35 | The test JVM's class path held jk's runner jar (the plugin SDK and host classes in it) and every launcher and engine row `jk lock` adds: assertj's TestNG suite asserting `org.opentest4j` is absent found the TestNG engine's (ticket 31). The tests' class path is now what the build declared plus one boot class (`TestBoot`, as Surefire's booter): it starts the runner in a loader below the tests', with jk's runner jar and the rows only the added launcher and engines reach (`ClasspathResolver.testRunnerOnlyRows`: never a row the module's own declarations or a sibling reach; the Jupiter jk adds to a module that declares no test dependency stays the tests') | assertj-core-testng-with-junit4: 1 failure → 0 | `ClasspathResolver`, `PH/Resolutions`, `PH/CaseLaunches`, `PH/CaseRun`, `PH/TestBootFiles`, `test-runner` `boot/TestBoot` | `TestRunnerOnlyRowsTest`, `TestJavaRunnerOutOfTheTestsView` |

Fixes 36 to 38 (branch `testjar`, worker S26, 2026-11-30, the Go jk on the workstation, loads 3–8; Gradle's
own classpath and selection read from a copy of mockito with Develocity removed, `--no-scan`):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 36 | `testRunnerOnlyRows` moved every root `jk lock` adds below the tests with the runner, also one the module declares itself: mockito-junit-jupiter declares `junit-jupiter-engine`, and its `StrictnessTest` starts a launcher of its own (`LauncherFactory.create()`), which found no engine. A launcher or engine the module declares stays the tests' | mockito-junit-jupiter: 7 of 11 failures | `ClasspathResolver.testRunnerOnlyRows` | `TestRunnerOnlyRowsTest` (two cases), `TestJavaDeclaredEngineIsTheTests` |
| 37 | jk's root scan ran a static nested class an engine reports as a class of its own (only Vintage's were left out). Surefire's default `**/*$*` and Gradle's detection never do: Gradle ran `StrictnessTest` and the `@Nested` classes, never `StrictnessTest$StrictStubs` and the other examples its test launches and expects to fail. `MemberClasses` (was `VintageMemberClasses`) now leaves them out for every engine; `@Nested` classes sit under their outer class and run | mockito-junit-jupiter: 4 failures → 0, 42/0/5 as Gradle's 47 run, 5 skipped; assertj: 95 skips → 36 (Maven 44) | `test-runner` `MemberClasses` | `MemberClassesTest`, `TestJavaNestedClassesLeftOut` |
| 38 | Tests with a `module-info.java` of their own ran on the class path against their siblings' classes trees, where gson's descriptor (fix 13: `META-INF/versions/9/`) makes no module. Such a member's test action now reads the siblings' jars (as Maven's verify and Gradle give tests jars; other members keep the classes trees, so their edit-test loop pays no jar), and the test JVM puts the test classes and the modules they require, transitively, on `--module-path` with `--add-modules <it>`, the rest on the class path, no `--add-opens` | gson test-jpms: 6 failures → 1 (11/1/0; ticket 44) | `PH/TestModules`, `PH/CaseLaunches`, `PH/SiblingGraph.siblings(…, packaged, …)`, `PH/CaseRun` | `TestModulesTest`, `TestJavaTestModuleOnItsSiblingsJars` |
| 39 | Surefire's `<includes>`/`<excludes>` were rows (a `%regex[...]` not even an exclude) and a POM's own excludes, which replace Surefire's default `**/*$*`, did not make nested classes run; Gradle's test `include`, a test classpath holding the project's jar (`java-test-fixtures`) and `jar { exclude(...) }` were not read. Now `[java.test] include-classes` (Surefire's defaults where a POM declares only excludes), `exclude-classes` with `regex:` patterns over the binary name, `nested-classes`, `on-jar` (the tests read the member's jar) and `[java.jar] exclude` (globs over entry paths), each honoured by the pack (JK-FDN50, JK-JEMQR; branch `excludes`, worker S29) | guava 1,723,824/8/520 → 1,723,779/1/519 (Maven 1,723,780/0/519); mockito-core 2213/1/74 → 2213/0/74, exit 0 | `mvn/TestPlugins`, `gradle/GradleModuleSettings`, the model script, `ManifestBuildTable`, `ManifestJar`, `test/JUnitClassFilter`, `test/ForkSpec`, `testrunner/MemberClasses`, `PH/CaseLaunches`, `PH/PackageActions`, `PH/JarExcludes` | `PomTestPluginImportTest` (guava's POM), `GradleModelImporterTest`, `JUnitClassFilterTest`, `MemberClassesTest`, `JarExcludesTest`, `JkBuildParserProjectTest`, `TestJavaDeclaredTestClassSelection`, `TestJavaTestsReadTheJar` (both fail on main's pack) |
| 40 | The pack host solves each member on its own, and that solve served only the member's own coordinate from the workspace: guava-tests reaches the member guava through guava-testlib, while Truth, Caliper, Jimfs and Dagger's POMs ask for `com.google.guava:guava`, so a published `guava-33.4.8-jre.jar` sat on its test class path behind the member's classes, and `WriteReplaceOverridesTest` loaded `ImmutableMultisetGwtSerializationDependencies`, a class only that jar has. The siblings a member reaches over its workspace dependencies (main and test) now serve such edges in its main and test graphs, as Maven's reactor and Gradle's project substitution do (the processor path keeps the published tool's, fix 18); a lock written before, read frozen, drops those rows from the same classpaths (JK-W9QVV, branch `member-wins`, worker S33) | guava 1,723,779/1/519 → 1,723,780/0/519, Maven's exactly | `resolver/LockOrchestrator.withSiblingModules`, `PH/Resolutions` | `LockOrchestratorWorkspaceSubstitutionTest`, `ResolutionsTest`, `TestJavaSiblingServesTransitiveEdge` |

Fixes 41 and 42 (branch `importfacts`, worker S41, 2026-12-01, the Go jk on the workstation, one
run each, loads 2–6; Maven 3.9.11 on Temurin 17 for the reference lint, from a private repository):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 41 | `jk import` dropped maven-compiler-plugin's `<excludes>`, `<includes>` and `<testIncludes>` with a row (only `<testExcludes>` was imported, and the pack never read it): guava-gwt's POM keeps `ForceGuavaCompilationEntryPoint` (it needs gwt-user, a test dependency) out of its compile, jk compiled it. Now `[java.build] include-src` / `exclude-src` and `[java.test] include-src` / `exclude-src`, globs over a source's path under its root as Maven reads them; one function (`PH/JavaSources`) gives every reader of a root the same files: the main and test compiles, the Java a Kotlin/Groovy compile reads and the javadoc (the graph keeps a left-out file's syntactic facts, by its rule for files a passing compile read the directory of and left out). An excluded `module-info.java` the main compile keeps (gson's, which a later Maven step adds to the jar) stays compiled, as before | guava's guard: fails (`cannot find symbol class EntryPoint`) → passes; guava-gwt's build 44 s | `mvn/PomImporter`, `JkBuildRenderer`, `BuildBlock.SourceGlobs`, `ManifestBuildTable`, `PH/JavaSources`, `PH/MemberActions`, `PH/Shipping`, `PH/ShipOps`, `PH/Langs` | `PomTestPluginImportTest`, `PomLevelImportTest`, `JavaSourcesTest`, `TestJavaDeclaredSourceGlobs`, `TestJavaImportCompilerExcludes` (both fail on main) |
| 42 | An imported `[java.lint]` failed where Maven's own `checkstyle:check pmd:check spotbugs:check` pass on the same checkout: (a) a `<suppressionsLocation>` reached Checkstyle only as the `checkstyle.suppressions.file` property, which a rule set without a `SuppressionFilter` never reads, while maven-checkstyle-plugin adds the file to the checker itself (commons-text: all its suppressions ignored, 2,643 findings, the first `FileLength`); (b) one `sources` served every tool, so Checkstyle's `<includeTestSourceDirectory>` ran PMD over the tests too, which maven-pmd-plugin reads only with `<includeTests>` (commons-io: 213 PMD findings, every one in `src/test`). Now the step adds a suppression filter to a copy of the rule set, and the import writes each tool's own roots (`checkstyle-sources`, `pmd-sources`, `spotbugs-sources`) where they differ | commons-text and commons-io: build as imported (lint failed) → pass with their lint, every lint step succeeded | `lint/LintStep`, `lint/LintPlugin`, `jk-plugin.toml`, `mvn/LintPlugins` | `LintStepTest`, `LintPluginPlanTest`, `PomLintImportTest`, `TestJavaImportLintAsMaven` (fails on main) |

What Maven runs: none of the three Apache Commons projects binds Checkstyle, PMD or SpotBugs to a
phase in its effective POM (commons-text's lists only `apache-rat:check` at `validate`); each runs
them from its `<defaultGoal>` (`clean verify apache-rat:check japicmp:cmp checkstyle:check pmd:check
spotbugs:check javadoc:javadoc`). The import keeps a lint a module's own POM declares (the plugin's
`LintPlugins` rule), and jk's `build` runs it as a check; the reference's `-DskipTests package` does
not. So a row's build wall and peak count lint on jk's side only: not like with like. Maven's own
lint run on this checkout (`-DskipTests package checkstyle:check pmd:check spotbugs:check`, private
repository, Temurin 17): commons-text pass (0 Checkstyle violations) in 78 s, commons-io pass in 31 s
(warm repository), the reference green, so the failures were jk's. Which verb lint belongs in was
decided on 2026-12-03: `jk guard` (note 54), so the rows' build walls and peaks measured here,
with lint on jk's side, compare unlike things until the next run.

Fixes 43 to 46 (branch `import2`, worker S44, 2026-12-01, the Go jk on the workstation, single runs; `e2e/BENCH.md` "Branch `import2`"):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 43 | `jk import` read a Maven build as running on the JDK the pack host runs on (25): `<jdk>` profiles and `${java.version}` saw 25. It now reads it as the runtime the project names (`.sdkmanrc`, `.java-version`, `.tool-versions`), else the oldest LTS at or above every declared compiler level and enforcer `requireJavaVersion` (toolchain-compiled modules aside) and 17, says so first in the report, and lists the profiles that JDK, the OS or a property activated (JK-JADQ7, JK-REZ06) | assertj: 10 → 13 members (its `(,24)` groovy, kotlin, osgi modules, as Maven on 21); commons-io: Checkstyle 13.4.0 → 12.3.1 (Maven's on 17), builds as imported | `server/toolchain` `ImportJdk`, `EffectiveModel`, `ReactorModelResolver`, `PomImporter` | `PomImportJdkTest`, `TestJavaImportJdkProfiles` |
| 44 | A `<toolchains>` JDK became the member's `jdk`, which the pack reads as the tests' line; Surefire's `jdkToolchain` was not read. Surefire's `jdkToolchain` is now `[java.test] jdk` (a new key: the tests' line, soft, apart from the `jdk` table, which then speaks for the compile alone) (JK-7Q6WE) | guava: guava-tests on temurin-25 → temurin-17, the JDK the build is read as (Surefire's `${java.specification.version}`) | `TestPlugins.jdkToolchain`, `PH/TestJdk`, `BuildBlock.testJdk`, `ManifestBuildTable` | `PomImportJdkTest`, `TestJdkTest` |
| 45 | maven-jar-plugin's `<excludes>` (its configuration and `default-jar` execution) are `[java.jar] exclude` (JK-FH06R) | guava-gwt's jar: 36 → 33 entries, `ForceGuavaCompilation*` and `DummyJavadocClass*` out as in Maven's | `PluginFacts.jarExcludes` | `PomPackagingImportTest`, `TestJavaImportCompilerExcludes` |
| 46 | A Gradle source set's Java `include`/`exclude` patterns (`main`, `test`) are `[java.build]` / `[java.test]` `include-src` / `exclude-src` (JK-FH06R) | none of the scoreboard's Gradle rows declares one; a fixture's excluded file no longer fails the build | `jk-import-model.init.gradle`, `GradleModel.SourceSet`, `GradleModuleSettings.sourceGlobs` | `GradleModelImporterTest`, `TestJavaImportGradleBuild` |

assertj after fix 43, against Maven on temurin-21 in the same run: 20,480 passed, 24 failed, 45
skipped against 20,498 / 0 / 46. Equal module by module except `assertj-core` (17,341 cases against
17,343: its tests run on 17, Maven's on 21; its 24 failures are JK-MRAHG's race, the two
`Convert_Junit*_Assertions_To_Assertj_Test` classes writing one temp file across split JVMs) and
`assertj-core-osgi` (Maven's Surefire skips it, its tests run under bnd-testing at
`integration-test`; jk runs its 7 on the class path, 6 pass). The graph answer is exact but no
longer complete: 291 calls in the Groovy module's three files are matched by name (ticket 56).

Fix 47 (branch `together`, worker S48, 2026-12-01, the workstation, single runs; `e2e/BENCH.md` "Branch `together`"):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 47 | A split suite's test JVMs share the member's working directory, and assertj-core's two converter test classes write one file under `target/` (`ShellScriptInvoker`): they raced whenever two JVMs ran them at once (Maven's one fork never splits). A suite that ran over two or more JVMs at once with failed classes (at most five; not after a hang or classes never run) runs them once more in one JVM, alone, in the same step; a class that passes is reported passed (attempt 2, `passedOnRerun`), named in an info diagnostic `java:test-run-apart`, counted on the success line and in the record, and kept apart in later splits until its class files change; one that fails again is reported once. `[java.test] rerun-apart = false` turns it off; `[test] workers` pins the suite's JVMs | assertj: test 20452/27/42 and rerun 20398/81/42 on main's pack → 20479/0/42 on every run (three clean homes, each with its rerun), the race hit 3 of 3 first runs; later runs about 4 s slower (the two classes after the others) | `PH/SplitRerun`, `PH/CaseSpool`, `PH/CaseRun`, `PH/CaseLaunches`, `TestJvm`, `internal/journal`, `internal/tui` | `SplitRerunTest`, `CaseSpoolTest`, `TestJavaSplitRaceRunsApart`, `TestJavaSplitRaceSaidAndCounted`, `TestLaterAttemptPassIsARerun`, `TestTestTailCountsRerunContainers` |

## Branch `gowall` (2026-11-30): the Go rows against the go command

Tickets JK-4X356, JK-WW689, JK-YH35Y, JK-7G5MD, JK-2MH5A. Where the time went and what changed
(`internal/gopack/BENCH.md` has the go command's own decomposition):

| fix | what | where | test |
|---|---|---|---|
| 6 | One `go test -json` per module over `./...` (or the selected packages), not one per package: each process loaded and hashed the dependency graph again and started its own compiles with every CPU (helm: 47 compiles and 24 go processes at its peak). `jk test` plans no `go build` first; a compile error in the test step exits 1 | `internal/gopack/plan.go`, `internal/pipeline/events.go` | `TestPlanVerbs`, `TestOutcomeExitCodes` |
| 7 | `go build ./...` writes the host's executables (`-o <dir>/`): it linked every main package and threw them away, then the link actions linked them again | `internal/gopack/plan.go` | `TestPlanActions`, `TestContract` |
| 8 | `go vet ./...` no longer runs beside the build (two go processes compiling the same packages): it is `jk check`'s, and `jk build`'s after the build with `[go] vet = true` | `internal/gopack/plan.go` | `TestPlanActions` |
| 9 | The exact pass reads build constraints first: only the platforms files are for (cobra: windows alone), cgo sources through cgo's output in the host pass, tag groups with this platform's cgo (go-sqlite3: 49 type errors from tagged tests checked with cgo off), other platforms and tags from source (no compile for them), a file no configuration of the toolchain builds never built | `internal/gopack/gograph/passplan.go`, `member.go` | `TestPlanPasses`, `TestMemberCgo` |
| 10 | A usages answer counts only the packages that can use the target's; a file the pack answers with an exact fragment holding no fact (`_example/`) counts as one no build compiles | `internal/graph/query`, `internal/graphsvc/nobuild.go` | `TestUsagesCompletenessPerPackage`, `TestNoFactsFileIsNoBuild` |
| 11 | The exact pass the refresh after a build starts yields to the workspace's builds (it compiled beside `jk test`: two `cc1` of the sqlite amalgamation at go-sqlite3's peak) | `internal/graphsvc/yield.go`, `internal/front` | `TestBackgroundPassYieldsToJobs` |

Measured on the workstation (Ryzen 9 7900X, 24 CPUs, 30 GiB) beside other workers (one-minute load in
brackets), a fresh home per run: `main` once, the branch twice, `go build ./...` and `go test
./...` beside them; peaks are the process tree's.

| | `jk build -S`: main / branch | `go build ./...` | `jk test`: main / branch | `go test ./...` | test peak: main / branch / go |
|---|---|---|---|---|---|
| cobra | 3.7 s / 3.2, 2.9 s | 2.5 s | 2.4 s / 1.7, 1.7 s (16 / 9, 13) | 1.5 s (10) | 1.1 / 0.4, 0.3 / 0.4 GiB |
| go-sqlite3 | 23.5 s / 22.6, 22.3 s | 22.4 s | 36.4 s / 34.4, 34.3 s (11 / 7, 8) | 42.1 s (7) | 0.9 / 0.5, 0.5 / 0.4 GiB |
| sentry-go | 7.8 s / 5.2, 5.0 s | 4.6 s | 6.3 s / 2.8, 2.8 s (4 / 4, 6) | 2.7 s (11) | 2.0 / 0.5, 0.5 / 0.6 GiB |
| caddy | 24.8 s / 17.1, 17.4 s | 15.4 s | 19.3 s / 10.6, 10.6 s (7 / 5, 9) | 10.1 s (13) | 8.0 / 8.9, 9.0 / 7.6 GiB |
| helm | 35.5 s / 20.4, 20.8 s | 19.6 s | 38.3 s / 32.3, 31.7 s (28 / 10, 9) | 28.6 s (17) | 11.3 / 9.7, 9.8 / 8.5 GiB |

Graph answers (the usages question after `jk test`): main exact and complete on cobra, caddy and
helm only after 3–10 asks (10–48 s), never on go-sqlite3 (23 of 25 sites ambiguous) or sentry-go
(mixed after two minutes); the branch exact and complete on all five after 2–3 asks (5–10 s). The
first ask after `jk test` is no longer exact on caddy and helm, where it was while the exact pass
ran beside the test: the pass now waits for the test and starts when it ends. Asked 3 s after
`jk build -S` (no test between), cobra's first answer is exact and complete (main: mixed); asked
the instant the build ends it is syntactic on both (the refresh after the build has not started).

Left: `jk build -S` 0.4–1.7 s over `go build ./...` (jkd's plan lists `-deps -test`, which
fetches the test-only modules on a cold module cache, and jkd's start); helm's test wall and peak
(ticket 12); caddy's and helm's peaks move with how many links overlap (14–16 here).

## Branch `gofirst` (2026-11-30): helm's test gap, the first answer, the build's listing

Tickets JK-1QMM2, JK-T2J6X, JK-YHZRV (and the flakes JK-WYP0Q, JK-PKE6F). Measured on the workstation
(24 CPUs; this worker's group capped at 10 GiB) beside other workers, a fresh home and build cache
per run, helm's module cache warm and shared (the rows below the table: empty), one-minute load in
brackets; walls and peaks of the process tree as the table's (`treepeak`, 100 ms).

| fix | what | where | test |
|---|---|---|---|
| 12 | The build that writes the executables is `GOBIN=<dir> go install ./...`. `go build -o <dir>/ ./...` (fix 7) builds only the main packages and what they import: a package no main imports was never compiled, so a broken one passed `jk build` (exit 0 where `go build ./...` exits 1), and `jk test` compiled helm's 258 such actions itself, 2.4–3.2 s of its 11% over `go test` | `internal/gopack/plan.go` | `TestContract` (a broken unimported package fails the build), `TestPlanActions` |
| 13 | A question asked as a passing build or test ends waits for the exact pass over what that build compiled (up to `BuildWait`, 20 s, estimate or not, unless the pass is expected to take longer) and says so ("waited 1.9 s for the type-checked pass over what the last build compiled"); before, it looked for 250 ms (no earlier pass to estimate from) and answered syntactically | `internal/graphsvc` (`Answer`, `JobFinished(dir, passed)`), `internal/front` | `TestAnswerAfterABuildWaitsForThePass` |
| 14 | A plan that runs no test and no vet lists with `go list -deps`, not `-deps -test`: a cold module cache no longer fetches the modules only tests import (helm: 169 → 163, the same as `go build ./...`) | `internal/gopack/plan.go`, `golist`, `listcache.go` | `TestPlanListsTestsOnlyWhenItTests`, `TestPlanBuildNeedsNoTestOnlyModule`, `TestListCache` |

**helm's test step, attributed** (each row three runs; `jk build -S` then `jk test --continue`
against `go build ./...` then `go test -json ./...`):

| | test wall | test peak |
|---|---|---|
| `go test` | 28.7, 28.7, 29.0 s (7–15) | 8.9, 8.5, 8.6 GiB |
| `go test` with `GOCACHEPROG=jk-gocacheprog`, no jkd | 29.8, 29.5, 29.4 s (14–24) | 8.2, 7.4, 8.6 GiB |
| jk, main | 31.9, 38.1, 31.7 s; 32.1, 32.0, 32.1 s (11–18) | 10.2, 8.0, 9.7; 9.1, 9.7, 10.3 GiB |
| jk, main, no cache program | 31.1, 32.8, 31.1 s (11–20) | 7.9, 8.0, 8.0 GiB |
| jk, main, the graph's pass let land between build and test (7.3 s) | 26.6, 26.6, 26.7 s (10–20) | 12.4, 12.2, 12.4 GiB |
| jk, branch | 30.2, 30.5†, 30.3 s (11–16) | 8.8, 8.1, 7.7 GiB |
| jk, branch, no cache program | 29.9, 29.9, 29.3 s (11–16) | 9.6, 9.0, 9.1 GiB |
| `go test`, beside the branch's runs | 29.4, 28.7, 28.6 s (7–18) | 9.7, 9.4, 9.2 GiB |

Where main's 3.2 s went: the cache program 0.8 s (puts of the test variants' compiles through the
pipe), the 258 actions the build left uncompiled 2.4 s (the cache program's counters: the test
step's misses 1,877 against 1,620 after `go build ./...`, puts 4,123 against 3,352). Not jkd: its
own overhead outside the `go test` process is ~40 ms (the step's duration is the job's), the test
report is parsed in one read at the end (8,871 lines), the child's environment is the go
command's own plus the keyed values and `GOCACHEPROG`, nice 0, every CPU, no cgroup of its own
(score-only here). The pass after a build no longer runs beside the test (it yields; no `go list`
of it was seen during the step). Left: 1.6 s (5.7%): ~0.4 s the cache program and ~1.2 s not
attributed (the `go test` process itself runs that much longer under jkd, its environment and
attributes as above; ticket 34). The peak
is no longer above `go test`'s: it moves with how many links overlap (11–15 here). † one run of
the three exited 4 (a failing helm test; its log was not kept); the reference passed each time.

**`jk build -S` against `go build ./...`** (helm, three runs; cold build cache): main 17.7–18.7
s, branch 19.2, 19.5, 19.5 s (no cache program: 17.4, 17.6, 17.8 s), `go build ./...` 17.0, 17.0,
17.1 s (11–17). **A loss against main** of ~1.5 s: the build now compiles every package (as `go
build ./...` does), and the cache program's cold puts (4,153 puts, 909 MB through base64 on a pipe,
hashed again) cost ~1.8 s of it. With an empty module cache (the proxy, two runs): `go build
./...` 20.2, 19.7 s (163 modules fetched), main 21.2, 21.0 s (169), branch 21.8, 21.9 s (163)
(10–19).

**The first answer** (`jk code usages Configuration.Init`, asked the instant the command ends,
then every 0.5 s): after `jk test`, main syntactic, syntactic, mixed, exact on the 4th ask (2.3
s); the branch exact on the first, which waited 1.9 s. After `jk build -S` alone, main syntactic
on 9 asks, exact at 7.3 s; the branch exact on the first, which waited 5.0 s (the pass compiles the
test variants for their export data: 4.3 s).

**The five Go rows through `TestRealProjects`** (the table above; one run each, a fresh module
cache through the proxy, load 3–16), jk against the go command: `jk build -S` cobra 3.0 / 2.5 s,
go-sqlite3 22.7 / 22.0 s, sentry-go 5.0 / 4.5 s, caddy 17.5 / 15.8 s, helm 22.0 / 19.9 s (`gowall`:
2.9–3.2, 22.3–22.6, 5.0–5.2, 17.1–17.4, 20.4–20.8 s; the build now compiles what `-o <dir>/`
skipped); `jk test` 1.9 / 1.5 s, 36.0 / 34.1 s, 3.4 / 2.7 s, 10.9 / 10.1 s, 30.9 / 29.0 s (helm's
peak 7.7 against 9.7 GiB); every first answer after `jk test` exact and complete, after a wait of
0.5–7.1 s (sentry-go's 18 modules the longest), where `gowall` needed 2–3 asks (5–10 s).

**Flakes.** `internal/proc` `TestNextDaemonReapsADeadDaemonsGroups` did not fail here in 115 runs
under a CPU burner (load 15–24); read: the dead daemon's child lingers as a zombie under load until
the user's service manager reaps it, and a reap between `ProcessAlive`'s signal probe and its read
of `/proc/<pid>/stat` read as alive, so `killLeftGroup` asked `running()`, found nothing, and
skipped the group ("reaped 0 groups; grandchild alive"): now a process with no stat that no longer
answers is gone (`TestProcessAliveWhenReapedBetweenProbes`); 50 runs under load pass. The same
runs showed another: `TestTwoDaemonsRacingForTheLastRoomGrantItOnce` left its losing racer running
into the round's directory removal (a test fault; it now waits for it). The three e2e tests of
JK-PKE6F passed 3 times each beside a 24-thread burner (load 26) and beside a 4 GiB memory hog
(not reproduced; see the tickets).

## Branch `testwall` (2026-12-01): guava's test step, assertj's

Tickets JK-0ZGFY, JK-9S1PZ, JK-6X2VP; measured on the second quiet box (`e2e/BENCH.md`, "Branch
`testwall`"; `docs/design/leases.md` section 14).

| fix | what | where | test |
|---|---|---|---|
| 48 | A test action's results reached jkd only after its last JVM ended, and jkd read, journaled and sent them then (guava: 864,000 cases, 44 s, paced by the `-O jsonl` client, then 8 s of settling). A class that passed or skipped every case goes to the action's live report as it ends; jkd follows every action's `jk:jsonl` file reports while it runs | `internal/pack` (`runWorker`, `reportTail`), `PH/CaseSpool.java`, `PH/CaseLaunches.java` | `TestWorkerFileReportIsReadWhileItRuns`, `TestWorkerRunAgainLeavesOutWhatItReported`, `CaseSpoolTest` |
| 49 | A suite with no recorded walls was split by its `src/test/java` sources only: guava-tests (600 classes in `extra-src`) ran in one JVM for 497 s, six cores idle. The Java sources under every test root and `extra-src` count now | `PH/CaseLaunches.testSources` | `TestSourcesTest` |
| 50 | A split's list of classes discovered every JUnit 3/4 class (every `suite()` run once more: 66 s of guava-tests) and named the classes a `suite()` built tests from (guava's `@Ignore`d `*Tester`, run on their own: 1,032 extra skipped cases). The list is the root's own class files that say JUnit 3 or 4, loaded once | `plugins/test-runner` `VintageNames`, `LauncherPath.runListOnly` | `VintageNamesTest`, `TestJavaVintageSplitRunsWhatOneJvmRuns` |
| 51 | Two suites split at once held every JVM's heap together (guava: three JVMs of its own `-Xmx1536M`, 6.1 GiB, Maven's one fork at a time 4.5): a split suite's JVMs past its first start once the other suites' JVMs end | `PH/TestJvmGate.java`, `CaseRun.runSplit` | `TestJvmGateTest` |
| 52 | Classes kept together (JK-PAVYR) ran after the split's other JVMs, alone (about 4 s of assertj's wall where it splits); now in one JVM of their own beside them, apart only if they still race | `PH/SplitRerun.java` | `SplitRerunTest`, `TestJavaSplitRaceRunsApart`, `TestJavaSplitRaceSaidAndCounted` |

guava's test: 582.9 → 405.0 s (Maven 472.7 s), peak 3,570 → 4,490 MiB (Maven 4,616), 1723780/0/519
as before and as Maven's. assertj's test is unchanged (53.9 / 54.8 s first run, 27.6 / 29.2 s
again, before / after; Maven 58.8 s; the Java-only jk 49.9 s, red): its critical path is
assertj-core's test compile (14–20 s apart, 31–34 s among the 13 members' work on 7 cores; the
Kotlin compile is not the cause) and its one test JVM (tickets 68, 69).

## Branch `gorows` (2026-12-01): the Go rows against the go command, cold and second run

Ticket JK-GHKWG; measured on the second quiet box (`e2e/BENCH.md`, "Branch `gorows`", with the
timelines and the before/after table; `internal/gopack/BENCH.md`, the cache program's A/B). The
rendered table above stays main's run.

| fix | what | where | test |
|---|---|---|---|
| 53 | The harness ran the Go jk with `GOWORK=off` (the e2e default) and `go` with the project's `go.work`: sentry-go's 18 modules each on its own module graph against one workspace. The jk arm finds the `go.work` as `go` does. Opt-in second-run steps for the Go rows, both arms alike (`JK_E2E_SCOREBOARD_SECOND=1`): a no-op build, the tests twice more, one body edit then the tests | `e2e/scoreboard_test.go` | the steps' results (`build2`, `test2`, `test3`, `edit-test`) |
| 54 | The Go pack ran every go command through `GOCACHEPROG` into jk's CAS: helm's cold build +0.3–0.5 s, its test step +0.9–1.2 s, go's own replay 1.12 → 1.32 s, and the build's peak 1,682–1,778 against 1,223–1,264 MiB (queued puts pushed compiles the link does not wait for into its window). The go command keeps its own cache by default; `JK_GO_CACHEPROG=1` routes it through the CAS | `internal/gopack/pack.go`, `cmd/jkd/packs.go` | `TestCacheOfferMakesGOCACHEPROG` |
| 55 | `go list -json` computed every field, `Stale` included (it hashes every package's inputs): now `-json=<the fields the pack reads>`, helm 324 → 250 ms | `internal/gopack/golist` | `TestListFieldsReadAsAll` |
| 56 | The go list answer was dropped by any moved file or directory: a body edit, or a suite's scratch files (helm's second `jk test` listed again, 0.4 s). Now only a Go file's head (to its imports, and its embed lines) and a directory's source names count | `internal/gopack/listcache.go` | `TestListCache` |
| 57 | The test step never replayed (`cacheable: false`): every `jk test` was a whole `go test` plus jk. A passed step replays without go while the tree by content, the job's environment (not the shell's bookkeeping) and the flags hold; `-count` never replays. A suite that writes into its tree replays from its third run (helm) | `internal/gopack/plan.go` | `TestTestStepReplays`, `TestTinyBuild`, `TestTinyTest` |
| 58 | The test step's replay could answer a pass the go command would run again: a shell variable a test read (`COLUMNS`, `SSH_AUTH_SOCK`: left out of the key), a file read through a symbolic link in the tree whose destination changed (the link keyed by its target's name), `GOFLAGS=-count=1` (go never caches; jk replayed). A run is now kept only when go's own test cache answered every package of it (`test/collect` says `uncacheable` otherwise, a new neutral field jkd honours), under a key holding more than go's check reads: every variable but `PWD`, every entry of the member's module root (where go checks) by stat and content, a link by what it leads to. A replay without go starts at the third unchanged run (the second is go's `(cached)`). Files outside the module are checked by neither, as before (the go command does not check them: `computeTestInputsID`) | `internal/gopack/plan.go`, `internal/gopack/pack.go`, `internal/pack/exec.go`, `protocol/pack.go` | `TestGoTestReplayAgreesWithGo` (fails on fix 57's code: `COLUMNS`, the link, `GOFLAGS`), `TestNotAnsweredByGo`, `TestDigest` (`internal/treekey`), `TestTestFlagsCacheable`, `TestCollectUncacheableIsNotStored` |

After (two runs, jk / go): no-op build 0.01 s everywhere against 0.03–0.05 (libraries) and 1.5 s
(caddy) and 3.7 s (helm, whose `go build ./...` links again every time); the tests again over an
unchanged tree 0.01–0.02 against 0.06 (cobra, go-sqlite3), helm's third run 0.08 against 0.75;
cold builds and tests within noise but helm's build in one run of two (+1.1 s) and caddy's build
(+0.5, +2.7 s at uneven load); helm's build peak 1,291–1,307 against 1,248–1,266 MiB. After fix 58 (the workstation, loads 8–16, two
runs): cobra's test again 0.074–0.081 against 0.059–0.071 (go's own replay, kept), a third time
0.014–0.016 against 0.064; helm's third 0.075–0.120 against 0.67–0.73, its second 1.6–3.3 against
0.66–0.76 (ticket 77).

## Tickets to file

1. **Java: the test heap ladder learns nothing and starts at 384 MiB.** commons-text's suite runs out of the planned 384 MiB (its `TextStringBuilderTest.testOutOfMemoryError` exhausts the heap on purpose), runs again at 768 MiB, runs out, and passes at 1.5 GiB: three whole runs, 70–95 s against Maven's 28 s and the Java-only jk's 17.7 s (whose test JVMs start at `-Xmx1856m`). commons-collections climbs once (384 → 768 MiB): 128–148 s against the Java-only jk's 68 s. A second run in the same home climbs again. Remember the heap a suite needed (as `rememberWalls` does its walls), or start nearer the Java-only jk's. `PH/CaseRun.climb`, `TestJvms`; beside the `jvmtree` branch's work. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-text$'`.
2. (the rest fixed on branch `resolvefix`, fix 19: Maven compiles a `<source>`/`<target>` POM against the build JDK) (fixed on branch `importfix`, see fixes 6 to 11) **Java 8 targets: the import raises `release 8` to `java = 17`.** commons-io's tests use `FileSystems.newFileSystem(path, null)`, ambiguous from Java 13: the test compile fails (both jks); Maven compiles at 8. With `java = 8` set back by hand the Go jk builds it (11 s), so the floor is the import's, not javac's. Keep the declared release when the JDK can compile it (`--release 8`), or say in the report which sources fail at 17. `server/toolchain` `PomImporter.javaLevel` (`JavaRelease.FLOOR`): a product decision. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-io$'`.
3. ~~**Java: a test that never ends hangs `jk test`.**~~ Fixed (fix 12, branch `testrun`): the cause was the import's lost JVM per class; a silent test JVM is now cut at `[test] idle-timeout` with the test named and its stack.
4. (fixed on branch `importfix`, see fixes 6 to 11) **Maven source templates are not imported.** gson's `GsonBuildConfig` (templating-maven-plugin, `src/main/java-templates`) and jackson-core's `PackageVersion` (a `.java.in` filled by maven-replacer-plugin) are never generated: the main compile fails, on both jks. The report says only 'templating-maven-plugin not imported'. Map the common case (a template directory with `${project.version}`-style properties) to a generated source root. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/gson$|TestRealProjects/jackson-core$'`.
5. (fixed on branch `importfix`, see fixes 6 to 11) **An aggregator POM without a jk.toml inside a workspace is read as a Maven shadow.** assertj: `assertj-tests/pom.xml` aggregates the integration tests and the import writes no `jk.toml` for it; the resolve of its children asks jk's model, which takes a directory with a `pom.xml` and no `jk.toml` as a shadowed Maven module and reads `assertj-tests/target/jk/shadow/jk.toml`, which the pack never renders: 'jk.toml not found'. `shared/core` `ManifestPaths.manifestIn` under the pack (no `ShadowSource` installed). Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/assertj$'`.
6. ~~**Multi-release jars: guava is not built, with exit 0.**~~ Fixed (fixes 13–16, branch `testrun`); what still stops guava is 2 (guava-tests' test compile at `--release 17`) and 24.
7. **A member's test classes as a dependency (a blocked jk-examples row: ports/netty).** guava-gwt's `guava-testlib-tests = { workspace = true, name = "guava-testlib" }` (a `test-jar`), mockito's `extensions-tests` compiling against mockito-core's `TestBase`. The jk-examples row 'test dependencies on a member's tests' (`docs/parity-audit.md`); another worker's. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/mockito$'`.
8. (fixed on branch `testjdk`: `copyMockMethodDispatcher` is `[java.resources] from-classes`, fix 31) **Gradle import: build logic that generates resources is lost.** mockito-core's own tasks write the inline mock maker's dispatcher as a `.raw` resource (`build/generated/resources/inline`); without it 1,835 of mockito's tests fail 'Could not initialize plugin: MockMaker' and 46 'no working agent attachment'. Out of an importer's reach; the report should name the custom tasks it could not carry. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/mockito$'`.
9. (fixed on branch `importfix`, see fixes 6 to 11) **Gradle import: Kotlin raised to 2.4.10 beside the project's 1.9.25 pins.** hoplite: 'Kotlin 1.9.25 is below JumpKick's minimum; wrote kotlin = "2.4.10"', but the members keep `kotlin-stdlib = "1.9.25"` and `kotlin-reflect = "1.9.25"` as exact pins. The resolve of hoplite-aws-kotlin then fails (the AWS SDK needs stdlib ≥ 2.0.10, which Gradle's conflict resolution takes), and kotlinc 2.4.10 compiles hoplite-core's 99 files, then exits 70 without a diagnostic (the Java-only jk's kotlinc too; the pins as its cause is unverified). Raise or drop the stdlib pins with the compiler; give kotlinc's exit 70 its log. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/hoplite$'`.
10. (fixed on branch `importfix`, see fixes 6 to 11) **Spring Boot: the pack never finds the main class itself.** spring-petclinic declares no main; the Java-only jk packs its Boot jar by scanning the compiled classes for the unique main (`PlannerPlugin.resolvedMain`, `MainClassScanner.scanUnique`); the pack hands the packager only `[java.application] main` (`PH/Planner.mainClass`), and the build fails 'no main class for the Boot jar; set [application] main' (the message names jk's flat table, not `[java.application]`). With the main declared it builds and tests as Maven does. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/spring-petclinic$'`.
11. (fixed on branch `quarkus`, note 55; green in branch `board2`'s run on `60b6e0ed`: build, 2/0/0, exact graph answer, guard) **Quarkus (a known row).** quarkus-getting-started: 'not built: the [quarkus] battery is not supported by the Java pack yet', as `docs/parity-audit.md` says. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/quarkus-getting-started$'`.
12. (fixed on branch `gofirst`, fix 12: 5.7% and no peak over it left) **Go: helm's test step 3–4 s and 1.2 GiB over `go test ./...`** (after branch `gowall`, which
    took caddy and helm from 1.9× and 1.3× `go test`'s wall to 1.05× and 1.1×). Two runs each,
    load 9–17; the peak is links (13–14 against 12). Unread: what `jk-gocacheprog` adds to a test
    step whose compiles hit (its cold overhead is 3–12%, `internal/gopack/BENCH.md`), and jkd's
    own share. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 JK_E2E_SCOREBOARD_REF=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/helm$'`.
13. (fixed on branch `gofirst`, fix 13) **Go graph: the first answer asked the instant `jk build` ends is syntactic** (branch
    `gowall` made every Go row's answer exact and complete; on main too). The question arrives
    before the refresh after the build (`afterJob`) has started the exact pass; 3 s later it is
    exact. A question could wait for that refresh when a build of the workspace has just ended.
14. **Groovy: a Spock project's usages are inferred only.** spock-example: `Publisher.send` answers 3 sites, all inferred, 'not complete' (Groovy's dynamic calls are inferred, `docs/parity.md`); the case counts differed from Gradle's (45 against 40): fix 17. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/spock-example$'`. **Fixed on branch `graph3`** (JK-3NRXM): `def pub = new Publisher()` is a field written once from a constructor call, so `pub.send(...)` binds; 3 of 3 bound, exact and complete (0.02 s, 1 ask, the second quiet box); a call left dynamic is named ("N calls are dynamic Groovy (resolved at run time)"). The Java-only jk lists the 3 as inferred, not complete: the same rule (both judged by `sbGraphVerdict`), the calls bound here.
15. **commons-lang: the test step 196–235 s against Maven's 166 s.** No heap climb; `FastDateParser_TimeZoneStrategyTest` takes 83 s against Maven's 34 s: the pack's test JVM sees more locales (S1's finding: more cases). Both fail the same 9 `FastDatePrinterTimeZonesTest` cases on this machine's JDK 17 (America/Edmonton, MDT against MST): not jk's. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-lang$'`.
16. **Measurement: the heavy lock does not serialize workers on the quiet box.** Another worker's `flock /var/tmp/jkd-heavy.lock` held a lock on a different mount (device 00:57) than this one's (00:5a): their runs and these ran at once (loads to 51 after 03:55 UTC). Rows measured then say so by their load. 
17. (fixed on branch `resolvefix`, fix 20) **gson: `*IT` classes run in the default suite.** The import declares `[java.test.suites.integration] classes = ["IT*", "*IT", "*ITCase"]`, yet `jk test` ran `ShrinkingIT` and `OSGiManifestIT` (14 failures needing `verify`'s ProGuard, R8 and bnd output). Reproduce: `-run 'TestRealProjects/gson$'`.
18. (fixed on branch `resolvefix`, fix 21) **Maven import: protobuf-maven-plugin `test-compile` (test protos) not imported.** gson's `proto` member: 'package com.google.gson.protobuf.generated does not exist' in its test compile.
19. (fixed on branch `resolvefix`, fixes 22 and 23) **`jk guard` on gson: 'not formatted: still formatting after 577 ms'.** Unread.
20. (fixed on branch `testjdk`: levels 8 to 15 run their tests with `java.base` opened, on the JDK of their line; kotest writes the environment view's `m`, fix 30) **Gradle toolchain below 17: tests that rely on JDK 11's reflection.** hoplite's 22 `withEnvironment` cases need `--add-opens java.base/java.util=ALL-UNNAMED`; the import now says so in a row but writes no `jvm-args` (which packages a suite opens cannot be read from the build).
21. (fixed on branch `testjdk` for a plain `Copy` of main's own classes: the model exports each source set's output dirs with their writers; `createTestResources` is named as not carried, fix 31) **mockito: resources from Gradle tasks.** `copyMockMethodDispatcher` and `createTestResources` fill `build/generated/resources/...` that main's and test's source sets add with `output.dir(...)`; the import names the tasks only as generic 'not translated' rows. Saying which source set needs them needs the Gradle model query to export source-set output dirs (`GradleModel.SourceSet`); not done (S12 skipped item 6).
22. (fixed on branch `resolvefix`, fix 25) **jkd: the first builds after `jk import` write under the home's `out/`, not `<root>/target`.** The pipeline's manager keeps the output root it chose while the directory had no `jk.toml` (`internal/pipeline` `newManager`, `workspace.OutputDir`); `TestJavaImportSourceTemplates` looks in both.
23. (partly, branch `testjdk`, fix 32: a Gradle import raises the pins to what Gradle resolves, at least 2.0.21; hoplite-aws-kotlin still does not resolve: hoplite-core's exact pins, kotlinx-coroutines-core 1.6.4 and kotlin-stdlib 2.0.21, bind its closure while its AWS SDK's smithy client needs newer; Gradle resolves per consumer) **Kotlin below the floor: a library that needs a newer stdlib than 2.0.21.** The import raises pins below 2.0 to 2.0.21, not to what the closure needs (hoplite-aws-kotlin, outside the scored modules, was not built: its AWS SDK needs ≥ 2.0.10, which 2.0.21 meets; a library that needs 2.2 would conflict); a solve-based raise (`PinRaise`) is not wired in the pack.
24. (fixed on branch `resolvefix`, fix 18) **Error Prone on its own project: the processor path lacks the member's coordinates.** guava compiles with `-Xplugin:ErrorProne` and `error_prone_core` as a processor dependency; Error Prone depends on `com.google.guava:guava`, which the lock serves from the workspace (the member itself, `LockOrchestrator.workspaceModules`), so the processor closure holds no guava jar and javac crashes `NoClassDefFoundError: com/google/common/collect/Streams`. Maven resolves the processor path apart from the reactor. A processor-scope edge onto the member's own coordinates should come from the repository. Reproduce: guava's row as imported (`TestRealProjects/guava`).
25. (fixed on branch `resolvefix`, fix 24) **The pack's jar drops `[java.manifest]`.** commons-io's imported `[java.manifest]` (`Automatic-Module-Name`, `Implementation-*`, `Specification-*`) is in its `jk.toml`; the jar the pack writes carries `Manifest-Version` alone (`PH/PackWorkerMain.jar` passes no attributes; only the fat jar takes them). Silently weaker for every library with a module name. Reproduce: build commons-io, `unzip -p target/commons-io-2.22.0.jar META-INF/MANIFEST.MF`.
26. (fixed on branch `testjdk`: the tests run on a JDK 17 jkd downloads; 6274/0/26 as Maven's, fix 28) **commons-io at `java = 8`: 6272/0/29 against Maven's 6274/0/26.** The pack runs the tests on its own JDK 25 (the member's level is below it); Maven ran them on JDK 17. Which two cases skip is unread (assumptions on the JDK, as in 15). Worker S11's area (the test JDK; branch `testparity` now runs a member's tests on its bound JDK, not re-run).
27. (fixed on branch `resolvefix`, fix 26) **Gradle's `forkEvery` is not imported.** `[java.test] classes-per-jvm` maps Surefire's `reuseForks = false`; Gradle's `test { forkEvery = 1 }` is the same thing and the Gradle import does not read it (unverified whether its model query exposes it).
28. **gson's JPMS suite on the module path.** `test-jpms` holds `src/test/java/module-info.java`
    (`opens ... to junit`); Surefire runs such a suite on the module path. jk runs its 12 cases on
    the classpath: 6 pass, 6 fail (`ModuleTest`, `ExportedPackagesTest`,
    `ReflectionInaccessibleTest` assert module boundaries). Maven's own `mvn test` cannot run it
    either here (`Module com.google.gson not found`: the reactor hands no gson jar before
    `package`). Launch a test module's suite with `--module-path` and `--add-opens` from its
    descriptor. Reproduce: `-run 'TestRealProjects/gson$'`.
29. **gson's `EnumWithObfuscatedTest` needs ProGuard over the test classes** (gson's
    `process-test-classes` runs proguard-maven-plugin with `testcases-proguard.conf`); not imported,
    and the import report should say so. One case more skipped than Maven's in the `gson` member
    (20 against 19) is unread (an assumption on the JDK, as in 26).
30. (fixed on branch `runnerview`, fix 34) **AssertJ's own soft-assertion tests read jk's runner frame.** 49 `assertj-core` failures
    (`SoftAssertionsTest`, `BDDSoftAssertionsTest`, `AssertionErrorCreator_*`): AssertJ appends
    "at <first frame>" skipping `org.junit.`, `org.apache.maven.surefire`, IDE runners and its own
    `org.assertj` (where these test classes live); in jk the frame below JUnit is
    `cc.jumpkick.testrunner.LauncherPath.runOneShot`. Only a suite in AssertJ's package sees it
    (a user's soft assertion still names the user's test line). Run the launcher so no jk frame sits
    below JUnit's (a hidden-frame entry point), or accept and say so. Reproduce:
    `-run 'TestRealProjects/assertj$'`.
31. (fixed on branch `runnerview`, fix 35) **A TestNG suite that asserts opentest4j is absent.** assertj's `TestNG_with_JUnit4_Test
    should_not_have_opentest4j_in_the_classpath`: Surefire's TestNG provider puts no JUnit Platform
    on the classpath; jk's runner (the Platform launcher) brings opentest4j. The test JVM's runner
    jars could load in a loader of their own.
32. (partly, branch `runnerview`: the 51 skips more are static nested `@Disabled` example classes jk's root scan runs as classes; Surefire's run lists 8 of their 59 cases) **assertj-core counts.** jk 17346/0/80 (17,426 cases) against Maven's 17343 run, 29 skipped:
    32 passed more, unread (Surefire's summary is by display name here: assertj sets a display name generator).
33. (fixed on branch `runnerview`, fix 33: the cause was the whole root's Vintage plan held at once; what stops the row now is 37) **guava's test JVMs run out of heap in jk's runner.** guava-testlib (96,393 cases passed) and
    guava-tests (99,012) exit 70, `OutOfMemoryError: Java heap space` in the launcher's listener
    chain, at the `-Xmx1536M` Surefire's argLine sets; Maven runs 859,117 and 865,182 cases in
    JVMs of that size. What the runner (or the pack's recording) keeps per case, or the heap the
    pack gives such a suite (the heap ladder's owner). Reproduce: `-run 'TestRealProjects/guava$'`
    (about 20 minutes with the reference).
34. **Go: helm's `jk test` 1.2 s over `go test` not attributed** (branch `gofirst`). Without the
    cache program the step is 29.3–29.9 s against `go test`'s 28.6–29.4 s; jkd's own work outside
    the `go test` process is ~40 ms and the child's environment, priority, CPUs and cgroup match.
    Next: a `go test -json` started by hand in the environment jkd gives it, then jkd's goroutines
    and I/O during the step (the job's event path, the CAS), and whether a 1 s gap holds on caddy.
35. **Go: the cache program's cold puts cost ~1.8 s of helm's cold `jk build -S`** (19.2–19.5 s,
    17.4–17.8 s without it, `go build ./...` 17.0 s): 4,153 puts, 909 MB base64 on one pipe, each
    body hashed again before the CAS takes it, one put at a time. Candidates: hash and write off
    the read loop, or take the go command's OutputID (the SHA-256 it already computed) for bodies
    from the child jkd started.
36. **e2e under a full run: `TestTwoJavaWorkspacesShareWorkers`, `TestJavaFreshFactsKotlin`,
    `TestHousekeepingVerbs`** (JK-PKE6F) passed 3 times each beside a CPU burner (load 26) and
    beside a 4 GiB hog in a 10 GiB group, so the cause is not known yet. Read:
    `TestTwoJavaWorkspacesShareWorkers` asserts one worker, but a worker's slots come from the
    host's free memory when it starts (`internal/pack/sizing.go` `offerFor`), so under memory
    pressure a build may need a second worker without any failure to share;
    `TestJavaFreshFactsKotlin` asks at most 10 times a second apart while "jkd is compiling".
    Branch `runnerview` (the quiet box, load 8–12): `TestMCPMergedToolsOnJava` (its guard and deny
    lanes exit 1 without naming their sites) and `TestJavaForceCompilesEverything` failed once each
    in a full `./e2e ./packs/java/...` run and pass alone, on this branch's pack and on `main`'s.
37. (not seen in branch `board2`'s run on `60b6e0ed`: jkd at most 180 MiB resident over guava's whole 589 s test step, the step green) **jkd: about 6–8 KB resident per test case; guava's 1.7 million cases kill it.** With the test
    JVMs flat (fix 33), jkd itself grew to 7.5 GiB on guava's two members and was killed by
    the quiet box's 10 GiB memory cgroup (`oom-kill ... task=jkd ... anon-rss:10126440kB`),
    the job ending "jkd exited before it answered"; guava-tests alone (865k cases) took it to
    6.7 GiB, and the next start on that home could not answer its hello within the deadline (the
    journal of that run). Maven holds a module's counts. What jkd keeps per case (events, the
    journal's details transcript, the run's results in memory) should be bounded or streamed. Go
    side (not this branch's). Reproduce: `-run 'TestRealProjects/guava$'`, or `jk test -m
    guava-tests -X` on an imported guava.
38. (fixed on branch `excludes`, fix 39: guava-tests' 7 of 8 failures and the 41 cases more gone; `WriteReplaceOverridesTest` was ticket 50, fixed) **Maven import: Surefire `<includes>`/`<excludes>` are not carried.** guava's POM excludes
    `%regex[.*PackageSanityTests.*.class]`, `%regex[.*Tester.class]` and `%regex[.*[$]\d+.class]`
    (and includes nested classes, which Surefire's default excludes); jk runs those classes: 7 of
    guava-tests' 8 failures and 41 cases more, and likely guava-testlib's 12. Map them to the
    default suite's class claims (`[java.test]` includes/excludes).
39. (still a loss in branch `board2`'s run on `60b6e0ed`: 588.8 s against Maven's 474.2 s, both green, the tree peak 3.6 against 4.4 GiB) **guava's test wall: 879 s against Maven's 509 s.** The test JVMs no longer run out of heap,
    but the run is 1.7 times Maven's (guava-tests alone 630 s). Unread: the runner's per-case
    work (events, the recording), the pack host's and jkd's handling of 1.7 million cases (37),
    or the class-by-class discovery (fix 33; one discovery per top-level class, as Surefire's).
40. **gson's JPMS suite needs gson's jar, not its classes** (ticket 28; **fixed on branch `testjar`**,
    fix 38, but for ticket 44). A test module (`test-classes/module-info.class`, here
    `com.google.gson.jpms_test`) runs on the module path with `--add-modules <it>` and the
    modules it requires found among the tests' class path (`ModuleFinder` over it), the rest left
    on the class path, and without `--add-opens` (its `ReflectionInaccessibleTest` asserts
    reflection is refused where the descriptor does not open). But jk's gson classes tree keeps its
    `module-info.class` under `META-INF/versions/9/` (fix 13), which the module system reads only
    in a jar: an exploded directory without a root descriptor is no module. So the test action of
    a member with a test descriptor must take its siblings' jars (`<prefix>java:jar` output `jar`)
    in place of their classes, the planner side of 41. `PH/CaseRun.argfile`, `PH/CaseLaunches`.
41. (fixed on branch `excludes`, fix 39) **mockito-core tests its jar** (JK-JEMQR; branch `testjar` read Gradle's classpath: ticket 48).
    `InlineDelegateByteBuddyMockMakerTest.testMockDispatcherIsRelocated` asserts
    `inject/MockMethodDispatcher.class` is absent, which is true of the jar only (`jar {
    exclude(...) }`; the class is copied as `inject-MockMethodDispatcher.raw` by
    `copyMockMethodDispatcher`). Gradle hands mockito-core's own tests its jar (the project's
    `java-test-fixtures` makes the test runtime depend on the project itself, resolved as the jar;
    unverified by a Gradle run here). The Gradle model query should report a test runtime
    classpath holding the project's own jar, the import write it (a `[java.test]` key), and the
    test action read the member's jar output in place of its classes.
42. **assertj: the sampled test peak 2.9–3.0 GiB against 2.1–2.5 GiB on `main`** (not reproduced on
    the workstation, ticket 43; branch
    `runnerview`, six runs on the quiet box). All of it is `assertj-core-tests`' test JVM, which
    after `StandardRepresentation_array_format_Test`'s two 1 GiB arrays stays at 2.1 GiB resident
    until it ends where on `main` it gave the memory back within a second; the allocation (JFR,
    3.36 GB on both) and the isolated high-water (+5–10 %) are the same. Unread: what keeps G1 from
    uncommitting there (the tests now run on a thread of their own; the plan's context loader;
    the runner's classes in a loader of their own). Measure with `-Xlog:gc*` on both packs.
43. **assertj's sampled peak (JK-QY4HQ) does not reproduce on the workstation.** Fresh homes, alternating
    the pre-`runnerview` pack and main's (three rounds each, loads 3–7): 2.82, 3.23, 2.86 GiB
    before against 3.09, 2.82, 2.95 after; both peaks are the pack host (1.1–1.7 GB) plus
    assertj-core-tests' busiest JVM (1.25–1.45 GB), and that JVM gives the 1 GiB arrays back within
    half a second on both (1,413 → 405 MB). The launch line's heap flags are the same on both packs
    (`-Xms`, `-Xmx2048m`, `-XX:SoftMaxHeapSize`). Unread: the quiet box's 7-CPU cgroup (G1's
    threads and region sizing), where S20 saw the JVM keep 2.1 GiB to its end; measure there with
    `-Xlog:gc*` on both packs before changing a flag.
44. **gson's `testGsonModule` asserts Maven's layout and the module version.** It wants gson's jar
    at `gson/target/gson-*.jar` (jkd keeps it at `target/gson/gson-2.13.2.jar`), then a descriptor
    version: jk's module compile passes no `--module-version` (Maven's compiler plugin and Gradle
    pass the project's version); the jar's `module-info.class` has none. The version is a Java
    pack change (the compile's key); the path is jkd's output layout.
45. **gson's 469 skipped guava-testlib testers.** `CollectionAddAllTester` and its kind run as
    classes of their own and report "test runners must not instantiate and run this directly"
    (`@Ignore`): 489 skipped against Maven's 19, the same on main's pack (since `runnerview`'s
    class-by-class Vintage discovery, unverified: S17's row had 20). A suite's members found by
    the per-class discovery should not run outside their suite.
46. (fixed on branch `together`, fix 47: classes that fail in the split run again apart, once, and are kept apart once they pass so) **A rerun splits a suite over JVMs that share the working directory** (assertj-core, warm
    home): the walls remembered split assertj-core over 6 JVMs and its two converter test classes
    raced on one temp file in `target/` (65 failures; Maven's one fork never splits). Honour the
    project's fork count (Surefire `forkCount`, Gradle `maxParallelForks`) or keep a split from
    classes that write the same file.
47. **A rerun on a warm home waits 600 s for a 7.1 GiB lease and fails** (assertj-core-tests:
    "needs 7.1 GiB (6.7 GiB free of the 8.0 GiB worker budget)") where the first run's JVMs peaked
    at 1.4 GB: the remembered need is out of proportion (leases, S24/S25).
48. (fixed on branch `excludes`, fix 39: `on-jar` from the test source set's runtime classpath, `[java.jar] exclude`; mockito-junit-jupiter still reads mockito-core's classes, not its jar, ticket 51) **mockito-core tests its jar (JK-JEMQR).** Gradle's own test classpath for mockito-core
    (printed by an init script) holds `build/libs/mockito-core-*.jar` and the test-fixtures jar,
    and no `build/classes/java/main`; mockito-junit-jupiter's holds mockito-core's jar. Needed:
    the Gradle import reading that classpath into a `[java.test]` key (the member's tests read its
    jar), Gradle's `jar { exclude(...) }` imported as jar excludes the jar action honours, and the
    test action reading the member's own jar.
49. **mockito's `OsgiTest`** needs bnd-built OSGi bundles (mockito-core's `bundle {}` manifest,
    two extra source sets packaged as bundles) and `-DtestRuntimeBundles` from a Gradle
    `CommandLineArgumentProvider`: no OSGi support in the pack (a battery to file).
50. (fixed on branch `member-wins`, fix 40: the published jar came from Truth, Caliper, Jimfs and Dagger's
    edges onto `com.google.guava:guava`, which a member's own solve did not give the sibling; guava
    1,723,780/0/519) **guava-tests' `WriteReplaceOverridesTest` sees an older Guava.** It scans every class its
    loader can see; jk's test class path for guava-tests holds an external `guava-3x.x-jre.jar`
    beside the workspace's guava (both 32.1.3 and 33.4.8 were in the run's store, each with
    `ImmutableMultisetGwtSerializationDependencies`, the class it names), where Maven's reactor
    guava wins mediation. Which declaration brings it (truth 1.4.5, caliper) is unread. Maven
    passes it (branch `excludes`, S29's run).
51. **mockito's sibling modules read mockito-core's classes, Gradle hands them its jar.** The
    `on-jar` of branch `excludes` covers a member's own tests; a sibling's test classpath (Gradle:
    mockito-core's jar for mockito-junit-jupiter) is still the classes tree. Not measured.
52. (fixed on main; branch `board2`'s run on `60b6e0ed`: commons-lang 85478/9/15, only the 9 time-zone cases Maven fails too) **Tests run on a daemon thread** (JK-GETMB; branch `board`'s run, commons-lang): the test runner's
    `TestThread` starts the tests' thread with `setDaemon(true)`, so a thread a test makes with
    `new Thread()` is a daemon; `BasicThreadFactoryTest.testNewThreadNoDaemonFlag` fails ("A
    daemon thread ==> expected: <false> but was: <true>", BasicThreadFactoryTest.java:253), which
    Maven and the Java-only jk pass. The tests' thread should be a non-daemon (the JVM's exit is
    the runner's `System.exit`).
53. (fixed on branch `importfacts`, fix 41: guava's guard passes) **A POM's `maven-compiler-plugin` `<excludes>` are not imported** (JK-XZP48; guava-gwt:
    `**/ForceGuavaCompilation*`, `**/DummyJavadocClass*`): `jk guard`, which builds every member,
    fails compiling guava-gwt's `ForceGuavaCompilationEntryPoint.java:19` ("cannot find symbol
    class EntryPoint, package com.google.gwt.core.client": gwt-user is a test dependency). Near
    ticket 38 (Surefire's excludes).
54. (decided 2026-12-03, JK-42FVY; branch `lint-guard`) **Which verb runs an imported lint**
    (JK-179XN): the Apache Commons projects run Checkstyle, PMD and SpotBugs from their
    `<defaultGoal>`, never at `package`; jk's `build` ran an imported `[java.lint]` as a check, so
    its build did work the reference's `package` does not (commons-collections' build peak 1.2
    against 0.9 GiB, "lint included"). The owner's decision: a verb does what its name says, so
    `[java.lint]` (imported or written by hand) runs under `jk guard` and `jk test -g`, not `jk
    build` or `jk test`; `run-on = "build"` in the table puts it back in every build, and `jk
    import` says once where it runs. The rows in this file were measured with lint in jk's build
    and test steps; they change at the next run, which this branch did not make. The findings
    themselves match Maven's (fix 42).
55. **Quarkus carried** (JK-B7BT6, branch `quarkus`): quarkus-getting-started (Quarkus 4.0.1, Java
    21) imports, builds and tests from a fresh home on the Go jk: build 28.4–29.3 s and 780–926 MiB
    peak (Maven's `package` 35.6 s, 685 MiB: a memory loss), test 2/0/0 in 3.9–4.0 s and 806–882
    MiB (Maven 5.2 s, 911 MiB), graph answer exact, guard green (the workstation, load 3–5, two
    runs, the second on the branch's tip `a171e5f2`). jk's Quarkus plugin runs
    as the old jk ran it: the extensions' deployment closure pinned in the member's lock,
    `quarkus-augment` after the compile, the fast-jar tree at `target/quarkus-app/`, the
    serialized test model for `@QuarkusTest` in one test JVM. The Java-only jk 0.60.0 fails this
    project ("deployment closure failed": it forks the plugin's Java 25 classes on the project's
    JDK 21), so its column stays a failure. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1
    JK_E2E_SCOREBOARD_REF=1 go test -tags bench ./e2e -count=1 -timeout 0 -v -run
    'TestRealProjects/quarkus-getting-started$'`. On the second quiet box (branch `board2`'s run on
    `60b6e0ed`, the table above) the Java-only jk 0.60.0 builds and tests it too (29.5 s, 2/0/0).
56. **Groovy calls to an overloaded Java method are matched by name** (branch `import2`): assertj's
    `assertj-core-groovy` (a member since fix 43) holds 291 calls to `Assertions.assertThat`, all
    graded ambiguous, so the answer that was exact and complete is no longer complete. Statically
    typed Groovy (`@CompileStatic`) or the Groovy compile's resolved call targets could bind them.
    **Fixed on branch `graph3`** (JK-9MPQK): they are 3 calls `assertThat(actual)` on `def actual =
    '''…'''` (97 one-argument overloads each); a local stored once from a string literal is a
    `String`, and the overload whose parameter is exactly `String` is the one Groovy dispatches to:
    8,408 sites, all bound, exact and complete (3.2 s, 1 ask; jkd 168 MiB). `e2e/BENCH.md`, "Branch
    `graph3`".
57. **Surefire's `<skipTests>` runs nothing under Maven, everything under jk** (branch `import2`):
    `assertj-core-osgi`'s tests run in an OSGi framework under bnd-testing at `integration-test`;
    jk runs them on the class path (6 pass). A suite the default `jk test` leaves out, or a key for
    it, would match `mvn test`.
58. **The tests' JDK of a Maven build without a toolchain** (branch `import2`): Maven runs them on
    the JDK it runs on (the JDK the import now reads the build as, 21 for assertj); jk on their own
    line (17 for assertj-core's level 8): 2 of assertj-core's cases differ. Whether the import
    should write `[java.test] jdk` = that JDK for every member is the owner's call.
59. **maven-source-plugin's `<excludes>` are not imported** (branch `import2`): guava-gwt's
    sources jar still holds `ForceGuavaCompilation*` and `DummyJavadocClass*` (3 entries), which
    Maven's leaves out.
60. **Graph: compiler-excluded files keep a member's answer "mixed" forever** (branch `board2`'s
    run, guava): `jk code usages ImmutableList.of` stayed mixed for 24 asks over 124 s, "2 files of
    member guava-gwt changed since its last build or did not compile (first:
    guava-gwt/src/com/google/common/DummyJavadocClass.java)", the two files guava's POM keeps out of
    the compile (fix 41), asked after a green `build -S` and test (guard, after it, green too). A file the member's source
    globs leave out should count as one no build compiles, not as one that failed or changed.
    **Fixed on branch `graph3`** (JK-GJY04): guava-gwt's main root holds only those two files, so
    its compile (jkd's background one: guava-gwt is outside the scoreboard's `-m`) had no input and
    no report covered that root, which the left-out rule needs. The pack now names each root's
    declared excludes in `member/read` (`sourceFilters`) and the graph counts such a file as one no
    build compiles from that alone: guava exact and complete after 4 asks, 23 s (jkd 350 MiB).
61. **Quarkus: the build 1.6× Maven's wall and 1.45× its peak** (branch `board2`'s run): `jk build
    -S` 38.8 s and 691 MiB against `mvn package`'s 24.2 s and 476 MiB (load 2); at the peak the
    pack host 294 MiB, `QuarkusAugmentMain` 284 MiB and the plugin JVM that forked it 57 MiB. The
    Java-only jk took 29.5 s. Where the 14.6 s go (augmentation's own time against the pack's
    resolve of the deployment closure) is unread; the trace and events are in the kept results.
    **Read and fixed in part** (branch `stepcost`, `e2e/BENCH.md`): 24-28 s of the build was the
    lock's two Quarkus closures (17.7-18.0 and 5.2-5.7 s), whose resolver fetched again, one
    request at a time, the parents and BOMs already in the store (450 of the deployment closure's
    518 files); every run also met Maven Central's rate limit on that machine. The closures now
    read the store's mirrors (3.2-3.5 and 0.7-1.3 s), the lint and Quarkus plugins run in the pack
    host (no `PluginMain` beside the tool) and Quarkus's forks run on the serial collector and C1
    (augmentation 2.2 s and 209 MiB, was 2.8 s and 284-292): build 15.4-20.4 s against Maven's
    17.6-22.6 and the old jk's 27.1 (+8.3 import), peak 525 against Maven's 472 (host 261 beside
    the augmentation 209: still a loss).
62. **Imported lint: three tool JVMs at once, each under a plugin JVM** (branch `board2`'s run):
    commons-io's `build -S` peaks at 1,451 MiB (Maven's `package` 844) with PMD 324, Checkstyle 277
    and SpotBugs 276 MiB running together, each forked by its own `PluginMain -Xmx512m` (55–57
    MiB), beside the pack host (349); commons-lang's at 1,825 (Checkstyle 510, SpotBugs 370, javadoc
    365, host 410). Running the lint tools in the plugin JVM, or one at a time on a small box,
    would cut the build peak; which phase lint belongs in is ticket 54 (since decided: `jk guard`).
    **Fixed in part** (branch `stepcost`, `e2e/BENCH.md`): the plugin worker JVMs are gone (the
    lint plugin runs in the pack host), the tools collect serially, and the host settles its heap
    before they start; a lint step's processes are leased by what they held. Build peaks on
    the quiet box, before → after: commons-io 1,381-1,452 → 1,008-1,018 (Maven 823-941: still a
    loss, three tools at once where `package` runs none), commons-lang 1,627-1,709 → 1,350-1,369
    (Maven 1,538-1,711), commons-text 1,143-1,153 → 764-797 (Maven 688-735: a loss),
    commons-collections 977-1,031 → 673-687 (Maven 802-834); walls level within the network's
    noise.
63. **Groovy: a call on a bound call's result stays a name** (branch `graph3`): `assertThat(actual)
    .isEqualTo(...)` binds `assertThat`, but `isEqualTo` is an `invokedynamic` on `Object`; the
    decided call's declared return type would type its receiver statically (inferred over the
    overrides a subclass may add, never bound).
64. **Groovy: a field typed from its one write sees only its own compile** (branch `graph3`): a
    setter call or dynamic write of the property from another member's code is not seen; a field
    so written from outside (rare: spock-example's specs are written nowhere else) would be bound
    to the wrong class. **Fixed on branch `exactness`** (JK-6HKDA): only a `final` field typed from
    its one write is exact; any other field (a property, `private` or not: dynamic Groovy writes
    it by name from any compile) is a lead, the call inferred and counted in the "dynamic Groovy"
    line. spock-example's `Publisher.send` is now **not complete: 3 calls are dynamic Groovy,
    listed as inferred** (was exact and complete, 3 bound; the Java-only jk says not complete too);
    assertj unchanged (8,408 bound, complete). Cross-member evidence (every compile's facts
    checked for writes) would bind them again: not done.

65. **The test compile is in jk's test cell and in Maven's build cell** (branch `testwall`):
    Maven's `-DskipTests package` compiles the tests and skips running them; `jk build -S` compiles
    and packages only, so jk's test step pays the test compile (guava-tests' 36 s with Error Prone,
    assertj-core's 31–34 s) that Maven's paid in its build. `-S` should stay what it says (agents'
    and users' fast path); the scoreboard should print the test compile apart in jk's test cell (or
    run Maven's build with `-Dmaven.test.skip=true` where no module reads another's test jar), so
    neither cell silently carries the other's work.
66. **The tests' JDK from Surefire's `jdkToolchain` `${java.specification.version}`** (branch
    `testwall`): Maven reads it as the JDK it runs on (21 in the scoreboard), the import as its own
    evaluation JDK (17): guava-tests' JVM 497 s on 17, 461 s on 21. Which JDK the import should
    write is the owner's call (ticket 58's question for a toolchain build).
67. **JUnit 3 and 4 classes through JUnit 4's own runner** (branch `testwall`): guava-tests' JVM
    461 s on JDK 21 against Surefire's 382 s; JFR puts 18% of its samples in discovery, two thirds of
    that the Platform's and the Vintage engine's descriptors and plans (the rest the suites' own
    `suite()`), 7% in jk's listener. Running such classes as Surefire's JUnit 4 provider does, with
    Vintage's unique ids rebuilt exactly (siblings' duplicate `[n]` suffixes, dynamic tests, ignored
    classes), would leave only `suite()`.
68. **assertj: the long chain under CPU contention** (branch `testwall`): assertj-core's test
    compile is 14–20 s alone and 31–34 s while the other 12 members compile and test in the first
    20 s on 7 cores, though they all end by 27 s and the chain runs to 54 s. The scheduler orders by
    static weights; with measured walls it could hold off-chain work while the chain's step is
    CPU-bound.
69. **assertj-core in two pull JVMs is no faster than in one** (branch `testwall`, tried and not
    kept): 3,496 classes of 2.8 ms of cases each; two JVMs took 20 s each (the cases' time doubled:
    per-class launcher round trips and each JVM's own JIT). Running small classes several to a
    `RUN` would make a split pay.
70. **Fields nothing reads in the runner's finish events** (branch `testwall`): `testEngine`,
    `testClass` and `testMethod` are written for every finished and skipped case (the unique id
    parsed for them) and the pack host reads only the id, the display name, the type, the status,
    the duration and the throwable; JSON parsing is most of the host's reader CPU on guava (not on
    the step's critical path, 0.2–0.4 of a core).

71. **The Go build lists before the go command loads the same module** (branch `gorows`): a cold
    `jk build -S` runs `go list -deps` (0.2–0.3 s on helm beyond the downloads) and then `go install`
    loads the module again; with jkd's start and the install writing the executable, helm's cold
    build was +1.1 s in one run of two. A plan whose key does not need the listing (the tree by
    content, as the test step's) or a listing made lazily, only for a narrowed selection, other
    targets or `jk run`.
72. **A body edit then `jk test` only ties `go test`** (branch `gorows`): one `go test ./...` reruns
    what changed and asks the go command's cache for the rest (helm 23.4 / 23.2 s). Replay per
    package: keep each package's passed result under its own closure's key, run `go test` over the
    packages whose key moved, replay the others.
73. **jkd's own 60–100 MiB is in every Go peak** (branch `gorows`): cobra's test 457–475 against
    368–437 MiB, helm's 4,232–4,246 against 3,956–3,993 (jkd 95–101 MiB at the peak, its graph and
    journal). What it holds during a Go test step, and what can wait.
74. **caddy's test wall is its failing integration tests' timeouts** (branch `gorows`): the same
    step on the same tree took 6.7 to 16.8 s on both sides; the row compares nothing until those
    tests are left out of both arms (as spring-petclinic's Testcontainers suites are).
75. **The cache program's cost before a remote cache relies on it** (branch `gorows`): with
    `JK_GO_CACHEPROG=1` every put's body goes base64 over one pipe under the go command's write
    lock; moving the program's own hashing off its reading goroutine changed nothing measurable.
    Measure what a remote cache must add (batching gets, serving from the native cache first)
    before Dojo turns it on.
76. ~~**The Go test replay does not key files outside the tree**~~ (branch `gorows`; settled in
    the same branch, fix 58): the premise was wrong. The go command's test cache checks the
    variables a test read and the files it opened or stat-ed **inside the package's module root**
    only (`cmd/go/internal/test`, `computeTestInputsID`: "Do not recheck files outside the module,
    GOPATH, or GOROOT root"); a test reading `$HOME/.something` is answered `(cached)` by go after
    that file changed, and by jk the same (`TestGoTestReplayAgreesWithGo`). What jk did miss is
    fixed in 58. Left: a test that opens a file under `.git` or jk's `target/` (in the module, left
    out of jk's tree key); the test log itself (`-test.testlogfile`) is reachable only through go's
    internal cache layout or `GODEBUG=gocachetest=1`, which go hashes into every test's key.
77. **helm's second `jk test` 1.6–3.3 s against `go test`'s 0.66–0.76** (branch `gorows`, after
    fix 58, the workstation at load 12–16): jk's plan takes 44 ms; the rest is the go command answering
    39 packages `(cached)` inside the step. The branch's run before fix 58 had it at 1.1–1.2
    against 1.1 on the second quiet box. Trace the step quietly (`JK_E2E_SCOREBOARD_TRACE=1`) beside a
    bare `go test -json ./...` in the same environment.
78. **`TestPlanCacheNoHostAfterIdleOut` races under `-race`** (main's code, seen in branch
    `gorows`'s `checks.sh` at load 18): the test sets the package variable `racyWindow`
    (`internal/pack/plancache_test.go:70`) while a background settle from an earlier test reads
    it (`files.go:80`, `settlePass`). Passed alone. Make the window an atomic, or wait for the
    background settles before a test changes it.
79. **Maven Central's rate limit was read as product time** (branch `mirrors`): every run on the
    fleet's shared address met HTTP 429, and the lock's wall moved 6-154 s on one tree. Each Go jk
    step now records its registry traffic (`network` in the step's result: requests, 429s,
    requests not sent while a host cooled down, time waited) and the log says which registries
    refused it; Maven and the Gradle wrapper ask Google's mirror of Central (a private
    `settings.xml` given with `-s`, an init script in the private Gradle home;
    `JK_E2E_SCOREBOARD_REF_MIRROR=0` turns it off); the Java-only jk keeps its own behaviour.
80. **A renamed output replayed as nothing** (branch `snapnames`, JK-316MQ): an action's key did not
    cover its outputs' paths, so a plan naming an output differently (the jar of a release build
    against the snapshot's) was a cache hit that laid nothing down under the new name. jkd now keys
    each output's path, base, kind and store (`TestOutputPathsAreKeyed`); every action key moved
    once, so the first scoreboard run after it is cold. The Go jk now names jars
    `<version>-SNAPSHOT` outside a release, as the Java-only jk does: rows that compare jar names
    across the tools see the same names.
