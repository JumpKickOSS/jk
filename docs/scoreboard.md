# Real projects on the Go jk: the scoreboard

Ticket JK-C6CFR (the release gate for 0.70.0): commons-lang, the jk-examples scenarios (other
workers: `docs/parity-audit.md`) and "other projects" must build on the Go jk. This page is the
other projects, run from a fresh home each, against the project's own tool and the Java-only jk
0.60.0. Branch `scoreboard` (worker S9), 2026-11-29/30.

## How it runs

`e2e/scoreboard_test.go`, opt-in, one subtest per project (selectable by name), results as JSON:

```
JK_E2E_SCOREBOARD=<work dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v \
    -run 'TestRealProjects/(commons-text|cobra)$'      # or 'TestRealProjects$' for all
JK_E2E_SCOREBOARD_REF=1      # also the project's own tool (JK_E2E_MAVEN=<a Maven home>, else mvn on PATH)
JK_E2E_SCOREBOARD_OLD=1      # also the Java-only jk 0.60.0, from packs/java/build-home.sh's pinned release
JK_E2E_SCOREBOARD_JK=0       # leave the Go jk out
JK_E2E_JDKS=<dir>            # where the reference tools' JDKs are (default ~/.jdks)
JK_E2E_SCOREBOARD=<work dir> go test ./e2e -run 'TestRealProjectsTable$' -v   # this page's table
```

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

Machine: `bocaminipc-1` (a podman box on the Mini PC: 7 CPUs by cgroup over 20 visible, about 20
GiB; i7-12700H, P- and E-cores), the reference JDKs Temurin 17.0.21 and 25.0.5. Other workers ran
on the same box; each step's one-minute load is in its JSON and stated where it was high. **Every
cell is one run**: a timing comparison of one run is no evidence; the walls say where to look.

## The table

Go jk cells: import, `build -S`, `test --continue` (passed/failed/skipped, then the reference's), the usages answer, `jk guard`. Walls and peaks are the test step's: Go jk / reference / Java-only jk, the one-minute load in brackets; † marks a failing step (it did a different amount of work). Results: `<work>/results/<project>.json` (every step's exit, wall, peak, what held the peak, counts, first error).

| project | shape | import | build | test: passed/failed/skipped (reference) | graph answer | guard | test wall: jk / reference / Java-only jk (load) | test peak: jk / reference / Java-only jk |
|---|---|---|---|---|---|---|---|---|
| commons-lang | Maven, one module, 96k test cases | pass (report: 32 items, 23 not mapped) | pass | **fails**: test testCalendarTimezoneRespected(java.util.TimeZone) [115] sun.util.calendar.ZoneInfo[id="America/Edmonton",offset=... 95930/9/15 (maven fails 85475/9/17) | mixed: 12 sites, 12 verified, **not complete** | pass (none declared) | 196.1 s† / 166.5 s† / — (2 / 2 / —) | 2.0 GiB† / 2.1 GiB† / — |
| commons-text | Maven, one module | pass (report: 28 items, 20 not mapped) | pass | pass 1832/0/6 (maven pass 1833/0/5) | exact: 96 sites, 96 verified, complete | pass (none declared) | 70.4 s / 28.2 s / 17.7 s (1 / 2 / 1) | 2.3 GiB / 3.1 GiB / 2.9 GiB |
| commons-io | Maven, one module | pass (report: 30 items, 23 not mapped) | pass | **fails**: hung in `TailerTest.testLongFile`, test JVM killed after 16 min (S13's hang ticket) 682/0/0 (maven pass 6274/0/26) | exact: 57 sites, 57 verified, complete | pass (none declared) | 959.6 s† / 328.0 s / 3.7 s† (2 / 1 / 5) | 0.6 GiB† / 0.7 GiB / 0.9 GiB† |
| commons-collections | Maven, one module | pass (report: 28 items, 22 not mapped) | pass | pass 17949/0/82 (maven pass 17949/0/75) | exact: 7 sites, 7 verified, complete | pass (none declared) | 148.1 s / 131.0 s / 68.1 s (3 / 2 / 2) | 1.5 GiB / 1.7 GiB / 2.1 GiB |
| gson | Maven, multi-module (5) | pass (report: 22 items, 12 not mapped) | pass | **fails**: package com.google.gson.protobuf.generated does not exist 4604/21/20 (maven fails 4621/0/19) | mixed: 946 sites, 690 verified, **not complete** | **fails**: not formatted: still formatting after 577 ms | 23.5 s† / 9.1 s† / — (15 / 19 / —) | 1.0 GiB† / 0.5 GiB† / — |
| jackson-core | Maven, one module, Java 8 target | pass (report: 30 items, 15 not mapped) | pass | pass 1472/0/2 (maven pass 1472/0/2) | exact: 1429 sites, 1429 verified, complete | pass (none declared) | 20.7 s / 29.6 s / — (3 / 3 / —) | 0.9 GiB / 1.9 GiB / — |
| assertj | Maven, multi-module, large | pass (report: 28 items, 13 not mapped) | **fails**: pack java: action "assertj-guava:java:compile": input 2 (classpath): action "assertj-core:java:compile" is not planned (assertj-core: multi-release jar not built) | — (maven pass 20479/0/44) | — | — | — / 58.5 s / 13.2 s† (— / 4 / 2) | — / 3.1 GiB / 2.9 GiB† |
| guava | Maven, multi-module, large (without guava-gwt) | pass (report: 28 items, 18 not mapped) | **exit 0, 2 not built**: guava: not built: multi-release jars (versioned sources) are not built by the Java pack yet | **exit 0, 2 not built**: guava: not built: multi-release jars (versioned sources) are not built by the Java pack yet 0/0/0 (maven pass 1723780/0/519) | syntactic: 17 sites, 0 verified, **not complete** | **fails**: the lock does not cover guava-bom (frozen): resolve without --frozen to add it | 0.1 s / 498.9 s / — (6 / 5 / —) | 0.3 GiB / 4.6 GiB / — |
| spring-petclinic | Maven, Spring Boot application | pass (report: 13 items, 10 not mapped) | pass | pass 77/0/3 (maven pass 77/0/0) | exact: 23 sites, 23 verified, complete | pass (none declared) | 11.3 s / 17.2 s / 12.6 s (2 / 1 / 1) | 0.9 GiB / 1.0 GiB / 1.6 GiB |
| quarkus-getting-started | Maven, Quarkus application | pass (report: 4 items, 1 not mapped) | **fails**: not built: the [quarkus] battery (jk's quarkus plugin) is not supported by the Java pack yet | — (maven pass 2/0/0) | — | — | — / 6.5 s / 6.0 s (— / 1 / 1) | — / 0.7 GiB / 0.9 GiB |
| mockito | Gradle Kotlin DSL, multi-project (Java, Kotlin and Groovy tests) | pass (report: 53 items, 30 not mapped) | pass | **fails**: cannot find symbol 419/2038/66 (gradle pass 2415/0/97) | mixed: 1749 sites, 757 verified, **not complete** | pass (none declared) | 71.4 s† / 121.2 s / — (13 / 4 / —) | 2.4 GiB† / 6.6 GiB / — |
| hoplite | Gradle Kotlin DSL, multi-project, Kotlin | pass (report: 7 items, 0 not mapped) | pass | **fails**: EnvPropertySourceTest: Unable to make field final java.util.Map java.util.Collections$UnmodifiableMap.m accessible 241/26/0 (gradle fails 263/4/0) | mixed: 21 sites, 21 verified, **not complete** | **fails**: the lock does not cover hoplite-arrow (frozen) | 28.7 s† / 35.8 s† / — (2 / 20 / —) | 2.6 GiB† / 3.2 GiB† / — |
| spock-example | Gradle Groovy DSL, Groovy (Spock) | pass (report: 4 items, 3 not mapped) | pass | pass 45/0/0 (gradle pass 40/0/0) | mixed: 3 sites, 0 verified, **not complete** | pass (none declared) | 2.9 s / 10.9 s / 5.8 s (4 / 8 / 9) | 0.7 GiB / 1.0 GiB / 1.2 GiB |
| cobra | Go, one module | — | pass | pass 402/0/0 (go pass 424/0/0) | exact: 14 sites, 14 verified, complete (first ask after `jk test` mixed; 2 asks, 5 s) | pass (none declared) | 1.7 s / 1.5 s / — (9 / 10 / —) | 0.4 GiB / 0.4 GiB / — |
| go-sqlite3 | Go, cgo | — | pass | pass 78/0/0 (go pass 81/0/0) | exact: 24 sites, 4 verified, complete (the other 20 under `_example/`, which no build compiles; first ask after `jk test` mixed; 2 asks, 5 s) | pass (none declared) | 34.4 s / 42.1 s / — (7 / 7 / —) | 0.5 GiB / 0.4 GiB / — |
| sentry-go | Go, go.work of 18 modules | — | pass | **fails**: test TestKeepAlive AsyncTransport failed: unexpected TCP connection reuse 561/2/1 (go fails 618/3/1) | exact: 11 sites, 5 verified, complete (the other 6 under `_examples/`; first ask after `jk test` syntactic; 3 asks, 10 s) | pass (none declared) | 2.8 s† / 2.7 s† / — (4 / 11 / —) | 0.5 GiB† / 0.6 GiB† / — |
| caddy | Go, one large module | — | pass | **fails**: test TestManageIdentity default_issuer_when_none_specified failed 605/59/0 (go fails 642/60/0) | exact: 59 sites, 59 verified, complete (first ask after `jk test` syntactic; 2 asks, 5 s) | pass (none declared) | 10.6 s† / 10.1 s† / — (5 / 13 / —) | 8.9 GiB† / 7.6 GiB† / — |
| helm | Go, Kubernetes client CLI | — | pass | pass 1364/0/13 (go pass 1508/0/13) | exact: 3 sites, 3 verified, complete (first ask after `jk test` syntactic; 2 asks, 5 s) | pass (none declared) | 32.3 s / 28.6 s / — (10 / 17 / —) | 9.7 GiB / 8.5 GiB / — |

Each row's cause, in one line (the numbers are the tickets below; "fix n" the fixes):

- **commons-lang**: builds after fixes 1 and 2 (as imported: `[lint]` refused, then the javadoc
  links); tests as Maven does here, the same 9 time-zone failures (this machine's JDK 17 data, not
  jk's); loss: test wall (15); graph not complete: its `testbed9` test resources counted as sources
  (S1's ticket; the `freshhome` branch names source roots).
- **commons-text**: green, the counts Maven's but one case skipped; loss: test wall, the heap
  ladder (1).
- **commons-io**: builds as imported at `java = 8` (fix 6, branch `importfix`); the tests hang in
  `TailerTest.testLongFile` (3), the run killed by hand after 16 min with 682 cases passed.
- **commons-collections**: green, the same 17,949 cases as Maven (fix: the harness's count);
  loss: test wall against the Java-only jk (1).
- **gson**: builds as imported (fixes 7 and 10: its template, `java = 9` for its `module-info.java`,
  `[javac.test] release`, the module lints Maven never ran); 21 test failures, none the import's
  templates: 10 `ShrinkingIT` and 4 `OSGiManifestIT` need ProGuard, R8 and bnd output from `verify`,
  6 `test-jpms` cases need the module path, 1 an obfuscated test class, and `*IT` classes run in the
  default suite though the import declared them an integration suite (17); the `proto` member's
  test protos are not generated (18); `jk guard` 'still formatting' (19).
- **jackson-core**: green (fix 7), the same 1472/0/2 as Maven, test wall 20.7 s against 29.6 s.
- **assertj**: past the shadow (fix 8); assertj-core is a multi-release jar (6), so its dependents
  are refused 'not planned' (ticket 6, S13's).
- **guava** (without guava-gwt, which `mvn package` cannot build either): not built, exit 0
  (multi-release jars, 6); guava-gwt's test-jar references (7).
- **spring-petclinic**: green as imported (fix 9: the Boot main found as the Java-only jk finds
  it) and faster than Maven (the 3 Testcontainers cases Maven was told to skip, skipped).
- **quarkus-getting-started**: the Quarkus battery (11).
- **mockito**: imports (Gradle evaluated, 116 s) and builds; 2,038 test failures from build logic
  (8) and a member's test classes (7).
- **hoplite**: builds as imported (fix 11: kotlinc's `-jvm-target 1.8`, the stdlib pins at 2.0.21
  with `-api-version 2.0`, the plugin's exception as a diagnostic); 241/26/0 against Gradle's
  263/4/0: 22 cases need `--add-opens java.base/java.util` (Gradle runs them on its
  `jvmToolchain(11)`, jk on 17 or later; the import says so), 4 more as Gradle's own (20).
- **spock-example**: green; the graph's Groovy answer inferred only (14).
- **cobra**, **go-sqlite3**, **helm**: green, the graph answer exact and complete; test walls and
  peaks within noise of `go test`'s but helm's (+3–4 s, +1.2 GiB in two runs: ticket 12). The Go
  rows were measured again on BocaBox (24 CPUs, branch `gowall`, below), not `bocaminipc-1`.
- **sentry-go**: fails what `go test` fails here (`TestKeepAlive`, a connection-reuse check) after
  fix 4; the graph answer exact and complete since branch `gowall`.
- **caddy**: fails what `go test` fails here (59 against 60, the integration tests that need fixed
  ports and an ACME server); the test peak is the number of links that overlap (16 against 14).

## Fixed on this branch (each with its test)

Before is the first run of each row (Go jk at `main@e9ca266`'s code), after is this branch's last.

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 1 | `jk import` wrote `[java.lint]` for a POM's Checkstyle, SpotBugs or PMD (every commons-parent project), which the pack's manifest reading then refused: no imported commons project built. The import now leaves the table out where that reading refuses it, and says so in place of the importer's "became [lint]" row | commons-lang, -text, -io, -collections: as imported, build refused → builds | `PH/ImportedLint.java`, `PH/Projects.java` | `ImportedLintTest`, `TestJavaImportLeavesOutLint` |
| 2 | A strict javadoc (doclint on, bound to package) whose `{@link}`s resolve through the plugin's `<additionalDependencies>`, for which jk has no key, was imported strict: every build failed on those links (Maven's passes; the Java-only jk fails the same way). Now `javadoc = true` (lenient) and the report names the jars | commons-lang: build fails (`SerializationUtils.java:46: reference not found`) → builds, tests as Maven does | `server/toolchain` `SourceTreePlugins` | `PomPluginImportTest` |
| 3 | A parent POM's pins are imported as the root's `[workspace.java.dependencies]` and `name.workspace = true` in each member; in jkd's workspace the pack took such a reference only as a sibling ("names no Java member of this workspace"), and its resolve folded it with a root holding no catalog ("no workspace dependency or sibling named"). Both now take the catalog's pin, and a reference's own `name =` names its sibling, as jk's model reads it | gson, assertj: refused at the member read → resolve and reach compile (each then stops on a later cause); guava-gwt's `{ workspace = true, name = "guava-testlib" }` | `PH/Members.java`, `PH/Resolutions.java` | `MembersTest`, `TestJavaImportParentPins` |
| 4 | The Go pack took a subtest whose own name holds a slash (`t.Run("pingcap/errors")`) as a grandchild of a test that never ran, and, in a package another test failed, reported that made-up test as a failed case | sentry-go: 14 failed (12 phantom) → 2, the two `go test` fails | `internal/gopack/testjson` | `TestSlashInASubtestName` |
| 5 | jkd's scheduler, pipeline and pack leases took their slots from `runtime.NumCPU()`, every CPU the host shows (20 on this box), not the CPUs the process may use (`GOMAXPROCS`, the cgroup's quota: 7); `go test` itself sizes by the latter | caddy, helm: see the A/B below | `internal/sched`, `internal/pipeline`, `internal/pack/manager.go` | `TestDefaultSlotsAreTheCPUsThisProcessMayUse` |

**Fix 5, measured.** caddy and helm, the Go jk's `build -S` then `test --continue`, alternating jkd
without and with the change (`JK_E2E_BIN`, two rounds each, a fresh home each time), on
`bocaminipc-1` beside another worker's runs (one-minute load in brackets). Peak: the sum of every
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

Fixes 6 to 11 (branch `importfix`, worker S12, 2026-11-30, the Go jk only, `bocaminipc-1`; gson's
row at load 15, S13's runs beside it):

| fix | what | rows it moved | where | test |
|---|---|---|---|---|
| 6 | A POM's level 8 to 16 is kept (was raised to 17), compiled with `--release`; below 8 raised to 8 | commons-io: test compile fails → builds | `server/toolchain` `PomImporter.javaLevel`, `ProfileMapping` | `MavenImportRoundTripTest`, `TestJavaImportKeepsJava8` |
| 7 | Maven source templates (templating-maven-plugin `filter-sources`, a replacer writing a `.java` before the compile) imported as `[java.resources] source-templates`, run as the keyed action `java:source-templates` | gson, jackson-core: cannot find symbol → build; jackson-core green | `SourceTemplatePlugins`, `PH/SourceTemplates.java`, `BuildBlock.SourceTemplate` | `SourceTemplateImportTest`, `TestJavaImportSourceTemplates` |
| 8 | jkd's pack never reads a `pom.xml` without a `jk.toml` as a shadowed module (`ManifestPaths.manifestsOnly`) | assertj: shadow `jk.toml not found` → resolves (then multi-release) | `shared/core` `ManifestPaths`, `PH/PackHostMain`, `PackWorkerMain` | `TestJavaImportNestedAggregator` |
| 9 | A Boot jar's main found by scanning the compiled classes when none is declared; errors name `[java.application]` | spring-petclinic: refused as imported → green | `PH/Plugins.java`, `PluginFork.java` | `TestJavaPluginSpringBoot`, `PluginForkTest` |
| 10 | `module-info.java` below 9 written `java = 9`; `maven.compiler.testRelease` as `[javac.test] release`; `-Xlint:-exports` where Maven's compile excluded the descriptor | gson: `-source 8` modules, then `-Werror` → builds | `PomImporter`, `PluginFacts.testLevel` | `PomLevelImportTest` |
| 11 | kotlinc `-jvm-target 1.8` for Java 8; a compiler plugin's exception a protocol diagnostic; Kotlin pins below 2.0 raised to 2.0.21 and kotlinc at the stdlib's `-api-version` | hoplite: kotlinc exit 70 with no diagnostic → builds, 241/26 | `KotlinCompiler`, `CompilerProtocol`, `ImportedKotlin`, `KotlinResolver`, `PH/Langs.java` | `CompileSpecTest`, `CompilerProtocolTest`, `ImportedKotlinTest` |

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

Measured on BocaBox (Ryzen 9 7900X, 24 CPUs, 30 GiB) beside other workers (one-minute load in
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

## Tickets to file

1. **Java: the test heap ladder learns nothing and starts at 384 MiB.** commons-text's suite runs out of the planned 384 MiB (its `TextStringBuilderTest.testOutOfMemoryError` exhausts the heap on purpose), runs again at 768 MiB, runs out, and passes at 1.5 GiB: three whole runs, 70–95 s against Maven's 28 s and the Java-only jk's 17.7 s (whose test JVMs start at `-Xmx1856m`). commons-collections climbs once (384 → 768 MiB): 128–148 s against the Java-only jk's 68 s. A second run in the same home climbs again. Remember the heap a suite needed (as `rememberWalls` does its walls), or start nearer the Java-only jk's. `PH/CaseRun.climb`, `TestJvms`; beside the `jvmtree` branch's work. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-text$'`.
2. (fixed on branch `importfix`, see fixes 6 to 11) **Java 8 targets: the import raises `release 8` to `java = 17`.** commons-io's tests use `FileSystems.newFileSystem(path, null)`, ambiguous from Java 13: the test compile fails (both jks); Maven compiles at 8. With `java = 8` set back by hand the Go jk builds it (11 s), so the floor is the import's, not javac's. Keep the declared release when the JDK can compile it (`--release 8`), or say in the report which sources fail at 17. `server/toolchain` `PomImporter.javaLevel` (`JavaRelease.FLOOR`): a product decision. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-io$'`.
3. **Java: a test that never ends hangs `jk test`; no per-test timeout.** commons-io at `java = 8`: `TailerTest.testLongFile` (a busy wait for a tailer to read 100,000 lines) ran over 18 minutes in the pack's test JVM (186% CPU) until killed; Maven runs the whole suite in 5.5 min. Why it does not end there is unread (the pack's JFR file-read recording per read is a guess). The Java-only jk's own test JVMs carry a 20 s method timeout; the pack's none. Reproduce: import commons-io 2.22.0 (`jk import`), set `version = 8` under `[java]`, `jk test` (the scoreboard's commons-io row, edited).
4. (fixed on branch `importfix`, see fixes 6 to 11) **Maven source templates are not imported.** gson's `GsonBuildConfig` (templating-maven-plugin, `src/main/java-templates`) and jackson-core's `PackageVersion` (a `.java.in` filled by maven-replacer-plugin) are never generated: the main compile fails, on both jks. The report says only 'templating-maven-plugin not imported'. Map the common case (a template directory with `${project.version}`-style properties) to a generated source root. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/gson$|TestRealProjects/jackson-core$'`.
5. (fixed on branch `importfix`, see fixes 6 to 11) **An aggregator POM without a jk.toml inside a workspace is read as a Maven shadow.** assertj: `assertj-tests/pom.xml` aggregates the integration tests and the import writes no `jk.toml` for it; the resolve of its children asks jk's model, which takes a directory with a `pom.xml` and no `jk.toml` as a shadowed Maven module and reads `assertj-tests/target/jk/shadow/jk.toml`, which the pack never renders: 'jk.toml not found'. `shared/core` `ManifestPaths.manifestIn` under the pack (no `ShadowSource` installed). Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/assertj$'`.
6. **Multi-release jars: guava is not built, with exit 0.** guava and guava-testlib: 'not built: multi-release jars (versioned sources) are not built by the Java pack yet', a warning; `jk build` exits 0 and `jk test` runs no case. Silently weaker (the class of JK-1KVDB): a member a build cannot build should fail it, or the summary say so in its first line. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/guava$'`.
7. **A member's test classes as a dependency (a blocked jk-examples row: ports/netty).** guava-gwt's `guava-testlib-tests = { workspace = true, name = "guava-testlib" }` (a `test-jar`), mockito's `extensions-tests` compiling against mockito-core's `TestBase`. The jk-examples row 'test dependencies on a member's tests' (`docs/parity-audit.md`); another worker's. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/mockito$'`.
8. **Gradle import: build logic that generates resources is lost.** mockito-core's own tasks write the inline mock maker's dispatcher as a `.raw` resource (`build/generated/resources/inline`); without it 1,835 of mockito's tests fail 'Could not initialize plugin: MockMaker' and 46 'no working agent attachment'. Out of an importer's reach; the report should name the custom tasks it could not carry. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/mockito$'`.
9. (fixed on branch `importfix`, see fixes 6 to 11) **Gradle import: Kotlin raised to 2.4.10 beside the project's 1.9.25 pins.** hoplite: 'Kotlin 1.9.25 is below JumpKick's minimum; wrote kotlin = "2.4.10"', but the members keep `kotlin-stdlib = "1.9.25"` and `kotlin-reflect = "1.9.25"` as exact pins. The resolve of hoplite-aws-kotlin then fails (the AWS SDK needs stdlib ≥ 2.0.10, which Gradle's conflict resolution takes), and kotlinc 2.4.10 compiles hoplite-core's 99 files, then exits 70 without a diagnostic (the Java-only jk's kotlinc too; the pins as its cause is unverified). Raise or drop the stdlib pins with the compiler; give kotlinc's exit 70 its log. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/hoplite$'`.
10. (fixed on branch `importfix`, see fixes 6 to 11) **Spring Boot: the pack never finds the main class itself.** spring-petclinic declares no main; the Java-only jk packs its Boot jar by scanning the compiled classes for the unique main (`PlannerPlugin.resolvedMain`, `MainClassScanner.scanUnique`); the pack hands the packager only `[java.application] main` (`PH/Planner.mainClass`), and the build fails 'no main class for the Boot jar; set [application] main' (the message names jk's flat table, not `[java.application]`). With the main declared it builds and tests as Maven does. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/spring-petclinic$'`.
11. **Quarkus (a known row).** quarkus-getting-started: 'not built: the [quarkus] battery is not supported by the Java pack yet', as `docs/parity-audit.md` says. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/quarkus-getting-started$'`.
12. **Go: helm's test step 3–4 s and 1.2 GiB over `go test ./...`** (after branch `gowall`, which
    took caddy and helm from 1.9× and 1.3× `go test`'s wall to 1.05× and 1.1×). Two runs each,
    load 9–17; the peak is links (13–14 against 12). Unread: what `jk-gocacheprog` adds to a test
    step whose compiles hit (its cold overhead is 3–12%, `internal/gopack/BENCH.md`), and jkd's
    own share. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 JK_E2E_SCOREBOARD_REF=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/helm$'`.
13. **Go graph: the first answer asked the instant `jk build` ends is syntactic** (branch
    `gowall` made every Go row's answer exact and complete; on main too). The question arrives
    before the refresh after the build (`afterJob`) has started the exact pass; 3 s later it is
    exact. A question could wait for that refresh when a build of the workspace has just ended.
14. **Groovy: a Spock project's usages are inferred only.** spock-example: `Publisher.send` answers 3 sites, all inferred, 'not complete' (Groovy's dynamic calls are inferred, `docs/parity.md`); the case counts differ from Gradle's (45 against 40) without a failure on either side. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/spock-example$'`.
15. **commons-lang: the test step 196–235 s against Maven's 166 s.** No heap climb; `FastDateParser_TimeZoneStrategyTest` takes 83 s against Maven's 34 s: the pack's test JVM sees more locales (S1's finding: more cases). Both fail the same 9 `FastDatePrinterTimeZonesTest` cases on this machine's JDK 17 (America/Edmonton, MDT against MST): not jk's. Reproduce: `JK_E2E_SCOREBOARD=<dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v -run 'TestRealProjects/commons-lang$'`.
16. **Measurement: the heavy lock does not serialize workers on bocaminipc-1.** Another worker's `flock /var/tmp/jkd-heavy.lock` held a lock on a different mount (device 00:57) than this one's (00:5a): their runs and these ran at once (loads to 51 after 03:55 UTC). Rows measured then say so by their load. 
17. **gson: `*IT` classes run in the default suite.** The import declares `[java.test.suites.integration] classes = ["IT*", "*IT", "*ITCase"]`, yet `jk test` ran `ShrinkingIT` and `OSGiManifestIT` (14 failures needing `verify`'s ProGuard, R8 and bnd output). Reproduce: `-run 'TestRealProjects/gson$'`.
18. **Maven import: protobuf-maven-plugin `test-compile` (test protos) not imported.** gson's `proto` member: 'package com.google.gson.protobuf.generated does not exist' in its test compile.
19. **`jk guard` on gson: 'not formatted: still formatting after 577 ms'.** Unread.
20. **Gradle toolchain below 17: tests that rely on JDK 11's reflection.** hoplite's 22 `withEnvironment` cases need `--add-opens java.base/java.util=ALL-UNNAMED`; the import now says so in a row but writes no `jvm-args` (which packages a suite opens cannot be read from the build).
21. **mockito: resources from Gradle tasks.** `copyMockMethodDispatcher` and `createTestResources` fill `build/generated/resources/...` that main's and test's source sets add with `output.dir(...)`; the import names the tasks only as generic 'not translated' rows. Saying which source set needs them needs the Gradle model query to export source-set output dirs (`GradleModel.SourceSet`); not done (S12 skipped item 6).
22. **jkd: the first builds after `jk import` write under the home's `out/`, not `<root>/target`.** The pipeline's manager keeps the output root it chose while the directory had no `jk.toml` (`internal/pipeline` `newManager`, `workspace.OutputDir`); `TestJavaImportSourceTemplates` looks in both.
23. **Kotlin below the floor: a library that needs a newer stdlib than 2.0.21.** The import raises pins below 2.0 to 2.0.21, not to what the closure needs (hoplite-aws-kotlin, outside the scored modules, was not built: its AWS SDK needs ≥ 2.0.10, which 2.0.21 meets; a library that needs 2.2 would conflict); a solve-based raise (`PinRaise`) is not wired in the pack.
